package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Usage is the part of GET /v1/usage (the metering service's usage report, served by the gateway)
// the CLI shows. Raw keeps the whole document for --json.
type Usage struct {
	Tenant struct {
		ID       string `json:"id"`
		Slug     string `json:"slug"`
		Name     string `json:"name"`
		PlanID   string `json:"planId"`
		PlanName string `json:"planName"`
	} `json:"tenant"`
	Period struct {
		Key          string    `json:"key"`
		Start        time.Time `json:"start"`
		End          time.Time `json:"end"`
		AsOf         time.Time `json:"asOf"`
		RatedThrough time.Time `json:"ratedThrough"`
		Current      bool      `json:"current"`
	} `json:"period"`
	AvailablePeriods []string `json:"availablePeriods"`
	Meters           []struct {
		Meter        string  `json:"meter"`
		Unit         string  `json:"unit"`
		Quantity     float64 `json:"quantity"`
		UnitPriceUSD float64 `json:"unitPriceUsd"`
		AmountUSD    float64 `json:"amountUsd"`
		PendingUSD   float64 `json:"pendingUsd"`
	} `json:"meters"`
	Totals struct {
		RatedUSD     float64  `json:"ratedUsd"`
		PendingUSD   float64  `json:"pendingUsd"`
		AmountUSD    float64  `json:"amountUsd"`
		CreditUSD    float64  `json:"creditUsd"`
		DueUSD       float64  `json:"dueUsd"`
		ProjectedUSD *float64 `json:"projectedUsd"`
	} `json:"totals"`
	// Included is the month against what the plan includes (from the
	// allocated rate card); nil before it.
	Included *UsageIncluded `json:"included"`
	// FreeCredit is Free's one-time credit; nil on a paid plan, and from a
	// gateway that predates it. A team on it has no Included.
	FreeCredit *FreeCredit    `json:"freeCredit"`
	Sandboxes  []UsageSandbox `json:"sandboxes"`
	// SandboxCount counts sandboxes, not template builds.
	SandboxCount int    `json:"sandboxCount"`
	NextCursor   string `json:"nextCursor"`
	// TemplateBuilds sums the period's template builds, billed as sandbox
	// time at the builder's size; nil from a metering service that predates
	// it. Each build is also a row of Sandboxes, with Kind KindTemplateBuild.
	TemplateBuilds *UsageTemplateBuilds `json:"templateBuilds"`

	Raw json.RawMessage `json:"-"`
}

// FreeCredit is the Free plan's one-time credit per person, in GET /v1/usage
// and GET /v1/billing: everything used while on Free, through the last rated
// hour, at the rate card.
type FreeCredit struct {
	CreditUSD    float64 `json:"creditUsd"`
	SpentUSD     float64 `json:"spentUsd"`
	RemainingUSD float64 `json:"remainingUsd"` // never below zero
	Exhausted    bool    `json:"exhausted"`
	VCPUUSD      float64 `json:"vcpuUsd"`
	MemoryUSD    float64 `json:"memoryUsd"`
	StorageUSD   float64 `json:"storageUsd"`
	EgressUSD    float64 `json:"egressUsd"`
	// HourUSD is an hour of the Small size (1 vCPU, 2 GiB) and HoursLeft about
	// how many the rest buys; 0 when the plan has no such price.
	HourUSD   float64 `json:"hourUsd"`
	HoursLeft float64 `json:"hoursLeft"`
}

// UsageIncluded is GET /v1/usage's included block.
type UsageIncluded struct {
	VCPUHours       UsageIncludedLine `json:"vcpuHours"`
	GiBHours        UsageIncludedLine `json:"gibHours"`
	EgressGB        UsageIncludedLine `json:"egressGb"`
	StorageGiBHours UsageIncludedLine `json:"storageGibHours"`
	OverageUSD      float64           `json:"overageUsd"`
	AtLimit         string            `json:"atLimit"` // stop | bill
	Exhausted       bool              `json:"exhausted"`
}

// UsageIncludedLine is one meter of the month against the plan.
type UsageIncludedLine struct {
	Used       float64  `json:"used"`
	Included   *float64 `json:"included"` // nil: not included (storage)
	Over       float64  `json:"over"`
	OverageUSD float64  `json:"overageUsd"`
}

// UsageSandbox is the part of one row of GET /v1/usage's sandboxes the CLI shows as text.
type UsageSandbox struct {
	SandboxID string `json:"sandboxId"`
	// Kind is "sandbox", or KindTemplateBuild for a template build's row
	// (SandboxID build-<id>, Template the template it built). Empty from an
	// older metering service, which means a sandbox.
	Kind         string  `json:"kind"`
	Template     string  `json:"template"`
	State        string  `json:"state"`
	RunningHours float64 `json:"runningHours"`
	AmountUSD    float64 `json:"amountUsd"`
	// SnapshotGiBHours is the row's snapshot storage (a named snapshot's
	// whole usage).
	SnapshotGiBHours float64 `json:"snapshotGibHours"`
}

// KindTemplateBuild is UsageSandbox.Kind for a template build.
const KindTemplateBuild = "template_build"

// KindNamedSnapshot is UsageSandbox.Kind for a named snapshot's storage
// (SandboxID the snapshot's id, Template the template it was taken of).
const KindNamedSnapshot = "named_snapshot"

// UsageTemplateBuilds is GET /v1/usage's templateBuilds summary.
type UsageTemplateBuilds struct {
	Builds             int     `json:"builds"`
	RunningHours       float64 `json:"runningHours"`
	AllocatedVCPUHours float64 `json:"allocatedVcpuHours"`
	AllocatedGiBHours  float64 `json:"allocatedGibHours"`
	EgressGiB          float64 `json:"egressGib"`
	AmountUSD          float64 `json:"amountUsd"`
}

// MaxUsageLimit is the most sandboxes GET /v1/usage returns per page (its limit parameter).
const MaxUsageLimit = 1000

// UsageQuery selects the period and the page of sandboxes of GET /v1/usage.
type UsageQuery struct {
	Period    string // "current" (or "") or YYYY-MM
	Limit     int    // sandboxes per page, 1..MaxUsageLimit; 0 leaves the server's default (50)
	Cursor    string // a previous page's NextCursor
	SandboxID string // only this sandbox's row
}

// Usage calls GET /v1/usage. period is "current" (or "") or YYYY-MM.
func (c *Client) Usage(ctx context.Context, period string) (*Usage, error) {
	return c.UsagePage(ctx, UsageQuery{Period: period})
}

// UsagePage calls GET /v1/usage for one page of sandboxes.
func (c *Client) UsagePage(ctx context.Context, uq UsageQuery) (*Usage, error) {
	q := url.Values{}
	if uq.Period != "" {
		q.Set("period", uq.Period)
	}
	if uq.Limit > 0 {
		q.Set("limit", strconv.Itoa(uq.Limit))
	}
	if uq.Cursor != "" {
		q.Set("cursor", uq.Cursor)
	}
	if uq.SandboxID != "" {
		q.Set("sandboxId", uq.SandboxID)
	}
	var raw json.RawMessage
	if _, err := c.do(ctx, http.MethodGet, "/v1/usage", q, nil, &raw, http.StatusOK); err != nil {
		return nil, err
	}
	var u Usage
	if err := json.Unmarshal(raw, &u); err != nil {
		return nil, err
	}
	u.Raw = raw
	return &u, nil
}

// Billing is the part of GET /v1/billing (the metering service's billing
// report) the CLI shows as text. Raw keeps the whole document.
type Billing struct {
	Tenant struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		PlanID       string `json:"planId"`
		PlanName     string `json:"planName"`
		BillingModel string `json:"billingModel"`
		Status       string `json:"status"`
	} `json:"tenant"`
	Provider string `json:"provider"`
	Rates    []struct {
		Meter         string    `json:"meter"`
		Tier          string    `json:"tier"`
		Unit          string    `json:"unit"`
		UnitPriceUSD  float64   `json:"unitPriceUsd"`
		EffectiveFrom time.Time `json:"effectiveFrom"`
		MonthlyUSD    *float64  `json:"monthlyUsd"`
	} `json:"rates"`
	Limits struct {
		MonthlyCreditUSD       float64  `json:"monthlyCreditUsd"`
		SpendCapUSD            *float64 `json:"spendCapUsd"`
		SpendCapAction         string   `json:"spendCapAction"`
		MaxConcurrentSandboxes int      `json:"maxConcurrentSandboxes"`
		MaxVCPUPerSandbox      int      `json:"maxVcpuPerSandbox"`
		MaxMemMiBPerSandbox    int      `json:"maxMemMibPerSandbox"`
		MaxDiskMiBPerSandbox   int      `json:"maxDiskMibPerSandbox"`
	} `json:"limits"`
	State *struct {
		PeriodStart time.Time `json:"periodStart"`
		PeriodEnd   time.Time `json:"periodEnd"`
		LedgerUSD   float64   `json:"ledgerUsd"`
		SpendUSD    float64   `json:"spendUsd"`
		State       string    `json:"state"`
	} `json:"state"`
	Invoices []struct {
		DraftID          string    `json:"draftId"`
		PeriodStart      time.Time `json:"periodStart"`
		PeriodEnd        time.Time `json:"periodEnd"`
		Status           string    `json:"status"`
		SubtotalCents    int64     `json:"subtotalCents"`
		CreditCents      int64     `json:"creditCents"`
		TotalCents       int64     `json:"totalCents"`
		CappedTotalCents int64     `json:"cappedTotalCents"`
		UpdatedAt        time.Time `json:"updatedAt"`
	} `json:"invoices"`
	FreeCredit *FreeCredit `json:"freeCredit"`
	AsOf       time.Time   `json:"asOf"`

	Raw json.RawMessage `json:"-"`
}

// Billing calls GET /v1/billing (owners, admins and keys with billing:read).
func (c *Client) Billing(ctx context.Context) (*Billing, error) {
	var raw json.RawMessage
	if _, err := c.do(ctx, http.MethodGet, "/v1/billing", nil, nil, &raw, http.StatusOK); err != nil {
		return nil, err
	}
	var b Billing
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("decode GET /v1/billing response: %w", err)
	}
	b.Raw = raw
	return &b, nil
}

// Credit is the part of GET /v1/credit (the gateway's credit balance) the CLI
// shows: the dollars left and the gateway's conversion of them into
// vCPU-hours on top of the plan's included usage. vcpu_hours and
// vcpu_hour_usd are 0 from a gateway that predates them.
type Credit struct {
	RemainingUSD float64 `json:"remaining_usd"`
	// VCPUHours is RemainingUSD / VCPUHourUSD rounded down to a tenth, 0 for
	// no or a negative balance.
	VCPUHours float64 `json:"vcpu_hours"`
	// VCPUHourUSD is the plan's price of a vCPU-hour with its 2 GiB-hours of
	// memory, from the gateway's rate card; 0 when it has none.
	VCPUHourUSD float64 `json:"vcpu_hour_usd"`
}

// Credit calls GET /v1/credit (owners, admins and keys with billing:read).
func (c *Client) Credit(ctx context.Context) (*Credit, error) {
	var cr Credit
	if _, err := c.do(ctx, http.MethodGet, "/v1/credit", nil, nil, &cr, http.StatusOK); err != nil {
		return nil, err
	}
	return &cr, nil
}
