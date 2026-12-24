package cli_test

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// exec -i streams stdin to the remote process in order and closes it at EOF.
func TestExecStdin(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	data := bytes.Repeat([]byte("0123456789abcdef\n"), 40000) // 680 KB, many SendInput calls
	cmd := exec.Command(binPath, "exec", "-i", id, "--", "sha256sum")
	cmd.Env = e.environ()
	cmd.Stdin = bytes.NewReader(data)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	sum := sha256.Sum256(data)
	if got := strings.Fields(out.String()); len(got) == 0 || got[0] != hexString(sum[:]) {
		t.Fatalf("remote sha256 %q, want %x", out.String(), sum)
	}
	if starts := e.srv.Starts(); !starts[len(starts)-1].Stdin {
		t.Fatal("exec -i must start the process with stdin")
	}

	// run -i too.
	r := e.runIn("hello from stdin\n", "run", "-i", "-t", "base", "--", "cat")
	if r.code != 0 || r.stdout != "hello from stdin\n" {
		t.Fatalf("run -i: exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
}

// Without -i, piped stdin is not sent, and the CLI says so instead of
// dropping it silently. A terminal or /dev/null gets no warning.
func TestExecStdinIgnoredWarns(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	// A regular file with unread bytes: deterministic, unlike a pipe that
	// os/exec fills from a goroutine after the CLI may already have looked.
	in, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := in.WriteString("some input\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binPath, "exec", id, "--", "cat; echo done")
	cmd.Env = e.environ()
	cmd.Stdin = in
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	r := result{code: 0}
	if err := cmd.Run(); err != nil {
		r.code = cmd.ProcessState.ExitCode()
	}
	r.stdout, r.stderr = so.String(), se.String()
	if r.code != 0 || r.stdout != "done\n" {
		t.Fatalf("exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "stdin is not sent to the command without -i/--stdin") {
		t.Fatalf("no warning: %q", r.stderr)
	}
	if starts := e.srv.Starts(); starts[len(starts)-1].Stdin {
		t.Fatal("exec without -i must start the process without stdin")
	}
	if r := e.run("exec", id, "--", "true"); strings.Contains(r.stderr, "warning") {
		t.Fatalf("/dev/null stdin warned: %q", r.stderr)
	}
	if r := e.runIn("x", "exec", "-b", "-i", id, "--", "true"); r.code != 125 || !strings.Contains(r.stderr, "--stdin cannot be used with --background") {
		t.Fatalf("-b -i: exit %d %q", r.code, r.stderr)
	}
}

// The warning means "data was waiting and was not sent". Empty or closed
// stdin must stay quiet, as must a pipe that is open but has nothing queued.
func TestExecStdinWarningNeedsWaitingData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeHasData cannot see queued bytes on Windows")
	}
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	run := func(stdin *os.File) string {
		t.Helper()
		cmd := exec.Command(binPath, "exec", id, "--", "true")
		cmd.Env = e.environ()
		cmd.Stdin = stdin
		var se bytes.Buffer
		cmd.Stderr = &se
		if err := cmd.Run(); err != nil {
			t.Fatalf("exec: %v: %s", err, se.String())
		}
		return se.String()
	}

	empty, err := os.CreateTemp(t.TempDir(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if s := run(empty); strings.Contains(s, "warning") {
		t.Fatalf("empty file warned: %q", s)
	}

	// Pipe with its writer closed and nothing written.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	pw.Close()
	if s := run(pr); strings.Contains(s, "warning") {
		t.Fatalf("closed empty pipe warned: %q", s)
	}
	pr.Close()

	// Pipe still open, nothing queued yet.
	pr, pw, err = os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pw.Close()
	if s := run(pr); strings.Contains(s, "warning") {
		t.Fatalf("open empty pipe warned: %q", s)
	}
	pr.Close()

	// Pipe with bytes queued and not read: this is the case to warn about.
	pr, pw, err = os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	if _, err := pw.WriteString("queued\n"); err != nil {
		t.Fatal(err)
	}
	defer pw.Close()
	if s := run(pr); !strings.Contains(s, "stdin is not sent") {
		t.Fatalf("queued pipe data did not warn: %q", s)
	}
}

// exec -b returns once the command has started. It must not wait for the
// command (or its output) to finish, so a command that runs for 8 s returns
// long before that.
func TestExecBackgroundReturnsWhileRunning(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_TEST_BG_DIR"] = t.TempDir()
	id := e.srv.AddSandbox("base")
	start := time.Now()
	r := e.must("exec", id, "-b", "--", "sleep 8; echo late")
	if el := time.Since(start); el > 6*time.Second {
		t.Fatalf("exec -b waited %v for an 8 s command", el)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(r.stdout))
	if err != nil {
		t.Fatalf("background stdout %q", r.stdout)
	}
	// The fake sandbox runs the command on this machine in its own process
	// group. End it before the temporary directory is removed (cleanups run
	// last first), or it writes into the directory after it is gone.
	t.Cleanup(func() { killGroup(t, pid) })
}

// killGroup kills process group pid and waits until it is gone.
func killGroup(t *testing.T, pid int) {
	t.Helper()
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	for end := time.Now().Add(5 * time.Second); syscall.Kill(-pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("process group %d still there 5 s after SIGKILL", pid)
			return
		}
	}
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// exec -b keeps the command's output in the sandbox; output reads it, -f
// follows it to the end, and ps lists the process while it runs.
func TestExecBackgroundOutput(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_TEST_BG_DIR"] = t.TempDir()
	id := e.srv.AddSandbox("base")

	r := e.must("exec", id, "-b", "--", "echo out1; echo err1 >&2; sleep 3; echo out2; exit 3")
	pid := strings.TrimSpace(r.stdout)
	if _, err := strconv.Atoi(pid); err != nil {
		t.Fatalf("background stdout %q", r.stdout)
	}
	if want := "anona-compute output " + id + " " + pid; !strings.Contains(r.stderr, want) {
		t.Fatalf("no hint %q in %q", want, r.stderr)
	}

	// While it runs: ps shows it, output shows what it wrote so far. Its
	// first lines are waited for (it then sleeps 3 s), not slept past.
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r = e.run("output", id, pid)
		if r.stdout == "out1\n" && strings.HasPrefix(r.stderr, "err1\n") || time.Now().After(end) {
			break
		}
	}
	ps := e.must("ps", id)
	if !strings.Contains(ps.stdout, pid) || !strings.Contains(ps.stdout, "saved") || !strings.Contains(ps.stdout, "sleep 3") || strings.Contains(ps.stdout, "anona-compute background") {
		t.Fatalf("ps: %q", ps.stdout)
	}
	psJSON := jsonList(t, e.must("ps", id, "--json").stdout)
	found := false
	for _, p := range psJSON {
		if strconv.Itoa(int(p["pid"].(float64))) == pid && p["background"] == true {
			found = true
		}
	}
	if !found {
		t.Fatalf("ps --json: %v", psJSON)
	}
	r = e.must("output", id, pid)
	if r.stdout != "out1\n" || !strings.HasPrefix(r.stderr, "err1\n") || !strings.Contains(r.stderr, "still running") {
		t.Fatalf("output while running: stdout %q stderr %q", r.stdout, r.stderr)
	}

	// -f follows until the process ends, then reports its exit code and
	// exits with it (it used to exit 0 whatever the process did).
	r = e.run("output", id, pid, "-f")
	if r.code != 3 || r.stdout != "out1\nout2\n" || !strings.Contains(r.stderr, "err1") || !strings.Contains(r.stderr, "exited with code 3") {
		t.Fatalf("output -f: exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
	got := jsonLines(t, e.must("output", id, pid, "--json").stdout)
	if len(got) != 1 || got[0]["stdout"] != "out1\nout2\n" || got[0]["stderr"] != "err1\n" || got[0]["state"] != "exited" || got[0]["exit_code"] != float64(3) {
		t.Fatalf("output --json: %v", got)
	}

	// A PID without saved output is not found (4); a bad PID is a usage error.
	if r := e.run("output", id, "999999"); r.code != 4 || !strings.Contains(r.stderr, "exec -b") {
		t.Fatalf("unknown pid: exit %d %q", r.code, r.stderr)
	}
	if r := e.run("output", id, "abc"); r.code != 2 {
		t.Fatalf("bad pid: exit %d", r.code)
	}
	// A single simple command: bash must not exec it directly (that would
	// skip the EXIT trap that records the status).
	pid = strings.TrimSpace(e.must("exec", id, "-b", "--", "sh", "-c", "exit 4").stdout)
	r = e.run("output", id, pid, "-f")
	if r.code != 4 || !strings.Contains(r.stderr, "exited with code 4") {
		t.Fatalf("simple command status: exit %d %q", r.code, r.stderr)
	}

	r = e.must("exec", id, "-b", "--json", "--", "true")
	if l := jsonLines(t, r.stdout); len(l) != 1 || l[0]["pid"] == nil || !strings.HasPrefix(l[0]["output_command"].(string), "anona-compute output "+id+" ") {
		t.Fatalf("background json %q", r.stdout)
	}
	// Let it finish before the temporary directory is removed.
	e.must("output", id, strconv.Itoa(int(jsonLines(t, r.stdout)[0]["pid"].(float64))), "-f")
}
