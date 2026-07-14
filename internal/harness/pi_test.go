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

// piEnv wires the common env for a stubbed pi run: script file plus optional
// stdin/args capture files. Returns the paths of the capture files.
func piEnv(t *testing.T, script []string) (stdinOut, argsOut string) {
	t.Helper()
	dir := t.TempDir()
	sp := filepath.Join(dir, "script.txt")
	if err := os.WriteFile(sp, []byte(strings.Join(script, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	stdinOut = filepath.Join(dir, "stdin.txt")
	argsOut = filepath.Join(dir, "args.txt")
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("HELPER_SCRIPT", sp)
	t.Setenv("HELPER_STDIN_OUT", stdinOut)
	t.Setenv("HELPER_ARGS_OUT", argsOut)
	return stdinOut, argsOut
}

func baseConfig() core.HarnessConfig {
	return core.HarnessConfig{Provider: "anthropic", Model: "claude-x", APIKey: "sk-test"}
}

// readArgs reads a NUL-separated args capture file (preserves newlines within
// individual args, e.g. the prompt).
func readArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(string(data), "\x00")
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestPiFreshRunStdinSequence(t *testing.T) {
	defer installHelper()()
	stdinOut, _ := piEnv(t, []string{
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})

	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "do the thing",
		FollowUp:     "review your work",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "completed" {
		t.Fatalf("status = %q, want completed", res.Status)
	}

	lines := readLines(t, stdinOut)
	if len(lines) != 4 {
		t.Fatalf("stdin lines = %d (%v), want 4", len(lines), lines)
	}
	wantOrder := []string{
		`"type":"set_auto_compaction"`,
		`"type":"set_auto_retry"`,
		`"type":"follow_up"`,
		`"type":"prompt"`,
	}
	for i, want := range wantOrder {
		if !strings.Contains(lines[i], want) {
			t.Errorf("stdin[%d] = %q, want it to contain %q", i, lines[i], want)
		}
	}
	if !strings.Contains(lines[3], "do the thing") {
		t.Errorf("prompt line missing prompt text: %q", lines[3])
	}
}

func TestPiContinuationSwitchHandshake(t *testing.T) {
	defer installHelper()()
	stdinOut, _ := piEnv(t, []string{
		`AWAIT "type":"switch_session"`,
		`EMIT {"type":"response","command":"switch_session"}`,
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})

	sess := filepath.Join(t.TempDir(), "prior.jsonl")
	if err := os.WriteFile(sess, []byte(`{"prior":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		SessionPath:  sess,
		Prompt:       "continue please",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "completed" {
		t.Fatalf("status = %q, want completed", res.Status)
	}
	lines := readLines(t, stdinOut)
	// switch_session must precede the prompt.
	switchIdx, promptIdx := -1, -1
	for i, l := range lines {
		if strings.Contains(l, `"type":"switch_session"`) {
			switchIdx = i
		}
		if strings.Contains(l, `"type":"prompt"`) {
			promptIdx = i
		}
	}
	if switchIdx == -1 || promptIdx == -1 || switchIdx > promptIdx {
		t.Fatalf("expected switch_session before prompt, got %v", lines)
	}
}

func TestPiContinuationSwitchDeadline(t *testing.T) {
	defer installHelper()()
	// The stub never emits the switch response; the deadline timer must send
	// the prompt anyway.
	stdinOut, _ := piEnv(t, []string{
		`AWAIT "type":"switch_session"`,
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})

	sess := filepath.Join(t.TempDir(), "prior.jsonl")
	if err := os.WriteFile(sess, []byte(`{"prior":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newPi(nil)
	h.switchTimeout = 50 * time.Millisecond // injected short deadline

	start := time.Now()
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		SessionPath:  sess,
		Prompt:       "continue please",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "completed" {
		t.Fatalf("status = %q, want completed", res.Status)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Errorf("prompt sent before deadline (%v)", elapsed)
	}
	lines := readLines(t, stdinOut)
	found := false
	for _, l := range lines {
		if strings.Contains(l, `"type":"prompt"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("prompt was never sent after deadline: %v", lines)
	}
}

func TestPiUIAutoResponses(t *testing.T) {
	defer installHelper()()
	// confirm during the switch wait, then select after the prompt.
	stdinOut, _ := piEnv(t, []string{
		`AWAIT "type":"switch_session"`,
		`EMIT {"type":"extension_ui_request","id":"u0","method":"confirm"}`,
		`AWAIT "confirmed":true`,
		`EMIT {"type":"response","command":"switch_session"}`,
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"extension_ui_request","id":"u2","method":"select","options":["opt-a","opt-b"]}`,
		`AWAIT "value":"opt-a"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})

	sess := filepath.Join(t.TempDir(), "prior.jsonl")
	if err := os.WriteFile(sess, []byte(`{"prior":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		SessionPath:  sess,
		Prompt:       "go",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "completed" {
		t.Fatalf("status = %q, want completed", res.Status)
	}
	joined := strings.Join(readLines(t, stdinOut), "\n")
	if !strings.Contains(joined, `"confirmed":true`) {
		t.Errorf("missing confirm auto-response: %s", joined)
	}
	if !strings.Contains(joined, `"value":"opt-a"`) {
		t.Errorf("missing select auto-response (options[0]): %s", joined)
	}
	if !strings.Contains(joined, `"id":"u0"`) || !strings.Contains(joined, `"id":"u2"`) {
		t.Errorf("responses missing echoed ids: %s", joined)
	}
}

func TestPiTimeout(t *testing.T) {
	defer installHelper()()
	leak := filepath.Join(t.TempDir(), "leak")
	t.Setenv("HELPER_LEAK_FILE", leak)
	piEnv(t, []string{
		`AWAIT "type":"prompt"`,
		`HANG`,
	})

	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "work",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Run returned err, want nil: %v", err)
	}
	if res.Status != "max_iterations_reached" {
		t.Fatalf("status = %q, want max_iterations_reached", res.Status)
	}
	if res.FinalMessage != "Agent run timed out." {
		t.Errorf("FinalMessage = %q", res.FinalMessage)
	}
	// The process group must have been killed: the leaked-file child never runs.
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(leak); err == nil {
		t.Errorf("leak file exists — process group was not killed")
	}
}

func TestPiStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		script []string
		want   string
	}{
		{"completed", []string{`AWAIT "type":"prompt"`, `EMIT {"type":"agent_end","reason":"completed"}`}, "completed"},
		{"max", []string{`AWAIT "type":"prompt"`, `EMIT {"type":"agent_end","reason":"max_steps_reached"}`}, "max_iterations_reached"},
		{"error", []string{`AWAIT "type":"prompt"`, `EMIT {"type":"agent_end","reason":"fatal_error"}`}, "error"},
		{"absent", []string{`AWAIT "type":"prompt"`}, "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer installHelper()()
			piEnv(t, tc.script)
			h := newPi(nil)
			res, err := h.Run(context.Background(), core.RunRequest{
				WorktreePath: t.TempDir(),
				Prompt:       "x",
				Mode:         core.ModeImplement,
				Config:       baseConfig(),
				Timeout:      5 * time.Second,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Status != tc.want {
				t.Fatalf("status = %q, want %q", res.Status, tc.want)
			}
		})
	}
}

func TestPiPlanMode(t *testing.T) {
	defer installHelper()()
	extOut := filepath.Join(t.TempDir(), "ext.ts")
	t.Setenv("HELPER_EXT_OUT", extOut)
	stdinOut, argsOut := piEnv(t, []string{
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})

	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "make a plan",
		FollowUp:     "should be suppressed in plan mode",
		Mode:         core.ModePlan,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.SessionData != nil {
		t.Errorf("plan mode must not persist a session, got %d bytes", len(res.SessionData))
	}
	args := readArgs(t, argsOut)
	if argValue(args, "-e") == "" {
		t.Errorf("plan mode missing -e flag: %v", args)
	}
	// Extension file must have been written with the embedded content.
	got, err := os.ReadFile(extOut)
	if err != nil {
		t.Fatalf("reading extension copy: %v", err)
	}
	if string(got) != string(planExtension) {
		t.Errorf("extension file content mismatch (%d vs %d bytes)", len(got), len(planExtension))
	}
	// No follow_up in plan mode.
	for _, l := range readLines(t, stdinOut) {
		if strings.Contains(l, `"type":"follow_up"`) {
			t.Errorf("plan mode sent follow_up: %q", l)
		}
	}
}

func TestPiSessionCapture(t *testing.T) {
	defer installHelper()()
	t.Setenv("HELPER_WRITE_JSONL", "NEWEST-SESSION")
	piEnv(t, []string{
		`AWAIT "type":"prompt"`,
		`EMIT {"type":"agent_end","reason":"completed"}`,
	})
	h := newPi(nil)
	res, err := h.Run(context.Background(), core.RunRequest{
		WorktreePath: t.TempDir(),
		Prompt:       "x",
		Mode:         core.ModeImplement,
		Config:       baseConfig(),
		Timeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(res.SessionData) != "NEWEST-SESSION" {
		t.Errorf("SessionData = %q, want NEWEST-SESSION", res.SessionData)
	}
	if res.SessionFile != "b.jsonl" {
		t.Errorf("SessionFile = %q, want b.jsonl", res.SessionFile)
	}
}

func TestPiMissingConfigPreLaunchError(t *testing.T) {
	// No helper installed: an error must be returned before any subprocess.
	h := newPi(nil)
	cases := []core.HarnessConfig{
		{Model: "m", APIKey: "k"},            // missing provider
		{Provider: "anthropic", APIKey: "k"}, // missing model
		{Provider: "anthropic", Model: "m"},  // missing key
	}
	for _, cfg := range cases {
		_, err := h.Run(context.Background(), core.RunRequest{
			WorktreePath: t.TempDir(),
			Prompt:       "x",
			Mode:         core.ModeImplement,
			Config:       cfg,
		})
		if err == nil {
			t.Errorf("expected pre-launch error for config %+v", cfg)
		}
	}
}
