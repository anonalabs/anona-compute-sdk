package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
	"github.com/spf13/cobra"
)

func newNetworkCmd(a *app) *cobra.Command {
	var internet, noInternet bool
	var allowOut, denyOut []string
	var networkFile string
	c := &cobra.Command{
		Use:   "network SANDBOX_ID",
		Short: "Show or change a running sandbox's network policy",
		Long: `With no flags, print the network policy the sandbox runs with now.

With flags, replace it (PUT /sandboxes/{id}/network):

  anona-compute network <id>
  anona-compute network <id> --no-internet --allow-out pypi.org
  anona-compute network <id> --internet --deny-out 10.0.0.0/8
  anona-compute network <id> --network-file policy.json

An update replaces the whole outbound policy: whatever the flags leave out is
cleared, including header rules a vault binding added, unless the new policy
repeats them. Without --internet or --no-internet the sandbox keeps its current
internet setting, and a --network-file holding only allowPublicTraffic and
maskRequestHost keeps the whole policy (see below). --network-file is a flat
JSON document (allowOut, denyOut, allow_internet_access, rules, rules_l7,
dnsServers, allowPublicTraffic, maskRequestHost; the snake_case and camelCase
spelling of each is accepted, such as allowInternetAccess or rulesL7) and
cannot be combined with the other flags. httpsPorts is ignored, with a
warning, but a file that holds it is still an update: the outbound rules it
leaves out are cleared. A non-null egressProxy is refused.

An update reads the policy before and after it, and prints a warning on stderr
naming any allow-out, deny-out or rule entries it removed. Entries the platform
keeps on its own, such as its DNS resolvers, are not named. The warning does
not change stdout, --json or the exit code. An update that holds only
allowPublicTraffic and maskRequestHost removes nothing, so it has no such
warning.

Opening the network wider than it is now (internet on, a new allowed host, a
dropped deny entry) needs an API key with the sandboxes:network scope, or a
dashboard login; narrowing needs only access to the sandbox. A team that has
made its network settings a ceiling also refuses a policy past them.

On a running sandbox public access can be turned off ("allowPublicTraffic":
false) but not on, and maskRequestHost is fixed at create. Ports made public
one by one, and connections already open, stay. A --network-file holding only
allowPublicTraffic and maskRequestHost changes nothing the sandbox may reach.`,
		Args: exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := refuseBlank(cmd, "network-file"); err != nil {
				return err
			}
			// What was asked for, not the bools' values: --internet=false
			// must turn the internet off, not count as absent.
			var online *bool
			switch f := cmd.Flags(); {
			case f.Changed("internet") && f.Changed("no-internet"):
				return usageErr("--internet and --no-internet are contradictory: give one")
			case f.Changed("internet"):
				online = &internet
			case f.Changed("no-internet"):
				v := !noInternet
				online = &v
			}
			change := online != nil || len(allowOut) > 0 || len(denyOut) > 0 || networkFile != ""
			var body json.RawMessage
			if change {
				var err error
				if body, err = buildNetworkUpdate(networkFile, online, allowOut, denyOut); err != nil {
					return err
				}
			}
			cl, _, err := a.client()
			if err != nil {
				return err
			}
			if !change {
				n, err := cl.Network(a.ctx, id)
				if err != nil {
					return err
				}
				if a.json() {
					a.emit(n)
					return nil
				}
				printNetwork(a, n)
				return nil
			}
			if ingressOnlyNetwork(body) {
				// Only public access or the request-host setting: the API leaves the
				// outbound policy as it is, so there is nothing removed to warn about.
				ws, err := cl.UpdateNetwork(a.ctx, id, body)
				if err != nil {
					return explainNetworkError(err)
				}
				return a.reportNetworkUpdate(id, ws)
			}
			before, beforeErr := cl.Network(a.ctx, id)
			if beforeErr != nil {
				fmt.Fprintln(a.stderr, "anona-compute: warning: this replaces the sandbox's whole network policy; settings you do not pass are removed")
			}
			ws, err := cl.UpdateNetwork(a.ctx, id, body)
			if err != nil {
				return explainNetworkError(err)
			}
			if beforeErr == nil {
				a.warnNetworkDrops(cl, id, before, body)
			}
			return a.reportNetworkUpdate(id, ws)
		},
	}
	f := c.Flags()
	f.BoolVar(&internet, "internet", false, "give the sandbox internet access")
	f.BoolVar(&noInternet, "no-internet", false, "take the sandbox's internet access away")
	f.StringArrayVar(&allowOut, "allow-out", nil, "host or address the sandbox may reach (repeatable); with --no-internet this is the allow-list: a host name on HTTPS (plain HTTP only if no rule denies, limits, adds a credential or names another host), an address on every port")
	f.StringArrayVar(&denyOut, "deny-out", nil, "IPv4 address or CIDR the sandbox may not reach (repeatable)")
	f.StringVar(&networkFile, "network-file", "", "JSON network policy (\"-\" reads stdin); replaces the flags above")
	return c
}

// reportNetworkUpdate prints the API's warnings on stderr and the result.
func (a *app) reportNetworkUpdate(id string, ws []string) error {
	for _, w := range ws {
		fmt.Fprintf(a.stderr, "anona-compute: warning: %s\n", w)
	}
	if a.json() {
		if ws == nil {
			ws = []string{}
		}
		a.emit(map[string]any{"sandbox_id": id, "status": "updated", "warnings": ws})
		return nil
	}
	a.printf("network policy of %s updated\n", id)
	return nil
}

// ingressOnlyNetwork reports whether body holds only allowPublicTraffic and
// maskRequestHost (either spelling), which the API takes as no change to the
// outbound policy. {} is a full replacement.
func ingressOnlyNetwork(body json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil || len(m) == 0 {
		return false
	}
	for k := range m {
		switch k {
		case "allowPublicTraffic", "allow_public_traffic", "maskRequestHost", "mask_request_host":
		default:
			return false
		}
	}
	return true
}

// buildNetworkUpdate is the flat body of a network update. --network-file is
// read and checked exactly as create's is (buildNetwork); the flags build the
// keys the API reads.
func buildNetworkUpdate(file string, internet *bool, allowOut, denyOut []string) (json.RawMessage, error) {
	if file != "" {
		if internet != nil || len(denyOut) > 0 || len(allowOut) > 0 {
			return nil, usageErr("--network-file replaces the whole network document; do not combine it with --internet, --no-internet, --allow-out or --deny-out")
		}
		return buildNetwork(file, allowOut, nil)
	}
	doc := struct {
		Internet *bool    `json:"allow_internet_access,omitempty"`
		AllowOut []string `json:"allowOut,omitempty"`
		DenyOut  []string `json:"denyOut,omitempty"`
	}{Internet: internet, AllowOut: allowOut, DenyOut: denyOut}
	b, err := json.Marshal(doc)
	return json.RawMessage(b), err
}

// explainNetworkError adds a plain-words reading to the refusals an update can
// get; the gateway's own message stays first.
func explainNetworkError(err error) error {
	if api.CodeOf(err) == "network_setting_fixed" {
		return fmt.Errorf("%w\nLeave allowPublicTraffic and maskRequestHost out of the --network-file to change only what the sandbox may reach.", err)
	}
	if api.StatusOf(err) != 403 {
		return err
	}
	switch api.CodeOf(err) {
	case "network_scope_required":
		return fmt.Errorf("%w\nThis update opens the sandbox's network wider than it is now, and this API key does not have the sandboxes:network scope. "+
			"Narrowing is always allowed. To widen it, use a key with that scope (or full access), or sign in with `anona-compute login`.", err)
	case "network_ceiling":
		return explainCeiling(err, ceilingUpdate)
	}
	return err
}

// ceilingPath is what reached past the team's network ceiling, which decides
// what the hint can tell the caller to narrow.
type ceilingPath int

const (
	ceilingUpdate       ceilingPath = iota // network update: the policy given
	ceilingCreate                          // create or run: the network flags given
	ceilingFromSnapshot                    // create --from-snapshot: the snapshot's own policy
	ceilingFork                            // fork: the parent's policy, which forks keep
)

// explainCeiling adds a plain-words reading to a 403 network_ceiling and
// leaves every other error as it is. The refusal is the team's policy, not
// the credential (it exits 1, not 3), and what can be narrowed depends on
// where the reach came from.
func explainCeiling(err error, path ceilingPath) error {
	if api.StatusOf(err) != 403 || api.CodeOf(err) != "network_ceiling" {
		return err
	}
	const admin = "Ask an owner or admin to change the team's network settings"
	var hint string
	switch path {
	case ceilingCreate:
		hint = "Your team's network settings are a ceiling, and this sandbox's network settings reach past them. " +
			admin + ", or ask for less (fewer --allow-out hosts, --no-internet, or no --tailscale)."
	case ceilingFromSnapshot:
		hint = "Your team's network settings are a ceiling, and this snapshot keeps the network settings of the sandbox it was taken of, which reach past them. " +
			admin + ", or create the sandbox from a template instead."
	case ceilingFork:
		hint = "Your team's network settings are a ceiling, and a fork keeps its parent's network settings, which reach past them. " +
			admin + ", or narrow the parent's network first (anona-compute network PARENT_ID)."
	default:
		hint = "Your team's network settings are a ceiling, and this policy reaches past them. " +
			admin + ", or ask for less here."
	}
	return fmt.Errorf("%w\n%s", err, hint)
}

func printNetwork(a *app, n *api.EffectiveNetwork) {
	p := n.Policy
	internet := "off"
	if p.AllowInternetAccess {
		internet = "on"
	}
	a.printf("sandbox:   %s\n", n.SandboxID)
	a.printf("internet:  %s\n", internet)
	a.printf("allow-out: %s\n", listOrNone(p.AllowOut))
	a.printf("deny-out:  %s\n", listOrNone(p.DenyOut))
	var hosts []string
	for _, r := range p.Rules {
		hosts = append(hosts, ruleLabel(r))
	}
	a.printf("rules:     %s\n", listOrNone(hosts))
	a.printf("source:    %s (%s plan)\n", n.Source, n.Tier)
}

func listOrNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func ruleLabel(r api.NetworkRule) string {
	h := r.Match.Host
	if h == "" {
		h = r.Match.SNI
	}
	if h == "" {
		h = r.Name
	}
	return h
}

// warnNetworkDrops tells the user, on stderr, which settings the update
// removed, since an update replaces the whole policy. It compares the policy
// before the update with the one the API reports after it, so entries the
// platform keeps on its own (its DNS resolvers, and the deny-all that comes
// with --no-internet) are never named. If the policy cannot be read again it
// falls back to comparing against what was sent, which can name those
// entries. It never fails the command.
func (a *app) warnNetworkDrops(cl *api.Client, id string, before *api.EffectiveNetwork, body json.RawMessage) {
	var allowOut, denyOut, rules []string
	if after, err := cl.Network(a.ctx, id); err == nil {
		allowOut, denyOut = after.Policy.AllowOut, after.Policy.DenyOut
		for _, r := range after.Policy.Rules {
			rules = append(rules, ruleLabel(r))
		}
	} else {
		var sent struct {
			AllowOut []string          `json:"allowOut"`
			DenyOut  []string          `json:"denyOut"`
			Rules    []api.NetworkRule `json:"rules"`
		}
		_ = json.Unmarshal(body, &sent)
		allowOut, denyOut = sent.AllowOut, sent.DenyOut
		for _, r := range sent.Rules {
			rules = append(rules, ruleLabel(r))
		}
	}
	var beforeRules []string
	for _, r := range before.Policy.Rules {
		beforeRules = append(beforeRules, ruleLabel(r))
	}
	var parts []string
	if d := missingFrom(before.Policy.AllowOut, allowOut); len(d) > 0 {
		parts = append(parts, fmt.Sprintf("allowOut [%s]", strings.Join(d, ", ")))
	}
	if d := missingFrom(before.Policy.DenyOut, denyOut); len(d) > 0 {
		parts = append(parts, fmt.Sprintf("denyOut [%s]", strings.Join(d, ", ")))
	}
	if d := missingFrom(beforeRules, rules); len(d) > 0 {
		parts = append(parts, fmt.Sprintf("rules [%s]", strings.Join(d, ", ")))
	}
	if len(parts) > 0 {
		fmt.Fprintf(a.stderr, "anona-compute: warning: removed %s (an update replaces the whole policy)\n", strings.Join(parts, "; "))
	}
}

// missingFrom returns the entries of have that are not in keep.
func missingFrom(have, keep []string) []string {
	in := make(map[string]bool, len(keep))
	for _, k := range keep {
		in[k] = true
	}
	var out []string
	for _, h := range have {
		if !in[h] {
			out = append(out, h)
		}
	}
	return out
}
