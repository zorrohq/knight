package gitops

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/store"
)

// CommitMessager generates a commit subject and PR/comment changelog body
// from a job and its diff. Implemented by internal/llm (built in parallel);
// defined here on the consumer side so gitops never imports internal/llm.
type CommitMessager interface {
	GenerateBoth(ctx context.Context, job core.Job, diff string) (subject, changelog string)
}

// FinalizeInput carries everything Finalize needs to commit, push, and open
// (or update) a PR for a completed job.
type FinalizeInput struct {
	Job                       core.Job
	Wt                        Worktree
	GitUserName, GitUserEmail string // local `git config user.*` for the commit, scoped to the worktree
	BotName, BotEmail         string // co-author trailer + PR attribution
}

// FinalizeResult reports what Finalize actually did.
type FinalizeResult struct {
	HasChanges    bool
	CommitCreated bool
	PushCompleted bool
	CommitSHA     string
	CommitMessage string
	PRURL         string
}

// Finalizer commits, pushes, and opens (or updates) a pull request for a
// job's worktree, then notifies the originating issue.
type Finalizer struct {
	gh      *gh.Client
	commits CommitMessager
	store   *store.Store
	logger  *slog.Logger
}

// NewFinalizer constructs a Finalizer.
func NewFinalizer(ghc *gh.Client, commits CommitMessager, st *store.Store, logger *slog.Logger) *Finalizer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Finalizer{gh: ghc, commits: commits, store: st, logger: logger}
}

// Finalize runs the commit/push/PR pipeline for in.Job in in.Wt. progress
// (nil-safe) is called for the "committing", "pushing", "creating_pr", and
// "notifying" stages. Notification failures are logged but do not fail the
// call; commit and push failures return an error.
func (f *Finalizer) Finalize(ctx context.Context, in FinalizeInput, progress func(stage, msg string)) (FinalizeResult, error) {
	// Plan mode never produces a commit/PR — invariant #8, docs/core.md.
	if in.Job.Mode == core.ModePlan {
		return FinalizeResult{}, nil
	}

	owner, repo := splitRepo(in.Job.Repo)
	wtPath := in.Wt.WorktreePath

	diff, hasChanges, err := f.detectChanges(ctx, wtPath)
	if err != nil {
		return FinalizeResult{}, err
	}
	if !hasChanges {
		f.notifyNoChanges(ctx, owner, repo, in)
		return FinalizeResult{}, nil
	}

	result := FinalizeResult{HasChanges: true}

	callProgress(progress, core.StageCommitting, "generating commit message")
	subject, changelog := f.commits.GenerateBoth(ctx, in.Job, diff)
	commitMsg := subject + "\n\nCo-authored-by: " + in.BotName + " <" + in.BotEmail + ">"

	sha, err := f.commit(ctx, wtPath, in, commitMsg)
	if err != nil {
		return result, err
	}
	result.CommitCreated = true
	result.CommitSHA = sha
	result.CommitMessage = commitMsg

	callProgress(progress, core.StagePushing, "pushing branch "+in.Wt.Branch)
	if _, err := run(ctx, wtPath, "push", "--set-upstream", "origin", in.Wt.Branch); err != nil {
		return result, fmt.Errorf("pushing branch %s — check that `git push` works from this repo (credentials/remote access): %w", in.Wt.Branch, err)
	}
	result.PushCompleted = true

	callProgress(progress, core.StageCreatingPR, "checking for an existing PR")
	prURL, existingPR, err := f.openOrCommentPR(ctx, owner, repo, in, changelog)
	if err != nil {
		return result, err
	}
	result.PRURL = prURL

	callProgress(progress, core.StageNotifying, "notifying issue")
	f.notifyPR(ctx, owner, repo, in, prURL, existingPR, result.CommitSHA)

	status := "open"
	if result.PushCompleted {
		status = "pushed"
	}
	if err := f.store.MarkBranchStatus(ctx, in.Job.Repo, in.Job.IssueID, in.Wt.Branch, status); err != nil {
		f.logger.Warn("failed to update branch status",
			slog.String("issue_id", in.Job.IssueID),
			slog.String("branch", in.Wt.Branch),
			slog.String("error", err.Error()),
		)
	}

	return result, nil
}

// detectChanges reports whether the worktree has uncommitted changes (both
// tracked-modified and untracked files) and returns a diff of tracked
// changes for the commit-message generator.
func (f *Finalizer) detectChanges(ctx context.Context, wtPath string) (diff string, hasChanges bool, err error) {
	diff, err = run(ctx, wtPath, "diff", "--", ".")
	if err != nil {
		return "", false, fmt.Errorf("checking for changes in %s: %w", wtPath, err)
	}
	status, err := run(ctx, wtPath, "status", "--short")
	if err != nil {
		return "", false, fmt.Errorf("checking status in %s: %w", wtPath, err)
	}
	return diff, strings.TrimSpace(diff) != "" || strings.TrimSpace(status) != "", nil
}

// commit configures the worktree-local git identity, stages everything, and
// commits, returning the short SHA.
func (f *Finalizer) commit(ctx context.Context, wtPath string, in FinalizeInput, commitMsg string) (string, error) {
	if _, err := run(ctx, wtPath, "config", "--local", "user.name", in.GitUserName); err != nil {
		return "", fmt.Errorf("configuring git user.name: %w", err)
	}
	if _, err := run(ctx, wtPath, "config", "--local", "user.email", in.GitUserEmail); err != nil {
		return "", fmt.Errorf("configuring git user.email: %w", err)
	}
	if _, err := run(ctx, wtPath, "add", "--all"); err != nil {
		return "", fmt.Errorf("staging changes: %w", err)
	}
	if _, err := run(ctx, wtPath, "commit", "-m", commitMsg); err != nil {
		return "", fmt.Errorf("committing changes: %w", err)
	}
	shaOut, err := run(ctx, wtPath, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("reading commit sha: %w", err)
	}
	return strings.TrimSpace(shaOut), nil
}

// openOrCommentPR finds an existing open PR for the branch and comments the
// changelog on it (invariant #6, docs/core.md — check before create), or
// creates a new PR when none exists.
func (f *Finalizer) openOrCommentPR(ctx context.Context, owner, repo string, in FinalizeInput, changelog string) (prURL string, existingPR bool, err error) {
	prURL, prNumber, err := f.gh.FindOpenPR(ctx, owner, repo, in.Wt.Branch)
	if err != nil {
		return "", false, fmt.Errorf("finding open PR for branch %s: %w", in.Wt.Branch, err)
	}

	if prURL != "" {
		if err := f.gh.PostPRComment(ctx, owner, repo, prNumber, changelog); err != nil {
			return "", false, fmt.Errorf("commenting on existing PR #%d: %w", prNumber, err)
		}
		return prURL, true, nil
	}

	base, err := f.gh.DefaultBranch(ctx, owner, repo)
	if err != nil {
		return "", false, fmt.Errorf("getting default branch for %s/%s: %w", owner, repo, err)
	}

	title := fmt.Sprintf("feat: %s for %s", in.Job.Kind, in.Job.IssueID)
	body := changelog
	if in.Job.IssueNumber > 0 {
		body += fmt.Sprintf("\n\n---\n\nResolves #%d", in.Job.IssueNumber)
	}
	body += fmt.Sprintf("\n\n---\n\n🤖 This PR was created by %s on behalf of @%s.", in.BotName, in.Job.Author)

	prURL, _, err = f.gh.CreatePR(ctx, owner, repo, title, in.Wt.Branch, base, body)
	if err != nil {
		return "", false, fmt.Errorf("creating PR for branch %s: %w", in.Wt.Branch, err)
	}
	return prURL, false, nil
}

// notifyPR posts a PR-ready comment on the originating issue. Failures are
// logged, not returned — a notification failure shouldn't fail an otherwise
// successful finalize (point 8, spec 20).
func (f *Finalizer) notifyPR(ctx context.Context, owner, repo string, in FinalizeInput, prURL string, existingPR bool, sha string) {
	var body string
	if existingPR {
		body = fmt.Sprintf("%s I've pushed updates to the existing PR: %s", greet(in.Job.Author), prURL)
	} else {
		body = fmt.Sprintf("%s I've opened a PR for your review: %s", greet(in.Job.Author), prURL)
	}
	if sha != "" {
		body += "\n\n<!-- knight -->\nCommit: `" + sha + "`"
	}

	if err := f.gh.PostIssueComment(ctx, owner, repo, in.Job.IssueNumber, body); err != nil {
		f.logger.Warn("failed to post PR notification",
			slog.String("issue_id", in.Job.IssueID),
			slog.String("error", err.Error()),
		)
	}
}

// notifyNoChanges posts the "nothing to change" (or "already have a PR")
// comment when the worktree ends up with no diff. Failures are logged only.
func (f *Finalizer) notifyNoChanges(ctx context.Context, owner, repo string, in FinalizeInput) {
	prURL, _, err := f.gh.FindOpenPR(ctx, owner, repo, in.Wt.Branch)
	if err != nil {
		f.logger.Warn("failed to check for existing PR before no-changes notification",
			slog.String("issue_id", in.Job.IssueID),
			slog.String("error", err.Error()),
		)
		return
	}

	var body string
	if prURL != "" {
		body = fmt.Sprintf("%s Looks like I already worked on this — there's a PR with my changes here: %s\n\nTag me with `@knight` if you'd like me to make any adjustments.", greet(in.Job.Author), prURL)
	} else {
		body = fmt.Sprintf("%s I reviewed the codebase but didn't find anything to change.\n\nTag me with `@knight` if I missed something or you'd like me to try a different approach.", greet(in.Job.Author))
	}

	if err := f.gh.PostIssueComment(ctx, owner, repo, in.Job.IssueNumber, body); err != nil {
		f.logger.Warn("failed to post no-changes notification",
			slog.String("issue_id", in.Job.IssueID),
			slog.String("error", err.Error()),
		)
	}
}

// greet renders the issue-comment salutation, falling back to a bare "Hey!"
// when the triggering author is unknown.
func greet(author string) string {
	if author == "" {
		return "Hey!"
	}
	return "Hey @" + author + "!"
}

// splitRepo splits "owner/name" into its parts.
func splitRepo(repo string) (owner, name string) {
	owner, name, _ = strings.Cut(repo, "/")
	return owner, name
}

// callProgress invokes progress if non-nil.
func callProgress(progress func(stage, msg string), stage, msg string) {
	if progress != nil {
		progress(stage, msg)
	}
}
