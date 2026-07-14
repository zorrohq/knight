// Package core defines the shared types, constants, and narrow interfaces
// that every other Knight package builds against. It imports nothing outside
// the standard library and contains no I/O.
package core

import "time"

// JobStatus is the lifecycle state of a Job.
type JobStatus string

const (
	StatusPending   JobStatus = "pending"
	StatusRunning   JobStatus = "running"
	StatusCompleted JobStatus = "completed"
	StatusFailed    JobStatus = "failed"
	StatusCancelled JobStatus = "cancelled"
)

// ValidTransitions is the single source of truth for the job state machine.
var ValidTransitions = map[JobStatus][]JobStatus{
	StatusPending:   {StatusRunning, StatusCancelled},
	StatusRunning:   {StatusCompleted, StatusFailed, StatusCancelled},
	StatusFailed:    {StatusPending}, // retry
	StatusCompleted: {},
	StatusCancelled: {},
}

// CanTransition reports whether from → to is a legal transition.
func CanTransition(from, to JobStatus) bool {
	for _, allowed := range ValidTransitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

// ExecutionMode selects whether a job produces a plan or implements changes.
type ExecutionMode string

const (
	ModeUnresolved ExecutionMode = ""
	ModePlan       ExecutionMode = "plan"
	ModeImplement  ExecutionMode = "implement"
)

// Job is a single unit of agent work triggered by a GitHub event (or a
// manual CLI/TUI request) and tracked through the state machine defined by
// ValidTransitions.
type Job struct {
	ID           string
	TraceID      string
	Repo         string // "owner/name"
	IssueNumber  int
	IssueID      string // "owner/name#42"
	Kind         EventKind
	EventKey     string // dedup key of the originating event ("" for manual)
	Instructions string
	IssueContext string // "## <title>\n\n<body>" of the issue, may be ""
	CommentID    int64  // trigger comment for 👀 reaction; 0 = none
	Author       string // GitHub login that triggered the job
	Mode         ExecutionMode
	PlanContext  string // pending plan text when refining/confirming
	Status       JobStatus
	Attempts     int
	MaxAttempts  int
	LastError    string // full error incl. stack context on failure
	Branch       string // agent branch, set during prepare
	BaseBranch   string
	PRURL        string
	CommitSHA    string
	Iterations   int
	FinalMessage string
	CreatedAt    time.Time
	StartedAt    time.Time // zero until first run
	FinishedAt   time.Time // zero until terminal
	UpdatedAt    time.Time
}

// Stage constants for job_events / progress reporting. Free-form strings are
// permitted, but use these where they fit so the TUI timeline groups cleanly.
const (
	StageQueued       = "queued"
	StagePreparing    = "preparing_worktree"
	StageRunningAgent = "running_agent"
	StageCommitting   = "committing"
	StagePushing      = "pushing"
	StageCreatingPR   = "creating_pr"
	StageNotifying    = "notifying"
	StageDone         = "done"
	StageError        = "error"
)
