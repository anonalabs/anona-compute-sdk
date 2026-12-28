package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// refused runs args and requires a usage error holding want, with nothing
// sent to the API.
func refused(t *testing.T, e *env, want string, args ...string) {
	t.Helper()
	before := len(e.srv.Requests())
	r := e.run(args...)
	code := 2
	if args[0] == "run" || args[0] == "exec" {
		code = 125
	}
	if r.code != code || !strings.Contains(r.stderr, want) {
		t.Errorf("%q: exit %d stderr %q, want %d and %q", args, r.code, r.stderr, code, want)
	}
	if n := len(e.srv.Requests()) - before; n != 0 {
		t.Errorf("%q: sent %d requests", args, n)
	}
}

func TestNetworkInternetFalseIsNotIgnored(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"--internet=false"}, false},
		{[]string{"--no-internet=false"}, true},
		{[]string{"--internet=false", "--allow-out", "example.com"}, false},
		{[]string{"--internet=false", "--deny-out", "10.0.0.0/8"}, false},
		{[]string{"--no-internet=false", "--allow-out", "example.com"}, true},
	} {
		e.must(append([]string{"network", id}, c.args...)...)
		if got := lastRequest(t, e, "PUT", "/network")["allow_internet_access"]; got != c.want {
			t.Errorf("%q: allow_internet_access %v, want %v", c.args, got, c.want)
		}
	}
	for _, args := range [][]string{
		{"--internet", "--no-internet"},
		{"--internet=false", "--no-internet=false"},
		{"--internet", "--no-internet=false"},
	} {
		refused(t, e, "contradictory", append([]string{"network", id}, args...)...)
	}
	file := filepath.Join(t.TempDir(), "p.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(t, e, "do not combine", "network", id, "--network-file", file, "--internet=false")
}

func TestEmptyValuesAreRefused(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	refused(t, e, "--network-file is empty", "network", id, "--network-file", "")
	for _, cmd := range [][]string{{"create"}, {"run"}} {
		for _, f := range []string{"network-file", "idle-pause", "from-snapshot"} {
			args := append(append([]string{}, cmd...), "--"+f, " ")
			if cmd[0] == "run" {
				args = append(args, "--", "true")
			}
			refused(t, e, "--"+f+" is empty", args...)
		}
	}
	refused(t, e, "--vnc is empty", "desktop", id, "--vnc", "")

	null := filepath.Join(t.TempDir(), "null.json")
	if err := os.WriteFile(null, []byte(" null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"network", id}, {"create"}} {
		before := len(e.srv.Requests())
		r := e.run(append(args, "--network-file", null)...)
		if r.code != 2 || !strings.Contains(r.stderr, "holds null") {
			t.Errorf("%q null: exit %d %q", args, r.code, r.stderr)
		}
		if n := len(e.srv.Requests()) - before; n != 0 {
			t.Errorf("%q null: sent %d requests", args, n)
		}
	}
}

func TestEmptyDefaultableValuesWarn(t *testing.T) {
	e := newEnv(t)
	for _, cmd := range []string{"create", "run"} {
		for _, f := range []string{"template", "name", "size"} {
			args := []string{cmd, "--" + f, " "}
			if cmd == "run" {
				args = append(args, "--", "true")
			}
			before := len(e.srv.Requests())
			r := e.must(args...)
			if !strings.Contains(r.stderr, "anona-compute: warning: --"+f+" is empty; using the default\n") {
				t.Errorf("%q: stderr %q", args, r.stderr)
			}
			var body string
			for _, q := range e.srv.Requests()[before:] {
				if q.Method == "POST" && strings.HasSuffix(q.Path, "/sandboxes") {
					body = q.Body
				}
			}
			if !strings.Contains(body, `"templateID":"base"`) || strings.Contains(body, `"name"`) || strings.Contains(body, `" "`) {
				t.Errorf("%q: create body %q", args, body)
			}
		}
	}
}

// Both ways of selecting a profile follow the same rules.
func TestUnknownProfileWithEnvKey(t *testing.T) {
	for _, from := range []string{"--profile", "ANONA_COMPUTE_PROFILE"} {
		for _, name := range []string{"stagign", ""} {
			if from == "ANONA_COMPUTE_PROFILE" && name == "" {
				continue // set but empty is not set: TestEmptyProfileVariableIsNotSet
			}
			t.Run(from+"="+name, func(t *testing.T) {
				e := newEnv(t)
				writeConfig(t, e, "[profiles.staging]\napi_url = \""+e.url+"\"\n")
				id := e.srv.AddSandbox("base")
				pick := func(args ...string) []string {
					switch {
					case from == "--profile":
						return append(args, "--profile", name)
					case name == "":
						e.empty = []string{from}
					default:
						e.extra[from] = name
					}
					return args
				}
				what := from + " is empty"
				if name != "" {
					what = `no profile named "` + name + `" (from ` + from + `)`
				}

				before := len(e.srv.Requests())
				r := e.must(pick("list")...)
				want := "anona-compute: warning: unknown profile: " + what + "; using the key in ANONA_COMPUTE_API_KEY\n"
				if r.stderr != want {
					t.Errorf("stderr %q, want %q", r.stderr, want)
				}
				if len(e.srv.Requests()) == before {
					t.Error("no request sent")
				}

				refused(t, e, "names no saved profile", pick("delete", "--all", "--yes")...)
				if _, ok := e.srv.Sandbox(id); !ok {
					t.Fatal("deleted")
				}

				e.extra["ANONA_COMPUTE_API_KEY"] = ""
				msg := what + ": known profiles are default, staging"
				if name == "" {
					msg = what
				}
				refused(t, e, msg, pick("list")...)
			})
		}
	}
}

func TestEnvProfileIsNotIgnored(t *testing.T) {
	e := newEnv(t)
	other := "e2b_ffffffffffffffffffffffffffffffffffffffff"
	writeConfig(t, e, "[profiles.staging]\napi_key = \""+other+"\"\napi_url = \""+e.url+"\"\n")
	e.extra["ANONA_COMPUTE_PROFILE"] = "staging"

	r := e.must("list")
	if !strings.Contains(r.stderr, "the environment wins over ANONA_COMPUTE_PROFILE staging: using ANONA_COMPUTE_API_KEY (unset") {
		t.Errorf("override warning: %q", r.stderr)
	}
	refused(t, e, "ANONA_COMPUTE_PROFILE staging: the key in ANONA_COMPUTE_API_KEY", "delete", "--all", "--yes")

	e.extra["ANONA_COMPUTE_PROFILE"] = "new"
	e.extra["ANONA_COMPUTE_API_KEY"] = ""
	e.must("config", "set", "domain", "example.com")
}

func TestPreviewFlagsAreNotIgnored(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	before := len(e.srv.Requests())
	e.must("preview", id, "3000", "--public=false")
	reqs := e.srv.Requests()[before:]
	if len(reqs) != 1 || reqs[0].Method != "PUT" || !strings.HasSuffix(reqs[0].Path, "/ports/3000") || strings.TrimSpace(reqs[0].Body) != `{"public":false}` {
		t.Errorf("--public=false: %+v", reqs)
	}
	refused(t, e, "--private=false", "preview", id, "3000", "--private=false")
	for _, args := range [][]string{
		{"--private", "--revoke"}, {"--public", "--revoke"}, {"--public=false", "--revoke"},
		{"3000", "--revoke"}, {"--ttl", "5m", "--revoke"},
	} {
		refused(t, e, "--revoke ends every link", append([]string{"preview", id}, args...)...)
	}
	for _, f := range []string{"--public", "--private", "--public=false"} {
		refused(t, e, "do not expire", "preview", id, "3000", f, "--ttl", "5m")
	}
	refused(t, e, "exclude each other", "preview", id, "3000", "--private", "--public=false")
}

func TestDesktopViewOnlyNeverMintsControl(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("desktop")
	var bodies []string
	fake := e.srv.Handler()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/viewer-tokens") {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "t", "embedUrl": "https://view.example/x", "expiresAt": "2030-01-01T00:00:00Z"})
			return
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(hs.Close)
	e.extra["ANONA_COMPUTE_API_URL"] = hs.URL

	e.must("desktop", id, "--view-only", "--force")
	e.must("desktop", id, "--force")
	want := []string{
		`{"scope":"view","channels":["desktop"],"ttlSeconds":600}`,
		`{"scope":"control","channels":["desktop"],"ttlSeconds":600}`,
	}
	if len(bodies) != 2 || strings.TrimSpace(bodies[0]) != want[0] || strings.TrimSpace(bodies[1]) != want[1] {
		t.Fatalf("mint bodies %q", bodies)
	}
	refused(t, e, "--view-only does not work", "desktop", id, "--view-only", "--mode", "novnc")
	refused(t, e, "cannot be combined", "desktop", id, "--mode", "novnc", "--vnc", "127.0.0.1:5901")
	if len(bodies) != 2 {
		t.Errorf("a refused command minted a token: %q", bodies)
	}
}

func writeConfig(t *testing.T, e *env, body string) {
	t.Helper()
	dir := filepath.Join(e.cfgDir, "anona-compute")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProfileIsNotIgnored(t *testing.T) {
	e := newEnv(t)
	other := "e2b_ffffffffffffffffffffffffffffffffffffffff"
	writeConfig(t, e, "[profiles.staging]\napi_key = \""+other+"\"\napi_url = \""+e.url+"\"\n")

	e.extra["ANONA_COMPUTE_API_KEY"] = ""
	refused(t, e, `no profile named "stagign" (from --profile): known profiles are default, staging`, "create", "--profile", "stagign")
	refused(t, e, "--profile is empty", "list", "--profile", "")
	delete(e.extra, "ANONA_COMPUTE_API_KEY")
	e.must("list", "--profile", "default")

	r := e.must("list", "--profile", "staging")
	line := "the environment wins over --profile staging: using ANONA_COMPUTE_API_KEY (unset"
	if strings.Count(r.stderr, line) != 1 || strings.Contains(r.stderr, other) || strings.Contains(r.stderr, testKey) {
		t.Errorf("override warning: %q", r.stderr)
	}
	if r := e.must("list"); strings.Contains(r.stderr, "wins over") {
		t.Errorf("warned without --profile: %q", r.stderr)
	}

	id := e.srv.AddSandbox("base")
	refused(t, e, "Unset ANONA_COMPUTE_API_KEY", "delete", "--all", "--yes", "--profile", "staging")
	if _, ok := e.srv.Sandbox(id); !ok {
		t.Fatal("deleted")
	}
	// The same key in both is one team.
	writeConfig(t, e, "[profiles.staging]\napi_key = \""+testKey+"\"\napi_url = \""+e.url+"\"\n")
	if r := e.must("delete", "--all", "--yes", "--profile", "staging"); strings.Contains(r.stderr, "wins over") {
		t.Errorf("warned on equal settings: %q", r.stderr)
	}

	// login and config set make profiles.
	e.must("config", "set", "domain", "example.com", "--profile", "new")
}

func TestProfileURLOverrideIsSaid(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, e, "[profiles.staging]\napi_url = \"https://api.staging.example\"\n")
	r := e.must("list", "--profile", "staging")
	if !strings.Contains(r.stderr, "using ANONA_COMPUTE_API_KEY and ANONA_COMPUTE_API_URL (unset") {
		t.Errorf("stderr %q", r.stderr)
	}
}

func TestUnknownConfigKeysWarnOnce(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, e, "[profiles.default]\napi-url = \"x\"\nDefault-Template = \"y\"\n[profile.x]\ndomain = \"z\"\n")
	r := e.must("list", "--profile", "default")
	if strings.Count(r.stderr, "unknown key ignored") != 1 {
		t.Fatalf("stderr %q", r.stderr)
	}
	for _, k := range []string{"profiles.default.api-url", "profiles.default.Default-Template", "profile"} {
		if !strings.Contains(r.stderr, k) {
			t.Errorf("missing %q in %q", k, r.stderr)
		}
	}
	writeConfig(t, e, "[profiles.default]\ndomain = \"example.com\"\n")
	if r := e.must("list"); strings.Contains(r.stderr, "unknown key") {
		t.Errorf("warned on a good file: %q", r.stderr)
	}
}

func TestMoneyAndSmallFlags(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	refused(t, e, "--cmd-timeout must not be negative", "exec", "--cmd-timeout=-5m", id, "--", "true")
	refused(t, e, "--cmd-timeout must not be negative", "run", "--cmd-timeout=-5m", "--", "true")
	refused(t, e, "--org cannot be used", "login", "--with-api-key", "--org", "acme")
	refused(t, e, "--period cannot be used", "usage", "--billing", "--period", "2026-01")
}

// A set-but-empty ANONA_COMPUTE_PROFILE is not set: no warning, no refusal, and
// delete --all behaves as without the variable.
func TestEmptyProfileVariableIsNotSet(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, e, "[profiles.staging]\napi_url = \""+e.url+"\"\n")
	e.srv.AddSandbox("base")
	e.empty = []string{"ANONA_COMPUTE_PROFILE"}
	r := e.must("list")
	if strings.Contains(r.stderr, "profile") {
		t.Errorf("stderr %q mentions a profile; an empty variable is not set", r.stderr)
	}
	before := len(e.srv.Requests())
	e.must("delete", "--all", "--yes")
	if len(e.srv.Requests()) == before {
		t.Error("delete --all sent nothing with an empty ANONA_COMPUTE_PROFILE")
	}
}
