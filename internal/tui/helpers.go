package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/prnsh/knight/internal/core"
)

// formatAge renders d as a compact human duration ("5s", "3m", "2h", "4d").
func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// shortID truncates a job ID to its first 8 characters for compact display.
func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// issueLabel is the ISSUE column: "#n" for issue-triggered jobs, the repo
// name for repo-level / manual jobs with no issue number.
func issueLabel(j core.Job) string {
	if j.IssueNumber > 0 {
		return fmt.Sprintf("#%d", j.IssueNumber)
	}
	return j.Repo
}

// modeLabel renders an ExecutionMode, filling in a placeholder for the
// unresolved (not-yet-classified) mode.
func modeLabel(m core.ExecutionMode) string {
	if m == core.ModeUnresolved {
		return "-"
	}
	return string(m)
}

// prMark renders the PR(✓) column.
func prMark(j core.Job) string {
	if j.PRURL != "" {
		return "✓"
	}
	return ""
}

// wrapText wraps s to width columns (word-wrapping on spaces), preserving
// existing newlines.
func wrapText(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		out = append(out, wrapLine(para, width))
	}
	return strings.Join(out, "\n")
}

func wrapLine(line string, width int) string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	lineLen := 0
	for i, w := range words {
		if lineLen > 0 && lineLen+1+len(w) > width {
			b.WriteByte('\n')
			lineLen = 0
		} else if i > 0 {
			b.WriteByte(' ')
			lineLen++
		}
		b.WriteString(w)
		lineLen += len(w)
	}
	return b.String()
}

// jobLogLine mirrors watch's per-job jsonl log line shape.
type jobLogLine struct {
	TS      string `json:"ts"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

// formatLogContent renders raw jsonl log bytes as human-readable lines,
// falling back to the raw line for anything that doesn't parse.
func formatLogContent(raw string) string {
	raw = strings.TrimRight(raw, "\n")
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l == "" {
			continue
		}
		var e jobLogLine
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			out = append(out, l)
			continue
		}
		if e.Message != "" {
			out = append(out, fmt.Sprintf("%s  %-20s %s", e.TS, e.Stage, e.Message))
		} else {
			out = append(out, fmt.Sprintf("%s  %s", e.TS, e.Stage))
		}
	}
	return strings.Join(out, "\n")
}

// truncateToWidth trims s to at most width runes, appending an ellipsis
// when it had to cut, so single-line chrome (header/footer) never wraps.
func truncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	if width <= 1 {
		return string(r[:width])
	}
	return string(r[:width-1]) + "…"
}

// stageOrder is the pipeline's expected stage sequence, used to render the
// detail view's timeline.
var stageOrder = []string{
	core.StageQueued,
	core.StagePreparing,
	core.StageRunningAgent,
	core.StageCommitting,
	core.StagePushing,
	core.StageCreatingPR,
	core.StageNotifying,
	core.StageDone,
}
