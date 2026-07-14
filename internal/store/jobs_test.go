package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
)

func sampleJob(repo string) core.Job {
	return core.Job{
		TraceID:      "trace-1",
		Repo:         repo,
		IssueNumber:  42,
		IssueID:      repo + "#42",
		Kind:         core.EventIssueComment,
		EventKey:     "comment:1",
		Instructions: "do the thing",
		IssueContext: "## title\n\nbody",
		CommentID:    1,
		Author:       "octocat",
		Mode:         core.ModeImplement,
		MaxAttempts:  2,
	}
}

func TestCreateGetListJob_RoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	job := sampleJob("acme/widgets")
	job.ID = "job-1"
	job.Status = core.StatusRunning // must be forced back to pending by CreateJob
	if err := s.CreateJob(ctx, job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.Status != core.StatusPending {
		t.Errorf("Status = %v, want pending (forced regardless of input)", got.Status)
	}
	if got.Repo != job.Repo || got.TraceID != job.TraceID || got.IssueNumber != job.IssueNumber ||
		got.IssueID != job.IssueID || got.Kind != job.Kind || got.EventKey != job.EventKey ||
		got.Instructions != job.Instructions || got.IssueContext != job.IssueContext ||
		got.CommentID != job.CommentID || got.Author != job.Author || got.Mode != job.Mode ||
		got.MaxAttempts != job.MaxAttempts {
		t.Errorf("round-tripped job mismatch:\n got  %+v\n want fields from %+v", got, job)
	}
	if !got.StartedAt.IsZero() {
		t.Errorf("StartedAt should be zero until first run, got %v", got.StartedAt)
	}
	if !got.FinishedAt.IsZero() {
		t.Errorf("FinishedAt should be zero until terminal, got %v", got.FinishedAt)
	}
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
	if got.UpdatedAt.IsZero() {
		t.Error("UpdatedAt should be set")
	}

	events, err := s.ListJobEvents(ctx, "job-1")
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	if len(events) != 1 || events[0].Stage != core.StageQueued {
		t.Errorf("events = %+v, want single %q event", events, core.StageQueued)
	}

	list, err := s.ListJobs(ctx, JobFilter{})
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(list) != 1 || list[0].ID != "job-1" {
		t.Errorf("ListJobs = %+v, want [job-1]", list)
	}

	list, err = s.ListJobs(ctx, JobFilter{Status: core.StatusPending, Repo: "acme/widgets"})
	if err != nil {
		t.Fatalf("ListJobs filtered: %v", err)
	}
	if len(list) != 1 {
		t.Errorf("filtered ListJobs = %d, want 1", len(list))
	}

	list, err = s.ListJobs(ctx, JobFilter{Status: core.StatusRunning})
	if err != nil {
		t.Fatalf("ListJobs filtered running: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("filtered running ListJobs = %d, want 0", len(list))
	}
}

func TestGetJob_NotFound(t *testing.T) {
	s := newTestStore(t)
	_, err := s.GetJob(context.Background(), "does-not-exist")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestListJobs_NewestFirstAndDefaultLimit(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	j1 := sampleJob("acme/a")
	j1.ID = "j1"
	j1.CreatedAt = base
	j2 := sampleJob("acme/a")
	j2.ID = "j2"
	j2.CreatedAt = base.Add(time.Minute)
	j3 := sampleJob("acme/a")
	j3.ID = "j3"
	j3.CreatedAt = base.Add(2 * time.Minute)

	for _, j := range []core.Job{j1, j2, j3} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	list, err := s.ListJobs(ctx, JobFilter{})
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("len = %d, want 3", len(list))
	}
	if list[0].ID != "j3" || list[1].ID != "j2" || list[2].ID != "j1" {
		t.Errorf("order = %v, %v, %v; want j3, j2, j1", list[0].ID, list[1].ID, list[2].ID)
	}

	list, err = s.ListJobs(ctx, JobFilter{Limit: 1})
	if err != nil {
		t.Fatalf("ListJobs limited: %v", err)
	}
	if len(list) != 1 || list[0].ID != "j3" {
		t.Errorf("limited ListJobs = %+v, want [j3]", list)
	}
}

func TestClaimNextJob_OldestAndPerRepoSerialization(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	jA1 := sampleJob("acme/a")
	jA1.ID = "a1"
	jA1.CreatedAt = base
	jA2 := sampleJob("acme/a")
	jA2.ID = "a2"
	jA2.CreatedAt = base.Add(time.Minute)
	jB1 := sampleJob("acme/b")
	jB1.ID = "b1"
	jB1.CreatedAt = base.Add(30 * time.Second)

	for _, j := range []core.Job{jA1, jA2, jB1} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	claimed, ok, err := s.ClaimNextJob(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextJob 1: ok=%v err=%v", ok, err)
	}
	if claimed.ID != "a1" {
		t.Errorf("claimed = %s, want a1 (oldest overall)", claimed.ID)
	}
	if claimed.Status != core.StatusRunning {
		t.Errorf("status = %v, want running", claimed.Status)
	}
	if claimed.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", claimed.Attempts)
	}
	if claimed.StartedAt.IsZero() {
		t.Error("StartedAt should be set")
	}

	// a2 is skipped: repo acme/a already has a running job. b1 is claimed next.
	claimed2, ok, err := s.ClaimNextJob(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextJob 2: ok=%v err=%v", ok, err)
	}
	if claimed2.ID != "b1" {
		t.Errorf("claimed2 = %s, want b1", claimed2.ID)
	}

	// Nothing else eligible: a2 is pending but its repo is still running.
	_, ok, err = s.ClaimNextJob(ctx)
	if err != nil {
		t.Fatalf("ClaimNextJob 3: %v", err)
	}
	if ok {
		t.Error("expected ok=false while acme/a still has a running job")
	}

	// Completing a1 frees up acme/a for a2.
	if err := s.TransitionJob(ctx, "a1", core.StatusRunning, core.StatusCompleted, JobUpdate{}); err != nil {
		t.Fatalf("TransitionJob: %v", err)
	}
	claimed3, ok, err := s.ClaimNextJob(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextJob 4: ok=%v err=%v", ok, err)
	}
	if claimed3.ID != "a2" {
		t.Errorf("claimed3 = %s, want a2", claimed3.ID)
	}
}

func TestClaimNextJob_NothingEligible(t *testing.T) {
	s := newTestStore(t)
	_, ok, err := s.ClaimNextJob(context.Background())
	if err != nil {
		t.Fatalf("ClaimNextJob: %v", err)
	}
	if ok {
		t.Error("expected ok=false with no jobs at all")
	}
}

func TestClaimNextJob_ConcurrentClaimsNeverDoubleClaim(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	const numJobs = 5
	for i := 0; i < numJobs; i++ {
		j := sampleJob(fmt.Sprintf("acme/repo-%d", i))
		j.ID = fmt.Sprintf("job-%d", i)
		j.CreatedAt = time.Now().Add(-time.Duration(numJobs-i) * time.Minute)
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	const numWorkers = 10
	var wg sync.WaitGroup
	claims := make(chan string, numWorkers*numJobs)
	errs := make(chan error, numWorkers*numJobs)

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				job, ok, err := s.ClaimNextJob(ctx)
				if err != nil {
					errs <- err
					return
				}
				if !ok {
					return
				}
				claims <- job.ID
			}
		}()
	}
	wg.Wait()
	close(claims)
	close(errs)

	for err := range errs {
		t.Errorf("ClaimNextJob error: %v", err)
	}

	seen := make(map[string]int)
	for id := range claims {
		seen[id]++
	}
	if len(seen) != numJobs {
		t.Fatalf("claimed %d distinct jobs, want %d: %v", len(seen), numJobs, seen)
	}
	for id, count := range seen {
		if count != 1 {
			t.Errorf("job %s claimed %d times, want exactly 1", id, count)
		}
	}

	pending, running, err := s.CountJobs(ctx)
	if err != nil {
		t.Fatalf("CountJobs: %v", err)
	}
	if pending != 0 || running != numJobs {
		t.Errorf("pending=%d running=%d, want 0,%d", pending, running, numJobs)
	}
}

func TestTransitionJob_LegalPath(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if err := s.TransitionJob(ctx, "job-1", core.StatusPending, core.StatusRunning, JobUpdate{}); err != nil {
		t.Fatalf("pending->running: %v", err)
	}

	msg := "final message"
	if err := s.TransitionJob(ctx, "job-1", core.StatusRunning, core.StatusCompleted, JobUpdate{FinalMessage: &msg}); err != nil {
		t.Fatalf("running->completed: %v", err)
	}

	got, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != core.StatusCompleted {
		t.Errorf("Status = %v, want completed", got.Status)
	}
	if got.FinalMessage != msg {
		t.Errorf("FinalMessage = %q, want %q", got.FinalMessage, msg)
	}
	if got.FinishedAt.IsZero() {
		t.Error("FinishedAt should be set on terminal transition")
	}

	events, err := s.ListJobEvents(ctx, "job-1")
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	wantStages := []string{core.StageQueued, "status:running", "status:completed"}
	if len(events) != len(wantStages) {
		t.Fatalf("events = %+v, want %d entries", events, len(wantStages))
	}
	for i, stage := range wantStages {
		if events[i].Stage != stage {
			t.Errorf("events[%d].Stage = %q, want %q", i, events[i].Stage, stage)
		}
	}
}

func TestTransitionJob_IllegalTransition(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if err := s.TransitionJob(ctx, "job-1", core.StatusPending, core.StatusRunning, JobUpdate{}); err != nil {
		t.Fatalf("pending->running: %v", err)
	}
	if err := s.TransitionJob(ctx, "job-1", core.StatusRunning, core.StatusCompleted, JobUpdate{}); err != nil {
		t.Fatalf("running->completed: %v", err)
	}

	err := s.TransitionJob(ctx, "job-1", core.StatusCompleted, core.StatusRunning, JobUpdate{})
	if !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("err = %v, want ErrInvalidTransition", err)
	}
}

func TestTransitionJob_StaleState(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// Job is actually pending; claiming it changed underneath via a wrong
	// `from` (running) hits the optimistic WHERE and matches zero rows.
	err := s.TransitionJob(ctx, "job-1", core.StatusRunning, core.StatusCompleted, JobUpdate{})
	if !errors.Is(err, ErrStaleState) {
		t.Errorf("err = %v, want ErrStaleState", err)
	}
}

func TestRecoverStuckJobs(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	j1 := sampleJob("acme/a")
	j1.ID = "job-1"
	j2 := sampleJob("acme/b")
	j2.ID = "job-2"
	j3 := sampleJob("acme/c")
	j3.ID = "job-3"
	for _, j := range []core.Job{j1, j2, j3} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	// Claim job-1 and job-2 (distinct repos) into running; job-3 stays pending.
	if _, ok, err := s.ClaimNextJob(ctx); err != nil || !ok {
		t.Fatalf("claim 1: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.ClaimNextJob(ctx); err != nil || !ok {
		t.Fatalf("claim 2: ok=%v err=%v", ok, err)
	}

	n, err := s.RecoverStuckJobs(ctx)
	if err != nil {
		t.Fatalf("RecoverStuckJobs: %v", err)
	}
	if n != 2 {
		t.Errorf("n = %d, want 2", n)
	}

	got1, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob job-1: %v", err)
	}
	got2, err := s.GetJob(ctx, "job-2")
	if err != nil {
		t.Fatalf("GetJob job-2: %v", err)
	}
	got3, err := s.GetJob(ctx, "job-3")
	if err != nil {
		t.Fatalf("GetJob job-3: %v", err)
	}
	if got1.Status != core.StatusFailed || got1.LastError == "" {
		t.Errorf("job-1 = %+v, want failed with a last_error", got1)
	}
	if got2.Status != core.StatusFailed {
		t.Errorf("job-2 = %+v, want failed", got2)
	}
	if got3.Status != core.StatusPending {
		t.Errorf("job-3 = %+v, want to remain pending", got3)
	}

	// Second sweep finds nothing left running.
	n2, err := s.RecoverStuckJobs(ctx)
	if err != nil {
		t.Fatalf("RecoverStuckJobs 2: %v", err)
	}
	if n2 != 0 {
		t.Errorf("n2 = %d, want 0", n2)
	}
}

func TestCancelPendingJob(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if err := s.CancelPendingJob(ctx, "job-1"); err != nil {
		t.Fatalf("CancelPendingJob: %v", err)
	}
	got, err := s.GetJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != core.StatusCancelled {
		t.Errorf("Status = %v, want cancelled", got.Status)
	}
}

func TestRetryFailedJob(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	j.MaxAttempts = 2
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	claimed, ok, err := s.ClaimNextJob(ctx)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if claimed.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", claimed.Attempts)
	}

	errMsg := "boom"
	if err := s.TransitionJob(ctx, "job-1", core.StatusRunning, core.StatusFailed, JobUpdate{LastError: &errMsg}); err != nil {
		t.Fatalf("fail: %v", err)
	}

	// attempts(1) < max_attempts(2): retry should NOT bump max_attempts.
	retried, err := s.RetryFailedJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("RetryFailedJob: %v", err)
	}
	if retried.Status != core.StatusPending {
		t.Errorf("Status = %v, want pending", retried.Status)
	}
	if retried.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1 (preserved)", retried.Attempts)
	}
	if retried.MaxAttempts != 2 {
		t.Errorf("MaxAttempts = %d, want 2 (unchanged)", retried.MaxAttempts)
	}

	claimed2, ok, err := s.ClaimNextJob(ctx)
	if err != nil || !ok {
		t.Fatalf("claim 2: ok=%v err=%v", ok, err)
	}
	if claimed2.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", claimed2.Attempts)
	}
	if err := s.TransitionJob(ctx, "job-1", core.StatusRunning, core.StatusFailed, JobUpdate{LastError: &errMsg}); err != nil {
		t.Fatalf("fail 2: %v", err)
	}

	// attempts(2) >= max_attempts(2): exhausted, so retry bumps max_attempts to attempts+1 = 3.
	retried2, err := s.RetryFailedJob(ctx, "job-1")
	if err != nil {
		t.Fatalf("RetryFailedJob 2: %v", err)
	}
	if retried2.MaxAttempts != 3 {
		t.Errorf("MaxAttempts = %d, want 3", retried2.MaxAttempts)
	}
	if retried2.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2 (preserved)", retried2.Attempts)
	}
}

func TestRetryFailedJob_NotFailed(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	_, err := s.RetryFailedJob(ctx, "job-1")
	if !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("err = %v, want ErrInvalidTransition", err)
	}
}

func TestAppendAndListJobEvents(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j := sampleJob("acme/a")
	j.ID = "job-1"
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if err := s.AppendJobEvent(ctx, "job-1", core.StageRunningAgent, "step 1"); err != nil {
		t.Fatalf("AppendJobEvent: %v", err)
	}
	if err := s.AppendJobEvent(ctx, "job-1", core.StageCommitting, "step 2"); err != nil {
		t.Fatalf("AppendJobEvent: %v", err)
	}

	events, err := s.ListJobEvents(ctx, "job-1")
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	wantStages := []string{core.StageQueued, core.StageRunningAgent, core.StageCommitting}
	if len(events) != len(wantStages) {
		t.Fatalf("events = %+v, want %d", events, len(wantStages))
	}
	for i, stage := range wantStages {
		if events[i].Stage != stage {
			t.Errorf("events[%d].Stage = %q, want %q", i, events[i].Stage, stage)
		}
	}
}

func TestCountJobs(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	j1 := sampleJob("acme/a")
	j1.ID = "job-1"
	j2 := sampleJob("acme/b")
	j2.ID = "job-2"
	j3 := sampleJob("acme/c")
	j3.ID = "job-3"
	for _, j := range []core.Job{j1, j2, j3} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}
	if _, ok, err := s.ClaimNextJob(ctx); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	pending, running, err := s.CountJobs(ctx)
	if err != nil {
		t.Fatalf("CountJobs: %v", err)
	}
	if pending != 2 || running != 1 {
		t.Errorf("pending=%d running=%d, want 2,1", pending, running)
	}
}
