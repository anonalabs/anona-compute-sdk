package cli_test

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// held is a CLI process whose request is stopped at a point in the fake.
type held struct {
	t      *testing.T
	cmd    *exec.Cmd
	hold   *fakee2b.Hold
	stdout *bufio.Reader
	stderr *bufio.Reader
	seen   strings.Builder // stderr read so far
}

// hold starts the CLI and returns once its request waits at point.
func (e *env) hold(point string, args ...string) *held {
	e.t.Helper()
	h := &held{t: e.t, hold: e.srv.HoldNext(point)}
	e.t.Cleanup(h.hold.Release)
	h.cmd = exec.Command(binPath, args...)
	h.cmd.Env = e.environ()
	so, err := h.cmd.StdoutPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	se, err := h.cmd.StderrPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	h.stdout, h.stderr = bufio.NewReader(so), bufio.NewReader(se)
	if err := h.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = h.cmd.Process.Kill() })
	select {
	case <-h.hold.Reached():
	case <-time.After(10 * time.Second):
		e.t.Fatalf("%v: no request reached %q", args, point)
	}
	return h
}

func (h *held) signal(sig os.Signal) {
	h.t.Helper()
	if err := h.cmd.Process.Signal(sig); err != nil {
		h.t.Fatal(err)
	}
}

// await reads stderr until a line contains want.
func (h *held) await(want string) {
	h.t.Helper()
	for {
		line := readLineTimeout(h.t, h.stderr, 10*time.Second)
		h.seen.WriteString(line)
		if strings.Contains(line, want) {
			return
		}
		if line == "" {
			h.t.Fatalf("stderr ended without %q: %q", want, h.seen.String())
		}
	}
}

// exit waits for the process and returns its code, the rest of stdout and all of stderr.
func (h *held) exit() (int, string, string) {
	h.t.Helper()
	type text struct{ out, err string }
	ch := make(chan text, 1)
	go func() {
		var t text
		done := make(chan struct{})
		go func() { defer close(done); t.out = readRest(h.stdout) }()
		t.err = readRest(h.stderr)
		<-done
		ch <- t
	}()
	select {
	case got := <-ch:
		return waitExit(h.t, h.cmd, 10*time.Second), got.out, h.seen.String() + got.err
	case <-time.After(10 * time.Second):
		h.t.Fatal("still running 10s after the signal")
		return 0, "", ""
	}
}

func readRest(r *bufio.Reader) string {
	var b strings.Builder
	_, _ = r.WriteTo(&b)
	return b.String()
}

// Ctrl-C and SIGTERM while the sandbox has not answered the start request:
// the CLI gives up by itself and says the command may still have started.
func TestExecInterruptBeforeTheStartIsAnswered(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		for _, flags := range [][]string{nil, {"-b"}} {
			e := newEnv(t)
			id := e.srv.AddSandbox("base")
			args := append(append([]string{"exec", id}, flags...), "--", "true")
			h := e.hold(fakee2b.HoldStart, args...)
			h.signal(sig)
			code, stdout, stderr := h.exit()
			if code != 130 || stdout != "" || !strings.Contains(stderr, "anona-compute ps "+id) {
				t.Errorf("%v %v: exit %d stdout %q stderr %q", sig, flags, code, stdout, stderr)
			}
		}
	}
}

// A second Ctrl-C does not wait for the sandbox's answer at all.
func TestExecSecondInterruptBeforeTheStartIsAnswered(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	h := e.hold(fakee2b.HoldStart, "exec", id, "--", "true")
	h.signal(os.Interrupt)
	h.await("cancelling the command")
	h.signal(os.Interrupt)
	if code, _, stderr := h.exit(); code != 130 {
		t.Fatalf("exit %d, want 130; stderr %q", code, stderr)
	}
}

// The command had started, but its PID arrives only after Ctrl-C: it is
// stopped, not left running.
func TestExecInterruptAsTheCommandStarts(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	h := e.hold(fakee2b.HoldStarted, "exec", id, "--", "sleep 20")
	h.signal(os.Interrupt)
	h.await("cancelling the command")
	h.hold.Release()
	code, _, stderr := h.exit()
	if sigs := e.srv.Signals(); code != 130 || len(sigs) != 1 || sigs[0] != "SIGNAL_SIGTERM" {
		t.Fatalf("exit %d signals %v stderr %q", code, sigs, stderr)
	}
}

// The same for a background command: it is running, so its PID is printed as
// usual, but the exit status says the CLI was interrupted.
func TestExecBackgroundInterruptAsTheCommandStarts(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_TEST_BG_DIR"] = t.TempDir()
	id := e.srv.AddSandbox("base")
	h := e.hold(fakee2b.HoldStarted, "exec", id, "-b", "--", "true")
	h.signal(os.Interrupt)
	h.await("cancelling the command")
	h.hold.Release()
	code, stdout, stderr := h.exit()
	pid := strings.TrimSpace(stdout)
	if code != 130 || pid == "" || !strings.Contains(stderr, "already started in the background as process "+pid) {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	e.must("output", id, pid, "-f") // it has finished writing before its directory goes
}

// Ctrl-C while exec looks the sandbox up is 130 too, not a CLI failure.
func TestExecInterruptDuringTheLookup(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	h := e.hold(fakee2b.HoldGet, "exec", id, "--", "true")
	h.signal(os.Interrupt)
	if code, _, stderr := h.exit(); code != 130 || len(e.srv.Starts()) != 0 {
		t.Fatalf("exit %d, %d starts, stderr %q", code, len(e.srv.Starts()), stderr)
	}
}

// run: the sandbox is deleted although the command never started, or kept
// when --keep says so.
func TestRunInterruptBeforeTheStartIsAnswered(t *testing.T) {
	for _, keep := range []bool{false, true} {
		e := newEnv(t)
		args := []string{"run", "--", "true"}
		if keep {
			args = []string{"run", "--keep", "--", "true"}
		}
		h := e.hold(fakee2b.HoldStart, args...)
		id := e.srv.Starts()[0].SandboxID
		h.signal(os.Interrupt)
		code, _, stderr := h.exit()
		if _, left := e.srv.Sandbox(id); code != 130 || left != keep {
			t.Errorf("keep %v: exit %d, sandbox left %v, stderr %q", keep, code, left, stderr)
		}
		if strings.Contains(stderr, "anona-compute ps ") != keep {
			t.Errorf("keep %v: only a kept sandbox can still hold the command: %q", keep, stderr)
		}
	}
}

// run: Ctrl-C during the create waits for its answer, because a create cut
// off half way can leave a sandbox nobody was told about. The command is
// never started, and the sandbox is deleted or, with --keep, kept.
func TestRunInterruptDuringTheCreate(t *testing.T) {
	for _, keep := range []bool{false, true} {
		e := newEnv(t)
		args := []string{"run", "--", "true"}
		if keep {
			args = []string{"run", "--keep", "--", "true"}
		}
		h := e.hold(fakee2b.HoldCreate, args...)
		h.signal(os.Interrupt)
		h.await("waiting up to")
		h.hold.Release()
		code, _, stderr := h.exit()
		left := len(jsonList(t, e.must("list", "--json").stdout))
		if code != 130 || (left == 1) != keep || len(e.srv.Starts()) != 0 {
			t.Errorf("keep %v: exit %d, %d sandboxes left, %d starts, stderr %q", keep, code, left, len(e.srv.Starts()), stderr)
		}
		if !strings.Contains(stderr, "created sandbox ") {
			t.Errorf("keep %v: the sandbox is not named: %q", keep, stderr)
		}
	}
}

// A second Ctrl-C stops waiting for the create, and says what may be left.
func TestRunSecondInterruptDuringTheCreate(t *testing.T) {
	e := newEnv(t)
	h := e.hold(fakee2b.HoldCreate, "run", "--", "true")
	h.signal(os.Interrupt)
	h.await("waiting up to")
	h.signal(os.Interrupt)
	if code, _, stderr := h.exit(); code != 130 || !strings.Contains(stderr, "anona-compute list") {
		t.Fatalf("exit %d stderr %q", code, stderr)
	}
}

// Signals during the delete do not cut it short: that would leave the billed
// sandbox the first Ctrl-C was meant to stop.
func TestRunInterruptDuringTheDelete(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		e := newEnv(t)
		h := e.hold(fakee2b.HoldDelete, "run", "--", "exit 3")
		id := e.srv.Starts()[0].SandboxID
		h.signal(sig)
		h.await("still deleting sandbox " + id)
		h.hold.Release()
		code, _, stderr := h.exit()
		if _, left := e.srv.Sandbox(id); code != 3 || left {
			t.Errorf("%v: exit %d, sandbox left %v, stderr %q", sig, code, left, stderr)
		}
	}
}
