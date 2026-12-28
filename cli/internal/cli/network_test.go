package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
// A PUT replaces the served policy with the body it was sent, as the API does.
func netServer(t *testing.T, policy map[string]any, getStatus int) (*httptest.Server, *int) {
	t.Helper()
	return netServerWith(t, netFake{policy: policy, getStatus: getStatus})
}

// netFake configures netServerWith. platformAllow and platformDeny are added
// to every policy a PUT sets when it turns internet access off, as the API
// adds its DNS resolvers and its deny-all. afterStatus, if set, is what every
// GET answers once a PUT has been made.
type netFake struct {
	policy                      map[string]any
	getStatus, afterStatus      int
	platformAllow, platformDeny []string
}

func netServerWith(t *testing.T, f netFake) (*httptest.Server, *int) {
	t.Helper()
	puts := new(int)
	var mu sync.Mutex
	policy := f.policy
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/network/effective"):
			status := f.getStatus
			if *puts > 0 && f.afterStatus != 0 {
				status = f.afterStatus
			}
			if status != http.StatusOK {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "message": "no"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"sandboxID": "isb", "source": "sandbox", "tier": "free", "policy": policy})
		case r.Method == http.MethodPut:
			*puts++
			var sent map[string]any
			_ = json.NewDecoder(r.Body).Decode(&sent)
			if sent["allow_internet_access"] == false {
				sent["allowInternetAccess"] = false
				sent["allowOut"] = append(anyStrings(sent["allowOut"]), f.platformAllow...)
				sent["denyOut"] = append(anyStrings(sent["denyOut"]), f.platformDeny...)
			}
			policy = sent
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, puts
}

func anyStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestNetworkWarnsAboutDroppedSettings(t *testing.T) {
	current := map[string]any{
		"allowInternetAccess": true,
		"allowOut":            []string{"1.2.3.4", "pypi.org"},
		"denyOut":             []string{"10.0.0.0/8"},
		"rules":               []map[string]any{{"name": "vault", "match": map[string]any{"host": "api.example.com"}}},
	}
	srv, puts := netServer(t, current, http.StatusOK)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.must("network", "isb", "--allow-out", "pypi.org")
	for _, want := range []string{"allowOut [1.2.3.4]", "denyOut [10.0.0.0/8]", "rules [api.example.com]", "warning: removed "} {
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
	// A second server, because the first already holds the updated policy.
	srv2, _ := netServer(t, current, http.StatusOK)
	e.extra["ANONA_COMPUTE_API_URL"] = srv2.URL
	j := e.must("network", "isb", "--allow-out", "pypi.org", "--json")
	if !strings.Contains(j.stderr, "warning: removed ") {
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

// The API keeps its DNS resolvers and the deny-all of --no-internet whatever
// the update says, so the warning must not name them.
func TestNetworkWarningSkipsEntriesThePlatformKeeps(t *testing.T) {
	srv, _ := netServerWith(t, netFake{
		policy: map[string]any{
			"allowInternetAccess": false,
			"allowOut":            []string{"pypi.org", "1.1.1.1", "1.0.0.1"},
			"denyOut":             []string{"0.0.0.0/0"},
			"rules":               []map[string]any{{"name": "anona-allow-host-pypi.org", "match": map[string]any{"host": "pypi.org"}}},
		},
		getStatus:     http.StatusOK,
		platformAllow: []string{"1.1.1.1", "1.0.0.1"},
		platformDeny:  []string{"0.0.0.0/0"},
	})
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.must("network", "isb", "--no-internet", "--allow-out", "github.com")
	if !strings.Contains(r.stderr, "warning: removed allowOut [pypi.org]") {
		t.Errorf("stderr does not name pypi.org as removed: %q", r.stderr)
	}
	for _, kept := range []string{"1.1.1.1", "1.0.0.1", "0.0.0.0/0", "denyOut"} {
		if strings.Contains(r.stderr, kept) {
			t.Errorf("stderr names %q, which the platform keeps: %q", kept, r.stderr)
		}
	}
}

// When the policy cannot be read again after the update, the warning falls
// back to comparing against what was sent.
func TestNetworkWarningFallsBackWhenPolicyUnreadableAfter(t *testing.T) {
	srv, puts := netServerWith(t, netFake{
		policy:      map[string]any{"allowOut": []string{"a.com", "b.com"}},
		getStatus:   http.StatusOK,
		afterStatus: http.StatusInternalServerError,
	})
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	r := e.run("network", "isb", "--allow-out", "b.com")
	if r.code != 0 || *puts != 1 || !strings.Contains(r.stderr, "warning: removed allowOut [a.com]") {
		t.Errorf("exit %d puts %d stderr %q", r.code, *puts, r.stderr)
	}
}

// A setting a running sandbox cannot change is refused with the gateway's
// message and what to do about it.
func TestNetworkUpdateFixedSetting(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	file := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(file, []byte(`{"allowPublicTraffic": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.run("network", id, "--network-file", file)
	wantExit(t, r, 1)
	if !strings.Contains(r.stderr, "can be turned off on a running sandbox but not on") ||
		!strings.Contains(r.stderr, "Leave allowPublicTraffic and maskRequestHost out") {
		t.Errorf("stderr %q", r.stderr)
	}
}

// A --network-file with only allowPublicTraffic (or maskRequestHost) leaves the
// outbound policy as it is, so the CLI does not warn that it replaces or
// removed anything, even when the policy cannot be read; the API's own warning
// is still shown.
func TestNetworkIngressOnlyFileDoesNotWarnAboutRemovals(t *testing.T) {
	srv, puts := netServerWith(t, netFake{
		policy:      map[string]any{"allowOut": []string{"a.com"}},
		getStatus:   http.StatusInternalServerError,
		afterStatus: http.StatusInternalServerError,
	})
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	for _, doc := range []string{`{"allowPublicTraffic": false}`, `{"allow_public_traffic": false, "maskRequestHost": ""}`} {
		file := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		before := *puts
		r := e.run("network", "isb", "--network-file", file)
		if r.code != 0 || *puts != before+1 {
			t.Fatalf("%s: exit %d puts %d\n%s", doc, r.code, *puts-before, r.stderr)
		}
		if strings.Contains(r.stderr, "replaces") || strings.Contains(r.stderr, "removed") {
			t.Errorf("%s: warned about a replacement: %q", doc, r.stderr)
		}
	}
}
