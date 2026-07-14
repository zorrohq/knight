# Spec 41 — `cmd/knight` + `internal/cli` — REV 2

Cobra command tree for the run-in-repo flow. Persistent flags: `--verbose` (debug
slog to stderr), `--data-dir` (overrides KNIGHT_DATA_DIR), `--headless` (watch only,
but registered on root for simplicity? no — on watch). Depends on config, store, gh,
prompts, harness, gitops, watch, tui (wave 5a — until it lands, `watch` runs
headless-only and prints "TUI arrives in a later wave" when not --headless; factor
so 5a fills one function `runTUI(engine, deps) error`).

`cmd/knight/main.go` → `cli.Execute(version.Version)`. Bare `knight` → help.

## Commands

### `knight init` — huh wizard (global, run anywhere)
1. Harness select (claude / pi) with availability shown (harness.New(name).Available()).
2. GitHub PAT (password input) → validate via gh.AuthenticatedUser + TokenScopes
   (warn when `repo` scope missing) → SaveEnv GITHUB_TOKEN.
3. If pi: provider select + model input + provider API key → .env.
   If claude: optional model input (blank = your Claude default).
4. Trigger keyword (default @knight), plan mode toggle, git author name/email.
5. Save config, EnsureDirs, prompts.Ensure(); print next steps
   (`cd <your repo> && knight watch`).
Non-TTY stdin → error pointing at `knight config set`.

### `knight watch` — THE main command (in a repo)
1. `config.DetectRepo(cwd)` (clear errors when not a repo / no origin / non-github).
2. Preflight: config loads (print warnings); GITHUB_TOKEN present; harness
   Available(); for pi: provider/model/key present (warn); prompts.Ensure().
3. Build Deps (factor `BuildDeps(paths, cfg, env, repoInfo) (watch.Deps, error)` —
   testable), engine.Start.
4. Default: hand engine to `runTUI` (wave 5a). `--headless`: print one line per
   Notification (`15:04:05 job=abc123 stage message`) until SIGINT/SIGTERM →
   engine.Stop.
Flags: `--headless`, `--harness <name>` (override config), `--plan/--no-plan`
(override PlanMode), `--keyword <kw>`.

### `knight run <#issue|issue-number|"instructions"> [instructions…]` (in a repo)
One-shot manual trigger THROUGH a temporary engine: detect repo, build deps, start
engine with polling PAUSED, Trigger(issueNumber, instructions), stream notifications
headless-style until the job reaches a terminal state, engine.Stop, exit 0/1 by job
status. Forms: `knight run 42 fix the login bug` (issue-scoped),
`knight run "add a README badge"` (repo-level, issue 0).

### `knight jobs [--status s] [--limit n]` — read-only store: table id(8) ·
repo#issue · status · mode · attempts · age · PR. Works anywhere (all repos'
jobs; `--repo owner/name` filter; inside a repo defaults to that repo).

### `knight logs <job-id> [-f]` — print per-job log file (prefix match on id via
store); `-f` tails the file (poll 200 ms) until the job is terminal.

### `knight cancel <job-id>` / `retry <job-id>` — store-direct: cancel only works
for PENDING jobs from outside the watch process (CancelPendingJob); running jobs
must be cancelled from the watch TUI (message explains this). retry uses
RetryFailedJob.

### `knight config get|set|show` — as rev 1 (dot notation, redaction, .env key
presence, permission warnings).

### `knight prompts list|edit <name>|reset <name>|path <name>`
list: names + Modified marker; edit: open Path(name) in $EDITOR (fallback vi;
non-TTY → print path); reset: confirm then Reset; path: print path.

### `knight doctor`
✓/✗ checks + remediation: data dir + perms; config valid; GITHUB_TOKEN +
AuthenticatedUser + scopes + rate; harness Available (both, marking the configured
one); pi: provider key present; git ≥ 2.40; in-a-repo check (DetectRepo on cwd —
informational when not); prompts parse (Render each with zero data); disk ≥ 500 MiB.
Exit 1 on any ✗ of a required check.

### `knight version`

## Required tests

- Command registration snapshot (names + short descriptions exist).
- `run` argument parsing table (number, #number, bare instructions, number+text).
- config/prompts commands against real packages in temp data dir (EDITOR=true for
  edit test, or assert path printing on non-TTY).
- watch preflight failures: not a repo; missing token; unavailable harness (fake) —
  each error mentions its remediation.
- BuildDeps assembles with valid fixture config (no network — gh constructed but
  unused; harness = fake via an injectable factory var).
- doctor: table-driven with injected check funcs.
- No test requires network, claude, pi, or a TTY.
