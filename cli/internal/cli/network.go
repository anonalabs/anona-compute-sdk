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

An update replaces the whole policy: whatever the flags leave out is cleared,
including header rules a vault binding added, unless the new policy repeats
them. The one exception is the internet setting: without --internet or
--no-internet the sandbox keeps its current one. --network-file is a flat JSON
document (allowOut, denyOut, allow_internet_access, rules) and cannot be
combined with the other flags.

An update reads the policy before and after it, and prints a warning on stderr
naming any allow-out, deny-out or rule entries it removed. Entries the platform
keeps on its own, such as its DNS resolvers, are not named. The warning does
not change stdout, --json or the exit code.

Opening the network wider than it is now (internet on, a new allowed host, a
dropped deny entry) needs an API key with the sandboxes:network scope, or a
dashboard login; narrowing needs only access to the sandbox. A team that has
made its network settings a ceiling also refuses a policy past them.`,
		Args: exactArgs(1, "SANDBOX_ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if internet && noInternet {
				return usageErr("--internet and --no-internet exclude each other")
			}
			change := internet || noInternet || len(allowOut) > 0 || len(denyOut) > 0 || networkFile != ""
			var body json.RawMessage
			if change {
				var err error
				if body, err = buildNetworkUpdate(networkFile, internet, noInternet, allowOut, denyOut); err != nil {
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
		},
	}
	f := c.Flags()
	f.BoolVar(&internet, "internet", false, "give the sandbox internet access")
	f.BoolVar(&noInternet, "no-internet", false, "take the sandbox's internet access away")
	f.StringArrayVar(&allowOut, "allow-out", nil, "host or address the sandbox may reach (repeatable); with --no-internet this is the allow-list: a host name on ports 80 and 443 only, an address on every port")
	f.StringArrayVar(&denyOut, "deny-out", nil, "IPv4 address or CIDR the sandbox may not reach (repeatable)")
	f.StringVar(&networkFile, "network-file", "", "JSON network policy (\"-\" reads stdin); replaces the flags above")
	return c
}

// buildNetworkUpdate is the flat body of a network update. --network-file is
// read and checked exactly as create's is (buildNetwork); the flags build the
// keys the API reads.
func buildNetworkUpdate(file string, internet, noInternet bool, allowOut, denyOut []string) (json.RawMessage, error) {
	if file != "" {
		if internet || noInternet || len(denyOut) > 0 || len(allowOut) > 0 {
			return nil, usageErr("--network-file replaces the whole network document; do not combine it with --internet, --no-internet, --allow-out or --deny-out")
		}
		return buildNetwork(file, allowOut, nil)
	}
	doc := struct {
		Internet *bool    `json:"allow_internet_access,omitempty"`
		AllowOut []string `json:"allowOut,omitempty"`
		DenyOut  []string `json:"denyOut,omitempty"`
	}{AllowOut: allowOut, DenyOut: denyOut}
	switch {
	case internet:
		t := true
		doc.Internet = &t
	case noInternet:
		f := false
		doc.Internet = &f
	}
	b, err := json.Marshal(doc)
	return json.RawMessage(b), err
}

// explainNetworkError adds a plain-words reading to the two 403s an update can
// get; the gateway's own message stays first.
func explainNetworkError(err error) error {
	if api.StatusOf(err) != 403 {
		return err
	}
	switch api.CodeOf(err) {
	case "network_scope_required":
		return fmt.Errorf("%w\nThis update opens the sandbox's network wider than it is now, and this API key does not have the sandboxes:network scope. "+
			"Narrowing is always allowed. To widen it, use a key with that scope (or full access), or sign in with `anona-compute login`.", err)
	case "network_ceiling":
		return fmt.Errorf("%w\nYour team's network settings are a ceiling, and this policy reaches past them. "+
			"Ask an owner or admin to change the team's network settings, or ask for less here.", err)
	}
	return err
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
