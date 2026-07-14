package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/core"
)

// logsPollInterval is the -f tail poll period (spec 41: 200 ms).
const logsPollInterval = 200 * time.Millisecond

// newLogsCmd implements `knight logs` — print (or follow) a job's per-job
// event log (<data>/logs/jobs/<id>.jsonl).
func newLogsCmd(a *app) *cobra.Command {
	var follow bool

	cmd := &cobra.Command{
		Use:   "logs <job-id>",
		Short: "Print a job's event log (prefix-matched id; -f to follow)",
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

			path := filepath.Join(a.paths().JobLogsDir(), job.ID+".jsonl")
			offset, err := printLogFile(cmd.OutOrStdout(), path, 0)
			if err != nil {
				return err
			}

			if !follow {
				return nil
			}

			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()

			ticker := time.NewTicker(logsPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
					offset, err = printLogFile(cmd.OutOrStdout(), path, offset)
					if err != nil {
						return err
					}
					current, err := st.GetJob(context.Background(), job.ID)
					if err != nil {
						return err
					}
					if isTerminalStatus(current.Status) {
						// One last read so nothing written just before the
						// terminal transition is missed.
						if _, err := printLogFile(cmd.OutOrStdout(), path, offset); err != nil {
							return err
						}
						return nil
					}
				}
			}
		},
	}

	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "follow the log until the job reaches a terminal state")
	return cmd
}

// printLogFile writes the file's contents from offset onward to w and
// returns the new offset. A file that doesn't exist yet yields offset
// unchanged (the job may not have produced any events).
func printLogFile(w io.Writer, path string, offset int64) (int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return offset, nil
	}
	if err != nil {
		return offset, fmt.Errorf("opening job log %s: %w", path, err)
	}
	defer f.Close()

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return offset, fmt.Errorf("seeking job log %s: %w", path, err)
	}
	n, err := io.Copy(w, f)
	if err != nil {
		return offset + n, fmt.Errorf("reading job log %s: %w", path, err)
	}
	return offset + n, nil
}

func isTerminalStatus(s core.JobStatus) bool {
	switch s {
	case core.StatusCompleted, core.StatusFailed, core.StatusCancelled:
		return true
	}
	return false
}
