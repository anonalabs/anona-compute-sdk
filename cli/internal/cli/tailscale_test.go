package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestTailscaleCreateAndInfo(t *testing.T) {
	e := newEnv(t)
	plain := jsonLines(t, e.must("create", "--json").stdout)[0]["sandbox_id"].(string)
	if info := e.must("info", plain).stdout; strings.Contains(info, "Tailscale") {
		t.Errorf("plain info has a Tailscale row: %s", info)
	}
	id := jsonLines(t, e.must("create", "--tailscale", "--json").stdout)[0]["sandbox_id"].(string)
	info := e.must("info", id).stdout
	if want := "joined 100.64.0.7 (anona-" + id + ")"; !strings.Contains(info, "Tailscale") || !strings.Contains(info, want) {
		t.Errorf("info lacks %q: %s", want, info)
	}
	var v struct {
		Tailscale map[string]string `json:"tailscale"`
	}
	if err := json.Unmarshal([]byte(e.must("info", id, "--json").stdout), &v); err != nil {
		t.Fatal(err)
	}
	if v.Tailscale["state"] != "joined" || v.Tailscale["ip"] != "100.64.0.7" || v.Tailscale["hostname"] == "" {
		t.Errorf("info --json tailscale: %v", v.Tailscale)
	}
	for _, r := range e.srv.Requests() {
		if r.Method == "POST" && r.Path == "/v2/sandboxes" && strings.Contains(r.Body, `"tailscale":true`) {
			return
		}
	}
	t.Error("no create body carried tailscale:true")
}

func TestTailscaleRefusesFromSnapshot(t *testing.T) {
	e := newEnv(t)
	r := e.run("create", "--tailscale", "--from-snapshot", "snap")
	if r.code != 2 || !strings.Contains(r.stderr, "--tailscale") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestTailscaleConnectFromStdin(t *testing.T) {
	var mu sync.Mutex
	var body map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/integrations/tailscale", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(b, &body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"connected":true,"clientId":"k123","tag":"tag:anona","tailnet":"-","updatedAt":"2026-12-10T00:00:00Z"}`))
	})
	mux.HandleFunc("GET /v1/integrations/tailscale", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"connected":false}`))
	})
	mux.HandleFunc("DELETE /v1/integrations/tailscale", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL

	r := e.runIn("tskey-secret-value\n", "integrations", "tailscale", "connect", "--client-id", "k123")
	if r.code != 0 {
		t.Fatalf("connect: %+v", r)
	}
	if strings.Contains(r.stdout+r.stderr, "tskey-secret-value") {
		t.Errorf("secret echoed: %q %q", r.stdout, r.stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if body["clientId"] != "k123" || body["clientSecret"] != "tskey-secret-value" || body["tag"] != "tag:anona" || body["tailnet"] != "-" {
		t.Errorf("PUT body %v", body)
	}
	if out := e.must("integrations", "tailscale", "show").stdout; !strings.Contains(out, "not connected") {
		t.Errorf("show: %q", out)
	}
	if out := e.must("integrations", "tailscale", "disconnect").stdout; !strings.Contains(out, "disconnected") {
		t.Errorf("disconnect: %q", out)
	}
	// The secret is never a flag.
	if r := e.run("integrations", "tailscale", "connect", "--client-id", "k", "--client-secret", "x"); r.code == 0 {
		t.Error("--client-secret accepted")
	}
}

func TestTailscaleConnectFromEnv(t *testing.T) {
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/integrations/tailscale", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		got = b["clientSecret"]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(422)
		_, _ = w.Write([]byte(`{"code":422,"message":"Tailscale refused the client: bad secret"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	e.extra["TS_OAUTH_CLIENT_SECRET"] = "from-env"
	r := e.runIn("", "integrations", "tailscale", "connect", "--client-id", "k")
	if got != "from-env" || r.code == 0 || !strings.Contains(r.stderr, "Tailscale refused the client: bad secret") {
		t.Fatalf("secret %q, %+v", got, r)
	}
}

// ssh on|off sends PATCH {"ssh": ...} and reports the new setting; anything
// else is a usage error that reaches no server.
func TestTailscaleSSH(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /v1/integrations/tailscale", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var in struct{ SSH bool }
		_ = json.Unmarshal(b, &in)
		mu.Lock()
		bodies = append(bodies, strings.TrimSpace(string(b)))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"connected":true,"clientId":"k123","tag":"tag:anona","tailnet":"-","ssh":%t}`, in.SSH)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL

	if out := e.must("integrations", "tailscale", "ssh", "on").stdout; !strings.Contains(out, "on for new sandboxes") {
		t.Errorf("ssh on: %q", out)
	}
	if out := e.must("integrations", "tailscale", "ssh", "off", "--json").stdout; !strings.Contains(out, `"ssh":false`) {
		t.Errorf("ssh off json: %q", out)
	}
	if r := e.run("integrations", "tailscale", "ssh", "maybe"); r.code == 0 {
		t.Error("ssh maybe accepted")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || bodies[0] != `{"ssh":true}` || bodies[1] != `{"ssh":false}` {
		t.Errorf("PATCH bodies %q", bodies)
	}
}

// info shows the gateway's tailscale.error for a sandbox that is not failed
// (a joined sandbox's rebuild warning) on its own row, keeps it in --json, and
// adds no row when it is unset.
func TestTailscaleInfoShowsError(t *testing.T) {
	const warn = "joined without Tailscale SSH: this template was built before Anona Compute supported it; rebuild the template"
	details := map[string]string{
		"sbx-warn": `{"tailscale":{"state":"joined","ip":"100.64.0.9","hostname":"anona-sbx-warn","error":"` + warn + `"}}`,
		"sbx-ok":   `{"tailscale":{"state":"joined","ip":"100.64.0.9","hostname":"anona-sbx-ok"}}`,
		"sbx-fail": `{"tailscale":{"state":"failed","error":"key   refused"}}`,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sandboxes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"templateID":"base","sandboxID":%q,"clientID":"c","startedAt":"2026-12-10T00:00:00Z","endAt":"2026-12-10T01:00:00Z","envdVersion":"0.1","cpuCount":2,"memoryMB":1024,"diskSizeMB":4096,"state":"running",%s`,
			id, strings.TrimPrefix(details[id], "{"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL

	info := e.must("info", "sbx-warn").stdout
	if !strings.Contains(info, "joined 100.64.0.9 (anona-sbx-warn)") || !strings.Contains(info, "Tailscale note") || !strings.Contains(info, warn) {
		t.Errorf("info lacks the warning row: %s", info)
	}
	var v struct {
		Tailscale map[string]string `json:"tailscale"`
	}
	if err := json.Unmarshal([]byte(e.must("info", "sbx-warn", "--json").stdout), &v); err != nil {
		t.Fatal(err)
	}
	if v.Tailscale["state"] != "joined" || v.Tailscale["error"] != warn {
		t.Errorf("info --json tailscale: %v", v.Tailscale)
	}

	if info := e.must("info", "sbx-ok").stdout; strings.Contains(info, "Tailscale note") {
		t.Errorf("note row without an error: %s", info)
	}
	if out := e.must("info", "sbx-ok", "--json").stdout; strings.Contains(out, `"error"`) {
		t.Errorf("--json has an error key without one: %s", out)
	}

	// A failed join already carries the error in its own row; no duplicate.
	info = e.must("info", "sbx-fail").stdout
	if !strings.Contains(info, "failed: key refused") || strings.Contains(info, "Tailscale note") {
		t.Errorf("failed info: %s", info)
	}
}
