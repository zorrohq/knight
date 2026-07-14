package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/watch"
)

// newRunCmd implements `knight run` — a one-shot manual trigger through a
// temporary engine with polling paused.
func newRunCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   `run <#issue|issue-number|"instructions"> [instructions…]`,
		Short: "Run one job now (manual trigger) and stream its progress",
		Long: `Run a single job against the current repository without starting watch mode.

Forms:
  knight run 42 fix the login bug     issue-scoped with instructions
  knight run #42                      issue-scoped (default instructions)
  knight run "add a README badge"     repo-level task (no issue)`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			issue, instructions, err := parseRunArgs(args)
			if err != nil {
				return err
			}
			if instructions == "" {
				// Bare issue number: the issue context is the task.
				instructions = "Please address this issue."
			}

			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()

			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("getting working directory: %w", err)
			}
			repoInf, err := config.DetectRepo(ctx, cwd)
			if err != nil {
				return err
			}

			paths := a.paths()
			cfg, warnings, err := config.Load(paths)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)

			env, err := config.LoadEnv(paths)
			if err != nil {
				return err
			}
			if err := preflight(paths, cfg, env, cmd.ErrOrStderr()); err != nil {
				return err
			}

			logger, closer, err := watchLogger(a, paths, cmd.ErrOrStderr(), false)
			if err != nil {
				return err
			}
			defer closer.Close()

			// Temporary engine with polling effectively disabled: the poll
			// ticker is pushed out beyond any plausible run duration, and the
			// eager initial poll is skipped by starting the engine paused
			// (Pause gates both polling and dispatch, so it is lifted again
			// before Trigger so the manual job can dispatch).
			cfg.PollIntervalSeconds = int((24 * time.Hour).Seconds())

			deps, err := BuildDeps(paths, cfg, env, repoInf, logger)
			if err != nil {
				return err
			}
			defer deps.Store.Close()

			engine := watch.New(deps)
			engine.Pause()
			if err := engine.Start(ctx); err != nil {
				return err
			}
			engine.Resume()

			job, err := engine.Trigger(ctx, issue, instructions)
			if err != nil {
				_ = engine.Stop(context.Background())
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "triggered job %s (%s#%d)\n", job.ID[:8], repoInf.Repo, issue)

			var final watch.Notification
			streamNotifications(ctx, cmd.OutOrStdout(), engine.Notifications(), func(n watch.Notification) bool {
				if n.JobID == job.ID && terminalStage(n.Stage) {
					final = n
					return true
				}
				return false
			})

			if err := engine.Stop(context.Background()); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			}

			if ctx.Err() != nil && final.Stage == "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "interrupted before the job finished")
				return &exitError{code: 1}
			}

			done, err := deps.Store.GetJob(context.Background(), job.ID)
			if err != nil {
				return fmt.Errorf("reading final job state: %w", err)
			}
			switch done.Status {
			case core.StatusCompleted:
				fmt.Fprintf(cmd.OutOrStdout(), "job %s completed", job.ID[:8])
				if done.PRURL != "" {
					fmt.Fprintf(cmd.OutOrStdout(), " — %s", done.PRURL)
				}
				fmt.Fprintln(cmd.OutOrStdout())
				return nil
			default:
				fmt.Fprintf(cmd.OutOrStdout(), "job %s %s", job.ID[:8], done.Status)
				if done.LastError != "" {
					fmt.Fprintf(cmd.OutOrStdout(), " — %s", done.LastError)
				}
				fmt.Fprintln(cmd.OutOrStdout())
				return &exitError{code: 1}
			}
		},
	}
	return cmd
}

// parseRunArgs interprets `knight run` arguments: a leading issue number
// (with optional "#") scopes the job to that issue; everything else is the
// instruction text. With no leading number the whole argument list is a
// repo-level instruction (issue 0).
func parseRunArgs(args []string) (issue int, instructions string, err error) {
	if len(args) == 0 {
		return 0, "", fmt.Errorf("run requires an issue number or instructions — see 'knight run --help'")
	}

	first := strings.TrimPrefix(args[0], "#")
	if n, convErr := strconv.Atoi(first); convErr == nil {
		if n <= 0 {
			return 0, "", fmt.Errorf("invalid issue number %q — must be a positive integer", args[0])
		}
		return n, strings.TrimSpace(strings.Join(args[1:], " ")), nil
	}

	instructions = strings.TrimSpace(strings.Join(args, " "))
	if instructions == "" {
		return 0, "", fmt.Errorf("instructions are empty — pass an issue number or a task description")
	}
	return 0, instructions, nil
}

// terminalStage reports whether a notification stage marks a terminal job
// status transition.
func terminalStage(stage string) bool {
	switch stage {
	case "status:" + string(core.StatusCompleted),
		"status:" + string(core.StatusFailed),
		"status:" + string(core.StatusCancelled):
		return true
	}
	return false
}
