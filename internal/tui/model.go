package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/watch"
)

// tab selects which top-level tab is active.
type tab int

const (
	tabJobs tab = iota
	tabActivity
)

// rootModel is the single Bubble Tea model driving the whole dashboard: a
// header/tabs/footer frame around the Jobs and Activity tab sub-models.
type rootModel struct {
	backend Backend
	notifCh <-chan watch.Notification

	width, height int

	status watch.Status

	activeTab tab
	jobs      jobsModel
	activity  activityModel

	spinner  spinner.Model
	help     help.Model
	showHelp bool

	notice    string
	noticeSeq int

	quitting bool
}

func newRootModel(b Backend) *rootModel {
	sp := spinner.New(spinner.WithSpinner(spinner.Dot))
	h := help.New()
	return &rootModel{
		backend:   b,
		notifCh:   b.Notifications(),
		jobs:      newJobsModel(time.Now),
		activity:  newActivityModel(),
		spinner:   sp,
		help:      h,
		activeTab: tabJobs,
	}
}

// Run starts the full-screen (alt-screen) Bubble Tea program driving the
// watch-mode dashboard against b. It blocks until the user quits.
func Run(b Backend) error {
	m := newRootModel(b)
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m *rootModel) Init() tea.Cmd {
	return tea.Batch(
		waitForNotification(m.notifCh),
		statusCmd(m.backend),
		jobsRefreshCmd(m.backend, string(filterCycle[m.jobs.filterIdx])),
		statusTickCmd(),
		jobsTickCmd(),
		m.spinner.Tick,
	)
}

func (m *rootModel) currentFilter() string {
	return string(filterCycle[m.jobs.filterIdx])
}

// showNotice sets a transient footer notice that self-clears after
// noticeDuration (spec: "Backend errors -> transient footer notice (3 s),
// never a crash").
func (m *rootModel) showNotice(text string) tea.Cmd {
	m.noticeSeq++
	m.notice = text
	return noticeExpireCmd(m.noticeSeq)
}

func (m *rootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case notificationMsg:
		m.activity.append(watch.Notification(msg))
		return m, tea.Batch(waitForNotification(m.notifCh), jobsRefreshCmd(m.backend, m.currentFilter()))

	case statusMsg:
		m.status = watch.Status(msg)
		return m, statusTickCmd()

	case statusTickMsg:
		return m, statusCmd(m.backend)

	case jobsTickMsg:
		return m, tea.Batch(jobsRefreshCmd(m.backend, m.currentFilter()), jobsTickCmd())

	case jobsMsg:
		if msg.err != nil {
			return m, m.showNotice(fmt.Sprintf("jobs: %v", msg.err))
		}
		m.jobs.setJobs(msg.jobs, m.spinner.View())
		return m, nil

	case jobEventsMsg:
		if m.jobs.mode == jobsDetail && m.jobs.detail.job.ID == msg.id {
			if msg.err != nil {
				m.jobs.detail.notice = msg.err.Error()
			} else {
				m.jobs.detail.events = msg.events
			}
		}
		return m, nil

	case logTailMsg:
		if m.jobs.mode != jobsDetail || m.jobs.detail.job.ID != msg.id {
			// Detail view closed or a different job is open now: stop
			// tailing (do not reissue the Cmd).
			return m, nil
		}
		if msg.err != nil {
			m.jobs.detail.notice = msg.err.Error()
			return m, logTailCmd(m.backend, msg.id)
		}
		m.jobs.detail.applyLogUpdate(msg.content)
		return m, logTailCmd(m.backend, msg.id)

	case triggerResultMsg:
		m.jobs.mode = jobsList
		if msg.err != nil {
			return m, m.showNotice(fmt.Sprintf("trigger: %v", msg.err))
		}
		return m, jobsRefreshCmd(m.backend, m.currentFilter())

	case cancelResultMsg:
		if msg.err != nil {
			return m, m.showNotice(fmt.Sprintf("cancel: %v", msg.err))
		}
		return m, jobsRefreshCmd(m.backend, m.currentFilter())

	case retryResultMsg:
		if msg.err != nil {
			return m, m.showNotice(fmt.Sprintf("retry: %v", msg.err))
		}
		return m, jobsRefreshCmd(m.backend, m.currentFilter())

	case noticeExpireMsg:
		if msg.seq == m.noticeSeq {
			m.notice = ""
		}
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if m.jobs.mode == jobsList {
			m.jobs.rebuildRows(m.spinner.View())
		}
		return m, cmd

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// SetSize relayouts every sub-model for the new terminal size. No fixed
// widths: everything is derived from width/height.
func (m *rootModel) SetSize(w, h int) {
	m.width, m.height = w, h
	const chromeLines = 3 // header + tabs + footer
	body := h - chromeLines
	if body < 1 {
		body = 1
	}
	m.jobs.SetSize(w, body)
	m.activity.SetSize(w, body)
}

func (m *rootModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// The new-job flow captures every keystroke into its focused textinput.
	if m.activeTab == tabJobs && m.jobs.mode == jobsNewJob {
		return m.handleNewJobKey(msg)
	}

	// An open cancel confirmation captures y/n before anything else.
	if m.activeTab == tabJobs && m.jobs.mode == jobsDetail && m.jobs.detail.confirmCancel {
		m.jobs.detail.confirmCancel = false
		if msg.String() == "y" {
			return m, cancelCmd(m.backend, m.jobs.detail.job.ID)
		}
		return m, nil
	}

	switch {
	case key.Matches(msg, keys.Quit):
		m.quitting = true
		return m, tea.Quit
	case key.Matches(msg, keys.Help):
		m.showHelp = !m.showHelp
		return m, nil
	case key.Matches(msg, keys.Tab):
		if m.activeTab == tabJobs {
			m.activeTab = tabActivity
		} else {
			m.activeTab = tabJobs
		}
		return m, nil
	case key.Matches(msg, keys.Pause):
		if m.status.Paused {
			m.status.Paused = false
			return m, resumeCmd(m.backend)
		}
		m.status.Paused = true
		return m, pauseCmd(m.backend)
	}

	if m.activeTab == tabActivity {
		var cmd tea.Cmd
		m.activity.log, cmd = m.activity.log.Update(msg)
		return m, cmd
	}

	switch m.jobs.mode {
	case jobsDetail:
		return m.handleDetailKey(msg)
	default:
		return m.handleJobsListKey(msg)
	}
}

func (m *rootModel) handleJobsListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Filter):
		m.jobs.filterIdx = (m.jobs.filterIdx + 1) % len(filterCycle)
		return m, jobsRefreshCmd(m.backend, m.currentFilter())
	case key.Matches(msg, keys.Enter):
		job, ok := m.jobs.selectedJob()
		if !ok {
			return m, nil
		}
		return m, m.jobs.openDetail(m.backend, job)
	case key.Matches(msg, keys.New):
		m.jobs.mode = jobsNewJob
		m.jobs.newJob = newNewJobState()
		return m, textinput.Blink
	}
	var cmd tea.Cmd
	m.jobs.table, cmd = m.jobs.table.Update(msg)
	return m, cmd
}

func (m *rootModel) handleDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Back):
		m.jobs.closeDetail()
		return m, nil
	case key.Matches(msg, keys.Cancel):
		m.jobs.detail.confirmCancel = true
		return m, nil
	case key.Matches(msg, keys.Retry):
		if m.jobs.detail.job.Status == core.StatusFailed {
			return m, retryCmd(m.backend, m.jobs.detail.job.ID)
		}
		return m, nil
	case key.Matches(msg, keys.Follow):
		m.jobs.detail.follow = !m.jobs.detail.follow
		return m, nil
	}
	var cmd tea.Cmd
	m.jobs.detail.log, cmd = m.jobs.detail.log.Update(msg)
	return m, cmd
}

func (m *rootModel) handleNewJobKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	nj := &m.jobs.newJob
	switch msg.String() {
	case "esc":
		m.jobs.mode = jobsList
		return m, nil
	case "enter":
		if nj.step == 0 {
			if _, err := parseIssueNumber(nj.issueInput.Value()); err != nil {
				nj.err = err.Error()
				return m, nil
			}
			nj.err = ""
			nj.step = 1
			nj.issueInput.Blur()
			return m, nj.instrInput.Focus()
		}
		instructions := strings.TrimSpace(nj.instrInput.Value())
		if instructions == "" {
			nj.err = "instructions are required"
			return m, nil
		}
		issueNumber, _ := parseIssueNumber(nj.issueInput.Value())
		return m, triggerCmd(m.backend, issueNumber, instructions)
	}
	var cmd tea.Cmd
	if nj.step == 0 {
		nj.issueInput, cmd = nj.issueInput.Update(msg)
	} else {
		nj.instrInput, cmd = nj.instrInput.Update(msg)
	}
	return m, cmd
}

// ---- View ----

func (m *rootModel) View() string {
	if m.quitting {
		return ""
	}
	if m.width <= 0 {
		return "initializing…"
	}
	header := m.renderHeader()
	tabs := m.renderTabs()
	var body string
	if m.showHelp {
		body = m.help.FullHelpView(keys.FullHelp())
	} else if m.activeTab == tabJobs {
		body = m.renderJobsTab()
	} else {
		body = m.activity.log.View()
	}
	footer := m.renderFooter()
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, body, footer)
}

func (m *rootModel) renderHeader() string {
	state := "● watching"
	if m.status.Paused {
		state = "⏸ paused"
	}
	repo := m.status.Repo
	if repo == "" {
		repo = "-"
	}
	text := fmt.Sprintf("knight ─ %s ─ %s · queue %d/%d · rate %d · harness %s",
		repo, state, m.status.Running, m.status.Pending+m.status.Running,
		m.status.RateRemaining, m.status.HarnessName)
	return headerStyle.Render(truncateToWidth(text, m.width))
}

func (m *rootModel) renderTabs() string {
	jobsLabel, activityLabel := "[Jobs]", "[Activity]"
	if m.activeTab == tabJobs {
		jobsLabel = tabActive.Render(jobsLabel)
		activityLabel = tabInactive.Render(activityLabel)
	} else {
		jobsLabel = tabInactive.Render(jobsLabel)
		activityLabel = tabActive.Render(activityLabel)
	}
	return jobsLabel + " " + activityLabel
}

func (m *rootModel) renderFooter() string {
	if m.notice != "" {
		return noticeStyle.Render(truncateToWidth(m.notice, m.width))
	}
	return footerStyle.Render(m.help.ShortHelpView(keys.ShortHelp()))
}

func (m *rootModel) renderJobsTab() string {
	switch m.jobs.mode {
	case jobsDetail:
		return m.renderDetail()
	case jobsNewJob:
		return m.renderNewJob()
	default:
		return m.jobs.table.View()
	}
}

func (m *rootModel) renderDetail() string {
	d := &m.jobs.detail
	meta := renderMetadata(d.job, m.width)
	timeline := renderTimeline(d.job, d.events, m.spinner.View())

	followLabel := "follow: off"
	if d.follow {
		followLabel = "follow: on"
	}

	parts := []string{meta, timeline}
	if d.confirmCancel {
		parts = append(parts, confirmStyle.Render("cancel this job? (y/n)"))
	}
	if d.notice != "" {
		parts = append(parts, noticeStyle.Render(d.notice))
	}
	parts = append(parts, dimStyle.Render(followLabel), d.log.View())
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (m *rootModel) renderNewJob() string {
	nj := &m.jobs.newJob
	lines := []string{"Trigger a manual job", "", "Issue number: " + nj.issueInput.View()}
	if nj.step == 1 {
		lines = append(lines, "Instructions: "+nj.instrInput.View())
	}
	if nj.err != "" {
		lines = append(lines, noticeStyle.Render(nj.err))
	}
	return cardStyle.Render(strings.Join(lines, "\n"))
}
