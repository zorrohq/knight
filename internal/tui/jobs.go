package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
)

// jobsViewMode selects which sub-view the Jobs tab is currently showing.
type jobsViewMode int

const (
	jobsList jobsViewMode = iota
	jobsDetail
	jobsNewJob
)

// filterCycle is the `f` key's status filter rotation: all -> pending ->
// running -> completed -> failed -> all.
var filterCycle = []core.JobStatus{"", core.StatusPending, core.StatusRunning, core.StatusCompleted, core.StatusFailed}

func filterLabel(s core.JobStatus) string {
	if s == "" {
		return "all"
	}
	return string(s)
}

// detailState is the Jobs tab's job-detail sub-view: metadata card, stage
// timeline, and a tailing log viewport.
type detailState struct {
	job           core.Job
	events        []store.JobEvent
	log           viewport.Model
	logRaw        string
	follow        bool
	confirmCancel bool
	notice        string
}

// newJobState is the Jobs tab's `n` manual-trigger flow.
type newJobState struct {
	step       int // 0 = issue number, 1 = instructions
	issueInput textinput.Model
	instrInput textinput.Model
	err        string
}

func newNewJobState() newJobState {
	issue := textinput.New()
	issue.Placeholder = "issue number (blank = repo-level)"
	issue.Focus()
	instr := textinput.New()
	instr.Placeholder = "instructions"
	return newJobState{issueInput: issue, instrInput: instr}
}

// jobsModel is the Jobs tab: a table of jobs plus its detail and new-job
// sub-views.
type jobsModel struct {
	mode          jobsViewMode
	table         table.Model
	filterIdx     int
	jobs          []core.Job
	width, height int
	now           func() time.Time

	detail detailState
	newJob newJobState
}

func newJobsModel(now func() time.Time) jobsModel {
	t := table.New(
		table.WithColumns(jobsColumns(80)),
		table.WithFocused(true),
	)
	return jobsModel{mode: jobsList, table: t, now: now}
}

// jobsColumns computes proportional column widths from the available
// width, so the table relayouts on WindowSizeMsg instead of using fixed
// pixel widths. Below a threshold, non-ID columns shrink to their minimum.
func jobsColumns(width int) []table.Column {
	statusW, idW, modeW, attemptsW, ageW, prW := 12, 8, 10, 10, 6, 3
	fixed := statusW + idW + modeW + attemptsW + ageW + prW
	if width < fixed+8 {
		statusW, modeW, attemptsW, ageW, prW = 8, 6, 6, 4, 2
		fixed = statusW + idW + modeW + attemptsW + ageW + prW
	}
	issueW := width - fixed
	if issueW < 6 {
		issueW = 6
	}
	return []table.Column{
		{Title: "STATUS", Width: statusW},
		{Title: "ID", Width: idW},
		{Title: "ISSUE", Width: issueW},
		{Title: "MODE", Width: modeW},
		{Title: "ATTEMPTS", Width: attemptsW},
		{Title: "AGE", Width: ageW},
		{Title: "PR", Width: prW},
	}
}

// SetSize relayouts the table (and any open sub-view) for width x height.
func (m *jobsModel) SetSize(width, height int) {
	m.width, m.height = width, height
	m.table.SetColumns(jobsColumns(width))
	m.table.SetWidth(width)
	tableHeight := height - 2
	if tableHeight < 1 {
		tableHeight = 1
	}
	m.table.SetHeight(tableHeight)

	logHeight := height - 10
	if logHeight < 3 {
		logHeight = 3
	}
	m.detail.log.Width = width
	m.detail.log.Height = logHeight
}

// setJobs replaces the job list and rebuilds table rows.
func (m *jobsModel) setJobs(jobs []core.Job, spinnerFrame string) {
	m.jobs = jobs
	m.rebuildRows(spinnerFrame)
}

func (m *jobsModel) rebuildRows(spinnerFrame string) {
	rows := make([]table.Row, 0, len(m.jobs))
	for _, j := range m.jobs {
		rows = append(rows, table.Row{
			renderBadge(j.Status, spinnerFrame),
			shortID(j.ID),
			issueLabel(j),
			modeLabel(j.Mode),
			fmt.Sprintf("%d/%d", j.Attempts, j.MaxAttempts),
			formatAge(m.now().Sub(j.CreatedAt)),
			prMark(j),
		})
	}
	m.table.SetRows(rows)
}

func renderBadge(status core.JobStatus, spinnerFrame string) string {
	label := string(status)
	if status == core.StatusRunning {
		frame := spinnerFrame
		if frame == "" {
			frame = "*"
		}
		label = frame + " " + label
	}
	return badgeStyle(status).Render(label)
}

// selectedJob returns the job under the table cursor, if any.
func (m *jobsModel) selectedJob() (core.Job, bool) {
	idx := m.table.Cursor()
	if idx < 0 || idx >= len(m.jobs) {
		return core.Job{}, false
	}
	return m.jobs[idx], true
}

// openDetail switches into the detail sub-view for job, resets its log
// viewport, and returns the Cmds that fetch events and start the log tail.
func (m *jobsModel) openDetail(b Backend, job core.Job) tea.Cmd {
	m.mode = jobsDetail
	logVP := viewport.New(m.width, maxInt(m.height-10, 3))
	m.detail = detailState{job: job, log: logVP, follow: true}
	return tea.Batch(jobEventsCmd(b, job.ID), logTailCmd(b, job.ID))
}

func (m *jobsModel) closeDetail() {
	m.mode = jobsList
	m.detail = detailState{}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// applyLogUpdate appends newly-tailed log content, preserving the
// scroll-position/autoscroll semantics: if the viewport was already pinned
// to the bottom (or follow is on), it stays pinned after the new content is
// set; otherwise the user's scroll position is left alone.
func (d *detailState) applyLogUpdate(content string) {
	if content == d.logRaw {
		return
	}
	wasAtBottom := d.log.AtBottom() || d.logRaw == ""
	d.logRaw = content
	d.log.SetContent(formatLogContent(content))
	if d.follow || wasAtBottom {
		d.log.GotoBottom()
	}
}

// renderTimeline renders the stage progression as
// "queued ✓ -> preparing_worktree ✓ -> running_agent ⠸".
func renderTimeline(job core.Job, events []store.JobEvent, spinnerFrame string) string {
	seen := make(map[string]bool, len(events))
	for _, e := range events {
		seen[e.Stage] = true
	}

	terminal := job.Status == core.StatusCompleted || job.Status == core.StatusFailed || job.Status == core.StatusCancelled

	lastIdx := -1
	for i, s := range stageOrder {
		if seen[s] {
			lastIdx = i
		}
	}

	parts := make([]string, 0, len(stageOrder))
	for i, s := range stageOrder {
		var marker string
		switch {
		case seen[s]:
			marker = lipgloss.NewStyle().Foreground(colorGreen).Render("✓")
		case i == lastIdx+1 && !terminal:
			frame := spinnerFrame
			if frame == "" {
				frame = "⠸"
			}
			marker = lipgloss.NewStyle().Foreground(colorBlue).Render(frame)
		default:
			marker = dimStyle.Render("○")
		}
		parts = append(parts, s+" "+marker)
	}
	return strings.Join(parts, "  →  ")
}

// renderMetadata renders the detail view's metadata card.
func renderMetadata(job core.Job, width int) string {
	errText := job.LastError
	if errText == "" {
		errText = "-"
	}
	lines := []string{
		fmt.Sprintf("id:       %s", job.ID),
		fmt.Sprintf("trace:    %s", job.TraceID),
		fmt.Sprintf("branch:   %s", orDash(job.Branch)),
		fmt.Sprintf("status:   %s", badgeStyle(job.Status).Render(string(job.Status))),
		fmt.Sprintf("attempts: %d/%d", job.Attempts, job.MaxAttempts),
		fmt.Sprintf("pr:       %s", orDash(job.PRURL)),
		fmt.Sprintf("error:    %s", wrapText(errText, maxInt(width-10, 20))),
	}
	return cardStyle.Render(strings.Join(lines, "\n"))
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// parseIssueNumber parses the new-job flow's issue number input: blank
// means 0 (repo-level).
func parseIssueNumber(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("issue number must be a number: %w", err)
	}
	return n, nil
}
