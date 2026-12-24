package cli_test

import (
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

func TestUsageCommand(t *testing.T) {
	e := newEnv(t)
	r := e.must("usage")
	for _, want := range []string{"Acme, plan Plan A, period 2026-10 UTC (current, as of 2026-10-20 10:30 UTC)", "vcpu_hours", "48.250",
		"Total   $1.3510 (rated $1.3440 + not yet rated $0.0070)", "Projected for the month $3.50", "Top sandboxes (1 of 1)", "sbx-0"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	lines := jsonLines(t, e.must("usage", "--period", "2026-09", "--json").stdout)
	if len(lines) != 1 || lines[0]["period"].(map[string]any)["key"] != "2026-09" || lines[0]["daily"] == nil {
		t.Fatalf("usage --json: %v", lines)
	}
	reqs := e.srv.Requests()
	if last := reqs[len(reqs)-1]; last.Path != "/v1/usage" || last.Query.Get("period") != "2026-09" || last.Header.Get("X-API-Key") != testKey {
		t.Fatalf("request %+v", last)
	}
	if b := e.must("usage", "--billing", "--json"); !strings.Contains(b.stdout, `"provider":"manual"`) || !strings.Contains(b.stdout, `"unit_price_usd":0.012`) {
		t.Fatalf("usage --billing --json: %s", b.stdout)
	}
	// Text mode is readable text, not a JSON dump.
	b := e.must("usage", "--billing")
	for _, want := range []string{"Acme, plan Pay as you go, invoices: manual", "2026-10-01 to 2026-11-01 UTC: spent", "SINCE (UTC)", "PERIOD (UTC)", "UPDATED (UTC)", "Monthly credit  $5.00",
		"Spend cap       $50.00 (then pause)", "20 sandboxes at once; per sandbox 8 vCPU, 16384 MiB memory, 80 GiB disk",
		"Rates:", "vcpu_hours", "$0.012000", "$0.0730", "Invoices:", "2026-09", "draft", "$7.50", "$5.00", "$2.50"} {
		if !strings.Contains(b.stdout, want) {
			t.Errorf("usage --billing misses %q:\n%s", want, b.stdout)
		}
	}
	if strings.Contains(b.stdout, "{") {
		t.Errorf("usage --billing printed JSON:\n%s", b.stdout)
	}
	// The legacy billing model is not shown: "(active_cpu billing)"
	// contradicted the allocated rates.
	if strings.Contains(b.stdout, "billing)") {
		t.Errorf("usage --billing prints the billing model:\n%s", b.stdout)
	}
	if r := e.run("usage", "--period", "last-week"); r.code != 2 || !strings.Contains(r.stderr, "--period must be current or YYYY-MM") {
		t.Fatalf("bad period: %d %s", r.code, r.stderr)
	}
	e.extra["ANONA_COMPUTE_API_KEY"] = "e2b_ffff"
	if r := e.run("usage"); r.code != 3 {
		t.Fatalf("wrong key: exit %d %s", r.code, r.stderr)
	}
}

// In the first 3 UTC days of a month the text output holds the projection,
// judged at the report's asOf; --json keeps the API's value.
func TestUsageProjectionHold(t *testing.T) {
	e := newEnv(t)
	const held = "Projected for the month  available after the first 3 days of the month\n"
	const shown = "Projected for the month $3.50\n"
	for asOf, want := range map[string]string{
		"2027-01-01T00:30:00Z": held,
		"2027-01-03T23:59:59Z": held,
		"2027-01-04T00:00:00Z": shown,
		"2027-01-31T23:59:00Z": shown,
		"2027-02-02T08:00:00Z": held,
	} {
		e.srv.Configure(func(s *fakee2b.Server) { s.CurrentPeriod, s.UsageAsOf = asOf[:7], asOf })
		out := e.must("usage").stdout
		if !strings.Contains(out, want) || strings.Count(out, "Projected for the month") != 1 {
			t.Errorf("asOf %s: want %q in:\n%s", asOf, want, out)
		}
		if !strings.Contains(out, "period "+asOf[:7]+" UTC (current, as of ") {
			t.Errorf("asOf %s: the period is not marked UTC:\n%s", asOf, out)
		}
		doc := jsonLines(t, e.must("usage", "--json").stdout)[0]
		if got := doc["totals"].(map[string]any)["projected_usd"]; got != 3.5 {
			t.Errorf("asOf %s: --json projected_usd = %v, want 3.5", asOf, got)
		}
	}
}

// A month on the allocated rate card shows the month against the plan.
func TestUsageIncluded(t *testing.T) {
	e := newEnv(t)
	r := e.must("usage", "--period", "2026-12")
	for _, want := range []string{"Against the plan this month:", "vCPU        2000.00 of 1800 vCPU-hours, 200.00 over ($8.0000)",
		"Egress      80.00 of 100 GB", "Storage     1000.00 GiB-hours, not included ($0.0685)",
		"Over the included usage: $12.0685, billed on the next invoice."} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	if r := e.must("usage"); strings.Contains(r.stdout, "Against the plan") {
		t.Fatalf("a month before the rate card shows the included block:\n%s", r.stdout)
	}
	// On the rate card, totals.creditUsd is what the included usage covered,
	// not a credit the team was given, and it says so.
	if !strings.Contains(r.stdout, "Covered by included usage  $80.0000") || strings.Contains(r.stdout, "Credit  ") {
		t.Fatalf("the included usage is labelled as credit:\n%s", r.stdout)
	}
}

// A plan that stops at its included usage (Free, Starter) says what stopping
// does, in full: creates and resumes refused, running sandboxes left running.
func TestUsageIncludedStops(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) { s.UsageAtLimit = "stop" })
	r := e.must("usage", "--period", "2026-12")
	if want := "Used up: new sandboxes and resumes are refused until the month ends; running ones keep running."; !strings.Contains(r.stdout, want) {
		t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
	}
}

// Free's included usage is once per team, in total (decided 2026-11-21), and
// GET /v1/usage carries only the month: the month's use is shown without "of
// 100", nothing says "until the month ends", and credit is not counted as
// more hours, since it does not extend Free.
func TestUsageFreeIsOncePerTeam(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CurrentPeriod, s.UsageAtLimit, s.UsagePlanID = "2026-12", "stop", "free"
		s.Credit = map[string]any{"enforced": false, "granted_usd": 10, "remaining_usd": 10, "vcpu_hours": 166.6, "vcpu_hour_usd": 0.06}
	})
	r := e.must("usage")
	for _, want := range []string{
		"On Free this month:", "vCPU        2000.00 vCPU-hours\n", "Egress      80.00 GB\n",
		"Credit      $10.00, carried over to a paid plan; it does not extend Free",
		"Free includes 1800 vCPU-hours (memory counts with them) and 100 GB of egress in total, once per person, not each month",
		"refused until you choose a paid plan; running ones keep running and your data is kept.",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	for _, bad := range []string{"month ends", "left this month", "of 1800", "Against the plan this month"} {
		if strings.Contains(r.stdout, bad) {
			t.Fatalf("usage on Free says %q:\n%s", bad, r.stdout)
		}
	}
}

// Free's one-time credit (decided 2026-11-24): what is used and left of it in
// dollars and hours, by meter, and no monthly block; a closed month does not
// show a balance that is now's.
func TestUsageFreeCredit(t *testing.T) {
	e := newEnv(t)
	credit := map[string]any{"creditUsd": 15, "spentUsd": 7.2685, "remainingUsd": 7.7315, "exhausted": false,
		"vcpuUsd": 4, "memoryUsd": 2, "storageUsd": 0.0685, "egressUsd": 1.2, "hourUsd": 0.06, "hoursLeft": 128.8}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CurrentPeriod, s.UsagePlanID, s.UsageFreeCredit = "2026-12", "free", credit
	})
	r := e.must("usage")
	for _, want := range []string{
		"Free credit, once per person:",
		"$7.27 of $15.00 used, $7.73 left, about 128 hours of a Small sandbox (1 vCPU, 2 GiB)",
		"vCPU $4.00, memory $2.00, storage $0.07, egress $1.20, in this and your other workspaces",
		"It never expires. When it is used up, new sandboxes and resumes are refused until you choose a paid plan; running ones keep running.",
		"Charged to the free credit  $1.3510", "Due     $0.0000",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	for _, bad := range []string{"On Free this month", "month ends", "vCPU-hours (memory counts", "data is kept"} {
		if strings.Contains(r.stdout, bad) {
			t.Fatalf("usage on Free's credit says %q:\n%s", bad, r.stdout)
		}
	}
	if b := e.must("usage", "--billing"); !strings.Contains(b.stdout, "Free credit     $7.27 of $15.00 used, $7.73 left") {
		t.Fatalf("usage --billing:\n%s", b.stdout)
	}
	if r := e.must("usage", "--period", "2026-11"); strings.Contains(r.stdout, "once per person") {
		t.Fatalf("a closed month shows the balance:\n%s", r.stdout)
	}
	e.srv.Configure(func(s *fakee2b.Server) {
		credit["spentUsd"], credit["remainingUsd"], credit["hoursLeft"], credit["exhausted"] = 15.4, 0, 0, true
	})
	if r := e.must("usage"); !strings.Contains(r.stdout, "$15.40 of $15.00 used, $0.00 left\n") ||
		!strings.Contains(r.stdout, "Used up: new sandboxes and resumes are refused until you choose a paid plan; running ones keep running.") {
		t.Fatalf("used up:\n%s", r.stdout)
	}
}

// Credit codes and sign-up credit have ended: a plan with no monthly credit
// prints no "Monthly credit $0.00" line.
func TestBillingOmitsZeroCredit(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) { s.BillingMonthlyCreditUSD = new(float64) })
	b := e.must("usage", "--billing")
	if strings.Contains(b.stdout, "Monthly credit") {
		t.Fatalf("a plan with no credit prints a credit line:\n%s", b.stdout)
	}
	if !strings.Contains(b.stdout, "20 sandboxes at once") {
		t.Fatalf("usage --billing:\n%s", b.stdout)
	}
}

// TestUsageTopPages: --top N used to stop at the gateway's 50 rows ("Top sandboxes (50 of 1100)" for --top 5000).
// It now asks for up to 1000 a page and follows next_cursor until it has N rows or the period runs out.
func TestUsageTopPages(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) { s.UsageSandboxes = 1100 })

	lines := jsonLines(t, e.must("usage", "--json", "--top", "5000").stdout)
	if len(lines) != 1 {
		t.Fatalf("usage --json --top 5000: %d lines", len(lines))
	}
	doc := lines[0]
	rows, _ := doc["sandboxes"].([]any)
	if len(rows) != 1100 || doc["sandbox_count"] != float64(1100) || doc["next_cursor"] != nil {
		t.Fatalf("usage --json --top 5000: %d rows, count %v, next %v", len(rows), doc["sandbox_count"], doc["next_cursor"])
	}
	if last := rows[1099].(map[string]any); last["sandbox_id"] != "sbx-1099" {
		t.Fatalf("last row %v", last)
	}
	var limits []string
	for _, r := range e.srv.Requests() {
		if r.Path == "/v1/usage" {
			limits = append(limits, r.Query.Get("limit")+"@"+r.Query.Get("cursor"))
		}
	}
	if strings.Join(limits, " ") != "1000@ 1000@1000" {
		t.Fatalf("pages requested: %v", limits)
	}

	// Fewer than remain: exactly N rows, and the cursor to carry on from.
	doc = jsonLines(t, e.must("usage", "--json", "--top", "1200", "--period", "2026-09").stdout)[0]
	if rows, _ := doc["sandboxes"].([]any); len(rows) != 1100 {
		t.Fatalf("--top 1200: %d rows", len(rows))
	}
	doc = jsonLines(t, e.must("usage", "--json", "--top", "1050").stdout)[0]
	if rows, _ := doc["sandboxes"].([]any); len(rows) != 1050 || doc["next_cursor"] != "1050" {
		t.Fatalf("--top 1050: %d rows, next %v", len(rows), doc["next_cursor"])
	}
	// Without --top, --json is the gateway's default page, as before.
	doc = jsonLines(t, e.must("usage", "--json").stdout)[0]
	if rows, _ := doc["sandboxes"].([]any); len(rows) != 50 || doc["next_cursor"] != "50" {
		t.Fatalf("default page: %d rows, next %v", len(rows), doc["next_cursor"])
	}

	r := e.must("usage", "--top", "1500")
	if !strings.Contains(r.stdout, "Top sandboxes (1100 of 1100)") || !strings.Contains(r.stdout, "sbx-1099") {
		t.Fatalf("usage --top 1500:\n%.400s", r.stdout)
	}

	// One sandbox's row, wherever it ranks.
	r = e.must("usage", "--sandbox", "sbx-1077")
	out := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if !strings.Contains(r.stdout, "Sandbox sbx-1077:") || strings.Join(strings.Fields(out[len(out)-1])[:3], " ") != "sbx-1077 base killed" {
		t.Fatalf("usage --sandbox:\n%s", r.stdout)
	}
	if reqs := e.srv.Requests(); reqs[len(reqs)-1].Query.Get("sandboxId") != "sbx-1077" {
		t.Fatalf("request %+v", reqs[len(reqs)-1])
	}
	if r := e.must("usage", "--sandbox", "sbx-nope"); !strings.Contains(r.stdout, "Sandbox sbx-nope has no usage in 2026-10 UTC.") {
		t.Fatalf("unknown sandbox:\n%s", r.stdout)
	}
	if r := e.run("usage", "--sandbox", "x", "--top", "3"); r.code != 2 {
		t.Fatalf("--sandbox with --top: exit %d %s", r.code, r.stderr)
	}
}

// The credit balance shows as vCPU-hours on top of the included ones, at the
// gateway's conversion, against the current month only; nothing at all for a
// spent or negative balance, or when the gateway has no /v1/credit.
func TestUsageCreditAsVCPUHours(t *testing.T) {
	e := newEnv(t)
	credit := func(remaining, hours float64) map[string]any {
		return map[string]any{"enforced": false, "granted_usd": 10, "remaining_usd": remaining, "vcpu_hours": hours, "vcpu_hour_usd": 0.06}
	}
	e.srv.Configure(func(s *fakee2b.Server) {
		s.CurrentPeriod, s.UsageAtLimit, s.Credit = "2026-12", "stop", credit(10, 166.6)
	})
	r := e.must("usage")
	for _, want := range []string{
		"Credit      about 166 vCPU-hours ($10.00 at $0.06 per vCPU-hour with its memory); about 166 vCPU-hours left this month",
		"Included usage used up: credit is paying.",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	// A closed month is not set against today's balance.
	if r := e.must("usage", "--period", "2027-01"); strings.Contains(r.stdout, "Credit  ") {
		t.Fatalf("a month that is not current shows the credit:\n%s", r.stdout)
	}
	for _, c := range []map[string]any{credit(0, 0), credit(-0.03, 0), nil} {
		e.srv.Configure(func(s *fakee2b.Server) { s.Credit = c })
		r := e.must("usage")
		if strings.Contains(r.stdout, "Credit  ") || !strings.Contains(r.stdout, "Used up: new sandboxes and resumes are refused") {
			t.Fatalf("credit %v: want no credit line and the plain stop:\n%s", c, r.stdout)
		}
	}
}
