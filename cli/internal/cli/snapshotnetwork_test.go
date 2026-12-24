package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// Network flags go with --from-snapshot in the create body, in the same fields
// a create from a template sends them in.
func TestCreateFromSnapshotSendsNetworkFlags(t *testing.T) {
	e := newEnv(t)
	id := strings.TrimSpace(e.must("create").stdout)
	e.must("snapshot", "create", id, "--name", "ckpt")

	file := filepath.Join(t.TempDir(), "net.json")
	if err := os.WriteFile(file, []byte(`{"denyOut":["203.0.113.0/24"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		flags             []string
		internet, network string // JSON of each body field
	}{
		{[]string{"--no-internet"}, "false", "null"},
		{[]string{"--no-internet", "--allow-out", "1.1.1.1"}, "false", `{"allowOut":["1.1.1.1"]}`},
		{[]string{"--vault-inject", "api.github.com:Authorization=bearer:gh_token"}, "null",
			`{"rules":{"api.github.com":[{"transform":{"headers":{"Authorization":"Bearer ${vault.gh_token}"}}}]}}`},
		{[]string{"--network-file", file}, "null", `{"denyOut":["203.0.113.0/24"]}`},
		{nil, "null", "null"},
	} {
		// From the snapshot and, unchanged, from a template.
		for _, from := range [][]string{{"--from-snapshot", "ckpt"}, {"-t", "base"}} {
			args := append(append([]string{"create"}, from...), c.flags...)
			e.must(args...)
			body := lastRequest(t, e, "POST", "/v2/sandboxes")
			internet, _ := json.Marshal(body["allow_internet_access"])
			network, _ := json.Marshal(body["network"])
			if body["templateID"] != from[1] || string(internet) != c.internet || string(network) != c.network {
				t.Errorf("%v: templateID %v, allow_internet_access %s, network %s", args, body["templateID"], internet, network)
			}
		}
	}
}

// A server that does not take network settings on a snapshot answers 400
// invalid_request: its message is shown, with a hint, and the exit is 1.
func TestCreateFromSnapshotNetworkRefused(t *testing.T) {
	e := newEnv(t)
	const msg = "network settings cannot be given when creating from snapshot snap_1: the sandbox runs under the network policy of the sandbox the snapshot was taken from"
	refuse := func() {
		e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 400, Times: 1,
			Header: map[string]string{"Should-Retry": "false"},
			Body:   `{"code":400,"error_code":"invalid_request","message":"` + msg + `"}`})
	}
	const hint = "not available on this account or server yet"
	// --template takes a snapshot's name, so it gets the hint too.
	for _, from := range []string{"--from-snapshot", "--template"} {
		refuse()
		r := e.run("create", from, "snap_1", "--no-internet")
		wantExit(t, r, 1)
		if !strings.Contains(r.stderr, msg) || !strings.Contains(r.stderr, hint) {
			t.Errorf("%s: stderr %q", from, r.stderr)
		}
	}
	refuse()
	r := e.run("run", "--json", "--from-snapshot", "snap_1", "--no-internet", "--", "true")
	wantExit(t, r, 125)
	errObj := jsonLines(t, r.stderr)[0]["error"].(map[string]any)
	if errObj["cli_code"] != float64(1) || !strings.Contains(errObj["message"].(string), hint) {
		t.Errorf("run: %v", errObj)
	}

	// Any other 400 gets no such hint.
	createRefusal(e, 400, "invalid_request")
	if r := e.run("create", "--from-snapshot", "snap_1", "--no-internet"); strings.Contains(r.stderr, hint) {
		t.Errorf("unrelated 400: %q", r.stderr)
	}
}

// A ceiling refusal blames what was asked for: the flags when they are given,
// else the snapshot's own policy.
func TestCreateFromSnapshotCeilingHintNamesTheFlags(t *testing.T) {
	e := newEnv(t)
	createRefusal(e, 403, "network_ceiling")
	r := e.run("create", "--from-snapshot", "snap_1", "--allow-out", "example.com")
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "ask for less (fewer --allow-out") {
		t.Errorf("stderr %q", r.stderr)
	}
}
