package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/prnsh/knight/internal/config"
)

// multiHandler fans a slog record out to several handlers (stdlib has no
// combinator). Enabled is the OR of the children so a debug-level file
// handler still receives records when stderr is error-only.
type multiHandler struct{ handlers []slog.Handler }

func (m *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range m.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (m *multiHandler) Handle(ctx context.Context, r slog.Record) error {
	var firstErr error
	for _, h := range m.handlers {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		if err := h.Handle(ctx, r.Clone()); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		next[i] = h.WithAttrs(attrs)
	}
	return &multiHandler{handlers: next}
}

func (m *multiHandler) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		next[i] = h.WithGroup(name)
	}
	return &multiHandler{handlers: next}
}

// watchLogger builds the watch/run-mode logger: JSON records appended to
// <data>/logs/knight.log plus a text handler on stderr. In TUI mode the
// stderr handler is clamped to error level so log lines never corrupt the
// Bubble Tea screen; the file log always captures debug/info. The returned
// closer closes the log file.
func watchLogger(a *app, paths config.Paths, stderr io.Writer, tui bool) (*slog.Logger, io.Closer, error) {
	logPath := filepath.Join(paths.LogsDir(), "knight.log")
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("opening log file %s: %w — check filesystem permissions", logPath, err)
	}

	fileLevel := slog.LevelInfo
	if a.verbose {
		fileLevel = slog.LevelDebug
	}
	stderrLevel := a.stderrLevel()
	if tui {
		stderrLevel = slog.LevelError
	}

	logger := slog.New(&multiHandler{handlers: []slog.Handler{
		slog.NewJSONHandler(f, &slog.HandlerOptions{Level: fileLevel}),
		slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: stderrLevel}),
	}})
	return logger, f, nil
}
