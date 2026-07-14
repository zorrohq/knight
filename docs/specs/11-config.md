# Spec 11 — `internal/config` — REV 2

REV 2 delta over the implemented rev 1 package: the Docker section and the
`repositories` watch-list are REMOVED (knight now runs inside a repo); harness
selection and prompt/permission knobs are ADDED. Paths gain prompts dir. Everything
not mentioned here (atomic writes, .env merge semantics, permissions, dot-notation
machinery, redaction, warnings-vs-errors split) stays exactly as implemented.

## Paths — changes

- ADD `func (p Paths) PromptsDir() string  // <data>/prompts`
- `EnsureDirs` also creates PromptsDir.
- `SandboxesDir`, `SessionsDir`, `LogsDir`, `JobLogsDir`, `DBFile`, `ConfigFile`,
  `EnvFile` unchanged. REMOVE `SocketFile` and `PIDFile` (no daemon).

## Config schema — REV 2 (full replacement)

```go
type Config struct {
	TriggerKeyword        string  `json:"trigger_keyword"`         // default "@knight"
	PollIntervalSeconds   int     `json:"poll_interval_seconds"`   // default 30, min 10
	Concurrency           int     `json:"concurrency"`             // default 1, min 1, max 4
	Harness               string  `json:"harness"`                 // "claude"|"pi", default "claude"
	HarnessExtraArgs      []string `json:"harness_extra_args"`     // appended to harness cmdline
	Model                 string  `json:"model"`                   // harness model ("" = harness default)
	// pi-only LLM settings (also used for commit messages):
	Provider              string  `json:"provider"`                // openai|anthropic|google-genai|""
	ModelLow              string  `json:"model_low"`               // commit msgs; "" = Model
	Temperature           float64 `json:"temperature"`             // default 0
	MaxSteps              int     `json:"max_steps"`               // default 25
	CommandTimeoutSeconds int     `json:"command_timeout_seconds"` // default 300
	JobTimeoutMinutes     int     `json:"job_timeout_minutes"`     // default 140
	MaxAttempts           int     `json:"max_attempts"`            // default 2
	PlanMode              bool    `json:"plan_mode"`               // default false
	BaseBranch            string  `json:"base_branch"`             // "" = origin default branch
	GitUserName           string  `json:"git_user_name"`           // default "Knight Bot"
	GitUserEmail          string  `json:"git_user_email"`          // default "knight@users.noreply.github.com"
	BotName               string  `json:"bot_name"`                // default "knight[bot]"
	BotEmail              string  `json:"bot_email"`               // default "knight@users.noreply.github.com"
}
```

Validation deltas: `harness` must be "claude" or "pi" (hard error otherwise);
`concurrency` max drops to 4; provider rules unchanged but provider may be "" even
when harness is pi IF commit-message generation should fall back (warning, not
error). RepoConfig, DockerConfig, `ResolveRepo`, `WatchedRepos`, and the
`repositories.…` dot-path special case are DELETED (dot-notation now only handles
flat fields + string-slice values for `harness_extra_args` as comma-separated).

`Resolved` is replaced by direct field access on Config (no per-repo overrides in
REV 2). Keep `Redact`, `LoadEnv`, `SaveEnv`, `GitHubToken`, `ProviderKey`,
`CheckPermissions` unchanged.

## Repo detection (NEW — this package owns it)

```go
type RepoInfo struct {
	Dir    string // git toplevel
	Repo   string // "owner/name" parsed from origin URL
	Remote string // raw origin URL
}
func DetectRepo(ctx context.Context, dir string) (RepoInfo, error)
// git -C dir rev-parse --show-toplevel  (error: "not a git repository — run knight
// inside the repo you want to watch");
// git -C dir remote get-url origin (error with hint to add an origin remote);
// parse owner/name from https, ssh (git@github.com:o/r.git) and http forms;
// non-github hosts → error "only github.com remotes are supported".
```

## Required test deltas

- Update existing tests for removed/added fields (harness validation incl. bad value;
  extra-args comma coercion via Set; PromptsDir in EnsureDirs).
- DetectRepo: real `git init` fixtures in t.TempDir with each origin URL form
  (https with/without .git, ssh, http), no-origin error, not-a-repo error,
  non-github error.
- All rev 1 tests for untouched behavior must keep passing.
