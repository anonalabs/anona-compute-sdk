package cli_test

import (
	"strings"
	"testing"
)

// snapshot create, list, info, create --from-snapshot (by id and by name) and
// delete, with the requests they send.
func TestSnapshotCommands(t *testing.T) {
	e := newEnv(t)
	id := strings.TrimSpace(e.must("create", "-t", "python").stdout)

	snap := strings.TrimSpace(e.must("snapshot", "create", id, "--name", "ckpt").stdout)
	if !strings.HasPrefix(snap, "snap_") {
		t.Fatalf("snapshot create printed %q", snap)
	}
	if body := lastRequest(t, e, "POST", "/snapshots"); body["_path"] != "/sandboxes/"+id+"/snapshots" || body["name"] != "ckpt" {
		t.Fatalf("snapshot create body: %v", body)
	}

	lines := jsonLines(t, e.must("snapshot", "list", "--json").stdout)
	if len(lines) != 1 {
		t.Fatalf("list --json: %v", lines)
	}
	if lines[0]["snapshot_id"] != snap || lines[0]["source_sandbox_id"] != id || lines[0]["template_id"] != "python" {
		t.Fatalf("list --json: %v", lines[0])
	}
	if out := e.must("snapshot", "list").stdout; !strings.Contains(out, snap) || !strings.Contains(out, "ckpt") {
		t.Fatalf("list: %q", out)
	}
	if out := e.must("snapshot", "list", "--sandbox", "other").stderr; !strings.Contains(out, "No snapshots") {
		t.Fatalf("list --sandbox other: %q", out)
	}
	if out := e.must("snapshot", "info", "ckpt").stdout; !strings.Contains(out, snap) || !strings.Contains(out, "python") {
		t.Fatalf("info: %q", out)
	}

	for _, ref := range []string{snap, "ckpt"} {
		e.must("create", "--from-snapshot", ref)
		if body := lastRequest(t, e, "POST", "/v2/sandboxes"); body["templateID"] != ref {
			t.Fatalf("create --from-snapshot %s: %v", ref, body)
		}
	}
	// What a snapshot fixes cannot be set beside it.
	for _, args := range [][]string{
		{"create", "--from-snapshot", snap, "-t", "base"},
		{"create", "--from-snapshot", snap, "--size", "large"},
		{"create", "--from-snapshot", snap, "--no-internet"},
		{"snapshot", "create", id, "--filesystem"},
		{"snapshot", "delete", snap},
	} {
		if r := e.run(args...); r.code != 2 {
			t.Fatalf("%v: exit %d (%s)", args, r.code, r.stderr)
		}
	}

	if out := e.must("snapshot", "delete", "ckpt", "--yes").stdout; !strings.Contains(out, "Deleted snapshot ckpt") {
		t.Fatalf("delete: %q", out)
	}
	if body := lastRequest(t, e, "DELETE", "/v1/snapshots/ckpt"); body["_path"] != "/v1/snapshots/ckpt" {
		t.Fatalf("delete request: %v", body)
	}
	if r := e.run("snapshot", "info", snap); r.code == 0 {
		t.Fatalf("info after delete: exit 0 (%s)", r.stdout)
	}
}
