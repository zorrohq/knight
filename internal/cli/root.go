// Package cli implements the knight cobra commands, including the init
// wizard and doctor diagnostics.
package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/harness"
)

// Injectable factory seams (spec 41 "Required tests": BuildDeps / preflight /
// doctor run against fakes without harness binaries or a TTY). Production
// code never reassigns these.
var (
	// newHarness constructs a core.Harness by name.
	newHarness = harness.New

	// stdinIsTerminal reports whether stdin is an interactive terminal.
	// Overridden in tests to exercise both TTY and non-TTY paths.
	stdinIsTerminal = func() bool {
		fi, err := os.Stdin.Stat()
		if err != nil {
			return false
		}
		return fi.Mode()&os.ModeCharDevice != 0
	}
)

// exitError carries a specific process exit code up through cobra without
// printing an additional error message (the command has already reported).
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("exit code %d", e.code) }

// app holds the state shared by every command: persistent flag values and
// the base logger. Commands derive their data paths from it so --data-dir
// and KNIGHT_DATA_DIR are honored everywhere.
type app struct {
	dataDir string // --data-dir override; "" = KNIGHT_DATA_DIR / ~/.knight
	verbose bool   // --verbose: debug-level stderr logging

	logger *slog.Logger // base logger (stderr), built in PersistentPreRun
}

// paths resolves the data directory: --data-dir wins, then KNIGHT_DATA_DIR,
// then ~/.knight (via config.DefaultPaths).
func (a *app) paths() config.Paths {
	if a.dataDir != "" {
		return config.Paths{DataDir: a.dataDir}
	}
	return config.DefaultPaths()
}

// stderrLevel is the log level for the base stderr handler.
func (a *app) stderrLevel() slog.Level {
	if a.verbose {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// Execute runs the knight CLI and returns the process exit code.
func Execute(version string) int {
	root := newRootCmd(version)
	if err := root.Execute(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	return 0
}

// newRootCmd builds the full knight command tree.
func newRootCmd(version string) *cobra.Command {
	a := &app{}

	root := &cobra.Command{
		Use:           "knight",
		Short:         "Knight — autonomous GitHub coding agent",
		Long:          "Knight watches a GitHub repository for trigger comments and runs a coding\nharness (claude or pi) on your machine to plan, implement, and open PRs.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			a.logger = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: a.stderrLevel()}))
		},
	}

	root.PersistentFlags().BoolVar(&a.verbose, "verbose", false, "enable debug logging to stderr")
	root.PersistentFlags().StringVar(&a.dataDir, "data-dir", "", "override the knight data directory (default: $KNIGHT_DATA_DIR or ~/.knight)")

	root.AddCommand(
		newInitCmd(a),
		newWatchCmd(a),
		newRunCmd(a),
		newJobsCmd(a),
		newLogsCmd(a),
		newCancelCmd(a),
		newRetryCmd(a),
		newConfigCmd(a),
		newPromptsCmd(a),
		newDoctorCmd(a),
		newVersionCmd(version),
	)

	return root
}

// newVersionCmd implements `knight version`.
func newVersionCmd(version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the knight version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "knight %s\n", version)
		},
	}
}

// printWarnings writes each warning as a "warning: …" line.
func printWarnings(w io.Writer, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintf(w, "warning: %s\n", warning)
	}
}
