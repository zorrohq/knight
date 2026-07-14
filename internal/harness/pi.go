package harness

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prnsh/knight/internal/core"
)

// piHarness runs the pi coding agent (@mariozechner/pi-coding-agent) in RPC
// mode, mapping its JSONL event stream to a core.RunResult. It is a direct
// port of v1's service.py; the switch_session handshake, single-reader
// ownership of stdout, and stdin-open-for-life behavior are load-bearing
// (docs/core.md invariants #1–#3).
type piHarness struct {
	logger *slog.Logger
	// switchTimeout bounds the wait for the switch_session response before the
	// prompt is sent anyway (invariant #1: 30s deadline). Injectable for tests.
	switchTimeout time.Duration
}

func newPi(logger *slog.Logger) *piHarness {
	return &piHarness{logger: defaultLogger(logger), switchTimeout: 30 * time.Second}
}

func (h *piHarness) Name() string { return "pi" }

func (h *piHarness) Available() error {
	if _, err := exec.LookPath("pi"); err != nil {
		return fmt.Errorf("pi binary not found on PATH — install it with 'npm install -g @mariozechner/pi-coding-agent'")
	}
	return nil
}

// providerEnvVar returns the API-key env var pi expects for a given (mapped)
// provider name.
func providerEnvVar(provider string) string {
	switch provider {
	case "openai":
		return "OPENAI_API_KEY"
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "google":
		return "GOOGLE_API_KEY"
	default:
		return ""
	}
}

// mapPiProvider applies v1's provider mapping (google-genai → google), else
// passthrough.
func mapPiProvider(p string) string {
	if p == "google-genai" {
		return "google"
	}
	return p
}

func (h *piHarness) Run(ctx context.Context, req core.RunRequest) (core.RunResult, error) {
	provider := mapPiProvider(req.Config.Provider)
	model := req.Config.Model
	apiKey := req.Config.APIKey

	// Fail before launching so the watcher can render a remediation hint.
	if provider == "" || model == "" || apiKey == "" {
		return core.RunResult{}, fmt.Errorf(
			"pi harness requires a provider, model, and API key — set them in your repo config and .env (missing: %s)",
			strings.Join(missingPiFields(provider, model, apiKey), ", "),
		)
	}
	envVar := providerEnvVar(provider)
	if envVar == "" {
		return core.RunResult{}, fmt.Errorf("pi harness: unsupported provider %q (expected openai, anthropic, or google-genai)", req.Config.Provider)
	}

	plan := req.Mode == core.ModePlan

	// Session temp dir. On continuation we copy the prior session JSONL in; pi
	// accepts any filename, so we always name it session.jsonl.
	sessionDir, err := os.MkdirTemp("", "knight-pi-")
	if err != nil {
		return core.RunResult{}, fmt.Errorf("creating pi session dir: %w", err)
	}
	defer os.RemoveAll(sessionDir)

	sessionFilePath := filepath.Join(sessionDir, "session.jsonl")
	haveSession := false
	if req.SessionPath != "" {
		if data, rerr := os.ReadFile(req.SessionPath); rerr == nil {
			if werr := os.WriteFile(sessionFilePath, data, 0o600); werr != nil {
				return core.RunResult{}, fmt.Errorf("restoring pi session: %w", werr)
			}
			haveSession = true
		}
	}
	// Continuation = a prior session exists AND we are not planning. Plan mode
	// never continues a session (invariant #8).
	continuation := haveSession && !plan

	args := []string{
		"--mode", "rpc",
		"--session-dir", sessionDir,
		"--provider", provider,
		"--model", model,
	}
	if plan {
		extPath := filepath.Join(sessionDir, "plan_extension.ts")
		if werr := os.WriteFile(extPath, planExtension, 0o600); werr != nil {
			return core.RunResult{}, fmt.Errorf("writing plan extension: %w", werr)
		}
		args = append(args, "-e", extPath)
	}
	args = append(args, req.Config.ExtraArgs...)

	cmd := startCmd(ctx, "pi", args...)
	cmd.Dir = req.WorktreePath
	cmd.Env = append(os.Environ(), envVar+"="+apiKey, "NO_COLOR=1")
	setProcessGroup(cmd)

	stderr := newTailBuffer(stderrLimit)
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return core.RunResult{}, fmt.Errorf("pi stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return core.RunResult{}, fmt.Errorf("pi stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return core.RunResult{}, fmt.Errorf("starting pi: %w", err)
	}

	// All stdin writes after Start funnel through stdinMu: the reader goroutine
	// (UI responses), the switch-deadline timer, and this setup block may all
	// write. Keep stdin open for the whole run — closing it makes pi exit
	// immediately (invariant #3).
	var stdinMu sync.Mutex
	writeMsg := func(v any) error {
		b, _ := json.Marshal(v)
		stdinMu.Lock()
		defer stdinMu.Unlock()
		_, werr := stdin.Write(append(b, '\n'))
		return werr
	}

	promptMsg := map[string]any{"type": "prompt", "message": req.Prompt}
	var sendPromptOnce sync.Once
	sendPrompt := func() { sendPromptOnce.Do(func() { _ = writeMsg(promptMsg) }) }

	// Setup command order is exact: auto_compaction, auto_retry, follow_up
	// (only when non-empty and not planning), then switch_session OR prompt.
	_ = writeMsg(map[string]any{"type": "set_auto_compaction", "enabled": true})
	_ = writeMsg(map[string]any{"type": "set_auto_retry", "enabled": true})
	if req.FollowUp != "" && !plan {
		_ = writeMsg(map[string]any{"type": "follow_up", "message": req.FollowUp})
	}
	if continuation {
		// switch_session does async file I/O inside pi; the prompt must wait for
		// the response or pi routes it to the old session and discards it.
		_ = writeMsg(map[string]any{"type": "switch_session", "sessionPath": sessionFilePath})
	} else {
		sendPrompt()
	}

	// Reader state (owned solely by the reader goroutine until readerDone).
	var (
		iterations   int
		finalMessage string
		agentEndSeen bool
		agentEndSt   string
		pending      = map[string]string{}
	)

	readerDone := make(chan struct{})
	// deadlinePassed lets the reader leave switch-wait mode when the timer fires
	// (invariant #1: an idle stream must still release the prompt at 30s).
	var deadlinePassed atomic.Bool
	var switchTimer *time.Timer
	if continuation {
		switchTimer = time.AfterFunc(h.switchTimeout, func() {
			h.logger.Warn("pi switch_session timed out; sending prompt anyway")
			deadlinePassed.Store(true)
			sendPrompt()
		})
	}

	go func() {
		defer close(readerDone)
		waitingForSwitch := continuation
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
			evType, _ := ev["type"].(string)

			if waitingForSwitch {
				if deadlinePassed.Load() {
					// The timer already sent the prompt; resume normal handling
					// starting with this event.
					waitingForSwitch = false
				} else if evType == "response" && ev["command"] == "switch_session" {
					waitingForSwitch = false
					if switchTimer != nil {
						switchTimer.Stop()
					}
					sendPrompt()
					continue
				} else {
					// Keep auto-responding to UI requests while we wait.
					if evType == "extension_ui_request" {
						h.respondUI(ev, writeMsg)
					}
					continue
				}
			}

			switch evType {
			case "agent_end":
				agentEndSeen = true
				agentEndSt = piReason(ev)
				return
			case "extension_ui_request":
				h.respondUI(ev, writeMsg)
			case "tool_execution_start":
				callID, _ := ev["toolCallId"].(string)
				name, _ := ev["toolName"].(string)
				if name == "" {
					name = "unknown"
				}
				if callID != "" {
					pending[callID] = name
				}
				emit(req.OnEvent, core.AgentEvent{Type: "tool_start", Tool: name})
			case "tool_execution_end":
				iterations++
				callID, _ := ev["toolCallId"].(string)
				name := pending[callID]
				delete(pending, callID)
				if name == "" {
					if n, _ := ev["toolName"].(string); n != "" {
						name = n
					} else {
						name = "unknown"
					}
				}
				isErr, _ := ev["isError"].(bool)
				emit(req.OnEvent, core.AgentEvent{
					Type: "tool_end",
					Tool: name,
					Text: piResultText(ev),
					Err:  isErr,
				})
			case "message_end":
				if txt, ok := piAssistantText(ev); ok {
					finalMessage = txt
					emit(req.OnEvent, core.AgentEvent{Type: "assistant_message", Text: txt})
				}
			}
		}
	}()

	// Wait for natural completion, timeout, or context cancellation.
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
		// ctx cancel or req.Timeout expiry: kill and report a timeout.
		timedOut = true
	}
	if switchTimer != nil {
		switchTimer.Stop()
	}

	// Close stdin, kill the group, reap. Exit code is irrelevant post-kill
	// (v1 killed too). Then wait for the reader to drain so its state is
	// safe to read (happens-before via readerDone close).
	_ = stdin.Close()
	killProcessGroup(cmd)
	_ = cmd.Wait()
	<-readerDone

	// Capture the newest session JSONL (skip in plan mode — invariant #8).
	var sessionData []byte
	var sessionFile string
	if !plan {
		if data, name := newestJSONL(sessionDir); name != "" {
			sessionData = data
			sessionFile = name
		}
	}

	if timedOut {
		h.logger.Warn("pi agent timed out", slog.Int("iterations", iterations))
		return core.RunResult{
			Status:       "max_iterations_reached",
			FinalMessage: "Agent run timed out.",
			Iterations:   iterations,
			SessionData:  sessionData,
			SessionFile:  sessionFile,
			Stderr:       stderr.String(),
		}, nil
	}

	status := piStatus(agentEndSeen, agentEndSt)
	return core.RunResult{
		Status:       status,
		FinalMessage: firstNonEmpty(finalMessage, "Agent run completed."),
		Iterations:   iterations,
		SessionData:  sessionData,
		SessionFile:  sessionFile,
		Stderr:       stderr.String(),
	}, nil
}

// respondUI auto-answers an extension_ui_request from the reader goroutine
// (invariant #2): confirm → confirmed:true; select/input/editor → options[0]
// or "".
func (h *piHarness) respondUI(ev map[string]any, writeMsg func(any) error) {
	id, _ := ev["id"].(string)
	method, _ := ev["method"].(string)
	switch method {
	case "confirm":
		_ = writeMsg(map[string]any{"type": "extension_ui_response", "id": id, "confirmed": true})
	case "select", "input", "editor":
		value := ""
		if opts, ok := ev["options"].([]any); ok && len(opts) > 0 {
			if s, ok := opts[0].(string); ok {
				value = s
			}
		}
		_ = writeMsg(map[string]any{"type": "extension_ui_response", "id": id, "value": value})
	}
}

// piReason extracts the agent_end reason/status field (lowercased).
func piReason(ev map[string]any) string {
	reason, _ := ev["reason"].(string)
	if reason == "" {
		reason, _ = ev["status"].(string)
	}
	return strings.ToLower(reason)
}

// piStatus maps the agent_end reason to a RunResult status.
func piStatus(seen bool, reason string) string {
	if !seen {
		return "error"
	}
	if strings.Contains(reason, "max") {
		return "max_iterations_reached"
	}
	if strings.Contains(reason, "error") {
		return "error"
	}
	return "completed"
}

// piResultText pulls result.content[0].text from a tool_execution_end event,
// guarding every nil.
func piResultText(ev map[string]any) string {
	result, ok := ev["result"].(map[string]any)
	if !ok {
		return ""
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		return ""
	}
	first, ok := content[0].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := first["text"].(string)
	return text
}

// piAssistantText pulls the first text block from a message_end assistant
// message.
func piAssistantText(ev map[string]any) (string, bool) {
	msg, ok := ev["message"].(map[string]any)
	if !ok {
		return "", false
	}
	if role, _ := msg["role"].(string); role != "assistant" {
		return "", false
	}
	content, ok := msg["content"].([]any)
	if !ok {
		return "", false
	}
	for _, b := range content {
		block, ok := b.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := block["type"].(string); t == "text" {
			text, _ := block["text"].(string)
			return text, true
		}
	}
	return "", false
}

// newestJSONL returns the content and base name of the most recently modified
// *.jsonl file in dir, or ("", "") when none exists.
func newestJSONL(dir string) ([]byte, string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, ""
	}
	type cand struct {
		name string
		mod  time.Time
	}
	var cands []cand
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		cands = append(cands, cand{name: e.Name(), mod: info.ModTime()})
	}
	if len(cands) == 0 {
		return nil, ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mod.After(cands[j].mod) })
	data, err := os.ReadFile(filepath.Join(dir, cands[0].name))
	if err != nil {
		return nil, ""
	}
	return data, cands[0].name
}

func missingPiFields(provider, model, apiKey string) []string {
	var m []string
	if provider == "" {
		m = append(m, "provider")
	}
	if model == "" {
		m = append(m, "model")
	}
	if apiKey == "" {
		m = append(m, "API key")
	}
	return m
}

// planExtension is the pi plan-mode extension, embedded so it can be written
// into the session dir at run time.
//
//go:embed assets/plan_extension.ts
var planExtension []byte
