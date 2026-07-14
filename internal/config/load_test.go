package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("KNIGHT_DATA_DIR", dir)
	return Paths{DataDir: dir}
}

func writeConfigFile(t *testing.T, p Paths, contents string) {
	t.Helper()
	if err := os.WriteFile(p.ConfigFile(), []byte(contents), 0o644); err != nil {
		t.Fatalf("writing config file: %v", err)
	}
}

func TestLoad_MissingFileReturnsDefaults(t *testing.T) {
	p := testPaths(t)

	cfg, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	want := defaultConfig()
	if cfg.TriggerKeyword != want.TriggerKeyword {
		t.Errorf("TriggerKeyword = %q, want %q", cfg.TriggerKeyword, want.TriggerKeyword)
	}
	if cfg.PollIntervalSeconds != want.PollIntervalSeconds {
		t.Errorf("PollIntervalSeconds = %d, want %d", cfg.PollIntervalSeconds, want.PollIntervalSeconds)
	}
	if cfg.Harness != want.Harness {
		t.Errorf("Harness = %q, want %q", cfg.Harness, want.Harness)
	}
	if cfg.MaxAttempts != want.MaxAttempts {
		t.Errorf("MaxAttempts = %d, want %d", cfg.MaxAttempts, want.MaxAttempts)
	}
}

func TestLoad_PartialFileMergesWithDefaults(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"model":"gpt-5","harness":"pi"}`)

	cfg, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warnings) != 1 {
		// harness pi with empty provider triggers a warning.
		t.Errorf("warnings = %v, want exactly 1 (empty provider w/ pi harness)", warnings)
	}

	if cfg.Model != "gpt-5" {
		t.Errorf("Model = %q, want gpt-5", cfg.Model)
	}
	if cfg.Harness != "pi" {
		t.Errorf("Harness = %q, want pi", cfg.Harness)
	}
	// Untouched top-level field keeps its default.
	if cfg.TriggerKeyword != "@knight" {
		t.Errorf("TriggerKeyword = %q, want @knight (default)", cfg.TriggerKeyword)
	}
	if cfg.MaxAttempts != 2 {
		t.Errorf("MaxAttempts = %d, want 2 (default)", cfg.MaxAttempts)
	}
}

func TestLoad_MalformedJSONIsError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{not valid json`)

	_, _, err := Load(p)
	if err == nil {
		t.Fatal("Load: want error for malformed JSON, got nil")
	}
}

func TestLoad_UnknownFieldIsWarning(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"trigger_keyword":"@bot","frobnicate":true}`)

	cfg, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TriggerKeyword != "@bot" {
		t.Errorf("TriggerKeyword = %q, want @bot", cfg.TriggerKeyword)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "frobnicate") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want one mentioning \"frobnicate\"", warnings)
	}
}

func TestLoad_InvalidProviderIsError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"provider":"not-a-provider"}`)

	_, _, err := Load(p)
	if err == nil {
		t.Fatal("Load: want error for invalid provider, got nil")
	}
}

func TestLoad_InvalidHarnessIsError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"harness":"codex"}`)

	_, _, err := Load(p)
	if err == nil {
		t.Fatal("Load: want error for invalid harness, got nil")
	}
}

func TestLoad_PollIntervalTooLowIsError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"poll_interval_seconds":5}`)

	_, _, err := Load(p)
	if err == nil {
		t.Fatal("Load: want error for poll_interval_seconds < 10, got nil")
	}
}

func TestLoad_ConcurrencyOutOfRangeIsError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"concurrency":5}`)

	if _, _, err := Load(p); err == nil {
		t.Fatal("Load: want error for concurrency > 4, got nil")
	}

	writeConfigFile(t, p, `{"concurrency":0}`)
	if _, _, err := Load(p); err == nil {
		t.Fatal("Load: want error for concurrency < 1, got nil")
	}

	writeConfigFile(t, p, `{"concurrency":4}`)
	if _, _, err := Load(p); err != nil {
		t.Fatalf("Load: concurrency=4 should be valid, got %v", err)
	}
}

func TestLoad_TemperatureOutOfRangeIsWarning(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"temperature":3.0}`)

	cfg, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Temperature != 3.0 {
		t.Errorf("Temperature = %v, want 3.0", cfg.Temperature)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "temperature") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want one mentioning temperature", warnings)
	}
}

func TestLoad_PiHarnessWithEmptyProviderIsWarningNotError(t *testing.T) {
	p := testPaths(t)
	writeConfigFile(t, p, `{"harness":"pi","provider":""}`)

	cfg, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Harness != "pi" {
		t.Errorf("Harness = %q, want pi", cfg.Harness)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "provider") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want one mentioning provider", warnings)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := testPaths(t)

	cfg := defaultConfig()
	cfg.Model = "gpt-5"
	cfg.Harness = "pi"
	cfg.Provider = "openai"
	cfg.Temperature = 0.5
	cfg.HarnessExtraArgs = []string{"--verbose", "--foo"}
	cfg.BaseBranch = "develop"

	if err := Save(p, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// tmp file must be cleaned up.
	if _, err := os.Stat(p.ConfigFile() + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("tmp file still exists or stat failed unexpectedly: %v", err)
	}

	info, err := os.Stat(p.ConfigFile())
	if err != nil {
		t.Fatalf("stat config file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Errorf("config file mode = %o, want 0644", perm)
	}

	got, warnings, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}

	if got.Model != cfg.Model {
		t.Errorf("Model = %q, want %q", got.Model, cfg.Model)
	}
	if got.Harness != cfg.Harness {
		t.Errorf("Harness = %q, want %q", got.Harness, cfg.Harness)
	}
	if len(got.HarnessExtraArgs) != 2 || got.HarnessExtraArgs[0] != "--verbose" || got.HarnessExtraArgs[1] != "--foo" {
		t.Errorf("HarnessExtraArgs = %v, want [--verbose --foo]", got.HarnessExtraArgs)
	}
	if got.BaseBranch != cfg.BaseBranch {
		t.Errorf("BaseBranch = %q, want %q", got.BaseBranch, cfg.BaseBranch)
	}
}

func TestSave_AtomicWriteInSameDir(t *testing.T) {
	p := testPaths(t)
	cfg := defaultConfig()

	if err := Save(p, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	entries, err := os.ReadDir(filepath.Dir(p.ConfigFile()))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover tmp file: %s", e.Name())
		}
	}
}
