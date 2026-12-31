package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/mcpserver"
)

func newSandbox(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	if res.IsError {
		t.Fatalf("create: %v", res.Content)
	}
	return out["sandbox_id"].(string)
}

func TestForkSnapshotRollbackNotInReadOnlySession(t *testing.T) {
	cs, _ := connect(t, true)
	names := toolNames(t, cs)
	for _, n := range []string{"fork_sandbox", "snapshot_sandbox", "rollback_sandbox"} {
		for _, have := range names {
			if have == n {
				t.Errorf("%s offered in a read-only session", n)
			}
		}
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: n, Arguments: map[string]any{"sandbox_id": "x"}}); err == nil {
			t.Errorf("%s callable in a read-only session", n)
		}
	}
	// Listing snapshots changes nothing, so a viewer may.
	if out, res := call(t, cs, "list_snapshots", nil); res.IsError || out["snapshots"] == nil {
		t.Fatalf("list_snapshots: %v %v", out, res.Content)
	}
}

func TestForkSandbox(t *testing.T) {
	cs, fake := connect(t, false)
	id := newSandbox(t, cs)
	out, res := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": id, "count": 3, "timeout_seconds": 600})
	if res.IsError {
		t.Fatalf("fork: %v", res.Content)
	}
	forks, _ := out["forks"].([]any)
	if len(forks) != 3 || out["failed"].(float64) != 0 || out["source_sandbox_id"] != id {
		t.Fatalf("fork result %v", out)
	}
	for _, f := range forks {
		fid, _ := f.(map[string]any)["sandbox_id"].(string)
		if fid == "" || fid == id {
			t.Fatalf("fork entry %v", f)
		}
		if _, r := call(t, cs, "get_sandbox", map[string]any{"sandbox_id": fid}); r.IsError {
			t.Fatalf("fork %s does not exist: %v", fid, r.Content)
		}
	}
	var body string
	for _, r := range fake.Requests() {
		if r.Method == "POST" && strings.HasSuffix(r.Path, "/fork") {
			body = r.Body
		}
	}
	if !strings.Contains(body, `"count":3`) || !strings.Contains(body, `"timeout":600`) {
		t.Fatalf("fork body %s", body)
	}
	// Defaults: one fork, 300 s.
	if _, r := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": id}); r.IsError {
		t.Fatalf("default fork: %v", r.Content)
	}
	for _, r := range fake.Requests() {
		if r.Method == "POST" && strings.HasSuffix(r.Path, "/fork") {
			body = r.Body
		}
	}
	if !strings.Contains(body, `"count":1`) || !strings.Contains(body, `"timeout":300`) {
		t.Fatalf("default fork body %s", body)
	}
}

func TestForkSandboxRefusals(t *testing.T) {
	cs, _ := connect(t, false)
	id := newSandbox(t, cs)
	for _, args := range []map[string]any{
		{"sandbox_id": id, "count": 21},
		{"sandbox_id": id, "count": -1},
		{"sandbox_id": id, "timeout_seconds": 0},
		{"sandbox_id": "missing"},
	} {
		if _, res := call(t, cs, "fork_sandbox", args); !res.IsError {
			t.Errorf("%v: no error", args)
		}
	}
	if _, r := call(t, cs, "pause_sandbox", map[string]any{"sandbox_id": id}); r.IsError {
		t.Fatal(r.Content)
	}
	if _, res := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": id}); !res.IsError {
		t.Error("forked a paused sandbox")
	}
}

// The API answers a list with one entry per fork, each a sandbox or an error:
// a partly failed fork is a result, not a failed call.
func TestForkSandboxPartialFailure(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/sandboxes/src/fork" {
			w.WriteHeader(201)
			w.Write([]byte(`[{"sandbox":{"sandboxID":"f1","templateID":"tpl1","envdVersion":"0.2","clientID":"c"}},{"error":{"code":429,"message":"sandbox limit reached"}},{}]`))
			return
		}
		w.WriteHeader(404)
		w.Write([]byte(`{"code":404,"message":"nope"}`))
	}))
	t.Cleanup(hs.Close)
	srv := mcpserver.New(mcpserver.Config{API: &api.Client{BaseURL: hs.URL, APIKey: key, HTTP: hs.Client()}, Version: "test"})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	out, res := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": "src", "count": 3})
	if res.IsError {
		t.Fatalf("partial fork reported as a failed call: %v", res.Content)
	}
	b, _ := json.Marshal(out)
	forks := out["forks"].([]any)
	if len(forks) != 3 || out["failed"].(float64) != 2 {
		t.Fatalf("result %s", b)
	}
	if forks[0].(map[string]any)["sandbox_id"] != "f1" || forks[0].(map[string]any)["template_id"] != "tpl1" {
		t.Errorf("first fork %v", forks[0])
	}
	e := forks[1].(map[string]any)
	if e["error"] != "sandbox limit reached" || e["error_code"].(float64) != 429 || e["sandbox_id"] != nil {
		t.Errorf("second fork %v", e)
	}
	if forks[2].(map[string]any)["error"] == "" {
		t.Errorf("an empty entry must count as a failure: %v", forks[2])
	}
}

func TestSnapshotListAndRollback(t *testing.T) {
	cs, fake := connect(t, false)
	id := newSandbox(t, cs)
	other := newSandbox(t, cs)

	out, res := call(t, cs, "snapshot_sandbox", map[string]any{"sandbox_id": id, "name": " before-upgrade "})
	if res.IsError {
		t.Fatalf("snapshot: %v", res.Content)
	}
	snap, _ := out["snapshot_id"].(string)
	names, _ := out["names"].([]any)
	if snap == "" || out["source_sandbox_id"] != id || len(names) != 1 || names[0] != "before-upgrade" {
		t.Fatalf("snapshot %v", out)
	}
	if _, r := call(t, cs, "snapshot_sandbox", map[string]any{"sandbox_id": other}); r.IsError {
		t.Fatal(r.Content)
	}

	all, _ := call(t, cs, "list_snapshots", nil)
	if n := len(all["snapshots"].([]any)); n != 2 {
		t.Fatalf("all snapshots: %d", n)
	}
	mine, _ := call(t, cs, "list_snapshots", map[string]any{"sandbox_id": id})
	l := mine["snapshots"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["snapshot_id"] != snap {
		t.Fatalf("snapshots of %s: %v", id, mine)
	}

	// By name, then by ID.
	for _, ref := range []string{"before-upgrade", snap} {
		r, res := call(t, cs, "rollback_sandbox", map[string]any{"sandbox_id": id, "snapshot": ref})
		if res.IsError || r["sandbox_id"] != id || r["snapshot_id"] != snap || r["status"] != "success" {
			t.Fatalf("rollback to %q: %v %v", ref, r, res.Content)
		}
	}
	var body string
	for _, r := range fake.Requests() {
		if r.Method == "POST" && strings.HasSuffix(r.Path, "/rollback") {
			body = r.Body
		}
	}
	if !strings.Contains(body, `"snapshotID":"`+snap+`"`) {
		t.Fatalf("rollback body %s", body)
	}
}

func TestRollbackRefusals(t *testing.T) {
	cs, _ := connect(t, false)
	id := newSandbox(t, cs)
	other := newSandbox(t, cs)
	out, _ := call(t, cs, "snapshot_sandbox", map[string]any{"sandbox_id": other})
	foreign := out["snapshot_id"].(string)
	_, mine := call(t, cs, "snapshot_sandbox", map[string]any{"sandbox_id": id, "name": "keep"})
	if mine.IsError {
		t.Fatal(mine.Content)
	}
	for name, args := range map[string]map[string]any{
		"no snapshot":       {"sandbox_id": id},
		"unknown snapshot":  {"sandbox_id": id, "snapshot": "nope"},
		"another sandbox's": {"sandbox_id": id, "snapshot": foreign},
		"unknown sandbox":   {"sandbox_id": "missing", "snapshot": "keep"},
	} {
		if _, res := call(t, cs, "rollback_sandbox", args); !res.IsError {
			t.Errorf("%s: no error", name)
		}
	}
	if _, r := call(t, cs, "pause_sandbox", map[string]any{"sandbox_id": id}); r.IsError {
		t.Fatal(r.Content)
	}
	if _, res := call(t, cs, "rollback_sandbox", map[string]any{"sandbox_id": id, "snapshot": "keep"}); !res.IsError {
		t.Error("rolled back a paused sandbox")
	}
	if _, res := call(t, cs, "snapshot_sandbox", map[string]any{"sandbox_id": id}); !res.IsError {
		t.Error("snapshotted a paused sandbox")
	}
}

// What each tool says about cost and effect is what an agent decides on.
func TestForkSnapshotRollbackDescriptions(t *testing.T) {
	cs, _ := connect(t, false)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"fork_sandbox":     {"billed"},
		"snapshot_sandbox": {"billed", "keeps running"},
		"rollback_sandbox": {"REPLACES", "gone"},
	}
	for _, tl := range res.Tools {
		for _, w := range want[tl.Name] {
			if !strings.Contains(tl.Description, w) {
				t.Errorf("%s: description lacks %q", tl.Name, w)
			}
		}
		delete(want, tl.Name)
	}
	if len(want) != 0 {
		t.Errorf("tools missing: %v", want)
	}
}

// MCP clients decide whether to ask the user first from these hints, so they
// must match what each tool does.
func TestForkSnapshotRollbackAnnotations(t *testing.T) {
	cs, _ := connect(t, false)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// destructive: replaces or deletes existing state.
	want := map[string]bool{"fork_sandbox": false, "snapshot_sandbox": true, "rollback_sandbox": true, "list_snapshots": false}
	seen := 0
	for _, tl := range res.Tools {
		d, ok := want[tl.Name]
		if !ok {
			continue
		}
		seen++
		a := tl.Annotations
		if a.ReadOnlyHint != (tl.Name == "list_snapshots") {
			t.Errorf("%s: ReadOnlyHint %v", tl.Name, a.ReadOnlyHint)
		}
		if tl.Name == "list_snapshots" {
			continue
		}
		if a.DestructiveHint == nil || *a.DestructiveHint != d {
			t.Errorf("%s: DestructiveHint %v, want %v", tl.Name, a.DestructiveHint, d)
		}
	}
	if seen != len(want) {
		t.Errorf("saw %d of %d tools", seen, len(want))
	}
	for _, tl := range res.Tools {
		if tl.Name == "snapshot_sandbox" && !strings.Contains(tl.Description, "team-wide") {
			t.Errorf("snapshot_sandbox does not say names are team-wide: %s", tl.Description)
		}
	}
}

// A fork the server has no room for says that no copy was made and the
// source is untouched.
func TestForkSandboxNoRoom(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		w.Write([]byte(`{"code":503,"error_code":"sandbox_capacity_unavailable","message":"no room"}`))
	}))
	t.Cleanup(hs.Close)
	srv := mcpserver.New(mcpserver.Config{API: &api.Client{BaseURL: hs.URL, APIKey: key, HTTP: hs.Client(), CapacityWait: -1}, Version: "test"})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	_, res := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": "src"})
	if !res.IsError {
		t.Fatal("a fork with no room did not fail")
	}
	b, _ := json.Marshal(res.Content)
	for _, want := range []string{"no copy was made", "src is untouched and still running"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("error lacks %q: %s", want, b)
		}
	}
}
