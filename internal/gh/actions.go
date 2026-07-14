package gh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/go-github/v75/github"
)

// ReactToComment adds a reaction (e.g. "eyes") to an issue comment. A 404
// is treated as success: the comment may have been deleted between poll
// and reaction, and the reaction is purely cosmetic.
func (c *Client) ReactToComment(ctx context.Context, owner, repo string, commentID int64, reaction string) error {
	_, _, err := c.gc.Reactions.CreateIssueCommentReaction(ctx, owner, repo, commentID, reaction)
	if err != nil {
		if isNotFound(err) {
			c.logger.Warn("comment not found while reacting; ignoring",
				slog.String("repo", owner+"/"+repo),
				slog.Int64("comment_id", commentID),
			)
			return nil
		}
		return fmt.Errorf("reacting to comment %d in %s/%s: %w", commentID, owner, repo, err)
	}
	return nil
}

// ReactToIssue adds a reaction (e.g. "eyes") to an issue.
func (c *Client) ReactToIssue(ctx context.Context, owner, repo string, number int, reaction string) error {
	_, _, err := c.gc.Reactions.CreateIssueReaction(ctx, owner, repo, number, reaction)
	if err != nil {
		return fmt.Errorf("reacting to issue %s/%s#%d: %w", owner, repo, number, err)
	}
	return nil
}

// PostIssueComment posts a comment on an issue.
func (c *Client) PostIssueComment(ctx context.Context, owner, repo string, number int, body string) error {
	comment := &github.IssueComment{Body: github.Ptr(body)}
	_, _, err := c.gc.Issues.CreateComment(ctx, owner, repo, number, comment)
	if err != nil {
		return fmt.Errorf("posting comment on issue %s/%s#%d: %w", owner, repo, number, err)
	}
	return nil
}

// PostPRComment posts a conversation comment on a pull request. PRs are
// issues for commenting purposes, so this uses the issue-comment endpoint
// with the PR number.
func (c *Client) PostPRComment(ctx context.Context, owner, repo string, prNumber int, body string) error {
	comment := &github.IssueComment{Body: github.Ptr(body)}
	_, _, err := c.gc.Issues.CreateComment(ctx, owner, repo, prNumber, comment)
	if err != nil {
		return fmt.Errorf("posting comment on PR %s/%s#%d: %w", owner, repo, prNumber, err)
	}
	return nil
}

// DefaultBranch returns the repository's default branch name.
func (c *Client) DefaultBranch(ctx context.Context, owner, repo string) (string, error) {
	r, _, err := c.gc.Repositories.Get(ctx, owner, repo)
	if err != nil {
		return "", fmt.Errorf("getting default branch of %s/%s: %w", owner, repo, err)
	}
	return r.GetDefaultBranch(), nil
}

// FindOpenPR looks for an open pull request whose head is headBranch in
// the same repository. It returns ("", 0, nil) when none exists.
func (c *Client) FindOpenPR(ctx context.Context, owner, repo, headBranch string) (string, int, error) {
	opts := &github.PullRequestListOptions{
		State: "open",
		Head:  owner + ":" + headBranch,
	}
	prs, _, err := c.gc.PullRequests.List(ctx, owner, repo, opts)
	if err != nil {
		return "", 0, fmt.Errorf("finding open PR for %s/%s head %q: %w", owner, repo, headBranch, err)
	}
	if len(prs) == 0 {
		return "", 0, nil
	}
	return prs[0].GetHTMLURL(), prs[0].GetNumber(), nil
}

// CreatePR opens a pull request from head into base.
func (c *Client) CreatePR(ctx context.Context, owner, repo, title, head, base, body string) (string, int, error) {
	pr, _, err := c.gc.PullRequests.Create(ctx, owner, repo, &github.NewPullRequest{
		Title: github.Ptr(title),
		Head:  github.Ptr(head),
		Base:  github.Ptr(base),
		Body:  github.Ptr(body),
	})
	if err != nil {
		return "", 0, fmt.Errorf("creating PR in %s/%s (head %q, base %q): %w", owner, repo, head, base, err)
	}
	return pr.GetHTMLURL(), pr.GetNumber(), nil
}

// RepoAccessible verifies that the token can see the repository. Used by
// `knight repo add` and `knight doctor`.
func (c *Client) RepoAccessible(ctx context.Context, owner, repo string) error {
	_, _, err := c.gc.Repositories.Get(ctx, owner, repo)
	if err != nil {
		return fmt.Errorf("repository %s/%s is not accessible — check the name and that your GitHub token has 'repo' scope, or run 'knight doctor': %w", owner, repo, err)
	}
	return nil
}

// isNotFound reports whether err is a GitHub API 404.
func isNotFound(err error) bool {
	var errResp *github.ErrorResponse
	return errors.As(err, &errResp) && errResp.Response != nil && errResp.Response.StatusCode == http.StatusNotFound
}
