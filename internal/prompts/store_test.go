package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsure_MaterializesAllDefaults(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)

	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	for _, name := range Names() {
		path, err := s.Path(name)
		if err != nil {
			t.Fatalf("Path(%q): %v", name, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("template %q not materialized at %s: %v", name, path, err)
		}
	}
}

func TestEnsure_DoesNotClobberEditedFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)

	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.Path("system")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	edited := "MY CUSTOM SYSTEM PROMPT\n"
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := s.Ensure(); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != edited {
		t.Errorf("Ensure clobbered edited file; got %q, want %q", got, edited)
	}
}

func TestList_MarksEditedFileModified(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.Path("followup")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if err := os.WriteFile(path, []byte("edited content\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	infos, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	seen := map[string]Info{}
	for _, info := range infos {
		seen[info.Name] = info
	}
	if !seen["followup"].Modified {
		t.Error("followup should be Modified=true")
	}
	if seen["system"].Modified {
		t.Error("system should be Modified=false (untouched)")
	}
}

func TestList_UnmaterializedTemplateNotModified(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir) // Ensure not called

	infos, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, info := range infos {
		if info.Modified {
			t.Errorf("unmaterialized template %q reported Modified=true", info.Name)
		}
	}
}

func TestReset_RestoresByteIdenticalDefault(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.Path("plan")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read original: %v", err)
	}

	if err := os.WriteFile(path, []byte("mangled\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := s.Reset("plan"); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after reset: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("Reset did not restore byte-identical default:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestReset_UnknownNameErrors(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.Reset("bogus"); err == nil {
		t.Error("Reset(bogus): want error, got nil")
	}
}

func TestPath_UnknownNameErrors(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.Path("bogus"); err == nil {
		t.Error("Path(bogus): want error, got nil")
	}
}

// systemVars/planVars/continuationVars mirror the template variables
// documented in specs/14-prompts.md for each template.
type systemVars struct {
	WorktreePath   string
	Branch         string
	BaseBranch     string
	Repo           string
	AgentsMD       string
	IsContinuation bool
}

type planVars struct {
	WorktreePath string
	Repo         string
	BaseBranch   string
	AgentsMD     string
}

type continuationVars struct {
	WorktreePath string
	Branch       string
	Instructions string
}

func TestRender_SystemRendersWorktreeAndBranch(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	out, err := s.Render("system", systemVars{
		WorktreePath: "/tmp/worktree",
		Branch:       "knight/issue-42",
		BaseBranch:   "main",
		Repo:         "octocat/hello-world",
		AgentsMD:     "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices.",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"/tmp/worktree", "knight/issue-42", "main", "octocat/hello-world"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered system prompt missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Conversation Context") {
		t.Error("non-continuation render should not include Conversation Context section")
	}
}

func TestRender_SystemContinuationIncludesConversationContext(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	out, err := s.Render("system", systemVars{
		WorktreePath:   "/tmp/worktree",
		Branch:         "knight/issue-42",
		BaseBranch:     "main",
		Repo:           "octocat/hello-world",
		AgentsMD:       "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices.",
		IsContinuation: true,
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "Conversation Context") {
		t.Error("continuation render should include Conversation Context section")
	}
}

func TestRender_ContinuationRendersInstructions(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	out, err := s.Render("continuation", continuationVars{
		WorktreePath: "/tmp/worktree",
		Branch:       "knight/issue-7",
		Instructions: "please also fix the flaky test",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "please also fix the flaky test") {
		t.Errorf("rendered continuation prompt missing instructions:\n%s", out)
	}
	if !strings.Contains(out, "[Workspace:") {
		t.Errorf("rendered continuation prompt missing workspace marker:\n%s", out)
	}
}

func TestRender_PlanRendersWorktreeAndRepo(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	out, err := s.Render("plan", planVars{
		WorktreePath: "/tmp/worktree",
		Repo:         "octocat/hello-world",
		BaseBranch:   "main",
		AgentsMD:     "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices.",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"/tmp/worktree", "octocat/hello-world", "PLANNING MODE"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered plan prompt missing %q:\n%s", want, out)
		}
	}
}

func TestRender_TemplateSyntaxErrorInUserFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.Path("followup")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if err := os.WriteFile(path, []byte("broken {{ .Unterminated"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, err = s.Render("followup", nil)
	if err == nil {
		t.Fatal("Render: want error for broken template, got nil")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error = %v, want it to mention the file path %q", err, path)
	}
	if !strings.Contains(err.Error(), "knight prompts reset") {
		t.Errorf("error = %v, want it to mention 'knight prompts reset'", err)
	}
}

func TestRender_UnmaterializedFallsBackToEmbeddedDefault(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir) // Ensure not called — nothing on disk

	out, err := s.Render("followup", nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(out, "Review your work before finishing") {
		t.Errorf("rendered followup missing expected text:\n%s", out)
	}
}

func TestRender_UnknownNameErrors(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.Render("bogus", nil); err == nil {
		t.Error("Render(bogus): want error, got nil")
	}
}

// TestEmbeddedDefaults_ParseAndRenderWithZeroValueData is a golden smoke
// test: every embedded default must be valid template syntax and must
// render without error given zero-valued vars.
func TestEmbeddedDefaults_ParseAndRenderWithZeroValueData(t *testing.T) {
	s := NewStore(t.TempDir()) // Ensure not called: forces the embedded-default path

	cases := map[string]any{
		"system":              systemVars{},
		"plan":                planVars{},
		"continuation":        continuationVars{},
		"followup":            nil,
		"claude-orchestrator": nil,
	}

	for _, name := range Names() {
		data, ok := cases[name]
		if !ok {
			t.Fatalf("no zero-value data case for template %q — update this test", name)
		}
		if _, err := s.Render(name, data); err != nil {
			t.Errorf("Render(%q, zero value): %v", name, err)
		}
	}
}

func TestNames_ReturnsCopy(t *testing.T) {
	got := Names()
	got[0] = "mutated"
	got2 := Names()
	if got2[0] == "mutated" {
		t.Error("Names() returned a shared slice — mutation leaked")
	}
}

func TestPath_JoinsDirAndFilename(t *testing.T) {
	s := NewStore("/some/dir")
	path, err := s.Path("system")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want := filepath.Join("/some/dir", "system.md")
	if path != want {
		t.Errorf("Path(system) = %q, want %q", path, want)
	}
}
