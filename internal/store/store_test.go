package store

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

func TestOpen_AppliesMigrationsOnceAndRecordsVersion(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "knight.db")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	s1, err := Open(dbPath, logger)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var version int
	if err := s1.db.QueryRow(`SELECT version FROM schema_migrations WHERE version = 1`).Scan(&version); err != nil {
		t.Fatalf("expected migration 1 recorded: %v", err)
	}
	if version != 1 {
		t.Errorf("version = %d, want 1", version)
	}

	// Sanity check the schema actually landed.
	for _, table := range []string{"jobs", "job_events", "seen_events", "poll_state", "branches", "sessions"} {
		var name string
		err := s1.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Errorf("table %q missing: %v", table, err)
		}
	}

	if err := s1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening must be a no-op: no error re-applying an already-recorded
	// migration, and schema_migrations still has exactly one row.
	s2, err := Open(dbPath, logger)
	if err != nil {
		t.Fatalf("reopen Open: %v", err)
	}
	defer func() {
		if err := s2.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	var count int
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("counting schema_migrations: %v", err)
	}
	if count != 1 {
		t.Errorf("schema_migrations count = %d, want 1", count)
	}
}

func TestMigrationVersion(t *testing.T) {
	cases := []struct {
		name    string
		want    int
		wantErr bool
	}{
		{"0001_init.sql", 1, false},
		{"0002_add_thing.sql", 2, false},
		{"nounderscore.sql", 0, true},
		{"abc_init.sql", 0, true},
	}
	for _, c := range cases {
		got, err := migrationVersion(c.name)
		if c.wantErr {
			if err == nil {
				t.Errorf("migrationVersion(%q) = %d, nil; want error", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("migrationVersion(%q) unexpected error: %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("migrationVersion(%q) = %d, want %d", c.name, got, c.want)
		}
	}
}
