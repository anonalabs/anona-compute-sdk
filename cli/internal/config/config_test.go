package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolvePrecedence(t *testing.T) {
	f := &File{Profiles: map[string]Profile{
		"default": {APIURL: "https://profile.example", APIKey: "e2b_aa", Domain: "profile.example"},
		"other":   {APIKey: "e2b_bb", DefaultTemplate: "desktop"},
	}}
	// Defaults: E2B_DOMAIN drives the API host, as it does for the SDK.
	s := Resolve(&File{Profiles: map[string]Profile{}}, Flags{}, env(map[string]string{"E2B_DOMAIN": "compute.anonalabs.com"}))
	if s.APIURL != "https://api.compute.anonalabs.com" || s.Domain != "compute.anonalabs.com" || s.Template != "base" {
		t.Fatalf("defaults: %+v", s)
	}
	s = Resolve(&File{Profiles: map[string]Profile{}}, Flags{}, env(nil))
	if s.APIURL != "https://api."+DefaultDomain {
		t.Fatalf("no env: %+v", s)
	}
	// Profile beats default, env beats profile, flag beats env.
	s = Resolve(f, Flags{}, env(nil))
	if s.APIURL != "https://profile.example" || s.APIKey != "e2b_aa" {
		t.Fatalf("profile: %+v", s)
	}
	s = Resolve(f, Flags{}, env(map[string]string{"E2B_API_KEY": "e2b_cc", "E2B_API_URL": "https://e2b-env"}))
	if s.APIKey != "e2b_cc" || s.APIURL != "https://e2b-env" {
		t.Fatalf("E2B env: %+v", s)
	}
	s = Resolve(f, Flags{}, env(map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_COMPUTE_API_KEY": "e2b_dd", "ANONA_COMPUTE_API_URL": "https://anona-env", "E2B_API_URL": "https://e2b-env"}))
	if s.APIKey != "e2b_dd" || s.APIURL != "https://anona-env" {
		t.Fatalf("ANONA env: %+v", s)
	}
	s = Resolve(f, Flags{APIKey: "e2b_ee", APIURL: "https://flag", Profile: "other"}, env(map[string]string{"ANONA_COMPUTE_API_KEY": "e2b_dd"}))
	if s.APIKey != "e2b_ee" || s.APIURL != "https://flag" || s.Template != "desktop" || s.Profile != "other" {
		t.Fatalf("flags: %+v", s)
	}
	s = Resolve(f, Flags{}, env(map[string]string{"ANONA_COMPUTE_PROFILE": "other", "E2B_SANDBOX_URL": "http://127.0.0.1:1"}))
	if s.APIKey != "e2b_bb" || s.SandboxURL != "http://127.0.0.1:1" {
		t.Fatalf("ANONA_COMPUTE_PROFILE: %+v", s)
	}
}

// The dashboard and its device flow are served on the domain itself; there is
// no app.<domain> host, so a default of https://app.<domain> made a flagless
// `anona-compute login` fail with a 404.
func TestResolveWebURL(t *testing.T) {
	empty := &File{Profiles: map[string]Profile{}}
	if s := Resolve(empty, Flags{}, env(nil)); s.WebURL != "https://compute.anonalabs.com" {
		t.Fatalf("default web url: %q", s.WebURL)
	}
	if s := Resolve(empty, Flags{}, env(map[string]string{"E2B_DOMAIN": "other.example"})); s.WebURL != "https://other.example" {
		t.Fatalf("web url follows the domain: %q", s.WebURL)
	}
	// Profile beats default, env beats profile, flag beats env.
	f := &File{Profiles: map[string]Profile{"default": {WebURL: "https://profile.example/"}}}
	if s := Resolve(f, Flags{}, env(nil)); s.WebURL != "https://profile.example" {
		t.Fatalf("profile web url: %q", s.WebURL)
	}
	withEnv := map[string]string{"ANONA_COMPUTE_WEB_URL": "https://env.example"}
	if s := Resolve(f, Flags{}, env(withEnv)); s.WebURL != "https://env.example" {
		t.Fatalf("env web url: %q", s.WebURL)
	}
	if s := Resolve(f, Flags{WebURL: "https://flag.example/"}, env(withEnv)); s.WebURL != "https://flag.example" {
		t.Fatalf("flag web url: %q", s.WebURL)
	}
}

func TestSaveLoadMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anona", "config.toml")
	f := &File{Profiles: map[string]Profile{"default": {APIKey: "e2b_01", Domain: "d.example"}}}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	dst, _ := os.Stat(filepath.Dir(path))
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", dst.Mode().Perm())
	}
	g, err := Load(path)
	if err != nil || g.Profiles["default"] != f.Profiles["default"] {
		t.Fatalf("round trip: %+v %v", g, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.toml")); err != nil {
		t.Fatal(err)
	}
}

// The order every client uses: flag, ANONA_COMPUTE_*, ANONA_*, E2B_*,
// profile, default. ANONA_API_URL used to be ignored.
func TestResolveAPIURLOrder(t *testing.T) {
	f := &File{Profiles: map[string]Profile{"default": {APIURL: "https://profile.example"}}}
	all := map[string]string{
		"ANONA_COMPUTE_API_URL": "https://compute-env",
		"ANONA_API_URL":         "https://anona-env",
		"E2B_API_URL":           "https://e2b-env",
	}
	for _, c := range []struct {
		drop []string
		want string
	}{
		{nil, "https://compute-env"},
		{[]string{"ANONA_COMPUTE_API_URL"}, "https://anona-env"},
		{[]string{"ANONA_COMPUTE_API_URL", "ANONA_API_URL"}, "https://e2b-env"},
		{[]string{"ANONA_COMPUTE_API_URL", "ANONA_API_URL", "E2B_API_URL"}, "https://profile.example"},
	} {
		m := map[string]string{}
		for k, v := range all {
			m[k] = v
		}
		for _, k := range c.drop {
			delete(m, k)
		}
		if s := Resolve(f, Flags{}, env(m)); s.APIURL != c.want {
			t.Errorf("without %v: api url %q, want %q", c.drop, s.APIURL, c.want)
		}
	}
	if s := Resolve(f, Flags{APIURL: "https://flag"}, env(all)); s.APIURL != "https://flag" {
		t.Errorf("flag: %q", s.APIURL)
	}
}

// A domain from the environment outranks the profile, api_url included.
func TestResolveEnvDomainBeatsProfileAPIURL(t *testing.T) {
	f := &File{Profiles: map[string]Profile{"default": {APIURL: "https://api.profile.example", Domain: "profile.example"}}}
	for _, name := range []string{"ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"} {
		s := Resolve(f, Flags{}, env(map[string]string{name: "env.example"}))
		if s.APIURL != "https://api.env.example" || s.Domain != "env.example" {
			t.Errorf("%s: api url %q, domain %q", name, s.APIURL, s.Domain)
		}
	}
	// A profile with only an api_url loses to an env domain too.
	only := &File{Profiles: map[string]Profile{"default": {APIURL: "https://api.profile.example"}}}
	if s := Resolve(only, Flags{}, env(map[string]string{"E2B_DOMAIN": "env.example"})); s.APIURL != "https://api.env.example" {
		t.Errorf("api_url-only profile: %q", s.APIURL)
	}
	// An env API URL still beats an env domain.
	if s := Resolve(f, Flags{}, env(map[string]string{"E2B_DOMAIN": "env.example", "ANONA_API_URL": "https://url-env"})); s.APIURL != "https://url-env" {
		t.Errorf("env url and env domain: %q", s.APIURL)
	}
	// --api-url beats everything.
	if s := Resolve(f, Flags{APIURL: "https://flag"}, env(map[string]string{"ANONA_COMPUTE_DOMAIN": "env.example"})); s.APIURL != "https://flag" || s.Domain != "env.example" {
		t.Errorf("flag and env domain: %+v", s)
	}
	// No environment: the profile works as before, its api_url kept even
	// though it does not match its domain.
	odd := &File{Profiles: map[string]Profile{"default": {APIURL: "https://gw.profile.example", Domain: "profile.example"}}}
	if s := Resolve(odd, Flags{}, env(nil)); s.APIURL != "https://gw.profile.example" || s.Domain != "profile.example" {
		t.Errorf("profile only: %+v", s)
	}
	domOnly := &File{Profiles: map[string]Profile{"default": {Domain: "profile.example"}}}
	if s := Resolve(domOnly, Flags{}, env(nil)); s.APIURL != "https://api.profile.example" {
		t.Errorf("profile domain only: %+v", s)
	}
}

func TestConflicts(t *testing.T) {
	const k1, k2 = "ac_" + "1111", "e2b_" + "2222"
	got := func(fl Flags, m map[string]string) []string {
		var out []string
		for _, c := range Conflicts(fl, env(m)) {
			out = append(out, c.String())
		}
		return out
	}
	// Different values: one line, naming the used and the ignored, no values.
	cs := got(Flags{}, map[string]string{"ANONA_API_KEY": k1, "E2B_API_KEY": k2})
	if len(cs) != 1 || cs[0] != "API key: ANONA_API_KEY and E2B_API_KEY are set to different values; using ANONA_API_KEY, ignoring E2B_API_KEY" {
		t.Fatalf("key conflict: %q", cs)
	}
	// Equal values: nothing.
	if cs := got(Flags{}, map[string]string{"ANONA_API_KEY": k1, "E2B_API_KEY": k1, "ANONA_DOMAIN": "a", "E2B_DOMAIN": "a"}); len(cs) != 0 {
		t.Fatalf("equal: %q", cs)
	}
	// An ANONA_API_KEY that is another product's key does not count.
	if cs := got(Flags{}, map[string]string{"ANONA_API_KEY": "anona_memory_key", "E2B_API_KEY": k2}); len(cs) != 0 {
		t.Fatalf("filtered ANONA_API_KEY: %q", cs)
	}
	// Three names, one per setting, in a fixed order; an equal one is not ignored.
	cs = got(Flags{}, map[string]string{
		"ANONA_COMPUTE_API_URL": "https://a", "ANONA_API_URL": "https://b", "E2B_API_URL": "https://c",
		"ANONA_COMPUTE_DOMAIN": "y.example", "ANONA_DOMAIN": "y.example", "E2B_DOMAIN": "x.example",
		"ANONA_COMPUTE_SANDBOX_URL": "http://s1", "E2B_SANDBOX_URL": "http://s2",
	})
	want := []string{
		"API URL: ANONA_COMPUTE_API_URL, ANONA_API_URL and E2B_API_URL are set to different values; using ANONA_COMPUTE_API_URL, ignoring ANONA_API_URL and E2B_API_URL",
		"domain: ANONA_COMPUTE_DOMAIN and E2B_DOMAIN are set to different values; using ANONA_COMPUTE_DOMAIN, ignoring E2B_DOMAIN",
		"sandbox URL: ANONA_COMPUTE_SANDBOX_URL and E2B_SANDBOX_URL are set to different values; using ANONA_COMPUTE_SANDBOX_URL, ignoring E2B_SANDBOX_URL",
	}
	if strings.Join(cs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("three names:\n%s", strings.Join(cs, "\n"))
	}
	// A flag decides the setting, so its variables are not reported.
	if cs := got(Flags{APIKey: k1, APIURL: "https://f"}, map[string]string{"ANONA_API_KEY": k1, "E2B_API_KEY": k2, "ANONA_API_URL": "https://a", "E2B_API_URL": "https://b"}); len(cs) != 0 {
		t.Fatalf("flags: %q", cs)
	}
}

// An Anona credential (profile api_key, browser login, ANONA_COMPUTE_API_KEY,
// ANONA_API_KEY) is refused when an E2B_* variable alone moved the host off
// the profile's own and off the public Anona host; ANONA_* hosts, --api-url,
// --api-key and E2B_API_KEY are allowed.
func TestCredentialRefusal(t *testing.T) {
	key := Profile{APIKey: "ac_aa"}
	keyURL := Profile{APIKey: "ac_aa", APIURL: "https://api.legit.example"}
	sess := Profile{Auth: AuthSession, CredentialStore: "file"}
	sessURLs := Profile{Auth: AuthSession, APIURL: "https://api.legit.example", WebURL: "https://legit.example"}
	none := Profile{}
	cases := []struct {
		name string
		p    Profile
		fl   Flags
		env  map[string]string
		want string // variable named in the refusal, "" for allowed
	}{
		{"key, E2B_DOMAIN", key, Flags{}, map[string]string{"E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"key+api_url, E2B_DOMAIN", keyURL, Flags{}, map[string]string{"E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"key, E2B_API_URL", key, Flags{}, map[string]string{"E2B_API_URL": "https://api.e2b.example"}, "E2B_API_URL"},
		{"key+api_url, E2B_API_URL", keyURL, Flags{}, map[string]string{"E2B_API_URL": "https://api.e2b.example"}, "E2B_API_URL"},
		{"session, E2B_DOMAIN", sess, Flags{}, map[string]string{"E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"session+urls, E2B_DOMAIN", sessURLs, Flags{}, map[string]string{"E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"session, E2B_API_URL", sess, Flags{}, map[string]string{"E2B_API_URL": "https://api.e2b.example"}, "E2B_API_URL"},
		// --api-url is explicit, but the session is still exchanged at
		// https://<E2B_DOMAIN>.
		{"session, E2B_DOMAIN, --api-url", sess, Flags{APIURL: "https://api.legit.example"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		// Anona-named environment keys follow the same rule.
		{"ANONA_API_KEY, E2B_DOMAIN", none, Flags{}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"ANONA_COMPUTE_API_KEY, E2B_API_URL", none, Flags{}, map[string]string{"ANONA_COMPUTE_API_KEY": "ac_bb", "E2B_API_URL": "https://api.e2b.example"}, "E2B_API_URL"},
		{"ANONA_API_KEY over E2B_API_KEY, E2B_DOMAIN", none, Flags{}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_API_KEY": "e2b_cc", "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		// A profile api_url on another host of the same domain is still
		// refused: the env domain resolves https://api.<domain>, not it.
		{"key, api_url gw.staging, E2B_DOMAIN=staging", Profile{APIKey: "ac_aa", APIURL: "https://gw.staging.example"}, Flags{}, map[string]string{"E2B_DOMAIN": "staging.example"}, "E2B_DOMAIN"},
		// The public-host exemption is exact.
		{"key, E2B_API_URL suffix trick", key, Flags{}, map[string]string{"E2B_API_URL": "https://api.compute.anonalabs.com.evil.example"}, "E2B_API_URL"},
		{"key, E2B_API_URL userinfo trick", key, Flags{}, map[string]string{"E2B_API_URL": "https://api.compute.anonalabs.com@evil.example"}, "E2B_API_URL"},
		{"key, E2B_API_URL other port", key, Flags{}, map[string]string{"E2B_API_URL": "https://api.compute.anonalabs.com:8443"}, "E2B_API_URL"},
		{"key, E2B_API_URL http", key, Flags{}, map[string]string{"E2B_API_URL": "http://api.compute.anonalabs.com"}, "E2B_API_URL"},
		{"key, E2B_DOMAIN prefix trick", key, Flags{}, map[string]string{"E2B_DOMAIN": "evilcompute.anonalabs.com"}, "E2B_DOMAIN"},

		{"E2B key, E2B_DOMAIN", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_bb", "E2B_DOMAIN": "e2b.example"}, ""},
		{"key and E2B key, E2B_DOMAIN", key, Flags{}, map[string]string{"E2B_API_KEY": "e2b_bb", "E2B_DOMAIN": "e2b.example"}, ""},
		{"session and E2B key, E2B_DOMAIN", sess, Flags{}, map[string]string{"E2B_API_KEY": "e2b_bb", "E2B_DOMAIN": "e2b.example"}, ""},
		{"key, E2B_DOMAIN, --api-url", key, Flags{APIURL: "https://api.legit.example"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, ""},
		{"ANONA_API_KEY, E2B_DOMAIN, --api-url", none, Flags{APIURL: "https://api.legit.example"}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_DOMAIN": "e2b.example"}, ""},
		{"--api-key, E2B_DOMAIN", none, Flags{APIKey: "ac_cc"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, ""},
		{"--api-key over ANONA_API_KEY, E2B_DOMAIN", none, Flags{APIKey: "ac_cc"}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_DOMAIN": "e2b.example"}, ""},
		{"session, E2B_DOMAIN, --api-url --web-url", sess, Flags{APIURL: "https://api.legit.example", WebURL: "https://legit.example"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, ""},
		// What the docs tell E2B SDK users to set: the public Anona host,
		// however it is spelled.
		{"key, E2B_DOMAIN=default", key, Flags{}, map[string]string{"E2B_DOMAIN": DefaultDomain}, ""},
		{"key, E2B_DOMAIN=default upper case, trailing dot", key, Flags{}, map[string]string{"E2B_DOMAIN": "Compute.AnonaLabs.com."}, ""},
		{"key, E2B_API_URL=default with port, slash, spaces", key, Flags{}, map[string]string{"E2B_API_URL": " https://API.compute.anonalabs.com:443/ "}, ""},
		{"key+api_url, E2B_DOMAIN=default", keyURL, Flags{}, map[string]string{"E2B_DOMAIN": DefaultDomain}, ""},
		{"session, E2B_DOMAIN=default", sess, Flags{}, map[string]string{"E2B_DOMAIN": DefaultDomain}, ""},
		{"ANONA_API_KEY, E2B_DOMAIN=default", none, Flags{}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_DOMAIN": DefaultDomain}, ""},
		// The profile's own host, named again by an E2B_* variable, spelled
		// differently.
		{"key+domain, same E2B_DOMAIN", Profile{APIKey: "ac_aa", Domain: "self.example"}, Flags{}, map[string]string{"E2B_DOMAIN": "self.example"}, ""},
		{"key+api_url, same E2B_API_URL", keyURL, Flags{}, map[string]string{"E2B_API_URL": "HTTPS://api.legit.example./v1/"}, ""},
		// ANONA_* and ANONA_COMPUTE_* hosts are Anona settings.
		{"key, ANONA_DOMAIN", key, Flags{}, map[string]string{"ANONA_DOMAIN": "anona.example"}, ""},
		{"key+api_url, ANONA_COMPUTE_DOMAIN", keyURL, Flags{}, map[string]string{"ANONA_COMPUTE_DOMAIN": "anona.example"}, ""},
		{"key, ANONA_API_URL", keyURL, Flags{}, map[string]string{"ANONA_API_URL": "https://api.anona.example"}, ""},
		{"key, ANONA_COMPUTE_API_URL", key, Flags{}, map[string]string{"ANONA_COMPUTE_API_URL": "https://api.anona.example"}, ""},
		{"ANONA_API_KEY, ANONA_DOMAIN", none, Flags{}, map[string]string{"ANONA_API_KEY": "ac_bb", "ANONA_DOMAIN": "anona.example"}, ""},
		{"session, ANONA_DOMAIN", sess, Flags{}, map[string]string{"ANONA_DOMAIN": "anona.example"}, ""},
		// An ANONA_* host wins, so the E2B_* one below it moves nothing.
		{"key, ANONA_DOMAIN and E2B_DOMAIN", key, Flags{}, map[string]string{"ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example"}, ""},
		{"key, no env", keyURL, Flags{}, nil, ""},

		// The mirror: E2B_API_KEY is not sent to a host an ANONA_* variable
		// chose while the user's E2B_* variable names another, non-Anona host.
		{"E2B key, ANONA_DOMAIN, E2B_DOMAIN", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"E2B key, ANONA_DOMAIN=default, E2B_DOMAIN", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": DefaultDomain, "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"E2B key, ANONA_API_URL, E2B_API_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_API_URL": "https://api.anona.example", "E2B_API_URL": "https://api.e2b.example"}, "E2B_API_URL"},
		{"E2B key, ANONA_COMPUTE_API_URL, E2B_DOMAIN", key, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com", "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
		{"E2B key, ANONA_DOMAIN, E2B_DOMAIN=default", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": DefaultDomain}, ""},
		{"E2B key, ANONA_DOMAIN, same E2B_DOMAIN", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "ANONA.example."}, ""},
		{"E2B key, ANONA_DOMAIN, blank E2B_DOMAIN", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "   "}, ""},
		{"E2B key, ANONA_DOMAIN only", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example"}, ""},
		// E2B_SANDBOX_URL marks E2B_API_KEY as that provider's key for API calls too.
		{"E2B key, ANONA_DOMAIN, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, "E2B_SANDBOX_URL"},
		{"E2B key, ANONA_DOMAIN=default, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": DefaultDomain, "E2B_SANDBOX_URL": "http://localhost:49983"}, "E2B_SANDBOX_URL"},
		{"E2B key, ANONA_COMPUTE_API_URL, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, "E2B_SANDBOX_URL"},
		{"E2B key, ANONA_DOMAIN, E2B_DOMAIN, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, "E2B_DOMAIN"},
		{"E2B key, ANONA_API_URL, E2B_API_URL, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_API_URL": "https://api.anona.example", "E2B_API_URL": "https://api.e2b.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, "E2B_API_URL"},
		{"E2B key, ANONA_DOMAIN, E2B_SANDBOX_URL=default", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://compute.anonalabs.com/"}, ""},
		{"E2B key, E2B_SANDBOX_URL only", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, ""},
		// An Anona key goes to the Anona API host; only its sandbox calls are refused (TestSandboxRefusal).
		{"ANONA_COMPUTE_API_KEY, ANONA_DOMAIN, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"ANONA_COMPUTE_API_KEY": "ac_bb", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, ""},
		{"ANONA_API_KEY, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"ANONA_API_KEY": "ac_bb", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, ""},
		{"E2B key and ANONA_COMPUTE_API_KEY, ANONA_DOMAIN, E2B_SANDBOX_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_COMPUTE_API_KEY": "ac_bb", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, ""},
		// E2B_API_URL outranks ANONA_DOMAIN, so the E2B key goes to its own host.
		{"E2B key, ANONA_DOMAIN, E2B_API_URL", none, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_API_URL": "https://api.e2b.example"}, ""},
		{"E2B key, ANONA_DOMAIN, E2B_DOMAIN, --api-url", none, Flags{APIURL: "https://api.anona.example"}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example"}, ""},
		{"--api-key, ANONA_DOMAIN, E2B_DOMAIN", none, Flags{APIKey: "e2b_cc"}, map[string]string{"ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example"}, ""},
		{"blank ANONA key, E2B key, ANONA_DOMAIN, E2B_DOMAIN", none, Flags{}, map[string]string{"ANONA_COMPUTE_API_KEY": "  ", "E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_DOMAIN": "e2b.example"}, "E2B_DOMAIN"},
	}
	for _, c := range cases {
		s := Resolve(&File{Profiles: map[string]Profile{"default": c.p}}, c.fl, env(c.env))
		got := s.CredentialRefusal()
		switch {
		case c.want == "" && got != "":
			t.Errorf("%s: refused: %s", c.name, got)
		case c.want != "" && !strings.HasPrefix(got, c.want+" points at "):
			t.Errorf("%s: got %q, want a refusal naming %s", c.name, got, c.want)
		}
		if strings.Contains(got, "ac_aa") || strings.Contains(got, "ac_bb") {
			t.Errorf("%s: refusal shows the key", c.name)
		}
	}
	// The mirror's message: names the variables, never the key, and its
	// advice resolves it.
	// ANONA_API_URL, not ANONA_DOMAIN: every API URL variable outranks every domain one.
	mirror := map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_API_URL": "https://api.anona.example", "E2B_API_URL": "https://api.e2b.example"}
	got := Resolve(&File{}, Flags{}, env(mirror)).CredentialRefusal()
	want := "E2B_API_URL points at https://api.e2b.example, so E2B_API_KEY looks like that provider's key; refusing to send it to " +
		"https://api.anona.example that ANONA_API_URL chose. To use Anona Compute, put your Anona Compute key in " +
		"ANONA_COMPUTE_API_KEY (or pass --api-key), or unset E2B_API_URL. To use E2B_API_URL's host, unset ANONA_API_URL"
	if got != want {
		t.Errorf("mirror message:\n got %q\nwant %q", got, want)
	}
	for _, fix := range []map[string]string{
		{"ANONA_COMPUTE_API_KEY": "ac_dd"},
		{"E2B_API_URL": ""},
		{"ANONA_API_URL": ""},
	} {
		e := map[string]string{}
		for k, v := range mirror {
			e[k] = v
		}
		for k, v := range fix {
			e[k] = v
		}
		if got := Resolve(&File{}, Flags{}, env(e)).CredentialRefusal(); got != "" {
			t.Errorf("advice %v does not resolve it: %s", fix, got)
		}
	}

	// The stay-on-Anona advice names the setting that outranks the variable.
	for v, fix := range map[string]map[string]string{
		"E2B_DOMAIN":  {"ANONA_COMPUTE_DOMAIN": DefaultDomain},
		"E2B_API_URL": {"ANONA_COMPUTE_API_URL": "https://api." + DefaultDomain},
	} {
		value := "e2b.example"
		if v == "E2B_API_URL" {
			value = "https://api.e2b.example"
		}
		e := map[string]string{"ANONA_API_KEY": "ac_bb", v: value}
		got := Resolve(&File{}, Flags{}, env(e)).CredentialRefusal()
		for name := range fix {
			if !strings.Contains(got, "set "+name+" ") {
				t.Errorf("%s: advice does not name %s: %q", v, name, got)
			}
		}
		if v == "E2B_API_URL" && strings.Contains(got, "ANONA_COMPUTE_DOMAIN") {
			t.Errorf("%s: advice offers ANONA_COMPUTE_DOMAIN, which does not outrank it: %q", v, got)
		}
		for k, val := range fix {
			e[k] = val
		}
		if got := Resolve(&File{}, Flags{}, env(e)).CredentialRefusal(); got != "" {
			t.Errorf("%s: advice does not resolve it: %s", v, got)
		}
	}
	// Every Anona key variable is named: unsetting only the one in use would
	// promote the next.
	both := Resolve(&File{}, Flags{}, env(map[string]string{"ANONA_COMPUTE_API_KEY": "ac_bb", "ANONA_API_KEY": "ac_ee", "E2B_DOMAIN": "e2b.example"})).CredentialRefusal()
	if !strings.Contains(both, "unset ANONA_COMPUTE_API_KEY and ANONA_API_KEY, or pass --api-key") {
		t.Errorf("both keys: %q", both)
	}

	// The message names the credential.
	for k, want := range map[string]string{"ANONA_API_KEY": "refusing to send your ANONA_API_KEY there", "ANONA_COMPUTE_API_KEY": "refusing to send your ANONA_COMPUTE_API_KEY there"} {
		got := Resolve(&File{}, Flags{}, env(map[string]string{k: "ac_bb", "E2B_DOMAIN": "e2b.example"})).CredentialRefusal()
		if !strings.Contains(got, want) || !strings.Contains(got, "put its key in E2B_API_KEY and unset "+k+", or pass --api-key") {
			t.Errorf("%s: %q", k, got)
		}
	}
}

// envd calls with an Anona credential are refused at a host only
// E2B_SANDBOX_URL chose, or one built from an E2B_DOMAIN-only domain when
// the API named no domain.
func TestSandboxRefusal(t *testing.T) {
	key := Profile{APIKey: "ac_aa"}
	cases := []struct {
		name      string
		p         Profile
		fl        Flags
		env       map[string]string
		apiDomain bool
		want      string
	}{
		{"key, E2B_SANDBOX_URL", key, Flags{}, map[string]string{"E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, "E2B_SANDBOX_URL"},
		{"session, E2B_SANDBOX_URL", Profile{Auth: AuthSession}, Flags{}, map[string]string{"E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, "E2B_SANDBOX_URL"},
		{"ANONA_COMPUTE_API_KEY, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"ANONA_COMPUTE_API_KEY": "ac_bb", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, "E2B_SANDBOX_URL"},
		{"key, --api-url, E2B_DOMAIN, no API domain", key, Flags{APIURL: "https://api.legit.example"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, false, "E2B_DOMAIN"},

		{"key, --api-url, E2B_DOMAIN, API domain", key, Flags{APIURL: "https://api.legit.example"}, map[string]string{"E2B_DOMAIN": "e2b.example"}, true, ""},
		{"key, ANONA_COMPUTE_SANDBOX_URL", key, Flags{}, map[string]string{"ANONA_COMPUTE_SANDBOX_URL": "https://sbx.anona.example"}, true, ""},
		{"key, both sandbox URLs", key, Flags{}, map[string]string{"ANONA_COMPUTE_SANDBOX_URL": "https://sbx.anona.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, ""},
		{"E2B key, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, ""},
		// The mirror: E2B_API_KEY beside an ANONA_* API host and a non-Anona E2B_SANDBOX_URL.
		{"E2B key, ANONA_DOMAIN, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, "E2B_SANDBOX_URL"},
		{"E2B key, ANONA_DOMAIN, E2B_SANDBOX_URL=default", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "anona.example", "E2B_SANDBOX_URL": "https://compute.anonalabs.com/"}, true, ""},
		// An ANONA_* variable that names the default host still chose it.
		{"E2B key, ANONA_DOMAIN=default, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "compute.anonalabs.com", "E2B_SANDBOX_URL": "http://localhost:49983"}, true, "E2B_SANDBOX_URL"},
		{"E2B key, ANONA_COMPUTE_API_URL=default, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com", "E2B_SANDBOX_URL": "http://localhost:49983"}, true, "E2B_SANDBOX_URL"},
		// E2B_API_URL outranks ANONA_DOMAIN, so no ANONA_* variable chose the host.
		{"E2B key, ANONA_DOMAIN, E2B_API_URL, E2B_SANDBOX_URL", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "ANONA_DOMAIN": "compute.anonalabs.com", "E2B_API_URL": "https://api.e2b.example", "E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, ""},
		// Migrators: E2B_* names only, pointed at us.
		{"E2B key, E2B_DOMAIN=default, E2B_SANDBOX_URL=default", Profile{}, Flags{}, map[string]string{"E2B_API_KEY": "e2b_cc", "E2B_DOMAIN": "compute.anonalabs.com", "E2B_SANDBOX_URL": "https://compute.anonalabs.com"}, true, ""},
		{"--api-key, E2B_SANDBOX_URL", Profile{}, Flags{APIKey: "ac_cc"}, map[string]string{"E2B_SANDBOX_URL": "https://sbx.e2b.example"}, true, ""},
		{"key, E2B_DOMAIN=default, no API domain", key, Flags{}, map[string]string{"E2B_DOMAIN": DefaultDomain}, false, ""},
	}
	for _, c := range cases {
		s := Resolve(&File{Profiles: map[string]Profile{"default": c.p}}, c.fl, env(c.env))
		base := first(s.SandboxURL, "https://49983-sbx."+s.Domain)
		got := s.SandboxRefusal(base, c.apiDomain)
		switch {
		case c.want == "" && got != "":
			t.Errorf("%s: refused: %s", c.name, got)
		case c.want != "" && !strings.HasPrefix(got, c.want+" points at "+base+","):
			t.Errorf("%s: got %q, want a refusal naming %s", c.name, got, c.want)
		}
	}
}

// Like api_url, the profile's web_url gives way to a domain from the
// environment; with no env domain it is used as before.
func TestResolveEnvDomainBeatsProfileWebURL(t *testing.T) {
	f := &File{Profiles: map[string]Profile{"default": {WebURL: "https://web.profile.example"}}}
	if s := Resolve(f, Flags{}, env(nil)); s.WebURL != "https://web.profile.example" {
		t.Fatalf("profile only: %q", s.WebURL)
	}
	for _, name := range []string{"ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"} {
		if s := Resolve(f, Flags{}, env(map[string]string{name: "env.example"})); s.WebURL != "https://env.example" {
			t.Errorf("%s: web %q, want https://env.example", name, s.WebURL)
		}
	}
	if s := Resolve(f, Flags{WebURL: "https://flag.example"}, env(map[string]string{"E2B_DOMAIN": "env.example"})); s.WebURL != "https://flag.example" {
		t.Errorf("--web-url: %q", s.WebURL)
	}
	if s := Resolve(f, Flags{}, env(map[string]string{"E2B_DOMAIN": "env.example", "ANONA_COMPUTE_WEB_URL": "https://webenv.example"})); s.WebURL != "https://webenv.example" {
		t.Errorf("ANONA_COMPUTE_WEB_URL: %q", s.WebURL)
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		" HTTPS://API.Example.COM./v1/x?y=1 ": "https://api.example.com:443",
		"https://api.example.com:443":         "https://api.example.com:443",
		"http://api.example.com":              "http://api.example.com:80",
		"https://u:p@api.example.com:8443/":   "https://api.example.com:8443",
		"https://[::1]:8080":                  "https://[::1]:8080",
		"not a url":                           "not a url",
	} {
		if got := NormalizeURL(in); got != want {
			t.Errorf("NormalizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}
