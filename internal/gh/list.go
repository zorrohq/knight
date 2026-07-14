package gh

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/go-github/v75/github"
)

const (
	// maxListPages caps pagination per polling call; anything deeper is
	// picked up by the next poll via the since cursor.
	maxListPages = 5
	listPerPage  = 100
)

// ListIssuesSince lists issues updated at or after since, oldest first.
// Pull requests (which GitHub returns from the issues endpoint) are
// filtered out. etag "" means unconditional; on a 304 response
// notModified is true and all other returns are zero.
func (c *Client) ListIssuesSince(ctx context.Context, owner, repo string, since time.Time, etag string) ([]Issue, string, bool, error) {
	q := url.Values{}
	q.Set("state", "all")
	q.Set("sort", "updated")
	q.Set("direction", "asc")
	q.Set("since", since.UTC().Format(time.RFC3339))

	raw, newETag, notModified, err := listSince[github.Issue](ctx, c, fmt.Sprintf("repos/%s/%s/issues", owner, repo), q, etag)
	if err != nil {
		return nil, "", false, fmt.Errorf("listing issues for %s/%s: %w", owner, repo, err)
	}
	if notModified {
		return nil, "", true, nil
	}

	issues := make([]Issue, 0, len(raw))
	for _, gi := range raw {
		// The issues endpoint also returns PRs; the poller only wants
		// real issues (PullRequestLinks != nil marks a PR).
		if gi.IsPullRequest() {
			continue
		}
		issues = append(issues, toIssue(gi))
	}
	return issues, newETag, false, nil
}

// ListIssueCommentsSince lists repo-wide issue comments updated at or
// after since, oldest first. Conditional-request semantics match
// ListIssuesSince.
func (c *Client) ListIssueCommentsSince(ctx context.Context, owner, repo string, since time.Time, etag string) ([]IssueComment, string, bool, error) {
	q := url.Values{}
	q.Set("sort", "updated")
	q.Set("direction", "asc")
	q.Set("since", since.UTC().Format(time.RFC3339))

	raw, newETag, notModified, err := listSince[github.IssueComment](ctx, c, fmt.Sprintf("repos/%s/%s/issues/comments", owner, repo), q, etag)
	if err != nil {
		return nil, "", false, fmt.Errorf("listing issue comments for %s/%s: %w", owner, repo, err)
	}
	if notModified {
		return nil, "", true, nil
	}

	comments := make([]IssueComment, 0, len(raw))
	for _, gc := range raw {
		comments = append(comments, IssueComment{
			CommentID: gc.GetID(),
			Body:      gc.GetBody(),
			User:      gc.GetUser().GetLogin(),
			HTMLURL:   gc.GetHTMLURL(),
			IssueURL:  gc.GetIssueURL(),
			CreatedAt: gc.GetCreatedAt().Time,
			UpdatedAt: gc.GetUpdatedAt().Time,
		})
	}
	return comments, newETag, false, nil
}

// ListReviewCommentsSince lists repo-wide PR review comments updated at
// or after since, oldest first. Conditional-request semantics match
// ListIssuesSince.
func (c *Client) ListReviewCommentsSince(ctx context.Context, owner, repo string, since time.Time, etag string) ([]ReviewComment, string, bool, error) {
	q := url.Values{}
	q.Set("sort", "updated")
	q.Set("direction", "asc")
	q.Set("since", since.UTC().Format(time.RFC3339))

	raw, newETag, notModified, err := listSince[github.PullRequestComment](ctx, c, fmt.Sprintf("repos/%s/%s/pulls/comments", owner, repo), q, etag)
	if err != nil {
		return nil, "", false, fmt.Errorf("listing review comments for %s/%s: %w", owner, repo, err)
	}
	if notModified {
		return nil, "", true, nil
	}

	comments := make([]ReviewComment, 0, len(raw))
	for _, gc := range raw {
		comments = append(comments, ReviewComment{
			CommentID:      gc.GetID(),
			Body:           gc.GetBody(),
			User:           gc.GetUser().GetLogin(),
			HTMLURL:        gc.GetHTMLURL(),
			PullRequestURL: gc.GetPullRequestURL(),
			CreatedAt:      gc.GetCreatedAt().Time,
			UpdatedAt:      gc.GetUpdatedAt().Time,
		})
	}
	return comments, newETag, false, nil
}

// GetIssue fetches a single issue by number.
func (c *Client) GetIssue(ctx context.Context, owner, repo string, number int) (Issue, error) {
	gi, _, err := c.gc.Issues.Get(ctx, owner, repo, number)
	if err != nil {
		return Issue{}, fmt.Errorf("getting issue %s/%s#%d: %w", owner, repo, number, err)
	}
	return toIssue(gi), nil
}

func toIssue(gi *github.Issue) Issue {
	return Issue{
		Number:    gi.GetNumber(),
		Title:     gi.GetTitle(),
		Body:      gi.GetBody(),
		State:     gi.GetState(),
		User:      gi.GetUser().GetLogin(),
		HTMLURL:   gi.GetHTMLURL(),
		IsPR:      gi.IsPullRequest(),
		CreatedAt: gi.GetCreatedAt().Time,
		UpdatedAt: gi.GetUpdatedAt().Time,
	}
}

// listSince performs a conditional, paginated GET against a list endpoint.
// The If-None-Match header carries etag on the first page only; the
// returned ETag is the first page's, persisted by the poller as its
// cursor. Pagination follows Link headers up to maxListPages pages of
// listPerPage items.
func listSince[T any](ctx context.Context, c *Client, path string, query url.Values, etag string) ([]*T, string, bool, error) {
	var all []*T
	newETag := ""
	page := 0 // 0 = first page, no explicit page param

	for i := 0; i < maxListPages; i++ {
		q := url.Values{}
		for k, vs := range query {
			q[k] = vs
		}
		q.Set("per_page", strconv.Itoa(listPerPage))
		if page > 0 {
			q.Set("page", strconv.Itoa(page))
		}

		req, err := c.gc.NewRequest(http.MethodGet, path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, "", false, fmt.Errorf("building request: %w", err)
		}
		if i == 0 && etag != "" {
			req.Header.Set("If-None-Match", etag)
		}

		var items []*T
		resp, err := c.gc.Do(ctx, req, &items)
		if err != nil {
			// go-github surfaces 304 as an *ErrorResponse; for a
			// conditional poll that's the "nothing changed" success path.
			var errResp *github.ErrorResponse
			if i == 0 && errors.As(err, &errResp) && errResp.Response != nil && errResp.Response.StatusCode == http.StatusNotModified {
				return nil, "", true, nil
			}
			return nil, "", false, err
		}

		if i == 0 {
			newETag = resp.Header.Get("ETag")
		}
		all = append(all, items...)

		if resp.NextPage == 0 {
			break
		}
		page = resp.NextPage
	}

	return all, newETag, false, nil
}
