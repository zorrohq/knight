package cli

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
)

// newJobsCmd implements `knight jobs` — a read-only view of the job queue.
func newJobsCmd(a *app) *cobra.Command {
	var (
		status string
		limit  int
		repo   string
	)

	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "List jobs (inside a repo: that repo's jobs by default)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if status != "" && !validStatus(status) {
				return fmt.Errorf("invalid status %q — valid statuses: pending, running, completed, failed, cancelled", status)
			}

			// Inside a repo, default the filter to that repo; anywhere else,
			// show every repo's jobs.
			if repo == "" {
				if cwd, err := os.Getwd(); err == nil {
					if inf, err := config.DetectRepo(cmd.Context(), cwd); err == nil {
						repo = inf.Repo
					}
				}
			}

			st, err := openStore(a)
			if err != nil {
				return err
			}
			defer st.Close()

			jobs, err := st.ListJobs(cmd.Context(), store.JobFilter{
				Status: core.JobStatus(status),
				Repo:   repo,
				Limit:  limit,
			})
			if err != nil {
				return err
			}
			if len(jobs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no jobs found")
				return nil
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tREPO#ISSUE\tSTATUS\tMODE\tATTEMPTS\tAGE\tPR")
			now := time.Now()
			for _, j := range jobs {
				id := j.ID
				if len(id) > 8 {
					id = id[:8]
				}
				mode := string(j.Mode)
				if mode == "" {
					mode = "-"
				}
				pr := j.PRURL
				if pr == "" {
					pr = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d/%d\t%s\t%s\n",
					id, j.IssueID, j.Status, mode, j.Attempts, j.MaxAttempts, age(now, j.CreatedAt), pr)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVar(&status, "status", "", "filter by status (pending|running|completed|failed|cancelled)")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum number of jobs to list")
	cmd.Flags().StringVar(&repo, "repo", "", "filter by repository (owner/name)")

	return cmd
}

// openStore opens the SQLite store with a quiet logger (CLI reads shouldn't
// emit migration info lines).
func openStore(a *app) (*store.Store, error) {
	logger := a.logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	return store.Open(a.paths().DBFile(), logger)
}

func validStatus(s string) bool {
	switch core.JobStatus(s) {
	case core.StatusPending, core.StatusRunning, core.StatusCompleted, core.StatusFailed, core.StatusCancelled:
		return true
	}
	return false
}

// age renders a compact humanized duration since t ("42s", "5m", "3h", "2d").
func age(now time.Time, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// resolveJob finds the single job whose ID starts with prefix.
func resolveJob(cmd *cobra.Command, st *store.Store, prefix string) (core.Job, error) {
	if job, err := st.GetJob(cmd.Context(), prefix); err == nil {
		return job, nil
	}

	jobs, err := st.ListJobs(cmd.Context(), store.JobFilter{Limit: 1000})
	if err != nil {
		return core.Job{}, err
	}
	var matches []core.Job
	for _, j := range jobs {
		if strings.HasPrefix(j.ID, prefix) {
			matches = append(matches, j)
		}
	}
	switch len(matches) {
	case 0:
		return core.Job{}, fmt.Errorf("no job found with id prefix %q — run 'knight jobs' to list jobs", prefix)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, 0, len(matches))
		for _, j := range matches {
			ids = append(ids, j.ID[:8])
		}
		return core.Job{}, fmt.Errorf("job id prefix %q is ambiguous (matches %s) — use more characters", prefix, strings.Join(ids, ", "))
	}
}
