package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"

	"github.com/prnsh/knight/internal/watch"
)

// activityModel is the Activity tab: a scrolling feed of every Notification
// the Engine emits, newest at the bottom.
type activityModel struct {
	feed          []watch.Notification
	log           viewport.Model
	width, height int
}

func newActivityModel() activityModel {
	return activityModel{log: viewport.New(80, 20)}
}

func (m *activityModel) SetSize(width, height int) {
	m.width, m.height = width, height
	m.log.Width = width
	m.log.Height = height
	m.render()
}

// append adds n to the feed, preserving scroll-position/autoscroll
// semantics: pinned-to-bottom viewers stay pinned.
func (m *activityModel) append(n watch.Notification) {
	wasAtBottom := m.log.AtBottom() || len(m.feed) == 0
	m.feed = append(m.feed, n)
	m.render()
	if wasAtBottom {
		m.log.GotoBottom()
	}
}

func (m *activityModel) render() {
	lines := make([]string, 0, len(m.feed))
	for _, n := range m.feed {
		lines = append(lines, fmt.Sprintf("%s  %-8s  %-20s  %s",
			n.Time.Format("15:04:05"), shortID(n.JobID), n.Stage, n.Message))
	}
	m.log.SetContent(strings.Join(lines, "\n"))
}
