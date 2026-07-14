package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUpsertBranch_InsertThenUpdate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	b := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1", BaseBranch: "main", Status: "open"}
	if err := s.UpsertBranch(ctx, b); err != nil {
		t.Fatalf("insert: %v", err)
	}

	got, err := s.GetBranch(ctx, "acme/a", "acme/a#1")
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if got.Status != "open" || got.AgentBranch != "knight/issue-1" || got.BaseBranch != "main" {
		t.Errorf("got %+v after insert", got)
	}

	b.Status = "pushed"
	b.PRNumber = 7
	b.PRURL = "https://github.com/acme/a/pull/7"
	if err := s.UpsertBranch(ctx, b); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err = s.GetBranch(ctx, "acme/a", "acme/a#1")
	if err != nil {
		t.Fatalf("GetBranch after update: %v", err)
	}
	if got.Status != "pushed" || got.PRNumber != 7 || got.PRURL != b.PRURL {
		t.Errorf("got %+v after update", got)
	}

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM branches`).Scan(&count); err != nil {
		t.Fatalf("counting branches: %v", err)
	}
	if count != 1 {
		t.Errorf("branches count = %d, want 1 (update path, not a duplicate insert)", count)
	}
}

func TestGetBranch_MostRecentlyUpdated(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	older := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1-a", Status: "closed", UpdatedAt: time.Now().Add(-time.Hour)}
	newer := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1-b", Status: "open", UpdatedAt: time.Now()}
	if err := s.UpsertBranch(ctx, older); err != nil {
		t.Fatalf("upsert older: %v", err)
	}
	if err := s.UpsertBranch(ctx, newer); err != nil {
		t.Fatalf("upsert newer: %v", err)
	}

	got, err := s.GetBranch(ctx, "acme/a", "acme/a#1")
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if got.AgentBranch != "knight/issue-1-b" {
		t.Errorf("got %+v, want the most recently updated branch (knight/issue-1-b)", got)
	}
}

func TestGetBranch_NotFound(t *testing.T) {
	s := newTestStore(t)
	_, err := s.GetBranch(context.Background(), "acme/a", "acme/a#1")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestGetPendingPlan_OnlyPendingConfirmation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	_, err := s.GetPendingPlan(ctx, "acme/a", "acme/a#1")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound with no branches at all", err)
	}

	open := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1-a", Status: "open"}
	if err := s.UpsertBranch(ctx, open); err != nil {
		t.Fatalf("upsert open: %v", err)
	}
	_, err = s.GetPendingPlan(ctx, "acme/a", "acme/a#1")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound with only an open branch present", err)
	}

	plan := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1-b", Status: "pending_confirmation", PlanText: "## Plan\n\ndo stuff"}
	if err := s.UpsertBranch(ctx, plan); err != nil {
		t.Fatalf("upsert plan: %v", err)
	}
	got, err := s.GetPendingPlan(ctx, "acme/a", "acme/a#1")
	if err != nil {
		t.Fatalf("GetPendingPlan: %v", err)
	}
	if got.AgentBranch != "knight/issue-1-b" || got.PlanText != plan.PlanText {
		t.Errorf("got %+v, want the pending_confirmation branch", got)
	}
}

func TestMarkBranchStatus(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	b := Branch{Repository: "acme/a", IssueID: "acme/a#1", AgentBranch: "knight/issue-1", Status: "open"}
	if err := s.UpsertBranch(ctx, b); err != nil {
		t.Fatalf("UpsertBranch: %v", err)
	}

	if err := s.MarkBranchStatus(ctx, "acme/a", "acme/a#1", "knight/issue-1", "merged"); err != nil {
		t.Fatalf("MarkBranchStatus: %v", err)
	}
	got, err := s.GetBranch(ctx, "acme/a", "acme/a#1")
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if got.Status != "merged" {
		t.Errorf("Status = %q, want merged", got.Status)
	}

	err = s.MarkBranchStatus(ctx, "acme/a", "acme/a#1", "no-such-branch", "merged")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound for unknown agent_branch", err)
	}
}
