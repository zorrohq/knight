package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/prnsh/knight/internal/core"
)

const jobColumns = `id, trace_id, repo, issue_number, issue_id, kind, event_key,
	instructions, issue_context, comment_id, author, mode, plan_context,
	status, attempts, max_attempts, last_error, branch, base_branch,
	pr_url, commit_sha, iterations, final_message,
	created_at, started_at, finished_at, updated_at`

// rowScanner matches both *sql.Row and *sql.Rows' Scan method so scanJob can
// be shared between single-row and multi-row callers.
type rowScanner func(dest ...any) error

func scanJob(scan rowScanner) (core.Job, error) {
	var j core.Job
	var kind, mode, status string
	var createdAt, startedAt, finishedAt, updatedAt int64

	err := scan(
		&j.ID, &j.TraceID, &j.Repo, &j.IssueNumber, &j.IssueID, &kind, &j.EventKey,
		&j.Instructions, &j.IssueContext, &j.CommentID, &j.Author, &mode, &j.PlanContext,
		&status, &j.Attempts, &j.MaxAttempts, &j.LastError, &j.Branch, &j.BaseBranch,
		&j.PRURL, &j.CommitSHA, &j.Iterations, &j.FinalMessage,
		&createdAt, &startedAt, &finishedAt, &updatedAt,
	)
	if err != nil {
		return core.Job{}, err
	}

	j.Kind = core.EventKind(kind)
	j.Mode = core.ExecutionMode(mode)
	j.Status = core.JobStatus(status)
	j.CreatedAt = unixToTime(createdAt)
	j.StartedAt = unixToTime(startedAt)
	j.FinishedAt = unixToTime(finishedAt)
	j.UpdatedAt = unixToTime(updatedAt)
	return j, nil
}

// CreateJob inserts job, forcing Status to core.StatusPending regardless of
// the caller-supplied value, and appends a "queued" job_events row. A
// missing ID is filled with a fresh UUID and CreatedAt/UpdatedAt default to
// now.
func (s *Store) CreateJob(ctx context.Context, job core.Job) error {
	now := time.Now()
	if job.ID == "" {
		job.ID = uuid.NewString()
	}
	job.Status = core.StatusPending
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	job.UpdatedAt = now

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("creating job %s: begin tx: %w", job.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO jobs (
			id, trace_id, repo, issue_number, issue_id, kind, event_key,
			instructions, issue_context, comment_id, author, mode, plan_context,
			status, attempts, max_attempts, last_error, branch, base_branch,
			pr_url, commit_sha, iterations, final_message,
			created_at, started_at, finished_at, updated_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		job.ID, job.TraceID, job.Repo, job.IssueNumber, job.IssueID, string(job.Kind), job.EventKey,
		job.Instructions, job.IssueContext, job.CommentID, job.Author, string(job.Mode), job.PlanContext,
		string(job.Status), job.Attempts, job.MaxAttempts, job.LastError, job.Branch, job.BaseBranch,
		job.PRURL, job.CommitSHA, job.Iterations, job.FinalMessage,
		timeToUnix(job.CreatedAt), timeToUnix(job.StartedAt), timeToUnix(job.FinishedAt), timeToUnix(job.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("creating job %s: %w", job.ID, err)
	}

	if err := appendJobEventTx(ctx, tx, job.ID, core.StageQueued, "", now); err != nil {
		return fmt.Errorf("creating job %s: %w", job.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("creating job %s: commit: %w", job.ID, err)
	}
	return nil
}

// GetJob returns the job with id, or ErrNotFound.
func (s *Store) GetJob(ctx context.Context, id string) (core.Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.Job{}, ErrNotFound
		}
		return core.Job{}, fmt.Errorf("getting job %s: %w", id, err)
	}
	return job, nil
}

// ListJobs returns jobs matching filter, newest first. filter.Limit <= 0
// defaults to 50.
func (s *Store) ListJobs(ctx context.Context, filter JobFilter) ([]core.Job, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	query := `SELECT ` + jobColumns + ` FROM jobs WHERE 1=1`
	var args []any
	if filter.Status != "" {
		query += ` AND status = ?`
		args = append(args, string(filter.Status))
	}
	if filter.Repo != "" {
		query += ` AND repo = ?`
		args = append(args, filter.Repo)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]core.Job, 0, limit)
	for rows.Next() {
		job, err := scanJob(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("listing jobs: %w", err)
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing jobs: %w", err)
	}
	return jobs, nil
}

// ClaimNextJob atomically picks the oldest pending job whose repo has no job
// currently running (per-repo serialization, so gitops worktree/lock usage
// never overlaps for the same repo), transitions it to running, and bumps
// its attempt count. ok is false when nothing is eligible to claim.
//
// The transaction begins with BEGIN IMMEDIATE (see Open's _txlock=immediate
// DSN param), which takes SQLite's write lock up front; combined with
// busy_timeout, concurrent callers serialize instead of racing on the
// pick-then-update, so two callers can never claim the same job.
func (s *Store) ClaimNextJob(ctx context.Context) (core.Job, bool, error) {
	return s.claimNext(ctx, "")
}

// ClaimNextJobForRepo is ClaimNextJob restricted to a single repo: it only
// considers pending jobs whose repo equals repo. This lets a per-repo
// watcher claim exclusively its own repo's jobs (and never pick up a
// sibling repo's pending work) while the global-DB per-repo serialization
// guarantee is preserved. Same atomicity guarantees as ClaimNextJob.
func (s *Store) ClaimNextJobForRepo(ctx context.Context, repo string) (core.Job, bool, error) {
	return s.claimNext(ctx, repo)
}

// claimNext implements ClaimNextJob / ClaimNextJobForRepo. When repo is "",
// jobs from any repo are eligible; otherwise only jobs whose repo matches.
func (s *Store) claimNext(ctx context.Context, repo string) (core.Job, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	query := `
		SELECT ` + jobColumns + ` FROM jobs
		WHERE status = 'pending'
		  AND repo NOT IN (SELECT repo FROM jobs WHERE status = 'running')`
	var args []any
	if repo != "" {
		query += ` AND repo = ?`
		args = append(args, repo)
	}
	query += `
		ORDER BY created_at ASC, id ASC
		LIMIT 1`

	row := tx.QueryRowContext(ctx, query, args...)
	job, err := scanJob(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.Job{}, false, nil
		}
		return core.Job{}, false, fmt.Errorf("claiming job: %w", err)
	}

	now := time.Now()
	res, err := tx.ExecContext(ctx, `
		UPDATE jobs SET status = 'running', attempts = attempts + 1,
			started_at = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'`,
		now.Unix(), now.Unix(), job.ID)
	if err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job %s: %w", job.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job %s: %w", job.ID, err)
	}
	if n == 0 {
		// Guarded by BEGIN IMMEDIATE above; should be unreachable.
		return core.Job{}, false, fmt.Errorf("claiming job %s: %w", job.ID, ErrStaleState)
	}

	if err := appendJobEventTx(ctx, tx, job.ID, "status:"+string(core.StatusRunning), "", now); err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job %s: %w", job.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job %s: commit: %w", job.ID, err)
	}

	claimed, err := s.GetJob(ctx, job.ID)
	if err != nil {
		return core.Job{}, false, fmt.Errorf("claiming job %s: reloading: %w", job.ID, err)
	}
	return claimed, true, nil
}

// TransitionJob moves job id from `from` to `to`, validating the move
// against core.CanTransition, applying update's optional field sets, and
// appending a job_events row (stage = "status:"+to, message = *update.LastError
// when transitioning to failed). The update itself is an optimistic
// UPDATE ... WHERE id=? AND status=from; if another writer already changed
// the status, zero rows match and ErrStaleState is returned.
func (s *Store) TransitionJob(ctx context.Context, id string, from, to core.JobStatus, update JobUpdate) error {
	if !core.CanTransition(from, to) {
		return fmt.Errorf("transitioning job %s from %s to %s: %w", id, from, to, ErrInvalidTransition)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("transitioning job %s: begin tx: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now()
	setClauses := []string{"status = ?", "updated_at = ?"}
	args := []any{string(to), now.Unix()}

	if update.LastError != nil {
		setClauses = append(setClauses, "last_error = ?")
		args = append(args, *update.LastError)
	}
	if update.PRURL != nil {
		setClauses = append(setClauses, "pr_url = ?")
		args = append(args, *update.PRURL)
	}
	if update.CommitSHA != nil {
		setClauses = append(setClauses, "commit_sha = ?")
		args = append(args, *update.CommitSHA)
	}
	if update.Iterations != nil {
		setClauses = append(setClauses, "iterations = ?")
		args = append(args, *update.Iterations)
	}
	if update.FinalMessage != nil {
		setClauses = append(setClauses, "final_message = ?")
		args = append(args, *update.FinalMessage)
	}
	if update.Branch != nil {
		setClauses = append(setClauses, "branch = ?")
		args = append(args, *update.Branch)
	}
	if update.BaseBranch != nil {
		setClauses = append(setClauses, "base_branch = ?")
		args = append(args, *update.BaseBranch)
	}
	if update.Mode != nil {
		setClauses = append(setClauses, "mode = ?")
		args = append(args, string(*update.Mode))
	}
	if update.PlanContext != nil {
		setClauses = append(setClauses, "plan_context = ?")
		args = append(args, *update.PlanContext)
	}

	if to == core.StatusCompleted || to == core.StatusFailed || to == core.StatusCancelled {
		setClauses = append(setClauses, "finished_at = ?")
		args = append(args, now.Unix())
	}

	query := "UPDATE jobs SET " + strings.Join(setClauses, ", ") + " WHERE id = ? AND status = ?"
	args = append(args, id, string(from))

	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("transitioning job %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("transitioning job %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("transitioning job %s from %s to %s: %w", id, from, to, ErrStaleState)
	}

	message := ""
	if to == core.StatusFailed && update.LastError != nil {
		message = *update.LastError
	}
	if err := appendJobEventTx(ctx, tx, id, "status:"+string(to), message, now); err != nil {
		return fmt.Errorf("transitioning job %s: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("transitioning job %s: commit: %w", id, err)
	}
	return nil
}

// RecoverStuckJobs is the startup sweep: every job left in status=running
// (because the daemon crashed/restarted mid-run) is force-failed with a
// fixed reason, bypassing the normal from-check since there is no live
// writer left to race with. Returns the number of jobs recovered.
func (s *Store) RecoverStuckJobs(ctx context.Context) (int, error) {
	const reason = "daemon restart interrupted this job"

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("recovering stuck jobs: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT id FROM jobs WHERE status = 'running'`)
	if err != nil {
		return 0, fmt.Errorf("recovering stuck jobs: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("recovering stuck jobs: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("recovering stuck jobs: %w", err)
	}
	rows.Close()

	if len(ids) == 0 {
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("recovering stuck jobs: commit: %w", err)
		}
		return 0, nil
	}

	now := time.Now()
	res, err := tx.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', last_error = ?, finished_at = ?, updated_at = ?
		WHERE status = 'running'`,
		reason, now.Unix(), now.Unix())
	if err != nil {
		return 0, fmt.Errorf("recovering stuck jobs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("recovering stuck jobs: %w", err)
	}

	for _, id := range ids {
		if err := appendJobEventTx(ctx, tx, id, "status:"+string(core.StatusFailed), reason, now); err != nil {
			return 0, fmt.Errorf("recovering stuck jobs: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("recovering stuck jobs: commit: %w", err)
	}
	return int(n), nil
}

// CancelPendingJob transitions a pending job straight to cancelled.
func (s *Store) CancelPendingJob(ctx context.Context, id string) error {
	if err := s.TransitionJob(ctx, id, core.StatusPending, core.StatusCancelled, JobUpdate{}); err != nil {
		return fmt.Errorf("cancelling job %s: %w", id, err)
	}
	return nil
}

// RetryFailedJob resets a failed job to pending. If the job had already
// exhausted its attempts (attempts >= max_attempts), max_attempts is bumped
// to attempts+1 so the retry can actually run; attempts itself is preserved
// (ClaimNextJob will increment it again on the next claim).
func (s *Store) RetryFailedJob(ctx context.Context, id string) (core.Job, error) {
	job, err := s.GetJob(ctx, id)
	if err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: %w", id, err)
	}
	if job.Status != core.StatusFailed {
		return core.Job{}, fmt.Errorf("retrying job %s: status is %s, not %s: %w", id, job.Status, core.StatusFailed, ErrInvalidTransition)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: begin tx: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	maxAttempts := job.MaxAttempts
	if job.Attempts >= job.MaxAttempts {
		maxAttempts = job.Attempts + 1
	}

	now := time.Now()
	res, err := tx.ExecContext(ctx, `
		UPDATE jobs SET status = 'pending', max_attempts = ?, updated_at = ?
		WHERE id = ? AND status = 'failed'`,
		maxAttempts, now.Unix(), id)
	if err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: %w", id, err)
	}
	if n == 0 {
		return core.Job{}, fmt.Errorf("retrying job %s: %w", id, ErrStaleState)
	}

	if err := appendJobEventTx(ctx, tx, id, "status:"+string(core.StatusPending), "", now); err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: commit: %w", id, err)
	}

	retried, err := s.GetJob(ctx, id)
	if err != nil {
		return core.Job{}, fmt.Errorf("retrying job %s: reloading: %w", id, err)
	}
	return retried, nil
}

// appendJobEventTx inserts a job_events row inside an existing transaction.
func appendJobEventTx(ctx context.Context, tx *sql.Tx, jobID, stage, message string, ts time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO job_events (job_id, ts, stage, message) VALUES (?,?,?,?)`,
		jobID, ts.Unix(), stage, message)
	if err != nil {
		return fmt.Errorf("appending job event for %s: %w", jobID, err)
	}
	return nil
}

// AppendJobEvent appends a single job_events row outside of any other
// transaction (used for progress reporting during a run, not state
// transitions).
func (s *Store) AppendJobEvent(ctx context.Context, jobID, stage, message string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO job_events (job_id, ts, stage, message) VALUES (?,?,?,?)`,
		jobID, time.Now().Unix(), stage, message)
	if err != nil {
		return fmt.Errorf("appending job event for %s: %w", jobID, err)
	}
	return nil
}

// ListJobEvents returns jobID's audit trail in chronological order.
func (s *Store) ListJobEvents(ctx context.Context, jobID string) ([]JobEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, stage, message FROM job_events WHERE job_id = ? ORDER BY id ASC`, jobID)
	if err != nil {
		return nil, fmt.Errorf("listing job events for %s: %w", jobID, err)
	}
	defer rows.Close()

	var events []JobEvent
	for rows.Next() {
		var ts int64
		var e JobEvent
		if err := rows.Scan(&ts, &e.Stage, &e.Message); err != nil {
			return nil, fmt.Errorf("listing job events for %s: %w", jobID, err)
		}
		e.TS = unixToTime(ts)
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing job events for %s: %w", jobID, err)
	}
	return events, nil
}

// CountJobs returns the number of pending and running jobs currently queued.
func (s *Store) CountJobs(ctx context.Context) (pending, running int, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END)
		FROM jobs`)
	var p, r sql.NullInt64
	if err := row.Scan(&p, &r); err != nil {
		return 0, 0, fmt.Errorf("counting jobs: %w", err)
	}
	return int(p.Int64), int(r.Int64), nil
}
