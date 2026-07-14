package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/prompts"
)

// newPromptsCmd implements `knight prompts list|edit|reset|path`.
func newPromptsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prompts",
		Short: "Manage the editable prompt templates",
	}

	pstore := func() *prompts.Store { return prompts.NewStore(a.paths().PromptsDir()) }

	list := &cobra.Command{
		Use:   "list",
		Short: "List prompt templates (with a Modified marker)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			infos, err := pstore().List()
			if err != nil {
				return err
			}
			for _, info := range infos {
				marker := ""
				if info.Modified {
					marker = "  (modified)"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%-20s %s%s\n", info.Name, info.Path, marker)
			}
			return nil
		},
	}

	edit := &cobra.Command{
		Use:   "edit <name>",
		Short: "Open a prompt template in $EDITOR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st := pstore()
			path, err := st.Path(args[0])
			if err != nil {
				return err
			}
			// Materialize the template so the editor opens the real content.
			if err := st.Ensure(); err != nil {
				return err
			}

			if !stdinIsTerminal() {
				fmt.Fprintln(cmd.OutOrStdout(), path)
				fmt.Fprintln(cmd.ErrOrStderr(), "stdin is not a terminal — open the printed path in your editor")
				return nil
			}

			editor := os.Getenv("EDITOR")
			if editor == "" {
				editor = "vi"
			}
			ed := exec.CommandContext(cmd.Context(), editor, path)
			ed.Stdin = os.Stdin
			ed.Stdout = os.Stdout
			ed.Stderr = os.Stderr
			if err := ed.Run(); err != nil {
				return fmt.Errorf("running editor %q on %s: %w — set $EDITOR to a working editor", editor, path, err)
			}
			return nil
		},
	}

	reset := &cobra.Command{
		Use:   "reset <name>",
		Short: "Reset a prompt template to the embedded default",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st := pstore()
			path, err := st.Path(args[0])
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Reset %s to the embedded default? This discards your edits to %s. [y/N]: ", args[0], path)
			line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			answer := strings.ToLower(strings.TrimSpace(line))
			if answer != "y" && answer != "yes" {
				fmt.Fprintln(cmd.OutOrStdout(), "aborted")
				return nil
			}

			if err := st.Reset(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "reset %s\n", args[0])
			return nil
		},
	}

	path := &cobra.Command{
		Use:   "path <name>",
		Short: "Print a prompt template's file path",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := pstore().Path(args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), p)
			return nil
		},
	}

	cmd.AddCommand(list, edit, reset, path)
	return cmd
}
