package cli_test

import (
	"strings"
	"testing"
)

// A spot sandbox's pause, fork and snapshot are refused with a 409 and an
// error_code. The CLI must exit non-zero and say why; a refused pause used to
// be reported as "already paused" because every 409 read as one.
func TestSpotRefusalsAreErrors(t *testing.T) {
	e := newEnv(t)
	id := jsonLines(t, e.must("create", "-t", "base", "--metadata", "anona.capacity=spot", "--idle-pause", "off", "--json").stdout)[0]["sandbox_id"].(string)

	cases := []struct {
		args []string
		code string
	}{
		{[]string{"pause", id}, "spot_not_pausable"},
		{[]string{"fork", id}, "spot_not_snapshottable"},
		{[]string{"snapshot", "create", id}, "spot_not_snapshottable"},
	}
	for _, c := range cases {
		r := e.run(c.args...)
		if r.code != 1 || !strings.Contains(r.stderr, "spot sandbox") || !strings.Contains(r.stderr, c.code) {
			t.Errorf("%v: exit %d stdout %q stderr %q, want exit 1 naming the spot refusal", c.args, r.code, r.stdout, r.stderr)
		}
		if strings.Contains(r.stderr, "already paused") || strings.Contains(r.stderr, "Paused ") {
			t.Errorf("%v: reported success: %q", c.args, r.stderr)
		}
		r = e.run(append([]string{"--json"}, c.args...)...)
		l := jsonLines(t, r.stderr)
		if len(l) == 0 || r.stdout != "" {
			t.Fatalf("%v --json: stdout %q stderr %q", c.args, r.stdout, r.stderr)
		}
		obj, _ := l[0]["error"].(map[string]any)
		if r.code != 1 || obj["error_code"] != c.code || obj["status"] != float64(409) {
			t.Errorf("%v --json: exit %d %v", c.args, r.code, obj)
		}
	}
	// The sandbox was never paused.
	if st := jsonLines(t, e.must("info", id, "--json").stdout)[0]["state"]; st != "running" {
		t.Errorf("state after refused pause: %v", st)
	}
}
