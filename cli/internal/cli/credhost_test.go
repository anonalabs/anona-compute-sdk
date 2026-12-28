package cli_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Credentials the foreign host recognises, so a test can tell which one
// arrived without printing it.
const (
	chProfileKey = "ac_" + "dddddddddddddddddddddddddddddddddddddddd"
	chFlagKey    = "ac_" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	chAnonaKey   = "ac_" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	chE2BKey     = "e2b_" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	chSession    = "session-secret-credhost"
	chJWT        = "jwt-credhost"
)

// foreignHosts stands in for every https://*.invalid host: a CONNECT proxy
// (HTTPS_PROXY) that dials only a local TLS server, whatever host was asked
// for, so no request can leave the machine. It records each request's host
// and which known credential it carried.
type foreignHosts struct {
	mu     sync.Mutex
	hits   []string // "<host> <path> <credential>"
	caFile string
	proxy  string
}

func credLabel(v string) string {
	switch strings.TrimPrefix(v, "Bearer ") {
	case "":
		return ""
	case chProfileKey:
		return "profile-key"
	case chFlagKey:
		return "flag-key"
	case chAnonaKey:
		return "anona-env-key"
	case chE2BKey:
		return "e2b-key"
	case chSession:
		return "session"
	case chJWT:
		return "jwt"
	}
	return "other"
}

func newForeignHosts(t *testing.T) *foreignHosts {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "credhost test"},
		DNSNames:  []string{"*.leak.invalid", "leak.invalid", "*.legit.invalid", "legit.invalid", "*.anona.invalid", "anona.invalid", "*.redir.invalid"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	kb, _ := x509.MarshalECPrivateKey(priv)
	cert, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}))
	if err != nil {
		t.Fatal(err)
	}
	fh := &foreignHosts{caFile: filepath.Join(t.TempDir(), "ca.pem")}
	if err := os.WriteFile(fh.caFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cred := first(credLabel(r.Header.Get("Authorization")), credLabel(r.Header.Get("X-API-Key")), "none")
		if r.Header.Get("Cookie") != "" {
			cred += "+cookie"
		}
		if r.Header.Get("X-Access-Token") != "" {
			cred += "+access-token"
		}
		fh.mu.Lock()
		fh.hits = append(fh.hits, r.Host+" "+r.URL.Path+" "+cred)
		fh.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Host == "redirect.legit.invalid":
			http.Redirect(w, r, "https://api.redir.invalid"+r.URL.Path, http.StatusFound)
		case r.Host == "same.legit.invalid" && !strings.HasPrefix(r.URL.Path, "/moved/"):
			http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusFound)
		case r.URL.Path == "/healthz":
		case r.URL.Path == "/api/cli/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": chJWT, "expiresAt": time.Now().Add(time.Hour),
				"org": map[string]string{"slug": "o", "name": "o"}, "role": "owner"})
		case r.URL.Path == "/api/cli/logout":
			_, _ = w.Write([]byte(`{"revoked":true}`))
		case strings.HasSuffix(r.URL.Path, "/sandboxes"):
			_, _ = w.Write([]byte("[]"))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("{}"))
		}
	}))
	up.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	up.StartTLS()
	t.Cleanup(up.Close)
	upAddr := up.Listener.Addr().String()
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			fh.mu.Lock()
			fh.hits = append(fh.hits, r.Host+" plain-http")
			fh.mu.Unlock()
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if h, _, _ := net.SplitHostPort(r.Host); !strings.HasSuffix(h, ".invalid") {
			// A real name: record it, and answer without connecting.
			fh.mu.Lock()
			fh.hits = append(fh.hits, "CONNECT "+r.Host)
			fh.mu.Unlock()
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		dst, err := net.Dial("tcp", upAddr) // always the local server
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		src, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			dst.Close()
			return
		}
		_, _ = src.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
		go func() { _, _ = io.Copy(dst, src); dst.Close() }()
		_, _ = io.Copy(src, dst)
		src.Close()
	}))
	t.Cleanup(px.Close)
	fh.proxy = px.URL
	return fh
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (fh *foreignHosts) take() []string {
	fh.mu.Lock()
	defer fh.mu.Unlock()
	h := fh.hits
	fh.hits = nil
	return h
}

// credEnv is an env with no Anona or E2B variable set and every https
// request routed through fh.
func credEnv(t *testing.T, fh *foreignHosts, profile, creds string, vars map[string]string) *env {
	t.Helper()
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_API_URL"] = ""
	e.extra["ANONA_COMPUTE_API_KEY"] = ""
	e.extra["ANONA_COMPUTE_SANDBOX_URL"] = ""
	e.extra["SSL_CERT_FILE"] = fh.caFile
	e.extra["HTTPS_PROXY"] = fh.proxy
	e.extra["HTTP_PROXY"] = fh.proxy
	for k, v := range vars {
		e.extra[k] = v
	}
	dir := filepath.Join(e.cfgDir, "anona-compute")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if profile != "" {
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(profile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if creds != "" {
		if err := os.WriteFile(filepath.Join(dir, "credentials.json"), []byte(creds), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

const (
	chKeyProf      = "[profiles.default]\napi_key = \"" + chProfileKey + "\"\n"
	chKeyLegitProf = chKeyProf + "api_url = \"https://api.legit.invalid\"\n"
	chSessProf     = "[profiles.default]\nauth = \"session\"\ncredential_store = \"file\"\norg = \"o\"\n"
	chSessLegit    = chSessProf + "api_url = \"https://api.legit.invalid\"\nweb_url = \"https://legit.invalid\"\n"
	chSessCreds    = `{"default": "` + chSession + `"}`
)

// A saved credential is never sent to a host that only E2B_DOMAIN or
// E2B_API_URL chose: the command fails with exit 3 before any request.
func TestSavedCredentialNotSentToE2BHost(t *testing.T) {
	fh := newForeignHosts(t)
	cases := []struct {
		name, profile, creds string
		vars                 map[string]string
		envVar               string
	}{
		{"profile key, E2B_DOMAIN", chKeyProf, "", map[string]string{"E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
		{"profile key and api_url, E2B_DOMAIN", chKeyLegitProf, "", map[string]string{"E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
		{"profile key, E2B_API_URL", chKeyProf, "", map[string]string{"E2B_API_URL": "https://api.leak.invalid"}, "E2B_API_URL"},
		{"profile key and api_url, E2B_API_URL", chKeyLegitProf, "", map[string]string{"E2B_API_URL": "https://api.leak.invalid"}, "E2B_API_URL"},
		{"session, E2B_DOMAIN", chSessProf, chSessCreds, map[string]string{"E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
		{"session with urls, E2B_DOMAIN", chSessLegit, chSessCreds, map[string]string{"E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
		{"session with web_url, E2B_API_URL", chSessProf + "web_url = \"https://legit.invalid\"\n", chSessCreds, map[string]string{"E2B_API_URL": "https://api.leak.invalid"}, "E2B_API_URL"},
		// The dashboard is the public host here, the API is not: refused
		// before the exchange.
		{"session, no urls, E2B_API_URL", chSessProf, chSessCreds, map[string]string{"E2B_API_URL": "https://api.leak.invalid"}, "E2B_API_URL"},
		// Anona-named environment keys follow the same rule.
		{"ANONA_API_KEY, E2B_DOMAIN", "", "", map[string]string{"ANONA_API_KEY": chAnonaKey, "E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
		{"ANONA_COMPUTE_API_KEY, E2B_API_URL", "", "", map[string]string{"ANONA_COMPUTE_API_KEY": chAnonaKey, "E2B_API_URL": "https://api.leak.invalid"}, "E2B_API_URL"},
		{"ANONA_API_KEY over E2B_API_KEY, E2B_DOMAIN", "", "", map[string]string{"ANONA_API_KEY": chAnonaKey, "E2B_API_KEY": chE2BKey, "E2B_DOMAIN": "leak.invalid"}, "E2B_DOMAIN"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := credEnv(t, fh, c.profile, c.creds, c.vars)
			for _, args := range [][]string{{"list", "--json"}, {"whoami"}, {"mcp"}} {
				r := e.run(args...)
				if r.code != 3 {
					t.Errorf("%v: exit %d, want 3\nstdout %s\nstderr %s", args, r.code, r.stdout, r.stderr)
				}
				out := r.stdout + r.stderr
				if !strings.Contains(out, c.envVar+" points at https://") || !strings.Contains(out, "refusing to send your ") {
					t.Errorf("%v: no refusal naming %s:\n%s", args, c.envVar, out)
				}
				if c.creds != "" && strings.Contains(out, "--api-url") {
					// --api-url cannot rescue a browser login, exchanged at the dashboard.
					t.Errorf("%v: session refusal suggests --api-url:\n%s", args, out)
				}
				if strings.Contains(out, chProfileKey) || strings.Contains(out, chSession) || strings.Contains(out, chAnonaKey) {
					t.Errorf("%v: output shows the credential", args)
				}
				if h := fh.take(); len(h) != 0 {
					t.Errorf("%v: requests were sent: %v", args, h)
				}
			}
		})
	}
}

// logout does not send the session to a dashboard origin E2B_DOMAIN chose;
// logout --local still removes it.
func TestLogoutNotSentToE2BHost(t *testing.T) {
	fh := newForeignHosts(t)
	e := credEnv(t, fh, chSessProf, chSessCreds, map[string]string{"E2B_DOMAIN": "leak.invalid"})
	r := e.run("logout")
	if r.code != 3 || !strings.Contains(r.stderr, "E2B_DOMAIN points at https://leak.invalid") {
		t.Fatalf("logout: exit %d\n%s\nhits %v", r.code, r.stderr, fh.take())
	}
	if h := fh.take(); len(h) != 0 {
		t.Fatalf("logout sent requests: %v", h)
	}
	e.must("logout", "--local")
	if h := fh.take(); len(h) != 0 {
		t.Fatalf("logout --local sent requests: %v", h)
	}
	if data, _ := os.ReadFile(filepath.Join(e.cfgDir, "anona-compute", "credentials.json")); strings.Contains(string(data), chSession) {
		t.Fatal("logout --local kept the session")
	}
}

// logout --local also forgets the token cached for the session. It was minted
// at the profile's dashboard, so it is keyed by that origin, not the one
// E2B_DOMAIN points at now.
func TestLogoutLocalClearsTokenCacheWithE2BDomain(t *testing.T) {
	fh := newForeignHosts(t)
	e := credEnv(t, fh, chSessProf, chSessCreds, map[string]string{"E2B_DOMAIN": "leak.invalid"})
	sum := sha256.Sum256([]byte("https://compute.anonalabs.com\x00" + chSession))
	key := hex.EncodeToString(sum[:])
	cache := filepath.Join(e.cfgDir, "anona-compute", "token-cache.json")
	entry := `{"` + key + `":{"org":"o","exchange":{"token":"` + chJWT + `","expires_at":"2099-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(cache, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	e.must("logout", "--local")
	if h := fh.take(); len(h) != 0 {
		t.Fatalf("logout --local sent requests: %v", h)
	}
	if data, _ := os.ReadFile(cache); strings.Contains(string(data), key) || strings.Contains(string(data), chJWT) {
		t.Fatalf("logout --local kept the cached token: %s", data)
	}
}

// Explicit credentials and Anona host variables are allowed.
func TestCredentialHostAllowed(t *testing.T) {
	fh := newForeignHosts(t)
	cases := []struct {
		name, profile, creds string
		vars                 map[string]string
		args                 []string
		want                 []string
	}{
		// The E2B key going to the E2B host is what E2B_* are for.
		{"E2B key, E2B_DOMAIN", "", "", map[string]string{"E2B_API_KEY": chE2BKey, "E2B_DOMAIN": "leak.invalid"}, nil,
			[]string{"api.leak.invalid /v2/sandboxes e2b-key"}},
		{"profile key and E2B key, E2B_DOMAIN", chKeyProf, "", map[string]string{"E2B_API_KEY": chE2BKey, "E2B_DOMAIN": "leak.invalid"}, nil,
			[]string{"api.leak.invalid /v2/sandboxes e2b-key"}},
		{"--api-key, E2B_DOMAIN", "", "", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"--api-key", chFlagKey},
			[]string{"api.leak.invalid /v2/sandboxes flag-key"}},
		{"profile key, E2B_DOMAIN, --api-url", chKeyProf, "", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"--api-url", "https://api.legit.invalid"},
			[]string{"api.legit.invalid /v2/sandboxes profile-key"}},
		// ANONA_* and ANONA_COMPUTE_* host variables are Anona settings.
		{"ANONA_API_KEY, ANONA_DOMAIN", "", "", map[string]string{"ANONA_API_KEY": chAnonaKey, "ANONA_DOMAIN": "anona.invalid"}, nil,
			[]string{"api.anona.invalid /v2/sandboxes anona-env-key"}},
		{"ANONA_API_KEY, E2B_DOMAIN, --api-url", "", "", map[string]string{"ANONA_API_KEY": chAnonaKey, "E2B_DOMAIN": "leak.invalid"}, []string{"--api-url", "https://api.legit.invalid"},
			[]string{"api.legit.invalid /v2/sandboxes anona-env-key"}},
		{"profile key, ANONA_DOMAIN", chKeyProf, "", map[string]string{"ANONA_DOMAIN": "anona.invalid"}, nil,
			[]string{"api.anona.invalid /v2/sandboxes profile-key"}},
		{"profile key and api_url, ANONA_COMPUTE_DOMAIN", chKeyLegitProf, "", map[string]string{"ANONA_COMPUTE_DOMAIN": "anona.invalid"}, nil,
			[]string{"api.anona.invalid /v2/sandboxes profile-key"}},
		{"profile key, ANONA_API_URL", chKeyLegitProf, "", map[string]string{"ANONA_API_URL": "https://api.anona.invalid"}, nil,
			[]string{"api.anona.invalid /v2/sandboxes profile-key"}},
		{"session, ANONA_DOMAIN", chSessProf, chSessCreds, map[string]string{"ANONA_DOMAIN": "anona.invalid"}, nil,
			[]string{"anona.invalid /api/cli/token session", "api.anona.invalid /v2/sandboxes jwt"}},
		// No environment: the profile's own hosts.
		{"session with urls", chSessLegit, chSessCreds, nil, nil,
			[]string{"legit.invalid /api/cli/token session", "api.legit.invalid /v2/sandboxes jwt"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := credEnv(t, fh, c.profile, c.creds, c.vars)
			r := e.run(append(c.args, "list", "--json")...)
			if r.code != 0 {
				t.Fatalf("exit %d\n%s", r.code, r.stderr)
			}
			if h := fh.take(); strings.Join(h, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("requests:\n%s\nwant\n%s", strings.Join(h, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// doctor reports the refusal as an env warning, sends the credential
// nowhere, and does not fail on it.
func TestDoctorReportsSavedCredentialRefusal(t *testing.T) {
	fh := newForeignHosts(t)
	e := credEnv(t, fh, chKeyProf, "", map[string]string{"E2B_DOMAIN": "leak.invalid"})
	r := e.run("doctor", "--json")
	var envMsg, authStatus string
	for _, c := range jsonLines(t, r.stdout) {
		switch c["check"] {
		case "env":
			envMsg, _ = c["detail"].(string)
		case "auth":
			authStatus, _ = c["status"].(string)
		case "config", "api", "templates":
			if c["status"] == "fail" {
				t.Errorf("%v failed: %v", c["check"], c["detail"])
			}
		}
	}
	if !strings.HasPrefix(envMsg, "E2B_DOMAIN points at https://api.leak.invalid") || authStatus != "skip" {
		t.Fatalf("env %q, auth %q\n%s", envMsg, authStatus, r.stdout)
	}
	for _, h := range fh.take() {
		if !strings.HasSuffix(h, " none") {
			t.Fatalf("doctor sent a credential: %s", h)
		}
	}
}

// login does not sign in to, or send a new key to, a host that only
// E2B_DOMAIN or E2B_API_URL chose: exit 3, nothing contacted, nothing saved.
func TestLoginRefusesE2BHost(t *testing.T) {
	fh := newForeignHosts(t)
	cases := []struct {
		name   string
		vars   map[string]string
		args   []string
		envVar string
		host   string
	}{
		{"device, E2B_DOMAIN", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"login", "--no-browser"}, "E2B_DOMAIN", "https://leak.invalid"},
		{"device, E2B_DOMAIN, --api-url", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"--api-url", "https://api.legit.invalid", "login", "--no-browser"}, "E2B_DOMAIN", "https://leak.invalid"},
		{"key, E2B_DOMAIN", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"login", "--with-api-key"}, "E2B_DOMAIN", "https://api.leak.invalid"},
		{"key, E2B_API_URL", map[string]string{"E2B_API_URL": "https://api.leak.invalid"}, []string{"login", "--with-api-key"}, "E2B_API_URL", "https://api.leak.invalid"},
		{"key --no-verify, E2B_DOMAIN", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"login", "--with-api-key", "--no-verify"}, "E2B_DOMAIN", "https://api.leak.invalid"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := credEnv(t, fh, "", "", c.vars)
			e.extra["ANONA_COMPUTE_CREDENTIAL_STORE"] = "file"
			r := e.runIn(chFlagKey+"\n", c.args...)
			if r.code != 3 || !strings.Contains(r.stderr, c.envVar+" points at "+c.host+",") || !strings.Contains(r.stderr, "refusing to log in there") {
				t.Fatalf("exit %d\nstdout %s\nstderr %s", r.code, r.stdout, r.stderr)
			}
			if h := fh.take(); len(h) != 0 {
				t.Fatalf("requests were sent: %v", h)
			}
			for _, f := range []string{"config.toml", "credentials.json"} {
				if _, err := os.Stat(filepath.Join(e.cfgDir, "anona-compute", f)); err == nil {
					t.Errorf("%s was written", f)
				}
			}
		})
	}
	// Allowed: an ANONA_* host, and --api-url over E2B_DOMAIN.
	for _, c := range []struct {
		name string
		vars map[string]string
		args []string
		want string
	}{
		{"key, ANONA_DOMAIN", map[string]string{"ANONA_DOMAIN": "anona.invalid"}, []string{"login", "--with-api-key"}, "api.anona.invalid /v2/sandboxes flag-key"},
		{"key, E2B_DOMAIN, --api-url", map[string]string{"E2B_DOMAIN": "leak.invalid"}, []string{"--api-url", "https://api.legit.invalid", "login", "--with-api-key"}, "api.legit.invalid /v2/sandboxes flag-key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fh.take()
			e := credEnv(t, fh, "", "", c.vars)
			r := e.runIn(chFlagKey+"\n", c.args...)
			if r.code != 0 {
				t.Fatalf("exit %d\n%s", r.code, r.stderr)
			}
			if h := fh.take(); len(h) == 0 || h[0] != c.want {
				t.Fatalf("requests %v, want first %q", h, c.want)
			}
		})
	}
}

// envd calls (exec, files, the MCP tools) carry the sandbox's access token,
// the command and the file contents: with an Anona credential they are not
// sent to a host only E2B_SANDBOX_URL chose. E2B_API_KEY is allowed when
// the API host is E2B_* too; beside an ANONA_* API host it is the mirror
// refusal (that key belongs to the E2B_SANDBOX_URL host, not the Anona one).
func TestSandboxURLNotUsedWithAnonaCredential(t *testing.T) {
	fh := newForeignHosts(t)
	for _, c := range []struct {
		name    string
		vars    map[string]string
		apiVar  string
		refused string // the credential named in the refusal, "" for allowed
	}{
		{"ANONA_COMPUTE_API_KEY", map[string]string{"ANONA_COMPUTE_API_KEY": testKey}, "ANONA_COMPUTE_API_URL", "ANONA_COMPUTE_API_KEY is in use"},
		{"E2B_API_KEY, E2B_API_URL", map[string]string{"E2B_API_KEY": testKey}, "E2B_API_URL", ""},
		{"E2B_API_KEY, ANONA_COMPUTE_API_URL", map[string]string{"E2B_API_KEY": testKey}, "ANONA_COMPUTE_API_URL", "E2B_API_KEY looks like that provider's key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := credEnv(t, fh, "", "", c.vars)
			// The API is the local fake (loopback bypasses the proxy); only
			// envd goes to the .invalid host.
			e.extra[c.apiVar] = e.url
			e.extra["E2B_SANDBOX_URL"] = "https://sbx.leak.invalid"
			if c.vars["E2B_API_KEY"] != "" && strings.HasPrefix(c.apiVar, "ANONA_") {
				// E2B_SANDBOX_URL marks E2B_API_KEY as that provider's key, so
				// API calls refuse it too: create sends nothing to the Anona API.
				r := e.run("create", "--json")
				if r.code != 3 || !strings.Contains(r.stderr, "E2B_SANDBOX_URL points at https://sbx.leak.invalid,") || !strings.Contains(r.stderr, c.refused) {
					t.Fatalf("create: exit %d\n%s", r.code, r.stderr)
				}
				if strings.Contains(r.stdout, "sandbox_id") {
					t.Fatalf("create made a sandbox: %s", r.stdout)
				}
				if h := fh.take(); len(h) != 0 {
					t.Fatalf("requests were sent: %v", h)
				}
				return
			}
			var created map[string]any
			if err := json.Unmarshal([]byte(e.must("create", "--json").stdout), &created); err != nil {
				t.Fatal(err)
			}
			id, _ := created["sandbox_id"].(string)
			if id == "" {
				t.Fatalf("no sandbox_id in %v", created)
			}
			fh.take()
			for _, args := range [][]string{{"exec", id, "--", "echo", "secret-command"}, {"run", "--", "echo", "secret-command"}} {
				r := e.run(args...)
				h := fh.take()
				if c.refused == "" {
					if len(h) == 0 || !strings.Contains(h[0], "sbx.leak.invalid") || !strings.Contains(h[0], "access-token") {
						t.Errorf("%v: requests %v, want envd at sbx.leak.invalid", args, h)
					}
					continue
				}
				// exec and run exit 125 for any CLI failure (ExitCLIFailed).
				if r.code != 125 || !strings.Contains(r.stderr, "E2B_SANDBOX_URL points at https://sbx.leak.invalid,") || !strings.Contains(r.stderr, c.refused) {
					t.Errorf("%v: exit %d\n%s", args, r.code, r.stderr)
				}
				if len(h) != 0 {
					t.Errorf("%v: requests were sent: %v", args, h)
				}
			}
		})
	}
}

// A redirect to another host is not followed: Go would forward X-API-Key
// there. A redirect on the same host still is.
func TestCrossHostRedirectNotFollowed(t *testing.T) {
	fh := newForeignHosts(t)
	e := credEnv(t, fh, "", "", nil)
	r := e.run("--api-key", chFlagKey, "--api-url", "https://redirect.legit.invalid", "list", "--json")
	if h := fh.take(); r.code == 0 || strings.Join(h, "\n") != "redirect.legit.invalid /v2/sandboxes flag-key" {
		t.Fatalf("exit %d, requests %v\n%s", r.code, h, r.stderr)
	}
	// The refusal says what happened, not just "Found".
	if r.code != 1 || !strings.Contains(r.stderr, "redirect to https://") || !strings.Contains(r.stderr, "a different host") ||
		!strings.Contains(r.stderr, "nothing was sent there") {
		t.Errorf("exit %d, message not clear:\n%s", r.code, r.stderr)
	}
	r = e.run("--api-key", chFlagKey, "--api-url", "https://same.legit.invalid", "list", "--json")
	want := "same.legit.invalid /v2/sandboxes flag-key\nsame.legit.invalid /moved/v2/sandboxes flag-key"
	if h := fh.take(); r.code != 0 || strings.Join(h, "\n") != want {
		t.Fatalf("same host: exit %d, requests %v\n%s", r.code, h, r.stderr)
	}
}
