package cli_test

import (
	"strings"
	"testing"
)

// A wrong argument count is a usage error, exit 2, as the README says, not
// the 1 cobra's own ExactArgs gave.
func TestArgCountIsUsageError(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"ask-help"}, {"ask-help", "a", "b"},
		{"ask-help", "wait"}, {"ask-help", "list"}, {"ask-help", "list", "a", "b"},
		{"ask-help", "done", "only-one"},
		{"integrations", "tailscale", "ssh"}, {"integrations", "tailscale", "ssh", "on", "off"},
	} {
		if r := e.run(args...); r.code != 2 {
			t.Errorf("%v: exit %d (%s), want 2", args, r.code, r.stderr)
		}
	}
}

// The root help lists every exit code, 6 included, and every array command.
func TestRootHelpExitCodesAndArrays(t *testing.T) {
	out := newEnv(t).must("--help").stdout
	for _, want := range []string{"  6    ask-help", "snapshot list", "ask-help list"} {
		if !strings.Contains(out, want) {
			t.Errorf("root help misses %q", want)
		}
	}
}

// completion is on for the four shells, offers no hidden command or flag, and
// never touches the network: the server here is never reached.
func TestCompletion(t *testing.T) {
	e := newEnv(t)
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		if r := e.must("completion", sh); !strings.Contains(r.stdout, "anona-compute") {
			t.Errorf("completion %s: %q", sh, r.stdout)
		}
	}
	cmds := e.must("__complete", "").stdout
	if !strings.Contains(cmds, "completion\t") || !strings.Contains(cmds, "create\t") {
		t.Errorf("command completion: %s", cmds)
	}
	if strings.Contains(cmds, "runners") {
		t.Errorf("a hidden command is offered: %s", cmds)
	}
	flags := e.must("__complete", "create", "--").stdout
	if !strings.Contains(flags, "--size") || strings.Contains(flags, "--spot") || strings.Contains(flags, "--capacity\t") {
		t.Errorf("create flag completion: %s", flags)
	}
	if got := len(e.srv.Requests()); got != 0 {
		t.Errorf("completion made %d requests", got)
	}
}
