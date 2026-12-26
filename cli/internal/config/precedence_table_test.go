package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The CLI against the case table the Python and TypeScript SDKs are tested on
// (sdk/testdata/settings-precedence.json, generated from the rules in
// sdk/testdata/gen_settings_precedence.py), so the three clients resolve the key
// and API URL the same way and refuse the same setups. Cases with a domain
// argument or E2B_DEBUG are skipped: the CLI has neither. No profile is used;
// the profile's place in the order is covered by the tests in config_test.go.
func TestSharedSettingsTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "sdk", "testdata", "settings-precedence.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			Name   string            `json:"name"`
			Env    map[string]string `json:"env"`
			Args   map[string]string `json:"args"`
			Expect struct {
				APIKeyFrom *string `json:"api_key_from"`
				APIURL     string  `json:"api_url"`
				Refused    *string `json:"refused"`
			} `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, c := range table.Cases {
		if c.Args["domain"] != "" || c.Env["E2B_DEBUG"] != "" {
			continue
		}
		ran++
		t.Run(c.Name, func(t *testing.T) {
			getenv := func(k string) string { return c.Env[k] }
			s := Resolve(&File{}, Flags{APIKey: c.Args["api_key"], APIURL: c.Args["api_url"]}, getenv)
			refused := ""
			if c.Expect.Refused != nil {
				refused = *c.Expect.Refused
			}
			api, sbx := s.CredentialRefusal(), s.SandboxRefusal(s.SandboxURL, true)
			// The CLI is stricter on one point: it exempts no sandbox host,
			// because there is no fixed public one (each sandbox has its own),
			// so an Anona credential beside E2B_SANDBOX_URL is refused even
			// when it names the Anona host. The SDKs allow that.
			if refused == "" && sbx != "" && strings.HasPrefix(s.KeySource, "ANONA_") &&
				isAnonaURL(c.Env["E2B_SANDBOX_URL"]) && strings.HasPrefix(sbx, "E2B_SANDBOX_URL ") {
				sbx = ""
			}
			switch refused {
			case "":
				if api != "" || sbx != "" {
					t.Fatalf("refused, want allowed: %q %q", api, sbx)
				}
			case "E2B_SANDBOX_URL":
				if !strings.HasPrefix(sbx, "E2B_SANDBOX_URL ") {
					t.Fatalf("sandbox refusal = %q, want one naming E2B_SANDBOX_URL", sbx)
				}
				// E2B_API_KEY is that provider's key: API calls refuse it too,
				// as in the SDKs. An Anona key may still reach the Anona API.
				if s.KeySource == "E2B_API_KEY" && !strings.HasPrefix(api, "E2B_SANDBOX_URL ") {
					t.Fatalf("API refusal = %q, want one naming E2B_SANDBOX_URL", api)
				}
				return
			default:
				if !strings.HasPrefix(api, refused+" ") {
					t.Fatalf("refusal = %q, want one naming %s", api, refused)
				}
				return
			}
			want := ""
			if c.Expect.APIKeyFrom != nil {
				want = *c.Expect.APIKeyFrom
				if want == "argument" {
					want = "flag"
				}
			}
			if s.KeySource != want {
				t.Errorf("key from %q, want %q", s.KeySource, want)
			}
			if s.APIURL != c.Expect.APIURL {
				t.Errorf("API URL %q, want %q", s.APIURL, c.Expect.APIURL)
			}
		})
	}
	if ran < 100 {
		t.Fatalf("only %d cases ran", ran)
	}
}
