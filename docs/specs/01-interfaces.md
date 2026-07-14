# Spec 01 — Frozen Interfaces & Core Types (`internal/core`) — REV 2

REV 2 (run-in-repo pivot): Docker executor and daemon socket API removed; AgentRunner
replaced by the Harness abstraction. `job.go` and `event.go` are UNCHANGED from rev 1
(already implemented). This file remains the contract: signatures are frozen — an
implementing agent that believes a change is needed must stop and report.

`internal/core` imports nothing outside the stdlib. Types, interfaces, pure helpers,
no I/O.

## job.go — UNCHANGED (JobStatus, ValidTransitions, CanTransition, ExecutionMode, Job, Stage* constants)

## event.go — UNCHANGED (EventKind, Event, EventSource)

## exec.go — DELETED (no Docker in v2). Remove Mount, ExecSpec, Process, Executor.

## harness.go — REPLACES agent.go

```go
package core

// AgentEvent is a streamed progress item from a running harness.
type AgentEvent struct {
	Type string // "tool_start" | "tool_end" | "assistant_message" | "info"
	Tool string // tool name for tool_* events
	Text string // result/message text, truncated to 2000 chars
	Err  bool   // tool_end only: tool reported an error
}

// HarnessConfig carries per-run settings a harness may use. Harnesses ignore
// fields that don't apply to them (claude ignores Provider/APIKey — it uses the
// user's own authentication).
type HarnessConfig struct {
	Provider              string   // pi: openai|anthropic|google-genai
	Model                 string   // pi: model id; claude: --model value ("" = user default)
	APIKey                string   // pi: provider API key from .env
	MaxSteps              int      // pi: iteration budget (informs timeout)
	CommandTimeoutSeconds int      // pi: per-command timeout
	ExtraArgs             []string // appended verbatim to the harness command line
}

type RunRequest struct {
	Job          Job
	WorktreePath string // absolute path of the prepared worktree (cwd for the harness)
	SessionPath  string // path of this issue's session-state file; "" = no prior session.
	// Session-state file content is harness-defined: pi stores its session JSONL,
	// claude stores its session id. The watcher persists RunResult.SessionData to
	// this path (via the store) after the run.
	Prompt   string // full prompt (built by the watcher from prompt templates)
	FollowUp string // queued self-review message; "" to skip (plan mode)
	Mode     ExecutionMode
	Config   HarnessConfig
	Timeout  time.Duration
	OnEvent  func(AgentEvent) // nil-safe; may be called from internal goroutines
}

type RunResult struct {
	Status       string // "completed" | "max_iterations_reached" | "error"
	FinalMessage string // last assistant text; "Agent run completed." fallback
	Iterations   int    // tool calls (pi) / num_turns (claude)
	SessionData  []byte // harness session state to persist; nil = don't persist (plan mode)
	SessionFile  string // suggested file name for the session state
	Stderr       string // captured stderr, truncated to 4 KiB
}

// Harness runs one coding-agent invocation in a prepared worktree, directly on
// the host (inheriting the user's environment, credentials, and tool configs).
type Harness interface {
	// Name is the config identifier: "pi", "claude" (later: "codex", …).
	Name() string
	// Available checks the harness can run (binary on PATH, etc.). The error
	// includes an install/remediation hint.
	Available() error
	Run(ctx context.Context, req RunRequest) (RunResult, error)
}
```

## llm.go — UNCHANGED (CompletionRequest, LLM)

## Process/engine boundary (replaces the daemon socket API)

There is no daemon and no IPC. `knight watch` hosts the engine (`internal/watch`)
in-process; the TUI front-end consumes it directly:

```go
// internal/watch (not core) — shape frozen here so TUI/CLI waves can build in parallel.
type Engine struct{ /* … */ }
func New(deps Deps) *Engine
func (e *Engine) Start(ctx context.Context) error // non-blocking; spawns poll+worker goroutines
func (e *Engine) Stop(ctx context.Context) error  // graceful: cancel jobs, wait ≤15 s
func (e *Engine) Notifications() <-chan Notification
// Notification{JobID string; Stage string; Message string; Time time.Time} — every
// job_events append is mirrored here (buffered 256, drop-oldest on overflow).
func (e *Engine) Status() Status
// Status{Repo string; Paused bool; LastPollAt time.Time; Pending, Running int;
//        RateRemaining int; RateResetAt time.Time; HarnessName string}
func (e *Engine) Pause() / Resume()
func (e *Engine) CancelJob(id string) error   // pending→cancelled or cancel running ctx
func (e *Engine) RetryJob(id string) error    // failed→pending
func (e *Engine) Trigger(ctx context.Context, issueNumber int, instructions string) (core.Job, error)
```

Read paths (`knight jobs`, `knight logs`, TUI job lists) go straight to
`store.Open` on the shared DB; per-job logs are plain files under
`<data>/logs/jobs/<id>.jsonl`.

## Interface ownership map

| Contract | Implemented by | Consumed by |
|---|---|---|
| `EventSource` | `internal/poller` (single-repo GitHub poller) | `internal/watch` |
| `Harness` | `internal/harness` (`pi`, `claude`) | `internal/watch`, `knight doctor` |
| `LLM` | `internal/llm` | commit-message service (consumed by gitops via its own `CommitMessager` interface) |
| Engine API above | `internal/watch` | `internal/tui`, CLI `watch --headless` loop |
| Prompt templates | `internal/prompts` | `internal/watch` (prompt building), CLI `prompts` cmds |
