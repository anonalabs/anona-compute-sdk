package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// helpFake serves the gateway's help request routes. status is what a GET answers; a "wait" reaches it as the
// long-poll the real gateway holds open.
type helpFake struct {
	mu      sync.Mutex
	status  string
	flipAt  int // the GET number from which status is flipTo
	flipTo  string
	gets    int
	posts   []map[string]any
	headers []http.Header
}

// set changes what a GET answers, under the lock the handlers take.
func (f *helpFake) set(status string, flipAt int, flipTo string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.flipAt, f.flipTo = status, flipAt, flipTo
}

func (f *helpFake) getCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets
}

func (f *helpFake) raised() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.posts...)
}

func (f *helpFake) sentHeaders() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers...)
}

func newHelpEnv(t *testing.T) (*env, *helpFake) {
	t.Helper()
	f := &helpFake{status: "open"}
	mux := http.NewServeMux()
	js := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	req := func(status string) map[string]any {
		return map[string]any{"id": "r-1", "sandboxId": "sbx-1", "reason": "login needed", "status": status,
			"createdAt": "2026-12-07T10:00:00Z", "expiresAt": "2026-12-07T10:15:00Z"}
	}
	post := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.posts = append(f.posts, body)
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		js(w, 201, req("open"))
	}
	get := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.gets++
		st := f.status
		if f.flipAt > 0 && f.gets >= f.flipAt {
			st = f.flipTo
		}
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		js(w, 200, req(st))
	}
	// A team with help requests turned off: the gateway answers as for a route it does not have.
	notOn := func(w http.ResponseWriter, r *http.Request) bool {
		if r.PathValue("id") != "sbx-off" && r.Header.Get("X-Anona-Help-Token") != "off" {
			return false
		}
		js(w, 404, map[string]any{"code": 404, "message": "route not found: " + r.Method + " " + r.URL.Path})
		return true
	}
	mux.HandleFunc("POST /v1/sandboxes/{id}/help-requests", func(w http.ResponseWriter, r *http.Request) {
		if notOn(w, r) {
			return
		}
		if r.Header.Get("X-API-Key") != testKey {
			w.WriteHeader(401)
			return
		}
		post(w, r)
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/help-requests", func(w http.ResponseWriter, r *http.Request) {
		if !notOn(w, r) {
			js(w, 200, map[string]any{"requests": []any{}})
		}
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/help-requests/{rid}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != testKey {
			w.WriteHeader(401)
			return
		}
		get(w, r)
	})
	mux.HandleFunc("POST /v1/sandbox-help/requests", func(w http.ResponseWriter, r *http.Request) {
		if notOn(w, r) {
			return
		}
		if r.Header.Get("X-Anona-Help-Token") != "tok" || r.Header.Get("X-Anona-Sandbox") != "sbx-1" {
			js(w, 401, map[string]any{"code": 401, "message": "unauthorized"})
			return
		}
		post(w, r)
	})
	mux.HandleFunc("GET /v1/sandbox-help/requests/{rid}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Anona-Help-Token") != "tok" {
			js(w, 401, map[string]any{"code": 401, "message": "unauthorized"})
			return
		}
		get(w, r)
	})
	mux.HandleFunc("POST /v1/sandboxes/{id}/help-requests/{rid}/done", func(w http.ResponseWriter, r *http.Request) {
		js(w, 200, req("done"))
	})
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	e := newEnv(t)
	e.url = hs.URL
	return e, f
}

// From outside, with --sandbox: the caller's own key, and the wait ends when the request is done.
func TestHelpRequestFromOutsideWaitsForDone(t *testing.T) {
	e, f := newHelpEnv(t)
	f.set("open", 2, "done")
	r := e.must("ask-help", "login needed", "--sandbox", "sbx-1", "--message", "MFA", "--wait", "5m")
	if !strings.Contains(r.stdout, "r-1 done") {
		t.Fatalf("stdout %q", r.stdout)
	}
	posts := f.raised()
	if len(posts) != 1 || posts[0]["reason"] != "login needed" || posts[0]["message"] != "MFA" || posts[0]["timeoutSeconds"] != float64(300) {
		t.Fatalf("raised %v", posts)
	}
}

// Inside a sandbox: only the platform's token and URL, and no login is needed.
func TestHelpRequestFromInsideUsesTheSandboxToken(t *testing.T) {
	e, f := newHelpEnv(t)
	f.set("done", 0, "")
	e.extra["ANONA_COMPUTE_API_KEY"] = ""
	e.extra["ANONA_HELP_TOKEN"] = "tok"
	e.extra["ANONA_HELP_URL"] = e.url
	e.extra["ANONA_SANDBOX_ID"] = "sbx-1"
	r := e.must("ask-help", "approve", "--wait", "1m")
	if !strings.Contains(r.stdout, "r-1 done") {
		t.Fatalf("stdout %q stderr %q", r.stdout, r.stderr)
	}
	for _, h := range f.sentHeaders() {
		if h.Get("X-API-Key") != "" {
			t.Fatal("an API key was sent from inside the sandbox")
		}
	}
	// Without the token it says what to do instead of failing obscurely.
	e.extra["ANONA_HELP_TOKEN"] = ""
	if r := e.run("ask-help", "approve"); r.code != 2 || !strings.Contains(r.stderr, "--sandbox") {
		t.Fatalf("no token: exit %d %q", r.code, r.stderr)
	}
}

// A request that timed out exits 6, so a script can tell it from an error.
func TestHelpRequestTimedOutExitsSix(t *testing.T) {
	e, f := newHelpEnv(t)
	f.set("timed_out", 0, "")
	r := e.run("ask-help", "login", "--sandbox", "sbx-1")
	if r.code != 6 || !strings.Contains(r.stderr, "timed out") {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestHelpRequestWaitZeroReturnsAtOnce(t *testing.T) {
	e, f := newHelpEnv(t)
	start := time.Now()
	r := e.must("ask-help", "login", "--sandbox", "sbx-1", "--wait", "0")
	if !strings.Contains(r.stdout, "r-1 open") || f.getCount() != 0 || time.Since(start) > 10*time.Second {
		t.Fatalf("stdout %q gets %d", r.stdout, f.getCount())
	}
	if r := e.run("ask-help", "login", "--sandbox", "sbx-1", "--wait", "5s"); r.code != 2 {
		t.Fatalf("a --wait under 30s: exit %d", r.code)
	}
}

func TestHelpRequestDone(t *testing.T) {
	e, _ := newHelpEnv(t)
	r := e.must("ask-help", "done", "sbx-1", "r-1")
	if !strings.Contains(r.stdout, "r-1 done") {
		t.Fatalf("stdout %q", r.stdout)
	}
}

// It is listed in help for everyone, with no switch to turn on.
func TestHelpRequestIsListed(t *testing.T) {
	e := newEnv(t)
	if r := e.must("--help"); !strings.Contains(r.stdout, "ask-help") {
		t.Fatalf("ask-help not listed:\n%s", r.stdout)
	}
}

// A team with help requests turned off is told so, from outside and from inside, instead of seeing the
// gateway's "route not found"; it exits 4 like any other 404.
func TestHelpRequestSaysWhenTurnedOff(t *testing.T) {
	e, _ := newHelpEnv(t)
	check := func(r result) {
		t.Helper()
		if r.code != 4 || !strings.Contains(r.stderr, "not turned on for this team") || strings.Contains(r.stderr, "route not found") {
			t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
		}
	}
	check(e.run("ask-help", "login", "--sandbox", "sbx-off"))
	check(e.run("ask-help", "list", "sbx-off"))
	e.extra["ANONA_HELP_TOKEN"] = "off"
	e.extra["ANONA_HELP_URL"] = e.url
	e.extra["ANONA_SANDBOX_ID"] = "sbx-1"
	check(e.run("ask-help", "login"))
}
