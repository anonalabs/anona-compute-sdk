package cli_test

import (
	"strings"
	"testing"
)

// --spot sends capacity "spot"; list, info and --json then show it, and the
// interruption level once the sandbox is warned.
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
	created := jsonLines(t, e.must("create", "--spot", "--json").stdout)[0]
	if created["capacity"] != "spot" {
		t.Fatalf("create --json capacity %v, want spot", created["capacity"])
	}
	id := created["sandbox_id"].(string)
	if sb, _ := e.srv.Sandbox(id); sb.Metadata["anona.capacity"] != "spot" {
		t.Fatalf("server saw metadata %v, want anona.capacity=spot", sb.Metadata)
	}
	warned := jsonLines(t, e.must("create", "--spot", "--json",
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
		case strings.HasPrefix(l, id) && !strings.Contains(l, " tide "):
			t.Errorf("spot row: %q", l)
		case strings.HasPrefix(l, warned) && !strings.Contains(l, "tide (notice)"):
			t.Errorf("warned row: %q", l)
		case strings.HasPrefix(l, plain) && (strings.Contains(l, "tide") || !strings.Contains(l, "standard")):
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
	if !strings.Contains(info, "Capacity") || !strings.Contains(info, "tide") || !strings.Contains(info, "Interruption") {
		t.Errorf("info: %s", info)
	}
	if info := e.must("info", plain).stdout; strings.Contains(info, "Capacity") || strings.Contains(info, "Interruption") {
		t.Errorf("on-demand info: %s", info)
	}

	if r := e.run("create", "--spot", "--auto-pause"); r.code == 0 || !strings.Contains(r.stderr, "--spot") {
		t.Errorf("--spot --auto-pause: exit %d %s", r.code, r.stderr)
	}
}

// --capacity tide is --spot by another name; --capacity standard is the
// default. JSON keeps the wire values.
func TestCapacityFlagCreate(t *testing.T) {
	e := newEnv(t)
	tide := jsonLines(t, e.must("create", "--capacity", "tide", "--json").stdout)[0]
	if tide["capacity"] != "spot" {
		t.Fatalf("--capacity tide --json capacity %v, want spot", tide["capacity"])
	}
	if sb, _ := e.srv.Sandbox(tide["sandbox_id"].(string)); sb.Metadata["anona.capacity"] != "spot" {
		t.Fatalf("server saw metadata %v", sb.Metadata)
	}
	std := jsonLines(t, e.must("create", "--capacity", "standard", "--json").stdout)[0]
	if std["capacity"] != "on-demand" {
		t.Fatalf("--capacity standard --json capacity %v, want on-demand", std["capacity"])
	}
	if r := e.run("create", "--capacity", "cheap"); r.code == 0 || !strings.Contains(r.stderr, "--capacity") {
		t.Errorf("--capacity cheap: exit %d %s", r.code, r.stderr)
	}
}
