// Package config reads and writes the anona-compute CLI config file and resolves
// settings from flags, environment and profiles.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// DefaultDomain is the public Anona Compute domain. Customers set
// E2B_DOMAIN to it for the stock E2B SDK; the CLI uses the same value.
const DefaultDomain = "compute.anonalabs.com"

// DefaultProfile is used when no profile is selected.
const DefaultProfile = "default"

// Profile is one [profiles.<name>] table.
type Profile struct {
	APIURL          string `toml:"api_url,omitempty"`
	APIKey          string `toml:"api_key,omitempty"`
	Domain          string `toml:"domain,omitempty"`
	DefaultTemplate string `toml:"default_template,omitempty"`
	// WebURL is the dashboard origin `anona-compute login` signs in through
	// (default https://<domain>).
	WebURL string `toml:"web_url,omitempty"`

	// Set by `anona-compute login` (browser sign-in). The session secret itself is
	// in the OS keychain or the credentials file, never here.
	Auth            string `toml:"auth,omitempty"`             // "session" after a browser login
	CredentialStore string `toml:"credential_store,omitempty"` // "keyring" or "file"
	Org             string `toml:"org,omitempty"`              // organization slug the session acts in
	Email           string `toml:"email,omitempty"`            // signed-in user, for display
}

// AuthSession marks a profile signed in with `anona-compute login`.
const AuthSession = "session"

// File is the whole config file.
type File struct {
	Profiles map[string]Profile `toml:"profiles"`
	// Unknown are the keys in the file that no setting reads, dotted.
	Unknown []string `toml:"-"`
}

// HasCredentials reports whether any profile holds a sign-in or an API key.
func (f *File) HasCredentials() bool {
	for _, p := range f.Profiles {
		if p.Auth != "" || p.APIKey != "" {
			return true
		}
	}
	return false
}

// Keys lists the settable profile keys.
var Keys = []string{"api_url", "api_key", "domain", "default_template", "web_url"}

// Path returns $ANONA_COMPUTE_CONFIG, else $XDG_CONFIG_HOME/anona-compute/config.toml
// (the OS user config dir when XDG_CONFIG_HOME is unset). The compute
// directory keeps it apart from the Anona Memory CLI's files.
func Path() (string, error) {
	if p := os.Getenv("ANONA_COMPUTE_CONFIG"); p != "" {
		return p, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		var err error
		dir, err = os.UserConfigDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "anona-compute", "config.toml"), nil
}

// Load reads the file. A missing file gives an empty config.
func Load(path string) (*File, error) {
	f := &File{Profiles: map[string]Profile{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(data, f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	f.Unknown = unknownKeys(data)
	if f.Profiles == nil {
		f.Profiles = map[string]Profile{}
	}
	return f, nil
}

// unknownKeys lists the keys of data that File has no field for.
func unknownKeys(data []byte) []string {
	var strict *toml.StrictMissingError
	if !errors.As(toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&File{}), &strict) {
		return nil
	}
	var out []string
	for _, e := range strict.Errors {
		if k := strings.Join(e.Key(), "."); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// Save writes the file with mode 0600 (directory 0700), atomically.
func Save(path string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := toml.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Get returns a profile key's value.
func (p Profile) Get(key string) (string, error) {
	switch key {
	case "api_url":
		return p.APIURL, nil
	case "api_key":
		return p.APIKey, nil
	case "domain":
		return p.Domain, nil
	case "default_template":
		return p.DefaultTemplate, nil
	case "web_url":
		return p.WebURL, nil
	}
	return "", fmt.Errorf("unknown config key %q (known: %s)", key, strings.Join(Keys, ", "))
}

// Set sets a profile key.
func (p *Profile) Set(key, val string) error {
	switch key {
	case "api_url":
		p.APIURL = val
	case "api_key":
		p.APIKey = val
	case "domain":
		p.Domain = val
	case "default_template":
		p.DefaultTemplate = val
	case "web_url":
		p.WebURL = val
	default:
		return fmt.Errorf("unknown config key %q (known: %s)", key, strings.Join(Keys, ", "))
	}
	return nil
}

// ProfileNames returns the sorted profile names.
func (f *File) ProfileNames() []string {
	names := make([]string, 0, len(f.Profiles))
	for n := range f.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Settings are the resolved values a command uses.
type Settings struct {
	Profile    string
	APIURL     string
	APIKey     string
	Domain     string
	SandboxURL string // envd URL override (E2B_SANDBOX_URL), for local testing
	Template   string
	WebURL     string // dashboard origin

	// Browser sign-in (profile auth = "session"); used when no API key is set.
	Session         bool
	CredentialStore string
	Org             string
	Email           string

	// KeySource is where APIKey came from: "flag", the environment
	// variable's name, "profile", or "" when there is no key.
	KeySource string
	// ForeignAPIVar / ForeignWebVar / ForeignSandboxVar / ForeignDomainVar
	// name the E2B_* variable (E2B_DOMAIN, E2B_API_URL, E2B_SANDBOX_URL) that
	// alone moved the API URL / dashboard origin / sandbox URL / domain off
	// what this profile would otherwise use and off the public Anona Compute
	// host. Empty when no such variable did. See CredentialRefusal.
	ForeignAPIVar     string
	ForeignWebVar     string
	ForeignSandboxVar string
	ForeignDomainVar  string
	// E2BKeyVar is set when the key comes from E2B_API_KEY, an ANONA_*
	// variable chose the API host, and the user's own E2B_DOMAIN, E2B_API_URL
	// or E2B_SANDBOX_URL (named here) points at a different host that is not
	// Anona Compute's: that key belongs to that host, so it is not sent to the
	// Anona one. E2BKeyHost is where the E2B_* variable points; E2BKeyDecider
	// is the ANONA_* variable that chose the API host. See CredentialRefusal.
	E2BKeyVar     string
	E2BKeyHost    string
	E2BKeyDecider string
	// anonaKeys are the Anona key variables set (ANONA_COMPUTE_API_KEY, and
	// ANONA_API_KEY when it holds a compute key), for a refusal's advice.
	anonaKeys []string
	// HomeWebURL is the dashboard origin without the E2B_* host variables:
	// where a browser login was exchanged, so where its cached token is
	// keyed. logout clears both.
	HomeWebURL string
}

// Flags are the global flag values; empty means unset.
type Flags struct {
	Profile string
	APIURL  string
	APIKey  string
	WebURL  string
}

// Resolve applies, in order: flags, ANONA_COMPUTE_*, ANONA_*, E2B_*, the
// profile, then defaults. Every Anona Compute client uses this order.
//
// E2B_* are what the E2B SDKs read. ANONA_* are shared with other Anona
// products, which is why ANONA_API_KEY is filtered (below).
//
// Domain: ANONA_COMPUTE_DOMAIN, ANONA_DOMAIN, E2B_DOMAIN, then the profile.
// API URL: --api-url, ANONA_COMPUTE_API_URL, ANONA_API_URL, E2B_API_URL,
// profile api_url, then https://api.<domain> (the SDK's own fallback). A
// domain from the environment outranks the profile, so when one is set and no
// flag or environment variable gives an API URL, the URL is derived from that
// domain and the profile's api_url is not used.
// API key: --api-key, ANONA_COMPUTE_API_KEY, ANONA_API_KEY only when it holds
// an Anona Compute key (ac_... or e2b_..., as the Anona SDKs accept; other
// values belong to another Anona product), E2B_API_KEY, profile api_key.
// Dashboard: --web-url, ANONA_COMPUTE_WEB_URL, profile web_url (skipped when
// a domain comes from the environment, as api_url is), https://<domain>.
func Resolve(f *File, fl Flags, getenv func(string) string) Settings {
	s := resolve(f, fl, getenv)
	// The same resolution without the E2B_* host variables: what the
	// profile (or the Anona default) would use. A host that only those
	// variables chose may belong to another provider (the E2B SDK reads the
	// same names), so an Anona credential must not follow it there.
	alt := resolve(f, fl, func(k string) string {
		for _, h := range foreignHostEnv {
			if k == h {
				return ""
			}
		}
		return getenv(k)
	})
	if NormalizeURL(s.APIURL) != NormalizeURL(alt.APIURL) && !IsPublicURL(s.APIURL, "api."+DefaultDomain) {
		s.ForeignAPIVar = "E2B_DOMAIN"
		if v := getenv("E2B_API_URL"); v != "" && v == s.APIURL {
			s.ForeignAPIVar = "E2B_API_URL"
		}
	}
	s.HomeWebURL = alt.WebURL
	if NormalizeURL(s.WebURL) != NormalizeURL(alt.WebURL) && !IsPublicURL(s.WebURL, DefaultDomain) {
		s.ForeignWebVar = "E2B_DOMAIN"
	}
	// There is no fixed public sandbox URL (each sandbox has its own host,
	// envd.URL), so no exemption applies here.
	if s.SandboxURL != "" && NormalizeURL(s.SandboxURL) != NormalizeURL(alt.SandboxURL) {
		s.ForeignSandboxVar = "E2B_SANDBOX_URL"
	}
	if normHost(s.Domain) != normHost(alt.Domain) && normHost(s.Domain) != DefaultDomain {
		s.ForeignDomainVar = "E2B_DOMAIN"
	}
	for i, n := range apiKeyEnv.vars {
		if strings.HasPrefix(n, "ANONA_") && apiKeyEnv.value(getenv, i) != "" {
			s.anonaKeys = append(s.anonaKeys, n)
		}
	}
	if s.KeySource == "E2B_API_KEY" {
		s.mirror(f, fl, getenv)
	}
	return s
}

// mirror sets E2BKeyVar: the key comes from E2B_API_KEY and an ANONA_*
// variable chose the API host, while the user's E2B_* host variable names a
// different, non-Anona host. The Python and TypeScript SDKs refuse the same
// setups (sdk/testdata/gen_settings_precedence.py).
func (s *Settings) mirror(f *File, fl Flags, getenv func(string) string) {
	decider := hostDecider(fl, getenv)
	if !strings.HasPrefix(decider, "ANONA_") {
		return // no ANONA_* variable chose the host
	}
	s.E2BKeyDecider = decider
	theirs := resolve(f, fl, hideEnv(getenv, anonaHostEnv))
	none := resolve(f, fl, hideEnv(getenv, append(append([]string{}, anonaHostEnv...), foreignHostEnv...)))
	if NormalizeURL(theirs.APIURL) != NormalizeURL(none.APIURL) &&
		NormalizeURL(theirs.APIURL) != NormalizeURL(s.APIURL) && !isAnonaURL(theirs.APIURL) {
		s.E2BKeyVar, s.E2BKeyHost = "E2B_DOMAIN", theirs.APIURL
		if blank(getenv("E2B_API_URL")) == "" {
			return
		}
		s.E2BKeyVar = "E2B_API_URL"
		return
	}
	if sb := blank(getenv("E2B_SANDBOX_URL")); sb != "" && s.SandboxURL == sb && !isAnonaURL(sb) {
		s.E2BKeyVar, s.E2BKeyHost = "E2B_SANDBOX_URL", sb
	}
}

// hostDecider is the variable that chose the API URL, or "" when a flag, the
// profile or the default did. An API URL variable outranks every domain
// variable, as in resolve.
func hostDecider(fl Flags, getenv func(string) string) string {
	if fl.APIURL != "" {
		return ""
	}
	for _, e := range []envSetting{apiURLEnv, domainEnv} {
		for i, n := range e.vars {
			if e.value(getenv, i) != "" {
				return n
			}
		}
	}
	return ""
}

// Outranking names the environment variables that give an API key or API URL
// other than profile name's own, and so are used instead of the profile's. A
// key or URL given by a flag is not counted.
func Outranking(f *File, name string, fl Flags, getenv func(string) string) []string {
	var out []string
	if v := KeyVar(fl, getenv); v != "" && firstEnv(getenv, apiKeyEnv) != f.Profiles[name].APIKey {
		out = append(out, v)
	}
	if v := hostDecider(fl, getenv); v != "" {
		hidden := append(append([]string{}, apiURLEnv.vars...), domainEnv.vars...)
		if NormalizeURL(resolve(f, fl, getenv).APIURL) != NormalizeURL(resolve(f, fl, hideEnv(getenv, hidden)).APIURL) {
			out = append(out, v)
		}
	}
	return out
}

// KeyVar is the environment variable the API key comes from, or "" when a
// flag gives it or no variable does.
func KeyVar(fl Flags, getenv func(string) string) string {
	if fl.APIKey != "" {
		return ""
	}
	for i, n := range apiKeyEnv.vars {
		if apiKeyEnv.value(getenv, i) != "" {
			return n
		}
	}
	return ""
}

// anonaHostEnv are the ANONA_* variables that choose the API host.
var anonaHostEnv = []string{"ANONA_COMPUTE_API_URL", "ANONA_API_URL", "ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN"}

func hideEnv(getenv func(string) string, hidden []string) func(string) string {
	return func(k string) string {
		for _, h := range hidden {
			if k == h {
				return ""
			}
		}
		return getenv(k)
	}
}

// isAnonaURL reports whether raw is the public Anona Compute host or its API
// host, over https on the default port.
func isAnonaURL(raw string) bool {
	return IsPublicURL(raw, DefaultDomain) || IsPublicURL(raw, "api."+DefaultDomain)
}

// blank is v, or "" when v is empty or only whitespace (which counts as unset).
func blank(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return v
}

// foreignHostEnv are the variables that can point the CLI at another
// provider's host: the E2B SDK's own names, which a shell set up for E2B
// itself carries. ANONA_* and ANONA_COMPUTE_* host variables are Anona
// settings and are trusted with Anona credentials.
var foreignHostEnv = []string{"E2B_DOMAIN", "E2B_API_URL", "E2B_SANDBOX_URL"}

// normHost lowercases a host name and drops surrounding space and a
// trailing dot.
func normHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// NormalizeURL reduces a URL to scheme://host:port, lowercased, with the
// default port made explicit and a trailing dot dropped from the host; path,
// query and user info are dropped. Two URLs that normalise the same reach
// the same server. A value that does not parse as an absolute URL is
// returned trimmed and lowercased, so it only matches itself.
func NormalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.ToLower(raw)
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(normHost(u.Hostname()), port)
}

// IsPublicURL reports whether raw is https on host's default port, exactly:
// a longer host, other port, other scheme or user info pointing elsewhere
// is not it.
func IsPublicURL(raw, host string) bool {
	return NormalizeURL(raw) == "https://"+net.JoinHostPort(host, "443")
}

// anonaCredential names the credential in use when it is an Anona one (the
// saved api_key or browser login, or ANONA_COMPUTE_API_KEY or ANONA_API_KEY),
// for a refusal message; "" for E2B_API_KEY, --api-key or no credential.
func (s Settings) anonaCredential() string {
	switch s.KeySource {
	case "profile":
		return "your saved anona-compute API key"
	case "ANONA_COMPUTE_API_KEY", "ANONA_API_KEY":
		return "your " + s.KeySource
	case "":
		if s.Session {
			return "your saved anona-compute browser login"
		}
	}
	return ""
}

// keyHint is how to use the other host on purpose: with that host's key in
// E2B_API_KEY and every Anona key variable unset (unsetting only the one in
// use would promote the next, refused again), or with --api-key.
func (s Settings) keyHint() string {
	if strings.HasPrefix(s.KeySource, "ANONA_") {
		return "To use that host, put its key in E2B_API_KEY and unset " + joinAnd(s.anonaKeys) + ", or pass --api-key"
	}
	return "To use that host, put its key in E2B_API_KEY or pass --api-key"
}

// stayOnAnona is what keeps the request on Anona Compute when variable v
// alone chose the host: unsetting v, or a setting that ranks above it.
// ANONA_COMPUTE_DOMAIN does not rank above an API URL variable, so it is
// offered only against E2B_DOMAIN.
func stayOnAnona(v string, session bool) string {
	switch v {
	case "E2B_API_URL":
		if session {
			return "unset E2B_API_URL, or set ANONA_COMPUTE_API_URL to your Anona Compute API URL"
		}
		return "unset E2B_API_URL, or set ANONA_COMPUTE_API_URL (or pass --api-url) to your Anona Compute API URL"
	case "E2B_DOMAIN":
		if session {
			// --api-url moves only the API host: a browser login is
			// exchanged at the dashboard origin first.
			return "unset E2B_DOMAIN, or set ANONA_COMPUTE_DOMAIN to your Anona Compute domain"
		}
		return "unset E2B_DOMAIN, or set ANONA_COMPUTE_DOMAIN to your Anona Compute domain (or pass --api-url)"
	}
	return "unset " + v
}

// CredentialRefusal is the reason not to send the credential in use to the
// resolved API URL or dashboard origin, or "" when it may be sent. It
// refuses when that credential is an Anona one (anonaCredential) and an
// E2B_* variable alone chose the host it would go to (other than the public
// Anona Compute host). --api-key and --api-url are always allowed.
//
// The mirror: it also refuses E2B_API_KEY when an ANONA_* variable chose the
// host and the user's E2B_DOMAIN, E2B_API_URL or E2B_SANDBOX_URL points at a
// different host that is not Anona Compute's (E2BKeyVar). E2B_SANDBOX_URL
// counts here too, not only in SandboxRefusal: it says the key belongs to
// that provider, so API calls such as list must not carry it to the Anona
// host either. E2B_API_KEY with an ANONA_* host and no such variable is a
// normal setup and allowed.
func (s Settings) CredentialRefusal() string {
	if s.E2BKeyVar != "" {
		return s.e2bKeyRefusal()
	}
	cred := s.anonaCredential()
	var v, host string
	switch {
	case cred == "":
		return ""
	case s.KeySource == "" && s.ForeignWebVar != "":
		// A browser login is exchanged at the dashboard first.
		v, host = s.ForeignWebVar, s.WebURL
	case s.ForeignAPIVar != "":
		v, host = s.ForeignAPIVar, s.APIURL
	default:
		return ""
	}
	return fmt.Sprintf("%s points at %s, which may be another provider's host; refusing to send %s there. "+
		"%s. To stay on Anona Compute, %s",
		v, host, cred, s.keyHint(), stayOnAnona(v, s.KeySource == ""))
}

// e2bKeyRefusal is the refusal for E2BKeyVar: E2B_API_KEY belongs to the host
// the E2B_* variable names, not the Anona one an ANONA_* variable chose.
func (s Settings) e2bKeyRefusal() string {
	return fmt.Sprintf("%s points at %s, so E2B_API_KEY looks like that provider's key; refusing to send it to %s that %s chose. "+
		"To use Anona Compute, put your Anona Compute key in ANONA_COMPUTE_API_KEY (or pass --api-key), or unset %s. "+
		"To use %s's host, unset %s",
		s.E2BKeyVar, s.E2BKeyHost, s.APIURL, s.E2BKeyDecider, s.E2BKeyVar, s.E2BKeyVar, s.E2BKeyDecider)
}

// SandboxRefusal is the reason not to call the sandbox's envd at base, or ""
// when it may be called. A call carries the sandbox's access token, the
// commands and the files, all obtained with the credential in use; with an
// Anona credential they must not go to a host only E2B_SANDBOX_URL chose, or
// one built from a domain only E2B_DOMAIN chose (when the API named none:
// apiDomain false).
func (s Settings) SandboxRefusal(base string, apiDomain bool) string {
	if s.E2BKeyVar == "E2B_SANDBOX_URL" && s.SandboxURL != "" {
		return s.e2bKeyRefusal()
	}
	cred := s.anonaCredential()
	var v string
	switch {
	case cred == "":
		return ""
	case s.SandboxURL != "":
		v = s.ForeignSandboxVar
	case !apiDomain:
		v = s.ForeignDomainVar
	}
	if v == "" {
		return ""
	}
	// The ANONA_COMPUTE_* name that ranks above v, for a non-default Anona host.
	above := "ANONA_COMPUTE_SANDBOX_URL"
	if v == "E2B_DOMAIN" {
		above = "ANONA_COMPUTE_DOMAIN"
	}
	return fmt.Sprintf("%s points at %s, which may be another provider's host; refusing to send an Anona sandbox's access token, commands and files there while %s is in use. "+
		"Unset %s, or set %s to point anona-compute at another Anona Compute host",
		v, base, strings.TrimPrefix(cred, "your "), v, above)
}

func resolve(f *File, fl Flags, getenv func(string) string) Settings {
	name := first(fl.Profile, getenv("ANONA_COMPUTE_PROFILE"), DefaultProfile)
	p := f.Profiles[name]
	s := Settings{Profile: name}
	envDomain := firstEnv(getenv, domainEnv)
	s.Domain = first(envDomain, p.Domain, DefaultDomain)
	profileURL := p.APIURL
	if envDomain != "" {
		profileURL = ""
	}
	s.APIURL = first(fl.APIURL, firstEnv(getenv, apiURLEnv), profileURL, "https://api."+s.Domain)
	s.APIKey = first(fl.APIKey, firstEnv(getenv, apiKeyEnv), p.APIKey)
	switch {
	case fl.APIKey != "":
		s.KeySource = "flag"
	case s.APIKey == "":
	case firstEnv(getenv, apiKeyEnv) != "":
		for i, n := range apiKeyEnv.vars {
			if apiKeyEnv.value(getenv, i) != "" {
				s.KeySource = n
				break
			}
		}
	default:
		s.KeySource = "profile"
	}
	s.SandboxURL = firstEnv(getenv, sandboxURLEnv)
	s.Template = first(p.DefaultTemplate, "base")
	// Like api_url, the profile's web_url gives way to a domain from the
	// environment.
	profileWeb := p.WebURL
	if envDomain != "" {
		profileWeb = ""
	}
	s.WebURL = strings.TrimRight(first(fl.WebURL, getenv("ANONA_COMPUTE_WEB_URL"), profileWeb, "https://"+s.Domain), "/")
	s.Session = p.Auth == AuthSession
	s.CredentialStore, s.Org, s.Email = p.CredentialStore, p.Org, p.Email
	return s
}

// envSetting is one setting that several environment variables can give, in
// precedence order.
type envSetting struct {
	name string
	vars []string
}

var (
	apiKeyEnv     = envSetting{name: "API key", vars: []string{"ANONA_COMPUTE_API_KEY", "ANONA_API_KEY", "E2B_API_KEY"}}
	apiURLEnv     = envSetting{name: "API URL", vars: []string{"ANONA_COMPUTE_API_URL", "ANONA_API_URL", "E2B_API_URL"}}
	domainEnv     = envSetting{name: "domain", vars: []string{"ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"}}
	sandboxURLEnv = envSetting{name: "sandbox URL", vars: []string{"ANONA_COMPUTE_SANDBOX_URL", "E2B_SANDBOX_URL"}}
)

// value is what variable i contributes to the setting. ANONA_API_KEY counts
// only when it holds an Anona Compute key (computeKey); the other names are
// Anona Compute's or E2B's own and count whatever they hold. An empty or
// whitespace-only value counts as unset, and a domain is trimmed, as in the
// SDKs.
func (e envSetting) value(getenv func(string) string, i int) string {
	v := blank(getenv(e.vars[i]))
	switch {
	case e.vars[i] == "ANONA_API_KEY":
		v = computeKey(v)
	case e.name == "domain":
		v = strings.TrimSpace(v)
	}
	return v
}

func firstEnv(getenv func(string) string, e envSetting) string {
	for i := range e.vars {
		if v := e.value(getenv, i); v != "" {
			return v
		}
	}
	return ""
}

// Conflict is two or more environment variables giving one setting different
// values. It never carries the values themselves, which may be secrets.
type Conflict struct {
	Setting string   // "API key", "API URL", "domain", "sandbox URL"
	Used    string   // the variable whose value is used
	Ignored []string // the variables set to a different value, which lose
}

// String is the one-line description, without values.
func (c Conflict) String() string {
	return fmt.Sprintf("%s: %s are set to different values; using %s, ignoring %s",
		c.Setting, joinAnd(append([]string{c.Used}, c.Ignored...)), c.Used, joinAnd(c.Ignored))
}

// Conflicts lists the settings that two environment variables give different
// values, in a fixed order, at most one per setting. A variable with the same
// value as the one used is not a conflict, nor is one that does not count
// (an ANONA_API_KEY that is not an Anona Compute key). A setting given by a
// flag is skipped: the flag wins, so no variable is used.
func Conflicts(fl Flags, getenv func(string) string) []Conflict {
	var out []Conflict
	for _, e := range []envSetting{apiKeyEnv, apiURLEnv, domainEnv, sandboxURLEnv} {
		if (e.name == "API key" && fl.APIKey != "") || (e.name == "API URL" && fl.APIURL != "") {
			continue
		}
		c := Conflict{Setting: e.name}
		var used string
		for i, name := range e.vars {
			v := e.value(getenv, i)
			switch {
			case v == "":
			case c.Used == "":
				c.Used, used = name, v
			case v != used:
				c.Ignored = append(c.Ignored, name)
			}
		}
		if len(c.Ignored) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func joinAnd(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func computeKey(k string) string {
	if strings.HasPrefix(k, "e2b_") || strings.HasPrefix(k, "ac_") {
		return k
	}
	return ""
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
