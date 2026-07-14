package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/prompts"
)

// goldenInputs returns the fixed prompt inputs shared by all golden cases;
// each case mutates the copy it gets.
func goldenInputs() promptInputs {
	return promptInputs{
		WorktreePath: "/data/sandboxes/o-r/o-r-1",
		Branch:       "knight/o-r-1",
		BaseBranch:   "main",
		Repo:         "o/r",
		AgentsMD:     "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices.",
		Instructions: "Add a login page",
		IssueContext: "## Login\n\nWe need a login page",
		Mode:         core.ModeImplement,
		HarnessName:  "fake",
	}
}

// TestPromptAssemblyGolden covers the six assembly paths of spec 40 §Prompts
// against golden files in testdata/. Regenerate with UPDATE_GOLDEN=1.
func TestPromptAssemblyGolden(t *testing.T) {
	ts := prompts.NewStore(t.TempDir()) // renders the embedded defaults

	cases := []struct {
		name   string
		mutate func(*promptInputs)
	}{
		{"fresh", func(in *promptInputs) {}},
		{"continuation", func(in *promptInputs) { in.Continuation = true }},
		{"plan", func(in *promptInputs) { in.Mode = core.ModePlan }},
		{"plan-refine", func(in *promptInputs) {
			in.Mode = core.ModePlan
			in.PlanContext = "1. Add login form\n2. Wire auth"
		}},
		{"approved-plan", func(in *promptInputs) {
			in.PlanContext = "1. Add login form\n2. Wire auth"
		}},
		{"claude-orchestrator", func(in *promptInputs) { in.HarnessName = "claude" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := goldenInputs()
			tc.mutate(&in)

			prompt, followUp, err := assemblePrompt(ts, in)
			if err != nil {
				t.Fatalf("assemblePrompt: %v", err)
			}
			got := "== PROMPT ==\n" + prompt + "\n== FOLLOWUP ==\n" + followUp + "\n"

			goldenPath := filepath.Join("testdata", tc.name+".golden")
			if os.Getenv("UPDATE_GOLDEN") != "" {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(goldenPath, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}

			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatalf("reading golden file (run with UPDATE_GOLDEN=1 to create): %v", err)
			}
			if got != string(want) {
				t.Errorf("prompt assembly mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", tc.name, got, want)
			}
		})
	}
}

// TestPromptAssemblyStructure sanity-checks the load-bearing seams of each
// path independently of the golden files.
func TestPromptAssemblyStructure(t *testing.T) {
	ts := prompts.NewStore(t.TempDir())

	t.Run("fresh joins issue context and instructions", func(t *testing.T) {
		in := goldenInputs()
		prompt, followUp, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prompt, "## Task\n\n## Login\n\nWe need a login page\n\n---\n\nAdd a login page") {
			t.Errorf("fresh prompt task section wrong:\n%s", prompt)
		}
		if strings.Contains(prompt, "## Orchestration") {
			t.Error("non-claude prompt has orchestrator section")
		}
		if followUp == "" {
			t.Error("implement mode must have a follow-up")
		}
	})

	t.Run("fresh without issue context", func(t *testing.T) {
		in := goldenInputs()
		in.IssueContext = ""
		prompt, _, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prompt, "## Task\n\nAdd a login page") {
			t.Errorf("task section should be the instructions alone:\n%s", prompt)
		}
	})

	t.Run("approved plan prefixes the task", func(t *testing.T) {
		in := goldenInputs()
		in.PlanContext = "the plan"
		prompt, _, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		want := "## Approved Plan\n\nthe plan\n\n---\n\nThe above plan has been approved. Implement it exactly as described.\n\n## Login"
		if !strings.Contains(prompt, want) {
			t.Errorf("approved-plan prefix missing:\n%s", prompt)
		}
	})

	t.Run("plan refine prefixes the feedback", func(t *testing.T) {
		in := goldenInputs()
		in.Mode = core.ModePlan
		in.PlanContext = "old plan"
		prompt, followUp, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prompt, "PLAN.md already exists with the current plan. Read it, then update it to address the user's feedback below. Call knight_plan_done when done.\n\n") {
			t.Errorf("plan-refine prefix missing:\n%s", prompt)
		}
		if followUp != "" {
			t.Errorf("plan mode followUp = %q, want empty", followUp)
		}
	})

	t.Run("continuation is the continuation template alone", func(t *testing.T) {
		in := goldenInputs()
		in.Continuation = true
		prompt, _, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(prompt, "[Workspace: `/data/sandboxes/o-r/o-r-1`, branch: `knight/o-r-1`]") {
			t.Errorf("continuation prompt = %q", prompt)
		}
		if strings.Contains(prompt, "## Task Execution") {
			t.Error("continuation must not include the system template")
		}
	})

	t.Run("claude appends orchestrator to system portion before task", func(t *testing.T) {
		in := goldenInputs()
		in.HarnessName = "claude"
		prompt, _, err := assemblePrompt(ts, in)
		if err != nil {
			t.Fatal(err)
		}
		orchIdx := strings.Index(prompt, "## Orchestration")
		taskIdx := strings.Index(prompt, "## Task\n")
		if orchIdx == -1 || taskIdx == -1 || orchIdx > taskIdx {
			t.Errorf("orchestrator section must sit between system portion and task (orch=%d task=%d)", orchIdx, taskIdx)
		}
	})
}

func TestAgentsMDSection(t *testing.T) {
	dir := t.TempDir()
	if got := agentsMDSection(dir); got != "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices." {
		t.Errorf("missing AGENTS.md section = %q", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Use tabs.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := agentsMDSection(dir); got != "## Repository Rules (AGENTS.md)\n\nUse tabs.\n" {
		t.Errorf("AGENTS.md section = %q", got)
	}
}

// TestBrokenUserTemplateFailsWithRemediation verifies a broken ON-DISK
// template surfaces the file name and the 'knight prompts reset' hint.
func TestBrokenUserTemplateFailsWithRemediation(t *testing.T) {
	dir := t.TempDir()
	ts := prompts.NewStore(dir)
	if err := ts.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "system.md"), []byte("{{.Broken"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := assemblePrompt(ts, goldenInputs())
	if err == nil {
		t.Fatal("expected error from broken template")
	}
	if !strings.Contains(err.Error(), "system.md") || !strings.Contains(err.Error(), "knight prompts reset") {
		t.Errorf("error = %q, want file name and reset hint", err)
	}
}
