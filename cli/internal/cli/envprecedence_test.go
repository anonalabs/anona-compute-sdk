package cli_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const otherKey = "e2b_ffffffffffffffffffffffffffffffffffffffff"

// ANONA_API_URL is read, below ANONA_COMPUTE_API_URL and above E2B_API_URL.
func TestEnvANONAAPIURL(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = ""
	// Keeps the test offline if ANONA_API_URL were ignored: the fallback
	// https://api.<domain> must not be the public service.
	e.extra["ANONA_COMPUTE_DOMAIN"] = "fallback.invalid"
	e.extra["ANONA_API_URL"] = e.url
	e.must("list", "--json")

	// Above E2B_API_URL: a dead E2B_API_URL is ignored (with a warning).
	e.extra["E2B_API_URL"] = "http://127.0.0.1:1"
	r := e.must("list", "--json", "--request-timeout", "5s")
	if !strings.Contains(r.stderr, "using ANONA_API_URL, ignoring E2B_API_URL") {
		t.Fatalf("no conflict warning:\n%s", r.stderr)
	}

	// Below ANONA_COMPUTE_API_URL: a dead ANONA_API_URL is ignored.
	e.extra["E2B_API_URL"] = ""
	e.extra["ANONA_COMPUTE_API_URL"] = e.url
	e.extra["ANONA_API_URL"] = "http://127.0.0.1:1"
	e.must("list", "--json", "--request-timeout", "5s")
}

func writeProfile(t *testing.T, e *env, body string) {
	t.Helper()
	path := filepath.Join(e.cfgDir, "anona-compute", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// doctorAPI is the API URL doctor's config line reports.
func doctorAPI(t *testing.T, e *env, args ...string) string {
	t.Helper()
	r := e.run(append([]string{"doctor", "--json", "--request-timeout", "1s"}, args...)...)
	for _, c := range jsonLines(t, r.stdout) {
		if c["check"] == "config" {
			d := c["detail"].(string)
			return d[strings.LastIndex(d, "; api ")+len("; api "):]
		}
	}
	t.Fatalf("no config check:\n%s", r.stdout)
	return ""
}

// A domain from the environment beats the profile's api_url; --api-url beats
// both; a profile alone works as before.
func TestEnvDomainBeatsProfileAPIURL(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = ""
	writeProfile(t, e, "[profiles.default]\napi_url = \""+e.url+"\"\ndomain = \"profile.invalid\"\n")

	// Profile only: its api_url is used, unchanged.
	if got := doctorAPI(t, e); got != e.url {
		t.Fatalf("profile only: api %q", got)
	}
	e.must("list", "--json")

	for _, name := range []string{"ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"} {
		e.extra[name] = "env.invalid"
		if got := doctorAPI(t, e); got != "https://api.env.invalid" {
			t.Errorf("%s: api %q, want https://api.env.invalid", name, got)
		}
		// --api-url beats the env domain.
		if got := doctorAPI(t, e, "--api-url", e.url); got != e.url {
			t.Errorf("%s with --api-url: api %q", name, got)
		}
		e.extra[name] = ""
	}
}

// Two env names for one setting with different values: one warning line on
// stderr, no value in it, stdout still clean JSON. Equal values: no warning.
func TestEnvConflictWarning(t *testing.T) {
	e := newEnv(t)
	e.extra["E2B_API_KEY"] = otherKey
	r := e.must("list", "--json")
	want := "anona-compute: warning: API key: ANONA_COMPUTE_API_KEY and E2B_API_KEY are set to different values; using ANONA_COMPUTE_API_KEY, ignoring E2B_API_KEY\n"
	if r.stderr != want {
		t.Fatalf("stderr:\n%q\nwant\n%q", r.stderr, want)
	}
	if strings.Contains(r.stderr, testKey) || strings.Contains(r.stderr, otherKey) {
		t.Fatalf("warning shows a value: %s", r.stderr)
	}
	var arr []any
	if err := json.Unmarshal([]byte(r.stdout), &arr); err != nil {
		t.Fatalf("stdout is not clean JSON: %q: %v", r.stdout, err)
	}
	// Once per run, also in text mode.
	if r := e.must("list"); strings.Count(r.stderr, "warning: API key") != 1 {
		t.Fatalf("text mode:\n%s", r.stderr)
	}

	// Equal values: nothing.
	e.extra["E2B_API_KEY"] = testKey
	e.extra["ANONA_API_KEY"] = testKey
	if r := e.must("list", "--json"); strings.Contains(r.stderr, "warning") {
		t.Fatalf("equal values warned:\n%s", r.stderr)
	}

	// An ANONA_API_KEY that is another product's key is skipped by the
	// prefix filter, so it is no conflict.
	e.extra["ANONA_COMPUTE_API_KEY"] = ""
	e.extra["ANONA_API_KEY"] = "anona_memory_0123"
	if r := e.must("list", "--json"); strings.Contains(r.stderr, "warning") {
		t.Fatalf("filtered ANONA_API_KEY warned:\n%s", r.stderr)
	}
}

// The MCP server's stdout is the protocol: the warning goes to stderr only.
func TestEnvConflictWarningMCPStdio(t *testing.T) {
	e := newEnv(t)
	e.extra["E2B_API_KEY"] = otherKey
	cmd := exec.Command(binPath, "mcp")
	cmd.Env = e.environ()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`+"\n")
	// Every byte on stdout up to the reply must be the reply.
	line, err := bufio.NewReader(stdout).ReadString('\n')
	stdin.Close()
	_ = cmd.Wait()
	if err != nil {
		t.Fatalf("read reply: %v (stderr %s)", err, stderr.String())
	}
	var reply map[string]any
	if err := json.Unmarshal([]byte(line), &reply); err != nil || reply["id"] != float64(1) || reply["result"] == nil {
		t.Fatalf("first stdout line is not the initialize reply: %q", line)
	}
	if !strings.Contains(stderr.String(), "warning: API key: ANONA_COMPUTE_API_KEY and E2B_API_KEY") {
		t.Fatalf("no warning on stderr:\n%s", stderr.String())
	}
}

// doctor reports the conflict as its own check line, not on stderr.
func TestDoctorEnvConflict(t *testing.T) {
	e := newEnv(t)
	e.extra["E2B_API_KEY"] = otherKey
	r := e.must("doctor")
	if !strings.Contains(r.stdout, "warn  env        API key: ANONA_COMPUTE_API_KEY and E2B_API_KEY are set to different values; using ANONA_COMPUTE_API_KEY, ignoring E2B_API_KEY") {
		t.Fatalf("doctor:\n%s", r.stdout)
	}
	if strings.Contains(r.stderr, "warning") || strings.Contains(r.stdout, otherKey) {
		t.Fatalf("stderr %q / stdout %q", r.stderr, r.stdout)
	}
	var envChecks int
	for _, c := range jsonLines(t, e.must("doctor", "--json").stdout) {
		if c["check"] == "env" && c["status"] == "warn" {
			envChecks++
		}
	}
	if envChecks != 1 {
		t.Fatalf("env checks in --json: %d", envChecks)
	}
	// No conflict: no env line.
	e.extra["E2B_API_KEY"] = testKey
	if r := e.must("doctor"); strings.Contains(r.stdout, " env ") {
		t.Fatalf("env line without a conflict:\n%s", r.stdout)
	}
}
