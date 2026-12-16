package cli_test

import (
	"strings"
	"testing"
)

// A sandbox the gateway marks spot in its metadata shows as such in list, info
// and --json, and its interruption level once it is warned.
func TestSpotCreateListInfo(t *testing.T) {
	e := newEnv(t)
	// Without a Spot sandbox the table and info keep their old shape.
	first := jsonLines(t, e.must("create", "--json").stdout)[0]["sandbox_id"].(string)
	if out := e.must("list").stdout; strings.Contains(out, "CAPACITY") {
		t.Errorf("list with no spot sandbox has a CAPACITY column: %s", out)
	}
	if info := e.must("info", first).stdout; strings.Contains(info, "Capacity") || strings.Contains(info, "Interruption") {
		t.Errorf("on-demand info has capacity rows: %s", info)
	}
	created := jsonLines(t, e.must("create", "--metadata", "anona.capacity=spot", "--json").stdout)[0]
	if created["capacity"] != "spot" {
		t.Fatalf("create --json capacity %v, want spot", created["capacity"])
	}
	id := created["sandbox_id"].(string)
	warned := jsonLines(t, e.must("create", "--json",
		"--metadata", "anona.capacity=spot",
		"--metadata", "anona.interruption=notice",
		"--metadata", "anona.interruption_since=2026-12-01T10:00:00Z",
		"--metadata", "anona.interrupt_at=2026-12-01T10:02:00Z").stdout)[0]["sandbox_id"].(string)
	plain := jsonLines(t, e.must("create", "--json").stdout)[0]["sandbox_id"].(string)

	out := e.must("list").stdout
	if !strings.Contains(out, "CAPACITY") {
		t.Fatalf("list header: %s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, id) && !strings.Contains(l, " spot "):
			t.Errorf("spot row: %q", l)
		case strings.HasPrefix(l, warned) && !strings.Contains(l, "spot (notice)"):
			t.Errorf("warned row: %q", l)
		case strings.HasPrefix(l, plain) && (strings.Contains(l, "spot") || !strings.Contains(l, "on-demand")):
			t.Errorf("on-demand row: %q", l)
		}
	}

	for _, v := range jsonList(t, e.must("list", "--json").stdout) {
		want := map[string]string{id: "spot", warned: "spot", plain: "on-demand", first: "on-demand"}[v["sandbox_id"].(string)]
		if v["capacity"] != want {
			t.Errorf("list --json %s capacity %v, want %s", v["sandbox_id"], v["capacity"], want)
		}
		if v["sandbox_id"] == warned && (v["interruption"] != "notice" || v["interrupt_at"] == nil) {
			t.Errorf("list --json warned: %v", v)
		}
	}

	info := e.must("info", warned).stdout
	if !strings.Contains(info, "Capacity") || !strings.Contains(info, "spot") || !strings.Contains(info, "Interruption") {
		t.Errorf("info: %s", info)
	}
	if info := e.must("info", plain).stdout; strings.Contains(info, "Capacity") || strings.Contains(info, "Interruption") {
		t.Errorf("on-demand info: %s", info)
	}
}

// --spot and --capacity are not create or run flags.
func TestCreateRejectsCapacityFlags(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{{"create", "--spot"}, {"create", "--capacity", "other"}, {"run", "--spot", "true"}} {
		want := 2
		if args[0] == "run" {
			want = 125 // run passes the remote status through and uses 125 for its own failures
		}
		if r := e.run(args...); r.code != want || !strings.Contains(r.stderr, "unknown flag") {
			t.Errorf("%v: exit %d %q, want %d unknown flag", args, r.code, r.stderr, want)
		}
	}
}
