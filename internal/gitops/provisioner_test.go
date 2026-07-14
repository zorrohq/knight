package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/store"
)

func TestPrepareCreatesWorktreeFromOriginMain(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	beforeHEAD := runGit(t, cloneDir, "rev-parse", "HEAD")
	beforeBranch := runGit(t, cloneDir, "symbolic-ref", "--short", "HEAD")

	wt, err := p.Prepare(ctx, "acme/repo#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if wt.RepoDir != cloneDir {
		t.Errorf("RepoDir = %q, want %q", wt.RepoDir, cloneDir)
	}
	wantPath := filepath.Join(worktreesRoot, store.Slug("acme/repo#1"))
	if wt.WorktreePath != wantPath {
		t.Errorf("WorktreePath = %q, want %q", wt.WorktreePath, wantPath)
	}
	if wt.Branch != "knight/"+store.Slug("acme/repo#1") {
		t.Errorf("Branch = %q, want knight/%s", wt.Branch, store.Slug("acme/repo#1"))
	}
	if wt.BaseBranch != "main" {
		t.Errorf("BaseBranch = %q, want main", wt.BaseBranch)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "README.md")); err != nil {
		t.Errorf("worktree missing seed file: %v", err)
	}

	// invariant #4: the user's checked-out branch and working tree must be
	// completely untouched by Prepare.
	status := runGit(t, cloneDir, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Errorf("user clone status --porcelain not empty: %q", status)
	}
	afterHEAD := runGit(t, cloneDir, "rev-parse", "HEAD")
	if afterHEAD != beforeHEAD {
		t.Errorf("user clone HEAD changed: %q -> %q", beforeHEAD, afterHEAD)
	}
	afterBranch := runGit(t, cloneDir, "symbolic-ref", "--short", "HEAD")
	if afterBranch != beforeBranch {
		t.Errorf("user clone checked-out branch changed: %q -> %q", beforeBranch, afterBranch)
	}
}

func TestPrepareReusesPushedBranch(t *testing.T) {
	originDir, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	issueID := "acme/repo#7"
	wt, err := p.Prepare(ctx, issueID, "", "")
	if err != nil {
		t.Fatalf("first Prepare: %v", err)
	}

	// Simulate a prior agent run that committed and pushed work.
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "prior.txt"), []byte("prior work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, wt.WorktreePath, "add", "prior.txt")
	runGit(t, wt.WorktreePath, "commit", "-m", "prior agent commit")
	runGit(t, wt.WorktreePath, "push", "origin", wt.Branch)

	// A fresh Prepare for the same issue must pick the prior work back up
	// from origin/<branch> rather than resetting to origin/main.
	wt2, err := p.Prepare(ctx, issueID, "", "")
	if err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt2.WorktreePath, "prior.txt")); err != nil {
		t.Errorf("reused worktree missing prior work: %v", err)
	}

	// Sanity: origin actually has the branch.
	out := runGit(t, originDir, "show-ref", "refs/heads/"+wt.Branch)
	if strings.TrimSpace(out) == "" {
		t.Fatal("origin missing pushed branch")
	}
}

func TestPrepareTeardownRecreatesOverLeftovers(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	issueID := "acme/repo#3"

	// First prepare registers a real worktree + branch.
	wt, err := p.Prepare(ctx, issueID, "", "")
	if err != nil {
		t.Fatalf("first Prepare: %v", err)
	}
	// Leave stray untracked state behind, simulating a dirty leftover from
	// a crashed prior run.
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "stray.txt"), []byte("stray\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Second prepare must tear down the registered worktree + leftover dir
	// + local branch and recreate cleanly.
	wt2, err := p.Prepare(ctx, issueID, "", "")
	if err != nil {
		t.Fatalf("second Prepare (over leftovers): %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt2.WorktreePath, "stray.txt")); !os.IsNotExist(err) {
		t.Errorf("stray file survived teardown: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt2.WorktreePath, "README.md")); err != nil {
		t.Errorf("recreated worktree missing seed file: %v", err)
	}
}

func TestPrepareTeardownRecreatesOverPlainLeftoverDir(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	issueID := "acme/repo#4"
	wtPath := filepath.Join(worktreesRoot, store.Slug(issueID))

	// A plain (non-git) leftover directory at the target path, e.g. from an
	// interrupted process before `git worktree add` ever ran.
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "junk.txt"), []byte("junk\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wt, err := p.Prepare(ctx, issueID, "", "")
	if err != nil {
		t.Fatalf("Prepare over plain leftover dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "junk.txt")); !os.IsNotExist(err) {
		t.Errorf("junk file survived teardown: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "README.md")); err != nil {
		t.Errorf("recreated worktree missing seed file: %v", err)
	}
}

func TestPrepareConcurrentSerializesViaLock(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	const n = 5
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := p.Prepare(ctx, "acme/repo#9", "", "")
			errs[i] = err
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("goroutine %d: Prepare failed (lock should have serialized, not corrupted, concurrent calls): %v", i, err)
		}
	}

	// The worktree must end up in a coherent, usable state.
	wtPath := filepath.Join(worktreesRoot, store.Slug("acme/repo#9"))
	out := runGit(t, wtPath, "status", "--short")
	if strings.TrimSpace(out) != "" {
		t.Errorf("final worktree not clean after concurrent Prepare: %q", out)
	}
}

func TestPrepareErrorsOnMissingBaseBranch(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	_, err := p.Prepare(ctx, "acme/repo#5", "does-not-exist", "")
	if err == nil {
		t.Fatal("Prepare with nonexistent base branch = nil error, want error")
	}
	if !strings.Contains(err.Error(), "does-not-exist") {
		t.Errorf("error %q missing base branch name", err)
	}
}

func TestRemoveCleansWorktreeAndBranch(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "acme/repo#2", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if err := p.Remove(ctx, wt); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree dir still exists after Remove: err = %v", err)
	}
	branches := runGit(t, cloneDir, "branch", "--list", wt.Branch)
	if strings.TrimSpace(branches) != "" {
		t.Errorf("branch %q still present after Remove: %q", wt.Branch, branches)
	}
}

func TestSweepStaleRemovesOnlyOldInactive(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wtOldInactive, err := p.Prepare(ctx, "acme/repo#10", "", "")
	if err != nil {
		t.Fatalf("Prepare old-inactive: %v", err)
	}
	wtOldActive, err := p.Prepare(ctx, "acme/repo#11", "", "")
	if err != nil {
		t.Fatalf("Prepare old-active: %v", err)
	}
	wtNewInactive, err := p.Prepare(ctx, "acme/repo#12", "", "")
	if err != nil {
		t.Fatalf("Prepare new-inactive: %v", err)
	}

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(wtOldInactive.WorktreePath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(wtOldActive.WorktreePath, old, old); err != nil {
		t.Fatal(err)
	}
	// wtNewInactive keeps its just-created mtime.

	active := map[string]bool{
		filepath.Base(wtOldActive.WorktreePath): true,
	}

	removed, err := p.SweepStale(ctx, time.Hour, active)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(wtOldInactive.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("old+inactive worktree should have been removed: err = %v", err)
	}
	if _, err := os.Stat(wtOldActive.WorktreePath); err != nil {
		t.Errorf("old+active worktree should have been kept: %v", err)
	}
	if _, err := os.Stat(wtNewInactive.WorktreePath); err != nil {
		t.Errorf("new+inactive worktree should have been kept: %v", err)
	}
}
