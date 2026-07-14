package tui

import (
	"context"
	"sync"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
	"github.com/prnsh/knight/internal/watch"
)

// fakeBackend is a hand-written Backend fake that records every call so
// tests can assert on side effects driven purely through Update, without a
// real Engine/Store/TTY.
type fakeBackend struct {
	mu sync.Mutex

	status  watch.Status
	notifCh chan watch.Notification

	jobs    []core.Job
	jobsErr error

	events    []store.JobEvent
	eventsErr error

	logPath string

	triggerJob core.Job
	triggerErr error
	cancelErr  error
	retryErr   error

	jobsCalls    []string // status filter passed
	cancelCalls  []string
	retryCalls   []string
	triggerCalls []triggerCall
	pauseCalls   int
	resumeCalls  int
}

type triggerCall struct {
	issueNumber  int
	instructions string
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{notifCh: make(chan watch.Notification, 16)}
}

func (f *fakeBackend) Status() watch.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeBackend) Notifications() <-chan watch.Notification { return f.notifCh }

func (f *fakeBackend) Jobs(_ context.Context, status string, _ int) ([]core.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobsCalls = append(f.jobsCalls, status)
	return f.jobs, f.jobsErr
}

func (f *fakeBackend) JobEvents(_ context.Context, _ string) ([]store.JobEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events, f.eventsErr
}

func (f *fakeBackend) JobLogPath(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logPath != "" {
		return f.logPath
	}
	return "/nonexistent/" + id + ".jsonl"
}

func (f *fakeBackend) Trigger(_ context.Context, issueNumber int, instructions string) (core.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggerCalls = append(f.triggerCalls, triggerCall{issueNumber: issueNumber, instructions: instructions})
	return f.triggerJob, f.triggerErr
}

func (f *fakeBackend) Cancel(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls = append(f.cancelCalls, id)
	return f.cancelErr
}

func (f *fakeBackend) Retry(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryCalls = append(f.retryCalls, id)
	return f.retryErr
}

func (f *fakeBackend) Pause() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseCalls++
}

func (f *fakeBackend) Resume() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeCalls++
}

func (f *fakeBackend) counts() (cancel, retry, pause, resume, trigger int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cancelCalls), len(f.retryCalls), f.pauseCalls, f.resumeCalls, len(f.triggerCalls)
}
