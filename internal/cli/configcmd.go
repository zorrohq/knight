package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
)

// envKeys are the secret keys `config show` reports the presence of (never
// the values).
var envKeys = []string{"GITHUB_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GOOGLE_API_KEY"}

// newConfigCmd implements `knight config get|set|show`.
func newConfigCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Get, set, and show knight configuration",
	}

	get := &cobra.Command{
		Use:   "get <key>",
		Short: "Print one config value",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, warnings, err := config.Load(a.paths())
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)

			v, err := config.Get(cfg, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), v)
			return nil
		},
	}

	set := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set one config value",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := a.paths()
			cfg, warnings, err := config.Load(paths)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)

			if err := config.Set(cfg, args[0], args[1]); err != nil {
				return err
			}
			if err := paths.EnsureDirs(); err != nil {
				return err
			}
			if err := config.Save(paths, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s = %s\n", args[0], args[1])
			return nil
		},
	}

	show := &cobra.Command{
		Use:   "show",
		Short: "Print the full config (redacted), .env key presence, and permission warnings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := a.paths()
			cfg, warnings, err := config.Load(paths)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)

			// Redaction is mandatory for any config dump (spec 00).
			data, err := json.MarshalIndent(config.Redact(cfg), "", "  ")
			if err != nil {
				return fmt.Errorf("rendering config: %w", err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "# %s\n%s\n", paths.ConfigFile(), data)

			env, err := config.LoadEnv(paths)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "\n# %s\n", paths.EnvFile())
			for _, key := range envKeys {
				state := "not set"
				if env[key] != "" {
					state = "present"
				}
				fmt.Fprintf(out, "%s: %s\n", key, state)
			}

			printWarnings(cmd.ErrOrStderr(), config.CheckPermissions(paths))
			return nil
		},
	}

	cmd.AddCommand(get, set, show)
	return cmd
}
