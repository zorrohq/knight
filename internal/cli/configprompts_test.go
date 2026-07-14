package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prnsh/knight/internal/config"
)

func TestConfigSetGet(t *testing.T) {
	dir := t.TempDir()

	if _, _, err := execCLI(t, dir, "", "config", "set", "model", "gpt-5"); err != nil {
		t.Fatalf("config set: %v", err)
	}
	out, _, err := execCLI(t, dir, "", "config", "get", "model")
	if err != nil {
		t.Fatalf("config get: %v", err)
	}
	if out != "gpt-5\n" {
		t.Errorf("config get model = %q, want %q", out, "gpt-5\n")
	}
}

func TestConfigSetUnknownKey(t *testing.T) {
	_, _, err := execCLI(t, t.TempDir(), "", "config", "set", "nope", "x")
	if err == nil || !strings.Contains(err.Error(), "valid keys") {
		t.Errorf("config set nope: err = %v, want unknown-key error listing valid keys", err)
	}
}

func TestConfigSetInvalidEnum(t *testing.T) {
	_, _, err := execCLI(t, t.TempDir(), "", "config", "set", "harness", "codex")
	if err == nil || !strings.Contains(err.Error(), "claude, pi") {
		t.Errorf("config set harness codex: err = %v, want enum error", err)
	}
}

func TestConfigShow(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{DataDir: dir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveEnv(paths, "GITHUB_TOKEN", "ghp_secretsecret"); err != nil {
		t.Fatal(err)
	}

	out, _, err := execCLI(t, dir, "", "config", "show")
	if err != nil {
		t.Fatalf("config show: %v", err)
	}
	if !strings.Contains(out, `"harness": "claude"`) {
		t.Errorf("config show missing default harness field:\n%s", out)
	}
	if !strings.Contains(out, "GITHUB_TOKEN: present") {
		t.Errorf("config show should report GITHUB_TOKEN presence:\n%s", out)
	}
	if !strings.Contains(out, "OPENAI_API_KEY: not set") {
		t.Errorf("config show should report absent env keys:\n%s", out)
	}
	if strings.Contains(out, "ghp_secretsecret") {
		t.Errorf("config show leaked a secret:\n%s", out)
	}
}

func TestPromptsListAndPath(t *testing.T) {
	dir := t.TempDir()

	out, _, err := execCLI(t, dir, "", "prompts", "list")
	if err != nil {
		t.Fatalf("prompts list: %v", err)
	}
	for _, name := range []string{"system", "plan", "continuation", "followup", "claude-orchestrator"} {
		if !strings.Contains(out, name) {
			t.Errorf("prompts list missing %q:\n%s", name, out)
		}
	}

	out, _, err = execCLI(t, dir, "", "prompts", "path", "system")
	if err != nil {
		t.Fatalf("prompts path: %v", err)
	}
	want := filepath.Join(dir, "prompts", "system.md") + "\n"
	if out != want {
		t.Errorf("prompts path system = %q, want %q", out, want)
	}

	if _, _, err := execCLI(t, dir, "", "prompts", "path", "bogus"); err == nil {
		t.Error("prompts path bogus: want error for unknown template")
	}
}

func TestPromptsEditNonTTYPrintsPath(t *testing.T) {
	dir := t.TempDir()
	withStdinTerminal(t, false)

	out, _, err := execCLI(t, dir, "", "prompts", "edit", "system")
	if err != nil {
		t.Fatalf("prompts edit: %v", err)
	}
	wantPath := filepath.Join(dir, "prompts", "system.md")
	if !strings.Contains(out, wantPath) {
		t.Errorf("prompts edit (non-TTY) = %q, want the template path %q", out, wantPath)
	}
	// edit must have materialized the template so the printed path exists.
	if _, err := os.Stat(wantPath); err != nil {
		t.Errorf("prompts edit did not materialize %s: %v", wantPath, err)
	}
}

func TestPromptsEditRunsEditor(t *testing.T) {
	dir := t.TempDir()
	withStdinTerminal(t, true)
	t.Setenv("EDITOR", "true") // /usr/bin/true: exits 0 without touching the file

	if _, _, err := execCLI(t, dir, "", "prompts", "edit", "system"); err != nil {
		t.Fatalf("prompts edit with EDITOR=true: %v", err)
	}
}

func TestPromptsResetRestoresDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prompts", "system.md")

	// Materialize, then modify the template.
	if _, _, err := execCLI(t, dir, "", "prompts", "list"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("EDITED"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := execCLI(t, dir, "", "prompts", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "(modified)") {
		t.Fatalf("prompts list should mark the edited template:\n%s", out)
	}

	// Declining leaves the edit in place.
	if _, _, err := execCLI(t, dir, "n\n", "prompts", "reset", "system"); err != nil {
		t.Fatalf("prompts reset (declined): %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "EDITED" {
		t.Error("declined reset should not touch the file")
	}

	// Confirming restores the embedded default.
	if _, _, err := execCLI(t, dir, "y\n", "prompts", "reset", "system"); err != nil {
		t.Fatalf("prompts reset: %v", err)
	}
	out, _, err = execCLI(t, dir, "", "prompts", "list")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "(modified)") {
		t.Errorf("prompts reset should restore the default:\n%s", out)
	}
}
