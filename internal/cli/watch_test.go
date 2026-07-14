package cli

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/prnsh/knight/internal/config"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func defaultConfigFor(t *testing.T, dir string) *config.Config {
	t.Helper()
	cfg, _, err := config.Load(config.Paths{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestWatchFailsOutsideARepo(t *testing.T) {
	withFakeHarness(t, nil)
	t.Chdir(t.TempDir())

	_, _, err := execCLI(t, t.TempDir(), "", "watch", "--headless")
	if err == nil {
		t.Fatal("watch outside a repo: want error")
	}
	if !strings.Contains(err.Error(), "not a git repository") || !strings.Contains(err.Error(), "run knight inside") {
		t.Errorf("watch outside a repo: err = %v, want not-a-repo remediation", err)
	}
}

func TestPreflightMissingToken(t *testing.T) {
	withFakeHarness(t, nil)
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir}

	err := preflight(paths, defaultConfigFor(t, dir), config.Env{}, io.Discard)
	if err == nil {
		t.Fatal("preflight without a token: want error")
	}
	if !strings.Contains(err.Error(), "GITHUB_TOKEN") || !strings.Contains(err.Error(), "knight init") {
		t.Errorf("preflight missing token: err = %v, want GITHUB_TOKEN remediation", err)
	}
}

func TestPreflightUnavailableHarness(t *testing.T) {
	withFakeHarness(t, errors.New("claude binary not found on PATH — install it from https://claude.com/claude-code"))
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir}

	err := preflight(paths, defaultConfigFor(t, dir), config.Env{"GITHUB_TOKEN": "x"}, io.Discard)
	if err == nil {
		t.Fatal("preflight with unavailable harness: want error")
	}
	for _, want := range []string{"not available", "install"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("preflight unavailable harness: err = %v, want it to mention %q", err, want)
		}
	}
}

func TestPreflightOKWarnsForPi(t *testing.T) {
	withFakeHarness(t, nil)
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir}
	cfg := defaultConfigFor(t, dir)
	cfg.Harness = "pi"

	var warn strings.Builder
	if err := preflight(paths, cfg, config.Env{"GITHUB_TOKEN": "x"}, &warn); err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if !strings.Contains(warn.String(), "provider") {
		t.Errorf("preflight pi without provider should warn, got %q", warn.String())
	}
}

func TestBuildDeps(t *testing.T) {
	withFakeHarness(t, nil)
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfigFor(t, dir)
	env := config.Env{"GITHUB_TOKEN": "x"}
	repoInf := config.RepoInfo{Dir: t.TempDir(), Repo: "octo/hello", Remote: "https://github.com/octo/hello.git"}

	deps, err := BuildDeps(paths, cfg, env, repoInf, discardLogger())
	if err != nil {
		t.Fatalf("BuildDeps: %v", err)
	}
	defer deps.Store.Close()

	if deps.Store == nil || deps.GH == nil || deps.Source == nil || deps.Prompts == nil || deps.Prov == nil || deps.Fin == nil {
		t.Errorf("BuildDeps left a dependency nil: %+v", deps)
	}
	if deps.Harness == nil || deps.Harness.Name() != "claude" {
		t.Errorf("BuildDeps harness = %v, want fake claude", deps.Harness)
	}
	if deps.RepoInf.Repo != "octo/hello" {
		t.Errorf("BuildDeps repo = %q, want octo/hello", deps.RepoInf.Repo)
	}
	if deps.Cfg != cfg {
		t.Error("BuildDeps should carry the provided config")
	}
}
