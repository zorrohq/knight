package watch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gitops"
	"github.com/prnsh/knight/internal/store"
)

const (
	timeoutComment = "I ran out of time working on this and had to stop. You can trigger me again and I'll pick up where I left off."
	errorComment   = "I hit an unexpected error while working on this. Check the logs for details, or trigger me again to retry."
)

// runJob executes one claimed job through the full pipeline under a job
// context bounded by the job timeout and registered for CancelJob.
func (e *Engine) runJob(parentCtx context.Context, job core.Job) {
	logger := e.deps.Logger.With(slog.String("trace_id", job.TraceID), slog.String("job_id", job.ID))

	jobCtx, cancel := context.WithTimeout(parentCtx, e.jobTimeoutDuration())
	defer cancel()
	e.registerRunning(job.ID, cancel)
	defer e.unregisterRunning(job.ID)

	if err := e.pipeline(jobCtx, logger, &job); err != nil {
		e.handleFailure(parentCtx, jobCtx, logger, job, err)
	}
}

func (e *Engine) jobTimeoutDuration() time.Duration {
	if e.jobTimeout > 0 {
		return e.jobTimeout
	}
	return time.Duration(e.deps.Cfg.JobTimeoutMinutes) * time.Minute
}

// pipeline runs prepare → harness → finalize for job, mutating *job with the
// resolved mode/branch as it goes. On success it performs the terminal
// completed transition itself and returns nil; on failure it returns the
// error for handleFailure to classify.
func (e *Engine) pipeline(ctx context.Context, logger *slog.Logger, job *core.Job) error {
	// 1. Mode resolution (v1 priority chain).
	mode, planContext, reuseBranch, err := e.resolveMode(ctx, *job)
	if err != nil {
		return fmt.Errorf("resolving mode: %w", err)
	}
	job.Mode = mode
	job.PlanContext = planContext

	// 2. Prepare worktree.
	e.stage(ctx, job.ID, core.StagePreparing, "preparing worktree")
	branchName := reuseBranch
	if branchName == "" {
		if b, gerr := e.deps.Store.GetBranch(ctx, job.Repo, job.IssueID); gerr == nil {
			branchName = b.AgentBranch
		} else if !errors.Is(gerr, store.ErrNotFound) {
			return fmt.Errorf("looking up existing branch: %w", gerr)
		}
	}
	wt, err := e.deps.Prov.Prepare(ctx, job.IssueID, e.deps.Cfg.BaseBranch, branchName)
	if err != nil {
		return fmt.Errorf("preparing worktree: %w", err)
	}
	job.Branch = wt.Branch
	job.BaseBranch = wt.BaseBranch
	// Finalize requires a prior UpsertBranch row; also lets a follow-up reuse
	// this branch.
	if err := e.deps.Store.UpsertBranch(ctx, store.Branch{
		Repository:  job.Repo,
		IssueID:     job.IssueID,
		BaseBranch:  wt.BaseBranch,
		AgentBranch: wt.Branch,
		Status:      "open",
	}); err != nil {
		return fmt.Errorf("recording branch: %w", err)
	}

	// 3. Plan session clearing + PLAN.md seeding. invariant #8 (docs/core.md):
	// plan mode never persists a session and clears any prior one first.
	if job.Mode == core.ModePlan {
		if err := e.deps.Store.DeleteSession(ctx, job.IssueID, e.deps.Paths.SessionsDir()); err != nil {
			return fmt.Errorf("clearing session for plan mode: %w", err)
		}
	}
	if job.PlanContext != "" {
		if err := os.WriteFile(filepath.Join(wt.WorktreePath, "PLAN.md"), []byte(job.PlanContext), 0o644); err != nil {
			return fmt.Errorf("seeding PLAN.md: %w", err)
		}
	}

	// 4. Session load, prompt build, harness config.
	_, sessData, serr := e.deps.Store.LoadSession(ctx, job.IssueID, e.deps.Paths.SessionsDir())
	sessionExists := serr == nil
	if serr != nil && !errors.Is(serr, store.ErrNotFound) {
		return fmt.Errorf("loading session: %w", serr)
	}
	continuation := sessionExists && job.Mode == core.ModeImplement

	prompt, followUp, err := assemblePrompt(e.deps.Prompts, promptInputs{
		WorktreePath: wt.WorktreePath,
		Branch:       wt.Branch,
		BaseBranch:   wt.BaseBranch,
		Repo:         job.Repo,
		AgentsMD:     agentsMDSection(wt.WorktreePath),
		Instructions: job.Instructions,
		IssueContext: job.IssueContext,
		PlanContext:  job.PlanContext,
		Mode:         job.Mode,
		Continuation: continuation,
		HarnessName:  e.deps.Harness.Name(),
	})
	if err != nil {
		// Render errors already carry the file name + 'knight prompts reset' hint.
		return fmt.Errorf("building prompt: %w", err)
	}

	hc := core.HarnessConfig{
		Model:                 e.deps.Cfg.Model,
		MaxSteps:              e.deps.Cfg.MaxSteps,
		CommandTimeoutSeconds: e.deps.Cfg.CommandTimeoutSeconds,
		ExtraArgs:             e.deps.Cfg.HarnessExtraArgs,
	}
	// pi authenticates with a provider API key; claude (and test harnesses)
	// use the user's own auth, so leave Provider/APIKey zero for them.
	if e.deps.Harness.Name() == "pi" {
		hc.Provider = e.deps.Cfg.Provider
		key, kerr := e.deps.Env.ProviderKey(e.deps.Cfg.Provider)
		if kerr != nil || e.deps.Cfg.Provider == "" || e.deps.Cfg.Model == "" || strings.TrimSpace(key) == "" {
			return fmt.Errorf("pi harness is not fully configured — set provider/model via 'knight config set' and the API key in ~/.knight/.env")
		}
		hc.APIKey = key
	}

	// 5. Run the harness.
	sessionPath := ""
	if sessionExists {
		// FROZEN (spec 40 §runJob step 5): materialize the stored session to a
		// temp copy and pass its path; persist RunResult.SessionData after.
		tmp := filepath.Join(e.deps.Paths.SessionsDir(), store.Slug(job.IssueID)+".run")
		if err := os.WriteFile(tmp, sessData, 0o600); err != nil {
			return fmt.Errorf("materializing session: %w", err)
		}
		sessionPath = tmp
		defer func() { _ = os.Remove(tmp) }()
	}

	req := core.RunRequest{
		Job:          *job,
		WorktreePath: wt.WorktreePath,
		SessionPath:  sessionPath,
		Prompt:       prompt,
		FollowUp:     followUp,
		Mode:         job.Mode,
		Config:       hc,
		Timeout:      e.harnessTimeout(ctx),
		OnEvent: func(ev core.AgentEvent) {
			e.stage(ctx, job.ID, "agent", agentEventMessage(ev))
		},
	}

	e.stage(ctx, job.ID, core.StageRunningAgent, "running "+e.deps.Harness.Name())
	result, err := e.deps.Harness.Run(ctx, req)
	if err != nil {
		return fmt.Errorf("running harness: %w", err)
	}

	if result.SessionData != nil {
		if err := e.deps.Store.SaveSession(ctx, job.IssueID, result.SessionFile, result.SessionData, e.deps.Paths.SessionsDir()); err != nil {
			logger.Warn("saving session failed", slog.String("error", err.Error()))
		}
	}

	// 6/7. Post-run.
	if job.Mode == core.ModePlan {
		return e.finishPlan(ctx, logger, job, wt, req, result)
	}
	return e.finishImplement(ctx, logger, job, wt, result)
}

// resolveMode implements the v1 mode priority chain (spec 40 §1). Keyword
// matching is a plain, case-sensitive strings.Contains.
func (e *Engine) resolveMode(ctx context.Context, job core.Job) (mode core.ExecutionMode, planContext, branch string, err error) {
	instr := job.Instructions

	// 1. CONFIRM with a pending plan → implement the approved plan.
	if strings.Contains(instr, "CONFIRM") {
		plan, perr := e.deps.Store.GetPendingPlan(ctx, job.Repo, job.IssueID)
		if perr == nil {
			return core.ModeImplement, plan.PlanText, plan.AgentBranch, nil
		}
		if !errors.Is(perr, store.ErrNotFound) {
			return "", "", "", perr
		}
	}

	// 2. Explicit NO-PLAN/NOPLAN → implement directly. (Checked before the
	// PLAN keyword because "NO-PLAN"/"NOPLAN" contain "PLAN".)
	if strings.Contains(instr, "NO-PLAN") || strings.Contains(instr, "NOPLAN") {
		return core.ModeImplement, "", "", nil
	}

	// 3. Sticky pending plan → refine the plan.
	plan, perr := e.deps.Store.GetPendingPlan(ctx, job.Repo, job.IssueID)
	if perr == nil {
		return core.ModePlan, plan.PlanText, plan.AgentBranch, nil
	}
	if !errors.Is(perr, store.ErrNotFound) {
		return "", "", "", perr
	}

	// 4. PLAN keyword or configured plan mode → plan.
	if strings.Contains(instr, "PLAN") || e.deps.Cfg.PlanMode {
		return core.ModePlan, "", "", nil
	}

	// 5. Default → implement.
	return core.ModeImplement, "", "", nil
}

// finishPlan handles the plan post-run: read PLAN.md (one re-run if missing),
// post the plan comment, record pending_confirmation, tear down the worktree,
// and complete the job.
func (e *Engine) finishPlan(ctx context.Context, logger *slog.Logger, job *core.Job, wt gitops.Worktree, req core.RunRequest, result core.RunResult) error {
	planPath := filepath.Join(wt.WorktreePath, "PLAN.md")
	plan := readPlan(planPath)

	if plan == "" {
		select {
		case <-time.After(e.reRunWait):
		case <-ctx.Done():
			return ctx.Err()
		}
		e.stage(ctx, job.ID, core.StageRunningAgent, "re-running agent: PLAN.md missing")
		r2, err := e.deps.Harness.Run(ctx, req)
		if err != nil {
			return fmt.Errorf("re-running harness for plan: %w", err)
		}
		result = r2
		plan = readPlan(planPath)
	}
	if plan == "" {
		plan = result.FinalMessage
	}

	owner, name := splitRepo(job.Repo)
	comment := "<!-- knight-plan -->\n\n" + plan + "\n\n---\n\nReply with `@knight CONFIRM` to start implementation."
	if job.IssueNumber > 0 {
		if err := e.deps.GH.PostIssueComment(ctx, owner, name, job.IssueNumber, comment); err != nil {
			logger.Warn("posting plan comment failed", slog.String("error", err.Error()))
		}
	}

	if err := e.deps.Store.UpsertBranch(ctx, store.Branch{
		Repository:  job.Repo,
		IssueID:     job.IssueID,
		BaseBranch:  wt.BaseBranch,
		AgentBranch: wt.Branch,
		Status:      "pending_confirmation",
		PlanText:    plan,
	}); err != nil {
		return fmt.Errorf("recording pending plan: %w", err)
	}

	if err := e.deps.Prov.Remove(ctx, wt); err != nil {
		logger.Warn("removing plan worktree failed", slog.String("error", err.Error()))
	}

	final := truncateRunes(plan, planTruncate)
	return e.complete(ctx, job, store.JobUpdate{
		FinalMessage: &final,
		Mode:         modePtr(job.Mode),
		Branch:       strPtr(job.Branch),
		BaseBranch:   strPtr(job.BaseBranch),
		PlanContext:  strPtr(job.PlanContext),
	})
}

// finishImplement finalizes an implement run (commit/push/PR) and completes
// the job, removing the worktree on success.
func (e *Engine) finishImplement(ctx context.Context, logger *slog.Logger, job *core.Job, wt gitops.Worktree, result core.RunResult) error {
	finResult, err := e.deps.Fin.Finalize(ctx, gitops.FinalizeInput{
		Job:          *job,
		Wt:           wt,
		GitUserName:  e.deps.Cfg.GitUserName,
		GitUserEmail: e.deps.Cfg.GitUserEmail,
		BotName:      e.deps.Cfg.BotName,
		BotEmail:     e.deps.Cfg.BotEmail,
	}, func(stage, msg string) {
		e.stage(ctx, job.ID, stage, msg)
	})
	if err != nil {
		return fmt.Errorf("finalizing: %w", err)
	}

	final := result.FinalMessage
	iters := result.Iterations
	update := store.JobUpdate{
		FinalMessage: &final,
		Iterations:   &iters,
		Mode:         modePtr(job.Mode),
		Branch:       strPtr(job.Branch),
		BaseBranch:   strPtr(job.BaseBranch),
	}
	if finResult.PRURL != "" {
		update.PRURL = strPtr(finResult.PRURL)
	}
	if finResult.CommitSHA != "" {
		update.CommitSHA = strPtr(finResult.CommitSHA)
	}
	if job.PlanContext != "" {
		update.PlanContext = strPtr(job.PlanContext)
	}

	if err := e.complete(ctx, job, update); err != nil {
		return err
	}
	if err := e.deps.Prov.Remove(ctx, wt); err != nil {
		logger.Warn("removing worktree failed", slog.String("error", err.Error()))
	}
	return nil
}

// complete transitions the job running → completed and emits the terminal
// "done" stage.
func (e *Engine) complete(ctx context.Context, job *core.Job, update store.JobUpdate) error {
	if err := e.deps.Store.TransitionJob(ctx, job.ID, core.StatusRunning, core.StatusCompleted, update); err != nil {
		return fmt.Errorf("marking job completed: %w", err)
	}
	e.mirror(job.ID, "status:"+string(core.StatusCompleted), "")
	e.stage(ctx, job.ID, core.StageDone, "")
	return nil
}

// handleFailure classifies a pipeline error from the context state and
// applies the right terminal handling (spec 40 §8).
func (e *Engine) handleFailure(parentCtx, jobCtx context.Context, logger *slog.Logger, job core.Job, cause error) {
	bkCtx, cancel := context.WithTimeout(context.Background(), bookkeepTTL)
	defer cancel()
	owner, name := splitRepo(job.Repo)

	switch {
	case e.cancelRequested(job.ID):
		// Cancelled by the user: no comments.
		if err := e.deps.Store.TransitionJob(bkCtx, job.ID, core.StatusRunning, core.StatusCancelled, store.JobUpdate{}); err != nil {
			logger.Warn("marking job cancelled failed", slog.String("error", err.Error()))
			return
		}
		e.mirror(job.ID, "status:"+string(core.StatusCancelled), "")
		logger.Info("job cancelled")

	case jobCtx.Err() == context.DeadlineExceeded:
		// Ran out of time: comment, fail, never retry.
		if job.IssueNumber > 0 {
			if err := e.deps.GH.PostIssueComment(bkCtx, owner, name, job.IssueNumber, timeoutComment); err != nil {
				logger.Warn("posting timeout comment failed", slog.String("error", err.Error()))
			}
		}
		e.failJob(bkCtx, logger, job, "timed out: "+cause.Error())

	case parentCtx.Err() != nil:
		// Engine is stopping: leave the job running so Start's recovery
		// requeues it on the next run.
		logger.Info("engine stopping; leaving job running for recovery")

	default:
		exhausted := job.Attempts >= job.MaxAttempts
		if exhausted && job.IssueNumber > 0 {
			if err := e.deps.GH.PostIssueComment(bkCtx, owner, name, job.IssueNumber, errorComment); err != nil {
				logger.Warn("posting error comment failed", slog.String("error", err.Error()))
			}
		}
		e.failJob(bkCtx, logger, job, cause.Error())
		if !exhausted {
			e.scheduleRetry(job.ID)
		}
	}
}

// failJob transitions the job running → failed with a scrubbed error message.
func (e *Engine) failJob(ctx context.Context, logger *slog.Logger, job core.Job, rawErr string) {
	msg := gitops.ScrubCredentials(rawErr)
	update := store.JobUpdate{LastError: &msg}
	if job.Mode != core.ModeUnresolved {
		update.Mode = modePtr(job.Mode)
	}
	if job.Branch != "" {
		update.Branch = strPtr(job.Branch)
	}
	if job.BaseBranch != "" {
		update.BaseBranch = strPtr(job.BaseBranch)
	}
	if err := e.deps.Store.TransitionJob(ctx, job.ID, core.StatusRunning, core.StatusFailed, update); err != nil {
		logger.Warn("marking job failed failed", slog.String("error", err.Error()))
		return
	}
	e.mirror(job.ID, "status:"+string(core.StatusFailed), msg)
}

// scheduleRetry requeues a failed job after retryDelay (injectable for tests).
func (e *Engine) scheduleRetry(id string) {
	t := e.afterFunc(e.retryDelay, func() {
		ctx := e.ctxForBookkeeping()
		if _, err := e.deps.Store.RetryFailedJob(ctx, id); err != nil {
			e.deps.Logger.Warn("scheduled retry failed", slog.String("job_id", id), slog.String("error", err.Error()))
			return
		}
		e.mirror(id, "status:"+string(core.StatusPending), "")
		e.nudgeDispatcher()
	})
	e.mu.Lock()
	e.timers = append(e.timers, t)
	e.mu.Unlock()
}

// harnessTimeout is min(remaining job budget, MaxSteps×CommandTimeout).
func (e *Engine) harnessTimeout(ctx context.Context) time.Duration {
	var remaining time.Duration
	if dl, ok := ctx.Deadline(); ok {
		remaining = time.Until(dl)
	}
	budget := time.Duration(e.deps.Cfg.MaxSteps) * time.Duration(e.deps.Cfg.CommandTimeoutSeconds) * time.Second
	if budget > 0 && (remaining <= 0 || budget < remaining) {
		return budget
	}
	return remaining
}

func agentEventMessage(ev core.AgentEvent) string {
	if ev.Tool != "" {
		return ev.Type + ":" + ev.Tool
	}
	return ev.Type
}

func readPlan(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func strPtr(s string) *string { return &s }

func modePtr(m core.ExecutionMode) *core.ExecutionMode { return &m }
