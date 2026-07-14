package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
)

func claudeEnv(t *testing.T, script []string) (argsOut string) {
	t.Helper()
	dir := t.TempDir()
	sp := filepath.Join(dir, "script.txt")
	if err := os.WriteFile(sp, []byte(strings.Join(script, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	argsOut = filepath.Join(dir, "args.txt")
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("HELPER_SCRIPT", sp)
	t.Setenv("HELPER_ARGS_OUT", argsOut)
	return argsOut
}

func TestClaudeFreshRunFlags(t *testing.T) {
	defer installHelper()()
	argsOut := claudeEnv(t, []string{
		`EMIT {"type":"result","subtype":"success","result":"done","num_turns":2}`,
	})

	h := newClaude(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "PROMPT-BODY",
		Mode:         core.ModeImplement,
		Config:       core.HarnessConfig{Model: "opus-x"},
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "completed" {
		t.Fatalf("status = %q", res.Status)
	}
	args := readArgs(t, argsOut)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing flag %q in %v", want, args)
		}
	}
	if argValue(args, "--model") != "opus-x" {
		t.Errorf("--model = %q, want opus-x", argValue(args, "--model"))
	}
	if args[len(args)-1] != "PROMPT-BODY" {
		t.Errorf("prompt not positional/last: %v", args)
	}
}

func TestClaudeFreshRunNoModel(t *testing.T) {
	defer installHelper()()
	argsOut := claudeEnv(t, []string{
		`EMIT {"type":"result","subtype":"success","result":"done"}`,
	})
	h := newClaude(nil)
	_, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "p",
		Mode:         core.ModeImplement,
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if v := argValue(readArgs(t, argsOut), "--model"); v != "" {
		t.Errorf("--model should be absent when Model empty, got %q", v)
	}
}

func TestClaudeContinuationResume(t *testing.T) {
	defer installHelper()()
	argsOut := claudeEnv(t, []string{
		`EMIT {"type":"result","subtype":"success","result":"ok"}`,
	})
	sess := filepath.Join(t.TempDir(), "claude.session")
	if err := os.WriteFile(sess, []byte("  sess-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newClaude(nil)
	_, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		SessionPath:  sess,
		Prompt:       "continue",
		Mode:         core.ModeImplement,
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if v := argValue(readArgs(t, argsOut), "--resume"); v != "sess-123" {
		t.Errorf("--resume = %q, want sess-123 (trimmed)", v)
	}
}

func TestClaudeEventMapping(t *testing.T) {
	defer installHelper()()
	claudeEnv(t, []string{
		`EMIT {"type":"system","subtype":"init","session_id":"abc-1"}`,
		`EMIT {"type":"assistant","message":{"content":[{"type":"text","text":"thinking"},{"type":"tool_use","name":"Edit"}]}}`,
		`EMIT {"type":"user","message":{"content":[{"type":"tool_result","is_error":false,"content":"file written"}]}}`,
		`EMIT {"type":"assistant","message":{"content":[{"type":"text","text":"final answer"}]}}`,
		`EMIT {"type":"result","subtype":"success","result":"final answer","num_turns":3}`,
	})

	var events []core.AgentEvent
	h := newClaude(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "p",
		Mode:         core.ModeImplement,
		Timeout:      5 * time.Second,
		OnEvent:      func(e core.AgentEvent) { events = append(events, e) },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Iterations != 3 {
		t.Errorf("Iterations = %d, want 3 (num_turns)", res.Iterations)
	}
	if res.FinalMessage != "final answer" {
		t.Errorf("FinalMessage = %q", res.FinalMessage)
	}
	if string(res.SessionData) != "abc-1" {
		t.Errorf("SessionData = %q, want abc-1", res.SessionData)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Type)
	}
	joined := strings.Join(kinds, ",")
	for _, want := range []string{"info", "assistant_message", "tool_start", "tool_end"} {
		if !strings.Contains(joined, want) {
			t.Errorf("event kind %q missing from %v", want, kinds)
		}
	}
	// tool_start must carry the tool name.
	sawTool := false
	for _, e := range events {
		if e.Type == "tool_start" && e.Tool == "Edit" {
			sawTool = true
		}
	}
	if !sawTool {
		t.Errorf("tool_start with Tool=Edit not emitted: %+v", events)
	}
}

func TestClaudeFollowUpAppended(t *testing.T) {
	defer installHelper()()
	argsOut := claudeEnv(t, []string{
		`EMIT {"type":"result","subtype":"success","result":"ok"}`,
	})
	h := newClaude(nil)
	_, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "base prompt",
		FollowUp:     "double check tests",
		Mode:         core.ModeImplement,
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	args := readArgs(t, argsOut)
	prompt := args[len(args)-1]
	if !strings.Contains(prompt, "base prompt") ||
		!strings.Contains(prompt, "Before finishing: double check tests") {
		t.Errorf("prompt did not append follow-up: %q", prompt)
	}
}

func TestClaudeSessionDataPlanNil(t *testing.T) {
	defer installHelper()()
	claudeEnv(t, []string{
		`EMIT {"type":"system","subtype":"init","session_id":"plan-sess"}`,
		`EMIT {"type":"result","subtype":"success","result":"plan done"}`,
	})
	h := newClaude(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "plan",
		Mode:         core.ModePlan,
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.SessionData != nil {
		t.Errorf("plan mode SessionData must be nil, got %q", res.SessionData)
	}
	if res.SessionFile != "" {
		t.Errorf("plan mode SessionFile must be empty, got %q", res.SessionFile)
	}
}

func TestClaudeNonzeroExitNoResult(t *testing.T) {
	defer installHelper()()
	t.Setenv("HELPER_EXIT", "1")
	claudeEnv(t, []string{
		`STDERR fatal: model overloaded, retry later`,
	})
	h := newClaude(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "p",
		Mode:         core.ModeImplement,
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "error" {
		t.Fatalf("status = %q, want error", res.Status)
	}
	if !strings.Contains(res.FinalMessage, "model overloaded") {
		t.Errorf("FinalMessage should carry stderr tail, got %q", res.FinalMessage)
	}
}
