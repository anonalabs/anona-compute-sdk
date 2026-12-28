package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/envd"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/mcpserver"
)

const key = "e2b_0123456789abcdef0123456789abcdef"

// connect runs the server against the fake gateway (fakee2b, which also
// serves envd's process service) over in-memory MCP transports.
func connect(t *testing.T, readOnly bool) (*mcp.ClientSession, *fakee2b.Server) {
	t.Helper()
	return connectWith(t, readOnly, false)
}

// connectWith is connect with the runners tools on or off (Config.Runners, hidden until launch).
func connectWith(t *testing.T, readOnly, runners bool) (*mcp.ClientSession, *fakee2b.Server) {
	t.Helper()
	fake := fakee2b.New(key)
	hs := httptest.NewServer(fake.Handler())
	t.Cleanup(hs.Close)
	srv := mcpserver.New(mcpserver.Config{
		API:      &api.Client{BaseURL: hs.URL, APIKey: key, HTTP: hs.Client()},
		ReadOnly: readOnly,
		Runners:  runners,
		Version:  "test",
		Envd: func(id, token, version string, domain *string, user string) *envd.Client {
			return &envd.Client{BaseURL: hs.URL, SandboxID: id, AccessToken: token, EnvdVersion: version, User: user, HTTP: &http.Client{}}
		},
		Whoami: func(context.Context) (map[string]any, error) { return map[string]any{"auth": "api_key"}, nil },
	})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, fake
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		if tl.Description == "" || tl.InputSchema == nil || tl.Annotations == nil {
			t.Errorf("%s: missing description, schema or annotations", tl.Name)
		}
	}
	return names
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out map[string]any
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	return out, res
}

func TestReadOnlyToolSet(t *testing.T) {
	cs, _ := connect(t, true)
	names := toolNames(t, cs)
	want := []string{"get_live_view_url", "get_sandbox", "get_sandbox_logs", "get_sandbox_metrics", "get_usage",
		"help_request_status", "list_sandboxes", "list_snapshots", "list_templates", "whoami"}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("read-only tools %v, want %v", names, want)
	}
	if !strings.Contains(cs.InitializeResult().Instructions, "read-only") {
		t.Fatalf("instructions do not say read-only: %q", cs.InitializeResult().Instructions)
	}
	// A tool that is not offered cannot be called either.
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "kill_sandbox", Arguments: map[string]any{"sandbox_id": "x"}}); err == nil {
		t.Fatal("kill_sandbox callable in a read-only session")
	}
}

// An agent on the MCP server has no way to name a secret or write a network
// rule: no tool is about either, and a create takes none. Its sandboxes run
// under the team's rules.
func TestNoToolTouchesSecretsOrRules(t *testing.T) {
	cs, _ := connect(t, false)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		for _, w := range []string{"vault", "secret", "network", "binding"} {
			if strings.Contains(tl.Name, w) {
				t.Errorf("tool %s", tl.Name)
			}
		}
		schema, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{`"network"`, `"rules"`, `"secrets"`, `"vault"`, `"allow_out"`} {
			if strings.Contains(string(schema), w) {
				t.Errorf("tool %s takes %s: %s", tl.Name, w, schema)
			}
		}
	}
}

// The three runners tools are registered only with Config.Runners (ANONA_ENABLE_RUNNERS=1 in the CLI),
// in a read-only session as well as a full one.
func TestRunnersToolsOnlyWhenEnabled(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		off, _ := connectWith(t, readOnly, false)
		on, _ := connectWith(t, readOnly, true)
		offNames, onNames := toolNames(t, off), toolNames(t, on)
		if len(onNames) != len(offNames)+3 {
			t.Fatalf("readOnly=%v: %d tools with runners, %d without", readOnly, len(onNames), len(offNames))
		}
		for _, n := range []string{"runners_status", "runners_jobs", "runners_job"} {
			if slices.Contains(offNames, n) || !slices.Contains(onNames, n) {
				t.Fatalf("readOnly=%v: %s offered=%v without runners, %v with", readOnly, n, slices.Contains(offNames, n), slices.Contains(onNames, n))
			}
		}
	}
}

// The gateway's egress policy warnings on a create (a network rule it dropped)
// are in the tool's result; without any there is no field.
func TestCreateSandboxShowsWarnings(t *testing.T) {
	cs, fake := connect(t, false)
	const warning = "network.rules[httpbin.org]: the host is not in allowOut, so its transform can never apply and was dropped"
	fake.Configure(func(s *fakee2b.Server) { s.CreateWarnings = []string{warning} })
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	if ws, _ := out["warnings"].([]any); res.IsError || len(ws) != 1 || ws[0] != warning {
		t.Fatalf("warnings %v in %v %v", out["warnings"], out, res.Content)
	}
	fake.Configure(func(s *fakee2b.Server) { s.CreateWarnings = nil })
	out, res = call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	if _, ok := out["warnings"]; res.IsError || ok {
		t.Fatalf("no warnings: %v %v", out, res.Content)
	}
}

// Sandboxes pause when idle by default, so idle_pause_minutes 0 must send
// autoPause false (off, killed at the lifetime); {"idleMinutes": 0} would
// turn the kill into a pause.
func TestCreateIdlePauseMinutes(t *testing.T) {
	cs, fake := connect(t, false)
	lastAutoPause := func() (json.RawMessage, bool) {
		var body map[string]json.RawMessage
		for _, r := range fake.Requests() {
			if r.Method == "POST" && r.Path == "/v2/sandboxes" {
				body = nil
				_ = json.Unmarshal([]byte(r.Body), &body)
			}
		}
		ap, ok := body["autoPause"]
		return ap, ok
	}
	for _, c := range []struct {
		in   map[string]any
		want string // "": not sent
	}{
		{map[string]any{"template": "base"}, ""},
		{map[string]any{"template": "base", "idle_pause_minutes": 0}, "false"},
		{map[string]any{"template": "base", "idle_pause_minutes": 30}, `{"idleMinutes":30}`},
		{map[string]any{"template": "base", "auto_pause": true, "idle_pause_minutes": 0}, `{"idleMinutes":0}`},
	} {
		if _, res := call(t, cs, "create_sandbox", c.in); res.IsError {
			t.Fatalf("%v: %v", c.in, res.Content)
		}
		ap, ok := lastAutoPause()
		if (c.want == "") == ok || (ok && string(ap) != c.want) {
			t.Errorf("%v: autoPause %s (sent %v), want %q", c.in, ap, ok, c.want)
		}
	}
}

// create_sandbox takes a size like `anona-compute create --size`, passed
// through to the create body; anything but the four sizes is refused by the
// schema before a request is made.
func TestCreateSize(t *testing.T) {
	cs, fake := connect(t, false)
	createBody := func() map[string]any {
		var body map[string]any
		for _, r := range fake.Requests() {
			if r.Method == "POST" && r.Path == "/v2/sandboxes" {
				body = nil
				_ = json.Unmarshal([]byte(r.Body), &body)
			}
		}
		return body
	}
	for _, size := range []string{"small", "medium", "large", "xl"} {
		if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "size": size}); res.IsError {
			t.Fatalf("create at %s: %v", size, res.Content)
		}
		if got := createBody()["size"]; got != size {
			t.Fatalf("create body size %v, want %s", got, size)
		}
	}
	if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "base"}); res.IsError {
		t.Fatalf("create: %v", res.Content)
	} else if _, ok := createBody()["size"]; ok {
		t.Fatal("a create with no size sent one")
	}
	n := len(fake.Requests())
	if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "size": "huge"}); !res.IsError {
		t.Fatal("size huge accepted")
	}
	if len(fake.Requests()) != n {
		t.Fatal("a refused size reached the gateway")
	}

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name != "create_sandbox" {
			continue
		}
		// Every plan allows a sandbox with no time limit.
		if strings.Contains(tl.Description, "if the plan allows") {
			t.Errorf("create_sandbox description: %s", tl.Description)
		}
		if !strings.Contains(tl.Description, "size") {
			t.Errorf("create_sandbox description does not mention size: %s", tl.Description)
		}
	}
}

func TestCreateRunKill(t *testing.T) {
	cs, fake := connect(t, false)
	if n := len(toolNames(t, cs)); n != 28 { // get_ssh_config is off without an SSH func; runners_* are off by default
		t.Fatalf("%d tools", n)
	}
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "timeout_seconds": 120, "internet": false, "metadata": map[string]any{"k": "v"}})
	if res.IsError {
		t.Fatalf("create: %v", res.Content)
	}
	id := out["sandbox_id"].(string)
	var body map[string]any
	for _, r := range fake.Requests() {
		if r.Method == "POST" && r.Path == "/v2/sandboxes" {
			_ = json.Unmarshal([]byte(r.Body), &body)
		}
	}
	if body["templateID"] != "base" || body["timeout"] != float64(120) || body["allow_internet_access"] != false {
		t.Fatalf("create body %v", body)
	}

	out, res = call(t, cs, "run_command", map[string]any{"sandbox_id": id, "command": "echo hi; echo oops >&2; exit 7", "env": map[string]any{"A": "1"}})
	if res.IsError || out["exit_code"] != float64(7) || out["stdout"] != "hi\n" || out["stderr"] != "oops\n" {
		t.Fatalf("run_command: %v %v", out, res.Content)
	}
	st := fake.Starts()
	if len(st) != 1 || st[0].Cmd != "/bin/bash" || st[0].Args[1] != "-c" || st[0].Envs["A"] != "1" {
		t.Fatalf("envd start %+v", st)
	}

	// Input validation happens before the handler.
	if _, res := call(t, cs, "run_command", map[string]any{"sandbox_id": id}); !res.IsError {
		t.Fatal("run_command without command accepted")
	}
	if _, res := call(t, cs, "list_sandboxes", map[string]any{"state": "dead"}); !res.IsError {
		t.Fatal("bad state enum accepted")
	}

	if _, res := call(t, cs, "kill_sandbox", map[string]any{"sandbox_id": id}); res.IsError {
		t.Fatalf("kill: %v", res.Content)
	}
	// A second kill is 404, from the fake and from the gateway alike (E2B's
	// answer for a sandbox that is already gone).
	_, res = call(t, cs, "kill_sandbox", map[string]any{"sandbox_id": id})
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "404") {
		t.Fatalf("second kill: %v", res.Content)
	}
}

// TestKillProcessIdempotent: kill_process on a PID that is already gone (or
// never existed) is success, mirroring pause_sandbox's already_paused
// pattern, not a tool error (bug #8).
func TestKillProcessIdempotent(t *testing.T) {
	cs, _ := connect(t, false)
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "timeout_seconds": 120, "internet": false})
	if res.IsError {
		t.Fatalf("create: %v", res.Content)
	}
	id := out["sandbox_id"].(string)

	out, res = call(t, cs, "kill_process", map[string]any{"sandbox_id": id, "pid": 999999})
	if res.IsError {
		t.Fatalf("kill_process on an unknown pid: %v", res.Content)
	}
	if out["status"] != "already_exited" {
		t.Fatalf("status = %v, want already_exited", out["status"])
	}
}

func TestListTemplates(t *testing.T) {
	cs, fake := connect(t, true)
	fake.Templates = []map[string]any{{"templateID": "abc123", "buildID": "b1", "cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 1024,
		"public": false, "aliases": []string{"my-env"}, "names": []string{"my-env"}, "createdAt": "2026-10-28T10:00:00Z",
		"updatedAt": "2026-10-28T10:05:00Z", "createdBy": nil, "lastSpawnedAt": nil, "spawnCount": 0, "buildCount": 1,
		"envdVersion": "0.5.13", "buildStatus": "ready", "phase": "ready"}}
	out, res := call(t, cs, "list_templates", map[string]any{})
	if res.IsError {
		t.Fatalf("list_templates: %v", res.Content)
	}
	ts := out["templates"].([]any)
	var builtin, custom []map[string]any
	for _, x := range ts {
		m := x.(map[string]any)
		if m["builtin"] == true {
			builtin = append(builtin, m)
		} else {
			custom = append(custom, m)
		}
	}
	if len(custom) != 1 {
		t.Fatalf("custom templates %v", out)
	}
	tpl := custom[0]
	if tpl["template_id"] != "abc123" || tpl["status"] != "ready" || tpl["names"].([]any)[0] != "my-env" || tpl["updated_at"] != "2026-10-28T10:05:00Z" {
		t.Fatalf("template %v", tpl)
	}
	// The fake gateway does not state a start size: none is invented.
	if _, ok := tpl["start_size"]; ok {
		t.Fatalf("start_size from a gateway that does not state one: %v", tpl)
	}
	if len(builtin) != len(fakee2b.DefaultPlatform) {
		t.Fatalf("built-in templates %d, want %d: %v", len(builtin), len(fakee2b.DefaultPlatform), out)
	}
	var base map[string]any
	for _, m := range builtin {
		if m["template_id"] == "base" {
			base = m
		}
	}
	if base == nil || base["status"] != "ready" || base["names"].([]any)[0] != "base" {
		t.Fatalf("base built-in missing or wrong: %v", builtin)
	}
}

// TestListTemplatesWithoutCatalog: a gateway that predates the template
// catalog still lists the organization's own templates.
func TestListTemplatesWithoutCatalog(t *testing.T) {
	cs, fake := connect(t, true)
	fake.NoCatalog = true
	fake.Templates = []map[string]any{{"templateID": "abc123", "buildID": "b1", "cpuCount": 2, "memoryMB": 2048, "buildStatus": "ready",
		"names": []string{"my-env"}, "updatedAt": "2026-10-28T10:05:00Z"}}
	out, res := call(t, cs, "list_templates", map[string]any{})
	if res.IsError {
		t.Fatalf("list_templates: %v", res.Content)
	}
	ts := out["templates"].([]any)
	if len(ts) != 1 || ts[0].(map[string]any)["builtin"] != false {
		t.Fatalf("templates %v", out)
	}
}

// TestListTemplatesStartSize: a gateway that states startSize has it passed
// through as start_size, beside the template's own figures, unchanged.
func TestListTemplatesStartSize(t *testing.T) {
	cs, fake := connect(t, true)
	fake.NoCatalog = true
	fake.Templates = []map[string]any{{"templateID": "abc123", "buildID": "b1", "cpuCount": 2, "memoryMB": 1024, "buildStatus": "ready",
		"names": []string{"my-env"}, "updatedAt": "2026-10-28T10:05:00Z",
		"startSize": map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}}}
	out, res := call(t, cs, "list_templates", map[string]any{})
	if res.IsError {
		t.Fatalf("list_templates: %v", res.Content)
	}
	tpl := out["templates"].([]any)[0].(map[string]any)
	ss, _ := tpl["start_size"].(map[string]any)
	if ss == nil || ss["name"] != "small" || ss["cpu_count"] != float64(1) || ss["memory_mb"] != float64(2048) || ss["disk_size_mb"] != float64(10240) {
		t.Fatalf("start_size %v", tpl)
	}
	if tpl["cpu_count"] != float64(2) || tpl["memory_mb"] != float64(1024) {
		t.Fatalf("the template's own figures changed: %v", tpl)
	}
}

// TestListTemplatesCatalogStartSize: a built-in has start_size only when the
// catalog states startSize; it is never derived from defaultSize.
func TestListTemplatesCatalogStartSize(t *testing.T) {
	cs, fake := connect(t, true)
	small := map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}
	fake.CatalogFields = map[string]map[string]any{
		"base":   {"cpuCount": 2, "memoryMB": 1024, "defaultSize": "small", "startSize": small},
		"python": {"cpuCount": 2, "memoryMB": 1024, "defaultSize": "small"},
	}
	out, res := call(t, cs, "list_templates", map[string]any{})
	if res.IsError {
		t.Fatalf("list_templates: %v", res.Content)
	}
	byID := map[string]map[string]any{}
	for _, x := range out["templates"].([]any) {
		m := x.(map[string]any)
		byID[m["template_id"].(string)] = m
	}
	if ss, _ := byID["base"]["start_size"].(map[string]any); ss == nil || ss["name"] != "small" || ss["cpu_count"] != float64(1) || byID["base"]["cpu_count"] != float64(2) {
		t.Fatalf("base %v", byID["base"])
	}
	if _, ok := byID["python"]["start_size"]; ok {
		t.Fatalf("python derives a start size: %v", byID["python"])
	}
}

// TestListTemplatesRequiredSize: on a plan too small for a template the
// gateway sends requiredSize instead of startSize, passed through as
// required_size, for a built-in (catalog) and a custom template alike.
func TestListTemplatesRequiredSize(t *testing.T) {
	cs, fake := connect(t, true)
	medium := map[string]any{"name": "medium", "cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 20480}
	fake.CatalogFields = map[string]map[string]any{"desktop": {"cpuCount": 2, "memoryMB": 4096, "requiredSize": medium}}
	fake.Templates = []map[string]any{{"templateID": "t-big", "cpuCount": 6, "memoryMB": 12288, "buildStatus": "ready", "names": []string{"big"},
		"updatedAt": "2026-10-28T10:05:00Z", "requiredSize": map[string]any{"cpuCount": 6, "memoryMB": 12288, "diskSizeMB": 4096}}}
	out, res := call(t, cs, "list_templates", map[string]any{})
	if res.IsError {
		t.Fatalf("list_templates: %v", res.Content)
	}
	byID := map[string]map[string]any{}
	for _, x := range out["templates"].([]any) {
		m := x.(map[string]any)
		byID[m["template_id"].(string)] = m
	}
	if rs, _ := byID["desktop"]["required_size"].(map[string]any); rs == nil || rs["name"] != "medium" || byID["desktop"]["start_size"] != nil {
		t.Fatalf("desktop %v", byID["desktop"])
	}
	if rs, _ := byID["t-big"]["required_size"].(map[string]any); rs == nil || rs["cpu_count"] != float64(6) || rs["name"] != nil || byID["t-big"]["start_size"] != nil {
		t.Fatalf("t-big %v", byID["t-big"])
	}
	if _, ok := byID["base"]["required_size"]; ok {
		t.Fatalf("base %v", byID["base"])
	}
}

// TestEndAtNullForNoDeadline: a sandbox with no time limit (extend_sandbox
// timeout_seconds -1) must report end_at as JSON null, not "" (bug #9). A
// sandbox with a real deadline must still report a valid timestamp string.
func TestEndAtNullForNoDeadline(t *testing.T) {
	cs, _ := connect(t, false)
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "timeout_seconds": 120})
	if res.IsError {
		t.Fatalf("create: %v", res.Content)
	}
	id := out["sandbox_id"].(string)

	// Normal sandbox: end_at must still be a valid, non-empty timestamp string.
	_, res = call(t, cs, "get_sandbox", map[string]any{"sandbox_id": id})
	if res.IsError {
		t.Fatalf("get_sandbox: %v", res.Content)
	}
	raw := res.Content[0].(*mcp.TextContent).Text
	var normal map[string]any
	if err := json.Unmarshal([]byte(raw), &normal); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	endAt, ok := normal["end_at"].(string)
	if !ok || endAt == "" {
		t.Fatalf("normal sandbox end_at = %v (%T), want non-empty string", normal["end_at"], normal["end_at"])
	}

	// Remove the deadline.
	if _, res := call(t, cs, "extend_sandbox", map[string]any{"sandbox_id": id, "timeout_seconds": -1}); res.IsError {
		t.Fatalf("extend_sandbox -1: %v", res.Content)
	}

	_, res = call(t, cs, "get_sandbox", map[string]any{"sandbox_id": id})
	if res.IsError {
		t.Fatalf("get_sandbox: %v", res.Content)
	}
	raw = res.Content[0].(*mcp.TextContent).Text
	if strings.Contains(raw, `"end_at":""`) {
		t.Fatalf("get_sandbox raw JSON has end_at:\"\": %s", raw)
	}
	var noDeadline map[string]any
	if err := json.Unmarshal([]byte(raw), &noDeadline); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v, present := noDeadline["end_at"]; present && v != nil {
		t.Fatalf("get_sandbox end_at = %v, want null or absent", v)
	}

	// list_sandboxes must agree.
	_, res = call(t, cs, "list_sandboxes", map[string]any{})
	if res.IsError {
		t.Fatalf("list_sandboxes: %v", res.Content)
	}
	raw = res.Content[0].(*mcp.TextContent).Text
	if strings.Contains(raw, `"end_at":""`) {
		t.Fatalf("list_sandboxes raw JSON has end_at:\"\": %s", raw)
	}
	var listOut map[string]any
	if err := json.Unmarshal([]byte(raw), &listOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	sbs := listOut["sandboxes"].([]any)
	found := false
	for _, s := range sbs {
		sb := s.(map[string]any)
		if sb["sandbox_id"] == id {
			found = true
			if v, present := sb["end_at"]; present && v != nil {
				t.Fatalf("list_sandboxes end_at = %v, want null or absent", v)
			}
		}
	}
	if !found {
		t.Fatalf("sandbox %s not found in list_sandboxes output: %s", id, raw)
	}
}

func TestGetUsage(t *testing.T) {
	cs, fake := connect(t, true) // read-only sessions (viewers) may read usage
	out, res := call(t, cs, "get_usage", map[string]any{})
	if res.IsError {
		t.Fatalf("get_usage: %v", res.Content)
	}
	totals, _ := out["totals"].(map[string]any)
	period, _ := out["period"].(map[string]any)
	if totals["amount_usd"] != 1.351 || period["key"] != "2026-10" || out["daily"] != nil {
		t.Fatalf("get_usage: %v", out)
	}
	out, res = call(t, cs, "get_usage", map[string]any{"period": "2026-09", "include_daily": true})
	if res.IsError || out["period"].(map[string]any)["key"] != "2026-09" || out["daily"] == nil {
		t.Fatalf("get_usage 2026-09: %v %v", out, res.Content)
	}
	last := fake.Requests()[len(fake.Requests())-1]
	if last.Path != "/v1/usage" || last.Query.Get("period") != "2026-09" || last.Header.Get("X-API-Key") != key {
		t.Fatalf("request %+v", last)
	}
	if _, res := call(t, cs, "get_usage", map[string]any{"period": "last week"}); !res.IsError {
		t.Fatal("bad period accepted")
	}
}

// A gateway failure keeps its request ID in the tool's error text, so an
// agent can quote it to support.
func TestToolErrorCarriesRequestID(t *testing.T) {
	cs, _ := connect(t, false)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_sandbox", Arguments: map[string]any{"sandbox_id": "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("want an error, got %+v", res)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "(request req-fake-404)") {
		t.Fatalf("error text %q lacks the request ID", text)
	}
}

// TestPauseSandboxSpotRefused: a spot sandbox's pause is refused with 409
// spot_not_pausable. pause_sandbox must be a tool error naming the refusal,
// not "already_paused", and the sandbox stays running.
func TestPauseSandboxSpotRefused(t *testing.T) {
	cs, fake := connect(t, false)
	// The fake, like the gateway, knows a spot sandbox by anona.capacity=spot.
	out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "metadata": map[string]any{"anona.capacity": "spot"}})
	if res.IsError {
		t.Fatalf("create: %v", res.Content)
	}
	id := out["sandbox_id"].(string)
	out, res = call(t, cs, "pause_sandbox", map[string]any{"sandbox_id": id})
	if !res.IsError {
		t.Fatalf("pause of a spot sandbox succeeded: %v", out)
	}
	if txt := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, "spot_not_pausable") || !strings.Contains(txt, "spot sandbox") {
		t.Fatalf("pause error %q, want the spot refusal", txt)
	}
	if sb, _ := fake.Sandbox(id); sb.State != "running" {
		t.Fatalf("state %q after a refused pause", sb.State)
	}

	// A real second pause of an on-demand sandbox is still already_paused.
	out, _ = call(t, cs, "create_sandbox", map[string]any{"template": "base"})
	id = out["sandbox_id"].(string)
	for i, want := range []string{"paused", "already_paused"} {
		out, res = call(t, cs, "pause_sandbox", map[string]any{"sandbox_id": id})
		if res.IsError || out["status"] != want {
			t.Fatalf("pause %d: %v %v, want %s", i, out, res.Content, want)
		}
	}
}

// create_sandbox takes tailscale and sends it; get_sandbox reports the status.
func TestCreateSandboxTailscale(t *testing.T) {
	cs, fake := connect(t, false)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name == "create_sandbox" {
			if b, _ := json.Marshal(tl.InputSchema); !strings.Contains(string(b), `"tailscale"`) {
				t.Errorf("create_sandbox schema lacks tailscale: %s", b)
			}
		}
	}
	out, r := call(t, cs, "create_sandbox", map[string]any{"template": "base", "tailscale": true})
	if r.IsError {
		t.Fatalf("create: %v", r.Content)
	}
	sent := false
	for _, rq := range fake.Requests() {
		if rq.Method == "POST" && rq.Path == "/v2/sandboxes" && strings.Contains(rq.Body, `"tailscale":true`) {
			sent = true
		}
	}
	if !sent {
		t.Error("create body lacks tailscale:true")
	}
	info, r := call(t, cs, "get_sandbox", map[string]any{"sandbox_id": out["sandbox_id"]})
	ts, _ := info["tailscale"].(map[string]any)
	if r.IsError || ts["state"] != "joined" || ts["ip"] == "" {
		t.Fatalf("get_sandbox tailscale: %v %v", info, r.Content)
	}
}

// list_sandboxes pages: next_cursor from one page is the cursor of the next,
// the last page has none, name and size are reported, and a limit over the
// gateway's 100 is refused.
func TestListSandboxesPaging(t *testing.T) {
	cs, _ := connect(t, false)
	want := map[string]bool{}
	for i := 0; i < 3; i++ {
		out, res := call(t, cs, "create_sandbox", map[string]any{"template": "base",
			"metadata": map[string]any{"name": "box" + string(rune('a'+i))}})
		if res.IsError {
			t.Fatalf("create: %v", res.Content)
		}
		want[out["sandbox_id"].(string)] = true
	}
	got := map[string]bool{}
	cursor, pages := "", 0
	for {
		args := map[string]any{"limit": 2}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out, res := call(t, cs, "list_sandboxes", args)
		if res.IsError {
			t.Fatalf("list page %d: %v", pages, res.Content)
		}
		pages++
		for _, s := range out["sandboxes"].([]any) {
			sb := s.(map[string]any)
			got[sb["sandbox_id"].(string)] = true
			if n, _ := sb["name"].(string); !strings.HasPrefix(n, "box") {
				t.Errorf("name missing: %v", sb)
			}
		}
		next, _ := out["next_cursor"].(string)
		if (next != "") != (out["more"] == true) {
			t.Fatalf("more %v with next_cursor %q", out["more"], next)
		}
		if next == "" {
			break
		}
		cursor = next
		if pages > 5 {
			t.Fatal("paging does not end")
		}
	}
	if pages != 2 || len(got) != 3 {
		t.Fatalf("pages %d, got %v, want 2 pages and all of %v", pages, got, want)
	}
	if _, res := call(t, cs, "list_sandboxes", map[string]any{"limit": 101}); !res.IsError {
		t.Fatal("limit 101 accepted")
	}
}

// internet: true on a snapshot create would be ignored by the server, so the
// tool refuses it before any request; false is still sent.
func TestCreateFromSnapshotRefusesInternetTrue(t *testing.T) {
	cs, fake := connect(t, false)
	n := len(fake.Requests())
	_, res := call(t, cs, "create_sandbox", map[string]any{"template": "snap_0123456789abcdef01234567", "internet": true})
	if !res.IsError || !strings.Contains(errText(res), "no effect when creating from a snapshot") {
		t.Fatalf("internet true on a snapshot: %v", res.Content)
	}
	if len(fake.Requests()) != n {
		t.Fatal("a refused create sent a request")
	}
	if _, res := call(t, cs, "create_sandbox", map[string]any{"template": "base", "internet": true}); res.IsError {
		t.Fatalf("internet true on a template refused: %v", res.Content)
	}
}

// A zero timeout used to be left out of the request, so the server's default
// applied; it is refused.
func TestResumeRefusesZeroTimeout(t *testing.T) {
	cs, srv := connect(t, false)
	id := srv.AddSandbox("base")
	before := len(srv.Requests())
	_, res := call(t, cs, "resume_sandbox", map[string]any{"sandbox_id": id, "timeout_seconds": 0})
	if !res.IsError || !strings.Contains(errText(res), "timeout_seconds must be positive") {
		t.Fatalf("result: %+v", res)
	}
	if n := len(srv.Requests()) - before; n != 0 {
		t.Errorf("sent %d requests", n)
	}
}
