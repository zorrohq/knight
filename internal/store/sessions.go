package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// sessionCapBytes is the hard cap on a persisted session file's size (5 MiB,
// see docs/core.md's data directory layout).
const sessionCapBytes = 5 * 1024 * 1024

// SaveSession writes data (after enforcing the 5 MiB cap) to
// <dir>/<Slug(issueID)>.jsonl with 0600 permissions and upserts the sessions
// row recording fileName (pi's own session file name, kept as metadata
// alongside the slug-named copy on disk).
func (s *Store) SaveSession(ctx context.Context, issueID, fileName string, data []byte, dir string) error {
	capped := truncateSessionData(data, sessionCapBytes)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("saving session for %s: creating dir %s: %w", issueID, dir, err)
	}
	path := filepath.Join(dir, Slug(issueID)+".jsonl")
	if err := os.WriteFile(path, capped, 0o600); err != nil {
		return fmt.Errorf("saving session for %s: writing %s: %w", issueID, path, err)
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (issue_id, file_name, updated_at) VALUES (?,?,?)
		ON CONFLICT (issue_id) DO UPDATE SET file_name = excluded.file_name, updated_at = excluded.updated_at`,
		issueID, fileName, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("saving session for %s: recording metadata: %w", issueID, err)
	}
	return nil
}

// LoadSession returns the recorded file_name and the on-disk session bytes
// for issueID, or ErrNotFound when either the row or the file is missing.
func (s *Store) LoadSession(ctx context.Context, issueID, dir string) (fileName string, data []byte, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT file_name FROM sessions WHERE issue_id = ?`, issueID).Scan(&fileName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, ErrNotFound
		}
		return "", nil, fmt.Errorf("loading session for %s: %w", issueID, err)
	}

	path := filepath.Join(dir, Slug(issueID)+".jsonl")
	data, err = os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, ErrNotFound
		}
		return "", nil, fmt.Errorf("loading session for %s: reading %s: %w", issueID, path, err)
	}
	return fileName, data, nil
}

// DeleteSession removes both the sessions row and the on-disk file for
// issueID. A missing row or file is not an error.
func (s *Store) DeleteSession(ctx context.Context, issueID, dir string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE issue_id = ?`, issueID); err != nil {
		return fmt.Errorf("deleting session for %s: %w", issueID, err)
	}

	path := filepath.Join(dir, Slug(issueID)+".jsonl")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("deleting session for %s: removing %s: %w", issueID, path, err)
	}
	return nil
}

// truncationMarker builds the JSONL marker line prepended to a session file
// when history had to be dropped to fit the cap.
func truncationMarker(dropped int) string {
	return fmt.Sprintf(`{"type":"knight_truncation","note":"history truncated by knight","dropped_lines":%d}`, dropped)
}

// truncateSessionData enforces limit by keeping only whole trailing JSONL
// lines that fit (together with the truncation marker line) within limit
// bytes. When any lines are dropped, the marker line is prepended so
// downstream readers can see history was cut. The result is never larger
// than data itself, and (barring a pathological limit smaller than the
// marker line) never larger than limit.
func truncateSessionData(data []byte, limit int) []byte {
	if len(data) <= limit {
		return data
	}

	trimmed := data
	if bytes.HasSuffix(trimmed, []byte("\n")) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	total := len(lines)

	// cum[i] = bytes of lines[i:], each followed by a newline.
	cum := make([]int, total+1)
	for i := total - 1; i >= 0; i-- {
		cum[i] = cum[i+1] + len(lines[i]) + 1
	}

	keep := total
	for keep > 0 {
		dropped := total - keep
		size := len(truncationMarker(dropped)) + 1 + cum[total-keep]
		if size <= limit {
			break
		}
		keep--
	}
	dropped := total - keep

	var buf bytes.Buffer
	buf.WriteString(truncationMarker(dropped))
	buf.WriteByte('\n')
	for _, l := range lines[total-keep:] {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// Slug lowercases s and replaces every rune outside [a-z0-9._-] with '-',
// collapsing repeated replacements into one and trimming leading/trailing
// '-'. Shared by store (session filenames) and gitops (worktree directory
// names) — this is the single definition.
func Slug(s string) string {
	lower := strings.ToLower(s)
	var b strings.Builder
	b.Grow(len(lower))
	lastDash := false
	for _, r := range lower {
		c := r
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			c = '-'
		}
		if c == '-' {
			if lastDash {
				continue
			}
			lastDash = true
		} else {
			lastDash = false
		}
		b.WriteRune(c)
	}
	return strings.Trim(b.String(), "-")
}
