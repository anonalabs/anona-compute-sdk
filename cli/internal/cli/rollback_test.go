package cli_test

import (
	"strings"
	"testing"
)

// rollback and recover: the request they send, recover picking the newest
// snapshot of the sandbox, and the refusals.
func TestRollbackCommands(t *testing.T) {
	e := newEnv(t)
	id := strings.TrimSpace(e.must("create", "-t", "python").stdout)
	other := strings.TrimSpace(e.must("create", "-t", "python").stdout)

	if r := e.run("recover", id); r.code != 1 || !strings.Contains(r.stderr, "no snapshot to recover from") {
		t.Fatalf("recover without snapshots: exit %d %q", r.code, r.stderr)
	}
	first := strings.TrimSpace(e.must("snapshot", "create", id, "--name", "ckpt").stdout)
	second := strings.TrimSpace(e.must("snapshot", "create", id).stdout)
	otherSnap := strings.TrimSpace(e.must("snapshot", "create", other).stdout)

	out := e.must("rollback", id, "ckpt").stdout
	if !strings.Contains(out, "Rolled sandbox "+id+" back to snapshot "+first) {
		t.Fatalf("rollback: %q", out)
	}
	if body := lastRequest(t, e, "POST", "/rollback"); body["_path"] != "/sandboxes/"+id+"/rollback" || body["snapshotID"] != "ckpt" {
		t.Fatalf("rollback body: %v", body)
	}

	r := e.must("recover", id)
	if body := lastRequest(t, e, "POST", "/rollback"); body["snapshotID"] != second {
		t.Fatalf("recover picked %v, want the newest %s", body["snapshotID"], second)
	}
	if !strings.Contains(r.stderr, "Rolling back to snapshot "+second) {
		t.Fatalf("recover stderr: %q", r.stderr)
	}
	e.must("recover", id, first)
	if body := lastRequest(t, e, "POST", "/rollback"); body["snapshotID"] != first {
		t.Fatalf("recover with a snapshot: %v", body)
	}

	lines := jsonLines(t, e.must("rollback", id, first, "--json").stdout)
	if len(lines) != 1 || lines[0]["sandbox_id"] != id || lines[0]["snapshot_id"] != first || lines[0]["status"] != "success" {
		t.Fatalf("rollback --json: %v", lines)
	}

	// Another sandbox's snapshot; unknown snapshot; wrong arguments.
	if r := e.run("rollback", id, otherSnap); r.code == 0 || !strings.Contains(r.stderr, "only to its own snapshots") {
		t.Fatalf("another sandbox's snapshot: exit %d %q", r.code, r.stderr)
	}
	if r := e.run("rollback", id, "nosuch"); r.code == 0 {
		t.Fatalf("unknown snapshot: exit 0")
	}
	for _, args := range [][]string{{"rollback", id}, {"rollback"}, {"recover"}, {"recover", id, first, "x"}} {
		if r := e.run(args...); r.code != 2 {
			t.Fatalf("%v: exit %d (%s)", args, r.code, r.stderr)
		}
	}
}
