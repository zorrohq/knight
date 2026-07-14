package harness

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file provides the stubbed subprocess used by pi_test.go / claude_test.go
// (the TestHelperProcess pattern). Tests override the package var startCmd so
// "pi"/"claude" re-exec this test binary running TestHelperProcess, which
// speaks the scripted protocol instead of a real agent.

// helperStartCmd re-execs the test binary as the stub subprocess. The helper's
// behavior comes from env vars (set via t.Setenv), which flow through because
// the harness builds the child env from os.Environ().
func helperStartCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cs := append([]string{"-test.run=TestHelperProcess", "--", name}, args...)
	return exec.CommandContext(ctx, os.Args[0], cs...)
}

// installHelper swaps startCmd for helperStartCmd, returning a restore func.
func installHelper() func() {
	orig := startCmd
	startCmd = helperStartCmd
	return func() { startCmd = orig }
}

func appendLine(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

// argValue returns the value following flag in args, or "".
func argValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// TestHelperProcess is not a real test: when GO_WANT_HELPER_PROCESS=1 it acts
// as the stubbed pi/claude subprocess. It must write only the scripted bytes to
// stdout (no test framework noise), so it os.Exits when done.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	// Extract the args after "--": [binaryName, realArgs...].
	var rest []string
	for i, a := range os.Args {
		if a == "--" {
			rest = os.Args[i+1:]
			break
		}
	}
	kind := ""
	var args []string
	if len(rest) > 0 {
		kind = rest[0]
		args = rest[1:]
	}
	// Record the received args for flag assertions, NUL-separated so args that
	// themselves contain newlines (the prompt) survive round-tripping.
	if out := os.Getenv("HELPER_ARGS_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(strings.Join(args, "\x00")), 0o600)
	}

	script := readScript(os.Getenv("HELPER_SCRIPT"))
	exitCode := 0
	if c := os.Getenv("HELPER_EXIT"); c == "1" {
		exitCode = 1
	}

	switch kind {
	case "pi":
		runHelperPi(args, script)
	case "claude":
		runHelperClaude(args, script)
	}
	os.Exit(exitCode)
}

func readScript(path string) []string {
	if path == "" {
		return nil
	}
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

// runHelperPi speaks the pi RPC protocol: a background goroutine records stdin
// lines; the script drives stdout emissions and AWAITs on stdin content.
func runHelperPi(args, script []string) {
	// Optional side effects requested by tests.
	if leak := os.Getenv("HELPER_LEAK_FILE"); leak != "" {
		// A child in the same process group; group kill must prevent the touch.
		_ = exec.Command("sh", "-c", "sleep 5; touch "+leak).Start()
	}
	if extOut := os.Getenv("HELPER_EXT_OUT"); extOut != "" {
		if extPath := argValue(args, "-e"); extPath != "" {
			if data, err := os.ReadFile(extPath); err == nil {
				_ = os.WriteFile(extOut, data, 0o600)
			}
		}
	}
	if content := os.Getenv("HELPER_WRITE_JSONL"); content != "" {
		dir := argValue(args, "--session-dir")
		if dir != "" {
			_ = os.WriteFile(dir+"/a.jsonl", []byte("OLD"), 0o600)
			time.Sleep(30 * time.Millisecond)
			_ = os.WriteFile(dir+"/b.jsonl", []byte(content), 0o600)
		}
	}

	stdinOut := os.Getenv("HELPER_STDIN_OUT")
	var mu sync.Mutex
	var lines []string
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
		for sc.Scan() {
			l := sc.Text()
			// Persist to the capture file BEFORE making the line visible to
			// AWAIT: once AWAIT unblocks, the script may emit agent_end and the
			// harness may kill this whole process group, racing the file write.
			appendLine(stdinOut, l)
			mu.Lock()
			lines = append(lines, l)
			mu.Unlock()
		}
	}()
	seen := func(sub string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range lines {
			if strings.Contains(l, sub) {
				return true
			}
		}
		return false
	}
	await := func(sub string) {
		deadline := time.Now().Add(10 * time.Second)
		for !seen(sub) {
			if time.Now().After(deadline) {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	runScript(script, await)
}

// runHelperClaude emits stream-json; it does not read stdin.
func runHelperClaude(args, script []string) {
	runScript(script, func(string) {})
}

// runScript interprets the directive language shared by both stubs.
func runScript(script []string, await func(string)) {
	for _, line := range script {
		verb, rest, _ := strings.Cut(line, " ")
		switch verb {
		case "EMIT":
			_, _ = os.Stdout.WriteString(rest + "\n")
		case "STDERR":
			_, _ = os.Stderr.WriteString(rest + "\n")
		case "AWAIT":
			await(rest)
		case "SLEEP_MS":
			if d, err := time.ParseDuration(rest + "ms"); err == nil {
				time.Sleep(d)
			}
		case "HANG":
			select {}
		}
	}
}
