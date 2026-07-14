package watch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/store"
)

const waitLong = 10 * time.Second

func startEngine(t *testing.T, env *testEnv) {
	t.Helper()
	if err := env.engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := env.engine.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
}

func stopEngine(t *testing.T, env *testEnv) {
	t.Helper()
	if err := env.engine.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func onlyJob(t *testing.T, st *store.Store) core.Job {
	t.Helper()
	jobs, err := st.ListJobs(context.Background(), store.JobFilter{})
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("got %d jobs, want 1", len(jobs))
	}
	return jobs[0]
}

func TestHappyImplementPathEndToEnd(t *testing.T) {
	env := newTestEngine(t, nil)
	env.engine.skipInitial = false // let Start's eager poll consume the event batch

	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "feature.txt"), []byte("new feature\n"), 0o644); err != nil {
			return core.RunResult{}, err
		}
		return core.RunResult{Status: "completed", FinalMessage: "Added the feature.", Iterations: 3}, nil
	}
	env.source.batches = [][]core.Event{{{
		Key:         "comment:7",
		Repo:        "o/r",
		Kind:        core.EventIssueComment,
		IssueNumber: 1,
		IssueTitle:  "Login",
		IssueBody:   "We need login",
		CommentID:   7,
		CommentBody: "@knight add login",
		Author:      "alice",
	}}}

	headBefore := strings.TrimSpace(mustGit(t, env.clone, "rev-parse", "HEAD"))

	startEngine(t, env)

	// Wait for the job to appear and complete.
	deadline := time.Now().Add(waitLong)
	var job core.Job
	for time.Now().Before(deadline) {
		jobs, _ := env.store.ListJobs(context.Background(), store.JobFilter{})
		if len(jobs) == 1 {
			job = jobs[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job.ID == "" {
		t.Fatal("no job created from event")
	}
	job = waitForStatus(t, env.store, job.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if job.Instructions != "add login" {
		t.Errorf("Instructions = %q, want keyword stripped", job.Instructions)
	}
	if job.Mode != core.ModeImplement {
		t.Errorf("Mode = %q, want implement", job.Mode)
	}
	if job.PRURL != "https://example.test/o/r/pull/42" {
		t.Errorf("PRURL = %q, want created PR URL", job.PRURL)
	}
	if job.CommitSHA == "" {
		t.Error("CommitSHA empty")
	}
	if job.Iterations != 3 {
		t.Errorf("Iterations = %d, want 3", job.Iterations)
	}
	if job.FinalMessage != "Added the feature." {
		t.Errorf("FinalMessage = %q", job.FinalMessage)
	}

	// Worktree came off the local clone and the push landed in the bare origin.
	out := mustGit(t, env.origin, "show-ref")
	if !strings.Contains(out, "refs/heads/"+job.Branch) {
		t.Errorf("origin refs missing pushed branch %q:\n%s", job.Branch, out)
	}
	log := mustGit(t, env.origin, "log", "-1", "--format=%B", job.Branch)
	if !strings.Contains(log, "Apply changes") {
		t.Errorf("pushed commit message = %q", log)
	}

	// PR created + issue comment posted.
	env.gh.mu.Lock()
	prCalls := len(env.gh.createPRCalls)
	env.gh.mu.Unlock()
	if prCalls != 1 {
		t.Fatalf("CreatePR calls = %d, want 1", prCalls)
	}
	found := false
	for _, c := range env.gh.commentBodies() {
		if strings.Contains(c, "I've opened a PR") {
			found = true
		}
	}
	if !found {
		t.Errorf("no PR notification comment posted; got %q", env.gh.commentBodies())
	}

	// Reaction: 👀 on the triggering comment.
	env.gh.mu.Lock()
	reactions := append([]string(nil), env.gh.reactions...)
	env.gh.mu.Unlock()
	if len(reactions) != 1 || reactions[0] != "comment" {
		t.Errorf("reactions = %v, want [comment]", reactions)
	}

	// job_events sequence: queued first, done last, all pipeline stages present.
	events, err := env.store.ListJobEvents(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	if events[0].Stage != core.StageQueued {
		t.Errorf("first stage = %q, want queued", events[0].Stage)
	}
	if events[len(events)-1].Stage != core.StageDone {
		t.Errorf("last stage = %q, want done", events[len(events)-1].Stage)
	}
	stages := stageSet(t, env.store, job.ID)
	for _, want := range []string{
		"status:running", core.StagePreparing, core.StageRunningAgent,
		core.StageCommitting, core.StagePushing, core.StageCreatingPR,
		core.StageNotifying, "status:completed",
	} {
		if !stages[want] {
			t.Errorf("job_events missing stage %q (have %v)", want, stages)
		}
	}

	// Notifications mirrored every stage.
	notified := make(map[string]bool)
drain:
	for {
		select {
		case n := <-env.engine.Notifications():
			notified[n.Stage] = true
		default:
			break drain
		}
	}
	for _, want := range []string{core.StageQueued, core.StagePreparing, core.StageRunningAgent, core.StageDone} {
		if !notified[want] {
			t.Errorf("Notifications missing stage %q (have %v)", want, notified)
		}
	}

	// User clone untouched: same HEAD, clean status, still on main.
	if head := strings.TrimSpace(mustGit(t, env.clone, "rev-parse", "HEAD")); head != headBefore {
		t.Errorf("user clone HEAD moved: %s -> %s", headBefore, head)
	}
	if br := strings.TrimSpace(mustGit(t, env.clone, "rev-parse", "--abbrev-ref", "HEAD")); br != "main" {
		t.Errorf("user clone branch = %q, want main", br)
	}
	if status := strings.TrimSpace(mustGit(t, env.clone, "status", "--porcelain")); status != "" {
		t.Errorf("user clone dirty:\n%s", status)
	}

	// Per-job jsonl log exists and holds the stages.
	logData, err := os.ReadFile(filepath.Join(env.paths.JobLogsDir(), job.ID+".jsonl"))
	if err != nil {
		t.Fatalf("reading job log: %v", err)
	}
	for _, want := range []string{`"stage":"preparing_worktree"`, `"stage":"running_agent"`, `"stage":"done"`} {
		if !strings.Contains(string(logData), want) {
			t.Errorf("job log missing %s:\n%s", want, logData)
		}
	}
}

func TestModeResolutionTable(t *testing.T) {
	ctx := context.Background()

	seedPending := func(t *testing.T, st *store.Store) {
		t.Helper()
		if err := st.UpsertBranch(ctx, store.Branch{
			Repository: "o/r", IssueID: "o/r#1", BaseBranch: "main",
			AgentBranch: "knight/o-r-1", Status: "pending_confirmation", PlanText: "the plan",
		}); err != nil {
			t.Fatalf("UpsertBranch: %v", err)
		}
	}

	cases := []struct {
		name         string
		instructions string
		planMode     bool
		pending      bool
		wantMode     core.ExecutionMode
		wantPlanCtx  string
		wantBranch   string
	}{
		{"confirm with pending plan", "CONFIRM", false, true, core.ModeImplement, "the plan", "knight/o-r-1"},
		{"no-plan beats pending plan", "NO-PLAN do it", true, true, core.ModeImplement, "", ""},
		{"noplan variant", "NOPLAN do it", true, false, core.ModeImplement, "", ""},
		{"sticky pending plan refines", "tweak the plan", false, true, core.ModePlan, "the plan", "knight/o-r-1"},
		{"plan keyword", "PLAN a feature", false, false, core.ModePlan, "", ""},
		{"config plan mode", "a feature", true, false, core.ModePlan, "", ""},
		{"default implement", "a feature", false, false, core.ModeImplement, "", ""},
		{"keywords are case-sensitive", "confirm plan no-plan", false, false, core.ModeImplement, "", ""},
		{"confirm without pending plan falls through", "CONFIRM", false, false, core.ModeImplement, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEngine(t, func(c *configType) { c.PlanMode = tc.planMode })
			if tc.pending {
				seedPending(t, env.store)
			}
			job := core.Job{ID: "j", Repo: "o/r", IssueID: "o/r#1", Instructions: tc.instructions}
			mode, planCtx, branch, err := env.engine.resolveMode(ctx, job)
			if err != nil {
				t.Fatalf("resolveMode: %v", err)
			}
			if mode != tc.wantMode || planCtx != tc.wantPlanCtx || branch != tc.wantBranch {
				t.Errorf("resolveMode = (%q, %q, %q), want (%q, %q, %q)",
					mode, planCtx, branch, tc.wantMode, tc.wantPlanCtx, tc.wantBranch)
			}
		})
	}
}

func TestPlanPath(t *testing.T) {
	env := newTestEngine(t, nil)

	// Pre-seed a session: plan mode must clear it (invariant #8).
	if err := env.store.SaveSession(context.Background(), "o/r#1", "old.jsonl", []byte(`{"x":1}`+"\n"), env.paths.SessionsDir()); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		if req.Mode != core.ModePlan {
			t.Errorf("Mode = %q, want plan", req.Mode)
		}
		if req.FollowUp != "" {
			t.Errorf("FollowUp = %q, want empty in plan mode", req.FollowUp)
		}
		if req.SessionPath != "" {
			t.Errorf("SessionPath = %q, want empty (session cleared)", req.SessionPath)
		}
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "PLAN.md"), []byte("1. Do X\n2. Do Y\n"), 0o644); err != nil {
			return core.RunResult{}, err
		}
		return core.RunResult{Status: "completed", FinalMessage: "planned"}, nil
	}

	startEngine(t, env)
	job, err := env.engine.Trigger(context.Background(), 1, "PLAN add a feature")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	job = waitForStatus(t, env.store, job.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if job.Mode != core.ModePlan {
		t.Errorf("Mode = %q, want plan", job.Mode)
	}
	if job.FinalMessage != "1. Do X\n2. Do Y" {
		t.Errorf("FinalMessage = %q, want the plan text", job.FinalMessage)
	}

	// Plan comment with marker and CONFIRM line.
	comments := env.gh.commentBodies()
	if len(comments) != 1 {
		t.Fatalf("got %d comments, want 1: %q", len(comments), comments)
	}
	want := "<!-- knight-plan -->\n\n1. Do X\n2. Do Y\n\n---\n\nReply with `@knight CONFIRM` to start implementation."
	if comments[0] != want {
		t.Errorf("plan comment = %q, want %q", comments[0], want)
	}

	// Branch row pending_confirmation with the plan text.
	branch, err := env.store.GetPendingPlan(context.Background(), "o/r", "o/r#1")
	if err != nil {
		t.Fatalf("GetPendingPlan: %v", err)
	}
	if branch.PlanText != "1. Do X\n2. Do Y" {
		t.Errorf("PlanText = %q", branch.PlanText)
	}

	// Session was deleted and never re-persisted.
	if _, _, err := env.store.LoadSession(context.Background(), "o/r#1", env.paths.SessionsDir()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LoadSession err = %v, want ErrNotFound", err)
	}

	// Worktree removed.
	wtPath := filepath.Join(env.paths.SandboxesDir(), "o-r-1")
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Errorf("worktree %s still exists after plan run", wtPath)
	}

	// No PR, no commits pushed.
	env.gh.mu.Lock()
	prCalls := len(env.gh.createPRCalls)
	env.gh.mu.Unlock()
	if prCalls != 0 {
		t.Errorf("CreatePR calls = %d, want 0 in plan mode", prCalls)
	}
}

func TestPlanMissingPlanMDReRunsOnceThenFallsBack(t *testing.T) {
	env := newTestEngine(t, nil)

	calls := 0
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		calls++
		return core.RunResult{Status: "completed", FinalMessage: "fallback final message"}, nil
	}

	startEngine(t, env)
	job, err := env.engine.Trigger(context.Background(), 1, "PLAN something")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	job = waitForStatus(t, env.store, job.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if calls != 2 {
		t.Errorf("harness called %d times, want 2 (one re-run)", calls)
	}
	if job.FinalMessage != "fallback final message" {
		t.Errorf("FinalMessage = %q, want the FinalMessage fallback", job.FinalMessage)
	}
	comments := env.gh.commentBodies()
	if len(comments) != 1 || !strings.Contains(comments[0], "fallback final message") {
		t.Errorf("plan comment = %q, want fallback text", comments)
	}
}

func TestConfirmRunsImplementWithApprovedPlan(t *testing.T) {
	env := newTestEngine(t, nil)

	// First: a plan run establishes the pending plan.
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		if req.Mode == core.ModePlan {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "PLAN.md"), []byte("step 1: add file"), 0o644); err != nil {
				return core.RunResult{}, err
			}
		}
		return core.RunResult{Status: "completed", FinalMessage: "ok"}, nil
	}

	startEngine(t, env)
	planJob, err := env.engine.Trigger(context.Background(), 1, "PLAN the work")
	if err != nil {
		t.Fatalf("Trigger plan: %v", err)
	}
	waitForStatus(t, env.store, planJob.ID, core.StatusCompleted, waitLong)

	// Then: CONFIRM triggers an implement run carrying the approved plan.
	confirmJob, err := env.engine.Trigger(context.Background(), 1, "CONFIRM")
	if err != nil {
		t.Fatalf("Trigger confirm: %v", err)
	}
	confirmJob = waitForStatus(t, env.store, confirmJob.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if confirmJob.Mode != core.ModeImplement {
		t.Errorf("Mode = %q, want implement", confirmJob.Mode)
	}
	if confirmJob.PlanContext != "step 1: add file" {
		t.Errorf("PlanContext = %q, want the approved plan", confirmJob.PlanContext)
	}

	if len(env.harness.Recorded) != 2 {
		t.Fatalf("harness runs = %d, want 2", len(env.harness.Recorded))
	}
	confirmReq := env.harness.Recorded[1]
	if confirmReq.Mode != core.ModeImplement {
		t.Errorf("second run mode = %q, want implement", confirmReq.Mode)
	}
	if !strings.Contains(confirmReq.Prompt, "## Approved Plan") {
		t.Errorf("confirm prompt missing \"Approved Plan\":\n%s", confirmReq.Prompt)
	}
	if !strings.Contains(confirmReq.Prompt, "step 1: add file") {
		t.Error("confirm prompt missing the plan text")
	}
}

func TestContinuationPassesSessionAndUsesContinuationTemplate(t *testing.T) {
	env := newTestEngine(t, nil)

	var secondReq core.RunRequest
	var sessionContent []byte
	calls := 0
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		calls++
		if calls == 1 {
			return core.RunResult{
				Status: "completed", FinalMessage: "done",
				SessionData: []byte("prior-session-data\n"), SessionFile: "pi-session.jsonl",
			}, nil
		}
		secondReq = req
		if req.SessionPath != "" {
			sessionContent, _ = os.ReadFile(req.SessionPath) // read before the temp copy is deleted
		}
		return core.RunResult{Status: "completed", FinalMessage: "done again"}, nil
	}

	startEngine(t, env)
	j1, err := env.engine.Trigger(context.Background(), 1, "do the thing")
	if err != nil {
		t.Fatalf("Trigger 1: %v", err)
	}
	waitForStatus(t, env.store, j1.ID, core.StatusCompleted, waitLong)

	j2, err := env.engine.Trigger(context.Background(), 1, "follow up tweak")
	if err != nil {
		t.Fatalf("Trigger 2: %v", err)
	}
	waitForStatus(t, env.store, j2.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if secondReq.SessionPath == "" {
		t.Fatal("second run got no SessionPath")
	}
	if !strings.HasSuffix(secondReq.SessionPath, ".run") {
		t.Errorf("SessionPath = %q, want the .run temp copy", secondReq.SessionPath)
	}
	if string(sessionContent) != "prior-session-data\n" {
		t.Errorf("session content = %q, want the first run's SessionData", sessionContent)
	}
	// Temp copy is deleted after the run.
	if _, err := os.Stat(secondReq.SessionPath); !os.IsNotExist(err) {
		t.Errorf("session temp copy %s not deleted", secondReq.SessionPath)
	}

	// Prompt is the continuation template alone.
	if !strings.Contains(secondReq.Prompt, "[Workspace:") {
		t.Errorf("continuation prompt missing \"[Workspace:\":\n%s", secondReq.Prompt)
	}
	if strings.Contains(secondReq.Prompt, "## Task Execution") {
		t.Error("continuation prompt should not include the system template")
	}
	if !strings.Contains(secondReq.Prompt, "follow up tweak") {
		t.Error("continuation prompt missing the new instructions")
	}
}

func TestClaudeOnlyOrchestratorAppend(t *testing.T) {
	run := func(t *testing.T, name string, configure func(*configType)) core.RunRequest {
		t.Helper()
		env := newTestEngine(t, configure)
		env.harness.NameStr = name
		startEngine(t, env)
		j, err := env.engine.Trigger(context.Background(), 1, "do something")
		if err != nil {
			t.Fatalf("Trigger: %v", err)
		}
		waitForStatus(t, env.store, j.ID, core.StatusCompleted, waitLong)
		stopEngine(t, env)
		if len(env.harness.Recorded) == 0 {
			t.Fatal("harness never ran")
		}
		return env.harness.Recorded[0]
	}

	claudeReq := run(t, "claude", nil)
	if !strings.Contains(claudeReq.Prompt, "## Orchestration") {
		t.Error("claude prompt missing the orchestrator section")
	}
	if claudeReq.Config.Provider != "" || claudeReq.Config.APIKey != "" {
		t.Errorf("claude config carries provider/key: %+v", claudeReq.Config)
	}

	piReq := run(t, "pi", func(c *configType) { c.Provider = "openai"; c.Model = "gpt-x" })
	if strings.Contains(piReq.Prompt, "## Orchestration") {
		t.Error("pi prompt should not include the orchestrator section")
	}
	if piReq.Config.Provider != "openai" || piReq.Config.APIKey != "key-123" {
		t.Errorf("pi config = %+v, want provider openai + key", piReq.Config)
	}
}

func TestPiMissingConfigFailsWithRemediation(t *testing.T) {
	env := newTestEngine(t, func(c *configType) { c.MaxAttempts = 1 })
	env.harness.NameStr = "pi"
	// No Provider/Model/API key configured.

	startEngine(t, env)
	j, err := env.engine.Trigger(context.Background(), 1, "do something")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	j = waitForStatus(t, env.store, j.ID, core.StatusFailed, waitLong)
	stopEngine(t, env)

	if !strings.Contains(j.LastError, "knight config set") {
		t.Errorf("LastError = %q, want the pi remediation hint", j.LastError)
	}
	if len(env.harness.Recorded) != 0 {
		t.Error("harness should not run when pi config is missing")
	}
}

func TestRetryOnceThenSuccess(t *testing.T) {
	env := newTestEngine(t, nil) // MaxAttempts 2

	calls := 0
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		calls++
		if calls == 1 {
			return core.RunResult{}, fmt.Errorf("transient boom")
		}
		return core.RunResult{Status: "completed", FinalMessage: "recovered"}, nil
	}

	startEngine(t, env)
	j, err := env.engine.Trigger(context.Background(), 1, "flaky task")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	j = waitForStatus(t, env.store, j.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)

	if calls != 2 {
		t.Errorf("harness calls = %d, want 2", calls)
	}
	if j.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2", j.Attempts)
	}
	// A retryable failure posts no comment (only the finalize notification).
	for _, c := range env.gh.commentBodies() {
		if c == errorComment || c == timeoutComment {
			t.Errorf("unexpected failure comment: %q", c)
		}
	}
	stages := stageSet(t, env.store, j.ID)
	if !stages["status:failed"] || !stages["status:pending"] || !stages["status:completed"] {
		t.Errorf("expected failed→pending→completed in events, have %v", stages)
	}
}

func TestExhaustedAttemptsPostsErrorComment(t *testing.T) {
	env := newTestEngine(t, func(c *configType) { c.MaxAttempts = 1 })
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		return core.RunResult{}, fmt.Errorf("permanent boom")
	}

	startEngine(t, env)
	j, err := env.engine.Trigger(context.Background(), 1, "doomed task")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	j = waitForStatus(t, env.store, j.ID, core.StatusFailed, waitLong)

	// Give a would-be retry a chance to (incorrectly) fire.
	time.Sleep(4 * env.engine.retryDelay)
	got, err := env.store.GetJob(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	stopEngine(t, env)

	if got.Status != core.StatusFailed {
		t.Errorf("status = %q, want failed (no retry after exhaustion)", got.Status)
	}
	if !strings.Contains(got.LastError, "permanent boom") {
		t.Errorf("LastError = %q", got.LastError)
	}
	comments := env.gh.commentBodies()
	if len(comments) != 1 || comments[0] != errorComment {
		t.Errorf("comments = %q, want exactly the error comment", comments)
	}
}

func TestTimeoutPostsTimeoutCommentAndNeverRetries(t *testing.T) {
	env := newTestEngine(t, nil) // MaxAttempts 2: timeout must still not retry
	env.engine.jobTimeout = 50 * time.Millisecond
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		time.Sleep(150 * time.Millisecond) // outlive the job budget
		return core.RunResult{}, fmt.Errorf("context deadline exceeded")
	}

	startEngine(t, env)
	j, err := env.engine.Trigger(context.Background(), 1, "slow task")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	j = waitForStatus(t, env.store, j.ID, core.StatusFailed, waitLong)

	time.Sleep(4 * env.engine.retryDelay)
	got, err := env.store.GetJob(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	stopEngine(t, env)

	if got.Status != core.StatusFailed {
		t.Errorf("status = %q, want failed (timeouts never retry)", got.Status)
	}
	if !strings.Contains(got.LastError, "timed out") {
		t.Errorf("LastError = %q, want timeout context", got.LastError)
	}
	comments := env.gh.commentBodies()
	if len(comments) != 1 || comments[0] != timeoutComment {
		t.Errorf("comments = %q, want exactly the timeout comment", comments)
	}
}

func TestCancelRunningJobIsSilent(t *testing.T) {
	env := newTestEngine(t, nil)

	started := make(chan struct{})
	release := make(chan struct{})
	env.harness.Script = func(req core.RunRequest) (core.RunResult, error) {
		close(started)
		<-release
		return core.RunResult{}, fmt.Errorf("interrupted")
	}

	startEngine(t, env)
	j, err := env.engine.Trigger(context.Background(), 1, "cancel me")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}

	<-started
	if err := env.engine.CancelJob(j.ID); err != nil {
		t.Fatalf("CancelJob: %v", err)
	}
	close(release)

	j = waitForStatus(t, env.store, j.ID, core.StatusCancelled, waitLong)
	stopEngine(t, env)

	if len(env.gh.commentBodies()) != 0 {
		t.Errorf("cancelled job posted comments: %q", env.gh.commentBodies())
	}
}

func TestCancelPendingJob(t *testing.T) {
	env := newTestEngine(t, nil)
	// Engine not started: the job stays pending.
	job := core.Job{ID: "p1", Repo: "o/r", IssueID: "o/r#1", MaxAttempts: 2}
	if err := env.store.CreateJob(context.Background(), job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if err := env.engine.CancelJob("p1"); err != nil {
		t.Fatalf("CancelJob: %v", err)
	}
	got, err := env.store.GetJob(context.Background(), "p1")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != core.StatusCancelled {
		t.Errorf("status = %q, want cancelled", got.Status)
	}
}

func TestRecoveryOnStartRequeues(t *testing.T) {
	env := newTestEngine(t, nil)
	ctx := context.Background()

	// Simulate a job a previous watch process left running.
	stuck := core.Job{ID: "stuck-1", Repo: "o/r", IssueNumber: 1, IssueID: "o/r#1",
		Instructions: "resume me", MaxAttempts: 2}
	if err := env.store.CreateJob(ctx, stuck); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if _, ok, err := env.store.ClaimNextJobForRepo(ctx, "o/r"); err != nil || !ok {
		t.Fatalf("claim to simulate stuck job: ok=%v err=%v", ok, err)
	}

	// A running job in ANOTHER repo must not be touched by recovery.
	other := core.Job{ID: "other-1", Repo: "x/y", IssueNumber: 2, IssueID: "x/y#2",
		Instructions: "leave me", MaxAttempts: 2}
	if err := env.store.CreateJob(ctx, other); err != nil {
		t.Fatalf("CreateJob other: %v", err)
	}
	if _, ok, err := env.store.ClaimNextJobForRepo(ctx, "x/y"); err != nil || !ok {
		t.Fatalf("claim other: ok=%v err=%v", ok, err)
	}

	startEngine(t, env)
	// Recovery failed + requeued the stuck job; the worker then re-runs it.
	j := waitForStatus(t, env.store, "stuck-1", core.StatusCompleted, waitLong)
	stopEngine(t, env)

	stages, err := env.store.ListJobEvents(ctx, j.ID)
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	sawRecovery := false
	for _, e := range stages {
		if e.Stage == "status:failed" && strings.Contains(e.Message, "watch restart interrupted this job") {
			sawRecovery = true
		}
	}
	if !sawRecovery {
		t.Errorf("events missing the recovery failure: %+v", stages)
	}

	otherGot, err := env.store.GetJob(ctx, "other-1")
	if err != nil {
		t.Fatalf("GetJob other: %v", err)
	}
	if otherGot.Status != core.StatusRunning {
		t.Errorf("other repo's job status = %q, want running (untouched)", otherGot.Status)
	}
}

func TestNotificationsOverflowDropsOldestNoDeadlock(t *testing.T) {
	env := newTestEngine(t, nil)
	e := env.engine

	// Nobody reads; emitting far past the buffer must not block.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 300; i++ {
			e.emit(Notification{JobID: fmt.Sprintf("j%d", i), Stage: "s"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emit deadlocked with no consumer")
	}

	var got []Notification
drain:
	for {
		select {
		case n := <-e.Notifications():
			got = append(got, n)
		default:
			break drain
		}
	}
	if len(got) != notifyBuffer {
		t.Fatalf("buffered = %d, want %d", len(got), notifyBuffer)
	}
	if got[0].JobID != "j44" {
		t.Errorf("oldest surviving = %s, want j44 (oldest dropped)", got[0].JobID)
	}
	if got[len(got)-1].JobID != "j299" {
		t.Errorf("newest = %s, want j299", got[len(got)-1].JobID)
	}
}

func TestTriggerValidatesInstructions(t *testing.T) {
	env := newTestEngine(t, nil)
	if _, err := env.engine.Trigger(context.Background(), 1, "   "); err == nil {
		t.Error("Trigger with blank instructions should fail")
	}
}

func TestTriggerBuildsManualJobWithIssueContext(t *testing.T) {
	env := newTestEngine(t, nil)
	env.gh.issueTitle = "Bug report"
	env.gh.issueBody = "It crashes"

	job, err := env.engine.Trigger(context.Background(), 1, "fix it")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if job.Kind != core.EventManual || job.Author != "manual" || job.EventKey != "" {
		t.Errorf("job = kind %q author %q eventKey %q, want manual/manual/empty", job.Kind, job.Author, job.EventKey)
	}
	if job.IssueContext != "## Bug report\n\nIt crashes" {
		t.Errorf("IssueContext = %q", job.IssueContext)
	}
	got := onlyJob(t, env.store)
	if got.ID != job.ID || got.Status != core.StatusPending {
		t.Errorf("stored job = %+v", got)
	}
}

func TestPauseSkipsDispatch(t *testing.T) {
	env := newTestEngine(t, nil)
	startEngine(t, env)

	env.engine.Pause()
	j, err := env.engine.Trigger(context.Background(), 1, "wait for resume")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}

	time.Sleep(100 * time.Millisecond)
	got, err := env.store.GetJob(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != core.StatusPending {
		t.Fatalf("paused engine ran the job (status %q)", got.Status)
	}
	if !env.engine.Status().Paused {
		t.Error("Status().Paused = false, want true")
	}

	env.engine.Resume()
	waitForStatus(t, env.store, j.ID, core.StatusCompleted, waitLong)
	stopEngine(t, env)
}
