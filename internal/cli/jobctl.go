package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/core"
)

// newCancelCmd implements `knight cancel` — store-direct cancellation of a
// PENDING job. Running jobs belong to the watch process and must be
// cancelled from its TUI.
func newCancelCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <job-id>",
		Short: "Cancel a pending job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore(a)
			if err != nil {
				return err
			}
			defer st.Close()

			job, err := resolveJob(cmd, st, args[0])
			if err != nil {
				return err
			}

			if job.Status == core.StatusRunning {
				return fmt.Errorf("job %s is running — running jobs can only be cancelled from the watch TUI (press c on the job), because the CLI has no handle on the watch process", job.ID[:8])
			}
			if err := st.CancelPendingJob(cmd.Context(), job.ID); err != nil {
				return fmt.Errorf("%w — only pending jobs can be cancelled from the CLI", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "cancelled job %s\n", job.ID[:8])
			return nil
		},
	}
}

// newRetryCmd implements `knight retry` — store-direct requeue of a failed
// job.
func newRetryCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "retry <job-id>",
		Short: "Requeue a failed job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore(a)
			if err != nil {
				return err
			}
			defer st.Close()

			job, err := resolveJob(cmd, st, args[0])
			if err != nil {
				return err
			}

			if _, err := st.RetryFailedJob(cmd.Context(), job.ID); err != nil {
				return fmt.Errorf("%w — only failed jobs can be retried", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "requeued job %s — a running 'knight watch' will pick it up\n", job.ID[:8])
			return nil
		},
	}
}
