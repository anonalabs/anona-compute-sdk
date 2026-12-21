package cli

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/logtext"
)

// logPollInterval matches the E2B CLI's follow loop
// (packages/cli/src/commands/sandbox/logs.ts waits 400 ms between polls).
var logPollInterval = 400 * time.Millisecond

func newLogsCmd(a *app) *cobra.Command {
	var follow bool
	var since, level, search, source string
	c := &cobra.Command{
		Use:   "logs SANDBOX_ID",
		Short: "Show sandbox logs",
		Long: `Show sandbox logs (GET /v2/sandboxes/{id}/logs), oldest first.

By default the log is the platform's own record of what was done to the sandbox
through the API (commands started, their exit codes, files read and written),
kept outside the sandbox where nothing inside it can change it. --source sandbox
shows the sandbox's own log instead (commands started and ended as its agent saw
them, not what they printed), and --source all shows both; those lines are
marked [sandbox] because code inside the sandbox can edit or forge them. Control
characters in a message (\r, \n, \x1b and the like) are printed escaped, so one
entry is always one line; --json prints messages as sent.

--follow keeps polling for new lines until the sandbox ends or you press
Ctrl-C (exit 0).`,
		Args: exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch source {
			case "", "platform", "sandbox", "all":
			default:
				return usageErr("--source must be platform, sandbox or all")
			}
			switch level {
			case "", "debug", "info", "warn", "error":
			default:
				return usageErr("--level must be debug, info, warn or error")
			}
			var cursor *time.Time
			if since != "" {
				d, err := time.ParseDuration(since)
				if err != nil || d <= 0 {
					return usageErr("--since must be a duration such as 10m or 1h")
				}
				t := time.Now().Add(-d)
				cursor = &t
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			id := args[0]
			// cursor is where the next poll starts. It moves to the newest
			// platform entry printed, but a sandbox entry moves it no further
			// than the server's clock (less sandboxClockSlack): the guest sets
			// its own timestamps, and one dated 2099 must not make the gateway
			// filter out every later platform event. Lines at or after the
			// cursor come back on the next poll; seen (key -> millisecond)
			// keeps them from printing twice, and forgets keys the cursor has
			// passed.
			seen := map[string]int64{}
			fetch := func() (int, error) {
				printed := 0
				page := cursor
				for {
					entries, at, err := cl.LogsAt(a.ctx, id, api.LogsParams{Cursor: page, Limit: 1000, Level: level, Search: search, Source: source})
					if err != nil {
						return printed, err
					}
					if at.IsZero() {
						at = time.Now()
					}
					trusted := at.Add(-sandboxClockSlack)
					for _, e := range entries {
						key := e.Timestamp.Format(time.RFC3339Nano) + "\x00" + e.Fields["source"] + "\x00" + e.Level + "\x00" + e.Message
						if _, ok := seen[key]; ok {
							continue
						}
						seen[key] = e.Timestamp.UnixMilli()
						a.printLog(e)
						printed++
						t := e.Timestamp
						if e.Fields["source"] == "sandbox" && t.After(trusted) {
							t = trusted
						}
						if cursor == nil || t.After(*cursor) {
							cursor = &t
						}
					}
					if len(entries) < 1000 {
						break
					}
					// A full page: ask for the next one from its last entry,
					// or past a millisecond that alone fills a page.
					next := entries[len(entries)-1].Timestamp
					if page != nil && next.UnixMilli() <= page.UnixMilli() {
						next = page.Add(time.Millisecond)
					}
					page = &next
				}
				if cursor != nil {
					for k, ms := range seen {
						if ms < cursor.UnixMilli() {
							delete(seen, k)
						}
					}
				}
				return printed, nil
			}
			if _, err := fetch(); err != nil {
				return err
			}
			if !follow {
				return nil
			}
			tick := time.NewTicker(logPollInterval)
			defer tick.Stop()
			checks := 0
			for {
				select {
				case <-a.ctx.Done():
					return nil
				case <-tick.C:
				}
				if _, err := fetch(); err != nil {
					if a.ctx.Err() != nil {
						return nil
					}
					if api.StatusOf(err) == http.StatusNotFound {
						a.logf("anona-compute: sandbox %s is gone\n", id)
						return nil
					}
					return err
				}
				// Every ~2 s, stop when the sandbox is gone or paused.
				checks++
				if checks%5 == 0 {
					d, err := cl.GetSandbox(a.ctx, id)
					if a.ctx.Err() != nil {
						return nil
					}
					if api.StatusOf(err) == http.StatusNotFound || (err == nil && d.State != "running") {
						_, _ = fetch()
						a.logf("anona-compute: sandbox %s is no longer running\n", id)
						return nil
					}
				}
			}
		},
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	c.Flags().StringVar(&since, "since", "", "only lines newer than this (e.g. 10m, 1h)")
	c.Flags().StringVar(&level, "level", "", "minimum level: debug, info, warn or error")
	c.Flags().StringVar(&search, "search", "", "only lines containing this text (case-sensitive)")
	c.Flags().StringVar(&source, "source", "", "platform (default: what the API did, recorded outside the sandbox), sandbox (the sandbox's own log, untrusted) or all")
	return c
}

func (a *app) printLog(e api.SandboxLogEntry) {
	if a.json() {
		a.emit(e)
		return
	}
	mark := ""
	if e.Fields["source"] == "sandbox" {
		mark = "[sandbox] "
	}
	fmt.Fprintf(a.stdout, "%s %-5s %s%s\n", e.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z"), logtext.Escape(strings.ToUpper(e.Level)), mark, logtext.Escape(e.Message))
}

// sandboxClockSlack is how far behind the server's clock a sandbox entry may
// move the follow cursor: room for skew between the servers behind the API
// and the edge that sets the Date header.
const sandboxClockSlack = 2 * time.Second
