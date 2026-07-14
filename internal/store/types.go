package store

import (
	"time"

	"github.com/prnsh/knight/internal/core"
)

// JobFilter narrows ListJobs results.
type JobFilter struct {
	Status core.JobStatus // "" = all
	Repo   string         // "" = all
	Limit  int            // <= 0 defaults to 50
}

// JobUpdate carries the optional field sets TransitionJob may apply
// alongside the status change. A nil field is left unmodified; a non-nil
// field (including a pointer to the zero value) overwrites the column.
type JobUpdate struct {
	LastError    *string
	PRURL        *string
	CommitSHA    *string
	Iterations   *int
	FinalMessage *string
	Branch       *string
	BaseBranch   *string
	Mode         *core.ExecutionMode
	PlanContext  *string
}

// JobEvent is one row of a job's audit trail (job_events table).
type JobEvent struct {
	TS      time.Time
	Stage   string
	Message string
}

// Branch mirrors the branches table: per-issue agent branch / PR / plan
// state, keyed by (repository, issue_id, agent_branch).
type Branch struct {
	Repository  string
	IssueID     string
	BaseBranch  string
	AgentBranch string
	PRNumber    int
	PRURL       string
	Status      string // open|pushed|pending_confirmation|merged|closed|failed
	PlanText    string
	UpdatedAt   time.Time
}
