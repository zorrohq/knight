package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/harness"
	"github.com/prnsh/knight/internal/prompts"
)

// minDiskBytes is the free-space floor doctor requires in the data dir's
// filesystem (spec 41: 500 MiB).
const minDiskBytes = 500 * 1024 * 1024

// doctorCheck is one row of the `knight doctor` report. A failing Required
// check makes doctor exit 1; optional checks are informational.
type doctorCheck struct {
	Name     string
	Required bool
	Run      func(ctx context.Context) (detail string, err error)
}

// newDoctorCmd implements `knight doctor`.
func newDoctorCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the knight setup (token, harnesses, git, prompts, disk)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if runDoctorChecks(cmd.Context(), cmd.OutOrStdout(), buildDoctorChecks(a)) {
				return &exitError{code: 1}
			}
			return nil
		},
	}
}

// runDoctorChecks executes checks in order, printing one ✓/✗ line each, and
// reports whether any Required check failed.
func runDoctorChecks(ctx context.Context, w io.Writer, checks []doctorCheck) (requiredFailed bool) {
	for _, c := range checks {
		detail, err := c.Run(ctx)
		switch {
		case err == nil:
			line := "✓ " + c.Name
			if detail != "" {
				line += " — " + detail
			}
			fmt.Fprintln(w, line)
		case c.Required:
			requiredFailed = true
			fmt.Fprintf(w, "✗ %s — %v\n", c.Name, err)
		default:
			fmt.Fprintf(w, "✗ %s (optional) — %v\n", c.Name, err)
		}
	}
	return requiredFailed
}

// buildDoctorChecks assembles the real check set from the app's paths and
// config. Config/env load problems degrade the dependent checks rather than
// aborting the run — doctor's whole job is reporting what is broken.
func buildDoctorChecks(a *app) []doctorCheck {
	paths := a.paths()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg, cfgWarnings, cfgErr := config.Load(paths)
	if cfg == nil {
		cfg = &config.Config{Harness: "claude"}
	}
	env, envErr := config.LoadEnv(paths)
	if env == nil {
		env = config.Env{}
	}

	checks := []doctorCheck{
		{
			Name:     "data directory",
			Required: true,
			Run: func(ctx context.Context) (string, error) {
				if _, err := os.Stat(paths.DataDir); err != nil {
					return "", fmt.Errorf("%s is not accessible — run 'knight init' to create it: %v", paths.DataDir, err)
				}
				if warnings := config.CheckPermissions(paths); len(warnings) > 0 {
					return "", fmt.Errorf("%s", strings.Join(warnings, "; "))
				}
				return paths.DataDir, nil
			},
		},
		{
			Name:     "config",
			Required: true,
			Run: func(ctx context.Context) (string, error) {
				if cfgErr != nil {
					return "", cfgErr
				}
				if envErr != nil {
					return "", envErr
				}
				if len(cfgWarnings) > 0 {
					return "valid, with warnings: " + strings.Join(cfgWarnings, "; "), nil
				}
				return "valid", nil
			},
		},
		{
			Name:     "github token",
			Required: true,
			Run: func(ctx context.Context) (string, error) {
				token := env.GitHubToken()
				if token == "" {
					return "", fmt.Errorf("GITHUB_TOKEN is not set — run 'knight init' or add it to %s", paths.EnvFile())
				}
				ghc := gh.New(token, quiet)
				user, err := ghc.AuthenticatedUser(ctx)
				if err != nil {
					return "", fmt.Errorf("token rejected: %v — create a PAT with the repo scope and run 'knight init'", err)
				}
				detail := "user " + user
				if scopes, err := ghc.TokenScopes(ctx); err == nil {
					if len(scopes) > 0 && !hasScope(scopes, "repo") {
						detail += " (WARNING: missing the repo scope — pushes and PRs will fail)"
					} else if len(scopes) > 0 {
						detail += ", scopes: " + strings.Join(scopes, ",")
					}
				}
				if remaining, reset, err := ghc.RateLimit(ctx); err == nil {
					detail += fmt.Sprintf(", rate remaining %d (resets %s)", remaining, reset.Format("15:04:05"))
				}
				return detail, nil
			},
		},
	}

	// Both harnesses are checked; only the configured one is required.
	for _, name := range harness.Names() {
		name := name
		configured := cfg.Harness == name
		checkName := "harness " + name
		if configured {
			checkName += " (configured)"
		}
		checks = append(checks, doctorCheck{
			Name:     checkName,
			Required: configured,
			Run: func(ctx context.Context) (string, error) {
				hn, err := newHarness(name, quiet)
				if err != nil {
					return "", err
				}
				if err := hn.Available(); err != nil {
					return "", err
				}
				return "available", nil
			},
		})
	}

	if cfg.Harness == "pi" {
		checks = append(checks, doctorCheck{
			Name:     "pi provider key",
			Required: false,
			Run: func(ctx context.Context) (string, error) {
				if cfg.Provider == "" {
					return "", fmt.Errorf("no provider configured — run 'knight config set provider <openai|anthropic|google-genai>'")
				}
				key, err := env.ProviderKey(cfg.Provider)
				if err != nil {
					return "", err
				}
				if key == "" {
					return "", fmt.Errorf("no API key for provider %q in %s — run 'knight init' to add it", cfg.Provider, paths.EnvFile())
				}
				return cfg.Provider + " key present", nil
			},
		})
	}

	checks = append(checks,
		doctorCheck{
			Name:     "git >= 2.40",
			Required: true,
			Run:      checkGitVersion,
		},
		doctorCheck{
			Name:     "repository",
			Required: false, // informational: knight runs fine outside a repo for config/jobs commands
			Run: func(ctx context.Context) (string, error) {
				cwd, err := os.Getwd()
				if err != nil {
					return "", err
				}
				inf, err := config.DetectRepo(ctx, cwd)
				if err != nil {
					return "", err
				}
				return inf.Repo + " (" + inf.Dir + ")", nil
			},
		},
		doctorCheck{
			Name:     "prompt templates",
			Required: true,
			Run: func(ctx context.Context) (string, error) {
				st := prompts.NewStore(paths.PromptsDir())
				for _, name := range prompts.Names() {
					if _, err := st.Render(name, map[string]any{}); err != nil {
						return "", err
					}
				}
				return fmt.Sprintf("%d templates render", len(prompts.Names())), nil
			},
		},
		doctorCheck{
			Name:     "disk space",
			Required: true,
			Run: func(ctx context.Context) (string, error) {
				free, err := freeDiskBytes(paths.DataDir)
				if err != nil {
					return "", fmt.Errorf("checking free space for %s: %v", paths.DataDir, err)
				}
				if free < minDiskBytes {
					return "", fmt.Errorf("only %d MiB free at %s — knight needs at least 500 MiB for worktrees and logs", free/(1024*1024), paths.DataDir)
				}
				return fmt.Sprintf("%d MiB free", free/(1024*1024)), nil
			},
		},
	)

	return checks
}

func hasScope(scopes []string, want string) bool {
	for _, s := range scopes {
		if s == want {
			return true
		}
	}
	return false
}

var gitVersionPattern = regexp.MustCompile(`(\d+)\.(\d+)`)

// checkGitVersion verifies git is on PATH and at least 2.40.
func checkGitVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "--version").Output()
	if err != nil {
		return "", fmt.Errorf("git is not runnable: %v — install git >= 2.40", err)
	}
	raw := strings.TrimSpace(string(out))

	m := gitVersionPattern.FindStringSubmatch(raw)
	if m == nil {
		return "", fmt.Errorf("could not parse %q — install git >= 2.40", raw)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 40) {
		return "", fmt.Errorf("%s is too old — install git >= 2.40", raw)
	}
	return raw, nil
}

// freeDiskBytes returns the available bytes on the filesystem containing
// dir, walking up to the nearest existing parent when dir doesn't exist yet.
func freeDiskBytes(dir string) (uint64, error) {
	probe := dir
	for {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs(probe, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
