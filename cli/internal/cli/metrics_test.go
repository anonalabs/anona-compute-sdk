package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

func metricAt(ts time.Time, cpu float64) fakee2b.Metric {
	return fakee2b.Metric{
		Timestamp: ts, TimestampUnix: ts.Unix(), CPUCount: 2, CPUUsedPct: cpu,
		MemUsed: 300 << 20, MemTotal: 1024 << 20, MemCache: 50 << 20,
		DiskUsed: 2048 << 20, DiskTotal: 10240 << 20,
	}
}

func TestMetrics(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	now := time.Now()
	e.srv.AddMetric(id, metricAt(now.Add(-2*time.Hour), 5))
	e.srv.AddMetric(id, metricAt(now.Add(-5*time.Minute), 12.5))
	e.srv.AddMetric(id, metricAt(now.Add(-time.Minute), 40))

	r := e.must("metrics", id)
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "TIME") {
		t.Fatalf("table: %q", r.stdout)
	}
	if !strings.Contains(lines[1], "5.0% of 2") || !strings.Contains(lines[3], "40.0% of 2") ||
		!strings.Contains(lines[3], "300 MiB / 1024 MiB (cache 50 MiB)") || !strings.Contains(lines[3], "2048 MiB / 10240 MiB") {
		t.Fatalf("rows: %q", r.stdout)
	}

	r = e.must("metrics", id, "--since", "1h")
	if n := len(strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")); n != 3 {
		t.Fatalf("--since 1h gave %d lines: %q", n, r.stdout)
	}
	q := e.srv.Requests()[len(e.srv.Requests())-1]
	if q.Path != "/sandboxes/"+id+"/metrics" || q.Query.Get("start") == "" || q.Query.Get("end") != "" {
		t.Fatalf("request %s %v", q.Path, q.Query)
	}

	// Same command under the sandbox group, and --end as RFC 3339.
	end := now.Add(-3 * time.Minute).UTC().Format(time.RFC3339)
	r = e.must("sandbox", "metrics", id, "--end", end)
	if n := len(strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")); n != 3 {
		t.Fatalf("--end gave %d lines: %q", n, r.stdout)
	}

	r = e.must("metrics", id, "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got) != 3 {
		t.Fatalf("json: %v %q", err, r.stdout)
	}
	if got[2]["cpu_used_pct"] != 40.0 || got[2]["mem_total"] != float64(1024<<20) {
		t.Fatalf("json sample: %v", got[2])
	}
}

func TestMetricsErrors(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	if r := e.run("metrics", id); r.code != 0 || !strings.Contains(r.stderr, "No metrics.") || r.stdout != "" {
		t.Fatalf("empty: code %d out %q err %q", r.code, r.stdout, r.stderr)
	}
	if r := e.run("metrics", id, "--json"); r.code != 0 || strings.TrimSpace(r.stdout) != "[]" {
		t.Fatalf("empty json: %q", r.stdout)
	}
	for _, args := range [][]string{
		{"metrics", id, "--since", "soon"},
		{"metrics", id, "--since", "1h", "--start", "1700000000"},
		{"metrics", id, "--start", "yesterday"},
		{"metrics", id, "--start", "1700000100", "--end", "1700000000"},
		{"metrics"},
	} {
		if r := e.run(args...); r.code != 2 {
			t.Fatalf("%v: exit %d, want 2 (%q)", args, r.code, r.stderr)
		}
	}
	if r := e.run("metrics", "sbx_nope"); r.code != 4 || !strings.Contains(r.stderr, "exist") {
		t.Fatalf("missing sandbox: code %d err %q", r.code, r.stderr)
	}
}
