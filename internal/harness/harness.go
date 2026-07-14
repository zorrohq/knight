// Package harness implements core.Harness for the supported coding-agent
// backends ("claude", "pi") as host subprocesses running directly in a
// prepared worktree. Both inherit the user's environment so they can reuse
// the user's existing login, settings, and skills.
package harness

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/prnsh/knight/internal/core"
)

// startCmd builds the *exec.Cmd for a subprocess. It is a package var so tests
// can substitute a stub binary (the TestHelperProcess pattern) without a real
// pi/claude on PATH. Production code only ever sets name to a resolved binary.
var startCmd = func(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

// New returns the harness registered under name. The error lists valid names.
func New(name string, logger *slog.Logger) (core.Harness, error) {
	switch name {
	case "pi":
		return newPi(logger), nil
	case "claude":
		return newClaude(logger), nil
	default:
		return nil, fmt.Errorf("unknown harness %q: valid names are %s", name, strings.Join(Names(), ", "))
	}
}

// Names returns the registered harness names.
func Names() []string {
	return []string{"claude", "pi"}
}

// defaultLogger returns a no-op logger when none was injected, so packages
// never reach for the global default (spec 00: loggers are injected).
func defaultLogger(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// truncateRunes limits s to at most n runes without splitting a multibyte
// rune (event text is bounded to 2000 chars).
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

const (
	eventTextLimit = 2000 // AgentEvent.Text cap (chars)
	stderrLimit    = 4096 // RunResult.Stderr cap (bytes)
)

// emit invokes cb (nil-safe) with the text truncated to eventTextLimit.
func emit(cb func(core.AgentEvent), ev core.AgentEvent) {
	if cb == nil {
		return
	}
	ev.Text = truncateRunes(ev.Text, eventTextLimit)
	cb(ev)
}

// tailBuffer is an io.Writer that retains only the last max bytes written,
// so stderr capture keeps the tail (claude reports errors at the end).
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newTailBuffer(max int) *tailBuffer { return &tailBuffer{max: max} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// setProcessGroup starts the process in its own group so we can signal the
// whole tree (harnesses spawn child processes).
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup SIGKILLs the process group started by setProcessGroup,
// falling back to the single process if the group lookup fails.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if pgid, err := syscall.Getpgid(cmd.Process.Pid); err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return
	}
	_ = cmd.Process.Kill()
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
