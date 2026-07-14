package cli

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/harness"
	"github.com/prnsh/knight/internal/prompts"
)

// newInitCmd implements `knight init` — the interactive setup wizard.
func newInitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Interactive setup: harness, GitHub token, trigger keyword",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !stdinIsTerminal() {
				return fmt.Errorf("knight init requires an interactive terminal — configure non-interactively with 'knight config set <key> <value>' and by writing GITHUB_TOKEN to %s", a.paths().EnvFile())
			}
			return runInitWizard(cmd, a)
		},
	}
}

// runInitWizard walks the huh forms: harness → GitHub PAT (validated) →
// model/provider → keyword, plan mode, git author → save everything.
func runInitWizard(cmd *cobra.Command, a *app) error {
	ctx := cmd.Context()
	paths := a.paths()
	out := cmd.OutOrStdout()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg, warnings, err := config.Load(paths)
	if err != nil {
		return err
	}
	printWarnings(cmd.ErrOrStderr(), warnings)
	env, err := config.LoadEnv(paths)
	if err != nil {
		return err
	}

	// 1. Harness, with live availability in the option labels.
	harnessOpts := make([]huh.Option[string], 0, len(harness.Names()))
	for _, name := range harness.Names() {
		label := name
		hn, err := newHarness(name, quiet)
		if err == nil {
			if aErr := hn.Available(); aErr == nil {
				label += " (available)"
			} else {
				label += " (not available)"
			}
		}
		harnessOpts = append(harnessOpts, huh.NewOption(label, name))
	}
	selectedHarness := cfg.Harness
	if err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Coding harness").
			Description("The agent binary knight runs in each job's worktree.").
			Options(harnessOpts...).
			Value(&selectedHarness),
	)).Run(); err != nil {
		return err
	}
	cfg.Harness = selectedHarness

	// 2. GitHub PAT — validated online, then persisted to .env.
	token := env.GitHubToken()
	tokenTitle := "GitHub personal access token"
	if token != "" {
		tokenTitle += " (blank keeps the current one)"
	}
	var newToken string
	if err := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title(tokenTitle).
			Description("Needs the repo scope; create one at github.com/settings/tokens.").
			EchoMode(huh.EchoModePassword).
			Value(&newToken),
	)).Run(); err != nil {
		return err
	}
	if strings.TrimSpace(newToken) != "" {
		token = strings.TrimSpace(newToken)
	}
	if token == "" {
		return fmt.Errorf("a GitHub token is required — create a PAT with the repo scope and rerun 'knight init'")
	}
	ghc := gh.New(token, quiet)
	user, err := ghc.AuthenticatedUser(ctx)
	if err != nil {
		return fmt.Errorf("validating GitHub token: %w — check the token (and your network) and rerun 'knight init'", err)
	}
	fmt.Fprintf(out, "token OK — authenticated as %s\n", user)
	if scopes, err := ghc.TokenScopes(ctx); err == nil && len(scopes) > 0 && !hasScope(scopes, "repo") {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: the token is missing the repo scope — pushing branches and opening PRs will fail")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	if err := config.SaveEnv(paths, "GITHUB_TOKEN", token); err != nil {
		return err
	}

	// 3. Harness-specific model settings.
	if cfg.Harness == "pi" {
		provider := cfg.Provider
		if provider == "" {
			provider = "openai"
		}
		model := cfg.Model
		if err := huh.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title("LLM provider (pi)").
				Options(
					huh.NewOption("openai", "openai"),
					huh.NewOption("anthropic", "anthropic"),
					huh.NewOption("google-genai", "google-genai"),
				).
				Value(&provider),
			huh.NewInput().
				Title("Model id").
				Description("The model pi runs with (e.g. gpt-5, claude-sonnet-4-5).").
				Value(&model),
		)).Run(); err != nil {
			return err
		}
		cfg.Provider = provider
		cfg.Model = strings.TrimSpace(model)

		var apiKey string
		if err := huh.NewForm(huh.NewGroup(
			huh.NewInput().
				Title(fmt.Sprintf("%s API key (blank keeps the current one)", provider)).
				EchoMode(huh.EchoModePassword).
				Value(&apiKey),
		)).Run(); err != nil {
			return err
		}
		if strings.TrimSpace(apiKey) != "" {
			envVar := map[string]string{
				"openai":       "OPENAI_API_KEY",
				"anthropic":    "ANTHROPIC_API_KEY",
				"google-genai": "GOOGLE_API_KEY",
			}[provider]
			if err := config.SaveEnv(paths, envVar, strings.TrimSpace(apiKey)); err != nil {
				return err
			}
		}
	} else {
		model := cfg.Model
		if err := huh.NewForm(huh.NewGroup(
			huh.NewInput().
				Title("Claude model (optional)").
				Description("Blank uses your Claude default.").
				Value(&model),
		)).Run(); err != nil {
			return err
		}
		cfg.Model = strings.TrimSpace(model)
	}

	// 4. Trigger keyword, plan mode, git author.
	keyword := cfg.TriggerKeyword
	planMode := cfg.PlanMode
	gitName := cfg.GitUserName
	gitEmail := cfg.GitUserEmail
	if err := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Trigger keyword").
			Description("Mentioning this in an issue or comment triggers knight.").
			Value(&keyword),
		huh.NewConfirm().
			Title("Plan mode by default?").
			Description("Post a plan for confirmation before implementing.").
			Value(&planMode),
		huh.NewInput().Title("Git author name").Value(&gitName),
		huh.NewInput().Title("Git author email").Value(&gitEmail),
	)).Run(); err != nil {
		return err
	}
	if strings.TrimSpace(keyword) != "" {
		cfg.TriggerKeyword = strings.TrimSpace(keyword)
	}
	cfg.PlanMode = planMode
	if strings.TrimSpace(gitName) != "" {
		cfg.GitUserName = strings.TrimSpace(gitName)
	}
	if strings.TrimSpace(gitEmail) != "" {
		cfg.GitUserEmail = strings.TrimSpace(gitEmail)
	}

	// 5. Persist and materialize.
	if err := config.Save(paths, cfg); err != nil {
		return err
	}
	if err := prompts.NewStore(paths.PromptsDir()).Ensure(); err != nil {
		return err
	}

	fmt.Fprintf(out, "\nknight is configured (data dir: %s).\n\nNext steps:\n  cd <your repo> && knight watch\n", paths.DataDir)
	return nil
}
