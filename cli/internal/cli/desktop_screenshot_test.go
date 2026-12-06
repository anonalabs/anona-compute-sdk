package cli_test

import (
	"strings"
	"testing"
)

// --screenshot refuses a template without a desktop, refuses to mix with the
// other modes, and runs the image's ensure-desktop then scrot as root.
func TestDesktopScreenshotChecks(t *testing.T) {
	e := newEnv(t)
	base := e.srv.AddSandbox("base")
	desk := e.srv.AddSandbox("desktop")
	out := t.TempDir() + "/s.png"

	if r := e.run("desktop", base, "--screenshot", out); r.code != 2 || !strings.Contains(r.stderr, "base template, which has no desktop") {
		t.Fatalf("base: exit %d %q", r.code, r.stderr)
	}
	if r := e.run("desktop", desk, "--screenshot", out, "--vnc", "127.0.0.1:5901"); r.code != 2 || !strings.Contains(r.stderr, "cannot be combined") {
		t.Fatalf("combined: exit %d %q", r.code, r.stderr)
	}
	// The fake envd runs the command locally, where there is no desktop, so
	// the run fails; what matters is what was sent.
	r := e.run("desktop", desk, "--screenshot", out)
	if r.code == 0 {
		t.Fatalf("screenshot without a desktop succeeded: %q", r.stdout)
	}
	starts := e.srv.Starts()
	if len(starts) == 0 {
		t.Fatal("no command was sent to the sandbox")
	}
	cmd := strings.Join(starts[0].Args, " ")
	for _, want := range []string{"/usr/local/lib/anona/ensure-desktop", "scrot", "/tmp/anona-shot-"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command lacks %q: %s", want, cmd)
		}
	}
}
