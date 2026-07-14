package core

import (
	"context"
	"time"
)

// AgentEvent is a streamed progress item from a running harness.
type AgentEvent struct {
	Type string // "tool_start" | "tool_end" | "assistant_message" | "info"
	Tool string // tool name for tool_* events
	Text string // result/message text, truncated to 2000 chars
	Err  bool   // tool_end only: tool reported an error
}

// HarnessConfig carries per-run settings a harness may use. Harnesses ignore
// fields that don't apply to them (claude ignores Provider/APIKey — it uses
// the user's own authentication).
type HarnessConfig struct {
	Provider              string   // pi: openai|anthropic|google-genai
	Model                 string   // pi: model id; claude: --model value ("" = user default)
	APIKey                string   // pi: provider API key from .env
	MaxSteps              int      // pi: iteration budget (informs timeout)
	CommandTimeoutSeconds int      // pi: per-command timeout
	ExtraArgs             []string // appended verbatim to the harness command line
}

// RunRequest is the input to Harness.Run.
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

// RunResult is the output of Harness.Run.
type RunResult struct {
	Status       string // "completed" | "max_iterations_reached" | "error"
	FinalMessage string // last assistant text; "Agent run completed." fallback
	Iterations   int    // tool calls (pi) / num_turns (claude)
	SessionData  []byte // harness session state to persist; nil = don't persist (plan mode)
	SessionFile  string // suggested file name for the session state
	Stderr       string // captured stderr, truncated to 4 KiB
}

// Harness runs one coding-agent invocation in a prepared worktree, directly
// on the host (inheriting the user's environment, credentials, and tool
// configs).
type Harness interface {
	// Name is the config identifier: "pi", "claude" (later: "codex", …).
	Name() string
	// Available checks the harness can run (binary on PATH, etc.). The error
	// includes an install/remediation hint.
	Available() error
	Run(ctx context.Context, req RunRequest) (RunResult, error)
}
