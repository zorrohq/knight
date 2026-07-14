# Spec 12 — `internal/store` (Wave 1c)

SQLite persistence: job queue, state machine enforcement, event dedup, poll cursors,
branch state, session metadata, job audit trail. Driver: `modernc.org/sqlite`
(pure Go). Read `00-conventions.md` and `01-interfaces.md` first.

## Opening

```go
func Open(dbPath string, logger *slog.Logger) (*Store, error)
// PRAGMA journal_mode=WAL; busy_timeout=5000; foreign_keys=ON.
// Runs embedded migrations (see below). Single *sql.DB, safe for concurrent use.
func (s *Store) Close() error
```

Migrations: embedded (`embed.FS`) numbered SQL files `migrations/0001_init.sql`, …
applied in order inside a transaction each, tracked in `schema_migrations(version
INTEGER PRIMARY KEY)`. Design so future versions just add files.

## Schema (0001_init.sql)

```sql
CREATE TABLE jobs (
  id TEXT PRIMARY KEY, trace_id TEXT NOT NULL, repo TEXT NOT NULL,
  issue_number INTEGER NOT NULL DEFAULT 0, issue_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL, event_key TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL, issue_context TEXT NOT NULL DEFAULT '',
  comment_id INTEGER NOT NULL DEFAULT 0, author TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT '', plan_context TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0, max_attempts INTEGER NOT NULL DEFAULT 2,
  last_error TEXT NOT NULL DEFAULT '', branch TEXT NOT NULL DEFAULT '',
  base_branch TEXT NOT NULL DEFAULT '', pr_url TEXT NOT NULL DEFAULT '',
  commit_sha TEXT NOT NULL DEFAULT '', iterations INTEGER NOT NULL DEFAULT 0,
  final_message TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL
);
CREATE INDEX idx_jobs_status_created ON jobs(status, created_at);
CREATE INDEX idx_jobs_repo ON jobs(repo, created_at DESC);

CREATE TABLE job_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  ts INTEGER NOT NULL, stage TEXT NOT NULL, message TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_job_events_job ON job_events(job_id, id);

CREATE TABLE seen_events (
  key TEXT PRIMARY KEY, repo TEXT NOT NULL, created_at INTEGER NOT NULL
);

CREATE TABLE poll_state (
  repo TEXT NOT NULL, stream TEXT NOT NULL,          -- stream: issues|comments|review_comments
  etag TEXT NOT NULL DEFAULT '', cursor TEXT NOT NULL DEFAULT '', -- cursor: RFC3339 "since"
  PRIMARY KEY (repo, stream)
);

CREATE TABLE branches (
  repository TEXT NOT NULL, issue_id TEXT NOT NULL,
  base_branch TEXT NOT NULL DEFAULT '', agent_branch TEXT NOT NULL,
  pr_number INTEGER NOT NULL DEFAULT 0, pr_url TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',  -- open|pushed|pending_confirmation|merged|closed|failed
  plan_text TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL,
  PRIMARY KEY (repository, issue_id, agent_branch)
);

CREATE TABLE sessions (
  issue_id TEXT PRIMARY KEY, file_name TEXT NOT NULL, updated_at INTEGER NOT NULL
);
```

## API (methods on `*Store`; all take `ctx` first)

### Jobs / queue

```go
CreateJob(ctx, job core.Job) error                 // status forced to pending; writes job_events "queued"
GetJob(ctx, id string) (core.Job, error)           // ErrNotFound sentinel
ListJobs(ctx, JobFilter) ([]core.Job, error)       // filter: Status ("" = all), Repo, Limit (default 50), newest first
ClaimNextJob(ctx) (core.Job, bool, error)
// Atomically (single UPDATE…RETURNING or immediate tx): pick oldest pending job whose
// repo has NO job currently running (per-repo serialization — worktree/lock safety),
// set status=running, attempts=attempts+1, started_at=now, updated_at=now.
// Returns ok=false when nothing eligible.
TransitionJob(ctx, id string, from, to core.JobStatus, update JobUpdate) error
// Validates core.CanTransition(from,to) → ErrInvalidTransition.
// UPDATE … WHERE id=? AND status=from; 0 rows → ErrStaleState.
// JobUpdate carries optional field sets: LastError, PRURL, CommitSHA, Iterations,
// FinalMessage, Branch, BaseBranch, Mode, PlanContext, FinishedAt-on-terminal.
// Appends a job_events row: stage = "status:"+to (message = LastError when failing).
RecoverStuckJobs(ctx) (int, error)
// Startup sweep: every job in status=running → failed with last_error="daemon restart
// interrupted this job" (via TransitionJob semantics but bypassing the from check —
// direct UPDATE WHERE status='running'). Returns count.
CancelPendingJob(ctx, id string) error             // pending→cancelled wrapper
RetryFailedJob(ctx, id string) (core.Job, error)
// failed→pending; if attempts >= max_attempts also set max_attempts = attempts+1.
AppendJobEvent(ctx, jobID, stage, message string) error
ListJobEvents(ctx, jobID string) ([]JobEvent, error)  // JobEvent{TS time.Time; Stage, Message string}
CountJobs(ctx) (pending, running int, err error)
```

### Dedup, poll state

```go
MarkEventSeen(ctx, key, repo string) (bool, error)
// INSERT OR IGNORE; returns true when newly inserted (caller may proceed), false = duplicate.
PruneSeenEvents(ctx, olderThan time.Duration) (int, error)
GetPollState(ctx, repo, stream string) (etag, cursor string, err error) // "" , "" when absent
SetPollState(ctx, repo, stream, etag, cursor string) error              // upsert
```

### Branches, sessions

```go
UpsertBranch(ctx, b Branch) error   // Branch mirrors table; UPDATE-first then INSERT (v1 pattern)
GetBranch(ctx, repository, issueID string) (Branch, error)          // most recently updated for issue
GetPendingPlan(ctx, repository, issueID string) (Branch, error)     // status=pending_confirmation; ErrNotFound
MarkBranchStatus(ctx, repository, issueID, agentBranch, status string) error

SaveSession(ctx, issueID, fileName string, data []byte, dir string) error
// Writes <dir>/<slug(issueID)>.jsonl (0600) + upserts sessions row.
// Enforce 5 MiB cap BEFORE writing: keep whole trailing JSONL lines that fit in
// 5 MiB; when trimmed, PREPEND marker line:
// {"type":"knight_truncation","note":"history truncated by knight","dropped_lines":N}
LoadSession(ctx, issueID, dir string) (fileName string, data []byte, err error) // ErrNotFound
DeleteSession(ctx, issueID, dir string) error // remove row + file; missing = no error
```

`slug()`: lowercase, replace every char outside `[a-z0-9._-]` with `-`, collapse
repeats, trim `-`; expose as `store.Slug(string) string` (also used by gitops for
worktree dir names — single definition).

## Required tests

- Migrations apply once; reopening is a no-op; version recorded.
- Create/Get/List round-trip all Job fields (incl. zero times ↔ 0).
- ClaimNextJob: claims oldest; skips repo with a running job then claims it after that
  job completes; concurrent claims (10 goroutines, 5 jobs) never double-claim.
- TransitionJob: legal path pending→running→completed; illegal completed→running →
  ErrInvalidTransition; stale (status changed underneath) → ErrStaleState; terminal
  sets finished_at; job_events rows appended in order.
- RecoverStuckJobs marks running→failed and returns count.
- RetryFailedJob: resets to pending; bumps max_attempts only when exhausted.
- MarkEventSeen: first true, second false; PruneSeenEvents removes old only.
- Poll state upsert/get round-trip.
- UpsertBranch update-then-insert both paths; GetPendingPlan only returns
  pending_confirmation.
- SaveSession under/over cap (over: verify marker line first + only whole lines kept +
  size ≤ cap); Load/Delete; Slug edge cases ("owner/repo#42" → "owner-repo-42").
