package poller

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/prnsh/knight/internal/core"
)

// ExtractInstructions strips the FIRST case-insensitive occurrence of
// keyword out of body and trims the result. An empty keyword leaves body
// untouched (besides trimming) since there is nothing to strip.
func ExtractInstructions(body, keyword string) string {
	if keyword == "" {
		return strings.TrimSpace(body)
	}
	idx := strings.Index(strings.ToLower(body), strings.ToLower(keyword))
	if idx == -1 {
		return strings.TrimSpace(body)
	}
	return strings.TrimSpace(body[:idx] + body[idx+len(keyword):])
}

// BuildIssueContext renders the markdown header the agent sees for an
// issue: its title followed by its body (which may be empty for
// issue-kind events, since the instructions there ARE the issue body).
func BuildIssueContext(title, body string) string {
	return strings.TrimSpace(fmt.Sprintf("## %s\n\n%s", title, body))
}

// EventToJob maps an Event into a pending Job. Instructions come from the
// comment body (comment kinds) or the issue body (issue kinds), with the
// trigger keyword stripped out; IssueContext always carries the issue
// title, and its body only for comment kinds (issue kinds already put the
// body into Instructions, so repeating it would duplicate context).
func EventToJob(ev core.Event, keyword string, maxAttempts int) core.Job {
	var instructions, contextBody string
	switch ev.Kind {
	case core.EventIssueComment, core.EventPRReviewComment:
		instructions = ExtractInstructions(ev.CommentBody, keyword)
		contextBody = ev.IssueBody
	default: // issue_opened, issue_edited
		instructions = ExtractInstructions(ev.IssueBody, keyword)
		contextBody = ""
	}

	return core.Job{
		ID:           uuid.NewString(),
		TraceID:      uuid.NewString(),
		Repo:         ev.Repo,
		IssueNumber:  ev.IssueNumber,
		IssueID:      fmt.Sprintf("%s#%d", ev.Repo, ev.IssueNumber),
		Kind:         ev.Kind,
		EventKey:     ev.Key,
		Instructions: instructions,
		IssueContext: BuildIssueContext(ev.IssueTitle, contextBody),
		CommentID:    ev.CommentID,
		Author:       ev.Author,
		Mode:         core.ModeUnresolved,
		Status:       core.StatusPending,
		MaxAttempts:  maxAttempts,
	}
}
