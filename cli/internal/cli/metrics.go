package cli

import (
	"fmt"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

func newMetricsCmd(a *app) *cobra.Command {
	var since, start, end string
	c := &cobra.Command{
		Use:   "metrics SANDBOX_ID",
		Short: "Show a sandbox's CPU, memory and disk use",
		Long: `Show a sandbox's recent resource use (GET /sandboxes/{id}/metrics), oldest first.

Each row is one sample taken from inside the sandbox: CPU use as a percentage
of its vCPUs, memory in use (with the page cache in brackets) against its total,
and disk in use against its total. Anona Compute keeps only the samples it read
recently, so a sandbox nobody has looked at lately shows one row, the current
one.

--since limits the rows to the last duration (10m, 1h). --start and --end take
an RFC 3339 time or Unix seconds, and cannot be combined with --since.`,
		Example: `  anona-compute metrics sbx_123
  anona-compute metrics sbx_123 --since 15m
  anona-compute metrics sbx_123 --json`,
		Args: exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			var from, to int64
			if since != "" {
				if start != "" || end != "" {
					return usageErr("--since cannot be combined with --start or --end")
				}
				d, err := time.ParseDuration(since)
				if err != nil || d <= 0 {
					return usageErr("--since must be a duration such as 10m or 1h")
				}
				from = time.Now().Add(-d).Unix()
			}
			var err error
			if start != "" {
				if from, err = parseUnixTime(start); err != nil {
					return usageErr("--start: %v", err)
				}
			}
			if end != "" {
				if to, err = parseUnixTime(end); err != nil {
					return usageErr("--end: %v", err)
				}
			}
			if from > 0 && to > 0 && to < from {
				return usageErr("--end must not be before --start")
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			samples, err := cl.Metrics(a.ctx, args[0], from, to)
			if err != nil {
				return err
			}
			if a.json() {
				emitList(a, samples)
				return nil
			}
			if len(samples) == 0 {
				fmt.Fprintln(a.stderr, "No metrics.")
				return nil
			}
			tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TIME\tCPU\tMEMORY\tDISK")
			for _, m := range samples {
				ts := m.Timestamp
				if m.TimestampUnix > 0 {
					ts = time.Unix(m.TimestampUnix, 0)
				}
				fmt.Fprintf(tw, "%s\t%.1f%% of %d\t%s / %s (cache %s)\t%s / %s\n",
					ts.UTC().Format("2006-01-02T15:04:05Z"), m.CPUUsedPct, m.CPUCount,
					mibOf(m.MemUsed), mibOf(m.MemTotal), mibOf(m.MemCache),
					mibOf(m.DiskUsed), mibOf(m.DiskTotal))
			}
			return tw.Flush()
		},
	}
	c.Flags().StringVar(&since, "since", "", "only samples from the last duration (e.g. 10m, 1h)")
	c.Flags().StringVar(&start, "start", "", "only samples at or after this time (RFC 3339 or Unix seconds)")
	c.Flags().StringVar(&end, "end", "", "only samples at or before this time (RFC 3339 or Unix seconds)")
	return c
}

// parseUnixTime reads an RFC 3339 time or whole Unix seconds.
func parseUnixTime(s string) (int64, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n <= 0 {
			return 0, fmt.Errorf("%q must be positive", s)
		}
		return n, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0, fmt.Errorf("%q is neither an RFC 3339 time nor Unix seconds", s)
	}
	return t.Unix(), nil
}

func mibOf(b int64) string { return fmt.Sprintf("%d MiB", b>>20) }
