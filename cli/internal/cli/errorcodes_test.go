package cli_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// createRefusal makes the next create answer status with error_code code, as
// the gateway does (Should-Retry: false, a JSON error body).
func createRefusal(e *env, status int, code string) {
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: status, Times: 1,
		Header: map[string]string{"Should-Retry": "false"},
		Body:   `{"code":` + strconv.Itoa(status) + `,"error_code":"` + code + `","message":"refused"}`})
}

func wantExit(t *testing.T, r result, want int) {
	t.Helper()
	if r.code != want {
		t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", r.code, want, r.stdout, r.stderr)
	}
}

// Credit is spent: a 402 is a quota, exit 5, not a general error.
func TestCreateCreditExhaustedExitsQuota(t *testing.T) {
	e := newEnv(t)
	createRefusal(e, 402, "credit_exhausted")
	wantExit(t, e.run("create"), 5)
}

// A 402 the CLI has no code for is still about paying: exit 5.
func TestBare402ExitsQuota(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 402, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: `{"code":402,"message":"payment required"}`})
	wantExit(t, e.run("create"), 5)
}

// Public ports are a paid-plan feature: the 403 is a plan limit, exit 5, not
// a refused credential.
func TestPublicPortsPaidOnlyExitsQuota(t *testing.T) {
	e := newEnv(t)
	createRefusal(e, 403, "public_ports_paid_only")
	wantExit(t, e.run("create"), 5)
}

// A quota sent as a 400 (a volume limit) is still a quota: exit 5.
func TestQuotaExceeded400ExitsQuota(t *testing.T) {
	e := newEnv(t)
	createRefusal(e, 400, "sandbox_quota_exceeded")
	wantExit(t, e.run("create"), 5)
}

// A team's network ceiling is a policy refusal, not a credential problem:
// exit 1, with a hint that says what to narrow on each path that can get it.
func TestNetworkCeilingExitsErrorWithHint(t *testing.T) {
	e := newEnv(t)
	ceiling := `{"code":403,"error_code":"network_ceiling","message":"the team's egress settings are a ceiling"}`

	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: ceiling})
	r := e.run("create", "--allow-out", "example.com")
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "Ask an owner or admin to change the team's network settings, or ask for less (fewer --allow-out") {
		t.Errorf("create: no ceiling hint in %q", r.stderr)
	}

	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: ceiling})
	r = e.run("create", "--from-snapshot", "snap1")
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "this snapshot keeps the network settings of the sandbox it was taken of") {
		t.Errorf("create --from-snapshot: no ceiling hint in %q", r.stderr)
	}

	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: ceiling})
	// run exits 125 for any failure of its own and keeps the detailed code
	// in --json's cli_code.
	r = e.run("run", "--json", "--allow-out", "example.com", "--", "true")
	wantExit(t, r, 125)
	if errObj := jsonLines(t, r.stderr)[0]["error"].(map[string]any); errObj["cli_code"] != float64(1) ||
		!strings.Contains(errObj["message"].(string), "or ask for less (fewer --allow-out") {
		t.Errorf("run: error envelope %v, want cli_code 1 with the ceiling hint", errObj)
	}

	id := e.srv.AddSandbox("base")
	e.srv.InjectFault(fakee2b.Fault{Method: "PUT", Path: "/sandboxes/" + id + "/network", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: ceiling})
	r = e.run("network", id, "--allow-out", "example.com")
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "this policy reaches past them") {
		t.Errorf("network update: no ceiling hint in %q", r.stderr)
	}

	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/sandboxes/" + id + "/fork", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"}, Body: ceiling})
	r = e.run("fork", id)
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "a fork keeps its parent's network settings") {
		t.Errorf("fork: no ceiling hint in %q", r.stderr)
	}
}

// A plain 403 is still a refused credential (exit 3), and so is
// network_scope_required, which a key with the right scope fixes.
func TestForbiddenWithoutCodeAndScopeRequiredStayAuth(t *testing.T) {
	e := newEnv(t)
	createRefusal(e, 403, "")
	wantExit(t, e.run("create"), 3)

	id := e.srv.AddSandbox("base")
	e.srv.InjectFault(fakee2b.Fault{Method: "PUT", Path: "/sandboxes/" + id + "/network", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"},
		Body:   `{"code":403,"error_code":"network_scope_required","message":"needs sandboxes:network"}`})
	r := e.run("network", id, "--internet")
	wantExit(t, r, 3)
	if !strings.Contains(r.stderr, "sandboxes:network scope") {
		t.Errorf("network_scope_required hint missing: %q", r.stderr)
	}

	e.srv.InjectFault(fakee2b.Fault{Method: "PUT", Path: "/v1/sandboxes/" + id + "/ports/3000", Status: 403, Times: 1,
		Header: map[string]string{"Should-Retry": "false"},
		Body:   `{"code":403,"error_code":"network_scope_required","message":"needs sandboxes:network"}`})
	r = e.run("preview", id, "3000", "--public")
	wantExit(t, r, 3)
	if !strings.Contains(r.stderr, "Making a port public needs the sandboxes:network scope") {
		t.Errorf("preview --public: network_scope_required hint missing: %q", r.stderr)
	}
}

// A command that starts no sandbox does not wait for capacity: list gets the
// short budget (the first try and 3 retries) and fails, silently as to
// capacity, instead of waiting up to 10 minutes.
func TestListDoesNotWaitForCapacity(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(fakee2b.Fault{Method: "GET", Path: "/v2/sandboxes", Status: 503, Times: 6, Body: capacityBody,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "0"}})
	start := time.Now()
	r := e.run("list")
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("list took %v", took)
	}
	wantExit(t, r, 1)
	if got := countRequests(e, "GET", "/v2/sandboxes"); got != 4 {
		t.Errorf("GET /v2/sandboxes sent %d times, want 4 (the short budget)", got)
	}
	if strings.Contains(r.stderr, "waiting for capacity") {
		t.Errorf("list printed a capacity wait: %s", r.stderr)
	}
}

// fork starts sandboxes, so it waits for capacity like create. Its line says
// that it waits for room on its source's server, once inside the minute.
func TestForkWaitsForCapacityWithProgress(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/sandboxes/" + id + "/fork", Status: 503, Times: 5, Body: capacityBody,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "1"}})
	r := e.must("fork", id)
	if ids := strings.Fields(r.stdout); len(ids) != 1 {
		t.Fatalf("stdout = %q, want one fork", r.stdout)
	}
	const line = "no room on this sandbox's server right now, still trying for up to"
	if n := strings.Count(r.stderr, line); n != 1 {
		t.Errorf("progress lines = %d, want 1; stderr: %s", n, r.stderr)
	}
	if !strings.Contains(r.stderr, "stop with Ctrl+C or set --capacity-wait") {
		t.Errorf("progress does not say how to stop: %s", r.stderr)
	}
}

// When a fork's wait runs out, the error says nothing was forked and the
// source is untouched and still running.
func TestForkCapacityWaitRunsOut(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/sandboxes/" + id + "/fork", Status: 503, Times: 100, Body: capacityBody,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "1"}})
	r := e.run("fork", id, "--capacity-wait", "2s")
	wantExit(t, r, 1)
	for _, want := range []string{"no fork was made", id + " is untouched and still running", "after waiting 2s", "--capacity-wait"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q: %s", want, r.stderr)
		}
	}
	if strings.TrimSpace(r.stdout) != "" {
		t.Errorf("stdout = %q, want nothing", r.stdout)
	}
}

// A fork waits 2 minutes by default, a create 10; the variable sets both.
func TestForkCapacityWaitDefault(t *testing.T) {
	e := newEnv(t)
	for cmd, want := range map[string]string{"fork": "2m0s", "create": "10m0s"} {
		r := e.must(cmd, "--help")
		if !strings.Contains(r.stdout, "--capacity-wait duration") || !strings.Contains(r.stdout, "(default "+want+")") {
			t.Errorf("%s --help: want default %s:\n%s", cmd, want, r.stdout)
		}
	}
}

// run creates a sandbox, so it waits for capacity like create, with the
// same progress line on stderr.
func TestRunWaitsForCapacityWithProgress(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 503, Times: 5, Body: capacityBody,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "1"}})
	r := e.must("run", "--", "true")
	if n := strings.Count(r.stderr, "waiting for capacity:"); n != 1 {
		t.Errorf("progress lines = %d, want 1; stderr: %s", n, r.stderr)
	}
}

// The gateway's answer to a create it gave up waiting on is a 504 with
// Should-Retry: false: the sandbox may still start. --json says so with
// outcome_unknown, and the create is sent once.
func TestCreateUnknownOutcomeIsFlagged(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 504, Times: 1,
		Header: map[string]string{"Should-Retry": "false"},
		Body:   `{"code":504,"error_code":"sandbox_create_failed","message":"the outcome is unknown"}`})
	r := e.run("create", "--json")
	wantExit(t, r, 1)
	errObj := jsonLines(t, r.stderr)[0]["error"].(map[string]any)
	if errObj["outcome_unknown"] != true || errObj["error_code"] != "sandbox_create_failed" {
		t.Errorf("error envelope: %v", errObj)
	}
	if got := countRequests(e, "POST", "/v2/sandboxes"); got != 1 {
		t.Errorf("POST /v2/sandboxes sent %d times, want 1", got)
	}

	// An ordinary failure with the same code is not an unknown outcome.
	createRefusal(e, 500, "sandbox_create_failed")
	errObj = jsonLines(t, e.run("create", "--json").stderr)[0]["error"].(map[string]any)
	if _, has := errObj["outcome_unknown"]; has {
		t.Errorf("500 flagged outcome_unknown: %v", errObj)
	}
}
