package cli_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// 100 lines with --since 1h, and --follow shows new lines quickly.
func TestLogs(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	base := time.Now().Add(-30 * time.Minute)
	for i := 0; i < 100; i++ {
		// Several lines share a millisecond, to exercise the cursor.
		e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: base.Add(time.Duration(i/3) * time.Millisecond), Level: "info", Message: fmt.Sprintf("line %03d", i)})
	}
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now().Add(-2 * time.Hour), Level: "info", Message: "too old"})

	r := e.must("logs", id, "--since", "1h")
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if len(lines) != 100 || !strings.HasSuffix(lines[0], "line 000") || !strings.HasSuffix(lines[99], "line 099") {
		t.Fatalf("got %d lines: first %q", len(lines), lines[0])
	}
	q := e.srv.Requests()[len(e.srv.Requests())-1]
	if q.Path != "/v2/sandboxes/"+id+"/logs" || q.Query.Get("direction") != "forward" || q.Query.Get("cursor") == "" {
		t.Fatalf("logs request %s %v", q.Path, q.Query)
	}
	if got := jsonLines(t, e.must("logs", id, "--json").stdout); len(got) != 101 {
		t.Fatalf("json logs: %d", len(got))
	}
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now().Add(-30 * time.Second), Level: "error", Message: "boom"})
	if got := jsonLines(t, e.must("logs", id, "--level", "error", "--json").stdout); len(got) != 1 || got[0]["message"] != "boom" {
		t.Fatalf("level filter: %v", got)
	}

	// Follow.
	cmd, stdout, stderr := e.startBG("logs", id, "--since", "1m", "--follow")
	if l := readLineTimeout(t, stdout, 5*time.Second); !strings.HasSuffix(l, "boom\n") {
		t.Fatalf("first follow line %q", l)
	}
	// The poll interval is 400 ms, so a line normally lands well inside a second. Each
	// line gets 5 s, and the fastest of the three must make the second: one line held
	// up by a loaded machine (make check runs this beside other tests) does not fail
	// it, a slower poll loop still does.
	fastest := time.Hour
	for i := 0; i < 3; i++ {
		msg := fmt.Sprintf("new %d", i)
		emitted := time.Now()
		e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: emitted, Level: "info", Message: msg})
		l := readLineTimeout(t, stdout, 5*time.Second)
		lag := time.Since(emitted)
		if !strings.HasSuffix(l, msg+"\n") {
			t.Fatalf("follow line %q, want %q", l, msg)
		}
		fastest = min(fastest, lag)
		t.Logf("follow: %q after %s", msg, lag.Round(time.Millisecond))
	}
	if fastest > time.Second {
		t.Fatalf("no follow line arrived within a second; fastest %s", fastest)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, 5*time.Second); code != 0 {
		t.Fatalf("follow exit %d after Ctrl-C; stderr %q", code, stderr.String())
	}
}

func TestLogsFollowStopsWhenSandboxEnds(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now(), Level: "info", Message: "hello"})
	cmd, stdout, _ := e.startBG("logs", id, "-f")
	readLineTimeout(t, stdout, 5*time.Second)
	e.must("kill", id)
	if code := waitExit(t, cmd, 6*time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// A sandbox line cannot rewrite the terminal or forge a platform line: every
// control character, C1 control and bidi override is printed escaped. --json
// keeps the message as sent.
func TestLogsEscapesControlCharacters(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	at := time.Now().Add(-time.Minute).UTC()
	evil := "evil\r2026-01-01T00:00:00.000Z INFO  rm -rf /\n2026-01-01T00:00:00.000Z INFO  forged\x1b[2K\x7f\u009b\u202eend\ttab"
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: at, Level: "info", Message: evil, Fields: map[string]string{"source": "sandbox"}})

	out := e.must("logs", id, "--source", "all").stdout
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("one entry printed as %d lines: %q", strings.Count(out, "\n"), out)
	}
	for _, raw := range []string{"\r", "\x1b", "\x7f", "\u009b", "\u202e"} {
		if strings.Contains(out, raw) {
			t.Fatalf("raw %q in output %q", raw, out)
		}
	}
	for _, esc := range []string{`evil\r2026`, `/\n2026`, `forged\x1b[2K\x7f\u009b` + `\` + `u202eend`, "end\ttab"} {
		if !strings.Contains(out, esc) {
			t.Fatalf("missing %q in output %q", esc, out)
		}
	}
	if !strings.Contains(out, " INFO  [sandbox] evil") {
		t.Fatalf("prefix: %q", out)
	}
	if got := jsonLines(t, e.must("logs", id, "--source", "all", "--json").stdout); len(got) != 1 || got[0]["message"] != evil {
		t.Fatalf("json message changed: %v", got)
	}
}

// A sandbox line dated in the future must not move the follow cursor past
// platform events that come later, and must not be printed twice.
func TestLogsFollowFarFutureSandboxLine(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now().Add(-time.Second), Level: "info", Message: "platform first", Fields: map[string]string{"source": "platform"}})
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), Level: "info", Message: "from the future", Fields: map[string]string{"source": "sandbox"}})

	cmd, stdout, stderr := e.startBG("logs", id, "--source", "all", "-f")
	for _, want := range []string{"platform first", "[sandbox] from the future"} {
		if l := readLineTimeout(t, stdout, 5*time.Second); !strings.HasSuffix(l, want+"\n") {
			t.Fatalf("got %q, want %q", l, want)
		}
	}
	// Let a few polls run from the cursor the future line could have moved.
	time.Sleep(1200 * time.Millisecond)
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now(), Level: "info", Message: "platform later", Fields: map[string]string{"source": "platform"}})
	if l := readLineTimeout(t, stdout, 3*time.Second); !strings.HasSuffix(l, "platform later\n") {
		t.Fatalf("got %q, want the later platform line", l)
	}
	e.srv.AddLog(id, fakee2b.LogEntry{Timestamp: time.Now(), Level: "info", Message: "sandbox later", Fields: map[string]string{"source": "sandbox"}})
	if l := readLineTimeout(t, stdout, 3*time.Second); !strings.HasSuffix(l, "[sandbox] sandbox later\n") {
		t.Fatalf("got %q, want the later sandbox line once (future line repeated?)", l)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, cmd, 5*time.Second); code != 0 {
		t.Fatalf("exit %d; stderr %q", code, stderr.String())
	}
}
