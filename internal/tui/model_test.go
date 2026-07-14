package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/watch"
)

// drainCmd resolves cmd (and, recursively, any tea.BatchMsg it produces)
// into a flat list of messages, simulating what the Bubble Tea runtime
// would eventually deliver back to Update.
func drainCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch v := msg.(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range v {
			out = append(out, drainCmd(c)...)
		}
		return out
	default:
		return []tea.Msg{msg}
	}
}

func newTestModel(fb *fakeBackend) *rootModel {
	m := newRootModel(fb)
	m.SetSize(120, 40)
	return m
}

func TestNotificationAppendsActivityAndRefreshesJobs(t *testing.T) {
	fb := newFakeBackend()
	m := newTestModel(fb)

	n := watch.Notification{JobID: "job-1", Stage: "queued", Message: "hello", Time: time.Now()}
	mi, cmd := m.Update(notificationMsg(n))
	m = mi.(*rootModel)

	if len(m.activity.feed) != 1 || m.activity.feed[0].JobID != "job-1" {
		t.Fatalf("expected notification appended to activity feed, got %+v", m.activity.feed)
	}

	// The batch re-arms waitForNotification (which would otherwise block
	// forever on an empty channel) alongside a jobs refresh; seed the
	// channel so draining the batch doesn't hang, then confirm the fake
	// backend's Jobs was called.
	fb.notifCh <- n
	drainCmd(cmd)
	fb.mu.Lock()
	jobsCalls := len(fb.jobsCalls)
	fb.mu.Unlock()
	if jobsCalls == 0 {
		t.Fatalf("expected a jobs refresh triggered by notification, jobsCalls=%d", jobsCalls)
	}
}

func TestFilterCyclingAndEnterOpensDetail(t *testing.T) {
	fb := newFakeBackend()
	job := core.Job{ID: "abcdefgh1234", Repo: "o/r", Status: core.StatusPending, MaxAttempts: 3, CreatedAt: time.Now()}
	fb.jobs = []core.Job{job}
	m := newTestModel(fb)

	// Seed the table with jobs so Enter has something to select.
	mi, _ := m.Update(jobsMsg{jobs: fb.jobs})
	m = mi.(*rootModel)

	if m.jobs.filterIdx != 0 {
		t.Fatalf("expected initial filter 'all', got idx %d", m.jobs.filterIdx)
	}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	m = mi.(*rootModel)
	if filterCycle[m.jobs.filterIdx] != core.StatusPending {
		t.Fatalf("expected filter to cycle to pending, got %q", filterCycle[m.jobs.filterIdx])
	}
	drainCmd(cmd)
	fb.mu.Lock()
	lastFilter := fb.jobsCalls[len(fb.jobsCalls)-1]
	fb.mu.Unlock()
	if lastFilter != string(core.StatusPending) {
		t.Fatalf("expected Jobs called with filter %q, got %q", core.StatusPending, lastFilter)
	}

	// Enter opens the detail view and starts the log tail + events fetch.
	mi, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(*rootModel)
	if m.jobs.mode != jobsDetail {
		t.Fatalf("expected Enter to open detail view, mode=%v", m.jobs.mode)
	}
	if m.jobs.detail.job.ID != job.ID {
		t.Fatalf("expected detail view for job %s, got %s", job.ID, m.jobs.detail.job.ID)
	}
	msgs := drainCmd(cmd)
	var gotEvents, gotLog bool
	for _, msg := range msgs {
		switch msg.(type) {
		case jobEventsMsg:
			gotEvents = true
		case logTailMsg:
			gotLog = true
		}
	}
	if !gotEvents {
		t.Fatal("expected Enter to start a JobEvents fetch")
	}
	if !gotLog {
		t.Fatal("expected Enter to start the log tail Cmd")
	}
}

func openDetailModel(t *testing.T, fb *fakeBackend, job core.Job) *rootModel {
	t.Helper()
	m := newTestModel(fb)
	mi, _ := m.Update(jobsMsg{jobs: []core.Job{job}})
	m = mi.(*rootModel)
	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return mi.(*rootModel)
}

func TestCancelConfirmYesCallsCancel(t *testing.T) {
	fb := newFakeBackend()
	job := core.Job{ID: "job-yes", Repo: "o/r", Status: core.StatusRunning, MaxAttempts: 3, CreatedAt: time.Now()}
	m := openDetailModel(t, fb, job)

	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m = mi.(*rootModel)
	if !m.jobs.detail.confirmCancel {
		t.Fatal("expected 'c' to open the inline cancel confirmation")
	}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = mi.(*rootModel)
	drainCmd(cmd)

	cancels, _, _, _, _ := fb.counts()
	if cancels != 1 {
		t.Fatalf("expected exactly one Cancel call, got %d", cancels)
	}
	if m.jobs.detail.confirmCancel {
		t.Fatal("expected confirmation to clear after 'y'")
	}
}

func TestCancelConfirmNoSkipsCancel(t *testing.T) {
	fb := newFakeBackend()
	job := core.Job{ID: "job-no", Repo: "o/r", Status: core.StatusRunning, MaxAttempts: 3, CreatedAt: time.Now()}
	m := openDetailModel(t, fb, job)

	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m = mi.(*rootModel)
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	m = mi.(*rootModel)
	drainCmd(cmd)

	cancels, _, _, _, _ := fb.counts()
	if cancels != 0 {
		t.Fatalf("expected zero Cancel calls after declining, got %d", cancels)
	}
}

func TestNewJobFlowTriggersWithParsedIssueAndInstructions(t *testing.T) {
	fb := newFakeBackend()
	fb.triggerJob = core.Job{ID: "new-job"}
	m := newTestModel(fb)

	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	m = mi.(*rootModel)
	if m.jobs.mode != jobsNewJob {
		t.Fatalf("expected 'n' to open the new-job flow, mode=%v", m.jobs.mode)
	}

	for _, r := range "42" {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mi.(*rootModel)
	}
	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(*rootModel)
	if m.jobs.newJob.step != 1 {
		t.Fatalf("expected Enter to advance to the instructions step, step=%d", m.jobs.newJob.step)
	}

	for _, r := range "fix the bug" {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mi.(*rootModel)
	}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mi.(*rootModel)
	drainCmd(cmd)

	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.triggerCalls) != 1 {
		t.Fatalf("expected exactly one Trigger call, got %d", len(fb.triggerCalls))
	}
	got := fb.triggerCalls[0]
	if got.issueNumber != 42 || got.instructions != "fix the bug" {
		t.Fatalf("unexpected Trigger call: %+v", got)
	}
}

func TestNewJobFlowBlankIssueDefaultsToZero(t *testing.T) {
	fb := newFakeBackend()
	m := newTestModel(fb)

	mi, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	m = mi.(*rootModel)
	mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // blank issue number
	m = mi.(*rootModel)
	for _, r := range "repo level work" {
		mi, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mi.(*rootModel)
	}
	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drainCmd(cmd)
	_ = mi

	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.triggerCalls) != 1 || fb.triggerCalls[0].issueNumber != 0 {
		t.Fatalf("expected Trigger with issueNumber=0 for blank input, got %+v", fb.triggerCalls)
	}
}

func TestPauseTogglesPauseResumeAndHeader(t *testing.T) {
	fb := newFakeBackend()
	fb.status = watch.Status{Repo: "o/r", Paused: false}
	m := newTestModel(fb)
	mi, _ := m.Update(statusMsg(fb.status))
	m = mi.(*rootModel)

	if strings.Contains(m.renderHeader(), "paused") {
		t.Fatal("expected header to show watching, not paused, initially")
	}

	mi, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	m = mi.(*rootModel)
	drainCmd(cmd)
	if !m.status.Paused {
		t.Fatal("expected pressing 'p' to flip Paused to true")
	}
	if !strings.Contains(m.renderHeader(), "paused") {
		t.Fatalf("expected header to reflect paused state, got %q", m.renderHeader())
	}
	_, _, pauseCalls, resumeCalls, _ := fb.counts()
	if pauseCalls != 1 || resumeCalls != 0 {
		t.Fatalf("expected one Pause call and zero Resume calls, got pause=%d resume=%d", pauseCalls, resumeCalls)
	}

	mi, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	m = mi.(*rootModel)
	drainCmd(cmd)
	if m.status.Paused {
		t.Fatal("expected pressing 'p' again to flip Paused back to false")
	}
	if strings.Contains(m.renderHeader(), "paused") {
		t.Fatal("expected header to show watching again after resume")
	}
	_, _, pauseCalls, resumeCalls, _ = fb.counts()
	if pauseCalls != 1 || resumeCalls != 1 {
		t.Fatalf("expected one Pause and one Resume call total, got pause=%d resume=%d", pauseCalls, resumeCalls)
	}
}

func TestWindowSizeExtremesNoPanicNonEmptyView(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{40, 10}, {200, 60}} {
		fb := newFakeBackend()
		m := newRootModel(fb)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic at %dx%d: %v", sz.w, sz.h, r)
				}
			}()
			mi, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = mi.(*rootModel)
			view := m.View()
			if strings.TrimSpace(view) == "" {
				t.Fatalf("expected non-empty View() at %dx%d", sz.w, sz.h)
			}
		}()
	}
}

func TestAutoscrollPreservedAndPinnedOnLogAppend(t *testing.T) {
	fb := newFakeBackend()
	job := core.Job{ID: "log-job", Repo: "o/r", Status: core.StatusRunning, MaxAttempts: 3, CreatedAt: time.Now()}
	m := openDetailModel(t, fb, job)
	m.jobs.detail.log.Height = 3 // small viewport so content overflows and scroll state matters

	// First content: viewport starts pinned to the bottom (nothing to
	// scroll away from yet), so autoscroll should keep it pinned.
	long := strings.Repeat("line\n", 20)
	mi, _ := m.Update(logTailMsg{id: job.ID, content: long})
	m = mi.(*rootModel)
	if !m.jobs.detail.log.AtBottom() {
		t.Fatal("expected viewport to autoscroll to bottom on first content")
	}

	// User scrolls up: no longer at bottom.
	m.jobs.detail.log.GotoTop()
	if m.jobs.detail.log.AtBottom() {
		t.Fatal("test setup: expected GotoTop to move away from bottom")
	}
	m.jobs.detail.follow = false

	// Further tail content should NOT yank the user back to the bottom.
	longer := long + strings.Repeat("more\n", 20)
	mi, _ = m.Update(logTailMsg{id: job.ID, content: longer})
	m = mi.(*rootModel)
	if m.jobs.detail.log.AtBottom() {
		t.Fatal("expected scroll position to be preserved (not pinned) when user had scrolled up")
	}

	// With follow re-enabled, new content pins back to the bottom.
	m.jobs.detail.follow = true
	evenLonger := longer + strings.Repeat("tail\n", 5)
	mi, _ = m.Update(logTailMsg{id: job.ID, content: evenLonger})
	m = mi.(*rootModel)
	if !m.jobs.detail.log.AtBottom() {
		t.Fatal("expected follow=true to pin the viewport to the bottom on new content")
	}
}

func TestBackendErrorShowsTransientNoticeNotCrash(t *testing.T) {
	fb := newFakeBackend()
	fb.jobsErr = errTest{"boom"}
	m := newTestModel(fb)

	mi, _ := m.Update(jobsMsg{err: fb.jobsErr})
	m = mi.(*rootModel)
	if m.notice == "" {
		t.Fatal("expected a footer notice to be set on a Backend error")
	}
	view := m.View()
	if strings.TrimSpace(view) == "" {
		t.Fatal("expected View() to still render after a Backend error")
	}
}

type errTest struct{ msg string }

func (e errTest) Error() string { return e.msg }
