package cli

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// publicSandboxNote is printed after a link is made on a sandbox whose ports
// are all public; the dashboard's Share preview panel says the same.
const publicSandboxNote = "note: every port you serve in this sandbox is already public to anyone with its address. " +
	"A signed link adds nothing, and --revoke does not close any port.\n" +
	"To make ports private, send {\"allowPublicTraffic\": false} with `anona-compute network --network-file`, or set it at create.\n"

// accessNoteTimeout bounds the access read behind publicSandboxNote.
const accessNoteTimeout = 3 * time.Second

func newPreviewCmd(a *app) *cobra.Command {
	var ttl time.Duration
	var revoke, public, private bool
	c := &cobra.Command{
		Use:   "preview SANDBOX_ID [PORT]",
		Short: "Share a sandbox port with a signed preview link",
		Long: `Print a shareable link to one port of a sandbox, for example a dev server on 3000.

Anyone with the link can open that port in a browser until it expires (--ttl,
default 1h, at most 24h): the sandbox edge exchanges it for a cookie scoped to
that port's host. Other ports and envd stay private, unless the sandbox allows
public traffic: on paid plans a new sandbox does, and then every port is open to
anyone and --private on one port does not close it (the command says so). Give
{"allowPublicTraffic": false} in a --network-file, at create or with the network
command, to make ports private.

  anona-compute preview <id> 3000
  anona-compute preview <id> 3000 --ttl 15m
  anona-compute preview <id> --revoke          end every link (and live-view token) of the sandbox
  anona-compute preview <id> 3000 --public     serve the port to anyone, no link needed (paid plans)
  anona-compute preview <id> 3000 --private    back to links only`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 || (len(args) == 1 && !revoke) {
				return usageErr("usage: anona-compute preview SANDBOX_ID PORT [--ttl D | --public | --private], or SANDBOX_ID --revoke")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			f := cmd.Flags()
			if revoke {
				if len(args) > 1 || f.Changed("public") || f.Changed("private") || f.Changed("ttl") {
					return usageErr("--revoke ends every link of the sandbox and changes no port, so give it with SANDBOX_ID only")
				}
			} else {
				if f.Changed("public") && f.Changed("private") {
					return usageErr("--public and --private exclude each other")
				}
				if f.Changed("private") && !private {
					return usageErr("--private=false is not clear: use --public to make the port public, or leave the flag out for a preview link")
				}
				// --public=false asks for a private port, never for a link.
				if f.Changed("public") && !public {
					private = true
				}
				if (public || private) && f.Changed("ttl") {
					return usageErr("--ttl is how long a preview link lasts; --public and --private do not expire, so leave --ttl out")
				}
				port, err := strconv.Atoi(args[1])
				if err != nil || port < 1 || port > 65535 {
					return usageErr("PORT must be 1 to 65535")
				}
				// The gateway's limits (handlers/access MinTTL, sbxedge
				// MaxPreviewTTL); 0 is its default, 1h.
				if ttl != 0 && (ttl < time.Minute || ttl > 24*time.Hour) {
					return usageErr("--ttl must be 1m to 24h for a preview link, not %s", ttl)
				}
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			if revoke {
				if err := cl.RevokePreviewLinks(a.ctx, id); err != nil {
					return err
				}
				if a.json() {
					a.emit(map[string]any{"sandbox_id": id, "status": "revoked"})
				}
				a.printf("revoked every preview link and live-view token of %s\n", id)
				return nil
			}
			port, _ := strconv.Atoi(args[1]) // checked above
			if public || private {
				s, err := cl.SetPortPublic(a.ctx, id, port, public)
				if err != nil {
					return explainPortError(err)
				}
				if a.json() {
					a.emit(s)
					return nil
				}
				if s.AllowPublicTraffic {
					// The sandbox-level flag opens every port, so the per-port
					// setting cannot make one private. Say what is true.
					if public {
						a.printf("port %d of %s is listed public; this sandbox allows public traffic on every port anyway\n", port, id)
					} else {
						a.printf("port %d of %s has no public listing, but it is STILL reachable by anyone: this sandbox allows public traffic on every port.\n"+
							"To make ports private, send {\"allowPublicTraffic\": false} with `anona-compute network --network-file`, or set it at create.\n", port, id)
					}
					return nil
				}
				state := "private (links only)"
				if public {
					state = "public (anyone with the URL)"
				}
				a.printf("port %d of %s is now %s; public ports: %v\n", port, id, state, s.PublicPorts)
				return nil
			}
			l, err := cl.MintPreviewLink(a.ctx, id, port, int(ttl.Seconds()))
			if err != nil {
				return err
			}
			if a.json() {
				a.emit(l)
				return nil
			}
			a.printf("%s\n", l.URL)
			a.logf("port %d of %s, valid until %s\n", port, id, l.ExpiresAt)
			// On a sandbox that allows public traffic the link gates nothing.
			// Reading access is a note, not a step: a failure (a key without
			// sandboxes:read, say) prints nothing more.
			// Bounded so a slow gateway cannot hold up a link already printed.
			actx, cancel := context.WithTimeout(a.ctx, accessNoteTimeout)
			acc, err := cl.Access(actx, id)
			cancel()
			if err == nil && acc.AllowPublicTraffic {
				a.logf("%s", publicSandboxNote)
			}
			return nil
		},
	}
	c.Flags().DurationVar(&ttl, "ttl", 0, "link lifetime, 1m to 24h (default 1h)")
	c.Flags().BoolVar(&revoke, "revoke", false, "revoke every preview link and live-view token of the sandbox")
	c.Flags().BoolVar(&public, "public", false, "make the port public (paid plans; with an API key it needs the sandboxes:network scope) instead of printing a link")
	c.Flags().BoolVar(&private, "private", false, "make the port private again")
	return c
}

// explainPortError adds what to do to a refused --public; the gateway's own
// message stays first.
func explainPortError(err error) error {
	if api.StatusOf(err) == 403 && api.CodeOf(err) == "network_scope_required" {
		return fmt.Errorf("%w\nMaking a port public needs the sandboxes:network scope as well as sandboxes:use, and this API key does not have it. "+
			"Making a port private, or printing a preview link, needs only sandboxes:use. To publish, use a key with that scope (or full access), or sign in with `anona-compute login`.", err)
	}
	return err
}
