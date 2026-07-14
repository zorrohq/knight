package gitops

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/prnsh/knight/internal/store"
)

// Provisioner creates and tears down per-issue git worktrees off the user's
// existing local clone. It never checks out, resets, or cleans repoDir
// itself (invariant #4, docs/core.md): the only operations it runs against
// the user's clone are `git fetch` and `git worktree` add/remove/prune.
type Provisioner struct {
	repoDir       string // the user's clone (config.DetectRepo().Dir)
	worktreesRoot string // <data>/sandboxes/<repo-key>
	logger        *slog.Logger
}

// NewProvisioner constructs a Provisioner. repoDir is the user's existing
// local clone; worktreesRoot is where per-issue worktrees are created.
func NewProvisioner(repoDir, worktreesRoot string, logger *slog.Logger) *Provisioner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Provisioner{repoDir: repoDir, worktreesRoot: worktreesRoot, logger: logger}
}

// Worktree describes a prepared per-issue worktree.
type Worktree struct {
	RepoDir      string // user's clone
	WorktreePath string // <worktreesRoot>/<issue-slug>
	Branch       string
	BaseBranch   string
}

// Prepare provisions a worktree for issueID: it fetches the user's clone,
// resolves the base branch, reuses a previously-pushed agent branch when
// one exists on origin, and (re)creates the worktree via a teardown-then-
// create sequence. Serialized across processes by the repo lock.
func (p *Provisioner) Prepare(ctx context.Context, issueID, baseBranch, branchName string) (Worktree, error) {
	release, err := acquireRepoLock(ctx, p.worktreesRoot)
	if err != nil {
		return Worktree{}, err
	}
	defer release()

	// invariant #4: fetch only — never checkout/reset/clean the user's
	// checked-out branch or working tree.
	if _, err := run(ctx, p.repoDir, "fetch", "origin", "--prune"); err != nil {
		return Worktree{}, fmt.Errorf("fetching origin in %s: %w", p.repoDir, err)
	}

	base, err := p.resolveBase(ctx, baseBranch)
	if err != nil {
		return Worktree{}, err
	}

	branch := branchName
	if branch == "" {
		branch = "knight/" + store.Slug(issueID)
	}

	// Reuse a previously-pushed branch (prior agent work) when it exists on
	// origin; otherwise start fresh from the base branch.
	branchRef := ""
	if _, err := run(ctx, p.repoDir, "rev-parse", "--verify", "origin/"+branch); err == nil {
		branchRef = "origin/" + branch
	}

	wtPath := filepath.Join(p.worktreesRoot, store.Slug(issueID))
	if err := p.teardownAndCreate(ctx, wtPath, branch, branchRef, base); err != nil {
		return Worktree{}, err
	}

	return Worktree{
		RepoDir:      p.repoDir,
		WorktreePath: wtPath,
		Branch:       branch,
		BaseBranch:   base,
	}, nil
}

// resolveBase resolves the base branch name: the explicit arg, then
// origin/HEAD's symbolic ref, then "main" — verifying that origin/<base>
// actually resolves before returning it.
func (p *Provisioner) resolveBase(ctx context.Context, baseBranch string) (string, error) {
	base := baseBranch
	if base == "" {
		if out, err := run(ctx, p.repoDir, "symbolic-ref", "refs/remotes/origin/HEAD"); err == nil {
			ref := strings.TrimSpace(out)
			base = strings.TrimPrefix(ref, "refs/remotes/origin/")
		}
	}
	if base == "" {
		base = "main"
	}

	if _, err := run(ctx, p.repoDir, "rev-parse", "--verify", "origin/"+base); err != nil {
		return "", fmt.Errorf("base branch origin/%s does not exist — pass an explicit base branch or push it to origin: %w", base, err)
	}
	return base, nil
}

// teardownAndCreate implements the v1 teardown-then-create sequence: remove
// any registered worktree at wtPath, remove a leftover directory, prune
// stale worktree metadata, drop a stale local branch, then create the
// worktree fresh from branchRef (reuse) or origin/base.
func (p *Provisioner) teardownAndCreate(ctx context.Context, wtPath, branch, branchRef, base string) error {
	_, _ = run(ctx, p.repoDir, "worktree", "remove", "--force", wtPath) // ignore err: may not be a registered worktree

	if _, statErr := os.Stat(wtPath); statErr == nil {
		if err := os.RemoveAll(wtPath); err != nil {
			return fmt.Errorf("removing leftover worktree dir %s: %w", wtPath, err)
		}
	}

	_, _ = run(ctx, p.repoDir, "worktree", "prune", "--expire=now")

	if branchRef != "" {
		_, _ = run(ctx, p.repoDir, "branch", "-D", branch) // ignore err: branch may not exist locally
	}

	source := branchRef
	if source == "" {
		source = "origin/" + base
	}
	if _, err := run(ctx, p.repoDir, "worktree", "add", "-B", branch, wtPath, source); err != nil {
		return fmt.Errorf("creating worktree at %s (branch %s from %s): %w", wtPath, branch, source, err)
	}
	return nil
}

// Remove tears down wt's worktree and local branch, serialized by the repo
// lock.
func (p *Provisioner) Remove(ctx context.Context, wt Worktree) error {
	release, err := acquireRepoLock(ctx, p.worktreesRoot)
	if err != nil {
		return err
	}
	defer release()

	if _, err := run(ctx, wt.RepoDir, "worktree", "remove", "--force", wt.WorktreePath); err != nil {
		p.logger.Warn("git worktree remove failed; falling back to rm -rf",
			slog.String("path", wt.WorktreePath),
			slog.String("error", ScrubCredentials(err.Error())),
		)
		if rmErr := os.RemoveAll(wt.WorktreePath); rmErr != nil {
			return fmt.Errorf("removing worktree dir %s: %w", wt.WorktreePath, rmErr)
		}
		_, _ = run(ctx, wt.RepoDir, "worktree", "prune", "--expire=now")
	}

	_, _ = run(ctx, wt.RepoDir, "branch", "-D", wt.Branch) // ignore err: branch may already be gone
	return nil
}

// SweepStale removes worktree directories under worktreesRoot that are
// older than maxAge and not in active (keyed by directory basename, i.e.
// the issue slug). It returns the number removed.
func (p *Provisioner) SweepStale(ctx context.Context, maxAge time.Duration, active map[string]bool) (int, error) {
	release, err := acquireRepoLock(ctx, p.worktreesRoot)
	if err != nil {
		return 0, err
	}
	defer release()

	entries, err := os.ReadDir(p.worktreesRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("reading worktrees root %s: %w", p.worktreesRoot, err)
	}

	now := time.Now()
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if active[name] {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) < maxAge {
			continue
		}

		path := filepath.Join(p.worktreesRoot, name)
		// A bare `rm -rf` would leave git worktree metadata behind, so
		// always go through `git worktree remove` first.
		if _, err := run(ctx, p.repoDir, "worktree", "remove", "--force", path); err != nil {
			if rmErr := os.RemoveAll(path); rmErr != nil {
				p.logger.Warn("failed to remove stale worktree dir",
					slog.String("path", path),
					slog.String("error", rmErr.Error()),
				)
				continue
			}
		}
		removed++
	}

	_, _ = run(ctx, p.repoDir, "worktree", "prune", "--expire=now")
	return removed, nil
}
