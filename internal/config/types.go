package config

// Config is the non-secret, on-disk configuration (config.json). Secrets
// live separately in .env — see Env. REV 2: knight now runs inside a single
// repo (detected via DetectRepo), so there is no Docker section and no
// per-repository watch list — every field here applies globally to the one
// repo being watched.
type Config struct {
	TriggerKeyword      string `json:"trigger_keyword"`       // default "@knight"
	PollIntervalSeconds int    `json:"poll_interval_seconds"` // default 30, min 10
	Concurrency         int    `json:"concurrency"`           // default 1, min 1, max 4

	Harness          string   `json:"harness"`            // "claude"|"pi", default "claude"
	HarnessExtraArgs []string `json:"harness_extra_args"` // appended to harness cmdline
	Model            string   `json:"model"`              // harness model ("" = harness default)

	// pi-only LLM settings (also used for commit messages):
	Provider              string  `json:"provider"`                // openai|anthropic|google-genai|""
	ModelLow              string  `json:"model_low"`               // commit msgs; "" = Model
	Temperature           float64 `json:"temperature"`             // default 0
	MaxSteps              int     `json:"max_steps"`               // default 25
	CommandTimeoutSeconds int     `json:"command_timeout_seconds"` // default 300

	JobTimeoutMinutes int    `json:"job_timeout_minutes"` // default 140
	MaxAttempts       int    `json:"max_attempts"`        // default 2 (1 retry)
	PlanMode          bool   `json:"plan_mode"`           // default false
	BaseBranch        string `json:"base_branch"`         // "" = origin default branch

	GitUserName  string `json:"git_user_name"`  // default "Knight Bot"
	GitUserEmail string `json:"git_user_email"` // default "knight@users.noreply.github.com"
	BotName      string `json:"bot_name"`       // default "knight[bot]" (co-author trailer)
	BotEmail     string `json:"bot_email"`      // default "knight@users.noreply.github.com"
}

// defaultConfig returns a fully-populated Config with every documented
// default applied. Load starts from this and merges the on-disk JSON over
// it, so any field absent from config.json keeps its default.
func defaultConfig() *Config {
	return &Config{
		TriggerKeyword:        "@knight",
		PollIntervalSeconds:   30,
		Concurrency:           1,
		Harness:               "claude",
		HarnessExtraArgs:      nil,
		Model:                 "",
		Provider:              "",
		ModelLow:              "",
		Temperature:           0,
		MaxSteps:              25,
		CommandTimeoutSeconds: 300,
		JobTimeoutMinutes:     140,
		MaxAttempts:           2,
		PlanMode:              false,
		BaseBranch:            "",
		GitUserName:           "Knight Bot",
		GitUserEmail:          "knight@users.noreply.github.com",
		BotName:               "knight[bot]",
		BotEmail:              "knight@users.noreply.github.com",
	}
}
