package cli_test

import (
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// A desktop or DOM view of a sandbox whose template has no desktop is
// refused before a link is minted; --force mints it anyway.
func TestDesktopNeedsDesktopTemplate(t *testing.T) {
	e := newEnv(t)
	base := e.srv.AddSandbox("base")
	desk := e.srv.AddSandbox("desktop")
	custom := e.srv.AddSandbox("my-custom")
	for _, args := range [][]string{
		{"desktop", base}, {"desktop", base, "--mode", "novnc"}, {"view", base, "--mode", "desktop"}, {"view", base, "--mode", "dom"},
	} {
		r := e.run(args...)
		if r.code != 2 || !strings.Contains(r.stderr, "base template, which has no desktop") || r.stdout != "" {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
	// desktop: allowed (novnc needs no gateway call after the check).
	if r := e.run("desktop", desk, "--mode", "novnc"); r.code != 0 || !strings.Contains(r.stdout, "6080-"+desk) {
		t.Fatalf("desktop template: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	// android carries the desktop image (android-view mirrors onto it): no
	// refusal and no warning.
	android := e.srv.AddSandbox("android")
	if r := e.run("desktop", android, "--mode", "novnc"); r.code != 0 || strings.Contains(r.stderr, "warning") {
		t.Fatalf("android template: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	// android-headless has Android but no desktop: refused like base, for
	// both a desktop and a DOM view.
	headless := e.srv.AddSandbox("android-headless")
	for _, args := range [][]string{{"desktop", headless, "--mode", "novnc"}, {"view", headless, "--mode", "dom"}} {
		if r := e.run(args...); r.code != 2 || !strings.Contains(r.stderr, "android-headless template, which has no desktop") || r.stdout != "" {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
	// --force skips the check.
	if r := e.run("desktop", base, "--mode", "novnc", "--force"); r.code != 0 {
		t.Fatalf("--force: exit %d %q", r.code, r.stderr)
	}
	// A custom template might have a desktop: a warning, not a refusal.
	if r := e.run("desktop", custom, "--mode", "novnc"); r.code != 0 || !strings.Contains(r.stderr, "warning") {
		t.Fatalf("custom: exit %d %q", r.code, r.stderr)
	}
	// A terminal view needs no desktop.
	if r := e.run("view", base, "--mode", "terminal", "--control"); r.code == 2 {
		t.Fatalf("terminal view refused: %q", r.stderr)
	}
	// Without --control a terminal link is one the relay refuses ("starting a
	// PTY needs control scope"), so it is refused here instead of printed.
	if r := e.run("view", base, "--mode", "terminal"); r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "needs --control") {
		t.Fatalf("view-only terminal: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
}

// The noVNC URL is a sandbox port URL, so it lives under the sandbox domain
// the API returns ("domain", sbx.<domain> in production), not under the CLI's
// own domain: https://6080-<id>.compute.anonalabs.com does not resolve.
func TestDesktopNoVNCUsesSandboxDomain(t *testing.T) {
	e := newEnv(t)
	desk := e.srv.AddSandbox("desktop")
	want := "https://6080-" + desk + "." + e.srv.Domain + "/vnc.html"
	for _, args := range [][]string{
		{"desktop", desk, "--mode", "novnc"},
		{"desktop", desk, "--mode", "novnc", "--force"},
	} {
		r := e.run(args...)
		if r.code != 0 || !strings.HasPrefix(strings.TrimSpace(r.stdout), want) {
			t.Errorf("%v: exit %d stdout %q (want prefix %q) stderr %q", args, r.code, r.stdout, want, r.stderr)
		}
	}
}

// Flag values the gateway would refuse are refused first, in flag terms.
func TestClientSideValidation(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("desktop")
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"view", id, "--ttl", "20s"}, "--ttl must be 30s to 10m"},
		{[]string{"view", id, "--ttl", "11m"}, "--ttl must be 30s to 10m"},
		{[]string{"preview", id, "3000", "--ttl", "30s"}, "--ttl must be 1m to 24h"},
		{[]string{"preview", id, "3000", "--ttl", "25h"}, "--ttl must be 1m to 24h"},
		{[]string{"mcp", "--http", "127.0.0.1:notaport"}, "--http port must be a number from 1 to 65535"},
		{[]string{"mcp", "--http", "127.0.0.1:-1"}, "--http port must be a number from 1 to 65535"},
		{[]string{"mcp", "--http", "127.0.0.1:70000"}, "--http port must be a number from 1 to 65535"},
		{[]string{"mcp", "--http", "nocolon"}, "--http must be HOST:PORT"},
		{[]string{"mcp", "--http", "0.0.0.0:8765"}, "loopback"},
		// --vnc serves an unauthenticated VNC server with control of the
		// desktop, so it must not listen beyond this machine either.
		{[]string{"desktop", id, "--vnc", "0.0.0.0:5901"}, "--vnc must be a loopback address"},
		{[]string{"desktop", id, "--vnc", ":5901"}, "--vnc must be a loopback address"},
		{[]string{"desktop", id, "--vnc", "203.0.113.20:5901"}, "--vnc must be a loopback address"},
		{[]string{"desktop", id, "--vnc", "5901"}, "--vnc must be HOST:PORT"},
		{[]string{"pause", id, "--mode", "filesystem"}, "not yet supported"},
		{[]string{"timeout", id, "0"}, "DURATION is positive"},
		{[]string{"timeout", id, "-5s"}, ""},
	}
	before := len(e.srv.Requests())
	for _, c := range cases {
		r := e.run(c.args...)
		if r.code != 2 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: exit %d stderr %q, want %q", c.args, r.code, r.stderr, c.want)
		}
		if strings.Contains(r.stderr, "lookup") || strings.Contains(r.stderr, "HTTP 400") {
			t.Errorf("%v: leaked a lower-level error: %q", c.args, r.stderr)
		}
	}
	if n := len(e.srv.Requests()); n != before {
		t.Fatalf("validation made %d requests", n-before)
	}
	// In range: the preview link is minted.
	if r := e.run("preview", id, "3000", "--ttl", "15m"); r.code != 0 {
		t.Fatalf("preview 15m: exit %d %q", r.code, r.stderr)
	}
}

// timeout never removes the deadline; info says so in words.
func TestTimeoutNever(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	r := e.must("timeout", id, "never")
	if !strings.Contains(r.stderr, "no time limit") {
		t.Fatalf("timeout never: %q", r.stderr)
	}
	if sb, _ := e.srv.Sandbox(id); sb.LastTimeout != -1 {
		t.Fatalf("sent timeout %d, want -1", sb.LastTimeout)
	}
	if r := e.must("info", id); !strings.Contains(r.stdout, "never (no time limit)") {
		t.Fatalf("info: %q", r.stdout)
	}
	if r := e.must("list"); !strings.Contains(r.stdout, "never") {
		t.Fatalf("list: %q", r.stdout)
	}
	got := jsonLines(t, e.must("--json", "timeout", id, "--", "-1").stdout)
	if len(got) != 1 || got[0]["timeout"] != float64(-1) {
		t.Fatalf("timeout -- -1 --json: %v", got)
	}
	got = jsonLines(t, e.must("--json", "timeout", id, "never").stdout)
	if len(got) != 1 || got[0]["timeout"] != float64(-1) || got[0]["end_at"] != nil {
		t.Fatalf("timeout never --json: %v", got)
	}
	e.must("timeout", id, "10m")
	if sb, _ := e.srv.Sandbox(id); sb.LastTimeout != 600 {
		t.Fatalf("sent timeout %d, want 600", sb.LastTimeout)
	}
}

// The gateway reads autoPause {"idleMinutes": n} as pause-on-timeout too, and
// no autoPause as the default idle pause, so create --idle-pause off sends
// autoPause false unless --auto-pause asked for pause-on-timeout.
func TestCreateIdlePauseAutoPause(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		args      []string
		autoPause bool
		idle      int  // -1: no idleMinutes sent
		sent      bool // autoPause sent at all
	}{
		{nil, false, -1, false},
		{[]string{"--idle-pause", "off"}, false, -1, true},
		{[]string{"--idle-pause", "0"}, false, -1, true},
		{[]string{"--idle-pause", "15m"}, true, 15, true},
		{[]string{"--auto-pause", "--idle-pause", "off"}, true, 0, true},
		{[]string{"--auto-pause"}, true, -1, true},
	}
	for _, c := range cases {
		r := e.must(append([]string{"create"}, c.args...)...)
		sb, ok := e.srv.Sandbox(strings.TrimSpace(r.stdout))
		if !ok {
			t.Fatalf("%v: no sandbox %q", c.args, r.stdout)
		}
		idle := -1
		if sb.IdleMinutes != nil {
			idle = *sb.IdleMinutes
		}
		if sb.AutoPause != c.autoPause || idle != c.idle || sb.AutoPauseSent != c.sent {
			t.Errorf("%v: autoPause %v (sent %v) idleMinutes %d, want %v (sent %v) %d", c.args, sb.AutoPause, sb.AutoPauseSent, idle, c.autoPause, c.sent, c.idle)
		}
	}
}

// create --timeout never (what the lifecycle docs show) sends the
// API's timeout -1 instead of failing as an invalid duration.
func TestCreateTimeoutNever(t *testing.T) {
	e := newEnv(t)
	for _, v := range []string{"never", "-1"} {
		r := e.must("create", "--timeout", v)
		id := strings.TrimSpace(r.stdout)
		sb, ok := e.srv.Sandbox(id)
		if !ok || sb.LastTimeout != -1 {
			t.Fatalf("create --timeout %s: sandbox %q sent timeout %d, want -1", v, id, sb.LastTimeout)
		}
		if r := e.must("info", id); !strings.Contains(r.stdout, "never (no time limit)") {
			t.Fatalf("info after create --timeout %s: %q", v, r.stdout)
		}
	}
	if r := e.run("create", "--timeout", "forever"); r.code != 2 || !strings.Contains(r.stderr, `"never"`) {
		t.Fatalf("create --timeout forever: exit %d %q", r.code, r.stderr)
	}
}

// preview --private must not claim a port is private while the sandbox-level
// allowPublicTraffic flag keeps every port open.
func TestPreviewPrivateTellsTheTruthOnAPublicSandbox(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")

	r := e.must("preview", id, "8000", "--private")
	if !strings.Contains(r.stdout, "is now private") {
		t.Fatalf("private sandbox: %q", r.stdout)
	}

	e.srv.SetAllowPublic(id, true)
	r = e.must("preview", id, "8000", "--private")
	if strings.Contains(r.stdout, "is now private") || !strings.Contains(r.stdout, "STILL reachable by anyone") ||
		!strings.Contains(r.stdout, "allowPublicTraffic") {
		t.Fatalf("public sandbox: %q", r.stdout)
	}
}

// A preview link on a sandbox that allows public traffic says, on stderr, that
// every port is already open; on a private sandbox it says nothing extra.
func TestPreviewLinkNotesAPublicSandbox(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")

	r := e.must("preview", id, "3000")
	if strings.Contains(r.stderr, "already public") {
		t.Fatalf("private sandbox: unexpected note %q", r.stderr)
	}

	e.srv.SetAllowPublic(id, true)
	r = e.must("preview", id, "3000")
	if !strings.Contains(r.stdout, "https://") {
		t.Fatalf("public sandbox: no link on stdout: %q", r.stdout)
	}
	if strings.Contains(r.stdout, "already public") {
		t.Fatalf("public sandbox: note on stdout: %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "every port you serve in this sandbox is already public") ||
		!strings.Contains(r.stderr, "--revoke does not close any port") ||
		!strings.Contains(r.stderr, `{"allowPublicTraffic": false}`) {
		t.Fatalf("public sandbox: stderr %q", r.stderr)
	}

	// JSON output stays clean and does not read access at all.
	before := len(e.srv.Requests())
	r = e.must("preview", id, "3000", "--json")
	if strings.Contains(r.stderr, "already public") {
		t.Fatalf("json: note on stderr %q", r.stderr)
	}
	for _, q := range e.srv.Requests()[before:] {
		if strings.HasSuffix(q.Path, "/access") {
			t.Fatalf("json: sent %s %s", q.Method, q.Path)
		}
	}
}

// A failed access read leaves the link and the exit code alone and adds no note.
func TestPreviewLinkSurvivesAFailedAccessRead(t *testing.T) {
	for _, status := range []int{403, 500} {
		e := newEnv(t)
		id := e.srv.AddSandbox("base")
		e.srv.SetAllowPublic(id, true)
		e.srv.InjectFault(fakee2b.Fault{Method: "GET", Path: "/v1/sandboxes/" + id + "/access", Status: status, Times: 100})
		r := e.run("preview", id, "3000")
		if r.code != 0 || !strings.Contains(r.stdout, "https://") {
			t.Fatalf("access %d: exit %d stdout %q stderr %q", status, r.code, r.stdout, r.stderr)
		}
		if strings.Contains(r.stderr, "already public") {
			t.Fatalf("access %d: note despite failed read: %q", status, r.stderr)
		}
		sent := false
		for _, q := range e.srv.Requests() {
			if q.Method == "GET" && strings.HasSuffix(q.Path, "/access") {
				sent = true
			}
		}
		if !sent {
			t.Fatalf("access %d: access was never read", status)
		}
	}
}
