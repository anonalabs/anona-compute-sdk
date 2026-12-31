// Package mcpserver exposes Anona Compute to AI agents as a Model Context
// Protocol server (github.com/modelcontextprotocol/go-sdk). Every call goes
// through the gateway with the CLI's own credential, so the gateway's
// tenant, role and API key scope checks apply unchanged; the server adds no
// access of its own. Viewer sessions (and --read-only) get the read-only
// tools only.
package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/envd"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/jsoncase"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/logtext"
)

// SSHConfig is what get_ssh_config returns.
type SSHConfig struct {
	Host           string `json:"host" jsonschema:"ssh host name to use (ssh <host>)"`
	User           string `json:"user" jsonschema:"login user inside the sandbox"`
	Config         string `json:"config" jsonschema:"ssh_config block; append it to ~/.ssh/config or pass it with ssh -F"`
	Command        string `json:"command" jsonschema:"one-off command that opens a shell without editing ssh_config"`
	ExpiresAt      string `json:"expires_at" jsonschema:"when the SSH certificate in the config expires (call again to renew)"`
	IdentityFile   string `json:"identity_file"`
	CertificateFle string `json:"certificate_file"`
}

// Config wires the server to the CLI.
type Config struct {
	API *api.Client
	// Envd returns an envd client for a running sandbox.
	Envd func(id, accessToken, envdVersion string, domain *string, user string) *envd.Client
	// Whoami describes the credential (shown by the whoami tool).
	Whoami func(ctx context.Context) (map[string]any, error)
	// SSH signs a certificate and returns an ssh_config block; nil hides
	// the tool.
	SSH func(ctx context.Context, id string) (*SSHConfig, error)
	// ReadOnly registers only the tools that do not change sandboxes.
	ReadOnly bool
	// Runners registers runners_status, runners_jobs and runners_job. Runners is hidden until
	// launch, so the CLI sets it only when ANONA_ENABLE_RUNNERS=1 (cli.runnersEnabled).
	Runners bool
	Version string
}

type server struct {
	cfg   Config
	procs procs
}

// New builds the MCP server.
func New(cfg Config) *mcp.Server {
	s := &server{cfg: cfg, procs: procs{m: map[string]*proc{}}}
	instructions := `Anona Compute runs E2B-compatible microVM sandboxes. Create a sandbox (create_sandbox), run commands in it (run_command, start_process + read_process_output), move files (write_file, read_file, list_files) and kill it when done (kill_sandbox): sandboxes cost money while they run. Sandbox IDs come from create_sandbox or list_sandboxes. Every call uses the signed-in Anona account and is checked by the Anona Compute API.`
	if cfg.ReadOnly {
		instructions += " This session is read-only (viewer role or --read-only): only listing and inspecting sandboxes is available."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "anona-compute", Title: "Anona Compute", Version: cfg.Version},
		&mcp.ServerOptions{Instructions: instructions})
	s.register(srv)
	return srv
}

func ptr[T any](v T) *T { return &v }

var (
	readOnly    = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	additive    = &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(true)}
	idempotent  = &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)}
	destructive = &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)}
)

func annotate(a *mcp.ToolAnnotations, title string) *mcp.ToolAnnotations {
	c := *a
	c.Title = title
	return &c
}

// schema infers T's input schema and lets mod add enums and bounds.
func schema[T any](mod func(props map[string]*jsonschema.Schema)) *jsonschema.Schema {
	sc, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	if mod != nil {
		mod(sc.Properties)
	}
	return sc
}

func enum(vals ...string) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func fptr(f float64) *float64 { return &f }
func iptr(i int) *int         { return &i }

// addTool is mcp.AddTool with the gateway's request ID kept on a failed
// call: the SDK reports a handler's error as its Error() text, which leaves
// the ID out, and it is what support needs to find the request.
func addTool[In, Out any](srv *mcp.Server, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(srv, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := h(ctx, req, in)
		var apiErr *api.Error
		if err != nil && errors.As(err, &apiErr) && apiErr.RequestID != "" {
			err = fmt.Errorf("%w (request %s)", err, apiErr.RequestID)
		}
		return res, out, err
	})
}

func (s *server) register(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name:        "whoami",
		Description: "Show the Anona account this server acts as: user, organization and role for a browser login, or the masked API key. Use it to check which organization new sandboxes will belong to.",
		Annotations: annotate(readOnly, "Who am I"),
	}, s.whoami)
	addTool(srv, &mcp.Tool{
		Name:        "list_sandboxes",
		Description: "List the organization's sandboxes with their state (running or paused), template, start time, end time and metadata.",
		Annotations: annotate(readOnly, "List sandboxes"),
		InputSchema: schema[listIn](func(p map[string]*jsonschema.Schema) {
			p["state"].Enum = enum("running", "paused", "all")
			p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(100)
		}),
	}, s.listSandboxes)
	addTool(srv, &mcp.Tool{
		Name:        "get_sandbox",
		Description: "Get one sandbox: state, template, CPU and memory, start and end time (end_at absent means no time limit) and metadata.",
		Annotations: annotate(readOnly, "Get sandbox"),
	}, s.getSandbox)
	addTool(srv, &mcp.Tool{
		Name: "get_live_view_url",
		Description: "Mint a short-lived live-view link to watch a sandbox in a browser: mode desktop (the desktop template's screen), dom (a browser agent's page) or terminal (a new shell; needs control). " +
			"control=true lets the viewer type and click; viewers can only get view links. Share the URL with the user; the token is in the URL fragment and expires after ttl_seconds.",
		Annotations: annotate(readOnly, "Live view URL"),
		InputSchema: schema[viewIn](func(p map[string]*jsonschema.Schema) {
			p["mode"].Enum = enum("desktop", "dom", "terminal")
			p["ttl_seconds"].Minimum, p["ttl_seconds"].Maximum = fptr(30), fptr(600)
		}),
	}, s.liveView)
	addTool(srv, &mcp.Tool{
		Name:        "list_snapshots",
		Description: "List the team's named snapshots, snapshot_id, names, the sandbox it was taken of, status (uploading, ready or lost), size and creation time. Pass sandbox_id to see only the snapshots taken of one sandbox. Use it to find a snapshot_id or name for rollback_sandbox. Changes nothing.",
		Annotations: annotate(readOnly, "List snapshots"),
	}, s.listSnapshots)
	addTool(srv, &mcp.Tool{
		Name:        "list_templates",
		Description: "List the templates a sandbox can start from: the platform's built-in templates (base, python, node, code-interpreter, desktop and the other standard ones; builtin is true) and the organization's own (built with `anona-compute template build` or the E2B SDK's Template.build; builtin is false): name, template ID, build status (ready, building, waiting or error), and the CPU and memory the template was built with, which are not the size a sandbox gets: start_size, when present, is the size a sandbox from it starts at without a size on your plan; required_size, when present instead, is the smallest size it needs, which your plan does not have, so create_sandbox would be refused; when neither is present the size depends on the plan (the smallest size that meets the template's minimum). Pass a template name to create_sandbox to start a sandbox from it.",
		Annotations: annotate(readOnly, "List templates"),
	}, s.listTemplates)
	addTool(srv, &mcp.Tool{
		Name: "get_sandbox_logs",
		Description: "Read a sandbox's log, newest last. By default it is the platform's own record of what was done to the sandbox through the API " +
			"(commands started and their exit codes, files read and written), kept outside the sandbox so nothing inside it can alter it. " +
			"source=sandbox reads the sandbox's own log instead (envd's record of commands started and ended, not what they printed), and source=all both; " +
			"those lines come back marked source=sandbox because code inside the sandbox can rewrite or forge them. " +
			"level filters by minimum severity (default info; debug adds envd's own chatter), search keeps only lines containing that text.",
		Annotations: annotate(readOnly, "Sandbox logs"),
		InputSchema: schema[logsIn](func(p map[string]*jsonschema.Schema) {
			p["level"].Enum = enum("debug", "info", "warn", "error")
			p["source"].Enum = enum("platform", "sandbox", "all")
			p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(1000)
		}),
	}, s.getLogs)
	addTool(srv, &mcp.Tool{
		Name: "get_sandbox_metrics",
		Description: "Read a running sandbox's CPU, memory and disk use, measured inside the sandbox by its own envd: the latest sample plus the samples Anona Compute has kept. " +
			"Use it to see whether a sandbox is out of memory or disk before blaming the program.",
		Annotations: annotate(readOnly, "Sandbox metrics"),
	}, s.getMetrics)
	addTool(srv, &mcp.Tool{
		Name: "get_usage",
		Description: "Get the organization's usage and cost for a billing period (default the current month): meters with quantities and amounts in USD, " +
			"totals (rated, not yet rated, due) with a projection for the current month, what Free includes (used and left) where it is reported, and the most expensive sandboxes. " +
			"The projection (totals.projected_usd) is not reliable in the first 3 days of a month, so do not quote it as an expected bill then. Dates and billing periods are UTC. " +
			"Any role may read it; an API key needs the usage:read scope.",
		Annotations: annotate(readOnly, "Usage and cost"),
		InputSchema: schema[usageIn](func(p map[string]*jsonschema.Schema) {
			p["period"].Pattern = `^(current|\d{4}-\d{2})$`
		}),
	}, s.getUsage)
	if s.cfg.Runners {
		s.registerRunners(srv)
	}
	s.registerHelp(srv)
	if s.cfg.ReadOnly {
		return
	}
	s.registerWrite(srv)
}

// registerRunners adds the three read-only Anona Runners tools (beta, hidden until launch: Config.Runners).
func (s *server) registerRunners(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name:        "runners_status",
		Description: "Anona Runners (beta): whether this workspace can run GitHub Actions jobs on Anona sandboxes, linked GitHub organizations, and the runs-on labels to use.",
		Annotations: annotate(readOnly, "Runners status"),
	}, s.runnersStatus)
	addTool(srv, &mcp.Tool{
		Name:        "runners_jobs",
		Description: "Anona Runners (beta): list recent GitHub Actions jobs taken by Anona Runners, newest first, with status, label, size, sandbox ID and the GitHub URL. Filter by repo (owner/name) or status.",
		Annotations: annotate(readOnly, "Runner jobs"),
		InputSchema: schema[runnersJobsIn](func(p map[string]*jsonschema.Schema) {
			p["status"].Enum = enum(runnerStatuses...)
			p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(500)
		}),
	}, s.runnersJobs)
	addTool(srv, &mcp.Tool{
		Name:        "runners_job",
		Description: "Anona Runners (beta): get one runner job by ID (from runners_jobs): status, reason, conclusion, sandbox ID, GitHub URL, capacity (spot or on-demand) and, for an interrupted job, its automatic re-run.",
		Annotations: annotate(readOnly, "Runner job"),
	}, s.runnersJob)
}

// registerHelp adds the help request tools. They are on for every team; a team with them turned off gets
// api.HelpNotOnMessage from the gateway's 404. Marking a request done is deliberately not a tool: it is the
// person's answer, and an agent must not give it for them.
func (s *server) registerHelp(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name:        "help_request_status",
		Description: "Check a help request raised with request_help: status is open (still waiting for a person), done (a person finished; carry on) or timed_out (nobody answered). wait_seconds (0 to 50) holds the call open until the status changes or that time passes; call it again while the status is open.",
		Annotations: annotate(readOnly, "Help request status"),
		InputSchema: schema[helpStatusIn](func(p map[string]*jsonschema.Schema) {
			p["wait_seconds"].Minimum, p["wait_seconds"].Maximum = fptr(0), fptr(50)
		}),
	}, s.helpStatus)
	if s.cfg.ReadOnly {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "request_help",
		Description: "Ask a person for help on a sandbox when you reach a step only a person can do: a login or password, an MFA or one-time code, a CAPTCHA, a payment or any irreversible step, or anything that needs a person's approval before you go on. Do not guess or work around it. The team is told and a person can open the sandbox's desktop. Returns a request_id; then call help_request_status with it until it is done or timed_out. Never type, or ask the person for, a password or code in chat or in the message: they enter it themselves in the live view. On timed_out, stop and report that you are blocked.",
		Annotations: annotate(additive, "Ask a person for help"),
		InputSchema: schema[helpRaiseIn](func(p map[string]*jsonschema.Schema) {
			// The gateway's limits (helprequests.MaxReason, MaxMessage, MinTimeout, MaxTimeout).
			p["reason"].MinLength, p["reason"].MaxLength = iptr(1), iptr(120)
			p["message"].MaxLength = iptr(2000)
			p["timeout_seconds"].Minimum, p["timeout_seconds"].Maximum = fptr(30), fptr(14400)
		}),
	}, s.helpRaise)
}

// registerWrite adds the tools that change sandboxes, which a read-only session does not get.
func (s *server) registerWrite(srv *mcp.Server) {

	addTool(srv, &mcp.Tool{
		Name: "create_sandbox",
		Description: "Create and start a new sandbox (a microVM) and return its sandbox_id. Templates: base (Ubuntu with bash, git, curl), python, node, code-interpreter, desktop (XFCE desktop for computer use), agent-desktop (the desktop plus the coding-agent CLIs), android (the desktop plus an Android 15 device driven over adb or in a desktop window, size medium or larger), android-headless (an Android 15 device driven over adb, no desktop, with the coding-agent CLIs, size medium or larger), pi (the Pi coding agent, headless), or a custom template. " +
			"size picks the vCPU, memory and disk (small, medium, large or xl); without it the sandbox runs at the smallest size that meets the template's minimum. " +
			"tailscale joins it to the team's tailnet (Tailscale must be connected for the team). " +
			"timeout_seconds is the lifetime (default 300); -1 means no time limit (the sandbox runs until killed). idle_pause_minutes pauses it after that many idle minutes (0: never); omitted, the platform's default applies. Kill sandboxes you no longer need. " +
			"If a call fails saying its outcome is unknown, call again with the same arguments and the idempotency_key the error names: that returns the sandbox if it started, instead of a new one.",
		Annotations: annotate(additive, "Create sandbox"),
		InputSchema: schema[createIn](func(p map[string]*jsonschema.Schema) {
			p["timeout_seconds"].Minimum = fptr(-1)
			p["size"].Enum = enum("small", "medium", "large", "xl")
		}),
	}, s.createSandbox)
	addTool(srv, &mcp.Tool{
		Name:        "kill_sandbox",
		Description: "Kill a sandbox and delete it with all its files and processes. This cannot be undone; only call it for sandboxes you created or were asked to kill.",
		Annotations: annotate(destructive, "Kill sandbox"),
	}, s.killSandbox)
	addTool(srv, &mcp.Tool{
		Name:        "pause_sandbox",
		Description: "Pause a running sandbox: its memory and files are saved and it stops using CPU. resume_sandbox continues it where it left off. Running commands are frozen, not ended.",
		Annotations: annotate(idempotent, "Pause sandbox"),
	}, s.pauseSandbox)
	addTool(srv, &mcp.Tool{
		Name:        "resume_sandbox",
		Description: "Resume a paused sandbox (a running one is returned unchanged) so that it ends no sooner than timeout_seconds from now; a later deadline it already had is kept (default 300, -1 for no time limit).",
		Annotations: annotate(idempotent, "Resume sandbox"),
		InputSchema: schema[resumeIn](func(p map[string]*jsonschema.Schema) { p["timeout_seconds"].Minimum = fptr(-1) }),
	}, s.resumeSandbox)
	addTool(srv, &mcp.Tool{
		Name:        "extend_sandbox",
		Description: "Set a running sandbox to end timeout_seconds from now (it can shorten as well as extend the lifetime); -1 removes the time limit.",
		Annotations: annotate(idempotent, "Extend sandbox lifetime"),
		InputSchema: schema[extendIn](func(p map[string]*jsonschema.Schema) { p["timeout_seconds"].Minimum = fptr(-1) }),
	}, s.extendSandbox)
	addTool(srv, &mcp.Tool{
		Name: "fork_sandbox",
		Description: "Fork a running sandbox: checkpoint it with its memory and start count new sandboxes from that checkpoint (default 1, at most 20). Each fork continues from the same running state in its own sandbox. " +
			"This starts new billed sandboxes: every fork costs like a created sandbox until it ends or you kill it, and each one counts against the plan's sandbox limits. The source keeps running. " +
			"timeout_seconds is each fork's lifetime (default 300; -1 for no time limit). " +
			"The result has one entry per fork, and an entry is either a sandbox (sandbox_id) or an error, so a fork can partly succeed: check failed and each entry's error. If a call fails saying its outcome is unknown, call again with the same arguments and the idempotency_key the error names to get the same forks instead of new ones.",
		Annotations: annotate(additive, "Fork sandbox"),
		InputSchema: schema[forkIn](func(p map[string]*jsonschema.Schema) {
			p["count"].Minimum, p["count"].Maximum = fptr(1), fptr(20)
			p["timeout_seconds"].Minimum = fptr(-1)
		}),
	}, s.forkSandbox)
	addTool(srv, &mcp.Tool{
		Name: "snapshot_sandbox",
		Description: "Take a snapshot of a running sandbox: its memory and disk are saved and it keeps running. The snapshot outlives the sandbox and appears in list_snapshots; rollback_sandbox returns this sandbox to it. " +
			"Snapshots count against the plan's paused-sandbox limit together with paused sandboxes, and their storage is billed like a paused sandbox's. On the Free plan a snapshot is kept 14 days; on paid plans until deleted. " +
			"name is optional and can be used in place of the snapshot ID. Snapshot names are team-wide: taking a snapshot under a name that is already in use moves the name to the new snapshot and DELETES the earlier snapshot of that name, which cannot be undone, so run list_snapshots first and pick an unused name unless replacing is the intent. " +
			"The call is not retried once sent; if the answer is lost, run list_snapshots before taking another. A status of uploading means the snapshot is not yet complete.",
		Annotations: annotate(destructive, "Snapshot sandbox"),
	}, s.snapshotSandbox)
	addTool(srv, &mcp.Tool{
		Name: "rollback_sandbox",
		Description: "Roll a running sandbox back to a snapshot taken of it (snapshot_sandbox; find IDs and names with list_snapshots). This REPLACES the sandbox's current state: files written after the snapshot are gone, and the processes running now are replaced by those running then. " +
			"The sandbox keeps its ID, address and deadline. Commands and processes you started through this server (start_process) are disconnected; start them again afterwards. " +
			"The state from just before the rollback is saved first; if the rollback fails partway the error names that save as a snapshot, and it is deleted when the rollback succeeds. " +
			"Only a running sandbox, and only one of its own snapshots, can be rolled back. To use another sandbox's snapshot, create a new sandbox from it instead.",
		Annotations: annotate(destructive, "Roll back sandbox"),
	}, s.rollbackSandbox)
	addTool(srv, &mcp.Tool{
		Name: "run_command",
		Description: "Run a shell command in a running sandbox and wait for it to finish (bash -l -c <command>). Returns stdout, stderr and the exit code. " +
			"The command is stopped after timeout_seconds (default 60, max 3600) and timed_out is set. For servers or long jobs use start_process instead. Output over 256 KiB per stream keeps only the end.",
		Annotations: annotate(additive, "Run command"),
		InputSchema: schema[runIn](func(p map[string]*jsonschema.Schema) {
			p["timeout_seconds"].Minimum, p["timeout_seconds"].Maximum = fptr(1), fptr(3600)
		}),
	}, s.runCommand)
	addTool(srv, &mcp.Tool{
		Name: "start_process",
		Description: "Start a long-running command in the background (a dev server, a build, a watcher) and return its pid at once. " +
			"Read its output with read_process_output and stop it with kill_process. Output is collected by this MCP server while it runs (last 4 MiB per stream).",
		Annotations: annotate(additive, "Start background process"),
	}, s.startProcess)
	addTool(srv, &mcp.Tool{
		Name: "read_process_output",
		Description: "Read new output of a process started with start_process. Pass back the stdout_offset and stderr_offset from the previous call to get only what is new. " +
			"wait_seconds (max 60) waits for new output or for the process to exit. Returns running, and exit_code once it has exited.",
		Annotations: annotate(readOnly, "Read process output"),
		InputSchema: schema[readProcIn](func(p map[string]*jsonschema.Schema) {
			p["wait_seconds"].Minimum, p["wait_seconds"].Maximum = fptr(0), fptr(60)
			p["max_bytes"].Minimum, p["max_bytes"].Maximum = fptr(1), fptr(1<<20)
		}),
	}, s.readProcess)
	addTool(srv, &mcp.Tool{
		Name:        "kill_process",
		Description: "Stop a process in a sandbox by pid: SIGTERM (default, lets it clean up) or SIGKILL.",
		Annotations: annotate(destructive, "Kill process"),
		InputSchema: schema[killProcIn](func(p map[string]*jsonschema.Schema) { p["signal"].Enum = enum("SIGTERM", "SIGKILL") }),
	}, s.killProcess)
	addTool(srv, &mcp.Tool{
		Name:        "read_file",
		Description: "Read a file from a running sandbox. Text comes back as is; binary files (or encoding=base64) come back base64 encoded. max_bytes defaults to 1 MiB (max 10 MiB).",
		Annotations: annotate(readOnly, "Read file"),
		InputSchema: schema[readFileIn](func(p map[string]*jsonschema.Schema) {
			p["encoding"].Enum = enum("text", "base64")
			p["max_bytes"].Minimum, p["max_bytes"].Maximum = fptr(1), fptr(10<<20)
		}),
	}, s.readFile)
	addTool(srv, &mcp.Tool{
		Name:        "write_file",
		Description: "Write a file in a running sandbox, creating parent directories and replacing an existing file. content is text, or base64 with encoding=base64 for binary data.",
		Annotations: annotate(&mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)}, "Write file"),
		InputSchema: schema[writeFileIn](func(p map[string]*jsonschema.Schema) { p["encoding"].Enum = enum("text", "base64") }),
	}, s.writeFile)
	addTool(srv, &mcp.Tool{
		Name:        "list_files",
		Description: "List a directory in a running sandbox: name, path, type (file, dir, symlink), size, permissions and modification time. depth 1 (default) lists only the directory itself.",
		Annotations: annotate(readOnly, "List files"),
		InputSchema: schema[listFilesIn](func(p map[string]*jsonschema.Schema) { p["depth"].Minimum, p["depth"].Maximum = fptr(1), fptr(5) }),
	}, s.listFiles)
	addTool(srv, &mcp.Tool{
		Name:        "desktop_screenshot",
		Description: "Take a PNG screenshot of a desktop sandbox's X display (desktop template, after the desktop was started, for example by the e2b-desktop SDK or Xvfb). Fails clearly when no X display is running.",
		Annotations: annotate(readOnly, "Desktop screenshot"),
	}, s.screenshot)
	addTool(srv, &mcp.Tool{
		Name: "get_preview_url",
		Description: "Make a shareable browser link to one port of a running sandbox, for example a dev server or web app the agent started on port 3000. " +
			"Anyone with the URL can open that port (only that port) until it expires after ttl_seconds (default 3600, max 86400); envd's port 49983 cannot be shared. Give the URL to the user.",
		Annotations: annotate(additive, "Preview URL"),
		InputSchema: schema[previewIn](func(p map[string]*jsonschema.Schema) {
			p["port"].Minimum, p["port"].Maximum = fptr(1), fptr(65535)
			p["ttl_seconds"].Minimum, p["ttl_seconds"].Maximum = fptr(60), fptr(86400)
		}),
	}, s.preview)
	if s.cfg.SSH != nil {
		addTool(srv, &mcp.Tool{
			Name: "get_ssh_config",
			Description: "Prepare SSH access to a sandbox from this machine: signs a 10-minute certificate for a local key and returns an ssh_config block plus a one-off ssh command. " +
				"scp, rsync and editors (VS Code Remote-SSH) work with the config. The sandbox template must run sshd (base and desktop do).",
			Annotations: annotate(additive, "SSH config"),
		}, s.ssh)
	}
}

// ---- inputs and outputs ----

type idIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID, from create_sandbox or list_sandboxes"`
}

type listIn struct {
	State    string            `json:"state,omitempty" jsonschema:"which sandboxes: running, paused or all (default all)"`
	Metadata map[string]string `json:"metadata,omitempty" jsonschema:"only sandboxes whose metadata has all of these key/value pairs"`
	Limit    int               `json:"limit,omitempty" jsonschema:"at most this many sandboxes, 1 to 100 (default 100)"`
	Cursor   string            `json:"cursor,omitempty" jsonschema:"the next_cursor of the previous page, to get the next one; leave out for the first page"`
}

type sandboxOut struct {
	SandboxID   string               `json:"sandbox_id"`
	Name        string               `json:"name,omitempty" jsonschema:"the sandbox's name, when it has one"`
	TemplateID  string               `json:"template_id"`
	Alias       string               `json:"alias,omitempty"`
	State       string               `json:"state" jsonschema:"running or paused"`
	StartedAt   string               `json:"started_at"`
	EndAt       *string              `json:"end_at,omitempty" jsonschema:"when the sandbox ends; absent means no time limit"`
	CPUCount    int32                `json:"cpu_count"`
	MemoryMB    int32                `json:"memory_mb"`
	DiskSizeMB  int32                `json:"disk_size_mb,omitempty"`
	Size        string               `json:"size,omitempty" jsonschema:"small, medium, large or xl"`
	EnvdVersion string               `json:"envd_version,omitempty"`
	Metadata    map[string]string    `json:"metadata,omitempty"`
	Tailscale   *api.TailscaleStatus `json:"tailscale,omitempty" jsonschema:"tailnet membership: state joining, joined, failed or off, with ip and hostname once joined and error when failed"`
}

type listOut struct {
	Sandboxes  []sandboxOut `json:"sandboxes"`
	More       bool         `json:"more" jsonschema:"true when more sandboxes exist than were returned"`
	NextCursor string       `json:"next_cursor,omitempty" jsonschema:"pass as cursor to get the next page; present when more is true"`
}

type templateOut struct {
	TemplateID   string        `json:"template_id"`
	Names        []string      `json:"names" jsonschema:"names to pass as create_sandbox's template"`
	Status       string        `json:"status" jsonschema:"newest build: ready, building, waiting or error"`
	Phase        string        `json:"phase,omitempty" jsonschema:"newest build's pipeline step (queued, building, pushing, registering, ready, failed)"`
	CPUCount     int           `json:"cpu_count" jsonschema:"vCPUs the template was built with: its minimum for one the organization built, not the size a sandbox gets (see start_size)"`
	MemoryMB     int           `json:"memory_mb" jsonschema:"memory in MiB the template was built with: its minimum for one the organization built, not the size a sandbox gets (see start_size)"`
	StartSize    *startSizeOut `json:"start_size,omitempty" jsonschema:"the size a sandbox from this template starts at when create_sandbox is given no size, on the caller's plan; absent when that create would be refused (see required_size) or the server does not state it"`
	RequiredSize *startSizeOut `json:"required_size,omitempty" jsonschema:"set instead of start_size when the caller's plan has no size this template fits, so create_sandbox would be refused: the smallest size it needs"`
	Builds       int           `json:"builds"`
	UpdatedAt    string        `json:"updated_at"`
	Builtin      bool          `json:"builtin" jsonschema:"true for a platform template available to every organization, false for one the organization built"`
	Description  string        `json:"description,omitempty" jsonschema:"what a built-in template is for"`
}

type startSizeOut struct {
	Name       string `json:"name,omitempty" jsonschema:"size name (small, medium, large or xl); absent when the plan starts the template at its own size"`
	CPUCount   int    `json:"cpu_count"`
	MemoryMB   int    `json:"memory_mb"`
	DiskSizeMB int    `json:"disk_size_mb"`
}

func startSizeOf(s *api.StartSize) *startSizeOut {
	if s == nil {
		return nil
	}
	return &startSizeOut{Name: s.Name, CPUCount: s.CPUCount, MemoryMB: s.MemoryMB, DiskSizeMB: s.DiskSizeMB}
}

type listTemplatesOut struct {
	Templates []templateOut `json:"templates"`
}

func (s *server) listTemplates(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, listTemplatesOut, error) {
	ts, err := s.cfg.API.ListTemplates(ctx)
	if err != nil {
		return nil, listTemplatesOut{}, err
	}
	out := listTemplatesOut{Templates: []templateOut{}}
	// Built-in templates come from the gateway's template catalog, the same
	// source as `anona-compute template list --all`. A gateway without the
	// catalog answers 404; then only the organization's own are listed.
	cat, err := s.cfg.API.TemplateCatalog(ctx)
	if err != nil && api.StatusOf(err) != http.StatusNotFound {
		return nil, listTemplatesOut{}, err
	}
	if err == nil && cat != nil {
		status := "ready"
		if cat.Engine != nil && !cat.Engine.Verified {
			status = "unverified"
		}
		for _, e := range cat.Templates {
			if !e.Public {
				continue
			}
			names := e.Aliases
			if len(names) == 0 {
				names = []string{e.TemplateID}
			}
			b := templateOut{TemplateID: e.TemplateID, Names: names, Status: status, Builtin: true, Description: e.Description,
				StartSize: startSizeOf(e.StartSize), RequiredSize: startSizeOf(e.RequiredSize)} // only as the catalog states them; never derived
			if e.CPUCount != nil {
				b.CPUCount = *e.CPUCount
			}
			if e.MemoryMB != nil {
				b.MemoryMB = *e.MemoryMB
			}
			out.Templates = append(out.Templates, b)
		}
	}
	for _, t := range ts {
		names := t.Names
		if names == nil {
			names = []string{}
		}
		out.Templates = append(out.Templates, templateOut{TemplateID: t.TemplateID, Names: names, Status: t.BuildStatus, Phase: t.Phase,
			CPUCount: t.CPUCount, MemoryMB: t.MemoryMB, StartSize: startSizeOf(t.StartSize), RequiredSize: startSizeOf(t.RequiredSize), Builds: t.BuildCount, UpdatedAt: t.UpdatedAt.UTC().Format(time.RFC3339)})
	}
	return nil, out, nil
}

type viewIn struct {
	SandboxID  string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	Mode       string `json:"mode,omitempty" jsonschema:"desktop (default), dom or terminal"`
	Control    bool   `json:"control,omitempty" jsonschema:"allow input (keyboard and mouse); needs a role that may change sandboxes"`
	TTLSeconds int    `json:"ttl_seconds,omitempty" jsonschema:"link lifetime in seconds, 30 to 600 (default 600)"`
}

type previewIn struct {
	SandboxID  string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	Port       int    `json:"port" jsonschema:"the sandbox port to share, for example 3000"`
	TTLSeconds int    `json:"ttl_seconds,omitempty" jsonschema:"link lifetime in seconds, 60 to 86400 (default 3600)"`
}

type previewOut struct {
	URL       string `json:"url" jsonschema:"open this URL in a browser"`
	Port      int    `json:"port"`
	ExpiresAt string `json:"expires_at"`
}

type viewOut struct {
	URL       string `json:"url" jsonschema:"open this URL in a browser"`
	ExpiresAt string `json:"expires_at"`
	Scope     string `json:"scope" jsonschema:"view or control"`
	Channel   string `json:"channel"`
}

type createIn struct {
	Template         string            `json:"template,omitempty" jsonschema:"template ID or alias (default base)"`
	Size             string            `json:"size,omitempty" jsonschema:"sandbox size: small (1 vCPU, 2 GiB, 10 GiB disk), medium (2, 4 GiB, 20 GiB), large (4, 8 GiB, 40 GiB) or xl (8, 16 GiB, 80 GiB); default: the smallest size that meets the template's minimum (small for base, medium for desktop, agent-desktop and android). A size below the template's minimum or above the plan's largest is refused"`
	TimeoutSeconds   *int32            `json:"timeout_seconds,omitempty" jsonschema:"lifetime in seconds (default 300); -1 for no time limit"`
	Internet         *bool             `json:"internet,omitempty" jsonschema:"allow outbound internet access (default true). Not allowed when template is a snapshot id (snap_...): that sandbox keeps the snapshot's network policy"`
	AutoPause        bool              `json:"auto_pause,omitempty" jsonschema:"pause instead of kill when the lifetime runs out"`
	IdlePauseMinutes *int              `json:"idle_pause_minutes,omitempty" jsonschema:"pause the sandbox after this many minutes with nothing using it (1 to 10080); 0 turns it off; omitted, the platform's default applies. Unrelated to the lifetime"`
	Metadata         map[string]string `json:"metadata,omitempty" jsonschema:"labels to find the sandbox by later (list_sandboxes metadata filter)"`
	EnvVars          map[string]string `json:"env_vars,omitempty" jsonschema:"environment variables for every command in the sandbox"`
	Tailscale        bool              `json:"tailscale,omitempty" jsonschema:"join the sandbox to the team's tailnet (needs Tailscale connected for the team; get_sandbox then reports tailscale.state, ip and hostname)"`
	IdempotencyKey   string            `json:"idempotency_key,omitempty" jsonschema:"only to retry a call whose outcome was unknown: its idempotency_key, sent again with the same arguments, returns that call's sandbox instead of a new one. Omitted, a new key is used"`
}

type createOut struct {
	SandboxID   string `json:"sandbox_id"`
	TemplateID  string `json:"template_id"`
	EnvdVersion string `json:"envd_version"`
	// Warnings are the gateway's egress policy warnings.
	Warnings []string `json:"warnings,omitempty" jsonschema:"what was changed or dropped from the network settings asked for"`
	// IdempotencyKey is the key the create was sent with.
	IdempotencyKey string `json:"idempotency_key" jsonschema:"the idempotency key this call was sent with"`
}

type forkIn struct {
	SandboxID      string `json:"sandbox_id" jsonschema:"the running sandbox to fork"`
	Count          int    `json:"count,omitempty" jsonschema:"how many forks to start, 1 to 20 (default 1)"`
	TimeoutSeconds *int32 `json:"timeout_seconds,omitempty" jsonschema:"each fork's lifetime in seconds (default 300); -1 for no time limit"`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"only to retry a call whose outcome was unknown: its idempotency_key, sent again with the same arguments, returns that call's forks instead of new ones. Omitted, a new key is used"`
}

type forkEntry struct {
	SandboxID  string `json:"sandbox_id,omitempty" jsonschema:"the new sandbox, when this fork started"`
	TemplateID string `json:"template_id,omitempty"`
	Error      string `json:"error,omitempty" jsonschema:"why this fork failed; set instead of sandbox_id"`
	ErrorCode  int32  `json:"error_code,omitempty" jsonschema:"the HTTP-style status of the failure"`
}

type forkOut struct {
	Source string      `json:"source_sandbox_id"`
	Forks  []forkEntry `json:"forks" jsonschema:"one entry per requested fork, in order"`
	Failed int         `json:"failed" jsonschema:"how many forks failed; the others are running and billed"`
	// IdempotencyKey is the key the fork was sent with.
	IdempotencyKey string `json:"idempotency_key" jsonschema:"the idempotency key this call was sent with"`
}

type snapshotIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the running sandbox to snapshot"`
	Name      string `json:"name,omitempty" jsonschema:"a team-wide name for the snapshot, usable in place of its ID; if the name is already in use, the earlier snapshot of that name is deleted"`
}

type snapshotOut struct {
	SnapshotID      string   `json:"snapshot_id"`
	Names           []string `json:"names"`
	SourceSandboxID string   `json:"source_sandbox_id,omitempty"`
	TemplateID      string   `json:"template_id,omitempty"`
	Status          string   `json:"status,omitempty" jsonschema:"uploading, ready or lost (lost: no longer restorable)"`
	Size            string   `json:"size,omitempty"`
	CPUCount        int      `json:"cpu_count,omitempty"`
	MemoryMB        int      `json:"memory_mb,omitempty"`
	DiskSizeMB      int      `json:"disk_size_mb,omitempty"`
	SizeBytes       *int64   `json:"size_bytes"`
	CreatedAt       string   `json:"created_at"`
}

type listSnapshotsIn struct {
	SandboxID string `json:"sandbox_id,omitempty" jsonschema:"only the snapshots taken of this sandbox; leave out for all of the team's"`
}

type listSnapshotsOut struct {
	Snapshots []snapshotOut `json:"snapshots"`
}

type rollbackIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the running sandbox to roll back"`
	Snapshot  string `json:"snapshot" jsonschema:"snapshot ID or name, of a snapshot taken of this sandbox"`
}

type rollbackOut struct {
	SandboxID  string `json:"sandbox_id"`
	SnapshotID string `json:"snapshot_id"`
	Status     string `json:"status"`
}

type resumeIn struct {
	SandboxID      string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	TimeoutSeconds *int32 `json:"timeout_seconds,omitempty" jsonschema:"new lifetime from now in seconds (default 300); -1 for no time limit"`
}

type extendIn struct {
	SandboxID      string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	TimeoutSeconds int32  `json:"timeout_seconds" jsonschema:"seconds from now until the sandbox ends; -1 for no time limit"`
}

type statusOut struct {
	SandboxID string `json:"sandbox_id"`
	Status    string `json:"status"`
}

type runIn struct {
	SandboxID      string            `json:"sandbox_id" jsonschema:"the sandbox ID (must be running)"`
	Command        string            `json:"command" jsonschema:"shell command; runs as /bin/bash -l -c <command>"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory (default the user's home)"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"extra environment variables"`
	User           string            `json:"user,omitempty" jsonschema:"user to run as (default the sandbox's default user; root is allowed)"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty" jsonschema:"stop the command after this many seconds (default 60)"`
}

type runOut struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code" jsonschema:"the command's exit status; -1 when it was killed or timed out"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty" jsonschema:"output was longer than 256 KiB and only the end is shown"`
	DurationMs int64  `json:"duration_ms"`
}

type startIn struct {
	SandboxID string            `json:"sandbox_id" jsonschema:"the sandbox ID (must be running)"`
	Command   string            `json:"command" jsonschema:"shell command; runs as /bin/bash -l -c <command>"`
	Cwd       string            `json:"cwd,omitempty" jsonschema:"working directory"`
	Env       map[string]string `json:"env,omitempty" jsonschema:"extra environment variables"`
	User      string            `json:"user,omitempty" jsonschema:"user to run as"`
}

type startOut struct {
	SandboxID string `json:"sandbox_id"`
	PID       uint32 `json:"pid"`
}

type readProcIn struct {
	SandboxID    string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	PID          uint32 `json:"pid" jsonschema:"pid from start_process"`
	StdoutOffset int64  `json:"stdout_offset,omitempty" jsonschema:"read stdout from this byte offset (the stdout_offset of the previous call)"`
	StderrOffset int64  `json:"stderr_offset,omitempty" jsonschema:"read stderr from this byte offset"`
	WaitSeconds  int    `json:"wait_seconds,omitempty" jsonschema:"wait up to this long for new output or exit (default 0)"`
	MaxBytes     int    `json:"max_bytes,omitempty" jsonschema:"at most this many bytes per stream (default 65536)"`
}

type readProcOut struct {
	PID          uint32 `json:"pid"`
	Command      string `json:"command"`
	Running      bool   `json:"running"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Error        string `json:"error,omitempty"`
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	StdoutOffset int64  `json:"stdout_offset" jsonschema:"pass this back to read only newer stdout"`
	StderrOffset int64  `json:"stderr_offset" jsonschema:"pass this back to read only newer stderr"`
	MoreOutput   bool   `json:"more_output,omitempty" jsonschema:"more output is buffered than max_bytes; call again"`
	DroppedBytes int64  `json:"dropped_bytes,omitempty" jsonschema:"output older than the 4 MiB buffer that is gone"`
}

type killProcIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID"`
	PID       uint32 `json:"pid" jsonschema:"process ID"`
	Signal    string `json:"signal,omitempty" jsonschema:"SIGTERM (default) or SIGKILL"`
}

type readFileIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID (must be running)"`
	Path      string `json:"path" jsonschema:"absolute path, or relative to the user's home"`
	Encoding  string `json:"encoding,omitempty" jsonschema:"text (default; falls back to base64 for binary data) or base64"`
	MaxBytes  int64  `json:"max_bytes,omitempty" jsonschema:"refuse files larger than this (default 1048576)"`
	User      string `json:"user,omitempty" jsonschema:"read as this user"`
}

type readFileOut struct {
	Path     string `json:"path"`
	Size     int    `json:"size"`
	Encoding string `json:"encoding" jsonschema:"text or base64"`
	Content  string `json:"content"`
}

type writeFileIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID (must be running)"`
	Path      string `json:"path" jsonschema:"absolute path, or relative to the user's home"`
	Content   string `json:"content" jsonschema:"file content"`
	Encoding  string `json:"encoding,omitempty" jsonschema:"text (default) or base64"`
	User      string `json:"user,omitempty" jsonschema:"write as this user (owner of the file)"`
}

type writeFileOut struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

type listFilesIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID (must be running)"`
	Path      string `json:"path" jsonschema:"directory to list"`
	Depth     uint32 `json:"depth,omitempty" jsonschema:"how many levels deep (default 1)"`
	User      string `json:"user,omitempty" jsonschema:"list as this user"`
}

type fileEntry struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	Type          string `json:"type" jsonschema:"file, dir, symlink or unknown"`
	Size          int64  `json:"size"`
	Permissions   string `json:"permissions,omitempty"`
	Owner         string `json:"owner,omitempty"`
	ModifiedTime  string `json:"modified_time,omitempty"`
	SymlinkTarget string `json:"symlink_target,omitempty"`
}

type listFilesOut struct {
	Path    string      `json:"path"`
	Entries []fileEntry `json:"entries"`
}

type screenshotIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID (desktop template, running)"`
	Display   string `json:"display,omitempty" jsonschema:"X display (default :0, what the e2b-desktop SDK uses)"`
}

type logsIn struct {
	SandboxID string `json:"sandbox_id" jsonschema:"the sandbox ID, from create_sandbox or list_sandboxes"`
	Limit     int    `json:"limit,omitempty" jsonschema:"how many lines, 1 to 1000 (default 100, the newest ones)"`
	Level     string `json:"level,omitempty" jsonschema:"minimum level: debug, info (default), warn or error"`
	Search    string `json:"search,omitempty" jsonschema:"only lines containing this text (case-sensitive)"`
	Source    string `json:"source,omitempty" jsonschema:"platform (default): what was done to the sandbox through the API, recorded outside it; sandbox: the sandbox's own log, which code inside it can edit or forge; all: both"`
}

type logLine struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	Stream    string `json:"stream,omitempty" jsonschema:"stdout or stderr when the line came from a process"`
	Source    string `json:"source,omitempty" jsonschema:"platform: recorded by Anona Compute outside the sandbox; sandbox: reported by the sandbox itself, untrusted"`
}

type logsOut struct {
	SandboxID string    `json:"sandbox_id"`
	Lines     []logLine `json:"lines" jsonschema:"oldest first"`
	Truncated bool      `json:"truncated" jsonschema:"true when older lines were left out by the limit"`
}

type metricsOut struct {
	SandboxID  string  `json:"sandbox_id"`
	TakenAt    string  `json:"taken_at"`
	CPUCount   int     `json:"cpu_count"`
	CPUUsedPct float64 `json:"cpu_used_pct"`
	MemUsed    int64   `json:"mem_used_bytes"`
	MemTotal   int64   `json:"mem_total_bytes"`
	DiskUsed   int64   `json:"disk_used_bytes"`
	DiskTotal  int64   `json:"disk_total_bytes"`
	Samples    int     `json:"samples" jsonschema:"how many samples Anona Compute has kept for this sandbox"`
}

type usageIn struct {
	Period       string `json:"period,omitempty" jsonschema:"billing period: current (default) or YYYY-MM"`
	IncludeDaily bool   `json:"include_daily,omitempty" jsonschema:"also return the per-day breakdown"`
}

var runnerStatuses = []string{"queued", "dispatching", "dispatched", "running", "completed", "refused", "failed", "cancelled"}

type runnersJobsIn struct {
	Repo   string `json:"repo,omitempty" jsonschema:"only jobs of this repository (owner/name)"`
	Status string `json:"status,omitempty" jsonschema:"only jobs in this state"`
	Limit  *int   `json:"limit,omitempty" jsonschema:"how many jobs to return (1-500, default 20)"`
}

type runnersJobIn struct {
	ID string `json:"id" jsonschema:"the runner job ID, from runners_jobs"`
}

type runnersStatusOut struct {
	Eligible      bool                     `json:"eligible"`
	Reason        string                   `json:"reason"`
	AllowedSizes  []string                 `json:"allowedSizes"`
	Installations []api.RunnerInstallation `json:"installations"`
	RunsOn        []string                 `json:"runsOn" jsonschema:"runs-on lines to put in a workflow, one per allowed size"`
}

type runnersJobsOut struct {
	Jobs []api.RunnerJob `json:"jobs"`
}

type helpRaiseIn struct {
	SandboxID      string `json:"sandbox_id" jsonschema:"the sandbox the agent is working in"`
	Reason         string `json:"reason" jsonschema:"short reason, at most 120 characters, e.g. login needed"`
	Message        string `json:"message,omitempty" jsonschema:"what the person needs to know, at most 2000 characters"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"how long the request stays open, 30 to 14400 seconds (default 900)"`
}

type helpStatusIn struct {
	SandboxID   string `json:"sandbox_id"`
	RequestID   string `json:"request_id" jsonschema:"the request_id request_help returned"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"hold the call open until the status changes, at most 50"`
}

type helpOut struct {
	RequestID   string `json:"request_id"`
	Status      string `json:"status" jsonschema:"open, done or timed_out"`
	Reason      string `json:"reason"`
	ExpiresAt   string `json:"expires_at"`
	LiveViewURL string `json:"live_view_url,omitempty" jsonschema:"opens the sandbox's desktop for a person; share it only with whoever should help"`
}

func helpOutOf(r *api.HelpRequest) helpOut {
	return helpOut{RequestID: r.ID, Status: r.Status, Reason: r.Reason, ExpiresAt: r.ExpiresAt.UTC().Format(time.RFC3339), LiveViewURL: r.LiveViewURL}
}

// ---- handlers ----

func (s *server) helpRaise(ctx context.Context, _ *mcp.CallToolRequest, in helpRaiseIn) (*mcp.CallToolResult, helpOut, error) {
	r, err := s.cfg.API.RaiseHelp(ctx, in.SandboxID, in.Reason, in.Message, in.TimeoutSeconds)
	if err != nil {
		return nil, helpOut{}, err
	}
	return nil, helpOutOf(r), nil
}

func (s *server) helpStatus(ctx context.Context, _ *mcp.CallToolRequest, in helpStatusIn) (*mcp.CallToolResult, helpOut, error) {
	if in.WaitSeconds < 0 || in.WaitSeconds > 50 {
		return nil, helpOut{}, fmt.Errorf("wait_seconds must be between 0 and 50")
	}
	r, err := s.cfg.API.GetHelp(ctx, in.SandboxID, in.RequestID, in.WaitSeconds)
	if err != nil {
		return nil, helpOut{}, err
	}
	return nil, helpOutOf(r), nil
}

func (s *server) runnersStatus(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, runnersStatusOut, error) {
	r, err := s.cfg.API.ListRunnerInstallations(ctx)
	if err != nil {
		return nil, runnersStatusOut{}, err
	}
	out := runnersStatusOut{Eligible: r.Eligible, Reason: r.Reason, AllowedSizes: r.AllowedSizes,
		Installations: r.Installations, RunsOn: []string{}}
	if out.AllowedSizes == nil {
		out.AllowedSizes = []string{}
	}
	if out.Installations == nil {
		out.Installations = []api.RunnerInstallation{}
	}
	if r.Eligible {
		for _, sz := range r.AllowedSizes {
			out.RunsOn = append(out.RunsOn, "runs-on: anona-"+sz)
		}
	}
	return nil, out, nil
}

func (s *server) runnersJobs(ctx context.Context, _ *mcp.CallToolRequest, in runnersJobsIn) (*mcp.CallToolResult, runnersJobsOut, error) {
	limit := 20
	if in.Limit != nil {
		limit = *in.Limit
	}
	if limit < 1 || limit > 500 {
		return nil, runnersJobsOut{}, fmt.Errorf("limit must be between 1 and 500")
	}
	if in.Status != "" && !slices.Contains(runnerStatuses, in.Status) {
		return nil, runnersJobsOut{}, fmt.Errorf("status must be one of %s", strings.Join(runnerStatuses, ", "))
	}
	jobs, _, err := s.cfg.API.ListRunnerJobs(ctx, in.Repo, in.Status, limit, "")
	if err != nil {
		return nil, runnersJobsOut{}, err
	}
	if jobs == nil {
		jobs = []api.RunnerJob{}
	}
	return nil, runnersJobsOut{Jobs: jobs}, nil
}

func (s *server) runnersJob(ctx context.Context, _ *mcp.CallToolRequest, in runnersJobIn) (*mcp.CallToolResult, *api.RunnerJob, error) {
	j, err := s.cfg.API.GetRunnerJob(ctx, in.ID)
	if err != nil {
		return nil, nil, err
	}
	return nil, j, nil
}

// getLogs reads the newest lines, then hands them back oldest first, the
// order a reader expects.
func (s *server) getLogs(ctx context.Context, _ *mcp.CallToolRequest, in logsIn) (*mcp.CallToolResult, logsOut, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 100
	}
	entries, err := s.cfg.API.LogsBackward(ctx, in.SandboxID, api.LogsParams{Limit: limit, Level: in.Level, Search: in.Search, Source: in.Source})
	if err != nil {
		return nil, logsOut{}, err
	}
	out := logsOut{SandboxID: in.SandboxID, Lines: make([]logLine, 0, len(entries)), Truncated: len(entries) == limit}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		out.Lines = append(out.Lines, logLine{Timestamp: e.Timestamp.UTC().Format(time.RFC3339Nano),
			Level: logtext.Escape(e.Level), Message: logtext.Escape(e.Message), Stream: e.Fields["stream"], Source: e.Fields["source"]})
	}
	return nil, out, nil
}

func (s *server) getMetrics(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, metricsOut, error) {
	samples, err := s.cfg.API.Metrics(ctx, in.SandboxID, 0, 0)
	if err != nil {
		return nil, metricsOut{}, err
	}
	out := metricsOut{SandboxID: in.SandboxID, Samples: len(samples)}
	if len(samples) == 0 {
		return nil, out, nil
	}
	m := samples[len(samples)-1]
	out.TakenAt = m.Timestamp.UTC().Format(time.RFC3339)
	out.CPUCount, out.CPUUsedPct = m.CPUCount, m.CPUUsedPct
	out.MemUsed, out.MemTotal = m.MemUsed, m.MemTotal
	out.DiskUsed, out.DiskTotal = m.DiskUsed, m.DiskTotal
	return nil, out, nil
}

func (s *server) getUsage(ctx context.Context, _ *mcp.CallToolRequest, in usageIn) (*mcp.CallToolResult, map[string]any, error) {
	u, err := s.cfg.API.Usage(ctx, in.Period)
	if err != nil {
		return nil, nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(u.Raw, &doc); err != nil {
		return nil, nil, err
	}
	// The gateway's document is camelCase; every tool result is snake_case,
	// the same keys as `anona-compute usage --json`.
	out, _ := jsoncase.Value(doc).(map[string]any)
	if !in.IncludeDaily {
		delete(out, "daily")
	}
	return nil, out, nil
}

func (s *server) whoami(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, map[string]any, error) {
	if s.cfg.Whoami == nil {
		return nil, map[string]any{}, nil
	}
	w, err := s.cfg.Whoami(ctx)
	if err != nil {
		return nil, nil, err
	}
	w["read_only"] = s.cfg.ReadOnly
	return nil, w, nil
}

func timeStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// endStr hides the far-future end time the gateway reports for sandboxes
// without a time limit.
func endStr(t time.Time) *string {
	if t.IsZero() || t.Year() >= 9000 {
		return nil
	}
	s := timeStr(t)
	return &s
}

func (s *server) listSandboxes(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
	p := api.ListParams{Metadata: in.Metadata, Limit: in.Limit, NextToken: in.Cursor}
	switch in.State {
	case "", "all":
		p.States = []string{"running", "paused"}
	case "running", "paused":
		p.States = []string{in.State}
	default:
		return nil, listOut{}, fmt.Errorf("state must be running, paused or all")
	}
	if p.Limit == 0 {
		p.Limit = 100
	}
	if p.Limit < 0 || p.Limit > 100 {
		return nil, listOut{}, fmt.Errorf("limit must be between 1 and 100")
	}
	sbs, next, err := s.cfg.API.ListSandboxes(ctx, p)
	if err != nil {
		return nil, listOut{}, err
	}
	out := listOut{Sandboxes: []sandboxOut{}, More: next != "", NextCursor: next}
	for _, sb := range sbs {
		out.Sandboxes = append(out.Sandboxes, sandboxOut{SandboxID: sb.SandboxID, Name: sb.Metadata[api.MetaName], Size: sb.Size, TemplateID: sb.TemplateID, Alias: sb.Alias, State: sb.State,
			StartedAt: timeStr(sb.StartedAt), EndAt: endStr(sb.EndAt), CPUCount: sb.CPUCount, MemoryMB: sb.MemoryMB, DiskSizeMB: sb.DiskSizeMB,
			EnvdVersion: sb.EnvdVersion, Metadata: sb.Metadata})
	}
	return nil, out, nil
}

func detailOut(d *api.SandboxDetail) sandboxOut {
	return sandboxOut{SandboxID: d.SandboxID, Name: d.Metadata[api.MetaName], Size: d.Size, TemplateID: d.TemplateID, Alias: d.Alias, State: d.State, StartedAt: timeStr(d.StartedAt),
		EndAt: endStr(d.EndAt), CPUCount: d.CPUCount, MemoryMB: d.MemoryMB, DiskSizeMB: d.DiskSizeMB,
		EnvdVersion: d.EnvdVersion, Metadata: d.Metadata, Tailscale: d.Tailscale}
}

func (s *server) getSandbox(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, sandboxOut, error) {
	d, err := s.cfg.API.GetSandbox(ctx, in.SandboxID)
	if err != nil {
		return nil, sandboxOut{}, err
	}
	return nil, detailOut(d), nil
}

var viewChannels = map[string]string{"desktop": "desktop", "dom": "dom", "terminal": "pty"}

func (s *server) liveView(ctx context.Context, _ *mcp.CallToolRequest, in viewIn) (*mcp.CallToolResult, viewOut, error) {
	mode := in.Mode
	if mode == "" {
		mode = "desktop"
	}
	ch, ok := viewChannels[mode]
	if !ok {
		return nil, viewOut{}, errors.New("mode must be desktop, dom or terminal")
	}
	scope := "view"
	if in.Control {
		if s.cfg.ReadOnly {
			return nil, viewOut{}, errors.New("this session is read-only: only view links (control=false)")
		}
		scope = "control"
	}
	if mode == "terminal" && scope != "control" {
		return nil, viewOut{}, errors.New("terminal mode opens a shell and needs control=true")
	}
	ttl := in.TTLSeconds
	if ttl == 0 {
		ttl = 600
	}
	tok, err := s.cfg.API.MintViewerToken(ctx, in.SandboxID, api.ViewerTokenRequest{Scope: scope, Channels: []string{ch}, TTLSeconds: ttl})
	if err != nil {
		return nil, viewOut{}, err
	}
	return nil, viewOut{URL: tok.EmbedURL, ExpiresAt: tok.ExpiresAt, Scope: scope, Channel: ch}, nil
}

func (s *server) preview(ctx context.Context, _ *mcp.CallToolRequest, in previewIn) (*mcp.CallToolResult, previewOut, error) {
	l, err := s.cfg.API.MintPreviewLink(ctx, in.SandboxID, in.Port, in.TTLSeconds)
	if err != nil {
		return nil, previewOut{}, err
	}
	return nil, previewOut{URL: l.URL, Port: l.Port, ExpiresAt: l.ExpiresAt}, nil
}

func (s *server) createSandbox(ctx context.Context, _ *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, createOut, error) {
	if in.Internet != nil && *in.Internet && strings.HasPrefix(in.Template, "snap_") {
		// The server ignores a bare internet: true on a create from a
		// snapshot (older E2B SDKs send it on every create), so passing it
		// would do nothing. Say so instead of dropping it silently.
		return nil, createOut{}, errors.New("internet: true has no effect when creating from a snapshot: the sandbox keeps the snapshot's network policy. " +
			"Leave internet out, or change the policy after start")
	}
	req := api.NewSandboxV2{TemplateID: in.Template, Size: in.Size, Timeout: in.TimeoutSeconds, AllowInternetAccess: in.Internet, Metadata: in.Metadata, EnvVars: in.EnvVars}
	if req.TemplateID == "" {
		req.TemplateID = "base"
	}
	if in.Tailscale {
		t := true
		req.Tailscale = &t
	}
	if in.AutoPause {
		req.AutoPause = &api.AutoPause{On: true}
	}
	if in.IdlePauseMinutes != nil {
		if *in.IdlePauseMinutes < 0 || *in.IdlePauseMinutes > api.MaxIdlePauseMinutes {
			return nil, createOut{}, fmt.Errorf("idle_pause_minutes must be 0 (off) to %d", api.MaxIdlePauseMinutes)
		}
		switch {
		case *in.IdlePauseMinutes == 0 && req.AutoPause == nil:
			// Off, and still killed at the lifetime: {"idleMinutes": 0} would pause there.
			req.AutoPause = &api.AutoPause{On: false}
		default:
			if req.AutoPause == nil {
				req.AutoPause = &api.AutoPause{On: true}
			}
			req.AutoPause.IdleMinutes = in.IdlePauseMinutes
		}
	}
	key, err := idempotencyKey(in.IdempotencyKey)
	if err != nil {
		return nil, createOut{}, err
	}
	sb, err := s.cfg.API.CreateSandbox(api.WithIdempotencyKey(ctx, key), req)
	if err != nil {
		return nil, createOut{}, keyedErr(err, key, in.IdempotencyKey != "")
	}
	return nil, createOut{SandboxID: sb.SandboxID, TemplateID: sb.TemplateID, EnvdVersion: sb.EnvdVersion, Warnings: sb.Warnings, IdempotencyKey: key}, nil
}

func (s *server) killSandbox(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, statusOut, error) {
	if err := s.cfg.API.KillSandbox(ctx, in.SandboxID); err != nil {
		s.forgetIfGone(in.SandboxID, err)
		return nil, statusOut{}, err
	}
	s.procs.forget(in.SandboxID)
	return nil, statusOut{SandboxID: in.SandboxID, Status: "killed"}, nil
}

func (s *server) pauseSandbox(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, statusOut, error) {
	already, err := s.cfg.API.PauseSandbox(ctx, in.SandboxID, true)
	if err != nil {
		s.forgetIfGone(in.SandboxID, err)
		return nil, statusOut{}, err
	}
	// A paused sandbox's process streams are gone; drop their records.
	s.procs.forget(in.SandboxID)
	st := "paused"
	if already {
		st = "already_paused"
	}
	return nil, statusOut{SandboxID: in.SandboxID, Status: st}, nil
}

func (s *server) resumeSandbox(ctx context.Context, _ *mcp.CallToolRequest, in resumeIn) (*mcp.CallToolResult, statusOut, error) {
	t := int32(300)
	if in.TimeoutSeconds != nil {
		t = *in.TimeoutSeconds
	}
	if t == 0 || t < -1 {
		return nil, statusOut{}, errors.New("timeout_seconds must be positive, or -1 for no time limit")
	}
	_, resumed, err := s.cfg.API.ConnectSandbox(ctx, in.SandboxID, t)
	if err != nil {
		return nil, statusOut{}, err
	}
	st := "already_running"
	if resumed {
		st = "resumed"
	}
	return nil, statusOut{SandboxID: in.SandboxID, Status: st}, nil
}

func (s *server) extendSandbox(ctx context.Context, _ *mcp.CallToolRequest, in extendIn) (*mcp.CallToolResult, sandboxOut, error) {
	if in.TimeoutSeconds == 0 || in.TimeoutSeconds < -1 {
		return nil, sandboxOut{}, errors.New("timeout_seconds must be positive, or -1 for no time limit")
	}
	if err := s.cfg.API.SetTimeout(ctx, in.SandboxID, in.TimeoutSeconds); err != nil {
		return nil, sandboxOut{}, err
	}
	d, err := s.cfg.API.GetSandbox(ctx, in.SandboxID)
	if err != nil {
		return nil, sandboxOut{}, err
	}
	return nil, detailOut(d), nil
}

// forgetIfGone drops a sandbox's process records when err says the API does
// not know the sandbox (404): it timed out or was killed elsewhere.
func (s *server) forgetIfGone(id string, err error) {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		s.procs.forget(id)
	}
}

// envdFor looks the sandbox up through the gateway (which checks access)
// and returns an envd client with the token the gateway issued.
func (s *server) envdFor(ctx context.Context, id, user string) (*envd.Client, error) {
	d, err := s.cfg.API.GetSandbox(ctx, id)
	if err != nil {
		s.forgetIfGone(id, err)
		return nil, err
	}
	if d.State == "paused" {
		s.procs.forget(id)
		return nil, fmt.Errorf("sandbox %s is paused; call resume_sandbox first", id)
	}
	if d.EnvdAccessToken == "" {
		// The gateway withholds the envd token from read-only callers.
		return nil, fmt.Errorf("this credential may not run commands or touch files in sandbox %s (it needs a role or API key with the sandboxes:use scope)", id)
	}
	return s.cfg.Envd(id, d.EnvdAccessToken, d.EnvdVersion, d.Domain, user), nil
}

const maxCommandOutput = 256 << 10

// tail keeps the last maxCommandOutput bytes of a command's output, in a
// ring buffer so that a write costs O(len(p)) however much came before.
type tail struct{ buf outBuf }

func newTail() *tail { return &tail{buf: outBuf{limit: maxCommandOutput}} }

func (t *tail) write(p []byte) { t.buf.write(p) }

// String is the output kept.
func (t *tail) String() string {
	b, _, _ := t.buf.from(t.buf.base, maxCommandOutput)
	return string(b)
}

// truncated reports whether older output was dropped.
func (t *tail) truncated() bool { return t.buf.base > 0 }

func startRequest(command, cwd string, env map[string]string) envd.StartRequest {
	no := false
	req := envd.StartRequest{Process: envd.ProcessConfig{Cmd: "/bin/bash", Args: []string{"-l", "-c", command}, Envs: env}, Stdin: &no}
	if cwd != "" {
		req.Process.Cwd = &cwd
	}
	return req
}

func (s *server) runCommand(ctx context.Context, _ *mcp.CallToolRequest, in runIn) (*mcp.CallToolResult, runOut, error) {
	if strings.TrimSpace(in.Command) == "" {
		return nil, runOut{}, errors.New("command is empty")
	}
	ec, err := s.envdFor(ctx, in.SandboxID, in.User)
	if err != nil {
		return nil, runOut{}, err
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	res, err := execute(ctx, ec, startRequest(in.Command, in.Cwd, in.Env), timeout)
	return nil, res, err
}

// execute runs a command to completion (or timeout) and collects output.
func execute(ctx context.Context, ec *envd.Client, req envd.StartRequest, timeout time.Duration) (runOut, error) {
	started := time.Now()
	sctx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	stream, err := ec.Start(sctx, req, timeout)
	if err != nil {
		return runOut{}, fmt.Errorf("start command: %w", err)
	}
	defer stream.Close()
	stdout, stderr := newTail(), newTail()
	var pid uint32
	out := runOut{ExitCode: -1}
	for {
		ev, err := stream.Next()
		if err != nil {
			out.Stdout, out.Stderr = stdout.String(), stderr.String()
			out.Truncated = stdout.truncated() || stderr.truncated()
			out.DurationMs = time.Since(started).Milliseconds()
			var ee *envd.Error
			if time.Since(started) >= timeout || sctx.Err() != nil || (errors.As(err, &ee) && ee.Code == "deadline_exceeded") {
				out.TimedOut = true
				if pid != 0 {
					kctx, kcancel := context.WithTimeout(context.Background(), 10*time.Second)
					_ = ec.SendSignal(kctx, pid, envd.SignalKill)
					kcancel()
				}
				return out, nil
			}
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			return out, fmt.Errorf("command stream: %w", err)
		}
		switch {
		case ev.Start != nil:
			pid = ev.Start.PID
		case ev.Data != nil:
			stdout.write(ev.Data.Stdout)
			stdout.write(ev.Data.Pty)
			stderr.write(ev.Data.Stderr)
		case ev.End != nil:
			out.Stdout, out.Stderr = stdout.String(), stderr.String()
			out.Truncated = stdout.truncated() || stderr.truncated()
			out.DurationMs = time.Since(started).Milliseconds()
			out.ExitCode = int(ev.End.ExitCode)
			if !ev.End.Exited && out.ExitCode == 0 {
				out.ExitCode = -1
			}
			return out, nil
		}
	}
}

func (s *server) startProcess(ctx context.Context, _ *mcp.CallToolRequest, in startIn) (*mcp.CallToolResult, startOut, error) {
	if strings.TrimSpace(in.Command) == "" {
		return nil, startOut{}, errors.New("command is empty")
	}
	ec, err := s.envdFor(ctx, in.SandboxID, in.User)
	if err != nil {
		return nil, startOut{}, err
	}
	p, err := s.procs.start(ctx, ec, in.SandboxID, startRequest(in.Command, in.Cwd, in.Env), in.Command)
	if err != nil {
		return nil, startOut{}, err
	}
	return nil, startOut{SandboxID: in.SandboxID, PID: p.pid}, nil
}

func (s *server) readProcess(ctx context.Context, _ *mcp.CallToolRequest, in readProcIn) (*mcp.CallToolResult, readProcOut, error) {
	p := s.procs.get(in.SandboxID, in.PID)
	if p == nil {
		return nil, readProcOut{}, fmt.Errorf("no process %d in sandbox %s was started by this MCP server (output is only captured for start_process)", in.PID, in.SandboxID)
	}
	max := in.MaxBytes
	if max <= 0 {
		max = 64 << 10
	}
	deadline := time.Now().Add(time.Duration(in.WaitSeconds) * time.Second)
	for {
		p.mu.Lock()
		so, sn, sd, sw := p.stdout.text(in.StdoutOffset, max, p.running)
		eo, en, ed, ew := p.stderr.text(in.StderrOffset, max, p.running)
		newOutput := sn > in.StdoutOffset || en > in.StderrOffset
		if newOutput || !p.running || !time.Now().Before(deadline) {
			out := readProcOut{PID: p.pid, Command: p.command, Running: p.running, ExitCode: p.exitCode, Error: p.err,
				Stdout: string(so), Stderr: string(eo), StdoutOffset: sn, StderrOffset: en,
				MoreOutput: (sw == 0 && sn < p.stdout.end()) || (ew == 0 && en < p.stderr.end()), DroppedBytes: sd + ed}
			p.mu.Unlock()
			s.procs.noteRead(p, !out.MoreOutput)
			return nil, out, nil
		}
		ch := p.changed
		p.mu.Unlock()
		wait := time.Until(deadline)
		for _, w := range []time.Duration{sw, ew} {
			if w > 0 {
				wait = min(wait, w)
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ch:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, readProcOut{}, ctx.Err()
		}
		t.Stop()
	}
}

func (s *server) killProcess(ctx context.Context, _ *mcp.CallToolRequest, in killProcIn) (*mcp.CallToolResult, statusOut, error) {
	sig := envd.SignalTerm
	switch in.Signal {
	case "", "SIGTERM":
	case "SIGKILL":
		sig = envd.SignalKill
	default:
		return nil, statusOut{}, errors.New("signal must be SIGTERM or SIGKILL")
	}
	ec, err := s.envdFor(ctx, in.SandboxID, "")
	if err != nil {
		return nil, statusOut{}, err
	}
	if err := ec.SendSignal(ctx, in.PID, sig); err != nil {
		// A PID envd no longer has - because it already exited, or was
		// never one of this sandbox's processes - is kill_process's success
		// case (bug #8), mirroring pause_sandbox's already_paused handling
		// above: the caller asked for the process to be gone, and it is.
		var ee *envd.Error
		if errors.As(err, &ee) && ee.Code == "not_found" {
			return nil, statusOut{SandboxID: in.SandboxID, Status: "already_exited"}, nil
		}
		return nil, statusOut{}, err
	}
	return nil, statusOut{SandboxID: in.SandboxID, Status: "signalled " + strings.TrimPrefix(sig, "SIGNAL_")}, nil
}

func (s *server) readFile(ctx context.Context, _ *mcp.CallToolRequest, in readFileIn) (*mcp.CallToolResult, readFileOut, error) {
	ec, err := s.envdFor(ctx, in.SandboxID, in.User)
	if err != nil {
		return nil, readFileOut{}, err
	}
	max := in.MaxBytes
	if max <= 0 {
		max = 1 << 20
	}
	data, err := ec.ReadFile(ctx, in.Path, max)
	if err != nil {
		return nil, readFileOut{}, err
	}
	out := readFileOut{Path: in.Path, Size: len(data)}
	if in.Encoding != "base64" && utf8.Valid(data) {
		out.Encoding, out.Content = "text", string(data)
	} else {
		out.Encoding, out.Content = "base64", base64.StdEncoding.EncodeToString(data)
	}
	return nil, out, nil
}

func (s *server) writeFile(ctx context.Context, _ *mcp.CallToolRequest, in writeFileIn) (*mcp.CallToolResult, writeFileOut, error) {
	data := []byte(in.Content)
	switch in.Encoding {
	case "", "text":
	case "base64":
		var err error
		if data, err = base64.StdEncoding.DecodeString(in.Content); err != nil {
			return nil, writeFileOut{}, fmt.Errorf("content is not valid base64: %w", err)
		}
	default:
		return nil, writeFileOut{}, errors.New("encoding must be text or base64")
	}
	ec, err := s.envdFor(ctx, in.SandboxID, in.User)
	if err != nil {
		return nil, writeFileOut{}, err
	}
	if err := ec.WriteFile(ctx, in.Path, data); err != nil {
		return nil, writeFileOut{}, err
	}
	return nil, writeFileOut{Path: in.Path, Bytes: len(data)}, nil
}

var fileTypes = map[string]string{"FILE_TYPE_FILE": "file", "FILE_TYPE_DIRECTORY": "dir", "FILE_TYPE_SYMLINK": "symlink"}

func (s *server) listFiles(ctx context.Context, _ *mcp.CallToolRequest, in listFilesIn) (*mcp.CallToolResult, listFilesOut, error) {
	ec, err := s.envdFor(ctx, in.SandboxID, in.User)
	if err != nil {
		return nil, listFilesOut{}, err
	}
	entries, err := ec.ListDir(ctx, in.Path, in.Depth)
	if err != nil {
		return nil, listFilesOut{}, err
	}
	out := listFilesOut{Path: in.Path, Entries: []fileEntry{}}
	for _, e := range entries {
		t := fileTypes[e.Type]
		if t == "" {
			t = "unknown"
		}
		fe := fileEntry{Name: e.Name, Path: e.Path, Type: t, Size: int64(e.Size), Permissions: e.Permissions, Owner: e.Owner, ModifiedTime: e.ModifiedTime}
		if e.SymlinkTarget != nil {
			fe.SymlinkTarget = *e.SymlinkTarget
		}
		out.Entries = append(out.Entries, fe)
	}
	return nil, out, nil
}

var displayRE = func(d string) bool {
	if len(d) < 2 || d[0] != ':' {
		return false
	}
	for _, c := range d[1:] {
		if (c < '0' || c > '9') && c != '.' {
			return false
		}
	}
	return true
}

func (s *server) screenshot(ctx context.Context, _ *mcp.CallToolRequest, in screenshotIn) (*mcp.CallToolResult, any, error) {
	display := in.Display
	if display == "" {
		display = ":0"
	}
	if !displayRE(display) {
		return nil, nil, errors.New("display must look like :0")
	}
	ec, err := s.envdFor(ctx, in.SandboxID, "")
	if err != nil {
		return nil, nil, err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	file := "/tmp/anona-mcp-screenshot-" + hex.EncodeToString(rnd[:]) + ".png"
	cmd := fmt.Sprintf(`export DISPLAY=%s
command -v scrot >/dev/null || { echo "scrot is not installed: screenshots need the desktop template" >&2; exit 3; }
xdpyinfo >/dev/null 2>&1 || { echo "no X server on display $DISPLAY: start the desktop first (e2b-desktop SDK, or Xvfb $DISPLAY)" >&2; exit 4; }
scrot -o %s`, display, file)
	res, err := execute(ctx, ec, startRequest(cmd, "", nil), 30*time.Second)
	if err != nil {
		return nil, nil, err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("scrot exited with %d", res.ExitCode)
		}
		return nil, nil, errors.New(msg)
	}
	png, err := ec.ReadFile(ctx, file, 32<<20)
	_, _ = execute(context.Background(), ec, startRequest("rm -f "+file, "", nil), 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	if len(png) < 8 || string(png[1:4]) != "PNG" {
		return nil, nil, errors.New("the screenshot is not a PNG file")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.ImageContent{Data: png, MIMEType: "image/png"},
		&mcp.TextContent{Text: fmt.Sprintf("Screenshot of %s display %s (%d bytes PNG)", in.SandboxID, display, len(png))},
	}}, nil, nil
}

func (s *server) ssh(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, SSHConfig, error) {
	c, err := s.cfg.SSH(ctx, in.SandboxID)
	if err != nil {
		return nil, SSHConfig{}, err
	}
	return nil, *c, nil
}

func (s *server) forkSandbox(ctx context.Context, _ *mcp.CallToolRequest, in forkIn) (*mcp.CallToolResult, forkOut, error) {
	count := in.Count
	if count == 0 {
		count = 1
	}
	if count < 1 || count > 20 {
		return nil, forkOut{}, errors.New("count must be between 1 and 20")
	}
	t := int32(300)
	if in.TimeoutSeconds != nil {
		t = *in.TimeoutSeconds
	}
	if t == 0 || t < -1 {
		return nil, forkOut{}, errors.New("timeout_seconds must be positive, or -1 for no time limit")
	}
	key, err := idempotencyKey(in.IdempotencyKey)
	if err != nil {
		return nil, forkOut{}, err
	}
	res, err := s.cfg.API.ForkSandbox(api.WithIdempotencyKey(ctx, key), in.SandboxID, int32(count), &t)
	if err != nil {
		s.forgetIfGone(in.SandboxID, err)
		if api.IsCapacity(err) {
			err = fmt.Errorf("no room on the server of %s, the only place its copies can start; no copy was made, "+
				"and %s is untouched and still running. Try again later: %w", in.SandboxID, in.SandboxID, err)
		}
		return nil, forkOut{}, keyedErr(err, key, in.IdempotencyKey != "")
	}
	out := forkOut{Source: in.SandboxID, Forks: []forkEntry{}, IdempotencyKey: key}
	for _, r := range res {
		switch {
		case r.Sandbox != nil:
			out.Forks = append(out.Forks, forkEntry{SandboxID: r.Sandbox.SandboxID, TemplateID: r.Sandbox.TemplateID})
		case r.Error != nil:
			out.Failed++
			out.Forks = append(out.Forks, forkEntry{Error: r.Error.Message, ErrorCode: r.Error.Code})
		default:
			out.Failed++
			out.Forks = append(out.Forks, forkEntry{Error: "the API returned neither a sandbox nor an error for this fork"})
		}
	}
	return nil, out, nil
}

// idempotencyKey is the idempotency_key argument, validated, or a new key
// when it is empty: one key per tool call.
func idempotencyKey(given string) (string, error) {
	if given == "" {
		return api.NewIdempotencyKey(), nil
	}
	if !api.ValidIdempotencyKey(given) {
		return "", errors.New("idempotency_key must be 1 to 255 lowercase letters (a-z), digits or hyphens, such as a lowercase UUID")
	}
	return given, nil
}

// keyedErr makes a failed create or fork name the idempotency key it was sent
// with, unless its message already does. given says the caller passed the key.
func keyedErr(err error, key string, given bool) error {
	if api.CodeOf(err) == api.CodeIdempotencyMismatch {
		if given {
			return fmt.Errorf("idempotency_key %s was already used with different arguments: retry with exactly the arguments of the call that returned it, or leave idempotency_key out to start a new sandbox: %w", key, err)
		}
		return fmt.Errorf("this is a bug in the anona-compute MCP server: idempotency key %s reached the server with two different requests; please report it: %w", key, err)
	}
	if strings.Contains(err.Error(), key) {
		return err
	}
	return fmt.Errorf("%w (idempotency_key %s)", err, key)
}

func snapshotView(sn *api.Snapshot) snapshotOut {
	names := sn.Names
	if names == nil {
		names = []string{}
	}
	return snapshotOut{SnapshotID: sn.SnapshotID, Names: names, SourceSandboxID: sn.SourceSandboxID, TemplateID: sn.TemplateID, Status: sn.Status,
		Size: sn.Size, CPUCount: sn.CPUCount, MemoryMB: sn.MemoryMB, DiskSizeMB: sn.DiskSizeMB, SizeBytes: sn.SizeBytes, CreatedAt: timeStr(sn.CreatedAt)}
}

func (s *server) snapshotSandbox(ctx context.Context, _ *mcp.CallToolRequest, in snapshotIn) (*mcp.CallToolResult, snapshotOut, error) {
	sn, err := s.cfg.API.CreateSnapshot(ctx, in.SandboxID, strings.TrimSpace(in.Name))
	if err != nil {
		s.forgetIfGone(in.SandboxID, err)
		if api.StatusOf(err) == http.StatusNotImplemented {
			return nil, snapshotOut{}, fmt.Errorf("this server does not support named snapshots yet: %w", err)
		}
		return nil, snapshotOut{}, err
	}
	return nil, snapshotView(sn), nil
}

func (s *server) listSnapshots(ctx context.Context, _ *mcp.CallToolRequest, in listSnapshotsIn) (*mcp.CallToolResult, listSnapshotsOut, error) {
	list, err := s.cfg.API.ListSnapshots(ctx, in.SandboxID)
	if err != nil {
		return nil, listSnapshotsOut{}, err
	}
	out := listSnapshotsOut{Snapshots: []snapshotOut{}}
	for i := range list {
		out.Snapshots = append(out.Snapshots, snapshotView(&list[i]))
	}
	return nil, out, nil
}

func (s *server) rollbackSandbox(ctx context.Context, _ *mcp.CallToolRequest, in rollbackIn) (*mcp.CallToolResult, rollbackOut, error) {
	if strings.TrimSpace(in.Snapshot) == "" {
		return nil, rollbackOut{}, errors.New("snapshot is required: a snapshot ID or name from list_snapshots")
	}
	res, err := s.cfg.API.Rollback(ctx, in.SandboxID, in.Snapshot)
	if err != nil {
		s.forgetIfGone(in.SandboxID, err)
		if api.StatusOf(err) == http.StatusNotImplemented {
			return nil, rollbackOut{}, fmt.Errorf("this server does not support rolling a sandbox back yet: %w", err)
		}
		return nil, rollbackOut{}, err
	}
	// The rolled-back sandbox's processes are the ones from the snapshot; the
	// streams this server held are disconnected.
	s.procs.forget(in.SandboxID)
	return nil, rollbackOut{SandboxID: res.SandboxID, SnapshotID: res.SnapshotID, Status: res.Status}, nil
}
