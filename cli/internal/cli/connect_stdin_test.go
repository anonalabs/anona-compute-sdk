package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// connect with a stdin that is not a terminal says so on stderr instead of
// waiting silently, and still accepts piped commands (no refusal).
func TestConnectHintsWhenStdinIsNotATerminal(t *testing.T) {
	e := newEnv(t)
	var created map[string]any
	if err := json.Unmarshal([]byte(e.must("create", "--json").stdout), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["sandbox_id"].(string)
	hint := "stdin is not a terminal: the shell reads commands from it until it ends. To run one command, use: anona-compute exec " + id + " -- <command>"
	for _, c := range []struct{ name, stdin string }{{"closed stdin", ""}, {"piped commands", "ls\nexit\n"}} {
		r := e.runIn(c.stdin, "connect", id)
		if !strings.Contains(r.stderr, hint) {
			t.Errorf("%s: stderr lacks the hint (exit %d):\n%s", c.name, r.code, r.stderr)
		}
		if strings.Contains(r.stderr, "refus") {
			t.Errorf("%s: piped input was refused:\n%s", c.name, r.stderr)
		}
	}
}
