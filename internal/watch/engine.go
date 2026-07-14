package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/gitops"
	"github.com/prnsh/knight/internal/poller"
	"github.com/prnsh/knight/internal/prompts"
	"github.com/prnsh/knight/internal/store"
)

// Deps is the fully-wired dependency set the Engine consumes. Every field is
// required except Clock (defaults to time.Now).
type Deps struct {
	Cfg     *config.Config
	Env     config.Env
	Paths   config.Paths
	RepoInf config.RepoInfo // detected repo (owner/name + local dir)
	Store   *store.Store
	GH      *gh.Client
	Source  core.EventSource
	Harness core.Harness
	Prompts *prompts.Store
	Prov    *gitops.Provisioner
	Fin     *gitops.Finalizer
	Logger  *slog.Logger
	Clock   func() time.Time // optional
}

// Notification mirrors a single job_events append onto the Engine's
// broadcast channel (buffered 256, drop-oldest on overflow).
type Notification struct {
	JobID   string
	Stage   string
	Message string
	Time    time.Time
}

// Status is a point-in-time snapshot of the Engine, consumed by the TUI and
// `knight watch --headless`.
type Status struct {
	Repo          string
	Paused        bool
	LastPollAt    time.Time
	Pending       int
	Running       int
	RateRemaining int
	RateResetAt   time.Time
	HarnessName   string
}

const (
	notifyBuffer   = 256
	dispatchPeriod = 2 * time.Second
	sweepPeriod    = 30 * time.Minute
	sweepMaxAge    = 4 * time.Hour
	seenTTL        = 7 * 24 * time.Hour
	defaultRetry   = 90 * time.Second
	planReRunWait  = 2 * time.Second
	stopTimeout    = 15 * time.Second
	bookkeepTTL    = 30 * time.Second

	// planTruncate caps the plan text stored as a job's FinalMessage.
	planTruncate = 10000
)

// runningJob tracks a live job so CancelJob can distinguish a user-requested
// cancel (→ cancelled, silent) from an engine-stop/timeout.
type runningJob struct {
	cancel          context.CancelFunc
	cancelRequested bool
}

// Engine wires the whole Knight pipeline in-process: poll loop → queue →
// worker(s) → job pipeline (prepare → harness → finalize) → notifications.
type Engine struct {
	deps  Deps
	clock func() time.Time

	notify   chan Notification
	notifyMu sync.Mutex

	logMu sync.Mutex // serializes per-job jsonl writes

	nudge chan struct{}

	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu            sync.Mutex
	started       bool
	paused        bool
	lastPollAt    time.Time
	rateRemaining int
	rateResetAt   time.Time
	running       map[string]*runningJob
	timers        []*time.Timer // scheduled retry timers, stopped on Stop

	// Test seams (unexported; never part of the frozen API).
	retryDelay  time.Duration
	reRunWait   time.Duration
	jobTimeout  time.Duration // 0 => derive from Cfg.JobTimeoutMinutes
	afterFunc   func(time.Duration, func()) *time.Timer
	skipInitial bool // skip the eager first poll (tests drive Trigger/poll directly)
}

// New constructs an Engine from its dependencies.
func New(d Deps) *Engine {
	clock := d.Clock
	if clock == nil {
		clock = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Engine{
		deps:       d,
		clock:      clock,
		notify:     make(chan Notification, notifyBuffer),
		nudge:      make(chan struct{}, 1),
		running:    make(map[string]*runningJob),
		retryDelay: defaultRetry,
		reRunWait:  planReRunWait,
		afterFunc:  time.AfterFunc,
	}
}

func (e *Engine) now() time.Time { return e.clock() }

// Notifications returns the broadcast channel. It is never closed; every
// job_events append is mirrored here, dropping the oldest buffered item on
// overflow so a slow/absent consumer never blocks the pipeline.
func (e *Engine) Notifications() <-chan Notification { return e.notify }

// Start spins up the poll loop, dispatcher workers, and periodic sweeper. It
// is non-blocking: goroutines run until Stop cancels the root context.
func (e *Engine) Start(ctx context.Context) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return fmt.Errorf("watch engine already started")
	}
	e.started = true
	e.rootCtx, e.rootCancel = context.WithCancel(context.Background())
	rootCtx := e.rootCtx
	e.mu.Unlock()

	// 1. Ensure on-disk layout and prompt templates exist.
	if err := e.deps.Paths.EnsureDirs(); err != nil {
		return fmt.Errorf("starting watch engine: %w", err)
	}
	if err := e.deps.Prompts.Ensure(); err != nil {
		return fmt.Errorf("starting watch engine: %w", err)
	}

	// 2. Recovery + startup sweep, scoped to this repo.
	if err := e.recover(ctx); err != nil {
		e.deps.Logger.Warn("watch recovery failed", slog.String("error", err.Error()))
	}
	active, err := e.activeSlugs(ctx)
	if err != nil {
		e.deps.Logger.Warn("computing active worktrees failed", slog.String("error", err.Error()))
	}
	if _, err := e.deps.Prov.SweepStale(ctx, sweepMaxAge, active); err != nil {
		e.deps.Logger.Warn("startup sweep failed", slog.String("error", err.Error()))
	}

	// 3. Goroutines.
	e.wg.Add(1)
	go e.pollLoop(rootCtx)

	workers := e.deps.Cfg.Concurrency
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		e.wg.Add(1)
		go e.worker(rootCtx)
	}

	e.wg.Add(1)
	go e.sweepLoop(rootCtx)

	return nil
}

// Stop halts the poll loop and dispatcher, cancels every running job's
// context, and waits up to 15 s for the goroutines to drain.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	if !e.started {
		e.mu.Unlock()
		return nil
	}
	cancel := e.rootCancel
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	// Stop any pending retry timers so Stop doesn't block on a 90 s retry.
	e.mu.Lock()
	for _, t := range e.timers {
		t.Stop()
	}
	e.timers = nil
	e.mu.Unlock()

	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()

	timer := time.NewTimer(stopTimeout)
	defer timer.Stop()

	select {
	case <-done:
	case <-timer.C:
		return fmt.Errorf("watch engine did not stop within %s", stopTimeout)
	case <-ctx.Done():
		return ctx.Err()
	}

	e.mu.Lock()
	e.started = false
	e.mu.Unlock()
	return nil
}

// Pause suspends polling and dispatch of new jobs; jobs already running
// continue to completion.
func (e *Engine) Pause() {
	e.mu.Lock()
	e.paused = true
	e.mu.Unlock()
}

// Resume clears the paused state.
func (e *Engine) Resume() {
	e.mu.Lock()
	e.paused = false
	e.mu.Unlock()
	e.nudgeDispatcher()
}

func (e *Engine) isPaused() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.paused
}

// Status returns a snapshot of the Engine.
func (e *Engine) Status() Status {
	e.mu.Lock()
	paused := e.paused
	lastPoll := e.lastPollAt
	rateRem := e.rateRemaining
	rateReset := e.rateResetAt
	e.mu.Unlock()

	pending, running, err := e.deps.Store.CountJobs(e.ctxForBookkeeping())
	if err != nil {
		e.deps.Logger.Warn("counting jobs for status failed", slog.String("error", err.Error()))
	}

	return Status{
		Repo:          e.deps.RepoInf.Repo,
		Paused:        paused,
		LastPollAt:    lastPoll,
		Pending:       pending,
		Running:       running,
		RateRemaining: rateRem,
		RateResetAt:   rateReset,
		HarnessName:   e.deps.Harness.Name(),
	}
}

// CancelJob cancels a running job's context (→ cancelled, silent) or
// transitions a pending job straight to cancelled.
func (e *Engine) CancelJob(id string) error {
	e.mu.Lock()
	rj := e.running[id]
	if rj != nil {
		rj.cancelRequested = true
		e.mu.Unlock()
		rj.cancel()
		return nil
	}
	e.mu.Unlock()

	if err := e.deps.Store.CancelPendingJob(e.ctxForBookkeeping(), id); err != nil {
		return fmt.Errorf("cancelling job %s: %w", id, err)
	}
	e.mirror(id, "status:"+string(core.StatusCancelled), "")
	return nil
}

// RetryJob resets a failed job to pending and nudges the dispatcher.
func (e *Engine) RetryJob(id string) error {
	if _, err := e.deps.Store.RetryFailedJob(e.ctxForBookkeeping(), id); err != nil {
		return fmt.Errorf("retrying job %s: %w", id, err)
	}
	e.mirror(id, "status:"+string(core.StatusPending), "")
	e.nudgeDispatcher()
	return nil
}

// Trigger enqueues a manual job for issueNumber (0 = no issue) with the
// given instructions and nudges the dispatcher.
func (e *Engine) Trigger(ctx context.Context, issueNumber int, instructions string) (core.Job, error) {
	if strings.TrimSpace(instructions) == "" {
		return core.Job{}, fmt.Errorf("instructions are required to trigger a job")
	}

	owner, name := splitRepo(e.deps.RepoInf.Repo)
	job := core.Job{
		ID:           uuid.NewString(),
		TraceID:      uuid.NewString(),
		Repo:         e.deps.RepoInf.Repo,
		IssueNumber:  issueNumber,
		IssueID:      fmt.Sprintf("%s#%d", e.deps.RepoInf.Repo, issueNumber),
		Kind:         core.EventManual,
		EventKey:     "",
		Instructions: instructions,
		Author:       "manual",
		Mode:         core.ModeUnresolved,
		Status:       core.StatusPending,
		MaxAttempts:  e.deps.Cfg.MaxAttempts,
	}

	if issueNumber > 0 {
		issue, err := e.deps.GH.GetIssue(ctx, owner, name, issueNumber)
		if err != nil {
			e.deps.Logger.Warn("fetching issue for manual trigger failed",
				slog.Int("issue_number", issueNumber), slog.String("error", err.Error()))
		} else {
			job.IssueContext = poller.BuildIssueContext(issue.Title, issue.Body)
		}
	}

	if err := e.deps.Store.CreateJob(ctx, job); err != nil {
		return core.Job{}, fmt.Errorf("triggering job: %w", err)
	}
	e.mirror(job.ID, core.StageQueued, "")
	e.nudgeDispatcher()
	return job, nil
}

// ---- lifecycle goroutines ----

func (e *Engine) pollLoop(ctx context.Context) {
	defer e.wg.Done()

	interval := time.Duration(e.deps.Cfg.PollIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = 30 * time.Second
	}

	if !e.skipInitial && !e.isPaused() {
		e.pollOnce(ctx)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if e.isPaused() {
				continue
			}
			e.pollOnce(ctx)
		}
	}
}

// pollOnce runs one poll cycle: fetch events, enqueue jobs, react.
func (e *Engine) pollOnce(ctx context.Context) {
	events, err := e.deps.Source.Poll(ctx)

	e.mu.Lock()
	e.lastPollAt = e.now()
	e.mu.Unlock()

	if err != nil {
		e.deps.Logger.Warn("poll failed", slog.String("repo", e.deps.RepoInf.Repo), slog.String("error", err.Error()))
		return
	}

	if rem, reset, rlErr := e.deps.GH.RateLimit(ctx); rlErr == nil {
		e.mu.Lock()
		e.rateRemaining = rem
		e.rateResetAt = reset
		e.mu.Unlock()
	}

	for _, ev := range events {
		e.enqueueEvent(ctx, ev)
	}
	if len(events) > 0 {
		e.nudgeDispatcher()
	}
}

func (e *Engine) enqueueEvent(ctx context.Context, ev core.Event) {
	job := poller.EventToJob(ev, e.deps.Cfg.TriggerKeyword, e.deps.Cfg.MaxAttempts)
	if err := e.deps.Store.CreateJob(ctx, job); err != nil {
		e.deps.Logger.Warn("creating job from event failed",
			slog.String("event_key", ev.Key), slog.String("error", err.Error()))
		return
	}
	e.mirror(job.ID, core.StageQueued, "")
	e.react(ctx, ev)
}

// react applies the trigger acknowledgement reaction (failures are logged,
// never fatal): issue comments get 👀 on the comment, issue open/edit get 👀
// on the issue, PR review comments get nothing.
func (e *Engine) react(ctx context.Context, ev core.Event) {
	owner, name := splitRepo(ev.Repo)
	switch ev.Kind {
	case core.EventIssueComment:
		if err := e.deps.GH.ReactToComment(ctx, owner, name, ev.CommentID, "eyes"); err != nil {
			e.deps.Logger.Warn("reacting to comment failed", slog.String("error", err.Error()))
		}
	case core.EventIssueOpened, core.EventIssueEdited:
		if err := e.deps.GH.ReactToIssue(ctx, owner, name, ev.IssueNumber, "eyes"); err != nil {
			e.deps.Logger.Warn("reacting to issue failed", slog.String("error", err.Error()))
		}
	case core.EventPRReviewComment:
		// No reaction on PR review comments.
	}
}

func (e *Engine) worker(ctx context.Context) {
	defer e.wg.Done()

	ticker := time.NewTicker(dispatchPeriod)
	defer ticker.Stop()
	for {
		// Drain every job we can claim before parking.
		for {
			if ctx.Err() != nil {
				return
			}
			if e.isPaused() {
				break
			}
			job, ok, err := e.deps.Store.ClaimNextJobForRepo(ctx, e.deps.RepoInf.Repo)
			if err != nil {
				if ctx.Err() == nil {
					e.deps.Logger.Warn("claiming job failed", slog.String("error", err.Error()))
				}
				break
			}
			if !ok {
				break
			}
			e.mirror(job.ID, "status:"+string(core.StatusRunning), "")
			e.runJob(ctx, job)
		}

		select {
		case <-ctx.Done():
			return
		case <-e.nudge:
		case <-ticker.C:
		}
	}
}

func (e *Engine) sweepLoop(ctx context.Context) {
	defer e.wg.Done()

	ticker := time.NewTicker(sweepPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			active, err := e.activeSlugs(ctx)
			if err != nil {
				e.deps.Logger.Warn("computing active worktrees failed", slog.String("error", err.Error()))
			}
			if _, err := e.deps.Prov.SweepStale(ctx, sweepMaxAge, active); err != nil {
				e.deps.Logger.Warn("periodic sweep failed", slog.String("error", err.Error()))
			}
			if _, err := e.deps.Store.PruneSeenEvents(ctx, seenTTL); err != nil {
				e.deps.Logger.Warn("pruning seen events failed", slog.String("error", err.Error()))
			}
		}
	}
}

// recover fails jobs left running for this repo (interrupted by a previous
// watch process) and requeues those with attempts remaining.
func (e *Engine) recover(ctx context.Context) error {
	const reason = "watch restart interrupted this job"

	jobs, err := e.deps.Store.ListJobs(ctx, store.JobFilter{Status: core.StatusRunning, Repo: e.deps.RepoInf.Repo, Limit: 1000})
	if err != nil {
		return fmt.Errorf("recovering interrupted jobs: %w", err)
	}
	for _, j := range jobs {
		msg := reason
		if err := e.deps.Store.TransitionJob(ctx, j.ID, core.StatusRunning, core.StatusFailed, store.JobUpdate{LastError: &msg}); err != nil {
			e.deps.Logger.Warn("recovering job failed", slog.String("job_id", j.ID), slog.String("error", err.Error()))
			continue
		}
		e.mirror(j.ID, "status:"+string(core.StatusFailed), reason)
		if j.Attempts < j.MaxAttempts {
			if _, err := e.deps.Store.RetryFailedJob(ctx, j.ID); err != nil {
				e.deps.Logger.Warn("requeueing recovered job failed", slog.String("job_id", j.ID), slog.String("error", err.Error()))
				continue
			}
			e.mirror(j.ID, "status:"+string(core.StatusPending), "")
		}
	}
	return nil
}

// activeSlugs returns the set of issue slugs with a non-terminal job, so the
// sweeper never reaps a worktree that is about to be (or is being) used.
func (e *Engine) activeSlugs(ctx context.Context) (map[string]bool, error) {
	active := make(map[string]bool)
	for _, status := range []core.JobStatus{core.StatusPending, core.StatusRunning} {
		jobs, err := e.deps.Store.ListJobs(ctx, store.JobFilter{Status: status, Repo: e.deps.RepoInf.Repo, Limit: 1000})
		if err != nil {
			return active, err
		}
		for _, j := range jobs {
			active[store.Slug(j.IssueID)] = true
		}
	}
	return active, nil
}

// ---- notifications / logging ----

// stage records a pipeline progress step: it appends a job_events row, writes
// the per-job jsonl line, and mirrors a Notification.
func (e *Engine) stage(ctx context.Context, jobID, stage, message string) {
	if err := e.deps.Store.AppendJobEvent(ctx, jobID, stage, message); err != nil {
		e.deps.Logger.Warn("appending job event failed", slog.String("job_id", jobID), slog.String("error", err.Error()))
	}
	e.writeJobLog(jobID, stage, message)
	e.emit(Notification{JobID: jobID, Stage: stage, Message: message, Time: e.now()})
}

// mirror reflects a store-side status transition (which already wrote its own
// job_events row) onto the jsonl log and the Notifications channel.
func (e *Engine) mirror(jobID, stage, message string) {
	e.writeJobLog(jobID, stage, message)
	e.emit(Notification{JobID: jobID, Stage: stage, Message: message, Time: e.now()})
}

// emit sends n, dropping the oldest buffered notification on overflow. It
// never blocks: the pipeline must not stall on an absent consumer.
func (e *Engine) emit(n Notification) {
	e.notifyMu.Lock()
	defer e.notifyMu.Unlock()

	select {
	case e.notify <- n:
		return
	default:
	}
	// Full: drop the oldest, then send (a concurrent reader only helps).
	select {
	case <-e.notify:
	default:
	}
	select {
	case e.notify <- n:
	default:
	}
}

// jobLogLine is one line of a per-job jsonl log (logs/jobs/<id>.jsonl).
type jobLogLine struct {
	TS      string `json:"ts"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

func (e *Engine) writeJobLog(jobID, stage, message string) {
	line, err := json.Marshal(jobLogLine{TS: e.now().UTC().Format(time.RFC3339), Stage: stage, Message: message})
	if err != nil {
		return
	}

	e.logMu.Lock()
	defer e.logMu.Unlock()

	dir := e.deps.Paths.JobLogsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		e.deps.Logger.Warn("creating job log dir failed", slog.String("error", err.Error()))
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, jobID+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		e.deps.Logger.Warn("opening job log failed", slog.String("job_id", jobID), slog.String("error", err.Error()))
		return
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		e.deps.Logger.Warn("writing job log failed", slog.String("job_id", jobID), slog.String("error", err.Error()))
	}
}

func (e *Engine) nudgeDispatcher() {
	select {
	case e.nudge <- struct{}{}:
	default:
	}
}

// ctxForBookkeeping returns a context for out-of-band store/gh calls (cancel,
// retry, status): the root context while running, else Background.
func (e *Engine) ctxForBookkeeping() context.Context {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rootCtx != nil {
		return e.rootCtx
	}
	return context.Background()
}

func (e *Engine) registerRunning(id string, cancel context.CancelFunc) {
	e.mu.Lock()
	e.running[id] = &runningJob{cancel: cancel}
	e.mu.Unlock()
}

func (e *Engine) unregisterRunning(id string) {
	e.mu.Lock()
	delete(e.running, id)
	e.mu.Unlock()
}

func (e *Engine) cancelRequested(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	rj := e.running[id]
	return rj != nil && rj.cancelRequested
}

// splitRepo splits "owner/name".
func splitRepo(repo string) (owner, name string) {
	owner, name, _ = strings.Cut(repo, "/")
	return owner, name
}
