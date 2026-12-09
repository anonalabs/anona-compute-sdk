package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNetworkShowAndChange(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")

	r := e.must("network", id)
	for _, want := range []string{"internet:  on", "allow-out: none", "deny-out:  none"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("show: missing %q in %q", want, r.stdout)
		}
	}

	r = e.must("network", id, "--no-internet", "--allow-out", "pypi.org", "--allow-out", "files.pythonhosted.org", "--deny-out", "10.0.0.0/8")
	if !strings.Contains(r.stdout, "updated") {
		t.Fatalf("update: %q", r.stdout)
	}
	body := lastRequest(t, e, "PUT", "/network")
	if body["allow_internet_access"] != false || len(body["allowOut"].([]any)) != 2 || body["denyOut"].([]any)[0] != "10.0.0.0/8" {
		t.Fatalf("body: %v", body)
	}
	r = e.must("network", id)
	for _, want := range []string{"internet:  off", "allow-out: pypi.org, files.pythonhosted.org", "deny-out:  10.0.0.0/8"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("show after: missing %q in %q", want, r.stdout)
		}
	}

	// Without an internet flag the body leaves the setting out, so the
	// gateway keeps the current one.
	e.must("network", id, "--allow-out", "pypi.org")
	if _, has := lastRequest(t, e, "PUT", "/network")["allow_internet_access"]; has {
		t.Error("allow_internet_access sent without a flag")
	}
	e.must("network", id, "--internet")
	if lastRequest(t, e, "PUT", "/network")["allow_internet_access"] != true {
		t.Error("--internet did not send true")
	}

	j := jsonLines(t, e.must("network", id, "--json").stdout)
	if len(j) != 1 || j[0]["sandbox_id"] != id {
		t.Errorf("json show: %v", j)
	}
}

func TestNetworkFileAndFlagErrors(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")

	r := e.runIn(`{"allowOut":["pypi.org"],"allow_internet_access":false}`, "network", id, "--network-file", "-")
	if r.code != 0 {
		t.Fatalf("stdin file: %d %q", r.code, r.stderr)
	}
	if got := lastRequest(t, e, "PUT", "/network")["allowOut"].([]any); len(got) != 1 || got[0] != "pypi.org" {
		t.Errorf("file body: %v", got)
	}
	for _, args := range [][]string{
		{"network", id, "--internet", "--no-internet"},
		{"network", id, "--network-file", "x.json", "--no-internet"},
		{"network", id, "--network-file", "x.json", "--allow-out", "a.com"},
		{"network", id, "--network-file", "x.json", "--deny-out", "10.0.0.0/8"},
	} {
		if r := e.run(args...); r.code != 2 {
			t.Errorf("%v: exit %d %q", args, r.code, r.stderr)
		}
	}
	if r := e.runIn("not json", "network", id, "--network-file", "-"); r.code != 2 {
		t.Errorf("bad json: exit %d", r.code)
	}
}

func TestNetworkPrintsGatewayWarnings(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	r := e.must("network", id, "--no-internet", "--allow-out", "1.1.1.1")
	if !strings.Contains(r.stderr, "warning:") || !strings.Contains(r.stderr, "platform DNS resolver") {
		t.Errorf("stderr: %q", r.stderr)
	}
	j := jsonLines(t, e.must("network", id, "--no-internet", "--allow-out", "1.1.1.1", "--json").stdout)
	if ws, _ := j[0]["warnings"].([]any); len(ws) != 1 {
		t.Errorf("json warnings: %v", j[0])
	}
}

func TestNetworkExplainsReachRefusals(t *testing.T) {
	for code, want := range map[string]string{
		"network_scope_required": "sandboxes:network scope",
		"network_ceiling":        "ceiling",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "message": "refused by gateway", "error_code": code})
		}))
		e := newEnv(t)
		e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
		r := e.run("network", "isb", "--internet")
		srv.Close()
		if r.code == 0 || !strings.Contains(r.stderr, "refused by gateway") || !strings.Contains(r.stderr, want) {
			t.Errorf("%s: exit %d %q", code, r.code, r.stderr)
		}
	}
}
