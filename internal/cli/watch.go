package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/gitops"
	"github.com/prnsh/knight/internal/llm"
	"github.com/prnsh/knight/internal/poller"
	"github.com/prnsh/knight/internal/prompts"
	"github.com/prnsh/knight/internal/store"
	"github.com/prnsh/knight/internal/tui"
	"github.com/prnsh/knight/internal/watch"
)

// newWatchCmd implements `knight watch` — the main command: poll the repo
// knight is invoked inside and run triggered jobs, fronted by the TUI (or
// plain log lines with --headless).
func newWatchCmd(a *app) *cobra.Command {
	var (
		headless    bool
		harnessName string
		planOn      bool
		planOff     bool
		keyword     string
	)

	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Watch the current repository and run triggered jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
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

			if harnessName != "" {
				if err := config.Set(cfg, "harness", harnessName); err != nil {
					return err
				}
			}
			if planOn && planOff {
				return fmt.Errorf("--plan and --no-plan are mutually exclusive")
			}
			if planOn {
				cfg.PlanMode = true
			}
			if planOff {
				cfg.PlanMode = false
			}
			if keyword != "" {
				cfg.TriggerKeyword = keyword
			}

			env, err := config.LoadEnv(paths)
			if err != nil {
				return err
			}

			if err := preflight(paths, cfg, env, cmd.ErrOrStderr()); err != nil {
				return err
			}

			logger, closer, err := watchLogger(a, paths, cmd.ErrOrStderr(), !headless)
			if err != nil {
				return err
			}
			defer closer.Close()

			deps, err := BuildDeps(paths, cfg, env, repoInf, logger)
			if err != nil {
				return err
			}
			defer deps.Store.Close()

			engine := watch.New(deps)
			if err := engine.Start(ctx); err != nil {
				return err
			}

			if headless {
				fmt.Fprintf(cmd.OutOrStdout(), "watching %s (harness %s, keyword %q) — Ctrl-C to stop\n",
					repoInf.Repo, cfg.Harness, cfg.TriggerKeyword)
				streamNotifications(ctx, cmd.OutOrStdout(), engine.Notifications(), nil)
				return engine.Stop(context.Background())
			}

			// TUI mode: Run blocks until the user quits; stop the engine after.
			b := tui.NewBackend(engine, deps.Store, paths)
			runErr := tui.Run(b)
			if err := engine.Stop(context.Background()); err != nil {
				logger.Warn("stopping watch engine", slog.String("error", err.Error()))
			}
			return runErr
		},
	}

	cmd.Flags().BoolVar(&headless, "headless", false, "run without the TUI, printing one line per job event")
	cmd.Flags().StringVar(&harnessName, "harness", "", "override the configured harness (claude|pi)")
	cmd.Flags().BoolVar(&planOn, "plan", false, "enable plan mode for this session")
	cmd.Flags().BoolVar(&planOff, "no-plan", false, "disable plan mode for this session")
	cmd.Flags().StringVar(&keyword, "keyword", "", "override the trigger keyword")

	return cmd
}

// preflight validates everything watch/run need before the engine starts:
// the GitHub token, harness availability, pi provider settings (warnings),
// the on-disk layout, and the prompt templates. Every error carries a
// remediation hint.
func preflight(paths config.Paths, cfg *config.Config, env config.Env, warn io.Writer) error {
	if env.GitHubToken() == "" {
		return fmt.Errorf("GITHUB_TOKEN is not set — run 'knight init' or add GITHUB_TOKEN to %s", paths.EnvFile())
	}

	hn, err := newHarness(cfg.Harness, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return err
	}
	if err := hn.Available(); err != nil {
		return fmt.Errorf("harness %q is not available: %w — install it, or switch with 'knight config set harness <claude|pi>'", cfg.Harness, err)
	}

	if cfg.Harness == "pi" {
		if cfg.Provider == "" {
			fmt.Fprintln(warn, "warning: harness is \"pi\" but no provider is configured — run 'knight config set provider <openai|anthropic|google-genai>'")
		} else {
			if cfg.Model == "" {
				fmt.Fprintln(warn, "warning: harness is \"pi\" but no model is configured — run 'knight config set model <model-id>'")
			}
			if key, err := env.ProviderKey(cfg.Provider); err == nil && key == "" {
				fmt.Fprintf(warn, "warning: no API key for provider %q in %s — run 'knight init' to add it\n", cfg.Provider, paths.EnvFile())
			}
		}
	}

	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	if err := prompts.NewStore(paths.PromptsDir()).Ensure(); err != nil {
		return err
	}
	return nil
}

// BuildDeps assembles the fully-wired watch.Deps for repoInf: store, GitHub
// client, poller, harness, prompts, provisioner, and finalizer (with the
// LLM-backed commit-message service). On error nothing is left open.
func BuildDeps(paths config.Paths, cfg *config.Config, env config.Env, repoInf config.RepoInfo, logger *slog.Logger) (watch.Deps, error) {
	st, err := store.Open(paths.DBFile(), logger)
	if err != nil {
		return watch.Deps{}, err
	}

	hn, err := newHarness(cfg.Harness, logger)
	if err != nil {
		_ = st.Close()
		return watch.Deps{}, err
	}

	ghc := gh.New(env.GitHubToken(), logger)
	src := poller.New(ghc, st, repoInf.Repo, cfg.TriggerKeyword, logger)
	pst := prompts.NewStore(paths.PromptsDir())

	// docs/core.md data layout: sandboxes/<repo-key>/<issue-slug>.
	worktreesRoot := filepath.Join(paths.SandboxesDir(), store.Slug(repoInf.Repo))
	prov := gitops.NewProvisioner(repoInf.Dir, worktreesRoot, logger)

	// Commit messages use the low-tier model (model_low, falling back to
	// model) with the configured pi provider; without a provider the service
	// falls back to deterministic messages.
	resolve := func(repo string) (provider, model, apiKey string, temperature float64) {
		if cfg.Provider == "" {
			return "", "", "", 0
		}
		key, err := env.ProviderKey(cfg.Provider)
		if err != nil {
			key = ""
		}
		model = cfg.ModelLow
		if model == "" {
			model = cfg.Model
		}
		return cfg.Provider, model, key, cfg.Temperature
	}
	commits := llm.NewCommitMessageService(llm.New(logger), resolve, logger)
	fin := gitops.NewFinalizer(ghc, commits, st, logger)

	return watch.Deps{
		Cfg:     cfg,
		Env:     env,
		Paths:   paths,
		RepoInf: repoInf,
		Store:   st,
		GH:      ghc,
		Source:  src,
		Harness: hn,
		Prompts: pst,
		Prov:    prov,
		Fin:     fin,
		Logger:  logger,
	}, nil
}

// streamNotifications prints one line per engine notification
// ("15:04:05 job=abc12345 stage message") until ctx is cancelled or, when
// done is non-nil, until done returns true for a notification.
func streamNotifications(ctx context.Context, w io.Writer, ch <-chan watch.Notification, done func(watch.Notification) bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-ch:
			printNotification(w, n)
			if done != nil && done(n) {
				return
			}
		}
	}
}

func printNotification(w io.Writer, n watch.Notification) {
	id := n.JobID
	if len(id) > 8 {
		id = id[:8]
	}
	line := fmt.Sprintf("%s job=%s %s", n.Time.Format("15:04:05"), id, n.Stage)
	if n.Message != "" {
		line += " " + n.Message
	}
	fmt.Fprintln(w, line)
}
