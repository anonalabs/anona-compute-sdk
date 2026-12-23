package cli_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

var uuidKey = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// posts returns the recorded requests to method path.
func (e *env) posts(path string) []fakee2b.Request {
	var out []fakee2b.Request
	for _, r := range e.srv.Requests() {
		if r.Method == "POST" && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func idemKeys(reqs []fakee2b.Request) []string {
	var out []string
	for _, r := range reqs {
		out = append(out, r.Header.Get("Idempotency-Key"))
	}
	return out
}

// The gateway's answers to a keyed create, as fakee2b faults.
var (
	retry503 = fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 503,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "0"},
		Body:   `{"code":503,"error_code":"sandbox_create_failed","message":"nothing was created; try again"}`}
	unknown504 = fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 504,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "0"},
		Body:   `{"code":504,"error_code":"sandbox_create_failed","message":"the sandbox did not start in time; the outcome is unknown"}`}
	inProgress409 = fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 409,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "0"},
		Body:   `{"code":409,"error_code":"idempotency_in_progress","message":"the first request with this Idempotency-Key has not finished yet; retry with the same key"}`}
)

func times(f fakee2b.Fault, n int) fakee2b.Fault { f.Times = n; return f }

// Every create carries a fresh lowercase UUID as its key, and --json prints it.
func TestCreateSendsIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	r := e.must("create", "--json")
	keys := idemKeys(e.posts("/v2/sandboxes"))
	if len(keys) != 1 || !uuidKey.MatchString(keys[0]) {
		t.Fatalf("Idempotency-Key %q, want one lowercase UUID", keys)
	}
	if got := jsonLines(t, r.stdout)[0]["idempotency_key"]; got != keys[0] {
		t.Errorf("--json idempotency_key %v, want %s", got, keys[0])
	}
}

// A Should-Retry 503 is retried with the same key and the same body bytes, or
// the server would answer the retry with a mismatch.
func TestCreateRetryReusesKeyAndBody(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(times(retry503, 1))
	e.must("create", "--metadata", "a=b", "--env", "X=1", "--timeout", "1h")
	reqs := e.posts("/v2/sandboxes")
	if len(reqs) != 2 {
		t.Fatalf("%d creates sent, want 2", len(reqs))
	}
	if k := idemKeys(reqs); k[0] == "" || k[0] != k[1] {
		t.Errorf("keys %q, want the same key twice", k)
	}
	if reqs[0].Body != reqs[1].Body {
		t.Errorf("bodies differ:\n%s\n%s", reqs[0].Body, reqs[1].Body)
	}
}

// The keyed unknown-outcome 504 says Should-Retry: true; the retry with the
// same key returns the sandbox the first attempt made, and no second one.
func TestCreateKeyedUnknownOutcomeRecovers(t *testing.T) {
	e := newEnv(t)
	f := times(unknown504, 1)
	f.AfterHandling = true // the sandbox was made; only the answer was lost
	e.srv.InjectFault(f)
	r := e.must("create")
	if n := e.srv.SandboxCount(); n != 1 {
		t.Fatalf("%d sandboxes made, want 1", n)
	}
	if e.srv.IdempotentReplays() != 1 {
		t.Errorf("replays = %d, want 1", e.srv.IdempotentReplays())
	}
	id := strings.TrimSpace(r.stdout)
	if _, ok := e.srv.Sandbox(id); !ok {
		t.Errorf("printed %q, not the sandbox the first attempt made", id)
	}
	if k := idemKeys(e.posts("/v2/sandboxes")); len(k) != 2 || k[0] != k[1] {
		t.Errorf("keys %q, want the same key twice", k)
	}
}

// A 409 idempotency_in_progress is retried and then succeeds.
func TestCreateInProgressIsRetried(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(times(inProgress409, 1))
	r := e.must("create")
	if _, ok := e.srv.Sandbox(strings.TrimSpace(r.stdout)); !ok {
		t.Fatalf("stdout %q is not a sandbox", r.stdout)
	}
	if k := idemKeys(e.posts("/v2/sandboxes")); len(k) != 2 || !uuidKey.MatchString(k[0]) || k[0] != k[1] {
		t.Errorf("keys %q, want the same key twice", k)
	}
}

// When the retries run out on the unknown outcome, the failure says so and
// carries the key: in --json, and as a rerun hint in human output.
func TestCreateUnknownOutcomeExhaustedReportsKey(t *testing.T) {
	for _, f := range []fakee2b.Fault{unknown504, inProgress409} {
		e := newEnv(t)
		e.srv.InjectFault(times(f, 10))
		r := e.run("create", "--json")
		if r.code != 1 {
			t.Fatalf("%d: exit %d, want 1; stderr %s", f.Status, r.code, r.stderr)
		}
		keys := idemKeys(e.posts("/v2/sandboxes"))
		if len(keys) != 4 {
			t.Errorf("%d: %d attempts, want 4 (3 retries)", f.Status, len(keys))
		}
		errObj, _ := jsonLines(t, r.stderr)[0]["error"].(map[string]any)
		if errObj["outcome_unknown"] != true || errObj["idempotency_key"] != keys[0] {
			t.Errorf("%d: error %v, want outcome_unknown true and idempotency_key %s", f.Status, errObj, keys[0])
		}

		e = newEnv(t)
		e.srv.InjectFault(times(f, 10))
		r = e.run("create")
		key := idemKeys(e.posts("/v2/sandboxes"))[0]
		if want := "rerun the same `anona-compute create` with --idempotency-key " + key; !strings.Contains(r.stderr, want) {
			t.Errorf("%d: stderr %q has no %q", f.Status, r.stderr, want)
		}
		if r.stdout != "" {
			t.Errorf("%d: stdout %q", f.Status, r.stdout)
		}

		// One create of a batch is rerun on its own, without --count.
		e = newEnv(t)
		e.srv.InjectFault(times(f, 10))
		r = e.run("create", "--count", "2", "--parallel", "1")
		if want := "without --count, and with --idempotency-key " + idemKeys(e.posts("/v2/sandboxes"))[0]; !strings.Contains(r.stderr, want) {
			t.Errorf("%d: batch stderr %q has no %q", f.Status, r.stderr, want)
		}
	}
}

// A server that predates keyed retries answers the unknown outcome with
// Should-Retry: false even with a key: no retry, and the key is still printed.
func TestCreateUnknownOutcomeOldServer(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) { s.IgnoreIdempotency = true })
	f := times(unknown504, 1)
	f.Header = map[string]string{"Should-Retry": "false"}
	e.srv.InjectFault(f)
	r := e.run("create", "--json")
	keys := idemKeys(e.posts("/v2/sandboxes"))
	if r.code != 1 || len(keys) != 1 {
		t.Fatalf("exit %d after %d attempts, want 1 and 1", r.code, len(keys))
	}
	errObj, _ := jsonLines(t, r.stderr)[0]["error"].(map[string]any)
	if errObj["outcome_unknown"] != true || errObj["idempotency_key"] != keys[0] {
		t.Errorf("error %v", errObj)
	}
	// And a create against it still works.
	e.must("create")
}

// create --count 3 makes three creates with three different keys.
func TestCreateCountDistinctKeys(t *testing.T) {
	e := newEnv(t)
	r := e.must("create", "--count", "3", "--json")
	keys := idemKeys(e.posts("/v2/sandboxes"))
	seen := map[string]bool{}
	for _, k := range keys {
		if !uuidKey.MatchString(k) {
			t.Errorf("key %q", k)
		}
		seen[k] = true
	}
	if len(keys) != 3 || len(seen) != 3 {
		t.Fatalf("keys %q, want 3 distinct", keys)
	}
	for _, l := range jsonLines(t, r.stdout) {
		if !seen[l["idempotency_key"].(string)] {
			t.Errorf("printed key %v was not sent", l["idempotency_key"])
		}
	}
}

// fork --count 2 is one request with one key, and its retry reuses it.
func TestForkOneKeyReusedOnRetry(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	path := "/sandboxes/" + id + "/fork"
	f := times(retry503, 1)
	f.Path = path
	e.srv.InjectFault(f)
	r := e.must("fork", id, "--count", "2", "--json")
	reqs := e.posts(path)
	if len(reqs) != 2 {
		t.Fatalf("%d fork requests, want 2", len(reqs))
	}
	k := idemKeys(reqs)
	if !uuidKey.MatchString(k[0]) || k[0] != k[1] || reqs[0].Body != reqs[1].Body {
		t.Fatalf("keys %q bodies %q, want one key and one body", k, []string{reqs[0].Body, reqs[1].Body})
	}
	lines := jsonLines(t, r.stdout)
	if len(lines) != 2 {
		t.Fatalf("stdout %q, want 2 forks", r.stdout)
	}
	for _, l := range lines {
		if l["idempotency_key"] != k[0] {
			t.Errorf("fork line %v, want idempotency_key %s", l, k[0])
		}
	}
}

// run creates with one key.
func TestRunSendsIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	r := e.must("run", "--json", "--", "true")
	keys := idemKeys(e.posts("/v2/sandboxes"))
	if len(keys) != 1 || !uuidKey.MatchString(keys[0]) {
		t.Fatalf("keys %q, want one UUID", keys)
	}
	if got := jsonLines(t, r.stdout)[0]["idempotency_key"]; got != keys[0] {
		t.Errorf("created line idempotency_key %v, want %s", got, keys[0])
	}
}

// --idempotency-key is sent as given, and validated before anything is sent.
func TestIdempotencyKeyFlag(t *testing.T) {
	e := newEnv(t)
	e.must("create", "--idempotency-key", "my-retry-1")
	id := e.srv.AddSandbox("base")
	e.must("fork", id, "--idempotency-key", "fork-retry-1")
	e.must("run", "--idempotency-key", "run-retry-1", "--", "true")
	if k := idemKeys(e.posts("/v2/sandboxes")); len(k) != 2 || k[0] != "my-retry-1" || k[1] != "run-retry-1" {
		t.Errorf("create keys %q", k)
	}
	if k := idemKeys(e.posts("/sandboxes/" + id + "/fork")); len(k) != 1 || k[0] != "fork-retry-1" {
		t.Errorf("fork keys %q", k)
	}

	before := len(e.srv.Requests())
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"create", "--idempotency-key", "Not_Valid"}, 2},
		{[]string{"create", "--idempotency-key", strings.Repeat("a", 256)}, 2},
		{[]string{"create", "--idempotency-key", "ok-key", "--count", "2"}, 2},
		{[]string{"fork", id, "--idempotency-key", "UPPER"}, 2},
		// run passes the command's exit code through, so its own failures are 125.
		{[]string{"run", "--idempotency-key", "bad key", "--", "true"}, 125},
	} {
		if r := e.run(c.args...); r.code != c.code || !strings.Contains(r.stderr, "--idempotency-key") {
			t.Errorf("%v: exit %d, stderr %q; want %d naming the flag", c.args, r.code, r.stderr, c.code)
		}
	}
	if n := len(e.srv.Requests()); n != before {
		t.Errorf("%d requests sent for refused flags", n-before)
	}
}

// A mismatch the CLI caused is reported as a bug; one from a reused
// --idempotency-key with other options says to keep the options.
func TestIdempotencyMismatch(t *testing.T) {
	e := newEnv(t)
	e.srv.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 409, Times: 1,
		Header: map[string]string{"Should-Retry": "false"},
		Body:   `{"code":409,"error_code":"idempotency_request_mismatch","message":"this Idempotency-Key was already used with a different request"}`})
	r := e.run("create")
	if r.code != 1 || !strings.Contains(r.stderr, "this is a bug in anona-compute") {
		t.Fatalf("exit %d stderr %q, want 1 and a bug report", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, "rerun") {
		t.Errorf("a mismatch got a rerun hint: %q", r.stderr)
	}

	e.must("create", "--idempotency-key", "k1", "--timeout", "300s")
	r = e.run("create", "--idempotency-key", "k1", "--timeout", "600s")
	if r.code != 1 || !strings.Contains(r.stderr, "already used with different options") || strings.Contains(r.stderr, "bug") {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	// The same options get the same sandbox back.
	first := e.must("create", "--idempotency-key", "k2")
	again := e.must("create", "--idempotency-key", "k2")
	if first.stdout != again.stdout {
		t.Errorf("rerun with the key printed %q, first %q", again.stdout, first.stdout)
	}
}
