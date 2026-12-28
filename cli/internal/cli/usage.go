package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

func cents(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s$%d.%02d", sign, c/100, c%100)
}

// printBilling renders GET /v1/billing as text: plan and limits, the
// current period, the rates in effect and the invoices.
func (a *app) printBilling(b *api.Billing) {
	name := first(b.Tenant.Name, b.Tenant.Slug)
	plan := first(b.Tenant.PlanName, b.Tenant.PlanID)
	// billingModel is not printed: every plan still carries the legacy
	// "active_cpu" from before plans were billed on allocated resources, so
	// "(active_cpu billing)" contradicted the rates printed below it.
	fmt.Fprintf(a.stdout, "%s, plan %s", name, plan)
	if b.Provider != "" {
		fmt.Fprintf(a.stdout, ", invoices: %s", b.Provider)
	}
	fmt.Fprintln(a.stdout)
	l := b.Limits
	// The plan's dollar credit a month, from before plans included usage.
	// Credit codes and sign-up credit have ended, so most teams have none,
	// and "$0.00" would read as a credit that ran out.
	if l.MonthlyCreditUSD > 0 {
		fmt.Fprintf(a.stdout, "Monthly credit  $%.2f, included with the plan each month\n", l.MonthlyCreditUSD)
	}
	if b.FreeCredit != nil {
		fmt.Fprintf(a.stdout, "Free credit     %s\n", freeCreditText(b.FreeCredit))
	}
	if l.SpendCapUSD != nil {
		action := ""
		if l.SpendCapAction != "" {
			action = " (then " + l.SpendCapAction + ")"
		}
		fmt.Fprintf(a.stdout, "Spend cap       $%.2f%s\n", *l.SpendCapUSD, action)
	} else {
		fmt.Fprintln(a.stdout, "Spend cap       none")
	}
	if l.MaxConcurrentSandboxes > 0 || l.MaxVCPUPerSandbox > 0 || l.MaxMemMiBPerSandbox > 0 {
		// A gateway from before maxDiskMibPerSandbox sends no disk; say nothing
		// rather than "0 MiB disk".
		disk := ""
		if l.MaxDiskMiBPerSandbox > 0 {
			disk = ", " + mibText(l.MaxDiskMiBPerSandbox) + " disk"
		}
		fmt.Fprintf(a.stdout, "Limits          %d sandboxes at once; per sandbox %d vCPU, %d MiB memory%s\n",
			l.MaxConcurrentSandboxes, l.MaxVCPUPerSandbox, l.MaxMemMiBPerSandbox, disk)
	}
	if st := b.State; st != nil {
		fmt.Fprintf(a.stdout, "This period     %s to %s UTC: spent $%.4f (%s)\n", st.PeriodStart.UTC().Format(time.DateOnly),
			st.PeriodEnd.UTC().Format(time.DateOnly), st.SpendUSD, st.State)
	}

	fmt.Fprintln(a.stdout, "\nRates:")
	if len(b.Rates) == 0 {
		fmt.Fprintln(a.stdout, "  none")
	} else {
		tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  METER\tTIER\tUNIT\tUNIT PRICE\tPER MONTH\tSINCE (UTC)")
		for _, r := range b.Rates {
			monthly := "-"
			if r.MonthlyUSD != nil {
				monthly = fmt.Sprintf("$%.4f", *r.MonthlyUSD)
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t$%.6f\t%s\t%s\n", r.Meter, first(r.Tier, "-"), r.Unit, r.UnitPriceUSD, monthly,
				r.EffectiveFrom.UTC().Format(time.DateOnly))
		}
		_ = tw.Flush()
	}

	fmt.Fprintln(a.stdout, "\nInvoices:")
	if len(b.Invoices) == 0 {
		fmt.Fprintln(a.stdout, "  none yet")
		return
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  PERIOD (UTC)\tSTATUS\tSUBTOTAL\tCREDIT\tTOTAL\tUPDATED (UTC)")
	for _, inv := range b.Invoices {
		total := cents(inv.TotalCents)
		if inv.CappedTotalCents != inv.TotalCents && inv.CappedTotalCents != 0 {
			total += " (capped " + cents(inv.CappedTotalCents) + ")"
		}
		period := inv.PeriodStart.UTC().Format("2006-01")
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", period, strings.ReplaceAll(inv.Status, "_", " "), cents(inv.SubtotalCents),
			cents(inv.CreditCents), total, inv.UpdatedAt.UTC().Format(time.DateOnly))
	}
	_ = tw.Flush()
}

var periodRE = regexp.MustCompile(`^(current|\d{4}-\d{2})$`)

// fetchUsage reads GET /v1/usage with up to want sandboxes, most expensive first, following nextCursor across
// pages of at most api.MaxUsageLimit. want 0 reads one page of the server's default size. The result is the first
// page's document with every fetched row in its sandboxes, and the last page's nextCursor (if rows remain).
func fetchUsage(a *app, cl *api.Client, uq api.UsageQuery, want int) (*api.Usage, error) {
	if want <= 0 {
		return cl.UsagePage(a.ctx, uq)
	}
	var first *api.Usage
	var rows []api.UsageSandbox
	var raws []json.RawMessage
	pages := 0
	for {
		uq.Limit = min(want-len(rows), api.MaxUsageLimit)
		u, err := cl.UsagePage(a.ctx, uq)
		if err != nil {
			return nil, err
		}
		pages++
		var doc struct {
			Sandboxes []json.RawMessage `json:"sandboxes"`
		}
		if err := json.Unmarshal(u.Raw, &doc); err != nil {
			return nil, fmt.Errorf("decode GET /v1/usage response: %w", err)
		}
		if first == nil {
			first = u
			uq.Period = u.Period.Key // "current" must not move to the next month between pages
		}
		rows, raws = append(rows, u.Sandboxes...), append(raws, doc.Sandboxes...)
		first.NextCursor = u.NextCursor
		if len(rows) >= want || u.NextCursor == "" || len(u.Sandboxes) == 0 {
			break
		}
		uq.Cursor = u.NextCursor
	}
	first.Sandboxes = rows
	if pages == 1 {
		return first, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(first.Raw, &doc); err != nil {
		return nil, fmt.Errorf("decode GET /v1/usage response: %w", err)
	}
	doc["sandboxes"], _ = json.Marshal(raws)
	delete(doc, "nextCursor")
	if first.NextCursor != "" {
		doc["nextCursor"], _ = json.Marshal(first.NextCursor)
	}
	merged, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	first.Raw = merged
	return first, nil
}

func newUsageCmd(a *app) *cobra.Command {
	var period, sandbox string
	var billing bool
	var top int
	c := &cobra.Command{
		Use:   "usage",
		Short: "Show usage and cost for a billing period",
		Long: `Show the organization's usage and cost for a billing period (GET /v1/usage):
meters, totals with the part not yet rated, a projection for the current month, and the
most expensive sandboxes. Periods are calendar months in UTC. The projection is shown only
after the first 3 days of the month, when there is enough of the month to go on; --json
always carries the raw figure.

A month on a paid plan is shown against the vCPU-hours and egress it includes each month.
On Free what is included is once per person, in total, not a month's: the month's use is
shown, with what is left where the API reports it; the dashboard always shows what is left.

--top N lists the N most expensive sandboxes, reading as many pages of up to 1000 as it
takes; --sandbox ID shows one sandbox's row instead. With --json, --top N puts that many
rows in the document's sandboxes (without --top it holds the API's default page of 50),
and next_cursor is set when more remain.

Browser logins of any role may read usage; API keys need the usage:read scope.
--billing prints the plan, rates and invoices instead (GET /v1/billing): owners and admins,
or keys with billing:read. --json prints the API's whole document, with snake_case keys.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if billing && cmd.Flags().Changed("period") {
				return usageErr("--period cannot be used with --billing, which shows the current plan and invoices")
			}
			if !periodRE.MatchString(period) {
				return usageErr("--period must be current or YYYY-MM, not %q", period)
			}
			if top < 0 {
				return usageErr("--top must be 0 or more")
			}
			if sandbox != "" && (billing || cmd.Flags().Changed("top")) {
				return usageErr("--sandbox cannot be combined with --top or --billing")
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			if billing {
				b, err := cl.Billing(a.ctx)
				if err != nil {
					return err
				}
				if a.json() {
					a.emit(b.Raw)
					return nil
				}
				a.printBilling(b)
				return nil
			}
			uq := api.UsageQuery{Period: period, SandboxID: sandbox}
			want := top
			if a.json() && !cmd.Flags().Changed("top") {
				want = 0 // the whole default document, as before --top paged
			}
			if sandbox != "" {
				want = 0
			}
			u, err := fetchUsage(a, cl, uq, want)
			if err != nil {
				return err
			}
			if a.json() {
				a.emit(u.Raw)
				return nil
			}
			name := u.Tenant.Name
			if name == "" {
				name = u.Tenant.Slug
			}
			status := "closed"
			if u.Period.Current {
				status = "current, as of " + u.Period.AsOf.UTC().Format("2006-01-02 15:04 UTC")
			}
			fmt.Fprintf(a.stdout, "%s, plan %s, period %s UTC (%s)\n\n", name, u.Tenant.PlanName, u.Period.Key, status)
			tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
			fmt.Fprintln(tw, "METER\tQUANTITY\tUNIT\tUNIT PRICE\tAMOUNT\t")
			for _, m := range u.Meters {
				fmt.Fprintf(tw, "%s\t%.3f\t%s\t$%.4f\t$%.4f\t\n", m.Meter, m.Quantity, m.Unit, m.UnitPriceUSD, m.AmountUSD)
			}
			_ = tw.Flush()
			t := u.Totals
			fmt.Fprintf(a.stdout, "\nTotal   $%.4f (rated $%.4f + not yet rated $%.4f)\n", t.AmountUSD, t.RatedUSD, t.PendingUSD)
			// On the allocated rate card (a month with the included block),
			// creditUsd is the part the plan's included usage covered, not a
			// credit the team was given.
			switch {
			case t.CreditUSD <= 0:
			case u.FreeCredit != nil:
				fmt.Fprintf(a.stdout, "Charged to the free credit  $%.4f\n", t.CreditUSD)
			case u.Included != nil:
				fmt.Fprintf(a.stdout, "Covered by included usage  $%.4f\n", t.CreditUSD)
			default:
				fmt.Fprintf(a.stdout, "Credit  $%.4f\n", t.CreditUSD)
			}
			fmt.Fprintf(a.stdout, "Due     $%.4f\n", t.DueUSD)
			switch {
			case t.ProjectedUSD == nil:
			case projectionShown(u.Period.AsOf):
				fmt.Fprintf(a.stdout, "Projected for the month $%.2f\n", *t.ProjectedUSD)
			default:
				fmt.Fprintf(a.stdout, "Projected for the month  available after the first %d days of the month\n", projectionHoldDays)
			}
			if fc := u.FreeCredit; fc != nil && u.Period.Current {
				fmt.Fprintf(a.stdout, "\nFree credit, once per person:\n  %s\n", freeCreditText(fc))
				fmt.Fprintf(a.stdout, "  vCPU $%.2f, memory $%.2f, storage $%.2f, egress $%.2f, in this and your other workspaces\n",
					fc.VCPUUSD, fc.MemoryUSD, fc.StorageUSD, fc.EgressUSD)
				if fc.Exhausted {
					fmt.Fprintln(a.stdout, "  Used up: new sandboxes and resumes are refused until you choose a paid plan; running ones keep running.")
				} else {
					fmt.Fprintln(a.stdout, "  It never expires. When it is used up, new sandboxes and resumes are refused until you choose a paid plan; running ones keep running.")
				}
			}
			if in := u.Included; in != nil {
				free := u.Tenant.PlanID == freePlanID
				if free {
					// Free's vCPU-hours and egress are once per person, not a
					// month's, and this block is only the month: it cannot say
					// what is left, so it shows the month's use without "of".
					fmt.Fprintln(a.stdout, "\nOn Free this month:")
				} else {
					fmt.Fprintln(a.stdout, "\nAgainst the plan this month:")
				}
				line := func(name, unit string, l api.UsageIncludedLine) {
					switch {
					case l.Included == nil:
						fmt.Fprintf(a.stdout, "  %-11s %.2f %s, not included ($%.4f)\n", name, l.Used, unit, l.OverageUSD)
						return
					case free:
						fmt.Fprintf(a.stdout, "  %-11s %.2f %s\n", name, l.Used, unit)
						return
					}
					fmt.Fprintf(a.stdout, "  %-11s %.2f of %.0f %s", name, l.Used, *l.Included, unit)
					if l.Over > 0 {
						fmt.Fprintf(a.stdout, ", %.2f over ($%.4f)", l.Over, l.OverageUSD)
					}
					fmt.Fprintln(a.stdout)
				}
				line("vCPU", "vCPU-hours", in.VCPUHours)
				line("Memory", "GiB-hours", in.GiBHours)
				line("Egress", "GB", in.EgressGB)
				line("Storage", "GiB-hours", in.StorageGiBHours)
				// The credit balance is now, so only against the current
				// month; best effort, since a key without billing:read or an
				// older gateway cannot answer, and usage is still worth showing.
				var credit string
				if u.Period.Current {
					if cr, err := cl.Credit(a.ctx); err == nil {
						credit = creditLine(in.VCPUHours, cr, free)
					}
				}
				if credit != "" {
					fmt.Fprintln(a.stdout, credit)
				}
				switch {
				case free:
					fmt.Fprintln(a.stdout, freeNote(in))
				case in.AtLimit == "stop" && in.Exhausted && credit != "":
					fmt.Fprintln(a.stdout, "  Included usage used up: credit is paying. Once it is spent, new sandboxes and resumes are refused until the month ends; running ones keep running.")
				case in.AtLimit == "stop" && in.Exhausted:
					fmt.Fprintln(a.stdout, "  Used up: new sandboxes and resumes are refused until the month ends; running ones keep running.")
				case in.AtLimit == "stop":
					fmt.Fprintln(a.stdout, "  When it is used up, new sandboxes and resumes are refused until the month ends; running ones keep running.")
				default:
					fmt.Fprintf(a.stdout, "  Over the included usage: $%.4f, billed on the next invoice.\n", in.OverageUSD)
				}
			}
			// Template builds are rows of their own kind: listed apart, by the
			// template they built, and never counted as sandboxes.
			// So are named snapshots' storage.
			var rows, builds, snaps []api.UsageSandbox
			for _, s := range u.Sandboxes {
				switch s.Kind {
				case api.KindTemplateBuild:
					builds = append(builds, s)
				case api.KindNamedSnapshot:
					snaps = append(snaps, s)
				default:
					rows = append(rows, s)
				}
			}
			switch {
			case sandbox != "" && len(rows)+len(builds)+len(snaps) == 0:
				fmt.Fprintf(a.stdout, "\nSandbox %s has no usage in %s UTC.\n", sandbox, u.Period.Key)
				return nil
			case sandbox != "" && len(rows) == 0 && len(snaps) > 0:
				fmt.Fprintf(a.stdout, "\nSnapshot %s:\n", sandbox)
			case sandbox != "" && len(rows) == 0:
				fmt.Fprintf(a.stdout, "\nTemplate build %s:\n", sandbox)
			case sandbox != "":
				fmt.Fprintf(a.stdout, "\nSandbox %s:\n", sandbox)
			case top > 0 && len(rows) > 0:
				rows = rows[:min(top, len(rows))]
				fmt.Fprintf(a.stdout, "\nTop sandboxes (%d of %d):\n", len(rows), u.SandboxCount)
			}
			if len(rows) > 0 && (sandbox != "" || top > 0) {
				tw = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "SANDBOX ID\tTEMPLATE\tSTATE\tRUNNING HOURS\tAMOUNT")
				for _, s := range rows {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%.2f\t$%.4f\n", s.SandboxID, s.Template, s.State, s.RunningHours, s.AmountUSD)
				}
				_ = tw.Flush()
			}
			if tb := u.TemplateBuilds; sandbox == "" && tb != nil && tb.Builds > 0 {
				fmt.Fprintf(a.stdout, "\nTemplate builds: %d, %.2f hours, $%.4f (billed as sandbox time at the builder's size)\n",
					tb.Builds, tb.RunningHours, tb.AmountUSD)
			}
			if len(builds) > 0 && (sandbox != "" || top > 0) {
				if sandbox == "" {
					builds = builds[:min(top, len(builds))]
				}
				tw = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "TEMPLATE\tBUILD\tRUNNING HOURS\tAMOUNT")
				for _, s := range builds {
					fmt.Fprintf(tw, "%s\t%s\t%.2f\t$%.4f\n", s.Template, strings.TrimPrefix(s.SandboxID, "build-"), s.RunningHours, s.AmountUSD)
				}
				_ = tw.Flush()
			}
			if len(snaps) > 0 && (sandbox != "" || top > 0) {
				if sandbox == "" {
					snaps = snaps[:min(top, len(snaps))]
					fmt.Fprintln(a.stdout, "\nSnapshots (storage, billed like a paused sandbox's):")
				}
				tw = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "SNAPSHOT ID\tTEMPLATE\tGIB-HOURS\tAMOUNT")
				for _, s := range snaps {
					fmt.Fprintf(tw, "%s\t%s\t%.2f\t$%.4f\n", s.SandboxID, s.Template, s.SnapshotGiBHours, s.AmountUSD)
				}
				_ = tw.Flush()
			}
			return nil
		},
	}
	c.Flags().StringVar(&period, "period", "current", "billing period: current or YYYY-MM")
	c.Flags().BoolVar(&billing, "billing", false, "show plan, rates and invoices instead (owners, admins, keys with billing:read)")
	c.Flags().IntVar(&top, "top", 5, "list this many of the most expensive sandboxes, across pages (0 = none)")
	c.Flags().StringVar(&sandbox, "sandbox", "", "show this sandbox's usage row instead of the most expensive ones")
	return c
}

// freePlanID is the Free plan's id (gateway plans.json). Where its one-time
// credit is not on (Usage.FreeCredit), its included vCPU-hours and egress are
// once per person, in total, not a month's (included_lifetime).
const freePlanID = "free"

// freeCreditText is "$0.14 of $15.00 used, $14.86 left, about 247 hours of a
// Small sandbox (1 vCPU, 2 GiB)". The hours are the gateway's, from the rate
// card; none when it sent no price.
func freeCreditText(fc *api.FreeCredit) string {
	s := fmt.Sprintf("$%.2f of $%.2f used, $%.2f left", fc.SpentUSD, fc.CreditUSD, math.Floor(fc.RemainingUSD*100+1e-9)/100)
	if fc.HourUSD > 0 && fc.HoursLeft > 0 {
		s += ", about " + hours(fc.HoursLeft) + " hours of a Small sandbox (1 vCPU, 2 GiB)"
	}
	return s
}

// freeNote says what Free includes and what happens when it is used up. GET
// /v1/usage carries only the month, so what is left in total is on the
// dashboard (every organization page on Free shows it).
func freeNote(in *api.UsageIncluded) string {
	what := "its vCPU-hours and egress"
	if in.VCPUHours.Included != nil && in.EgressGB.Included != nil {
		what = fmt.Sprintf("%.0f vCPU-hours (memory counts with them) and %.0f GB of egress", *in.VCPUHours.Included, *in.EgressGB.Included)
	}
	return "  Free includes " + what + " in total, once per person, not each month: only usage on Free counts, and nothing resets it. " +
		"The dashboard shows what is left. When either is used up, new sandboxes and resumes are " +
		"refused until you choose a paid plan; running ones keep running and your data is kept."
}

// creditLine is the credit balance as vCPU-hours on top of the month's
// included ones, as the billing page shows it: "  Credit      about 166
// vCPU-hours ($10.00 at $0.06 per vCPU-hour with its memory); about 266
// vCPU-hours left this month". The hours are the gateway's conversion, not
// the CLI's. Empty for no balance or a negative one; dollars only when the
// gateway did not convert. On Free credit adds nothing (it does not extend
// Free's included usage and carries over to a paid plan), so it is the
// balance and that.
func creditLine(vcpu api.UsageIncludedLine, cr *api.Credit, free bool) string {
	if cr == nil || cr.RemainingUSD <= 0 {
		return ""
	}
	if free {
		return fmt.Sprintf("  %-11s $%.2f, carried over to a paid plan; it does not extend Free", "Credit", cr.RemainingUSD)
	}
	if cr.VCPUHourUSD <= 0 {
		return fmt.Sprintf("  %-11s $%.2f, used once the included usage is", "Credit", cr.RemainingUSD)
	}
	if cr.VCPUHours <= 0 {
		return ""
	}
	left := cr.VCPUHours
	if vcpu.Included != nil {
		left += max(*vcpu.Included-vcpu.Used, 0)
	}
	return fmt.Sprintf("  %-11s about %s vCPU-hours ($%.2f at $%s per vCPU-hour with its memory); about %s vCPU-hours left this month",
		"Credit", hours(cr.VCPUHours), cr.RemainingUSD, strconv.FormatFloat(cr.VCPUHourUSD, 'f', -1, 64), hours(left))
}

// hours is whole hours from ten up and tenths below, rounded down, so it
// never promises more than the balance buys.
func hours(h float64) string {
	if h >= 10 {
		return strconv.FormatFloat(math.Floor(h), 'f', 0, 64)
	}
	return strconv.FormatFloat(math.Floor(h*10+1e-9)/10, 'f', -1, 64)
}

// mibText is a size in MiB as GiB when it is a whole number of them (the
// plans' disk limits are), else in MiB.
func mibText(mib int) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GiB", mib/1024)
	}
	return fmt.Sprintf("%d MiB", mib)
}
