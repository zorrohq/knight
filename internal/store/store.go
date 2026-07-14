package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // driver name "sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Store is the SQLite-backed persistence layer: job queue, state machine
// enforcement, event dedup, poll cursors, branch state, session metadata,
// and job audit trail. A single *sql.DB is safe for concurrent use from
// multiple goroutines.
type Store struct {
	db     *sql.DB
	logger *slog.Logger
}

// Open opens (creating if necessary) the SQLite database at dbPath, applies
// WAL/busy-timeout/foreign-key pragmas, and runs any pending embedded
// migrations. The returned *Store is safe for concurrent use.
func Open(dbPath string, logger *slog.Logger) (*Store, error) {
	if logger == nil {
		logger = slog.Default()
	}

	// journal_mode=WAL for concurrent readers alongside a single writer;
	// busy_timeout so lock contention retries instead of failing immediately;
	// foreign_keys=ON so job_events rows are cascade-deleted with their job.
	// _txlock=immediate makes every database/sql transaction begin with
	// "BEGIN IMMEDIATE", which is what gives ClaimNextJob/TransitionJob their
	// atomicity guarantee across concurrent connections in the pool.
	dsn := fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_txlock=immediate",
		dbPath,
	)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database %s: %w", dbPath, err)
	}

	s := &Store{db: db, logger: logger}

	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating database %s: %w", dbPath, err)
	}

	return s, nil
}

// Close closes the underlying database connection pool.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("closing database: %w", err)
	}
	return nil
}

// migrate applies any embedded migrations/NNNN_*.sql files not yet recorded
// in schema_migrations, each inside its own transaction. Designed so future
// versions of Knight just add new numbered files.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return fmt.Errorf("creating schema_migrations table: %w", err)
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("reading embedded migrations: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}

		version, err := migrationVersion(name)
		if err != nil {
			return fmt.Errorf("parsing migration filename %q: %w", name, err)
		}

		var applied int
		err = s.db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE version = ?`, version).Scan(&applied)
		switch {
		case err == nil:
			continue // already applied
		case errors.Is(err, sql.ErrNoRows):
			// fall through and apply it
		default:
			return fmt.Errorf("checking migration %d: %w", version, err)
		}

		content, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("reading migration %q: %w", name, err)
		}

		if err := s.applyMigration(ctx, version, name, string(content)); err != nil {
			return err
		}

		s.logger.Info("applied migration", slog.String("file", name), slog.Int("version", version))
	}

	return nil
}

func (s *Store) applyMigration(ctx context.Context, version int, name, content string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning migration %q: %w", name, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, content); err != nil {
		return fmt.Errorf("applying migration %q: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
		return fmt.Errorf("recording migration %d: %w", version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing migration %q: %w", name, err)
	}
	return nil
}

// migrationVersion extracts the leading integer from a migration filename
// like "0001_init.sql" -> 1.
func migrationVersion(name string) (int, error) {
	prefix, _, ok := strings.Cut(name, "_")
	if !ok {
		return 0, fmt.Errorf("filename %q missing '_' separator", name)
	}
	version, err := strconv.Atoi(prefix)
	if err != nil {
		return 0, fmt.Errorf("filename %q has non-numeric version prefix: %w", name, err)
	}
	return version, nil
}

// timeToUnix converts a time.Time to Unix seconds, mapping the zero value to
// 0 (matching the schema's INTEGER NOT NULL DEFAULT 0 columns for
// started_at/finished_at).
func timeToUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// unixToTime is the inverse of timeToUnix: 0 maps back to the zero
// time.Time so "zero times ↔ 0" round-trips through the database.
func unixToTime(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}
