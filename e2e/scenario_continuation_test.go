//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
)

// TestContinuation covers a second issue comment (after job 1 completes)
// triggering a second run that continues job 1's session: the store's
// SessionPath materialization round-trips run 1's SessionData byte-for-byte,
// and the continuation run's prompt takes the continuation template's form
// (internal/prompts/defaults/continuation.md — "[Workspace: ...]" with no
// system preamble) rather than the fresh-run system template.
func TestContinuation(t *testing.T) {
	e := newEnv(t, nil)

	const run1Session = `{"turn":1}` + "\n"

	var mu sync.Mutex
	var sessionPathContentAtRun2 []byte
	var run2Prompt string
	var run2SawSessionPath bool

	e.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		if req.SessionPath == "" {
			// First run: fresh implement, no prior session.
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "greeting.txt"), []byte("hello\n"), 0o644); err != nil {
				return core.RunResult{}, err
			}
			return core.RunResult{
				Status:       "completed",
				FinalMessage: "Added greeting.txt",
				SessionData:  []byte(run1Session),
				SessionFile:  "session.json",
			}, nil
		}

		// Continuation run: read SessionPath now — the pipeline removes the
		// materialized copy right after Run returns.
		data, err := os.ReadFile(req.SessionPath)
		if err != nil {
			return core.RunResult{}, err
		}
		mu.Lock()
		sessionPathContentAtRun2 = data
		run2Prompt = req.Prompt
		run2SawSessionPath = true
		mu.Unlock()

		if werr := os.WriteFile(filepath.Join(req.WorktreePath, "favicon.txt"), []byte("ico\n"), 0o644); werr != nil {
			return core.RunResult{}, werr
		}
		return core.RunResult{
			Status:       "completed",
			FinalMessage: "Added favicon.txt",
			SessionData:  []byte(`{"turn":2}` + "\n"),
			SessionFile:  "session.json",
		}, nil
	}

	ctx := context.Background()
	if err := e.engine.Start(ctx); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}
	defer stopEngine(t, e.engine)

	time.Sleep(1500 * time.Millisecond)

	e.fix.addIssueComment("@knight add a greeting file", "carol")
	job1 := waitForJob(t, e.store, "acme/demo", 15*time.Second)
	job1 = waitForStatus(t, e.store, job1.ID, core.StatusCompleted, 20*time.Second)

	e.fix.addIssueComment("@knight now also add a favicon", "carol")
	jobs := waitForJobCount(t, e.store, "acme/demo", 2, 15*time.Second)
	// ListJobs is newest-first; jobs[0] is the second comment's job.
	job2 := waitForStatus(t, e.store, jobs[0].ID, core.StatusCompleted, 20*time.Second)
	if job2.ID == job1.ID {
		t.Fatalf("second job has the same ID as the first")
	}

	mu.Lock()
	defer mu.Unlock()
	if !run2SawSessionPath {
		t.Fatalf("continuation run never received a non-empty SessionPath")
	}
	if string(sessionPathContentAtRun2) != run1Session {
		t.Errorf("materialized SessionPath content = %q, want run 1's SessionData %q", sessionPathContentAtRun2, run1Session)
	}
	if !strings.Contains(run2Prompt, "[Workspace:") {
		t.Errorf("continuation prompt does not take the continuation template's form:\n%s", run2Prompt)
	}
	if strings.Contains(run2Prompt, "## Working Environment") {
		t.Errorf("continuation prompt should not include the fresh-run system preamble:\n%s", run2Prompt)
	}
}
