package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"

	"github.com/prnsh/knight/internal/core"
)

// claudeHarness runs Claude Code in headless mode (-p / --print) with
// stream-json output, mapping each JSON line to a core.AgentEvent. It uses the
// user's own authentication and settings — Provider/APIKey are ignored.
//
// Frozen decisions (spec 30): the entire prompt is passed positionally (no
// --append-system-prompt), and plan-mode restriction is prompt-level only (no
// --disallowedTools).
type claudeHarness struct {
	logger *slog.Logger
}

func newClaude(logger *slog.Logger) *claudeHarness {
	return &claudeHarness{logger: defaultLogger(logger)}
}

func (h *claudeHarness) Name() string { return "claude" }

func (h *claudeHarness) Available() error {
	if _, err := exec.LookPath("claude"); err != nil {
		return fmt.Errorf("claude binary not found on PATH — install Claude Code from https://claude.com/claude-code")
	}
	return nil
}

func (h *claudeHarness) Run(ctx context.Context, req core.RunRequest) (core.RunResult, error) {
	plan := req.Mode == core.ModePlan

	prompt := req.Prompt
	if req.FollowUp != "" {
		// claude has no queued follow-up; fold it into the prompt.
		prompt += "\n\n---\n\nBefore finishing: " + req.FollowUp
	}

	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--dangerously-skip-permissions",
	}
	if req.Config.Model != "" {
		args = append(args, "--model", req.Config.Model)
	}
	// Continuation: SessionPath holds a trimmed claude session id.
	if req.SessionPath != "" {
		if data, err := os.ReadFile(req.SessionPath); err == nil {
			if id := strings.TrimSpace(string(data)); id != "" {
				args = append(args, "--resume", id)
			}
		}
	}
	args = append(args, req.Config.ExtraArgs...)
	// The prompt goes last as the positional argument.
	args = append(args, prompt)

	cmd := startCmd(ctx, "claude", args...)
	cmd.Dir = req.WorktreePath
	cmd.Env = os.Environ()
	setProcessGroup(cmd)

	stderr := newTailBuffer(stderrLimit)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return core.RunResult{}, fmt.Errorf("claude stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return core.RunResult{}, fmt.Errorf("starting claude: %w", err)
	}

	var (
		sessionID    string
		lastText     string
		resultMsg    string
		iterations   int
		resultSeen   bool
		resultStatus string
	)

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024) // 10 MiB max token
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev map[string]any
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				continue
			}
			switch typ, _ := ev["type"].(string); typ {
			case "system":
				if sub, _ := ev["subtype"].(string); sub == "init" {
					if id, _ := ev["session_id"].(string); id != "" {
						sessionID = id
						emit(req.OnEvent, core.AgentEvent{Type: "info", Text: "session " + id})
					}
				}
			case "assistant":
				for _, block := range claudeContent(ev) {
					switch bt, _ := block["type"].(string); bt {
					case "tool_use":
						name, _ := block["name"].(string)
						emit(req.OnEvent, core.AgentEvent{Type: "tool_start", Tool: name})
					case "text":
						text, _ := block["text"].(string)
						if text != "" {
							lastText = text
							emit(req.OnEvent, core.AgentEvent{Type: "assistant_message", Text: text})
						}
					}
				}
			case "user":
				for _, block := range claudeContent(ev) {
					if bt, _ := block["type"].(string); bt != "tool_result" {
						continue
					}
					iterations++
					isErr, _ := block["is_error"].(bool)
					emit(req.OnEvent, core.AgentEvent{
						Type: "tool_end",
						Text: claudeToolResultText(block),
						Err:  isErr,
					})
				}
			case "result":
				resultSeen = true
				sub, _ := ev["subtype"].(string)
				isErr, _ := ev["is_error"].(bool)
				switch {
				case sub == "success" && !isErr:
					resultStatus = "completed"
				case sub == "error_max_turns":
					resultStatus = "max_iterations_reached"
				default:
					resultStatus = "error"
				}
				if r, _ := ev["result"].(string); r != "" {
					resultMsg = r
				}
				if n, ok := ev["num_turns"].(float64); ok {
					iterations = int(n)
				}
				return
			}
		}
	}()

	runCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	timedOut := false
	select {
	case <-readerDone:
	case <-runCtx.Done():
		timedOut = true
	}

	killProcessGroup(cmd)
	waitErr := cmd.Wait()
	<-readerDone

	var sessionData []byte
	var sessionFile string
	if !plan && sessionID != "" {
		sessionData = []byte(sessionID)
		sessionFile = "claude.session"
	}

	if timedOut {
		h.logger.Warn("claude agent timed out", slog.Int("iterations", iterations))
		return core.RunResult{
			Status:       "max_iterations_reached",
			FinalMessage: "Agent run timed out.",
			Iterations:   iterations,
			SessionData:  sessionData,
			SessionFile:  sessionFile,
			Stderr:       stderr.String(),
		}, nil
	}

	if !resultSeen {
		// Non-zero exit with no result event → error with stderr tail.
		tail := strings.TrimSpace(stderr.String())
		h.logger.Warn("claude exited without a result event", slog.Any("err", waitErr))
		return core.RunResult{
			Status:       "error",
			FinalMessage: firstNonEmpty(tail, "Agent run failed."),
			Iterations:   iterations,
			SessionData:  sessionData,
			SessionFile:  sessionFile,
			Stderr:       stderr.String(),
		}, nil
	}

	return core.RunResult{
		Status:       resultStatus,
		FinalMessage: firstNonEmpty(resultMsg, lastText, "Agent run completed."),
		Iterations:   iterations,
		SessionData:  sessionData,
		SessionFile:  sessionFile,
		Stderr:       stderr.String(),
	}, nil
}

// claudeContent returns the message.content blocks of an assistant/user event.
func claudeContent(ev map[string]any) []map[string]any {
	msg, ok := ev["message"].(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := msg["content"].([]any)
	if !ok {
		return nil
	}
	blocks := make([]map[string]any, 0, len(raw))
	for _, b := range raw {
		if block, ok := b.(map[string]any); ok {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// claudeToolResultText extracts the text of a tool_result block. content may
// be a plain string or an array of {type:text,text:…} blocks.
func claudeToolResultText(block map[string]any) string {
	switch c := block["content"].(type) {
	case string:
		return c
	case []any:
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" {
					if s, _ := m["text"].(string); s != "" {
						return s
					}
				}
			}
		}
	}
	return ""
}
