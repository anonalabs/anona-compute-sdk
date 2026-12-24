package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// Sizes and paths the gateway would refuse are refused before any request.
func TestTemplateBuildValidatesFirst(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM ubuntu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{dir, "--cpu", "0"}, "--cpu must be 1 to 8"},
		{[]string{dir, "--cpu", "9"}, "--cpu must be 1 to 8"},
		{[]string{dir, "--memory", "99999"}, "--memory must be 128 to 16384 MiB"},
		{[]string{dir, "--memory", "64"}, "--memory must be 128 to 16384 MiB"},
		{[]string{dir, "--disk", "512"}, "--disk must be 1024 to 81920 MiB, not 512"},
		{[]string{dir, "--disk", "81921"}, "--disk must be 1024 to 81920 MiB, not 81921"},
		{[]string{"/missing/dir"}, "context directory not found: /missing/dir"},
		{[]string{empty}, "no Dockerfile in " + empty},
		{[]string{dir, "-f", filepath.Join(dir, "Nope")}, "Dockerfile not found: " + filepath.Join(dir, "Nope")},
		{[]string{filepath.Join(dir, "Dockerfile")}, "is not a directory"},
		{[]string{dir, empty}, "one context directory, not 2 arguments"},
	}
	for _, c := range cases {
		r := e.run(append([]string{"template", "build"}, c.args...)...)
		if r.code != 2 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: exit %d stderr %q, want %q", c.args, r.code, r.stderr, c.want)
		}
	}
	if reqs := e.srv.Requests(); len(reqs) != 0 {
		t.Fatalf("validation made %d requests, first %s %s", len(reqs), reqs[0].Method, reqs[0].Path)
	}

	// --wait=false: labelled lines.
	r := e.must("template", "build", dir, "--name", "mine", "--cpu", "2", "--memory", "1024", "--wait=false")
	if r.stdout != "Template ID: tpl-mine\nBuild ID: bld-1\n" {
		t.Fatalf("--wait=false stdout %q", r.stdout)
	}
}

// --disk sizes the template's writable disk. It is sent as the gateway's
// diskSizeMB and as the E2B minFreeDiskMb that comes to the same disk, so an
// older gateway honours it too; the accepted size is shown.
func TestTemplateBuildDisk(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM ubuntu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.must("template", "build", dir, "--name", "big", "--cpu", "4", "--memory", "8192", "--disk", "20480", "--wait=false")
	if !strings.Contains(r.stderr, "Size: 4 vCPU, 8192 MiB memory, 20480 MiB disk") {
		t.Fatalf("stderr does not show the size: %q", r.stderr)
	}
	var body map[string]any
	for _, req := range e.srv.Requests() {
		if req.Method == "POST" && req.Path == "/v3/templates" {
			if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if body["diskSizeMB"] != float64(20480) || body["minFreeDiskMb"] != float64(20480-512) ||
		body["cpuCount"] != float64(4) || body["memoryMB"] != float64(8192) {
		t.Fatalf("POST /v3/templates body %v", body)
	}

	// No --disk: neither field is sent, and the gateway's default is shown.
	r = e.must("template", "build", dir, "--name", "small", "--wait=false")
	if !strings.Contains(r.stderr, "Size: 2 vCPU, 2048 MiB memory, 1024 MiB disk") {
		t.Fatalf("default size not shown: %q", r.stderr)
	}
	reqs := e.srv.Requests()
	last := reqs[len(reqs)-1]
	for _, req := range reqs {
		if req.Method == "POST" && req.Path == "/v3/templates" {
			last = req
		}
	}
	if strings.Contains(last.Body, "diskSizeMB") || strings.Contains(last.Body, "minFreeDiskMb") {
		t.Fatalf("a build without --disk sent a disk: %s", last.Body)
	}

	// --json carries the size.
	row := jsonLines(t, e.must("template", "build", dir, "--name", "big", "--disk", "4096", "--wait=false", "--json").stdout)[0]
	if row["disk_size_mb"] != float64(4096) || row["template_id"] != "tpl-big" {
		t.Fatalf("--json row %v", row)
	}
}

// `template list` shows each template's current build size in SIZE and the
// team's usage against its plan under the table - a total that also counts
// the build each template keeps for rollback, and says so; a gateway without
// the usage route just leaves the footer out. `template info` states the
// current build as the template's storage, and the rollback copy only in
// words.
func TestTemplateListSizeAndUsage(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) {
		s.Templates = []map[string]any{
			{"templateID": "t-big", "names": []string{"big"}, "buildStatus": "ready", "cpuCount": 2, "memoryMB": 1024, "diskSizeMB": 1024,
				"imageBytes": 2254857830, "storageBytes": 2254857830},
			{"templateID": "t-new", "names": []string{"new"}, "buildStatus": "building", "cpuCount": 2, "memoryMB": 1024, "diskSizeMB": 1024},
		}
		s.TemplateUsage = map[string]any{"templates": 3, "maxTemplates": 10, "storageBytes": 4509715660,
			"maxStorageBytes": 53687091200, "maxImageBytes": 10737418240}
	})
	r := e.must("template", "list")
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if !strings.Contains(lines[0], "SIZE") {
		t.Fatalf("header lacks SIZE:\n%s", r.stdout)
	}
	if !strings.Contains(lines[1], "2.1 GiB") || !strings.Contains(lines[2], " - ") {
		t.Errorf("SIZE cells:\n%s", r.stdout)
	}
	if last := lines[len(lines)-1]; last != "3 of 10 templates · 4.2 of 50 GiB, including builds kept for rollback" {
		t.Errorf("footer %q", last)
	}
	rows := jsonList(t, e.must("template", "list", "--json").stdout)
	if rows[0]["storage_bytes"] != float64(2254857830) || rows[0]["image_bytes"] != float64(2254857830) || rows[1]["storage_bytes"] != nil {
		t.Errorf("--json rows %v", rows)
	}
	info := e.must("template", "info", "big").stdout
	if !strings.Contains(info, "Storage      2.1 GiB (current build; your team's storage total also counts the previous build, kept for rollback, and each extra sandbox size the template has been started at)") ||
		strings.Contains(info, "4.2 GiB") {
		t.Errorf("template info:\n%s", info)
	}

	// No storage limit on the plan: usage alone.
	e.srv.Configure(func(s *fakee2b.Server) { s.TemplateUsage["maxStorageBytes"] = nil })
	if r := e.must("template", "list"); !strings.HasSuffix(r.stdout, "3 of 10 templates · 4.2 GiB, including builds kept for rollback\n") {
		t.Errorf("unlimited storage footer:\n%s", r.stdout)
	}
	// An older gateway: no footer, no error.
	e.srv.Configure(func(s *fakee2b.Server) { s.TemplateUsage = nil })
	if r := e.must("template", "list"); strings.Contains(r.stdout, "templates ·") || r.stderr != "" {
		t.Errorf("without the usage route: stdout %q stderr %q", r.stdout, r.stderr)
	}
}

func TestTemplateListAll(t *testing.T) {
	e := newEnv(t)
	// A fresh account: no custom templates, but the hint names --all.
	r := e.must("template", "list")
	if !strings.Contains(r.stderr, "template list --all") {
		t.Fatalf("empty list hint: %q", r.stderr)
	}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.Templates = []map[string]any{
			{"templateID": "t-ready", "names": []string{"mine"}, "buildStatus": "ready", "cpuCount": 2, "memoryMB": 1024},
			{"templateID": "t-building", "names": []string{"wip"}, "buildStatus": "building", "phase": "pushing", "cpuCount": 4, "memoryMB": 4096},
		}
	})
	r = e.must("template", "list", "--all")
	for _, want := range []string{"SOURCE", "STATUS", "base", "agent-desktop", "built-in", "custom", "mine", "wip", "building (pushing)"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("--all output lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Count(r.stdout, "mine") != 1 {
		t.Errorf("custom template listed twice:\n%s", r.stdout)
	}
	rows := jsonList(t, e.must("template", "list", "--all", "--json").stdout)
	sources := map[string]string{}
	for _, row := range rows {
		sources[row["name"].(string)] = row["source"].(string) + "/" + row["status"].(string)
	}
	if sources["base"] != "built-in/ready" || sources["mine"] != "custom/ready" || sources["wip"] != "custom/building (pushing)" || len(rows) != 9 {
		t.Fatalf("rows %v", sources)
	}

	// Engine asleep: listed, but marked unverified.
	e.srv.Configure(func(s *fakee2b.Server) { s.CatalogEngine = "paused" })
	r = e.must("template", "list", "--all")
	if !strings.Contains(r.stdout, "unverified") || !strings.Contains(r.stderr, "not yet confirmed") {
		t.Fatalf("asleep: stdout %q stderr %q", r.stdout, r.stderr)
	}
	// An older gateway without the catalog: custom templates, and a note.
	e.srv.Configure(func(s *fakee2b.Server) { s.NoCatalog = true })
	r = e.must("template", "list", "--all")
	if !strings.Contains(r.stdout, "mine") || strings.Contains(r.stdout, "built-in") || !strings.Contains(r.stderr, "no template catalog") {
		t.Fatalf("no catalog: stdout %q stderr %q", r.stdout, r.stderr)
	}
}

// template info used to print a built-in template at GET /templates/{id}'s
// numbers, which for every platform template were a new build's defaults
// (2 vCPU / 2048 MiB): base and desktop both said 2048 MiB while template
// list --all, and the sandboxes they start, said 1024 and 4096. It also said
// "the CPU, memory and disk above are minimums" under a minimum of small (1
// vCPU) for a template it had just printed at 2 vCPU. A built-in now takes
// its size from the catalog, as list --all does, and says its minimum is set
// for it. The text no longer prints a built-in's image figures at all (they
// are not a minimum and not what a sandbox gets); --json keeps them under
// their old keys. A custom template is unchanged.
func TestTemplateInfoBuiltInSizeComesFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	small := map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}
	medium := map[string]any{"name": "medium", "cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 20480}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CatalogFields = map[string]map[string]any{
			"base": {"cpuCount": 2, "memoryMB": 1024, "diskSizeMB": 1024, "minimumSize": "small",
				"sizes": []any{small, medium}, "defaultSize": "small"},
			"desktop": {"cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 4096, "minimumSize": "medium",
				"sizes": []any{medium}, "defaultSize": "medium"},
		}
		s.Templates = []map[string]any{{"templateID": "t-mine", "names": []string{"mine"}, "buildStatus": "ready",
			"cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 1024, "minimumSize": "medium"}}
	})

	list := map[string]map[string]any{}
	for _, row := range jsonList(t, e.must("template", "list", "--all", "--json").stdout) {
		list[row["name"].(string)] = row
	}
	for _, c := range []struct {
		name, mem, disk, minimum string
	}{
		{"base", "1024 MiB", "1024 MiB", "small (1 vCPU, 2 GiB, 10 GiB disk), set for this built-in template"},
		{"desktop", "4096 MiB", "4096 MiB", "medium (2 vCPU, 4 GiB, 20 GiB disk), set for this built-in template"},
	} {
		out := e.must("template", "info", c.name).stdout
		if !strings.Contains(out, "Minimum size  "+c.minimum+"\n") {
			t.Errorf("template info %s lacks the minimum size %q:\n%s", c.name, c.minimum, out)
		}
		if strings.Contains(out, " MiB") || strings.Contains(out, "Minimum   ") || strings.Contains(out, "Built with") {
			t.Errorf("template info %s still prints the image figures or the custom-template wording:\n%s", c.name, out)
		}
		got := jsonLines(t, e.must("template", "info", c.name, "--json").stdout)[0]["template"].(map[string]any)
		if got["cpu_count"] != list[c.name]["cpu_count"] || got["memory_mb"] != list[c.name]["memory_mb"] ||
			got["disk_size_mb"] != float64(map[string]int{"base": 1024, "desktop": 4096}[c.name]) {
			t.Errorf("template info %s --json %v disagrees with template list --all %v", c.name, got, list[c.name])
		}
	}

	// A custom template: its own build's numbers are its minimums, as before.
	out := e.must("template", "info", "mine").stdout
	if !strings.Contains(squash(out), "Minimum 2 vCPU, 2048 MiB memory, 1024 MiB disk\n") || strings.Contains(out, "set for this built-in") {
		t.Errorf("custom template info:\n%s", out)
	}
}

// template info used to say "without --size it runs at the CPU, memory and
// disk above" under base's 2 vCPU / 1024 MiB, while a sandbox from base
// starts at small (1 vCPU, 2 GiB). The start size is now printed only when
// the gateway states it (startSize); without it nothing is promised.
func TestTemplateInfoStartSize(t *testing.T) {
	e := newEnv(t)
	small := map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CatalogFields = map[string]map[string]any{
			"base": {"cpuCount": 2, "memoryMB": 1024, "diskSizeMB": 1024, "minimumSize": "small", "sizes": []any{small}, "defaultSize": "small"},
		}
		s.PlatformTemplateFields = map[string]map[string]any{"base": {"startSize": small}}
		s.Templates = []map[string]any{
			{"templateID": "t-own", "names": []string{"own"}, "buildStatus": "ready", "cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 4096,
				"startSize": map[string]any{"cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 4096}},
			{"templateID": "t-old", "names": []string{"old"}, "buildStatus": "ready", "cpuCount": 2, "memoryMB": 2048, "diskSizeMB": 1024},
		}
	})
	out := e.must("template", "info", "base").stdout
	for _, want := range []string{
		"Starts at     small (1 vCPU, 2 GiB, 10 GiB disk) without --size, on your plan\n",
		"Minimum size  small (1 vCPU, 2 GiB, 10 GiB disk), set for this built-in template\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("template info base lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "runs at the CPU") || strings.Contains(out, "1024 MiB") {
		t.Errorf("template info base still promises the template's figures:\n%s", out)
	}
	tpl := jsonLines(t, e.must("template", "info", "base", "--json").stdout)[0]["template"].(map[string]any)
	ss, _ := tpl["start_size"].(map[string]any)
	if ss == nil || ss["name"] != "small" || ss["cpu_count"] != float64(1) || ss["memory_mb"] != float64(2048) || ss["disk_size_mb"] != float64(10240) ||
		tpl["cpu_count"] != float64(2) || tpl["memory_mb"] != float64(1024) {
		t.Errorf("template info base --json: %v", tpl)
	}

	// A plan that starts a template at its own size: no name, the figures.
	if out := e.must("template", "info", "own").stdout; !strings.Contains(squash(out), "Starts at 2 vCPU, 2 GiB, 4 GiB disk without --size, on your plan\n") {
		t.Errorf("template info own:\n%s", out)
	}

	// An older gateway (or a template with no ready build): the minimum, and
	// no promise about what a sandbox gets.
	out = e.must("template", "info", "old").stdout
	if !strings.Contains(squash(out), "Minimum 2 vCPU, 2048 MiB memory, 1024 MiB disk\n") ||
		!strings.Contains(squash(out), "Starts at not stated by this server; it depends on your plan (see https://compute.anonalabs.com/docs/concepts/sizes)\n") {
		t.Errorf("template info old:\n%s", out)
	}
	if tpl := jsonLines(t, e.must("template", "info", "old", "--json").stdout)[0]["template"].(map[string]any); tpl["start_size"] != nil {
		t.Errorf("template info old --json invents a start size: %v", tpl)
	}

	// template list: STARTS AT is the size's name, the figures when it has
	// none, "-" when the gateway does not say.
	r := e.must("template", "list")
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if !strings.Contains(lines[0], "MIN CPU") || !strings.Contains(lines[0], "STARTS AT") {
		t.Fatalf("template list header:\n%s", r.stdout)
	}
	if !strings.Contains(lines[1], "4096 MiB  2 vCPU, 2 GiB ") || !strings.Contains(lines[2], "1024 MiB  -  ") {
		t.Errorf("template list STARTS AT cells:\n%s", r.stdout)
	}
	rows := jsonList(t, e.must("template", "list", "--json").stdout)
	if ss, _ := rows[0]["start_size"].(map[string]any); ss == nil || ss["name"] != nil || ss["cpu_count"] != float64(2) || rows[1]["start_size"] != nil {
		t.Errorf("template list --json: %v", rows)
	}
}

// The catalog does not carry startSize yet. When it does, a built-in's start
// size shows in template list --all and template info with no CLI change;
// until then it is "-" / absent, never derived from defaultSize.
func TestTemplateCatalogStartSize(t *testing.T) {
	e := newEnv(t)
	small := map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CatalogFields = map[string]map[string]any{
			"base":   {"cpuCount": 2, "memoryMB": 1024, "minimumSize": "small", "sizes": []any{small}, "defaultSize": "small", "startSize": small},
			"python": {"cpuCount": 2, "memoryMB": 1024, "minimumSize": "small", "sizes": []any{small}, "defaultSize": "small"},
		}
		s.Templates = []map[string]any{{"templateID": "t-mine", "names": []string{"mine"}, "buildStatus": "ready", "cpuCount": 4, "memoryMB": 8192}}
	})
	rows := map[string]map[string]any{}
	for _, row := range jsonList(t, e.must("template", "list", "--all", "--json").stdout) {
		rows[row["name"].(string)] = row
	}
	if ss, _ := rows["base"]["start_size"].(map[string]any); ss == nil || ss["name"] != "small" || ss["memory_mb"] != float64(2048) {
		t.Errorf("base row %v", rows["base"])
	}
	if rows["base"]["cpu_count"] != float64(2) || rows["base"]["memory_mb"] != float64(1024) {
		t.Errorf("--json lost a built-in's image figures: %v", rows["base"])
	}
	if rows["python"]["start_size"] != nil {
		t.Errorf("python row derives a start size from defaultSize: %v", rows["python"])
	}
	text := squash(e.must("template", "list", "--all").stdout)
	if !strings.Contains(text, "MIN CPU MIN MEMORY STARTS AT") || !strings.Contains(text, "\nbase built-in ready base - - small ") ||
		!strings.Contains(text, "\npython built-in ready python - - - ") || !strings.Contains(text, "\nmine custom ready t-mine 4 8192 MiB - ") {
		t.Errorf("template list --all STARTS AT:\n%s", text)
	}
	// template info reads it from the catalog when GET /templates/{id} has none.
	if out := e.must("template", "info", "base").stdout; !strings.Contains(squash(out), "Starts at small (1 vCPU, 2 GiB, 10 GiB disk) without --size, on your plan\n") {
		t.Errorf("template info base:\n%s", out)
	}
	if out := e.must("template", "info", "python").stdout; !strings.Contains(out, "not stated by this server") {
		t.Errorf("template info python:\n%s", out)
	}
}

// On a plan with no size a template fits, a create without --size is
// refused, and the gateway sends requiredSize instead of startSize. The CLI
// says what the template needs, never "Starts at": for a built-in from its
// catalog entry, for a custom template from GET /templates/{id} and GET
// /v2/templates.
func TestTemplateRequiredSize(t *testing.T) {
	e := newEnv(t)
	small := map[string]any{"name": "small", "cpuCount": 1, "memoryMB": 2048, "diskSizeMB": 10240}
	medium := map[string]any{"name": "medium", "cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 20480}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CatalogFields = map[string]map[string]any{
			"base":    {"cpuCount": 2, "memoryMB": 1024, "minimumSize": "small", "sizes": []any{small}, "defaultSize": "small", "startSize": small},
			"desktop": {"cpuCount": 2, "memoryMB": 4096, "minimumSize": "medium", "sizes": []any{}, "requiredSize": medium},
		}
		s.Templates = []map[string]any{
			{"templateID": "t-big", "names": []string{"big"}, "buildStatus": "ready", "cpuCount": 6, "memoryMB": 12288, "diskSizeMB": 4096,
				"requiredSize": map[string]any{"cpuCount": 6, "memoryMB": 12288, "diskSizeMB": 4096}},
		}
	})
	// Built-in, from the catalog entry: GET /templates/{id} has neither field.
	out := squash(e.must("template", "info", "desktop").stdout)
	if !strings.Contains(out, "Needs at least medium (2 vCPU, 4 GiB, 20 GiB disk), which isn't on your plan\n") || strings.Contains(out, "Starts at") {
		t.Errorf("template info desktop:\n%s", out)
	}
	tpl := jsonLines(t, e.must("template", "info", "desktop", "--json").stdout)[0]["template"].(map[string]any)
	if rs, _ := tpl["required_size"].(map[string]any); rs == nil || rs["name"] != "medium" || rs["memory_mb"] != float64(4096) || tpl["start_size"] != nil {
		t.Errorf("template info desktop --json: %v", tpl)
	}
	// Custom, from GET /templates/{id}; no name, so the figures alone.
	out = squash(e.must("template", "info", "big").stdout)
	if !strings.Contains(out, "Needs at least 6 vCPU, 12 GiB, 4 GiB disk, which isn't on your plan\n") || strings.Contains(out, "Starts at") {
		t.Errorf("template info big:\n%s", out)
	}
	// The lists.
	if text := squash(e.must("template", "list").stdout); !strings.Contains(text, "\nbig t-big ready 6 12288 MiB 4096 MiB needs 6 vCPU, 12 GiB ") {
		t.Errorf("template list:\n%s", text)
	}
	text := squash(e.must("template", "list", "--all").stdout)
	if !strings.Contains(text, "\ndesktop built-in ready desktop - - needs medium ") || !strings.Contains(text, "\nbase built-in ready base - - small ") ||
		!strings.Contains(text, "\nbig custom ready t-big 6 12288 MiB needs 6 vCPU, 12 GiB ") {
		t.Errorf("template list --all:\n%s", text)
	}
	rows := map[string]map[string]any{}
	for _, row := range jsonList(t, e.must("template", "list", "--all", "--json").stdout) {
		rows[row["name"].(string)] = row
	}
	if rows["desktop"]["required_size"] == nil || rows["desktop"]["start_size"] != nil || rows["base"]["required_size"] != nil ||
		rows["big"]["required_size"] == nil || rows["big"]["start_size"] != nil {
		t.Errorf("template list --all --json: %v", rows)
	}
	if rows := jsonList(t, e.must("template", "list", "--json").stdout); rows[0]["required_size"] == nil || rows[0]["start_size"] != nil {
		t.Errorf("template list --json: %v", rows)
	}
}

// When no size on the plan meets a template's minimum, template info used to
// print "Minimum size large, ..." beside "Sizes none on your plan". It now
// shows the need instead: the server's requiredSize, or the catalog's
// minimum when the server states nothing. A template the server says starts
// at its own figures (a downgraded disk, no catalog size fits) CAN start, so
// it gets "Starts at" and no need. --json's sizes.eligible is [], not null.
func TestTemplateInfoNoSizeFits(t *testing.T) {
	e := newEnv(t)
	medium := map[string]any{"name": "medium", "cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 20480}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CatalogFields = map[string]map[string]any{
			// The gateway omits an empty sizes list (omitempty).
			"desktop": {"cpuCount": 2, "memoryMB": 4096, "minimumSize": "medium", "requiredSize": medium},
			"python":  {"cpuCount": 2, "memoryMB": 1024, "minimumSize": "large"},
			"t-down":  {"minimumSize": "large", "startSize": map[string]any{"cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 30720}},
		}
		s.Templates = []map[string]any{{"templateID": "t-down", "names": []string{"down"}, "buildStatus": "ready",
			"cpuCount": 2, "memoryMB": 4096, "diskSizeMB": 30720}}
	})
	for _, c := range []struct{ name, want, not string }{
		{"desktop", "Needs at least medium (2 vCPU, 4 GiB, 20 GiB disk), which isn't on your plan\n", "Starts at"},
		{"python", "Needs at least large, which isn't on your plan\n", "Starts at"},
		{"down", "Starts at 2 vCPU, 4 GiB, 30 GiB disk without --size, on your plan\n", "Needs at least"},
	} {
		out := squash(e.must("template", "info", c.name).stdout)
		if !strings.Contains(out, c.want) || strings.Contains(out, c.not) || strings.Contains(out, "Minimum size") ||
			!strings.Contains(out, "Sizes none on your plan\n") {
			t.Errorf("template info %s:\n%s", c.name, out)
		}
		sizes := jsonLines(t, e.must("template", "info", c.name, "--json").stdout)[0]["sizes"].(map[string]any)
		if el, ok := sizes["eligible"].([]any); !ok || len(el) != 0 {
			t.Errorf("template info %s --json sizes.eligible = %#v, want []", c.name, sizes["eligible"])
		}
	}
}

// squash collapses runs of spaces, so a test of a tabwriter table does not
// depend on how wide its longest key happens to be.
func squash(s string) string {
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	return s
}
