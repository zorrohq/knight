package store

import (
	"context"
	"testing"
	"time"
)

func TestMarkEventSeen(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	first, err := s.MarkEventSeen(ctx, "comment:1", "acme/a")
	if err != nil {
		t.Fatalf("MarkEventSeen: %v", err)
	}
	if !first {
		t.Error("expected first mark to be true (newly inserted)")
	}

	second, err := s.MarkEventSeen(ctx, "comment:1", "acme/a")
	if err != nil {
		t.Fatalf("MarkEventSeen 2: %v", err)
	}
	if second {
		t.Error("expected duplicate mark to be false")
	}

	// Different key is independent.
	third, err := s.MarkEventSeen(ctx, "comment:2", "acme/a")
	if err != nil {
		t.Fatalf("MarkEventSeen 3: %v", err)
	}
	if !third {
		t.Error("expected a different key to be newly inserted")
	}
}

func TestPruneSeenEvents(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	old := time.Now().Add(-48 * time.Hour).Unix()
	recent := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO seen_events (key, repo, created_at) VALUES (?,?,?)`, "old", "acme/a", old); err != nil {
		t.Fatalf("seed old: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO seen_events (key, repo, created_at) VALUES (?,?,?)`, "recent", "acme/a", recent); err != nil {
		t.Fatalf("seed recent: %v", err)
	}

	n, err := s.PruneSeenEvents(ctx, 24*time.Hour)
	if err != nil {
		t.Fatalf("PruneSeenEvents: %v", err)
	}
	if n != 1 {
		t.Errorf("pruned = %d, want 1", n)
	}

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM seen_events`).Scan(&count); err != nil {
		t.Fatalf("counting seen_events: %v", err)
	}
	if count != 1 {
		t.Errorf("remaining = %d, want 1 (only recent should survive)", count)
	}

	var remainingKey string
	if err := s.db.QueryRowContext(ctx, `SELECT key FROM seen_events`).Scan(&remainingKey); err != nil {
		t.Fatalf("reading remaining key: %v", err)
	}
	if remainingKey != "recent" {
		t.Errorf("remaining key = %q, want %q", remainingKey, "recent")
	}
}

func TestPollState_UpsertRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	etag, cursor, err := s.GetPollState(ctx, "acme/a", "issues")
	if err != nil {
		t.Fatalf("GetPollState (absent): %v", err)
	}
	if etag != "" || cursor != "" {
		t.Errorf("absent state = %q/%q, want empty strings", etag, cursor)
	}

	if err := s.SetPollState(ctx, "acme/a", "issues", "etag-1", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("SetPollState insert: %v", err)
	}
	etag, cursor, err = s.GetPollState(ctx, "acme/a", "issues")
	if err != nil {
		t.Fatalf("GetPollState after insert: %v", err)
	}
	if etag != "etag-1" || cursor != "2026-01-01T00:00:00Z" {
		t.Errorf("got %q/%q, want etag-1/2026-01-01T00:00:00Z", etag, cursor)
	}

	// Upsert path: same (repo, stream) key updates in place.
	if err := s.SetPollState(ctx, "acme/a", "issues", "etag-2", "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("SetPollState update: %v", err)
	}
	etag, cursor, err = s.GetPollState(ctx, "acme/a", "issues")
	if err != nil {
		t.Fatalf("GetPollState after update: %v", err)
	}
	if etag != "etag-2" || cursor != "2026-02-01T00:00:00Z" {
		t.Errorf("got %q/%q, want etag-2/2026-02-01T00:00:00Z", etag, cursor)
	}

	// A different stream for the same repo is independent.
	otherEtag, otherCursor, err := s.GetPollState(ctx, "acme/a", "comments")
	if err != nil {
		t.Fatalf("GetPollState other stream: %v", err)
	}
	if otherEtag != "" || otherCursor != "" {
		t.Errorf("other stream state = %q/%q, want empty", otherEtag, otherCursor)
	}
}
