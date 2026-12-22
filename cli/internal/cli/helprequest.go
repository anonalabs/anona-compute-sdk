package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// ExitHelpTimedOut is what ask-help exits with when nobody answered before the wait ended. It is not in the
// root exit-code table because only this command uses it; its own help lists it.
const ExitHelpTimedOut = 6

// helpPoll is the longest single wait asked of the gateway (it caps at 50 s).
const helpPoll = 45

// sandboxIDFile is where the guest records its own ID.
const sandboxIDFile = "/run/anona/sandbox-id"

func newHelpRequestCmd(a *app) *cobra.Command {
	var message, sandbox string
	var wait time.Duration
	c := &cobra.Command{
		Use:     "ask-help REASON",
		Aliases: []string{"help-request"},
		Short:   "Ask a person for help, and wait until they are done",
		Long: `Ask for a person from inside a sandbox: a portal login, an MFA code, an
approval before submit. The team's webhook is told, with a link that opens
this one sandbox's desktop for a short time. The command waits until a person
marks the request done (in the dashboard or through the API) or --wait passes.

  anona-compute ask-help "login needed" --message "lab portal, MFA" --wait 15m

The CLI is not installed in the template images, so inside a sandbox an agent
usually calls the SDK or the HTTP endpoint instead (see the help-requests guide);
if you install the CLI there, it needs nothing but what the platform put in the
sandbox at create (ANONA_HELP_TOKEN, ANONA_HELP_URL), and the token reaches only
this sandbox's own help requests. Outside a sandbox, pass --sandbox ID and it
uses your login or API key.
Sandboxes created before help requests were turned on have no token. If help
requests are turned off for your team, it says so and exits 4.

Exit codes: 0 done, 6 nobody answered before --wait (or the request expired),
and the usual 1-5 for errors. With --wait 0 it raises the request, prints its
ID and exits at once; "ask-help wait ID" picks the wait up later.`,
		Args: exactArgs(1, "REASON"),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := a.helpTarget(sandbox)
			if err != nil {
				return err
			}
			secs := int(wait / time.Second)
			if wait > 0 && secs < 30 {
				return usageErr("--wait is at least 30s, or 0 to not wait")
			}
			if wait == 0 {
				secs = 0
			}
			req, err := h.raise(a.ctx, args[0], message, secs)
			if err != nil {
				return err
			}
			a.logf("help requested (%s); waiting for a person\n", req.ID)
			if wait == 0 {
				a.printHelp(req)
				return nil
			}
			return a.waitHelp(h, req.ID, time.Now().Add(wait))
		},
	}
	c.Flags().StringVarP(&message, "message", "m", "", "what the person needs to know (at most 2000 characters)")
	// REASON's limit (120 characters) is checked by the gateway, which says so in its 400.
	c.Flags().DurationVar(&wait, "wait", 15*time.Minute, "how long to wait for a person (30s to 4h), 0 to raise the request and return")
	c.Flags().StringVar(&sandbox, "sandbox", "", "the sandbox to ask about, when not run inside one")
	c.AddCommand(newHelpRequestWaitCmd(a), newHelpRequestListCmd(a), newHelpRequestDoneCmd(a))
	return c
}

func newHelpRequestWaitCmd(a *app) *cobra.Command {
	var sandbox string
	var wait time.Duration
	c := &cobra.Command{
		Use:   "wait REQUEST_ID",
		Short: "Wait for a help request to be marked done",
		Args:  exactArgs(1, "REQUEST_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := a.helpTarget(sandbox)
			if err != nil {
				return err
			}
			return a.waitHelp(h, args[0], time.Now().Add(wait))
		},
	}
	c.Flags().DurationVar(&wait, "wait", 15*time.Minute, "how long to wait")
	c.Flags().StringVar(&sandbox, "sandbox", "", "the sandbox, when not run inside one")
	return c
}

func newHelpRequestListCmd(a *app) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "list SANDBOX_ID",
		Short: "List a sandbox's help requests",
		Args:  exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			list, err := cl.ListHelp(a.ctx, args[0], !all)
			if err != nil {
				return err
			}
			if a.json() {
				emitList(a, list)
				return nil
			}
			tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSTATUS\tREASON\tASKED\tEXPIRES")
			for _, r := range list {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.Status, r.Reason, r.CreatedAt.Format(time.RFC3339), r.ExpiresAt.Format(time.RFC3339))
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&all, "all", false, "include requests that are done or timed out")
	return c
}

func newHelpRequestDoneCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "done SANDBOX_ID REQUEST_ID",
		Short: "Mark a help request done, which releases the agent waiting on it",
		Long: `Mark a help request done (POST /v1/sandboxes/{id}/help-requests/{request}/done).
Team members can; an API key can only if it carries the integrations:manage
scope itself, so the agent's own key cannot answer for the person.`,
		Args: exactArgs(2, "SANDBOX_ID REQUEST_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			r, err := cl.ResolveHelp(a.ctx, args[0], args[1])
			if err != nil {
				return err
			}
			a.printHelp(r)
			return nil
		},
	}
}

// helpAPI is the two calls the command needs, over either credential.
type helpAPI struct {
	raise func(ctx context.Context, reason, message string, timeoutSeconds int) (*api.HelpRequest, error)
	get   func(ctx context.Context, id string, waitSeconds int) (*api.HelpRequest, error)
}

// helpTarget picks the credential: --sandbox means the caller's own login or key; without it, the token the
// platform put in this sandbox.
func (a *app) helpTarget(sandbox string) (*helpAPI, error) {
	if sandbox != "" {
		cl, _, err := a.client()
		if err != nil {
			return nil, err
		}
		return &helpAPI{
			raise: func(ctx context.Context, reason, message string, secs int) (*api.HelpRequest, error) {
				return cl.RaiseHelp(ctx, sandbox, reason, message, secs)
			},
			get: func(ctx context.Context, id string, w int) (*api.HelpRequest, error) {
				return cl.GetHelp(ctx, sandbox, id, w)
			},
		}, nil
	}
	token, base := a.getenv("ANONA_HELP_TOKEN"), a.getenv("ANONA_HELP_URL")
	if token == "" || base == "" {
		return nil, usageErr("not inside a sandbox with help requests turned on (no ANONA_HELP_TOKEN): pass --sandbox SANDBOX_ID to ask about one from outside")
	}
	// Optional: the token names the sandbox itself, and a fresh guest does not know its ID yet.
	id := strings.TrimSpace(a.getenv("ANONA_SANDBOX_ID"))
	if id == "" {
		if b, err := os.ReadFile(sandboxIDFile); err == nil {
			id = strings.TrimSpace(string(b))
		}
	}
	sh := &api.SandboxHelp{BaseURL: base, Token: token, SandboxID: id}
	return &helpAPI{raise: sh.Raise, get: sh.Get}, nil
}

// waitHelp long-polls until the request is no longer open or the wait ends. A dropped connection is retried a
// few times: the request keeps living at the gateway either way.
func (a *app) waitHelp(h *helpAPI, id string, until time.Time) error {
	failures := 0
	for {
		left := time.Until(until)
		secs := min(helpPoll, int(left/time.Second))
		if left <= 0 {
			secs = 0
		}
		r, err := h.get(a.ctx, id, secs)
		if err != nil {
			var ae *api.Error
			if errors.As(err, &ae) || a.ctx.Err() != nil || failures >= 4 {
				return err
			}
			failures++
			select {
			case <-a.ctx.Done():
				return a.ctx.Err()
			case <-time.After(time.Duration(failures) * 2 * time.Second):
			}
			continue
		}
		failures = 0
		switch r.Status {
		case api.HelpDone:
			a.printHelp(r)
			return nil
		case api.HelpTimedOut:
			a.printHelp(r)
			return &exitError{code: ExitHelpTimedOut, err: errors.New("nobody answered: the help request timed out")}
		}
		if left <= 0 {
			a.printHelp(r)
			return &exitError{code: ExitHelpTimedOut, err: errors.New("nobody answered before --wait ended (the request is still open)")}
		}
	}
}

func (a *app) printHelp(r *api.HelpRequest) {
	if a.json() {
		a.emit(r)
		return
	}
	fmt.Fprintf(a.stdout, "%s %s\n", r.ID, r.Status)
}
