# Knight

Knight is an autonomous background coding agent driven entirely by GitHub. Comment
`@knight <task>` on an issue in a repo Knight is watching, and it creates a git
worktree, runs a coding harness (`claude` or `pi`) directly on your machine, commits,
pushes, opens a pull request, and replies on the issue — no server, no webhooks, no
Docker, no Redis.

## Install

Build from source (this repo, `client/`):

```sh
go build -o bin/knight ./cmd/knight
```

Or, once published, `go install github.com/prnsh/knight/cmd/knight@latest`. A
release binary distribution is also planned — check the repo's releases page.

## Prerequisites

- **git ≥ 2.40** on `PATH`.
- **A GitHub personal access token** with `repo` scope, for the repository(s) you
  want Knight to watch.
- **A coding harness**: `claude` (Claude Code CLI) and/or `pi` on `PATH`. `knight
  doctor` reports which are available.
- For `pi`: a provider API key (OpenAI, Anthropic, or Google Gemini) in
  `~/.knight/.env`.

## Quick start

```sh
knight init                 # wizard: harness, GitHub token, keyword, plan mode, git identity
cd your-repo                # any local clone with a github.com "origin" remote
knight watch                # starts polling + the TUI dashboard
```

Then, on an issue in that repo, comment:

```
@knight add a health-check endpoint
```

Watch the TUI (or `knight watch --headless` for plain log lines) as Knight reacts
with 👀, does the work in an isolated worktree, and opens a PR. Review the PR like
any other.

## Command reference

Derived from the spec'd CLI surface (`docs/specs/41-cli.md`); `internal/cli` is the
implementation of this surface.

| Command | What it does |
|---|---|
| `knight init` | Interactive wizard: harness selection, GitHub token (validated + scope-checked), provider key (pi), trigger keyword, plan mode, git author identity. Writes `config.json` and `.env`. |
| `knight watch` | The main command. Run inside a repo. Detects `owner/repo` from the `origin` remote, preflights config/token/harness, starts the engine (poll loop + job workers), and hands off to the TUI (or `--headless` for log-line output). Flags: `--headless`, `--harness <name>`, `--plan`/`--no-plan`, `--keyword <kw>`. |
| `knight run <#issue\|issue-number\|"instructions"> [instructions…]` | One-shot manual trigger: starts a temporary engine with polling paused, triggers a single job, streams progress to completion, exits 0/1 by job status. |
| `knight jobs [--status s] [--limit n] [--repo owner/name]` | Read-only job table: id, repo#issue, status, mode, attempts, age, PR link. |
| `knight logs <job-id> [-f]` | Prints (or tails, `-f`) a job's per-run log file. |
| `knight cancel <job-id>` | Cancels a *pending* job. Running jobs must be cancelled from the watch TUI. |
| `knight retry <job-id>` | Requeues a failed job. |
| `knight config get\|set\|show` | Dot-notation config access, with secret redaction and `.env` key presence/permission warnings. |
| `knight prompts list\|edit <name>\|reset <name>\|path <name>` | Inspect/edit/reset the editable prompt templates. |
| `knight doctor` | Environment checks (data dir, config, token/scopes/rate limit, harness availability, git version, prompt template validity, disk space) with ✓/✗ and remediation hints. |
| `knight version` | Prints the build version. |

## Config reference

Non-secret settings live in `~/.knight/config.json` (override the data directory
with `KNIGHT_DATA_DIR`); secrets live in `~/.knight/.env`. Set values with `knight
config set <dot.path> <value>` or by hand-editing the JSON.

| Key | Default | Meaning |
|---|---|---|
| `trigger_keyword` | `@knight` | Substring that must appear (case-insensitive) in an issue/comment to trigger a job. |
| `poll_interval_seconds` | `30` (min `10`) | How often Knight polls GitHub for new issues/comments. |
| `concurrency` | `1` (max `4`) | Number of jobs run in parallel. |
| `harness` | `claude` | `claude` or `pi`. |
| `harness_extra_args` | `[]` | Extra args appended to the harness command line. |
| `model` | `""` | Harness model override; `""` uses the harness's own default. |
| `provider` | `""` | `pi`-only LLM provider: `openai`, `anthropic`, or `google-genai`. Also used for commit-message generation. |
| `model_low` | `""` | Cheaper model for commit messages; `""` falls back to `model`. |
| `temperature` | `0` | `pi`-only sampling temperature. |
| `max_steps` | `25` | `pi`-only iteration budget (also informs the harness timeout). |
| `command_timeout_seconds` | `300` | `pi`-only per-command timeout. |
| `job_timeout_minutes` | `140` | Hard wall-clock budget per job. |
| `max_attempts` | `2` | Attempts before a job is left `failed` (1 automatic retry). |
| `plan_mode` | `false` | When true, jobs default to PLAN mode unless overridden per-comment. |
| `base_branch` | `""` | Base branch for new work; `""` uses the repo's default branch. |
| `git_user_name` / `git_user_email` | `Knight Bot` / `knight@users.noreply.github.com` | Local `git config user.*` used for commits in the worktree. |
| `bot_name` / `bot_email` | `knight[bot]` / `knight@users.noreply.github.com` | Co-author trailer on commits and PR attribution. |

`GITHUB_TOKEN` and, for `pi`, `OPENAI_API_KEY`/`ANTHROPIC_API_KEY`/`GOOGLE_API_KEY`
live in `~/.knight/.env` (0600), never in `config.json`.

## Prompts and templates

Knight builds every harness prompt from editable Go templates materialized at
`~/.knight/prompts/*.md` on first run (`knight prompts list` to see them, `knight
prompts edit <name>` to open one in `$EDITOR`, `knight prompts reset <name>` to
restore the embedded default):

| Template | Used for |
|---|---|
| `system` | The preamble for a fresh implement run: working environment, task-execution rules, coding standards, and (on a continuation) a note that prior conversation context already exists. |
| `plan` | The preamble for a PLAN-mode run: same working-environment framing, instructing the harness to write only `PLAN.md`. |
| `continuation` | The *entire* prompt for a continuation run (session already exists) — no system preamble, since the harness's own session already has that context. |
| `followup` | A queued self-review message sent after the main task (implement runs only; plan mode skips it). |
| `claude-orchestrator` | Appended to `system`/`plan` only when `harness = claude`: instructs Claude to act as an orchestrator (subagents) for larger tasks. |

## Plan mode

Knight can produce a plan for review before touching any code. Resolution priority,
checked per triggering comment:

1. `@knight CONFIRM` with a pending plan on the issue → implement that approved plan.
2. `@knight NO-PLAN` / `NOPLAN` → implement directly, skipping planning.
3. A pending plan already exists (sticky) → refine the plan instead of starting a
   new one.
4. `@knight PLAN ...`, or `plan_mode: true` in config → produce a plan.
5. Otherwise → implement directly.

A plan run never commits, pushes, or opens a PR — it writes `PLAN.md` in a scratch
worktree, posts the plan as an issue comment ending "Reply with `@knight CONFIRM` to
start implementation.", and tears the worktree down.

## Harness notes

- **`claude`** runs the Claude Code CLI as a subprocess, inheriting your existing
  `claude` authentication, configuration, and skills — no API key needed in
  `.env`. Knight also appends orchestrator/subagent instructions to the prompt so
  Claude can delegate multi-part tasks.
- **`pi`** needs a provider API key (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, or
  `GOOGLE_API_KEY`) in `~/.knight/.env`, plus `provider`/`model` set in config.
- Both harnesses run directly on the host (no containers, no Docker) inside a git
  worktree Knight prepares under `~/.knight/sandboxes`.
- `knight doctor` reports which harness(es) are available on `PATH` and marks the
  configured one.

## Data directory

Everything Knight persists lives under `~/.knight` by default; override with the
`KNIGHT_DATA_DIR` environment variable (used heavily by Knight's own tests, and
useful if you want to run more than one independent Knight instance on a machine).

```
~/.knight/
  config.json                          non-secret config (atomic writes)
  .env                                  secrets: GITHUB_TOKEN (+ pi provider keys), 0600
  knight.db                             SQLite job queue / dedup / branches / sessions / audit
  prompts/*.md                          editable prompt templates
  sessions/<issue-slug>.jsonl           per-issue harness session state (5 MiB cap)
  sandboxes/<issue-slug>/               per-issue git worktrees off your local clone
  logs/jobs/<job-id>.jsonl              per-job event log (TUI / `knight logs` source)
```

## Troubleshooting

- **`knight doctor`** is the first stop: it checks the data directory and
  permissions, config validity, `GITHUB_TOKEN` (presence, scopes, rate limit),
  harness availability, git version, whether the current directory is a
  recognized repo, prompt template validity, and free disk space — each failing
  check prints a remediation hint.
- **`knight logs <job-id> [-f]`** shows exactly what a job did, stage by stage.
- **`knight jobs`** lists recent jobs with status/attempts/PR — useful to see if a
  job is stuck `pending` (often a `concurrency`/serialization issue with another
  repo) or `failed` (check `LastError` via `logs`).
- A job stuck in `running` after a crash is automatically recovered (failed, and
  retried if attempts remain) the next time `knight watch` starts for that repo.

## Multiple repositories

Knight watches exactly one repository per `knight watch` process (the one whose
`origin` remote you're inside). To watch several repositories, run one `knight
watch` per repo, each `cd`'d into its own clone. They can safely share the same
`~/.knight` data directory (and therefore the same SQLite database) — job
serialization is per-repo, so sibling repos' work never blocks each other.

## Footprint

Binary size: ~18 MB (stripped, `go build -ldflags "-s -w"`). Idle RSS of
`knight watch`: ~20 MB. No external services — one process, one SQLite file.

## Development

```sh
go build ./...       # build
go vet ./...          # vet
gofmt -l .             # format check (empty output = clean)
go test ./...          # unit tests — no Docker, no network
make e2e                # end-to-end tests against a mocked GitHub — see e2e/README.md
```
