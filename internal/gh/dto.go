package gh

import "time"

// Issue is the local DTO for a GitHub issue. It exposes only what the
// poller needs so consumers never touch go-github types.
type Issue struct {
	Number    int
	Title     string
	Body      string
	State     string
	User      string // author login
	HTMLURL   string
	IsPR      bool // derived from PullRequestLinks != nil
	CreatedAt time.Time
	UpdatedAt time.Time
}

// IssueComment is the local DTO for a comment on an issue (or on a PR via
// the issue-comment endpoint).
type IssueComment struct {
	CommentID int64
	Body      string
	User      string // author login
	HTMLURL   string
	IssueURL  string // API URL of the parent issue; the poller parses the issue number from it
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ReviewComment is the local DTO for a pull request review comment.
type ReviewComment struct {
	CommentID      int64
	Body           string
	User           string // author login
	HTMLURL        string
	PullRequestURL string // API URL of the parent PR; the poller parses the PR number from it
	CreatedAt      time.Time
	UpdatedAt      time.Time
}
