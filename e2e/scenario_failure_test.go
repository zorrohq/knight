//go:build e2e

package e2e

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
)

// TestFailureComment covers the failure path scoped down from "retry" per
// spec 51 scenario 3 (see e2e/README.md for the full rationale): the fake
// harness fails on its single attempt (MaxAttempts=1), so the job goes
// straight to failed with no retry, and an error comment lands on the
// issue. Multi-attempt retry timing/backoff itself is exercised by
// internal/watch's own in-package tests against the exported retryDelay
// test seam, which this out-of-package e2e suite has no access to.
func TestFailureComment(t *testing.T) {
	e := newEnv(t, func(cfg *config.Config) {
		cfg.MaxAttempts = 1
	})

	e.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		return core.RunResult{}, errors.New("boom: simulated harness failure")
	}

	ctx := context.Background()
	if err := e.engine.Start(ctx); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}
	defer stopEngine(t, e.engine)

	time.Sleep(1500 * time.Millisecond)

	e.fix.addIssueComment("@knight please break", "carol")

	job := waitForJob(t, e.store, "acme/demo", 15*time.Second)
	job = waitForStatus(t, e.store, job.ID, core.StatusFailed, 20*time.Second)

	if !strings.Contains(job.LastError, "boom") {
		t.Errorf("job.LastError = %q, want it to mention the harness failure", job.LastError)
	}
	if job.Attempts != 1 {
		t.Errorf("job.Attempts = %d, want 1 (MaxAttempts=1, no retry)", job.Attempts)
	}

	errored := false
	for _, c := range e.fix.postedCommentsSnapshot() {
		if c.Number == 7 && strings.Contains(c.Body, "unexpected error") {
			errored = true
		}
	}
	if !errored {
		t.Errorf("no error comment was posted to the issue")
	}
}
