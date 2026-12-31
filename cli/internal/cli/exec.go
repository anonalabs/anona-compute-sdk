package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/config"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/envd"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/logtext"
)

type execOpts struct {
	user       string
	cwd        string
	envs       []string
	background bool
	stdin      bool
	timeout    time.Duration
	// noExitEvent leaves out the final {"type":"exit"} JSON line, for
	// callers that report the end themselves (output --follow).
	noExitEvent bool
	// signals delivers the interrupts when the caller was already watching
	// for them (watchSignals); nil makes runRemote watch for itself.
	signals <-chan os.Signal
	// outlives marks a command nothing else stops or deletes, so giving up
	// on an unanswered start says that it may be running.
	outlives bool
}

// register adds the exec flags. run passes standalone=false: its -e sets
// sandbox environment variables (create) and it has no --background.
func (o *execOpts) register(c *cobra.Command, standalone bool) {
	f := c.Flags()
	f.StringVarP(&o.user, "user", "u", "", "user to run as (default: the sandbox's default user)")
	f.StringVarP(&o.cwd, "cwd", "w", "", "working directory")
	f.BoolVarP(&o.stdin, "stdin", "i", false, "send this terminal's stdin to the command (closed at EOF)")
	if standalone {
		f.StringArrayVarP(&o.envs, "env", "e", nil, "environment variable KEY=VALUE for the command (repeatable)")
		f.BoolVarP(&o.background, "background", "b", false, "start the command, print its PID and return once it has started (it does not wait for the command or its output); read its output later with anona-compute output")
	}
	f.DurationVar(&o.timeout, "cmd-timeout", 0, "stop waiting for the command after this long (0 = no limit)")
}

// checkTimeout refuses a negative --cmd-timeout, which would be no limit.
func (o *execOpts) checkTimeout() error {
	if o.timeout < 0 {
		return usageErr("--cmd-timeout must not be negative: give a duration such as 30s, or 0 for no limit")
	}
	return nil
}

// stdinIgnoredWarning is printed when data may be waiting on stdin but -i
// was not given: without it the command's stdin is empty.
const stdinIgnoredWarning = "anona-compute: warning: stdin is not sent to the command without -i/--stdin; it reads an empty stdin\n"

// stdinMayHaveData reports whether r holds data that was not sent: unread
// bytes in a regular file, or bytes already queued in a pipe or socket. A
// terminal, /dev/null, an empty file, or a pipe with nothing queued (closed
// or still empty) is not worth a warning.
func stdinMayHaveData(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok || f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	m := fi.Mode()
	if m&os.ModeCharDevice != 0 {
		return false
	}
	if m.IsRegular() {
		pos, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return fi.Size() > 0
		}
		return fi.Size() > pos
	}
	if m&os.ModeNamedPipe != 0 || m&os.ModeSocket != 0 {
		return pipeHasData(f)
	}
	return false
}

// pumpStdin streams the CLI's stdin to the remote process in order (one
// SendInput at a time) and closes the remote stdin at EOF.
func (a *app) pumpStdin(ec *envd.Client, pid uint32) {
	buf := make([]byte, 64<<10)
	for {
		n, err := a.stdin.Read(buf)
		if n > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			serr := ec.SendStdin(ctx, pid, append([]byte(nil), buf[:n]...))
			cancel()
			if serr != nil {
				// The process has usually exited already.
				a.verbosef("send stdin: %v", serr)
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				a.verbosef("read stdin: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if cerr := ec.CloseStdin(ctx, pid); cerr != nil {
				a.verbosef("close stdin: %v", cerr)
			}
			cancel()
			return
		}
	}
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func shellQuote(s string) string {
	if s != "" && safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// buildCommand follows the E2B CLI (packages/cli/src/commands/sandbox/
// exec_helpers.ts): one argument is run as a shell string; several are
// shell-quoted and joined.
func buildCommand(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	q := make([]string, len(parts))
	for i, p := range parts {
		q[i] = shellQuote(p)
	}
	return strings.Join(q, " ")
}

func (a *app) envdClient(s config.Settings, id, token, version string, domain *string, user string) *envd.Client {
	base := s.SandboxURL
	apiDomain := domain != nil && *domain != ""
	if base == "" {
		d := s.Domain
		if apiDomain {
			d = *domain
		}
		base = envd.URL(id, d)
	}
	a.verbosef("envd %s", base)
	hc := &http.Client{}
	if msg := s.SandboxRefusal(base, apiDomain); msg != "" {
		// Every envd call goes through this client, so none is sent.
		hc.Transport = refuseTransport{&exitError{code: ExitAuth, err: errors.New(msg)}}
	}
	return &envd.Client{BaseURL: base, SandboxID: id, AccessToken: token, EnvdVersion: version, User: user,
		UserAgent: a.userAgent(), HTTP: hc, Timeout: a.reqTimeout.unary()}
}

// refuseTransport fails every request with err before anything is sent.
type refuseTransport struct{ err error }

func (t refuseTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, t.err }

// signalGrace is how long a process that could not be signalled has to report
// its exit before the CLI stops waiting. It is also how long an interrupted
// start may still report a PID: cancelling the request does not stop a command
// envd has already started, and only its PID lets the CLI signal it.
const signalGrace = 2 * time.Second

// createGrace is how long run waits for an interrupted create to answer. A
// create cut off half way can leave a sandbox whose ID nobody was told.
const createGrace = 10 * time.Second

// runCleanupTimeout bounds run's delete of its sandbox.
const runCleanupTimeout = 30 * time.Second

// watchSignals catches the signals that interrupt a remote command until stop
// is called.
func watchSignals() (signals <-chan os.Signal, stop func()) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return ch, func() { signal.Stop(ch) }
}

// interrupted is the error for a command that a signal ended before it ran:
// exit 130, as after Ctrl-C while it runs.
func interrupted(format string, args ...any) error {
	return &exitError{code: 130, remote: true, err: fmt.Errorf(format, args...)}
}

// runRemote starts a command through envd and streams its output. It returns
// the remote exit code. Interrupts send SIGTERM to the remote process, a
// second interrupt sends SIGKILL (process.Signal has no SIGINT). When the
// process is no longer there to signal (the sandbox was rolled back), or the
// second signal cannot be sent, the CLI stops waiting for it. An interrupt
// before the PID is known cancels the start, after signalGrace or at once on a
// second interrupt.
func (a *app) runRemote(ec *envd.Client, command string, o *execOpts) (int, error) {
	envs, err := parseKV(o.envs, "--env")
	if err != nil {
		return 0, err
	}
	if o.background {
		command = a.backgroundCommand(command)
	}
	stdin := o.stdin
	if !stdin && !o.background && stdinMayHaveData(a.stdin) {
		a.logf(stdinIgnoredWarning)
	}
	req := envd.StartRequest{
		// The SDKs run every command as /bin/bash -l -c <cmd>
		// (python-sdk commands/command.py, js-sdk commands/index.ts).
		Process: envd.ProcessConfig{Cmd: "/bin/bash", Args: []string{"-l", "-c", command}, Envs: envs},
		Stdin:   &stdin,
	}
	if o.cwd != "" {
		req.Process.Cwd = &o.cwd
	}

	sigCh := o.signals
	if sigCh == nil {
		ch, stop := watchSignals()
		defer stop()
		sigCh = ch
	}
	select {
	case sig := <-sigCh:
		return 130, interrupted("interrupted (%v) before the command started", sig)
	default:
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // also closes the stream
	type result struct {
		ev  *envd.Event
		err error
	}
	events := make(chan result, 16)
	// The start request runs here too: until the sandbox answers it, only the
	// loop below can react to a signal.
	go func() {
		send := func(r result) bool {
			select {
			case events <- r:
				return r.err == nil
			case <-ctx.Done():
				return false
			}
		}
		stream, err := ec.Start(ctx, req, o.timeout)
		if err != nil {
			send(result{err: fmt.Errorf("start command: %w", err)})
			return
		}
		defer stream.Close()
		for {
			ev, err := stream.Next()
			if errors.Is(err, io.EOF) {
				err = errors.New("command stream ended without an exit status")
			} else if err != nil {
				err = fmt.Errorf("command stream: %w", err)
			}
			if !send(result{ev, err}) {
				return
			}
		}
	}()

	stdout := &outputStream{a: a, name: "stdout", w: a.stdout}
	stderr := &outputStream{a: a, name: "stderr", w: a.stderr}
	defer stdout.flush()
	defer stderr.flush()
	var pid uint32
	signals := 0
	var giveUp <-chan time.Time
	notStarted := func() error {
		if o.outlives {
			return interrupted("interrupted before the sandbox confirmed the start; the command may be running: check with `%s ps %s`", BinaryName, ec.SandboxID)
		}
		return interrupted("interrupted before the command started")
	}
	signalRemote := func() {
		name := envd.SignalTerm
		if signals > 1 {
			name = envd.SignalKill
		}
		a.logf("anona-compute: sending %s to remote process %d\n", strings.TrimPrefix(name, "SIGNAL_"), pid)
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		if err := ec.SendSignal(sctx, pid, name); err != nil {
			fmt.Fprintf(a.stderr, "anona-compute: send signal: %v\n", err)
			var ee *envd.Error
			if giveUp == nil && (signals > 1 || (errors.As(err, &ee) && ee.Code == "not_found")) {
				giveUp = time.After(signalGrace) // it may have just ended
			}
		}
	}
	for {
		select {
		case <-giveUp:
			if pid == 0 {
				return 130, notStarted()
			}
			return 130, interrupted("interrupted; stopped waiting for remote process %d, which could not be signalled", pid)
		case <-sigCh:
			signals++
			if pid != 0 {
				signalRemote()
				continue
			}
			if signals > 1 {
				return 130, notStarted()
			}
			a.logf("anona-compute: interrupted; cancelling the command\n")
			giveUp = time.After(signalGrace)
		case <-stdout.late:
			stdout.flush()
		case <-stderr.late:
			stderr.flush()
		case r := <-events:
			if r.err != nil {
				if pid == 0 && signals > 0 {
					return 130, notStarted()
				}
				return 0, r.err
			}
			ev := r.ev
			switch {
			case ev.Start != nil:
				pid = ev.Start.PID
				a.verbosef("remote pid %d", pid)
				if o.background {
					follow := fmt.Sprintf("%s output %s %d", BinaryName, ec.SandboxID, pid)
					if a.json() {
						a.emit(map[string]any{"sandbox_id": ec.SandboxID, "pid": pid, "status": "started", "output_command": follow})
					} else {
						fmt.Fprintln(a.stdout, pid)
						a.logf("anona-compute: started in the background; read its output with `%s` (add -f to follow)\n", follow)
					}
					if signals > 0 {
						return 130, interrupted("interrupted, but the command had already started in the background as process %d", pid)
					}
					return 0, nil
				}
				if stdin {
					go a.pumpStdin(ec, pid)
				}
				if signals > 0 {
					// It started just as the start was being cancelled.
					giveUp = nil
					signalRemote()
				}
			case ev.Data != nil:
				stdout.write(ev.Data.Stdout)
				stderr.write(ev.Data.Stderr)
				stdout.write(ev.Data.Pty)
			case ev.End != nil:
				stdout.flush() // before the exit event
				stderr.flush()
				code := int(ev.End.ExitCode)
				if ev.End.Error != nil && *ev.End.Error != "" {
					a.verbosef("remote error: %s", *ev.End.Error)
				}
				if code < 0 || code > 255 {
					// Killed by a signal: envd reports exited=false and no
					// usable code.
					code = 1
					if signals > 0 {
						code = 130
					}
				}
				if a.json() && !o.noExitEvent {
					a.emit(map[string]any{"type": "exit", "pid": pid, "exit_code": code, "status": ev.End.Status})
				}
				return code, nil
			}
		}
	}
}

// outputStream prints one stream of a remote command: the bytes as they come,
// or with --json one object per chunk. A character split over two chunks is
// held back until it is whole, or until late fires.
type outputStream struct {
	a    *app
	name string
	w    io.Writer
	held []byte
	late <-chan time.Time
}

func (o *outputStream) write(data []byte) {
	if len(data) == 0 {
		return
	}
	if !o.a.json() {
		_, _ = o.w.Write(data)
		return
	}
	data = append(o.held, data...)
	n := logtext.Whole(data)
	o.held, o.late = data[n:], nil
	if len(o.held) > 0 {
		o.late = time.After(logtext.SplitHold)
	}
	o.emit(data[:n])
}

// flush prints what is held back.
func (o *outputStream) flush() {
	data := o.held
	o.held, o.late = nil, nil
	o.emit(data)
}

func (o *outputStream) emit(data []byte) {
	if len(data) > 0 {
		o.a.emit(map[string]any{"type": o.name, "data": string(data)})
	}
}

func newExecCmd(a *app) *cobra.Command {
	o := &execOpts{}
	c := &cobra.Command{
		Use:     "exec SANDBOX_ID -- COMMAND [ARGS...]",
		Aliases: []string{"ex"},
		Short:   "Run a command in a sandbox",
		Long: `Run a command in a running sandbox and stream its output. anona-compute exits with
the command's exit code. With one argument the command is a shell string
(anona-compute exec ID -- 'ls | wc -l'); several arguments are quoted and joined.

The command's stdin is empty unless -i/--stdin is given; with -i the CLI's
stdin is streamed to it and closed at EOF:

  tar -cz src | anona-compute exec -i ID -- 'tar -xz -C /home/user'

-b/--background starts the command, prints its PID and returns as soon as the
command has started. It does not wait for the command to finish or for its
output to end, and the command's stdin and stdout/stderr are detached from
this terminal. Its stdout and stderr are kept in the sandbox (under
/tmp/anona-compute-bg); read them with anona-compute output ID PID (-f to
follow) and list processes with anona-compute ps ID.

With --json, output is one object per line: {"type":"stdout"|"stderr","data":...}
and finally {"type":"exit","exit_code":N}.

` + exitCodesHelp,
		Annotations: map[string]string{annotationExit: "passthrough"},
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return usageErr("usage: anona-compute exec SANDBOX_ID -- COMMAND [ARGS...]")
			}
			if o.background && o.stdin {
				return usageErr("--stdin cannot be used with --background: a background command has no stdin")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := o.checkTimeout(); err != nil {
				return err
			}
			cl, s, err := a.client()
			if err != nil {
				return err
			}
			sigCh, stop := watchSignals()
			defer stop()
			o.signals, o.outlives = sigCh, true
			id := args[0]
			d, err := cl.GetSandbox(a.ctx, id)
			if err != nil {
				if a.ctx.Err() != nil {
					return interrupted("interrupted before the command started")
				}
				return err
			}
			if d.State == "paused" {
				return fmt.Errorf("sandbox %s is paused; run `anona-compute resume %s` first", id, id)
			}
			ec := a.envdClient(s, id, d.EnvdAccessToken, d.EnvdVersion, d.Domain, o.user)
			code, err := a.runRemote(ec, buildCommand(args[1:]), o)
			if err != nil {
				return err
			}
			if code != 0 {
				return remoteExit(code)
			}
			return nil
		},
	}
	o.register(c, true)
	return c
}

// createForRun creates run's sandbox. An interrupt does not cut the create
// off: it has createGrace to answer, so that run can delete what it made, and
// stopped tells run not to start the command. A second interrupt gives up.
// The create is sent with idempotency key key; givenKey says it came from
// --idempotency-key.
func (a *app) createForRun(cl *api.Client, req api.NewSandboxV2, key string, givenKey bool, sigCh <-chan os.Signal) (sb *api.Sandbox, stopped bool, err error) {
	ctx, cancel := context.WithCancel(api.WithIdempotencyKey(context.Background(), key))
	defer cancel()
	type result struct {
		sb  *api.Sandbox
		err error
	}
	done := make(chan result, 1)
	go func() {
		sb, err := cl.CreateSandbox(ctx, req)
		done <- result{sb, err}
	}()
	var giveUp <-chan time.Time
	for {
		select {
		case r := <-done:
			if r.err != nil && stopped {
				r.err = interrupted("interrupted during the create: %w", r.err)
			}
			return r.sb, stopped, r.err
		case <-sigCh:
			if !stopped {
				stopped = true
				giveUp = time.After(createGrace)
				a.logf("anona-compute: interrupted; waiting up to %s for the create to finish, so the sandbox is not left behind (Ctrl-C again to stop waiting)\n", createGrace)
				continue
			}
		case <-giveUp:
		}
		return nil, true, withKey(interrupted("interrupted before the create finished; a sandbox may still have been created: check with `%s list`", BinaryName), key, "run", givenKey, true)
	}
}

// deleteAfterRun deletes run's sandbox. Signals do not cut it short, because
// that could leave the sandbox running; runCleanupTimeout bounds it.
func (a *app) deleteAfterRun(cl *api.Client, id string, sigCh <-chan os.Signal) error {
	ctx, cancel := context.WithTimeout(context.Background(), runCleanupTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- cl.KillSandbox(ctx, id) }()
	for {
		select {
		case err := <-done:
			return err
		case <-sigCh:
			a.logf("anona-compute: still deleting sandbox %s (at most %s)\n", id, runCleanupTimeout)
		}
	}
}

func newRunCmd(a *app) *cobra.Command {
	co := &createOpts{}
	eo := &execOpts{}
	var keep bool
	var capacityWait time.Duration
	c := &cobra.Command{
		Use:   "run [flags] -- COMMAND [ARGS...]",
		Short: "Create a sandbox, run one command, then delete the sandbox",
		Long: `Create a sandbox, run one command in it, print a summary on stderr, and delete
the sandbox (also on error or Ctrl-C). anona-compute exits with the command's exit code;
-i/--stdin streams this terminal's stdin to the command. For what a run cost,
see anona-compute usage.

When the server has no capacity yet (a host is starting, or the sandbox
server is waking), the create waits up to --capacity-wait (10 minutes by
default) and prints a line on stderr when it starts waiting and about once a
minute after that.

` + exitCodesHelp,
		Annotations: map[string]string{annotationExit: "passthrough"},
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 {
				return usageErr("usage: anona-compute run [flags] -- COMMAND [ARGS...]")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := co.checkBlankFlags(a, cmd); err != nil {
				return err
			}
			if err := eo.checkTimeout(); err != nil {
				return err
			}
			if err := checkIdempotencyKey(co.idempotencyKey); err != nil {
				return err
			}
			cl, s, err := a.client()
			if err != nil {
				return err
			}
			req, err := co.request(s.Template)
			if err != nil {
				return err
			}
			// Watched until the sandbox is deleted, so no signal can end the
			// CLI in between and leave the sandbox running.
			sigCh, stop := watchSignals()
			defer stop()
			eo.signals, eo.outlives = sigCh, keep
			a.waitForCapacity(cl, capacityWait, &sync.Mutex{}, false)
			started := time.Now()
			key := keyOr(co.idempotencyKey)
			sb, stopped, err := a.createForRun(cl, req, key, co.idempotencyKey != "", sigCh)
			if err != nil {
				var ke *keyedError
				if errors.As(err, &ke) {
					return err
				}
				return withKey(co.explainCreateError(err), key, "run", co.idempotencyKey != "", false)
			}
			a.logf("anona-compute: created sandbox %s\n", sb.SandboxID)
			if a.json() {
				a.emit(map[string]any{"type": "created", "sandbox_id": sb.SandboxID, "template_id": sb.TemplateID, "idempotency_key": key})
			}
			deleted := false
			defer func() {
				if keep || deleted {
					return
				}
				kctx, kcancel := context.WithTimeout(context.Background(), runCleanupTimeout)
				defer kcancel()
				if err := cl.KillSandbox(kctx, sb.SandboxID); err != nil {
					fmt.Fprintf(a.stderr, "anona-compute: delete %s: %v\n", sb.SandboxID, err)
				}
			}()

			code, runErr := 130, interrupted("interrupted before the command started")
			if !stopped {
				ec := a.envdClient(s, sb.SandboxID, sb.EnvdAccessToken, sb.EnvdVersion, sb.Domain, eo.user)
				code, runErr = a.runRemote(ec, buildCommand(args), eo)
			}

			if !keep {
				err := a.deleteAfterRun(cl, sb.SandboxID, sigCh)
				deleted = true
				if err != nil && api.StatusOf(err) != http.StatusNotFound {
					fmt.Fprintf(a.stderr, "anona-compute: delete %s: %v\n", sb.SandboxID, err)
				}
			}
			dur := time.Since(started)
			if a.json() {
				a.emit(map[string]any{"type": "summary", "sandbox_id": sb.SandboxID, "exit_code": code,
					"duration_ms": dur.Milliseconds(), "deleted": !keep})
			} else {
				state := "deleted"
				if keep {
					state = "kept running"
				}
				fmt.Fprintf(a.stderr, "anona-compute: sandbox %s %s after %s; exit code %d\n",
					sb.SandboxID, state, dur.Round(time.Millisecond), code)
			}
			if runErr != nil {
				return runErr
			}
			if code != 0 {
				return remoteExit(code)
			}
			return nil
		},
	}
	co.register(c)
	eo.register(c, false)
	c.Flags().BoolVar(&keep, "keep", false, "do not delete the sandbox after the command")
	capacityWaitFlag(c, &capacityWait, "run")
	idempotencyKeyFlag(c, &co.idempotencyKey, "the same sandbox instead of a new one")
	return c
}
