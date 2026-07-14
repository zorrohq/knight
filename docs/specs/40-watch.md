# Spec 40 — `internal/watch` — REV 2 (replaces 40-orchestrator.md)

The Engine: in-process poll loop → queue → worker(s) → job pipeline
(prepare → harness → finalize) → notifications. No daemon, no socket — the TUI and
`--headless` mode consume the Engine directly (API frozen in `01-interfaces.md`
§"Process/engine boundary"). Depends on every internal package except cli/tui.

## Assembly

```go
type Deps struct {
	Cfg     *config.Config
	Env     config.Env
	Paths   config.Paths
	RepoInf config.RepoInfo      // detected repo (owner/name + local dir)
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
func New(d Deps) *Engine
```

`Start(ctx)`:
1. `prompts.Ensure()`.
2. Recovery scoped to THIS repo: running jobs with Repo==RepoInf.Repo → failed
   ("watch restart interrupted this job"), requeue when attempts remain.
   `Prov.SweepStale(4h, active)`.
3. Goroutines: poll loop (ticker PollIntervalSeconds; skip when paused), dispatcher
   (Concurrency workers; ClaimNextJob every 2 s + nudge channel — note ClaimNextJob
   is global-DB but per-repo serialization means other repos' watchers coexist;
   ADD a repo filter: claim only jobs for this repo — implement by filtering in the
   worker: if claimed job's Repo != ours… NO. Frozen decision: extend nothing in
   store; watch creates jobs only for its repo and claims may pick up another
   repo's pending jobs ONLY if that repo's watcher is dead. To keep it correct and
   simple: workers claim, and if job.Repo != RepoInf.Repo they immediately
   transition it back… that violates the state machine. FINAL (frozen): add ONE
   small store addition in this wave — `ClaimNextJobForRepo(ctx, repo string)`,
   same semantics as ClaimNextJob plus `AND repo = ?`. Implement it in
   internal/store (tiny, with a test) as part of this work package.)
4. Periodic sweeper every 30 min: SweepStale + PruneSeenEvents(7d).
5. `Stop`: halt poller/dispatcher, cancel running job contexts, wait ≤ 15 s.

Poll loop: events → `poller.EventToJob(ev, keyword, cfg.MaxAttempts)` →
`store.CreateJob` → Notifications mirror → reactions: issue_comment →
`ReactToComment` 👀; issue_opened/edited → `ReactToIssue`; pr_review_comment → skip.
Failures log-only.

## Job pipeline — `runJob(ctx, job)`

Per step: `store.AppendJobEvent` + per-job log line
(`logs/jobs/<id>.jsonl`: `{"ts","stage","message"}`) + Notifications mirror; logger
with trace_id/job_id. Job context: timeout `cfg.JobTimeoutMinutes`, registered for
CancelJob.

1. **Mode resolution** (v1 priority chain, unchanged):
   CONFIRM + `store.GetPendingPlan` → implement, PlanContext+Branch from pending;
   "NO-PLAN"/"NOPLAN" → implement; pending plan (sticky) → plan refine
   (PlanContext+Branch); "PLAN" in instructions or cfg.PlanMode → plan; else
   implement. (Plain `strings.Contains`, case-sensitive keywords, like v1.)
2. **Prepare** (StagePreparing): branch reuse via `store.GetBranch`;
   `Prov.Prepare(ctx, issueID, cfg.BaseBranch, branch)`; UpsertBranch(open);
   TransitionJob update Branch/BaseBranch/Mode/PlanContext.
3. **Plan session clearing** (invariant #8): mode==plan → DeleteSession(issueID);
   PlanContext != "" → write `<worktree>/PLAN.md`.
4. **Prompt build** (see §Prompts) + HarnessConfig{Provider: cfg.Provider,
   Model: cfg.Model, APIKey: env.ProviderKey(cfg.Provider) (pi only — for claude
   leave APIKey/Provider zero), MaxSteps, CommandTimeoutSeconds,
   ExtraArgs: cfg.HarnessExtraArgs}. For pi: missing provider/model/key → fail job
   with remediation "set provider/model via 'knight config set' and the API key in
   ~/.knight/.env".
5. **Run** (StageRunningAgent; job_events message includes harness name):
   SessionPath = `<sessions>/<Slug(issueID)>.session` when the store has one
   (store.LoadSession → write? No: LoadSession returns (fileName, data) — the
   watcher materializes data to a temp file? The session already lives at
   `<sessions>/<slug>.jsonl` per store spec… FROZEN: use store.LoadSession to get
   the data, write it to `<paths.SessionsDir()>/<slug>.run` temp copy and pass
   that path; simpler and matches the store API as built. After the run,
   store.SaveSession(issueID, result.SessionFile, result.SessionData) when
   SessionData != nil; delete the temp copy.)
   Timeout: min(remaining job budget, MaxSteps×CommandTimeout seconds).
   OnEvent → per-job log (stage "agent", message e.g. `tool_start:read`) +
   Notifications.
6. **Plan post-run**: read `<worktree>/PLAN.md`; missing → wait 2 s, ONE re-run,
   re-read; still missing → use FinalMessage. Post plan comment:
   `"<!-- knight-plan -->\n\n" + plan + "\n\n---\n\nReply with `@knight CONFIRM` to start implementation."`
   UpsertBranch(pending_confirmation, plan_text). Prov.Remove(wt). → completed
   (FinalMessage = plan truncated 10 000).
7. **Implement**: `Fin.Finalize` → completed with PRURL/CommitSHA/Iterations/
   FinalMessage. Remove worktree on success; keep on failure (sweeper reaps).
8. **Failure**: timeout → comment
   `"I ran out of time working on this and had to stop. You can trigger me again and I'll pick up where I left off."`;
   error with attempts exhausted → comment
   `"I hit an unexpected error while working on this. Check the logs for details, or trigger me again to retry."`;
   TransitionJob → failed (LastError scrubbed + stage context). Retry when
   attempts < max_attempts && !timeout && !cancelled: schedule RetryFailedJob after
   90 s (goroutine; configurable via unexported field for tests). Cancelled →
   cancelled, no comments.

## Prompts (via prompts.Store — templates hold the v1 texts)

- AgentsMD section: read `<worktree>/AGENTS.md`; render section string
  ("## Repository Rules (AGENTS.md)\n\n<content>" or "## Repository Rules\n\nNo
  AGENTS.md found. Apply general best practices.") and pass as `.AgentsMD`.
- Fresh implement: `system` template + "\n\n## Task\n\n" + first, where first =
  issueContext? issueContext+"\n\n---\n\n"+instructions : instructions; approved
  plan (PlanContext!="") prefixes first with
  `"## Approved Plan\n\n<plan>\n\n---\n\nThe above plan has been approved. Implement it exactly as described.\n\n"`.
- Continuation (session exists, mode!=plan): `continuation` template alone
  (workspace line + instructions + scope/verify reminder — v1 text).
- Plan: `plan` template + "\n\n## Task\n\n" + first; refinement prefixes
  `"PLAN.md already exists with the current plan. Read it, then update it to address the user's feedback below. Call knight_plan_done when done.\n\n"`
  (pi's knight_plan_done tool; for claude the sentence still reads fine — keep
  identical to avoid template divergence).
- Claude harness only: append `"\n\n" + render("claude-orchestrator")` to the
  system/plan portion (detect via Harness.Name() == "claude").
- FollowUp = `followup` template (implement mode only; "" in plan mode).

The v1 template texts (system/plan/continuation/followup) are in
`client_v1/knight/agents/service.py` lines 62–102, 120–132, 205–213, 320–328 —
the prompts package (spec 14) embeds them; this package just renders.

## `Trigger(ctx, issueNumber, instructions)` (manual)

Build a Job directly (kind manual, Author "manual", EventKey "", uuid ids,
IssueContext via gh.GetIssue when issueNumber > 0), CreateJob, nudge dispatcher.
Validation: instructions non-empty.

## Required tests (fake.Harness; httptest gh; real git fixture (bare origin +
user clone); real store/config/prompts in TempDir; stub EventSource)

- Happy implement path end-to-end: event → job → worktree off local clone → fake
  harness writes a file → commit+push to bare origin → PR created (assert) → issue
  comment (assert) → completed with PRURL; job_events sequence
  queued→…→done; user clone untouched.
- Mode resolution table (all 5 priorities).
- Plan path: harness writes PLAN.md → comment + pending_confirmation + session
  deleted + completed; missing PLAN.md → harness called twice → FinalMessage
  fallback. Then CONFIRM event → implement run receives PlanContext (assert prompt
  contains "Approved Plan").
- Continuation: second job for same issue passes SessionPath whose content is the
  fake's prior SessionData; prompt is the continuation template (assert
  "[Workspace:").
- Claude-only orchestrator append (fake harness with NameStr "claude" vs "pi").
- Retry once then success; exhausted → failed + error comment. Timeout comment.
  Cancel running → cancelled, no comment. Recovery on Start requeues.
- ClaimNextJobForRepo (store addition): only claims matching repo; keeps per-repo
  serialization. (Test lives in internal/store.)
- Prompt assembly golden tests: fresh, continuation, plan, plan-refine,
  approved-plan, claude-orchestrator-appended.
- Notifications channel receives every stage (buffered overflow drops oldest, no
  deadlock when nobody reads).
