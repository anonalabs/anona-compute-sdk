// Package cli implements the anona-compute command tree.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/auth"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/config"
)

// Exit codes. They are documented in README.md and must not change meaning.
const (
	ExitOK       = 0
	ExitError    = 1
	ExitUsage    = 2
	ExitAuth     = 3
	ExitNotFound = 4
	ExitQuota    = 5
	// ExitCLIFailed is what exec and run exit with when the CLI itself
	// failed, whatever the reason: those commands pass the remote command's
	// exit status through, so 1-5 would be ambiguous there. 125 is docker
	// run's code for the same case.
	ExitCLIFailed = 125
)

// annotationExit marks commands that pass a remote exit status through.
const annotationExit = "anona-compute/exit-codes"

// exitCodesHelp is the exit-code table, in the root help and exec's. The root
// help adds code 6 (rootExitCodesHelp), which only ask-help returns.
const exitCodesHelp = `Exit codes:
  0    success
  1    general error, including a 403 network_ceiling (your team's network
       settings refuse the request)
  2    usage error (bad flag, argument or value)
  3    not signed in, or the credential was refused (HTTP 401/403)
  4    not found (HTTP 404)
  5    plan limit, quota, credit or rate limit (HTTP 402 or 429, or a plan or
       quota error_code at any status: plan_limit_exceeded, credit_exhausted,
       sandbox_quota_exceeded, public_ports_paid_only, rate_limited)
  exec and run pass the remote command's exit status through unchanged
  (0-255; 130 after Ctrl-C) and exit 125 when anona-compute itself failed,
  for any of the reasons 1-5 above; their --json error keeps that detailed
  code in "cli_code".`

// rootExitCodesHelp is exitCodesHelp with code 6, ask-help's, after code 5.
var rootExitCodesHelp = strings.Replace(exitCodesHelp, "\n  exec and run pass",
	"\n  6    ask-help only: nobody answered before --wait, or the request expired\n  exec and run pass", 1)

// exitError carries an explicit exit code. remote marks a status that came
// from the sandbox (or stands for one, such as 130 after Ctrl-C), which exec
// and run pass through unchanged.
type exitError struct {
	code   int
	err    error
	remote bool
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}
func (e *exitError) Unwrap() error { return e.err }

func usageErr(format string, args ...any) error {
	return &exitError{code: ExitUsage, err: fmt.Errorf(format, args...)}
}

// refuseBlank refuses a flag that was given with an empty value, typically
// from an unset shell variable: taken as absent it would be silently dropped.
func refuseBlank(cmd *cobra.Command, names ...string) error {
	for _, n := range names {
		if f := cmd.Flags().Lookup(n); f != nil && f.Changed && strings.TrimSpace(f.Value.String()) == "" {
			return usageErr("--%s is empty: give a value or leave the flag out", n)
		}
	}
	return nil
}

// silentExit exits with a code and prints nothing more.
func silentExit(code int) error { return &exitError{code: code} }

// remoteExit exits with a remote command's status and prints nothing more.
func remoteExit(code int) error { return &exitError{code: code, remote: true} }

type app struct {
	version string
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
	getenv  func(string) string

	// global flags
	profile    string
	apiURL     string
	apiKey     string
	output     string
	jsonFlag   bool
	verbose    bool
	reqTimeout timeoutFlag
	webURL     string // login --web-url

	// envWarned is set once the environment-conflict warnings are printed
	// (or must not be: doctor reports them as a check instead).
	envWarned bool
	// profileFrom is what selected the profile ("--profile" or
	// ANONA_COMPUTE_PROFILE, "" for neither), selected the name it gave and
	// profileUnknown that it names none. Set by checkProfile.
	profileFrom    string
	selected       string
	profileUnknown bool
	// configWarned is set once the unknown-key warning is printed.
	configWarned bool

	// set in PersistentPreRunE
	ctx context.Context

	// tokens is the browser-login token source, set by client() for
	// profiles signed in with `anona-compute login`.
	tokens *auth.TokenSource
}

func (a *app) json() bool { return a.jsonFlag || a.output == "json" }

// emit writes one JSON object per line on stdout, with snake_case keys
// (jsonout.go).
func (a *app) emit(v any) { writeJSONLine(a.stdout, v) }

// emitList writes a list command's --json output: one JSON array on one
// line, `[]` when there is nothing to list. List commands used to emit one
// object per item, so an empty list printed nothing at all, which no JSON
// parser accepts; an array has a valid empty form and the same shape at
// every length.
func emitList[T any](a *app, items []T) {
	if items == nil {
		items = []T{}
	}
	a.emit(items)
}

func writeJSONLine(w io.Writer, v any) {
	b, err := snakeJSON(v)
	if err != nil {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(v)
		return
	}
	_, _ = w.Write(b)
}

// printf writes human output on stdout (text mode only).
func (a *app) printf(format string, args ...any) {
	if !a.json() {
		fmt.Fprintf(a.stdout, format, args...)
	}
}

// logf writes progress and notes on stderr (text mode only, so JSON
// consumers get clean streams).
func (a *app) logf(format string, args ...any) {
	if !a.json() {
		fmt.Fprintf(a.stderr, format, args...)
	}
}

func (a *app) verbosef(format string, args ...any) {
	if a.verbose {
		fmt.Fprintf(a.stderr, "anona-compute: "+format+"\n", args...)
	}
}

func (a *app) configPath() (string, error) { return config.Path() }

func (a *app) settings() (config.Settings, error) {
	path, err := a.configPath()
	if err != nil {
		return config.Settings{}, err
	}
	f, err := a.loadConfig(path)
	if err != nil {
		return config.Settings{}, err
	}
	fl := a.flags()
	a.warnEnvConflicts(f, fl)
	return config.Resolve(f, fl, a.getenv), nil
}

func (a *app) flags() config.Flags {
	return config.Flags{Profile: a.profile, APIURL: a.apiURL, APIKey: a.apiKey, WebURL: a.webURL}
}

// warnEnvConflicts prints, once per run, one stderr line for each setting
// that two environment variables give different values, naming the variable
// used and the ones ignored, never the values. It goes to stderr in every
// output mode: stdout carries --json output and, for `mcp`, the protocol.
// It also says, in one line, when a variable wins over the selected profile.
func (a *app) warnEnvConflicts(f *config.File, fl config.Flags) {
	if a.envWarned {
		return
	}
	a.envWarned = true
	for _, c := range config.Conflicts(fl, a.getenv) {
		fmt.Fprintf(a.stderr, "anona-compute: warning: %s\n", c)
	}
	// An unknown profile has had its own warning.
	if a.profileFrom == "" || a.profileUnknown {
		return
	}
	if vars := config.Outranking(f, a.selected, fl, a.getenv); len(vars) > 0 {
		fmt.Fprintf(a.stderr, "anona-compute: warning: the environment wins over %s %s: using %s (unset to use the profile's)\n",
			a.profileFrom, a.selected, strings.Join(vars, " and "))
	}
}

// loadConfig is config.Load plus one warning per run for keys nothing reads,
// so a misspelled setting does not pass silently.
func (a *app) loadConfig(path string) (*config.File, error) {
	f, err := config.Load(path)
	if err == nil && len(f.Unknown) > 0 && !a.configWarned {
		a.configWarned = true
		fmt.Fprintf(a.stderr, "anona-compute: warning: %s: unknown key ignored: %s (settings are [profiles.NAME] with %s)\n",
			path, strings.Join(f.Unknown, ", "), strings.Join(config.Keys, ", "))
	}
	return f, err
}

// checkProfile refuses a --profile or ANONA_COMPUTE_PROFILE that names no
// saved profile, which would otherwise run on the environment or the
// defaults. With an API key in the environment it only warns, as that key is
// what runs either way. login and config set create profiles, so they take
// any name.
func (a *app) checkProfile(cmd *cobra.Command) error {
	if cmd.Flags().Changed("profile") {
		a.profileFrom, a.selected = "--profile", a.profile
	} else if v := a.getenv("ANONA_COMPUTE_PROFILE"); v != "" {
		// Set but empty counts as not set, as in config resolution: containers
		// and CI export empty variables all the time.
		a.profileFrom, a.selected = "ANONA_COMPUTE_PROFILE", v
	} else {
		return nil
	}
	switch cmd.CommandPath() {
	case BinaryName + " login", BinaryName + " config set":
		if a.profileFrom == "--profile" && a.profile == "" {
			return usageErr("--profile is empty: give a profile name or leave the flag out")
		}
		return nil
	}
	var known []string
	if a.selected != "" {
		path, err := a.configPath()
		if err != nil {
			return err
		}
		f, err := a.loadConfig(path)
		if err != nil {
			return err
		}
		if _, ok := f.Profiles[a.selected]; ok || a.selected == config.DefaultProfile {
			return nil
		}
		known = f.ProfileNames()
		if !slices.Contains(known, config.DefaultProfile) {
			known = append(known, config.DefaultProfile)
			slices.Sort(known)
		}
	}
	a.profileUnknown = true
	what := fmt.Sprintf("%s is empty", a.profileFrom)
	if a.selected != "" {
		what = fmt.Sprintf("no profile named %q (from %s)", a.selected, a.profileFrom)
	}
	if v := config.KeyVar(a.flags(), a.getenv); v != "" {
		fmt.Fprintf(a.stderr, "anona-compute: warning: unknown profile: %s; using the key in %s\n", what, v)
		return nil
	}
	if a.selected == "" {
		return usageErr("%s: give a profile name or leave it out", what)
	}
	return usageErr("%s: known profiles are %s", what, strings.Join(known, ", "))
}

// checkProfileKey refuses a destructive command when the selected profile is
// unknown, or names one account and a key in the environment would be used
// instead.
func (a *app) checkProfileKey() error {
	if a.profileFrom == "" {
		return nil
	}
	if a.profileUnknown {
		return usageErr("%s %q names no saved profile, so it is not clear which team --all would delete sandboxes of. Name a saved profile or leave %s out", a.profileFrom, a.selected, a.profileFrom)
	}
	path, err := a.configPath()
	if err != nil {
		return err
	}
	f, err := a.loadConfig(path)
	if err != nil {
		return err
	}
	fl := a.flags()
	v := config.KeyVar(fl, a.getenv)
	p := f.Profiles[a.selected]
	if v == "" || (p.APIKey == "" && p.Auth == "") || config.Resolve(f, fl, a.getenv).APIKey == p.APIKey {
		return nil
	}
	return usageErr("%s %s: the key in %s is used instead of the profile's, so --all could delete another team's sandboxes. Unset %s and run again", a.profileFrom, a.selected, v, v)
}

func (a *app) userAgent() string { return "anona-compute/" + a.version }

// credStore is where browser-login sessions are kept: the OS keychain when
// it works, else credentials.json (0600) next to config.toml.
// ANONA_COMPUTE_CREDENTIAL_STORE=file|keyring forces one.
func (a *app) credStore() (*auth.Store, error) {
	path, err := a.configPath()
	if err != nil {
		return nil, err
	}
	return &auth.Store{FilePath: filepath.Join(filepath.Dir(path), "credentials.json"), Mode: a.getenv("ANONA_COMPUTE_CREDENTIAL_STORE")}, nil
}

func (a *app) dashboard(s config.Settings) *auth.Client {
	return &auth.Client{WebURL: s.WebURL, UserAgent: a.sessionUserAgent(), HTTP: sameHostRedirects(&http.Client{Timeout: 30 * time.Second})}
}

// sameHostRedirects makes hc follow a redirect only to the same scheme, host
// and port (config.NormalizeURL). Go drops Authorization and cookies on a
// redirect to another domain, but not X-API-Key or other custom headers, so
// a cross-host redirect would carry the key to wherever the server pointed.
// Such a response is returned as it is, as envd's client does with every
// redirect, and fails the call.
func sameHostRedirects(hc *http.Client) *http.Client {
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if config.NormalizeURL(req.URL.String()) != config.NormalizeURL(via[0].URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return hc
}

// sessionUserAgent names the machine, so the dashboard's session row says
// which computer the CLI session belongs to.
func (a *app) sessionUserAgent() string {
	host, _ := os.Hostname()
	if host == "" {
		host = "unknown host"
	}
	return fmt.Sprintf("%s (CLI on %s; %s/%s)", a.userAgent(), host, runtime.GOOS, runtime.GOARCH)
}

// sessionTokens builds the token source of a browser-login profile.
func (a *app) sessionTokens(s config.Settings) (*auth.TokenSource, error) {
	st, err := a.credStore()
	if err != nil {
		return nil, err
	}
	secret, err := st.Load(s.CredentialStore, s.Profile)
	if err != nil {
		return nil, &exitError{code: ExitAuth, err: err}
	}
	return &auth.TokenSource{Client: a.dashboard(s), Session: secret, Org: s.Org, CacheFile: filepath.Join(filepath.Dir(st.FilePath), "token-cache.json")}, nil
}

// apiKeyRE is the format any key must have to be sent (what the gateway's
// apikey.Format and the E2B SDK accept). Keys seeded for development can be
// any length.
var apiKeyRE = regexp.MustCompile(`^(ac|e2b)_[0-9a-f]+$`)

// savedKeyRE is the format of every key the gateway issues: apikey.Generate
// is "ac_" + hex of 20 random bytes, for the dashboard and the admin tool
// alike. Saving a key (login --with-api-key, config set api_key) requires it,
// so a truncated paste fails here instead of on the next command.
var savedKeyRE = regexp.MustCompile(`^(ac|e2b)_[0-9a-f]{40}$`)

const savedKeyFormatMsg = "API key has the wrong format: keys are ac_ (or legacy e2b_) followed by 40 lowercase hex characters " +
	"(a development key of another length can still be used through ANONA_COMPUTE_API_KEY or --api-key)"

// noCapacityWait turns the client's long capacity wait off. Every command
// starts with it off, so a capacity 503 fails it within the short retry
// budget; the commands that start a sandbox (create, run, resume, fork, and
// the MCP server's tools for those) turn it back on with waitForCapacity,
// which also prints a progress line for each wait.
const noCapacityWait = -1

// client returns an API client, or an auth error when no key is set.
func (a *app) client() (*api.Client, config.Settings, error) {
	s, err := a.settings()
	if err != nil {
		return nil, s, err
	}
	if msg := s.CredentialRefusal(); msg != "" {
		return nil, s, &exitError{code: ExitAuth, err: errors.New(msg)}
	}
	// No client-wide Timeout: it would cut off build event streams and
	// context uploads too. The API client bounds each unary call instead.
	hc := sameHostRedirects(&http.Client{})
	// An API key (flag, environment or profile) wins over a browser login.
	if s.APIKey == "" && s.Session {
		ts, err := a.sessionTokens(s)
		if err != nil {
			return nil, s, err
		}
		a.tokens = ts
		a.verbosef("api %s, profile %s, session via %s (org %s)", s.APIURL, s.Profile, s.WebURL, s.Org)
		return &api.Client{BaseURL: s.APIURL, Token: func(ctx context.Context) (string, error) {
			t, err := ts.Token(ctx)
			if errors.Is(err, auth.ErrSessionRevoked) {
				return "", &exitError{code: ExitAuth, err: err}
			}
			return t, err
		}, Refresh: ts.Invalidate, UserAgent: a.userAgent(), HTTP: hc,
			Timeout: a.reqTimeout.unary(), LifecycleTimeout: a.reqTimeout.lifecycle(),
			CapacityWait: noCapacityWait}, s, nil
	}
	if s.APIKey == "" {
		return nil, s, &exitError{code: ExitAuth, err: errors.New("not signed in: run `anona-compute login` (browser), or set ANONA_COMPUTE_API_KEY, ANONA_API_KEY or E2B_API_KEY, pass --api-key, or run `anona-compute login --with-api-key`")}
	}
	if !apiKeyRE.MatchString(s.APIKey) {
		return nil, s, &exitError{code: ExitAuth, err: errors.New("API key has the wrong format: keys are ac_ (or legacy e2b_) followed by lowercase hex")}
	}
	a.verbosef("api %s, profile %s", s.APIURL, s.Profile)
	return &api.Client{BaseURL: s.APIURL, APIKey: s.APIKey, UserAgent: a.userAgent(), HTTP: hc,
		Timeout: a.reqTimeout.unary(), LifecycleTimeout: a.reqTimeout.lifecycle(),
		CapacityWait: noCapacityWait}, s, nil
}

// defaultRequestTimeout bounds every non-streaming request when
// --request-timeout is not given, so a gateway or sandbox that stops
// answering fails the command instead of hanging it for ever.
const defaultRequestTimeout = 60 * time.Second

// defaultLifecycleTimeout is the default for create, pause, resume and fork,
// which the gateway may legitimately hold for two minutes (a 125 s lifecycle
// budget; a create can wait 90 s for its size to be registered first).
const defaultLifecycleTimeout = 3 * time.Minute

// timeoutFlag is --request-timeout: a duration that remembers whether it was
// given, because an explicit value applies to every unary call, while the
// default leaves the long lifecycle calls their own, longer, default.
type timeoutFlag struct {
	d   time.Duration
	set bool
}

func (f *timeoutFlag) String() string { return f.d.String() }
func (f *timeoutFlag) Type() string   { return "duration" }
func (f *timeoutFlag) Set(v string) error {
	d, err := time.ParseDuration(v)
	if err != nil {
		return err
	}
	if d < 0 {
		return errors.New("must not be negative")
	}
	f.d, f.set = d, true
	return nil
}

// unary is the limit for an ordinary non-streaming request; 0 means none.
func (f *timeoutFlag) unary() time.Duration { return f.d }

// lifecycle is the limit for create, pause, resume and fork.
func (f *timeoutFlag) lifecycle() time.Duration {
	if f.set {
		return f.d
	}
	return defaultLifecycleTimeout
}

// explicit is the value given on the command line, or 0 when none was.
func (f *timeoutFlag) explicit() time.Duration {
	if f.set {
		return f.d
	}
	return 0
}

func newRoot(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   BinaryName,
		Short: "Anona Compute CLI: create and use sandboxes",
		Long: `anona-compute manages Anona Compute sandboxes through the E2B-compatible API.

Configuration comes from flags, then the environment (ANONA_COMPUTE_*, then
ANONA_*, then E2B_*), then the profile in
$XDG_CONFIG_HOME/anona-compute/config.toml, then defaults:
  API key  ANONA_COMPUTE_API_KEY, ANONA_API_KEY (only an ac_ or e2b_ key),
           E2B_API_KEY
  domain   ANONA_COMPUTE_DOMAIN, ANONA_DOMAIN, E2B_DOMAIN
  API URL  ANONA_COMPUTE_API_URL, ANONA_API_URL, E2B_API_URL; else the
           profile's api_url, unless a domain comes from the environment;
           else https://api.DOMAIN
When two of these variables give one setting different values, a warning on
stderr names the one used. anona-compute doctor checks the whole chain.

JSON output:
  --json (or -o json) prints JSON on stdout. A list command (list, ps,
  template list, config list, snapshot list, ask-help list) prints one
  array, [] when there is nothing to list; other commands print one object
  per line. Every key is snake_case (sandbox_id, template_id, cpu_count, api_url), as in the MCP
  server's tools; keys inside metadata, envs and log fields are yours and are
  printed as given. An error is one object on stderr:
    {"error":{"message":"...","exit_code":N,"status":404,
              "error_code":"...","request_id":"..."}}
  status, error_code and request_id appear when known; a failure with no
  HTTP answer has error_code "network_error" or "timeout".

` + rootExitCodesHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if a.output != "text" && a.output != "json" {
				return usageErr("--output must be text or json, not %q", a.output)
			}
			return a.checkProfile(cmd)
		},
	}
	root.SetIn(a.stdin)
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &exitError{code: ExitUsage, err: fmt.Errorf("%w\nRun '%s --help' for usage.", err, c.CommandPath())}
	})
	// --version prints exactly what `anona-compute version` prints (Main
	// handles it, so --json applies too).
	root.Version = a.version
	root.SetVersionTemplate("{{.Version}}\n")
	root.Flags().Bool("version", false, "print the CLI version (same as the version command)")

	pf := root.PersistentFlags()
	pf.StringVar(&a.profile, "profile", "", "config profile to use (env ANONA_COMPUTE_PROFILE; default \"default\")")
	pf.StringVar(&a.apiURL, "api-url", "", "API URL (env ANONA_COMPUTE_API_URL, ANONA_API_URL, E2B_API_URL; default https://api.DOMAIN, where DOMAIN is ANONA_COMPUTE_DOMAIN, ANONA_DOMAIN or E2B_DOMAIN, else compute.anonalabs.com)")
	pf.StringVar(&a.apiKey, "api-key", "", "API key (env ANONA_COMPUTE_API_KEY, ANONA_API_KEY, E2B_API_KEY)")
	pf.StringVarP(&a.output, "output", "o", "text", "output format: text or json")
	pf.BoolVar(&a.jsonFlag, "json", false, "JSON output on stdout (same as -o json)")
	pf.BoolVarP(&a.verbose, "verbose", "v", false, "verbose output on stderr")
	a.reqTimeout.d = defaultRequestTimeout
	pf.Var(&a.reqTimeout, "request-timeout", "timeout for each non-streaming request, 0 = none (create, pause, resume and fork: "+
		defaultLifecycleTimeout.String()+" unless set; the limit applies to each attempt, not the whole command; streams and uploads are never cut off)")

	root.AddCommand(
		newVersionCmd(a),
		newDoctorCmd(a),
		newConfigCmd(a),
		newLoginCmd(a),
		newLogoutCmd(a),
		newWhoamiCmd(a),
		newSandboxCmd(a),
		newMCPCmd(a),
		newCreateCmd(a),
		newListCmd(a),
		newInfoCmd(a),
		newKillCmd(a),
		newPauseCmd(a),
		newResumeCmd(a),
		newTimeoutCmd(a),
		newRenameCmd(a),
		newIdlePauseCmd(a),
		newForkCmd(a),
		newExecCmd(a),
		newRunCmd(a),
		newOutputCmd(a),
		newPsCmd(a),
		newLogsCmd(a),
		newMetricsCmd(a),
		newConnectCmd(a),
		newSSHCmd(a),
		newSCPCmd(a),
		newViewCmd(a),
		newDesktopCmd(a),
		newTemplateCmd(a),
		newSnapshotCmd(a),
		newRollbackCmd(a),
		newRecoverCmd(a),
		newVaultCmd(a),
		newRunnersCmd(a),
		newHelpRequestCmd(a),
		newUsageCmd(a),
		newPreviewCmd(a),
		newNetworkCmd(a),
		newKeysCmd(a),
		newIntegrationsCmd(a),
	)
	for _, nb := range notBuilt {
		root.AddCommand(newNotBuiltCmd(nb))
	}
	return root
}

// noArgs rejects positional arguments with a usage error (also catches
// unknown subcommands on commands that have children).
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		if cmd.HasSubCommands() {
			return usageErr("unknown command %q for %q\nRun '%s --help' for usage.", args[0], cmd.CommandPath(), cmd.CommandPath())
		}
		return usageErr("%s takes no arguments", cmd.CommandPath())
	}
	return nil
}

func exactArgs(n int, names string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return usageErr("usage: %s %s", cmd.CommandPath(), names)
		}
		return nil
	}
}

// Main runs the CLI and returns the process exit code.
func Main(version string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{version: version, stdin: stdin, stdout: stdout, stderr: stderr, getenv: os.Getenv}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a.ctx = ctx
	root := newRoot(a)
	root.SetArgs(args)
	if rootVersionFlag(args) {
		if jsonRequested(args) {
			a.jsonFlag = true
			a.emit(map[string]string{"version": a.version})
		} else {
			fmt.Fprintln(stdout, a.version)
		}
		return ExitOK
	}
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return ExitOK
	}
	code := exitCodeFor(err)
	cliCode := code
	var ee *exitError
	isRemote := errors.As(err, &ee) && ee.remote
	cliFailure := cmd != nil && cmd.Annotations[annotationExit] == "passthrough" && !isRemote
	if cliFailure {
		code = ExitCLIFailed
	}
	if errors.As(err, &ee) && ee.err == nil {
		return code
	}
	if a.json() {
		obj := errorObject(err, code)
		if cliFailure {
			obj["cli_code"] = cliCode
		}
		writeJSONLine(stderr, map[string]any{"error": obj})
	} else {
		msg := err.Error()
		if id := requestID(err); id != "" {
			msg += " (request " + id + ")"
		}
		fmt.Fprintf(stderr, "anona-compute: %s\n", msg)
		if h := rerunHint(err); h != "" {
			fmt.Fprintf(stderr, "anona-compute: %s\n", h)
		}
	}
	return code
}

// rootVersionFlag reports whether args are the root's --version: only
// global flags before it, no subcommand (a subcommand's own --version, if
// any, is the subcommand's business).
func rootVersionFlag(args []string) bool {
	seen := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return false
		case arg == "--version":
			seen = true
		case arg == "-o" || arg == "--output" || arg == "--profile" || arg == "--api-url" || arg == "--api-key" || arg == "--request-timeout":
			i++ // the flag's value
		case !strings.HasPrefix(arg, "-"):
			return false
		}
	}
	return seen
}

func jsonRequested(args []string) bool {
	for i, arg := range args {
		if arg == "--json" || arg == "--json=true" || arg == "-o=json" || arg == "--output=json" || arg == "-ojson" {
			return true
		}
		if (arg == "-o" || arg == "--output") && i+1 < len(args) && args[i+1] == "json" {
			return true
		}
	}
	return false
}

// errorObject is the body of the --json error envelope. Every key is
// snake_case; status, error_code, request_id and idempotency_key are present
// only when known, and outcome_unknown only when true.
func errorObject(err error, code int) map[string]any {
	obj := map[string]any{"message": err.Error(), "exit_code": code}
	if st := api.StatusOf(err); st != 0 {
		obj["status"] = st
	}
	var apiErr *api.Error
	if errors.As(err, &apiErr) && apiErr.ErrorCode != "" {
		obj["error_code"] = apiErr.ErrorCode
	} else if c := networkErrorCode(err); c != "" {
		obj["error_code"] = c
	}
	if outcomeUnknown(err) {
		obj["outcome_unknown"] = true
	}
	if k := idempotencyKeyOfErr(err); k != "" {
		obj["idempotency_key"] = k
	}
	if id := requestID(err); id != "" {
		obj["request_id"] = id
	}
	return obj
}

// errWithRequest is err's text with the gateway's request ID, when it has one.
func errWithRequest(err error) string {
	if id := requestID(err); id != "" {
		return err.Error() + " (request " + id + ")"
	}
	return err.Error()
}

// requestID is the gateway's X-Request-Id for a failed request, if any.
func requestID(err error) string {
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		return apiErr.RequestID
	}
	return ""
}

// networkErrorCode classifies a failure that never got an HTTP answer.
func networkErrorCode(err error) string {
	if api.StatusOf(err) != 0 {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	var ue *url.Error
	var oe *net.OpError
	var de *net.DNSError
	if errors.As(err, &ue) || errors.As(err, &oe) || errors.As(err, &de) {
		return "network_error"
	}
	return ""
}

// BinaryName is the executable's name: `anona` is another product's CLI
// (the Anona Memory CLI), so this one is anona-compute.
const BinaryName = "anona-compute"

// exitByErrorCode maps an API error_code to an exit code whatever the HTTP
// status, because the status alone misleads: a plan limit is a 403 and a
// quota, not a sign-in problem; a team's network ceiling is a 403 and a policy
// refusal, not a credential problem. Codes not listed here fall back to the
// status (exitCodeFor). To classify a new code, add one line.
var exitByErrorCode = map[string]int{
	// Quotas, credit and plan limits: exit 5.
	"plan_limit_exceeded":    ExitQuota, // 403 (keys, templates, paused sandboxes, sizes) or 429
	"credit_exhausted":       ExitQuota, // 402
	"sandbox_quota_exceeded": ExitQuota, // 429, or 400 for a volume quota
	"public_ports_paid_only": ExitQuota, // 403: a paid-plan feature
	"rate_limited":           ExitQuota, // 429
	// A 403 that is about policy, not credentials: exit 1.
	"network_ceiling": ExitError, // the team's network settings are a ceiling
	// A 403 that the right credential fixes: exit 3.
	"network_scope_required": ExitAuth, // the key lacks sandboxes:network
}

func exitCodeFor(err error) int {
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	st := api.StatusOf(err)
	if st != 0 {
		if code, ok := exitByErrorCode[api.CodeOf(err)]; ok {
			return code
		}
	}
	switch st {
	case 0:
	case http.StatusUnauthorized, http.StatusForbidden:
		// A team that is not active (tenant_suspended, tenant_frozen, ...):
		// the credential is fine and signing in again would not help.
		if api.TeamInactive(err) {
			return ExitError
		}
		return ExitAuth
	case http.StatusNotFound:
		return ExitNotFound
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		return ExitQuota
	default:
		return ExitError
	}
	// Errors cobra produces before our handlers run.
	if s := err.Error(); strings.HasPrefix(s, "unknown command") || strings.HasPrefix(s, "unknown flag") || strings.HasPrefix(s, "unknown shorthand flag") {
		return ExitUsage
	}
	return ExitError
}
