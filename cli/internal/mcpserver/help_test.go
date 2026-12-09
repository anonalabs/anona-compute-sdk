package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/mcpserver"
)

func connectHelp(t *testing.T, cfg mcpserver.Config) (*mcp.ClientSession, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/sandboxes/sbx1/help-requests":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["reason"] != "login needed" {
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(201)
			w.Write([]byte(`{"id":"r1","sandboxId":"sbx1","reason":"login needed","status":"open","createdAt":"2026-12-07T10:00:00Z","expiresAt":"2026-12-07T10:15:00Z","liveViewUrl":"https://api.test/v1/help-requests/r1/open?k=x"}`))
		case strings.HasPrefix(r.URL.Path, "/v1/sandboxes/sbx-off/"):
			// A team with help requests turned off: the gateway answers as for a route it does not have.
			w.WriteHeader(404)
			w.Write([]byte(`{"code":404,"message":"route not found: ` + r.Method + ` ` + r.URL.Path + `"}`))
		case r.Method == "GET" && r.URL.Path == "/v1/sandboxes/sbx1/help-requests/r1":
			w.Write([]byte(`{"id":"r1","sandboxId":"sbx1","reason":"login needed","status":"done","createdAt":"2026-12-07T10:00:00Z","expiresAt":"2026-12-07T10:15:00Z"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"code":404,"message":"not found"}`))
		}
	}))
	t.Cleanup(hs.Close)
	cfg.API = &api.Client{BaseURL: hs.URL, APIKey: key, HTTP: hs.Client()}
	cfg.Version = "test"
	srv := mcpserver.New(cfg)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, &seen
}

func helpToolSet(t *testing.T, cs *mcp.ClientSession) map[string]bool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, tl := range res.Tools {
		out[tl.Name] = true
	}
	return out
}

func TestHelpToolsRaiseThenWait(t *testing.T) {
	cs, seen := connectHelp(t, mcpserver.Config{})
	out, res := call(t, cs, "request_help", map[string]any{"sandbox_id": "sbx1", "reason": "login needed", "message": "MFA"})
	if res.IsError || out["request_id"] != "r1" || out["status"] != "open" || out["live_view_url"] == "" {
		t.Fatalf("request_help: %v %v", out, res.Content)
	}
	out, res = call(t, cs, "help_request_status", map[string]any{"sandbox_id": "sbx1", "request_id": "r1", "wait_seconds": 20})
	if res.IsError || out["status"] != "done" {
		t.Fatalf("help_request_status: %v %v", out, res.Content)
	}
	if got := (*seen)[1]; got != "GET /v1/sandboxes/sbx1/help-requests/r1?wait=20" {
		t.Fatalf("status call %q", got)
	}
	if !rejected(cs, "help_request_status", map[string]any{"sandbox_id": "sbx1", "request_id": "r1", "wait_seconds": 60}) {
		t.Error("wait_seconds over 50 accepted")
	}
}

// The tools are offered by default, a read-only session cannot raise one, and no tool marks a request done.
func TestHelpToolsAreGated(t *testing.T) {
	cs, _ := connectHelp(t, mcpserver.Config{})
	if n := helpToolSet(t, cs); !n["request_help"] || !n["help_request_status"] {
		t.Fatalf("help tools not offered by default: %v", n)
	}
	cs, _ = connectHelp(t, mcpserver.Config{ReadOnly: true})
	n := helpToolSet(t, cs)
	if n["request_help"] || !n["help_request_status"] {
		t.Fatalf("read-only tools: %v", n)
	}
	cs, _ = connectHelp(t, mcpserver.Config{})
	for name := range helpToolSet(t, cs) {
		if name == "help_request_done" || name == "resolve_help_request" {
			t.Fatalf("an agent can mark its own request done: %s", name)
		}
	}
}

// A team with help requests turned off gets a message that says so, not "route not found".
func TestHelpToolsSayWhenTurnedOff(t *testing.T) {
	cs, _ := connectHelp(t, mcpserver.Config{})
	_, res := call(t, cs, "request_help", map[string]any{"sandbox_id": "sbx-off", "reason": "login needed"})
	if !res.IsError {
		t.Fatal("request_help succeeded for a team with help requests off")
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, api.HelpNotOnMessage) || strings.Contains(text, "route not found") {
		t.Fatalf("error %q", text)
	}
}

// reason is held to the gateway's 120 characters before any request is sent.
func TestHelpReasonLimit(t *testing.T) {
	cs, seen := connectHelp(t, mcpserver.Config{})
	if !rejected(cs, "request_help", map[string]any{"sandbox_id": "sbx1", "reason": strings.Repeat("x", 121)}) {
		t.Error("a 121-character reason accepted")
	}
	if len(*seen) != 0 {
		t.Fatalf("a request was sent: %v", *seen)
	}
}
