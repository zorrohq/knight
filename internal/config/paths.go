package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// Paths resolves every on-disk location Knight uses, rooted at DataDir.
// DataDir defaults to ~/.knight but can be overridden via KNIGHT_DATA_DIR —
// tests and e2e runs rely on this override to get a fully isolated data dir.
type Paths struct{ DataDir string }

// DefaultPaths returns the Paths rooted at $KNIGHT_DATA_DIR if set, else
// ~/.knight.
func DefaultPaths() Paths {
	if dir := os.Getenv("KNIGHT_DATA_DIR"); dir != "" {
		return Paths{DataDir: dir}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		// Fall back to the current directory rather than panicking; callers
		// that care can check EnsureDirs' error.
		home = "."
	}
	return Paths{DataDir: filepath.Join(home, ".knight")}
}

// ConfigFile is <data>/config.json.
func (p Paths) ConfigFile() string { return filepath.Join(p.DataDir, "config.json") }

// EnvFile is <data>/.env — secrets, never committed, 0600.
func (p Paths) EnvFile() string { return filepath.Join(p.DataDir, ".env") }

// DBFile is <data>/knight.db.
func (p Paths) DBFile() string { return filepath.Join(p.DataDir, "knight.db") }

// PromptsDir is <data>/prompts.
func (p Paths) PromptsDir() string { return filepath.Join(p.DataDir, "prompts") }

// SessionsDir is <data>/sessions.
func (p Paths) SessionsDir() string { return filepath.Join(p.DataDir, "sessions") }

// SandboxesDir is <data>/sandboxes.
func (p Paths) SandboxesDir() string { return filepath.Join(p.DataDir, "sandboxes") }

// LogsDir is <data>/logs.
func (p Paths) LogsDir() string { return filepath.Join(p.DataDir, "logs") }

// JobLogsDir is <data>/logs/jobs.
func (p Paths) JobLogsDir() string { return filepath.Join(p.DataDir, "logs", "jobs") }

// EnsureDirs creates every directory Knight needs, mkdir -p style. The data
// dir itself is always forced to 0700 (it may contain secrets and session
// transcripts), matching the "directories: 0700 for the data dir" invariant
// in docs/core.md.
func (p Paths) EnsureDirs() error {
	dirs := []string{
		p.DataDir,
		p.PromptsDir(),
		p.SessionsDir(),
		p.SandboxesDir(),
		p.LogsDir(),
		p.JobLogsDir(),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating directory %s: %w — check filesystem permissions", dir, err)
		}
	}
	// MkdirAll leaves the mode of a pre-existing directory untouched, so
	// force the data dir back to 0700 in case it existed with looser
	// permissions.
	if err := os.Chmod(p.DataDir, 0o700); err != nil {
		return fmt.Errorf("setting permissions on %s: %w — check filesystem permissions", p.DataDir, err)
	}
	return nil
}
