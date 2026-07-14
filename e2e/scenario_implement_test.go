//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
)

// TestImplementFlow drives the full pipeline: a triggering comment on issue
// #7 gets a 👀 reaction, a worktree is created off the user's clone (which
// is left untouched), the fake harness writes a file, the commit lands on
// branch knight/acme-demo-7 in the bare origin, a PR is created with the
// expected title/head/base/body, a PR-link comment is posted, the job
// completes with PRURL set, and the session is persisted to the store.
func TestImplementFlow(t *testing.T) {
	e := newEnv(t, nil)

	e.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "greeting.txt"), []byte("hello from knight\n"), 0o644); err != nil {
			return core.RunResult{}, err
		}
		return core.RunResult{
			Status:       "completed",
			FinalMessage: "Added greeting.txt",
			Iterations:   1,
			SessionData:  []byte(`{"turn":1}` + "\n"),
			SessionFile:  "session.json",
		}, nil
	}

	ctx := context.Background()
	if err := e.engine.Start(ctx); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}
	defer stopEngine(t, e.engine)

	beforeHead := mustGit(t, e.clone, "rev-parse", "HEAD")

	// Let the eager first poll (which only anchors the cursors — the poller
	// never replays history) run before the triggering comment exists.
	time.Sleep(1500 * time.Millisecond)

	e.fix.addIssueComment("@knight add a greeting file", "carol")

	job := waitForJob(t, e.store, "acme/demo", 15*time.Second)
	job = waitForStatus(t, e.store, job.ID, core.StatusCompleted, 20*time.Second)

	if job.PRURL == "" {
		t.Fatalf("job.PRURL is empty, want a PR URL")
	}

	// 👀 reaction on the triggering comment.
	found := false
	for _, r := range e.fix.reactionsSnapshot() {
		if strings.HasPrefix(r.Target, "comment:") && r.Emoji == "eyes" {
			found = true
		}
	}
	if !found {
		t.Errorf("no eyes reaction recorded on the triggering comment")
	}

	// PR captured with the right fields.
	prs := e.fix.createPRCallsSnapshot()
	if len(prs) != 1 {
		t.Fatalf("createPRCalls = %d, want 1", len(prs))
	}
	pr := prs[0]
	if pr.Head != "knight/acme-demo-7" {
		t.Errorf("PR head = %q, want %q", pr.Head, "knight/acme-demo-7")
	}
	if pr.Base != "main" {
		t.Errorf("PR base = %q, want %q", pr.Base, "main")
	}
	if !strings.Contains(pr.Body, "Resolves #7") {
		t.Errorf("PR body = %q, want it to contain %q", pr.Body, "Resolves #7")
	}
	if job.PRURL != "https://example.test/acme/demo/pull/100" {
		t.Errorf("job.PRURL = %q, want the mock's PR URL", job.PRURL)
	}

	// Issue comment with the PR link.
	comments := e.fix.postedCommentsSnapshot()
	linked := false
	for _, c := range comments {
		if c.Number == 7 && strings.Contains(c.Body, job.PRURL) {
			linked = true
		}
	}
	if !linked {
		t.Errorf("no issue comment linking the PR was posted; got %+v", comments)
	}

	// Commit landed on knight/acme-demo-7 in the bare origin.
	out := mustGit(t, e.origin, "show-ref", "refs/heads/knight/acme-demo-7")
	if strings.TrimSpace(out) == "" {
		t.Errorf("branch knight/acme-demo-7 not found in origin")
	}
	log := mustGit(t, e.origin, "log", "knight/acme-demo-7", "-1", "--name-only")
	if !strings.Contains(log, "greeting.txt") {
		t.Errorf("commit on knight/acme-demo-7 does not touch greeting.txt: %s", log)
	}

	// Session persisted.
	_, data, err := e.store.LoadSession(context.Background(), job.IssueID, e.paths.SessionsDir())
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if !strings.Contains(string(data), `"turn":1`) {
		t.Errorf("persisted session data = %q, want it to contain the run's SessionData", data)
	}

	// The user's clone was never touched: same HEAD, clean working tree.
	afterHead := mustGit(t, e.clone, "rev-parse", "HEAD")
	if beforeHead != afterHead {
		t.Errorf("user clone HEAD changed: before %q after %q", beforeHead, afterHead)
	}
	status := mustGit(t, e.clone, "status", "--short")
	if strings.TrimSpace(status) != "" {
		t.Errorf("user clone working tree is dirty: %q", status)
	}
}
