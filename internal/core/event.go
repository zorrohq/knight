package core

import (
	"context"
	"time"
)

// EventKind classifies the GitHub (or manual) trigger that produced an Event
// or a Job.
type EventKind string

const (
	EventIssueOpened     EventKind = "issue_opened"
	EventIssueEdited     EventKind = "issue_edited"
	EventIssueComment    EventKind = "issue_comment"
	EventPRReviewComment EventKind = "pr_review_comment"
	EventManual          EventKind = "manual"
)

// Event is a raw trigger candidate produced by an EventSource. The poller has
// already matched the trigger keyword before emitting one.
type Event struct {
	Key         string // globally-unique dedup key (see spec 31)
	Repo        string // "owner/name"
	Kind        EventKind
	IssueNumber int
	IssueTitle  string
	IssueBody   string
	CommentID   int64  // 0 unless comment-triggered
	CommentBody string // raw body incl. keyword; instructions extracted later
	Author      string
	OccurredAt  time.Time
}

// EventSource yields new trigger events. Implementations own their cursor
// state and must never return the same Key twice across process restarts
// (they persist cursors/dedup via the store). A webhook-based source can be
// added later behind this same interface.
type EventSource interface {
	Poll(ctx context.Context) ([]Event, error)
}
