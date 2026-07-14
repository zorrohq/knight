package tui

import (
	"context"
	"path/filepath"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
	"github.com/prnsh/knight/internal/watch"
)

// Backend is the surface the TUI consumes. *watch.Engine + a thin store
// reader satisfy it via engineBackend, constructed by NewBackend; tests
// inject a hand-written fake instead.
type Backend interface {
	Status() watch.Status
	Notifications() <-chan watch.Notification
	Jobs(ctx context.Context, status string, limit int) ([]core.Job, error) // store-backed
	JobEvents(ctx context.Context, id string) ([]store.JobEvent, error)
	JobLogPath(id string) string
	Trigger(ctx context.Context, issueNumber int, instructions string) (core.Job, error)
	Cancel(id string) error
	Retry(id string) error
	Pause()
	Resume()
}

// engineBackend adapts a *watch.Engine and *store.Store to Backend.
type engineBackend struct {
	engine *watch.Engine
	store  *store.Store
	paths  config.Paths
	repo   string
}

// NewBackend constructs the Backend the TUI runs against: reads go straight
// to the store (per spec 01's "Read paths … go straight to store.Open"),
// writes/control go through the Engine.
func NewBackend(e *watch.Engine, st *store.Store, paths config.Paths) Backend {
	return &engineBackend{
		engine: e,
		store:  st,
		paths:  paths,
		repo:   e.Status().Repo,
	}
}

func (b *engineBackend) Status() watch.Status { return b.engine.Status() }

func (b *engineBackend) Notifications() <-chan watch.Notification { return b.engine.Notifications() }

func (b *engineBackend) Jobs(ctx context.Context, status string, limit int) ([]core.Job, error) {
	return b.store.ListJobs(ctx, store.JobFilter{
		Status: core.JobStatus(status),
		Repo:   b.repo,
		Limit:  limit,
	})
}

func (b *engineBackend) JobEvents(ctx context.Context, id string) ([]store.JobEvent, error) {
	return b.store.ListJobEvents(ctx, id)
}

// JobLogPath is <data>/logs/jobs/<id>.jsonl (see config.Paths.JobLogsDir).
func (b *engineBackend) JobLogPath(id string) string {
	return filepath.Join(b.paths.JobLogsDir(), id+".jsonl")
}

func (b *engineBackend) Trigger(ctx context.Context, issueNumber int, instructions string) (core.Job, error) {
	return b.engine.Trigger(ctx, issueNumber, instructions)
}

func (b *engineBackend) Cancel(id string) error { return b.engine.CancelJob(id) }
func (b *engineBackend) Retry(id string) error  { return b.engine.RetryJob(id) }
func (b *engineBackend) Pause()                 { b.engine.Pause() }
func (b *engineBackend) Resume()                { b.engine.Resume() }
