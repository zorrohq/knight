package poller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/store"
)

// overlap is subtracted from the max UpdatedAt seen in a batch when
// computing the next poll cursor; the resulting re-poll window overlaps the
// previous one so a straggling item (updated_at assigned slightly before
// its write became visible to the list endpoint) is never missed. Refetched
// items are harmless because store.MarkEventSeen dedups them.
const overlap = 60 * time.Second

// rateWarnThreshold is the remaining-request floor under which Poll logs a
// warning instead of an info line after each run.
const rateWarnThreshold = 100

// Poller implements core.EventSource by polling one GitHub repository's
// issues, issue comments, and PR review comments.
type Poller struct {
	ghc     *gh.Client
	st      *store.Store
	repo    string // "owner/name"
	owner   string
	name    string
	keyword string
	logger  *slog.Logger
}

// New constructs a Poller for repo ("owner/name"). keyword is matched
// case-insensitively as a substring; "" matches everything.
func New(ghc *gh.Client, st *store.Store, repo string, keyword string, logger *slog.Logger) *Poller {
	owner, name, _ := strings.Cut(repo, "/")
	return &Poller{
		ghc:     ghc,
		st:      st,
		repo:    repo,
		owner:   owner,
		name:    name,
		keyword: keyword,
		logger:  logger,
	}
}

// Poll runs one cycle across the issues, comments, and review_comments
// streams. A single stream failing is logged and skipped; Poll only
// returns an error when every stream failed (invariant: a transient outage
// on one endpoint must not stall the other two).
func (p *Poller) Poll(ctx context.Context) ([]core.Event, error) {
	self, err := p.ghc.AuthenticatedUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("polling %s: getting authenticated user: %w", p.repo, err)
	}

	type streamFn struct {
		name string
		fn   func(context.Context, string) ([]core.Event, error)
	}
	streams := []streamFn{
		{"issues", p.pollIssues},
		{"comments", p.pollComments},
		{"review_comments", p.pollReviewComments},
	}

	var events []core.Event
	var errs []error
	okCount := 0

	for _, s := range streams {
		evs, err := s.fn(ctx, self)
		if err != nil {
			p.logger.Warn("poll stream failed",
				slog.String("repo", p.repo),
				slog.String("stream", s.name),
				slog.String("error", err.Error()),
			)
			errs = append(errs, fmt.Errorf("%s: %w", s.name, err))
			continue
		}
		okCount++
		events = append(events, evs...)
	}

	if okCount == 0 {
		return nil, fmt.Errorf("polling %s: all streams failed: %w", p.repo, errors.Join(errs...))
	}

	p.logRateLimit(ctx)

	return events, nil
}

func (p *Poller) logRateLimit(ctx context.Context) {
	remaining, resetAt, err := p.ghc.RateLimit(ctx)
	if err != nil {
		p.logger.Warn("checking rate limit failed", slog.String("repo", p.repo), slog.String("error", err.Error()))
		return
	}
	level := slog.LevelInfo
	if remaining < rateWarnThreshold {
		level = slog.LevelWarn
	}
	p.logger.Log(ctx, level, "poll rate limit",
		slog.String("repo", p.repo),
		slog.Int("remaining", remaining),
		slog.Time("reset_at", resetAt),
	)
}

// pollIssues handles the "issues" stream: trigger when title or body
// contains the keyword. Kind is issue_opened when the issue was updated
// within 5s of creation (i.e. nothing has happened to it since it was
// filed), else issue_edited. The dedup key folds in a content hash so
// label/assignee bumps (which touch UpdatedAt but not title/body) don't
// retrigger, while actual edits do (invariant #7: dedup before enqueue).
func (p *Poller) pollIssues(ctx context.Context, self string) ([]core.Event, error) {
	const stream = "issues"

	etag, cursorStr, err := p.st.GetPollState(ctx, p.repo, stream)
	if err != nil {
		return nil, fmt.Errorf("loading poll state: %w", err)
	}

	// First poll ever: never replay history. Anchor the cursor to now and
	// emit nothing.
	if cursorStr == "" {
		if err := p.st.SetPollState(ctx, p.repo, stream, "", timeToCursor(time.Now())); err != nil {
			return nil, fmt.Errorf("initializing cursor: %w", err)
		}
		return nil, nil
	}

	since, err := cursorToTime(cursorStr)
	if err != nil {
		return nil, fmt.Errorf("parsing cursor: %w", err)
	}

	issues, newETag, notModified, err := p.ghc.ListIssuesSince(ctx, p.owner, p.name, since, etag)
	if err != nil {
		return nil, err
	}
	if notModified {
		// gh returns "" for the etag on 304; persist the OLD etag unchanged.
		if err := p.st.SetPollState(ctx, p.repo, stream, etag, cursorStr); err != nil {
			return nil, fmt.Errorf("persisting etag on 304: %w", err)
		}
		return nil, nil
	}

	var events []core.Event
	maxUpdated := since
	for _, issue := range issues {
		if issue.UpdatedAt.After(maxUpdated) {
			maxUpdated = issue.UpdatedAt
		}

		if issue.User == self { // invariant #7: skip self-authored, avoids self-trigger loops
			continue
		}
		if !p.matches(issue.Title) && !p.matches(issue.Body) {
			continue
		}

		kind := core.EventIssueEdited
		if issue.UpdatedAt.Sub(issue.CreatedAt) <= 5*time.Second {
			kind = core.EventIssueOpened
		}

		key := issueKey(issue.Number, issue.Title, issue.Body)
		ok, err := p.st.MarkEventSeen(ctx, key, p.repo)
		if err != nil {
			return nil, fmt.Errorf("marking event seen: %w", err)
		}
		if !ok {
			continue
		}

		events = append(events, core.Event{
			Key:         key,
			Repo:        p.repo,
			Kind:        kind,
			IssueNumber: issue.Number,
			IssueTitle:  issue.Title,
			IssueBody:   issue.Body,
			Author:      issue.User,
			OccurredAt:  issue.UpdatedAt,
		})
	}

	newCursor := cursorStr
	if len(issues) > 0 {
		newCursor = timeToCursor(maxUpdated.Add(-overlap))
	}
	if err := p.st.SetPollState(ctx, p.repo, stream, newETag, newCursor); err != nil {
		return nil, fmt.Errorf("persisting poll state: %w", err)
	}

	return events, nil
}

// pollComments handles the repo-wide issue-comments stream. Comments are
// created-only: an edit to an old comment (UpdatedAt moves, CreatedAt
// doesn't) must not retrigger, so CreatedAt is checked against the cursor
// that was in effect for this poll, not the (possibly earlier) since window
// GitHub still returned rows for.
func (p *Poller) pollComments(ctx context.Context, self string) ([]core.Event, error) {
	const stream = "comments"

	etag, cursorStr, err := p.st.GetPollState(ctx, p.repo, stream)
	if err != nil {
		return nil, fmt.Errorf("loading poll state: %w", err)
	}
	if cursorStr == "" {
		if err := p.st.SetPollState(ctx, p.repo, stream, "", timeToCursor(time.Now())); err != nil {
			return nil, fmt.Errorf("initializing cursor: %w", err)
		}
		return nil, nil
	}

	since, err := cursorToTime(cursorStr)
	if err != nil {
		return nil, fmt.Errorf("parsing cursor: %w", err)
	}

	comments, newETag, notModified, err := p.ghc.ListIssueCommentsSince(ctx, p.owner, p.name, since, etag)
	if err != nil {
		return nil, err
	}
	if notModified {
		if err := p.st.SetPollState(ctx, p.repo, stream, etag, cursorStr); err != nil {
			return nil, fmt.Errorf("persisting etag on 304: %w", err)
		}
		return nil, nil
	}

	var events []core.Event
	maxUpdated := since
	for _, c := range comments {
		if c.UpdatedAt.After(maxUpdated) {
			maxUpdated = c.UpdatedAt
		}

		if c.User == self {
			continue
		}
		if strings.Contains(c.Body, "<!-- knight") { // skip knight's own comments
			continue
		}
		if !p.matches(c.Body) {
			continue
		}
		if c.CreatedAt.Before(since) { // created-only: skip edits to old comments
			continue
		}

		number, perr := numberFromURL(c.IssueURL)
		if perr != nil {
			p.logger.Warn("parsing issue number from comment URL failed",
				slog.String("repo", p.repo), slog.Int64("comment_id", c.CommentID), slog.String("error", perr.Error()))
			continue
		}

		key := fmt.Sprintf("comment:%d", c.CommentID)
		ok, err := p.st.MarkEventSeen(ctx, key, p.repo)
		if err != nil {
			return nil, fmt.Errorf("marking event seen: %w", err)
		}
		if !ok {
			continue
		}

		// GetIssue is only ever called for triggering comments (post-match,
		// post-dedup) to keep the common no-op poll cheap.
		issue, err := p.ghc.GetIssue(ctx, p.owner, p.name, number)
		if err != nil {
			p.logger.Warn("fetching issue for triggering comment failed",
				slog.String("repo", p.repo), slog.Int("issue_number", number), slog.String("error", err.Error()))
			continue
		}

		events = append(events, core.Event{
			Key:         key,
			Repo:        p.repo,
			Kind:        core.EventIssueComment,
			IssueNumber: number,
			IssueTitle:  issue.Title,
			IssueBody:   issue.Body,
			CommentID:   c.CommentID,
			CommentBody: c.Body,
			Author:      c.User,
			OccurredAt:  c.CreatedAt,
		})
	}

	newCursor := cursorStr
	if len(comments) > 0 {
		newCursor = timeToCursor(maxUpdated.Add(-overlap))
	}
	if err := p.st.SetPollState(ctx, p.repo, stream, newETag, newCursor); err != nil {
		return nil, fmt.Errorf("persisting poll state: %w", err)
	}

	return events, nil
}

// pollReviewComments handles the repo-wide PR review-comments stream. Same
// created-only semantics as pollComments; the issue number comes from
// PullRequestURL instead of IssueURL.
func (p *Poller) pollReviewComments(ctx context.Context, self string) ([]core.Event, error) {
	const stream = "review_comments"

	etag, cursorStr, err := p.st.GetPollState(ctx, p.repo, stream)
	if err != nil {
		return nil, fmt.Errorf("loading poll state: %w", err)
	}
	if cursorStr == "" {
		if err := p.st.SetPollState(ctx, p.repo, stream, "", timeToCursor(time.Now())); err != nil {
			return nil, fmt.Errorf("initializing cursor: %w", err)
		}
		return nil, nil
	}

	since, err := cursorToTime(cursorStr)
	if err != nil {
		return nil, fmt.Errorf("parsing cursor: %w", err)
	}

	comments, newETag, notModified, err := p.ghc.ListReviewCommentsSince(ctx, p.owner, p.name, since, etag)
	if err != nil {
		return nil, err
	}
	if notModified {
		if err := p.st.SetPollState(ctx, p.repo, stream, etag, cursorStr); err != nil {
			return nil, fmt.Errorf("persisting etag on 304: %w", err)
		}
		return nil, nil
	}

	var events []core.Event
	maxUpdated := since
	for _, c := range comments {
		if c.UpdatedAt.After(maxUpdated) {
			maxUpdated = c.UpdatedAt
		}

		if c.User == self {
			continue
		}
		if strings.Contains(c.Body, "<!-- knight") {
			continue
		}
		if !p.matches(c.Body) {
			continue
		}
		if c.CreatedAt.Before(since) {
			continue
		}

		number, perr := numberFromURL(c.PullRequestURL)
		if perr != nil {
			p.logger.Warn("parsing PR number from review comment URL failed",
				slog.String("repo", p.repo), slog.Int64("comment_id", c.CommentID), slog.String("error", perr.Error()))
			continue
		}

		key := fmt.Sprintf("rcomment:%d", c.CommentID)
		ok, err := p.st.MarkEventSeen(ctx, key, p.repo)
		if err != nil {
			return nil, fmt.Errorf("marking event seen: %w", err)
		}
		if !ok {
			continue
		}

		issue, err := p.ghc.GetIssue(ctx, p.owner, p.name, number)
		if err != nil {
			p.logger.Warn("fetching issue for triggering review comment failed",
				slog.String("repo", p.repo), slog.Int("issue_number", number), slog.String("error", err.Error()))
			continue
		}

		events = append(events, core.Event{
			Key:         key,
			Repo:        p.repo,
			Kind:        core.EventPRReviewComment,
			IssueNumber: number,
			IssueTitle:  issue.Title,
			IssueBody:   issue.Body,
			CommentID:   c.CommentID,
			CommentBody: c.Body,
			Author:      c.User,
			OccurredAt:  c.CreatedAt,
		})
	}

	newCursor := cursorStr
	if len(comments) > 0 {
		newCursor = timeToCursor(maxUpdated.Add(-overlap))
	}
	if err := p.st.SetPollState(ctx, p.repo, stream, newETag, newCursor); err != nil {
		return nil, fmt.Errorf("persisting poll state: %w", err)
	}

	return events, nil
}

// matches reports whether text contains keyword, case-insensitively. An
// empty keyword matches everything.
func (p *Poller) matches(text string) bool {
	if p.keyword == "" {
		return true
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(p.keyword))
}

// issueKey builds the dedup key for an issue trigger candidate: the
// content hash means label/assignee bumps (which touch UpdatedAt but not
// title/body) don't retrigger, while title/body edits do.
func issueKey(number int, title, body string) string {
	sum := sha256.Sum256([]byte(title + "\x00" + body))
	return fmt.Sprintf("issue:%d:%s", number, hex.EncodeToString(sum[:])[:12])
}

// numberFromURL parses the trailing "/<number>" segment off a GitHub API
// resource URL (e.g. ".../issues/5" or ".../pulls/7").
func numberFromURL(u string) (int, error) {
	idx := strings.LastIndex(u, "/")
	if idx == -1 || idx == len(u)-1 {
		return 0, fmt.Errorf("no trailing number segment in %q", u)
	}
	n, err := strconv.Atoi(u[idx+1:])
	if err != nil {
		return 0, fmt.Errorf("trailing segment of %q is not a number: %w", u, err)
	}
	return n, nil
}

// cursorToTime / timeToCursor round-trip the poll_state cursor column
// (stored as RFC3339 text) to/from time.Time.
func cursorToTime(cursor string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, cursor)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cursor %q: %w", cursor, err)
	}
	return t, nil
}

func timeToCursor(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
