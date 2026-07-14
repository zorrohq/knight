package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MarkEventSeen records key/repo as seen and reports whether it was newly
// inserted (true = caller may proceed to enqueue a job) or already present
// (false = duplicate, skip).
func (s *Store) MarkEventSeen(ctx context.Context, key, repo string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO seen_events (key, repo, created_at) VALUES (?,?,?)`,
		key, repo, time.Now().Unix())
	if err != nil {
		return false, fmt.Errorf("marking event %s seen: %w", key, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("marking event %s seen: %w", key, err)
	}
	return n > 0, nil
}

// PruneSeenEvents deletes seen_events rows older than olderThan and returns
// the number removed.
func (s *Store) PruneSeenEvents(ctx context.Context, olderThan time.Duration) (int, error) {
	cutoff := time.Now().Add(-olderThan).Unix()
	res, err := s.db.ExecContext(ctx, `DELETE FROM seen_events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("pruning seen events: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("pruning seen events: %w", err)
	}
	return int(n), nil
}

// GetPollState returns the stored etag/cursor for repo+stream, or ("", "")
// when no row exists yet.
func (s *Store) GetPollState(ctx context.Context, repo, stream string) (etag, cursor string, err error) {
	row := s.db.QueryRowContext(ctx, `SELECT etag, cursor FROM poll_state WHERE repo = ? AND stream = ?`, repo, stream)
	err = row.Scan(&etag, &cursor)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("getting poll state for %s/%s: %w", repo, stream, err)
	}
	return etag, cursor, nil
}

// SetPollState upserts the etag/cursor for repo+stream.
func (s *Store) SetPollState(ctx context.Context, repo, stream, etag, cursor string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO poll_state (repo, stream, etag, cursor) VALUES (?,?,?,?)
		ON CONFLICT (repo, stream) DO UPDATE SET etag = excluded.etag, cursor = excluded.cursor`,
		repo, stream, etag, cursor)
	if err != nil {
		return fmt.Errorf("setting poll state for %s/%s: %w", repo, stream, err)
	}
	return nil
}
