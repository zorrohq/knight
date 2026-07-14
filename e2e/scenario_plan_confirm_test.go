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

// TestPlanThenConfirm drives plan mode: "@knight PLAN ..." produces a plan
// comment and a pending_confirmation branch record; "@knight CONFIRM" then
// starts an implement run whose prompt embeds the approved plan (marked by
// the "Approved Plan" text the watch/prompt package prepends — see
// internal/watch/prompt.go's approvedPlanPrefix/"## Approved Plan" header).
func TestPlanThenConfirm(t *testing.T) {
	e := newEnv(t, nil)

	const planText = "1. Rename greet() to greeting().\n2. Add a test."

	var mu sync.Mutex
	var recordedPrompts []string

	e.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		mu.Lock()
		recordedPrompts = append(recordedPrompts, req.Prompt)
		mu.Unlock()

		if req.Mode == core.ModePlan {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "PLAN.md"), []byte(planText), 0o644); err != nil {
				return core.RunResult{}, err
			}
			return core.RunResult{Status: "completed", FinalMessage: planText}, nil
		}

		// Implement run following CONFIRM.
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "greeting.txt"), []byte("renamed\n"), 0o644); err != nil {
			return core.RunResult{}, err
		}
		return core.RunResult{
			Status:       "completed",
			FinalMessage: "Implemented the approved plan",
			SessionData:  []byte(`{"turn":1}` + "\n"),
			SessionFile:  "session.json",
		}, nil
	}

	ctx := context.Background()
	if err := e.engine.Start(ctx); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}
	defer stopEngine(t, e.engine)

	time.Sleep(1500 * time.Millisecond)

	e.fix.addIssueComment("@knight PLAN refactor greeting", "carol")
	planJob := waitForJob(t, e.store, "acme/demo", 15*time.Second)
	planJob = waitForStatus(t, e.store, planJob.ID, core.StatusCompleted, 20*time.Second)
	if planJob.Mode != core.ModePlan {
		t.Fatalf("planJob.Mode = %q, want %q", planJob.Mode, core.ModePlan)
	}

	plan := false
	for _, c := range e.fix.postedCommentsSnapshot() {
		if c.Number == 7 && strings.Contains(c.Body, "<!-- knight-plan -->") && strings.Contains(c.Body, "@knight CONFIRM") {
			plan = true
		}
	}
	if !plan {
		t.Errorf("no plan comment with the CONFIRM instructions was posted")
	}

	e.fix.addIssueComment("@knight CONFIRM", "carol")
	jobs := waitForJobCount(t, e.store, "acme/demo", 2, 15*time.Second)
	// ListJobs is newest-first; jobs[0] is the CONFIRM-triggered job.
	confirmJob := waitForStatus(t, e.store, jobs[0].ID, core.StatusCompleted, 20*time.Second)
	if confirmJob.Mode != core.ModeImplement {
		t.Fatalf("confirmJob.Mode = %q, want %q", confirmJob.Mode, core.ModeImplement)
	}
	if confirmJob.PRURL == "" {
		t.Errorf("confirmJob.PRURL is empty, want a PR URL")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(recordedPrompts) != 2 {
		t.Fatalf("recordedPrompts = %d, want 2 (plan run + implement run)", len(recordedPrompts))
	}
	if !strings.Contains(recordedPrompts[1], "Approved Plan") {
		t.Errorf("implement run's prompt does not contain %q:\n%s", "Approved Plan", recordedPrompts[1])
	}
	if !strings.Contains(recordedPrompts[1], planText) {
		t.Errorf("implement run's prompt does not embed the approved plan text")
	}
}
