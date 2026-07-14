package store

import (
	"context"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
)

func TestClaimNextJobForRepo_OnlyMatchingRepo(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	// Another repo's job is older, so a repo-agnostic claim would take it
	// first; the per-repo claim must skip it.
	jB := sampleJob("acme/b")
	jB.ID = "b1"
	jB.CreatedAt = base
	jA := sampleJob("acme/a")
	jA.ID = "a1"
	jA.CreatedAt = base.Add(time.Minute)

	for _, j := range []core.Job{jB, jA} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	claimed, ok, err := s.ClaimNextJobForRepo(ctx, "acme/a")
	if err != nil || !ok {
		t.Fatalf("ClaimNextJobForRepo: ok=%v err=%v", ok, err)
	}
	if claimed.ID != "a1" {
		t.Errorf("claimed = %s, want a1 (only acme/a is eligible)", claimed.ID)
	}
	if claimed.Status != core.StatusRunning {
		t.Errorf("status = %v, want running", claimed.Status)
	}
	if claimed.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", claimed.Attempts)
	}
}

func TestClaimNextJobForRepo_NothingForRepo(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	jB := sampleJob("acme/b")
	jB.ID = "b1"
	if err := s.CreateJob(ctx, jB); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// No pending job for acme/a even though acme/b has one.
	_, ok, err := s.ClaimNextJobForRepo(ctx, "acme/a")
	if err != nil {
		t.Fatalf("ClaimNextJobForRepo: %v", err)
	}
	if ok {
		t.Error("expected ok=false: no pending job for acme/a")
	}
}

func TestClaimNextJobForRepo_PerRepoSerialization(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	j1 := sampleJob("acme/a")
	j1.ID = "a1"
	j1.CreatedAt = base
	j2 := sampleJob("acme/a")
	j2.ID = "a2"
	j2.CreatedAt = base.Add(time.Minute)
	for _, j := range []core.Job{j1, j2} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatalf("CreateJob(%s): %v", j.ID, err)
		}
	}

	if _, ok, err := s.ClaimNextJobForRepo(ctx, "acme/a"); err != nil || !ok {
		t.Fatalf("first claim: ok=%v err=%v", ok, err)
	}
	// a2 must not be claimable while a1 is running (same repo).
	if _, ok, err := s.ClaimNextJobForRepo(ctx, "acme/a"); err != nil {
		t.Fatalf("second claim: %v", err)
	} else if ok {
		t.Error("expected ok=false while acme/a has a running job")
	}

	if err := s.TransitionJob(ctx, "a1", core.StatusRunning, core.StatusCompleted, JobUpdate{}); err != nil {
		t.Fatalf("TransitionJob: %v", err)
	}
	claimed, ok, err := s.ClaimNextJobForRepo(ctx, "acme/a")
	if err != nil || !ok {
		t.Fatalf("third claim: ok=%v err=%v", ok, err)
	}
	if claimed.ID != "a2" {
		t.Errorf("claimed = %s, want a2 after a1 completed", claimed.ID)
	}
}
