package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The vault commands decide nothing themselves: each sends what it was asked
// to with the login or key it has, and a refusal is shown in the gateway's own
// words.
func TestVaultCommandsRefusedByTheGateway(t *testing.T) {
	const msg = "this API key cannot change network settings or vault secrets; an organization owner or admin does that, in the console or signed in with the CLI"
	var mu sync.Mutex
	var got []string
	reset := func() { mu.Lock(); defer mu.Unlock(); got = nil }
	sent := func() []string { mu.Lock(); defer mu.Unlock(); return got }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mu.Lock()
			got = append(got, r.Method+" "+r.URL.RequestURI())
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "message": msg})
	}))
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = srv.URL
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"vault", "create", "K", "--host", "api.example.com", "--value-file", "/dev/null"}, ""}, // an empty value is refused here
		{[]string{"vault", "allowed-hosts", "K", "--host", "api.example.com"}, "PUT /v1/vault/secrets/K/allowed-hosts"},
		{[]string{"vault", "delete", "K"}, "DELETE /v1/vault/secrets/K"},
		{[]string{"vault", "delete", "K", "--remove-rules"}, "DELETE /v1/vault/secrets/K?removeRules=true"},
	} {
		reset()
		r := e.run(c.args...)
		if r.code == 0 || c.want != "" && (!strings.Contains(r.stderr, msg) || !slices.Equal(sent(), []string{c.want})) || c.want == "" && sent() != nil {
			t.Errorf("%v: code %d, sent %v, stderr %q", c.args, r.code, sent(), r.stderr)
		}
	}
	f := t.TempDir() + "/v"
	if err := os.WriteFile(f, []byte("value"), 0o600); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		"vault create K --host api.example.com --value-file " + f: "POST /v1/vault/secrets",
		"vault rotate K --value-file " + f:                        "POST /v1/vault/secrets/K/versions",
		"vault unbind vlt_aaaaaaaaaaaaaaaaaaaaaaaa":               "DELETE /v1/vault/bindings/vlt_aaaaaaaaaaaaaaaaaaaaaaaa",
	} {
		reset()
		if r := e.run(strings.Fields(args)...); r.code == 0 || !strings.Contains(r.stderr, msg) || !slices.Equal(sent(), []string{want}) {
			t.Errorf("%s: code %d, sent %v, stderr %q", args, r.code, sent(), r.stderr)
		}
	}
}
