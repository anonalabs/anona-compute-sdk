package mcpserver_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

var uuidKey = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func sentKeys(fake *fakee2b.Server, path string) []string {
	var out []string
	for _, r := range fake.Requests() {
		if r.Method == "POST" && r.Path == path {
			out = append(out, r.Header.Get("Idempotency-Key"))
		}
	}
	return out
}

func errText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// create_sandbox sends a new key per call and returns it; a given
// idempotency_key is sent as it is, returns the same sandbox, and is validated.
func TestCreateSandboxIdempotencyKey(t *testing.T) {
	cs, fake := connect(t, false)
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	if res.IsError {
		t.Fatalf("create: %s", errText(res))
	}
	out2, _ := call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	keys := sentKeys(fake, "/v2/sandboxes")
	if len(keys) != 2 || !uuidKey.MatchString(keys[0]) || keys[0] == keys[1] {
		t.Fatalf("keys %q, want two different UUIDs", keys)
	}
	if out["idempotency_key"] != keys[0] || out2["idempotency_key"] != keys[1] {
		t.Errorf("results %v / %v do not return the keys sent", out["idempotency_key"], out2["idempotency_key"])
	}

	again, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "idempotency_key": keys[0]})
	if res.IsError || again["sandbox_id"] != out["sandbox_id"] || again["idempotency_key"] != keys[0] {
		t.Errorf("retry with the key: %v %s, want sandbox %v", again, errText(res), out["sandbox_id"])
	}
	if k := sentKeys(fake, "/v2/sandboxes"); k[len(k)-1] != keys[0] {
		t.Errorf("given key not sent: %q", k)
	}

	n := len(fake.Requests())
	if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "idempotency_key": "Not Valid"}); !res.IsError || !strings.Contains(errText(res), "idempotency_key") {
		t.Errorf("invalid key: %s", errText(res))
	}
	if len(fake.Requests()) != n {
		t.Error("an invalid key was sent")
	}
	// Reused with other arguments: the caller's mistake, said so.
	if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "python", "idempotency_key": keys[0]}); !res.IsError || !strings.Contains(errText(res), "different arguments") {
		t.Errorf("mismatch: %s", errText(res))
	}
}

// An unknown outcome after the retries names the key to call again with.
func TestCreateSandboxUnknownOutcomeNamesKey(t *testing.T) {
	cs, fake := connect(t, false)
	fake.InjectFault(fakee2b.Fault{Method: "POST", Path: "/v2/sandboxes", Status: 504, Times: 10,
		Header: map[string]string{"Should-Retry": "true", "Retry-After": "0"},
		Body:   `{"code":504,"error_code":"sandbox_create_failed","message":"the outcome is unknown"}`})
	_, res := call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	keys := sentKeys(fake, "/v2/sandboxes")
	if !res.IsError || len(keys) != 4 || !strings.Contains(errText(res), "idempotency key "+keys[0]) {
		t.Fatalf("after %d attempts: %s", len(keys), errText(res))
	}
}

// fork_sandbox sends one key for all its copies and returns it.
func TestForkSandboxIdempotencyKey(t *testing.T) {
	cs, fake := connect(t, false)
	id := fake.AddSandbox("base")
	out, res := call(t, cs, "fork_sandbox", map[string]any{"sandbox_id": id, "count": 2})
	if res.IsError {
		t.Fatalf("fork: %s", errText(res))
	}
	keys := sentKeys(fake, "/sandboxes/"+id+"/fork")
	if len(keys) != 1 || !uuidKey.MatchString(keys[0]) || out["idempotency_key"] != keys[0] {
		t.Fatalf("keys %q, result key %v", keys, out["idempotency_key"])
	}
}
