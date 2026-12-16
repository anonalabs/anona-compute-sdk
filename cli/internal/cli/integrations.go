package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// tailscaleSecretEnv is where connect looks for the OAuth client secret when
// nothing is piped in. The secret is never a flag: a flag value is in shell
// history and in the process table.
const tailscaleSecretEnv = "TS_OAUTH_CLIENT_SECRET"

func newIntegrationsCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "integrations",
		Short: "Connect third-party services to your team",
		Args:  noArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	ts := &cobra.Command{
		Use:   "tailscale",
		Short: "Join sandboxes to your tailnet",
		Long: `Manage the team's Tailscale connection.

Once connected, "anona-compute create --tailscale" joins a sandbox to your
tailnet. Changing the connection needs an organization owner or admin login, or
an API key with the integrations:manage scope.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	ts.AddCommand(newTailscaleShowCmd(a), newTailscaleConnectCmd(a), newTailscaleSSHCmd(a), newTailscaleDisconnectCmd(a))
	c.AddCommand(ts)
	return c
}

func tailscaleView(t *api.TailscaleIntegration) map[string]any {
	return map[string]any{"connected": t.Connected, "client_id": t.ClientID, "tag": t.Tag,
		"tailnet": t.Tailnet, "updated_at": t.UpdatedAt, "device_cleanup": t.DeviceCleanup, "ssh": t.SSH}
}

func (a *app) reportTailscale(t *api.TailscaleIntegration) error {
	if a.json() {
		a.emit(tailscaleView(t))
		return nil
	}
	if !t.Connected {
		fmt.Fprintln(a.stdout, "Tailscale is not connected")
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Connected\tyes\n")
	fmt.Fprintf(tw, "Client ID\t%s\n", t.ClientID)
	fmt.Fprintf(tw, "Tag\t%s\n", t.Tag)
	fmt.Fprintf(tw, "Tailnet\t%s\n", t.Tailnet)
	if t.UpdatedAt != "" {
		fmt.Fprintf(tw, "Updated\t%s\n", t.UpdatedAt)
	}
	switch {
	case t.DeviceCleanup == nil:
		fmt.Fprintf(tw, "Device cleanup\tnot checked yet\n")
	case *t.DeviceCleanup:
		fmt.Fprintf(tw, "Device cleanup\ton\n")
	default:
		fmt.Fprintf(tw, "Device cleanup\toff: add Devices Core (write) to the trust credential, then connect again\n")
	}
	if t.SSH {
		fmt.Fprintf(tw, "Tailscale SSH\ton for new sandboxes\n")
	} else {
		fmt.Fprintf(tw, "Tailscale SSH\toff\n")
	}
	return tw.Flush()
}

func newTailscaleShowCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the Tailscale connection",
		Long:  "Show whether Tailscale is connected (GET /v1/integrations/tailscale). The client secret is never returned.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			t, err := cl.GetTailscaleIntegration(a.ctx)
			if err != nil {
				return err
			}
			return a.reportTailscale(t)
		},
	}
}

func newTailscaleConnectCmd(a *app) *cobra.Command {
	var clientID, tag, tailnet string
	c := &cobra.Command{
		Use:   "connect",
		Short: "Connect a Tailscale OAuth client",
		Long: `Connect (or replace) the team's Tailscale OAuth client (PUT /v1/integrations/tailscale).

The client secret is read from stdin when that is not a terminal, else from the
` + tailscaleSecretEnv + ` environment variable, else prompted for without echo. It is never
a flag. Tailscale is asked to accept the client first; a refusal is shown with
its reason and nothing is stored.

  printf %s "$SECRET" | anona-compute integrations tailscale connect --client-id k123

--tag is the tag sandboxes join with (default tag:anona) and --tailnet the
tailnet name ("-" for the client's own).`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(clientID) == "" {
				return usageErr("--client-id is required")
			}
			secret, err := a.readTailscaleSecret()
			if err != nil {
				return err
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			t, err := cl.PutTailscaleIntegration(a.ctx, strings.TrimSpace(clientID), secret, tag, tailnet)
			if err != nil {
				return err
			}
			if !a.json() {
				fmt.Fprintln(a.stdout, "connected Tailscale")
			}
			return a.reportTailscale(t)
		},
	}
	c.Flags().StringVar(&clientID, "client-id", "", "Tailscale OAuth client ID (required)")
	c.Flags().StringVar(&tag, "tag", "tag:anona", "tag sandboxes join the tailnet with")
	c.Flags().StringVar(&tailnet, "tailnet", "-", "tailnet name (\"-\" for the client's own)")
	return c
}

// readTailscaleSecret takes the OAuth client secret from piped stdin, the
// environment, or a no-echo prompt on a terminal.
func (a *app) readTailscaleSecret() (string, error) {
	trim := func(s string) string {
		return strings.TrimSpace(s)
	}
	if f, ok := a.stdin.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			if v := trim(a.getenv(tailscaleSecretEnv)); v != "" {
				return v, nil
			}
			fd := int(f.Fd())
			if !term.IsTerminal(fd) {
				return "", usageErr("no client secret: pipe it in, or set %s", tailscaleSecretEnv)
			}
			fmt.Fprint(a.stderr, "Tailscale OAuth client secret: ")
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(a.stderr)
			if err != nil {
				return "", fmt.Errorf("read the client secret: %w", err)
			}
			if v := trim(string(b)); v != "" {
				return v, nil
			}
			return "", usageErr("the client secret is empty")
		}
	}
	b, err := io.ReadAll(io.LimitReader(a.stdin, 1<<16))
	if err != nil {
		return "", fmt.Errorf("read the client secret: %w", err)
	}
	if v := trim(string(b)); v != "" {
		return v, nil
	}
	// Piped but empty (for example a closed stdin under a script): the
	// environment is the other documented source.
	if v := trim(a.getenv(tailscaleSecretEnv)); v != "" {
		return v, nil
	}
	return "", usageErr("no client secret: pipe it in, or set %s", tailscaleSecretEnv)
}

func newTailscaleSSHCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ssh on|off",
		Short: "Turn Tailscale SSH on or off for new sandboxes",
		Long: `Turn Tailscale SSH on or off for sandboxes created from now on
(PATCH /v1/integrations/tailscale). With it on, "ssh user@<tailnet address>"
from your own devices logs in to a sandbox.

Your Tailscale policy decides who may log in, and as which user: until it has an
"ssh" rule whose dst is the team's tag, nobody can. Sandboxes already running
keep what they joined with.`,
		Example:   `  anona-compute integrations tailscale ssh on`,
		Args:      exactArgs(1, "on|off"),
		ValidArgs: []string{"on", "off"},
		RunE: func(cmd *cobra.Command, args []string) error {
			var on bool
			switch args[0] {
			case "on":
				on = true
			case "off":
			default:
				return usageErr("want on or off, got %q", args[0])
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			t, err := cl.SetTailscaleSSH(a.ctx, on)
			if err != nil {
				return err
			}
			return a.reportTailscale(t)
		},
	}
}

func newTailscaleDisconnectCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Disconnect Tailscale",
		Long:  "Remove the team's stored Tailscale OAuth client (DELETE /v1/integrations/tailscale). Sandboxes already on the tailnet stay there until they end.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			if err := cl.DeleteTailscaleIntegration(a.ctx); err != nil {
				return err
			}
			if a.json() {
				a.emit(map[string]any{"connected": false})
				return nil
			}
			fmt.Fprintln(a.stdout, "disconnected Tailscale")
			return nil
		},
	}
}
