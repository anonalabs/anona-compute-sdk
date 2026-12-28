package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/config"
)

func newVersionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the CLI version",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.json() {
				a.emit(map[string]string{"version": a.version})
				return nil
			}
			fmt.Fprintln(a.stdout, a.version)
			return nil
		},
	}
}

func newConfigCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Read and write profile settings",
		Long: `Read and write settings of the selected profile (--profile, default "default").

Keys: ` + strings.Join(config.Keys, ", ") + `. The file is written with mode 0600.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	profileName := func() string {
		if a.profile != "" {
			return a.profile
		}
		if p := a.getenv("ANONA_COMPUTE_PROFILE"); p != "" {
			return p
		}
		return config.DefaultProfile
	}
	var reveal bool
	get := &cobra.Command{
		Use:   "get KEY",
		Short: "Print one setting (api_key is masked unless --reveal)",
		Args:  exactArgs(1, "KEY"),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := a.configPath()
			if err != nil {
				return err
			}
			f, err := a.loadConfig(path)
			if err != nil {
				return err
			}
			v, err := f.Profiles[profileName()].Get(args[0])
			if err != nil {
				return &exitError{code: ExitUsage, err: err}
			}
			if args[0] == "api_key" && !reveal {
				v = maskKey(v)
			}
			if a.json() {
				a.emit(map[string]string{"profile": profileName(), "key": args[0], "value": v})
				return nil
			}
			fmt.Fprintln(a.stdout, v)
			return nil
		},
	}
	get.Flags().BoolVar(&reveal, "reveal", false, "print the API key itself instead of a masked one")
	c.AddCommand(get)
	c.AddCommand(&cobra.Command{
		Use:   "set KEY VALUE",
		Short: "Change one setting",
		Args:  exactArgs(2, "KEY VALUE"),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := a.configPath()
			if err != nil {
				return err
			}
			f, err := a.loadConfig(path)
			if err != nil {
				return err
			}
			if args[0] == "api_key" && !savedKeyRE.MatchString(args[1]) {
				return usageErr("%s", savedKeyFormatMsg)
			}
			p := f.Profiles[profileName()]
			if err := p.Set(args[0], args[1]); err != nil {
				return &exitError{code: ExitUsage, err: err}
			}
			f.Profiles[profileName()] = p
			if err := config.Save(path, f); err != nil {
				return err
			}
			if a.json() {
				a.emit(map[string]string{"profile": profileName(), "key": args[0], "status": "set"})
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List every profile and its settings (API keys are masked)",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := a.configPath()
			if err != nil {
				return err
			}
			f, err := a.loadConfig(path)
			if err != nil {
				return err
			}
			var profiles []map[string]any
			for _, name := range f.ProfileNames() {
				p := f.Profiles[name]
				p.APIKey = maskKey(p.APIKey)
				if a.json() {
					// Every key config.Keys lists, so a new setting cannot be
					// left out of the JSON again (web_url was).
					row := map[string]any{"profile": name}
					for _, k := range config.Keys {
						row[k], _ = p.Get(k)
					}
					profiles = append(profiles, row)
					continue
				}
				fmt.Fprintf(a.stdout, "[%s]\n", name)
				for _, k := range config.Keys {
					v, _ := p.Get(k)
					if v != "" {
						fmt.Fprintf(a.stdout, "  %s = %s\n", k, v)
					}
				}
			}
			if a.json() {
				emitList(a, profiles)
			}
			return nil
		},
	})
	return c
}

// maskKey hides all of a key but its ac_/e2b_ prefix and last four characters,
// the part the dashboard shows too.
func maskKey(k string) string {
	if len(k) <= 8 {
		return strings.Repeat("*", len(k))
	}
	n := 4
	if strings.HasPrefix(k, "ac_") {
		n = 3
	}
	return k[:n] + strings.Repeat("*", len(k)-n-4) + k[len(k)-4:]
}

type notBuiltSpec struct {
	use, short, needs string
}

// Commands from the plan whose server side does not exist yet. They print a
// clear message and exit 1 instead of pretending to work.
var notBuilt = []notBuiltSpec{
	// GET /v1/billing returns four plan limits (sandboxes at once, vCPU,
	// memory and disk per sandbox), to owners and admins only; no endpoint returns the
	// rest (vCPU at once, keys, templates, paused sandboxes, rates per minute).
	{"limits", "Show plan limits and usage", "an endpoint that returns every plan limit; `anona-compute usage --billing` prints the four GET /v1/billing has, and https://compute.anonalabs.com/docs/concepts/limits lists them all"},
	{"push", "Push a git working tree into a sandbox", "a git-aware upload, which the CLI does not have yet; to copy files into a sandbox today, use `anona-compute scp` or the MCP `write_file` tool"},
}

// newKeysCmd points at the dashboard: API keys are created and revoked there,
// not from the CLI.
func newKeysCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "keys",
		Short: "Manage API keys (in the dashboard)",
		Long: `API keys are created and revoked in the dashboard, on the Keys page. The
CLI does not manage keys, and an API key cannot create keys. This command
prints the dashboard address and exits 1.`,
		Args:               cobra.ArbitraryArgs,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		RunE: func(cmd *cobra.Command, args []string) error {
			web := "the dashboard"
			if s, err := a.settings(); err == nil && s.WebURL != "" {
				web = s.WebURL
			}
			return &exitError{code: ExitError, err: fmt.Errorf("API keys are managed in the dashboard, not the CLI: open %s and choose Keys", web)}
		},
	}
}

func newNotBuiltCmd(nb notBuiltSpec) *cobra.Command {
	return &cobra.Command{
		Use:                nb.use,
		Short:              nb.short + " (not available yet)",
		Args:               cobra.ArbitraryArgs,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		RunE: func(cmd *cobra.Command, args []string) error {
			return &exitError{code: ExitError, err: fmt.Errorf("`anona-compute %s` is not available yet: it needs %s", nb.use, nb.needs)}
		},
	}
}
