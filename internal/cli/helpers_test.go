package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/prnsh/knight/internal/core"
)

// execCLI runs the full command tree against dataDir, capturing stdout and
// stderr. stdin is fed from the given string.
func execCLI(t *testing.T, dataDir, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRootCmd("test")
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"--data-dir", dataDir}, args...))
	err = root.Execute()
	return out.String(), errBuf.String(), err
}

// fakeHarness implements core.Harness without any binary on PATH.
type fakeHarness struct {
	name     string
	availErr error
}

func (f *fakeHarness) Name() string     { return f.name }
func (f *fakeHarness) Available() error { return f.availErr }
func (f *fakeHarness) Run(ctx context.Context, req core.RunRequest) (core.RunResult, error) {
	return core.RunResult{Status: "completed"}, nil
}

// withFakeHarness swaps the newHarness factory for one returning a fake
// whose Available() reports availErr, restoring the real factory on cleanup.
func withFakeHarness(t *testing.T, availErr error) {
	t.Helper()
	old := newHarness
	newHarness = func(name string, logger *slog.Logger) (core.Harness, error) {
		return &fakeHarness{name: name, availErr: availErr}, nil
	}
	t.Cleanup(func() { newHarness = old })
}

// withStdinTerminal forces the stdin-TTY probe for the test's duration.
func withStdinTerminal(t *testing.T, isTTY bool) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func() bool { return isTTY }
	t.Cleanup(func() { stdinIsTerminal = old })
}
