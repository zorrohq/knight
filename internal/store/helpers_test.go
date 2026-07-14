package store

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

// newTestStore opens a fresh Store backed by a SQLite file in t.TempDir(),
// closing it automatically at test cleanup.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := Open(filepath.Join(dir, "knight.db"), logger)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}
