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

// netServer answers GET .../network/effective with policy and counts PUTs.
func netServer(t *testing.T, policy map[string]any, getStatus int) (*httptest.Server, *int) {
	t.Helper()
	puts := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/network/effective"):
			if getStatus != http.StatusOK {
				w.WriteHeader(getStatus)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": getStatus, "message": "no"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"sandboxID": "isb", "source": "sandbox", "tier": "free", "policy": policy})
		case r.Method == http.MethodPut:
			*puts++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, puts
}

func TestNetworkWarnsAboutDroppedSettings(t *testing.T) {
	srv, puts := netServer(t, map[string]any{
		"allowInternetAccess": true,
		"allowOut":            []string{"1.2.3.4", "pypi.org"},
		"denyOut":             []string{"10.0.0.0/8"},
		"rules":               []map[string]any{{"name": "vault", "match": map[string]any{"host": "api.example.com"}}},
	}, http.StatusOK)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.must("network", "isb", "--allow-out", "pypi.org")
	for _, want := range []string{"allowOut [1.2.3.4]", "denyOut [10.0.0.0/8]", "rules [api.example.com]", "will be removed"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q: %q", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "[pypi.org") || strings.Contains(r.stderr, ", pypi.org") {
		t.Errorf("kept entry named as dropped: %q", r.stderr)
	}
	if r.stdout != "network policy of isb updated\n" || *puts != 1 {
		t.Errorf("stdout %q puts %d", r.stdout, *puts)
	}
	j := e.must("network", "isb", "--allow-out", "pypi.org", "--json")
	if !strings.Contains(j.stderr, "will be removed") {
		t.Errorf("json stderr: %q", j.stderr)
	}
	if got := jsonLines(t, j.stdout); len(got) != 1 || got[0]["status"] != "updated" {
		t.Errorf("json stdout: %q", j.stdout)
	}
}

func TestNetworkNoWarningWhenNothingDropped(t *testing.T) {
	srv, _ := netServer(t, map[string]any{
		"allowInternetAccess": true,
		"allowOut":            []string{"pypi.org"},
		"denyOut":             []string{"10.0.0.0/8"},
	}, http.StatusOK)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.must("network", "isb", "--allow-out", "pypi.org", "--allow-out", "new.org", "--deny-out", "10.0.0.0/8")
	if strings.Contains(r.stderr, "warning") {
		t.Errorf("unexpected warning: %q", r.stderr)
	}
	if r.stdout != "network policy of isb updated\n" {
		t.Errorf("stdout %q", r.stdout)
	}
}

func TestNetworkWarnsWithNetworkFile(t *testing.T) {
	srv, _ := netServer(t, map[string]any{"allowOut": []string{"a.com", "b.com"}}, http.StatusOK)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.runIn(`{"allowOut":["b.com"]}`, "network", "isb", "--network-file", "-")
	if r.code != 0 || !strings.Contains(r.stderr, "allowOut [a.com]") {
		t.Errorf("exit %d stderr %q", r.code, r.stderr)
	}
}

func TestNetworkNoticeWhenCurrentPolicyUnreadable(t *testing.T) {
	srv, puts := netServer(t, nil, http.StatusInternalServerError)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.run("network", "isb", "--allow-out", "pypi.org")
	if r.code != 0 || *puts != 1 || !strings.Contains(r.stderr, "replaces the sandbox's whole network policy") {
		t.Errorf("exit %d puts %d stderr %q", r.code, *puts, r.stderr)
	}
	if r.stdout != "network policy of isb updated\n" {
		t.Errorf("stdout %q", r.stdout)
	}
}
