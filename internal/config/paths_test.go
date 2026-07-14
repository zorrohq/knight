package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultPaths_UsesKnightDataDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KNIGHT_DATA_DIR", dir)

	p := DefaultPaths()
	if p.DataDir != dir {
		t.Fatalf("DataDir = %q, want %q", p.DataDir, dir)
	}
}

func TestPaths_FileLayout(t *testing.T) {
	p := Paths{DataDir: "/data"}

	cases := map[string]string{
		"ConfigFile":   p.ConfigFile(),
		"EnvFile":      p.EnvFile(),
		"DBFile":       p.DBFile(),
		"PromptsDir":   p.PromptsDir(),
		"SessionsDir":  p.SessionsDir(),
		"SandboxesDir": p.SandboxesDir(),
		"LogsDir":      p.LogsDir(),
		"JobLogsDir":   p.JobLogsDir(),
	}
	want := map[string]string{
		"ConfigFile":   "/data/config.json",
		"EnvFile":      "/data/.env",
		"DBFile":       "/data/knight.db",
		"PromptsDir":   "/data/prompts",
		"SessionsDir":  "/data/sessions",
		"SandboxesDir": "/data/sandboxes",
		"LogsDir":      "/data/logs",
		"JobLogsDir":   "/data/logs/jobs",
	}
	for name, got := range cases {
		if got != want[name] {
			t.Errorf("%s = %q, want %q", name, got, want[name])
		}
	}
}

func TestEnsureDirs_CreatesAllAnd0700DataDir(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "knight-data")
	p := Paths{DataDir: dataDir}

	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}

	for _, dir := range []string{p.DataDir, p.PromptsDir(), p.SessionsDir(), p.SandboxesDir(), p.LogsDir(), p.JobLogsDir()} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%s is not a directory", dir)
		}
	}

	info, err := os.Stat(p.DataDir)
	if err != nil {
		t.Fatalf("stat data dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("data dir mode = %o, want 0700", perm)
	}
}

func TestEnsureDirs_ForcesDataDirTo0700IfLooser(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "knight-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("premkdir: %v", err)
	}
	p := Paths{DataDir: dataDir}

	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}

	info, err := os.Stat(p.DataDir)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("data dir mode = %o, want 0700", perm)
	}
}
