# Spec 20 — `internal/gitops` — REV 2 (local-clone worktrees)

REV 2: no sandbox clone — worktrees are created off the USER'S local repository
(knight runs inside it). Push uses the user's existing git credentials/remote; the
PAT is NOT injected into git URLs (it stays API-only). Shells out to system `git`.
Depends on: `internal/core`, `internal/store` (Slug), `internal/gh`. Commit messages
via a consumer-side interface defined IN THIS PACKAGE (implemented by `internal/llm`,
built in parallel — do not import it):

```go
type CommitMessager interface {
	GenerateBoth(ctx context.Context, job core.Job, diff string) (subject, changelog string)
}
```

## Shared helpers

```go
func ScrubCredentials(s string) string
// regexp (https?://)([^@\s]+@) → $1<redacted>@ — applied to EVERY error/log line
// that could contain a remote URL (user remotes may embed tokens).
```

`run`: exec git with 120 s timeout, captured output; non-zero exit → error
`ScrubCredentials(stderr|stdout|"command failed: git …")`.

## Provisioner

```go
type Provisioner struct{ /* repoDir, worktreesRoot string; logger */ }
func NewProvisioner(repoDir, worktreesRoot string, logger *slog.Logger) *Provisioner
// repoDir: the user's clone (config.DetectRepo().Dir).
// worktreesRoot: <data>/sandboxes/<repo-key> (watch computes it).

type Worktree struct {
	RepoDir      string // user's clone
	WorktreePath string // <worktreesRoot>/<issue-slug>
	Branch       string
	BaseBranch   string
}

func (p *Provisioner) Prepare(ctx context.Context, issueID, baseBranch, branchName string) (Worktree, error)
```

`Prepare`:
1. File lock `<worktreesRoot>/.repo.lock` (create-excl + PID, stale takeover after
   10 min) — serializes worktree ops across knight processes/workers.
2. `git fetch origin --prune` in repoDir. **Never** checkout/reset/clean in repoDir
   (invariant #4: the user's working tree is untouchable).
3. Resolve base: arg → `origin/HEAD` symbolic-ref → "main". Verify
   `origin/<base>` resolves; error with hint if not.
4. Branch: branchName arg (reuse from branches table) or `knight/<issue-slug>`
   (`store.Slug(issueID)`). branchRef = `origin/<branch>` if it verifies (prior
   pushed work), else "".
5. Teardown-then-create (v1 sequence, from repoDir):
   `git worktree remove --force <path>` (ignore err) → `rm -rf` if dir remains →
   `git worktree prune --expire=now` → if branchRef: `git branch -D <branch>`
   (ignore err) → `git worktree add -B <branch> <path> <branchRef | origin/<base>>`.
6. Return Worktree.

```go
func (p *Provisioner) Remove(ctx context.Context, wt Worktree) error
// under the lock: worktree remove --force (fallback rm -rf) + branch -D (ignore err)
func (p *Provisioner) SweepStale(ctx context.Context, maxAge time.Duration, active map[string]bool) (int, error)
// remove worktree dirs under worktreesRoot older than maxAge and not active;
// use `git worktree remove --force` per dir then prune (a bare rm leaves git metadata).
```

## Finalizer

```go
type FinalizeInput struct {
	Job          core.Job
	Wt           Worktree
	GitUserName, GitUserEmail string
	BotName, BotEmail         string
}
type FinalizeResult struct {
	HasChanges, CommitCreated, PushCompleted bool
	CommitSHA, CommitMessage, PRURL          string
}
type Finalizer struct{ /* gh *gh.Client, commits CommitMessager, store *store.Store, logger */ }
func NewFinalizer(ghc *gh.Client, commits CommitMessager, st *store.Store, logger *slog.Logger) *Finalizer
func (f *Finalizer) Finalize(ctx context.Context, in FinalizeInput, progress func(stage, msg string)) (FinalizeResult, error)
```

Behavior (v1 port; steps run in the worktree):
1. `git diff -- .` + `git status --short` → hasChanges. Plan mode: return zero result.
2. No changes → notify issue:
   - existing open PR for branch → `"Hey @<author>! Looks like I already worked on this — there's a PR with my changes here: <url>\n\nTag me with `@knight` if you'd like me to make any adjustments."`
   - else → `"Hey @<author>! I reviewed the codebase but didn't find anything to change.\n\nTag me with `@knight` if I missed something or you'd like me to try a different approach."`
   ("Hey!" when author empty.) Return.
3. `commits.GenerateBoth` → subject/changelog. Commit message = subject +
   `"\n\nCo-authored-by: <BotName> <<BotEmail>>"`. `git config user.name/email`
   (input values, local to worktree), `git add --all`, `git commit -m`, short SHA.
4. Push: `git push --set-upstream origin <branch>` — user's existing auth; on auth
   failure the error hint says to check `git push` works from this repo.
5. PR: `gh.DefaultBranch` → base. Title `"feat: <kind> for <issueID>"`.
   Body = changelog + `"\n\n---\n\nResolves #<issueNumber>"` (when > 0) +
   `"\n\n---\n\n🤖 This PR was created by <BotName> on behalf of @<author>."`
   `FindOpenPR` FIRST → exists: post changelog as PR comment; else CreatePR.
6. Notify issue: `"Hey @<author>! I've opened a PR for your review: <url>"` /
   `"… I've pushed updates to the existing PR: <url>"` + when SHA present
   `"\n\n<!-- knight -->\nCommit: `<sha>`"`.
7. `store.MarkBranchStatus` → `pushed` when pushed else `open`.
8. progress stages: committing, pushing, creating_pr, notifying. Notification
   failures log-only; commit/push failures return error.

## Required tests (real git in t.TempDir; gh faked via WithBaseURL httptest)

- ScrubCredentials table test.
- Fixture: "user clone" = clone of a local bare "origin". Prepare: creates worktree
  + branch from origin/main; user clone's checked-out branch and working tree
  UNTOUCHED (assert `git status --porcelain` empty in repoDir and HEAD unchanged);
  reuse path when origin/<branch> exists picks up prior pushed work; teardown
  recreates over leftover dir/registered-worktree/branch; concurrent Prepare
  serializes via lock.
- Remove cleans worktree + branch. SweepStale removes only old+inactive.
- Finalize: no-changes comment bodies (both variants); commit w/ co-author trailer;
  push lands branch in the bare origin; PR created (title/head/base/body asserted)
  vs PR-comment when one exists; plan-mode no-op; branch status updated.
