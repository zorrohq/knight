# Knight v2 — Core Reference (REV 2: run-in-repo)

Knight is an **autonomous background coding agent** driven entirely by GitHub. You run
`knight watch` **inside a repository**; Knight derives `owner/repo` from the `origin`
remote and polls that repo's issues and comments. When someone writes
`@knight <task>`, Knight creates a git worktree off your local clone, runs a coding
**harness** (`claude` or `pi`) directly on your machine — inheriting your existing
auth, configs, and skills — commits, pushes, opens/updates a PR, and replies on the
issue. No server, no webhooks, no Docker, no Redis: one Go binary, a PAT, and SQLite.

## Architecture

```
                 you: `knight watch` (inside a git repo)
                              │
        ┌─────────────────────┴──────────────────────┐
        │ internal/watch — Engine (in-process)       │◄── internal/tui (Bubble Tea
        │  poll loop · job queue · worker            │     front-end of watch mode;
        └─────────────────────┬──────────────────────┘     --headless = log lines)
GitHub (PAT) ◄────────────────┤
   ▲  poll issues/comments    ▼
   │  (ETag+since)   internal/poller ─► dedup ─► internal/store (SQLite queue, WAL)
   │                                                  │ per job (trace_id)
   │ 👀 reactions, comments,        internal/gitops: fetch origin → worktree off the
   │ PR create/update               LOCAL clone (~/.knight/sandboxes/<repo-key>/<issue>)
   │                                                  ▼
   │                       internal/harness: claude | pi, host subprocess, prompts
   │                       rendered from ~/.knight/prompts/*.md (internal/prompts)
   │                                                  ▼
   └── finalize: diff → commit (LLM msg, internal/llm) → push (your git auth) → PR → notify
```

## Modules

| Package | Role | Spec |
|---|---|---|
| `internal/core` | Shared types (Job, Event, Harness, transitions) | `specs/01-interfaces.md` |
| `internal/config` | `~/.knight/config.json` + `.env`, validation | `specs/11-config.md` |
| `internal/store` | SQLite: job queue, dedup, branches, sessions, audit | `specs/12-store.md` |
| `internal/gh` | GitHub REST (PAT), retry/backoff | `specs/13-gh.md` |
| `internal/prompts` | Editable prompt templates (`~/.knight/prompts`) | `specs/14-prompts.md` |
| `internal/gitops` | Local-clone worktrees; commit/push/PR finalize | `specs/20-gitops.md` |
| `internal/llm` | Direct provider REST; commit-msg service | `specs/22-llm.md` |
| `internal/harness` | Harness abstraction: `claude`, `pi` | `specs/30-harness.md` |
| `internal/poller` | Single-repo GitHub polling EventSource | `specs/31-poller.md` |
| `internal/watch` | Engine: pipeline, workers, mode resolution | `specs/40-watch.md` |
| `cmd/knight` + `internal/cli` | Cobra commands, init wizard, doctor | `specs/41-cli.md` |
| `internal/tui` | Watch-mode dashboard | `specs/50-tui.md` |
| `e2e/` | End-to-end harness | `specs/51-e2e.md` |

Superseded by REV 2 (do not implement): `21-executor.md`, `30-agent.md`,
`40-orchestrator.md`, `51-image-e2e.md`.

## Data directory — `~/.knight/`

```
config.json          non-secret config (0644), atomic writes, validated on load
.env                 secrets: GITHUB_TOKEN (+ pi provider keys) (0600, merge-on-write)
knight.db            SQLite (WAL; shared by concurrent knight processes)
prompts/*.md         editable prompt templates (materialized from embedded defaults)
sessions/<issue-slug>.jsonl     per-issue harness session state
                     (pi: session JSONL, 5 MiB cap w/ marker; claude: session id;
                      a transient <slug>.run copy exists during a run)
sandboxes/<issue-slug>/         worktrees off the user's local clone (slug embeds
                                owner-repo, e.g. owner-repo-42 — no collisions)
logs/knight.log      structured JSON (slog)
logs/jobs/<job-id>.jsonl             per-job event log (TUI live view)
```

## Job lifecycle

`pending → running → completed | failed`; `failed → pending` (retry while attempts <
max_attempts); `pending|running → cancelled`. All transitions via
`store.TransitionJob` (validity map + optimistic locking); every transition appends
`job_events`. On watch startup, jobs stuck in `running` for THIS repo are recovered.

## Execution modes (plan / implement)

`plan_mode` config toggles default planning. Resolution priority (v1 semantics):
CONFIRM + pending plan → implement with plan context; NO-PLAN/NOPLAN → implement;
pending plan (sticky) → plan refine; PLAN keyword or `plan_mode` → plan; else
implement. Plan runs instruct the harness to write only `PLAN.md` (pi additionally
loads its plan extension); Knight posts the plan as an issue comment ending
"Reply with `@knight CONFIRM` to start implementation.", stores
`pending_confirmation`, and skips all git finalization.

## Key invariants (v1 lessons — do not regress)

1. **pi `switch_session` handshake**: after sending `switch_session`, don't send the
   prompt until `response/switch_session` arrives (30 s deadline). One reader
   goroutine owns stdout.
2. **pi `extension_ui_request` auto-response** from the reader goroutine.
3. **Keep pi's stdin open** for the whole run.
4. **Never touch the user's checked-out branch**: all agent work happens in worktrees
   under `~/.knight`; the only operations against the user's clone are `git fetch`
   and worktree add/remove.
5. **Scrub credentials** from every git error string.
6. **PR create checks for an existing open PR first**; if found, comment instead.
7. **Dedup before enqueue** (`comment:<id>`; `rcomment:<id>`;
   `issue:<n>:<sha256(title+body)[:12]>`);
   skip events authored by the PAT user and bodies containing `<!-- knight`.
8. **Plan mode never persists a session** and clears any prior one first.

## Toolchain

Go ≥ 1.26, git ≥ 2.40; `claude` and/or `pi` on PATH (checked by `knight doctor`).
Module `github.com/prnsh/knight`. Direct deps: cobra, huh, bubbletea, bubbles,
lipgloss, go-github, modernc.org/sqlite, uuid, golang.org/x/*. Docker is NOT used.

## Legacy

`client_v1/` (Python), `cli/` (TS), `web/` server/dashboard are frozen references;
`web/` keeps its landing page. Nothing in v2 depends on them.
