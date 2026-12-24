package fakee2b

import (
	"cmp"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
)

var fakePeriod = regexp.MustCompile(`^\d{4}-\d{2}$`)

// usage is a fixed GET /v1/usage document shaped like metering's UsageReport.
func (s *Server) usage(w http.ResponseWriter, r *http.Request, _ []byte) {
	period := r.URL.Query().Get("period")
	s.mu.Lock()
	current := s.CurrentPeriod
	s.mu.Unlock()
	if current == "" {
		current = "2026-10"
	}
	switch {
	case period == "" || period == "current":
		period = current
	case !fakePeriod.MatchString(period):
		writeErr(w, r, http.StatusBadRequest, "period must be current or YYYY-MM")
		return
	}
	s.mu.Lock()
	n := max(s.UsageSandboxes, 1)
	nb := s.UsageBuilds
	atLimit := s.UsageAtLimit
	planID := s.UsagePlanID
	s.mu.Unlock()
	if planID == "" {
		planID = "plan_a"
	}
	if atLimit == "" {
		atLimit = "bill"
	}
	all := make([]map[string]any, n)
	for i := range all {
		all[i] = map[string]any{"sandboxId": fmt.Sprintf("sbx-%d", i), "template": "base", "state": "killed", "vcpu": 2,
			"runningHours": 48 - float64(i)/100, "amountUsd": 1.2 - float64(i)/10000, "kind": "sandbox"}
	}
	for i := range nb {
		all = append(all, map[string]any{"sandboxId": fmt.Sprintf("build-0000000%d-0000-0000-0000-000000000000", i), "kind": "template_build",
			"template": "my-image", "state": "build", "vcpu": 4, "runningHours": 0.25, "amountUsd": 0.06})
	}
	total := len(all)
	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		l, err := strconv.Atoi(v)
		if err != nil || l < 1 || l > 1000 {
			writeErr(w, r, http.StatusBadRequest, "limit must be an integer from 1 to 1000")
			return
		}
		limit = l
	}
	off := 0
	if c := q.Get("cursor"); c != "" {
		o, err := strconv.Atoi(c)
		if err != nil || o < 0 {
			writeErr(w, r, http.StatusBadRequest, "cursor is not valid")
			return
		}
		off = o
	}
	page, next := []map[string]any{}, ""
	if id := q.Get("sandboxId"); id != "" {
		for _, sb := range all {
			if sb["sandboxId"] == id {
				page = append(page, sb)
			}
		}
	} else if off < total {
		end := min(off+limit, total)
		page = all[off:end]
		if end < total {
			next = strconv.Itoa(end)
		}
	}
	projected := 3.5
	doc := map[string]any{
		"tenant": map[string]any{"id": "t-1", "slug": "acme", "name": "Acme", "planId": planID, "planName": "Plan A",
			"billingModel": "usage", "status": "active"},
		"period": map[string]any{"key": period, "start": period + "-01T00:00:00Z", "end": "2026-11-01T00:00:00Z",
			"asOf": cmp.Or(s.UsageAsOf, "2026-10-20T10:30:00Z"), "ratedThrough": "2026-10-20T10:00:00Z", "current": period == current},
		"availablePeriods": []string{"2026-10", "2026-09"},
		"meters": []map[string]any{
			{"meter": "vcpu_hours", "unit": "vCPU-hour", "quantity": 48.25, "unitPriceUsd": 0.012, "ratedUsd": 0.576, "pendingUsd": 0.003, "amountUsd": 0.579},
			{"meter": "gib_hours", "unit": "GiB-hour", "quantity": 96.5, "unitPriceUsd": 0.008, "ratedUsd": 0.768, "pendingUsd": 0.004, "amountUsd": 0.772},
		},
		"totals": map[string]any{"ratedUsd": 1.344, "pendingUsd": 0.007, "amountUsd": 1.351, "creditUsd": 0, "dueUsd": 1.351,
			"projectedUsd": projected},
		"daily":        []any{},
		"sandboxes":    page,
		"sandboxCount": n,
		"templates":    []any{},
		"lifecycle":    map[string]any{},
	}
	if next != "" {
		doc["nextCursor"] = next
	}
	if nb > 0 {
		doc["templateBuilds"] = map[string]any{"builds": nb, "runningHours": 0.25 * float64(nb), "allocatedVcpuHours": float64(nb),
			"allocatedGibHours": 2 * float64(nb), "egressGib": 0, "amountUsd": 0.06 * float64(nb)}
	}
	s.mu.Lock()
	freeCredit := s.UsageFreeCredit
	s.mu.Unlock()
	if freeCredit != nil {
		doc["freeCredit"] = freeCredit
		doc["totals"].(map[string]any)["creditUsd"], doc["totals"].(map[string]any)["dueUsd"] = 1.351, 0.0
		writeJSON(w, http.StatusOK, doc)
		return
	}
	// A month on the allocated rate card carries the included block.
	if period >= "2026-12" {
		inc := func(used, included, over, usd float64) map[string]any {
			return map[string]any{"used": used, "included": included, "over": over, "unitPriceUsd": 0.04, "overageUsd": usd}
		}
		doc["included"] = map[string]any{
			"vcpuHours": inc(2000, 1800, 200, 8), "gibHours": inc(4000, 3600, 400, 4), "egressGb": inc(80, 100, 0, 0),
			"storageGibHours": map[string]any{"used": 1000, "over": 1000, "unitPriceUsd": 0.0000685, "overageUsd": 0.0685},
			"overageUsd":      12.0685, "atLimit": atLimit, "exhausted": true,
		}
		// On the rate card, creditUsd is what the included usage covered.
		doc["totals"].(map[string]any)["creditUsd"] = 80.0
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) billing(w http.ResponseWriter, _ *http.Request, _ []byte) {
	credit := 5.0
	s.mu.Lock()
	if s.BillingMonthlyCreditUSD != nil {
		credit = *s.BillingMonthlyCreditUSD
	}
	s.mu.Unlock()
	doc := map[string]any{
		"tenant":   map[string]any{"id": "t1", "slug": "acme", "name": "Acme", "planId": "payg", "planName": "Pay as you go", "billingModel": "usage", "status": "active"},
		"provider": "manual",
		"rates": []map[string]any{
			{"meter": "vcpu_hours", "tier": "standard", "unit": "vCPU-hour", "unitPriceUsd": 0.012, "effectiveFrom": "2026-10-01T00:00:00Z"},
			{"meter": "snapshot_gib_hours", "tier": "", "unit": "GiB-hour", "unitPriceUsd": 0.0001, "effectiveFrom": "2026-10-01T00:00:00Z", "monthlyUsd": 0.073},
		},
		"limits": map[string]any{"monthlyCreditUsd": credit, "spendCapUsd": 50, "spendCapAction": "pause", "maxConcurrentSandboxes": 20,
			"maxVcpuPerSandbox": 8, "maxMemMibPerSandbox": 16384, "maxDiskMibPerSandbox": 81920},
		"state": map[string]any{"periodStart": "2026-10-01T00:00:00Z", "periodEnd": "2026-11-01T00:00:00Z", "ledgerUsd": 1.2, "spendUsd": 1.35,
			"state": "ok", "computedAt": "2026-10-20T10:00:00Z"},
		"invoices": []map[string]any{{"draftId": "d1", "periodStart": "2026-09-01T00:00:00Z", "periodEnd": "2026-10-01T00:00:00Z",
			"planId": "payg", "status": "draft", "ledgerUsd": 7.5, "subtotalCents": 750, "creditCents": 500, "totalCents": 250,
			"cappedTotalCents": 250, "updatedAt": "2026-10-01T01:00:00Z", "lines": []any{}}},
		"asOf": "2026-10-20T10:30:00Z",
	}
	s.mu.Lock()
	if s.UsageFreeCredit != nil {
		doc["freeCredit"] = s.UsageFreeCredit
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, doc)
}

// credit is GET /v1/credit: Server.Credit, or the gateway's 404 for a route it
// does not have.
func (s *Server) credit(w http.ResponseWriter, r *http.Request, _ []byte) {
	s.mu.Lock()
	c := s.Credit
	s.mu.Unlock()
	if c == nil {
		writeErr(w, r, http.StatusNotFound, "route not found: GET /v1/credit")
		return
	}
	writeJSON(w, http.StatusOK, c)
}
