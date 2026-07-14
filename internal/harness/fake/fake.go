// Package fake provides a scripted core.Harness for watch/tui/e2e tests. It
// runs no subprocess: Script decides the RunResult for each request, and every
// request is appended to Recorded for assertions.
package fake

import (
	"context"

	"github.com/prnsh/knight/internal/core"
)

// Harness is a scripted core.Harness. Tests set Script to control the result
// (writing any worktree files they need inside Script) and inspect Recorded.
type Harness struct {
	// Script computes the result for a request. When nil, Run returns a
	// zero-value completed result.
	Script func(req core.RunRequest) (core.RunResult, error)
	// Recorded holds every request passed to Run, in order.
	Recorded []core.RunRequest
	// NameStr is returned by Name (defaults to "fake").
	NameStr string
}

// Name returns NameStr, or "fake" when unset.
func (h *Harness) Name() string {
	if h.NameStr != "" {
		return h.NameStr
	}
	return "fake"
}

// Available always reports the fake harness as runnable.
func (h *Harness) Available() error { return nil }

// Run records the request and delegates to Script.
func (h *Harness) Run(_ context.Context, req core.RunRequest) (core.RunResult, error) {
	h.Recorded = append(h.Recorded, req)
	if h.Script == nil {
		return core.RunResult{Status: "completed", FinalMessage: "Agent run completed."}, nil
	}
	return h.Script(req)
}
