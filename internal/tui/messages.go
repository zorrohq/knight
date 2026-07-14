package tui

import (
	"context"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
	"github.com/prnsh/knight/internal/watch"
)

// Messages produced by the root model's background Cmds. All backend I/O
// happens inside these Cmds — Update itself never blocks.
type (
	notificationMsg watch.Notification
	statusMsg       watch.Status
	statusTickMsg   time.Time
	jobsTickMsg     time.Time
	noticeExpireMsg struct{ seq int }

	jobsMsg struct {
		jobs []core.Job
		err  error
	}
	jobEventsMsg struct {
		id     string
		events []store.JobEvent
		err    error
	}
	logTailMsg struct {
		id      string
		content string
		err     error
	}
	triggerResultMsg struct {
		job core.Job
		err error
	}
	cancelResultMsg struct {
		id  string
		err error
	}
	retryResultMsg struct {
		id  string
		err error
	}
)

const (
	statusTickInterval = 2 * time.Second
	jobsTickInterval   = 5 * time.Second
	logTickInterval    = 200 * time.Millisecond
	noticeDuration     = 3 * time.Second
)

// waitForNotification blocks (in its own Cmd goroutine) on the backend's
// Notifications channel; the returned Cmd is re-issued after every message
// so the drain never stops for the lifetime of the program.
func waitForNotification(ch <-chan watch.Notification) tea.Cmd {
	return func() tea.Msg {
		n, ok := <-ch
		if !ok {
			return nil
		}
		return notificationMsg(n)
	}
}

func statusCmd(b Backend) tea.Cmd {
	return func() tea.Msg { return statusMsg(b.Status()) }
}

func statusTickCmd() tea.Cmd {
	return tea.Tick(statusTickInterval, func(t time.Time) tea.Msg { return statusTickMsg(t) })
}

func jobsTickCmd() tea.Cmd {
	return tea.Tick(jobsTickInterval, func(t time.Time) tea.Msg { return jobsTickMsg(t) })
}

// jobsRefreshCmd fetches the job list for the current filter ("" = all).
func jobsRefreshCmd(b Backend, status string) tea.Cmd {
	return func() tea.Msg {
		jobs, err := b.Jobs(context.Background(), status, 200)
		return jobsMsg{jobs: jobs, err: err}
	}
}

func jobEventsCmd(b Backend, id string) tea.Cmd {
	return func() tea.Msg {
		events, err := b.JobEvents(context.Background(), id)
		return jobEventsMsg{id: id, events: events, err: err}
	}
}

// logTailCmd polls the job's log file once, after logTickInterval elapses.
// The caller re-issues it after every response as long as the same job's
// detail view is still open (see rootModel.Update).
func logTailCmd(b Backend, id string) tea.Cmd {
	path := b.JobLogPath(id)
	return tea.Tick(logTickInterval, func(time.Time) tea.Msg {
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return logTailMsg{id: id, content: ""}
			}
			return logTailMsg{id: id, err: err}
		}
		return logTailMsg{id: id, content: string(data)}
	})
}

func triggerCmd(b Backend, issueNumber int, instructions string) tea.Cmd {
	return func() tea.Msg {
		job, err := b.Trigger(context.Background(), issueNumber, instructions)
		return triggerResultMsg{job: job, err: err}
	}
}

func cancelCmd(b Backend, id string) tea.Cmd {
	return func() tea.Msg { return cancelResultMsg{id: id, err: b.Cancel(id)} }
}

func retryCmd(b Backend, id string) tea.Cmd {
	return func() tea.Msg { return retryResultMsg{id: id, err: b.Retry(id)} }
}

func pauseCmd(b Backend) tea.Cmd {
	return func() tea.Msg { b.Pause(); return nil }
}

func resumeCmd(b Backend) tea.Cmd {
	return func() tea.Msg { b.Resume(); return nil }
}

// noticeExpireCmd clears a transient footer notice after noticeDuration,
// unless a newer notice has since replaced it (guarded by seq).
func noticeExpireCmd(seq int) tea.Cmd {
	return tea.Tick(noticeDuration, func(time.Time) tea.Msg { return noticeExpireMsg{seq: seq} })
}
