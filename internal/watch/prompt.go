package watch

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/prompts"
)

// templateData is the value rendered against the prompt templates. Field
// names match the {{.Field}} references in internal/prompts/defaults/*.md.
type templateData struct {
	WorktreePath   string
	Branch         string
	BaseBranch     string
	Repo           string
	AgentsMD       string
	IsContinuation bool
	Instructions   string
}

// promptInputs carries everything the assembler needs, decoupled from the
// filesystem/store so the golden tests can drive it directly.
type promptInputs struct {
	WorktreePath string
	Branch       string
	BaseBranch   string
	Repo         string
	AgentsMD     string
	Instructions string
	IssueContext string
	PlanContext  string
	Mode         core.ExecutionMode
	Continuation bool   // session exists and mode is implement
	HarnessName  string // Harness.Name(); "claude" appends the orchestrator section
}

const (
	// approvedPlanPrefix is prepended to the task body of a fresh implement
	// run that carries an approved plan (CONFIRM).
	approvedPlanPrefix = "The above plan has been approved. Implement it exactly as described.\n\n"
	// planRefinePrefix is prepended to the task body when refining an
	// existing plan (a sticky pending plan being iterated on).
	planRefinePrefix = "PLAN.md already exists with the current plan. Read it, then update it to address the user's feedback below. Call knight_plan_done when done.\n\n"
)

// assemblePrompt builds the full prompt and the follow-up self-review
// message from the prompt templates, following spec 40 §Prompts.
func assemblePrompt(ts *prompts.Store, in promptInputs) (prompt, followUp string, err error) {
	data := templateData{
		WorktreePath:   in.WorktreePath,
		Branch:         in.Branch,
		BaseBranch:     in.BaseBranch,
		Repo:           in.Repo,
		AgentsMD:       in.AgentsMD,
		IsContinuation: in.Continuation,
		Instructions:   in.Instructions,
	}

	switch {
	case in.Mode == core.ModePlan:
		base, err := ts.Render("plan", data)
		if err != nil {
			return "", "", err
		}
		base, err = appendOrchestrator(ts, base, in.HarnessName, data)
		if err != nil {
			return "", "", err
		}
		first := taskFirst(in.IssueContext, in.Instructions)
		if in.PlanContext != "" {
			first = planRefinePrefix + first
		}
		// Plan mode never queues a follow-up self-review.
		return base + "\n\n## Task\n\n" + first, "", nil

	case in.Continuation:
		// Continuation: the harness already has the full conversation in its
		// session, so the continuation template alone (no system preamble,
		// no orchestrator section) is the whole prompt.
		prompt, err := ts.Render("continuation", data)
		if err != nil {
			return "", "", err
		}
		followUp, err := ts.Render("followup", data)
		if err != nil {
			return "", "", err
		}
		return prompt, followUp, nil

	default: // fresh implement
		base, err := ts.Render("system", data)
		if err != nil {
			return "", "", err
		}
		base, err = appendOrchestrator(ts, base, in.HarnessName, data)
		if err != nil {
			return "", "", err
		}
		first := taskFirst(in.IssueContext, in.Instructions)
		if in.PlanContext != "" {
			first = "## Approved Plan\n\n" + in.PlanContext + "\n\n---\n\n" + approvedPlanPrefix + first
		}
		followUp, err := ts.Render("followup", data)
		if err != nil {
			return "", "", err
		}
		return base + "\n\n## Task\n\n" + first, followUp, nil
	}
}

// appendOrchestrator appends the claude-orchestrator section to the
// system/plan portion when the harness is claude (spec 40 §Prompts).
func appendOrchestrator(ts *prompts.Store, base, harnessName string, data templateData) (string, error) {
	if harnessName != "claude" {
		return base, nil
	}
	orch, err := ts.Render("claude-orchestrator", data)
	if err != nil {
		return "", err
	}
	return base + "\n\n" + orch, nil
}

// taskFirst builds the "## Task" body: the issue context (when present)
// joined above the instructions, else the instructions alone.
func taskFirst(issueContext, instructions string) string {
	if issueContext != "" {
		return issueContext + "\n\n---\n\n" + instructions
	}
	return instructions
}

// agentsMDSection reads AGENTS.md from the worktree and renders the
// repository-rules section injected as {{.AgentsMD}}.
func agentsMDSection(worktreePath string) string {
	content, err := os.ReadFile(filepath.Join(worktreePath, "AGENTS.md"))
	if err != nil {
		return "## Repository Rules\n\nNo AGENTS.md found. Apply general best practices."
	}
	return fmt.Sprintf("## Repository Rules (AGENTS.md)\n\n%s", string(content))
}
