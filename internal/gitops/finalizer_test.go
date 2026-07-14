package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/store"
)

// fakeCommitMessager is a hand-written CommitMessager fake (no gomock, per
// spec 00's testing conventions).
type fakeCommitMessager struct {
	subject   string
	changelog string
	calls     int
}

func (f *fakeCommitMessager) GenerateBoth(ctx context.Context, job core.Job, diff string) (string, string) {
	f.calls++
	return f.subject, f.changelog
}

// prCreateCall records a POST /repos/o/r/pulls request.
type prCreateCall struct{ Title, Head, Base, Body string }

// commentCall records a POST .../comments request.
type commentCall struct {
	Path string
	Body string
}

// ghFake is a small stateful GitHub API fake driving an httptest server,
// used to build a *gh.Client via gh.WithBaseURL.
type ghFake struct {
	mu               sync.Mutex
	defaultBranch    string
	existingPRURL    string
	existingPRNumber int
	createPRCalls    []prCreateCall
	comments         []commentCall
	requests         int
}

func newGHFake(t *testing.T, defaultBranch string) (*ghFake, *gh.Client) {
	t.Helper()
	f := &ghFake{defaultBranch: defaultBranch}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"default_branch":%q}`, f.defaultBranch)
	})
	mux.HandleFunc("GET /repos/o/r/pulls", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.existingPRURL != "" {
			fmt.Fprintf(w, `[{"number":%d,"html_url":%q}]`, f.existingPRNumber, f.existingPRURL)
			return
		}
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("POST /repos/o/r/pulls", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Title, Head, Base, Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.createPRCalls = append(f.createPRCalls, prCreateCall(body))
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"number":42,"html_url":"https://example.test/o/r/pull/42"}`)
	})
	mux.HandleFunc("POST /repos/o/r/issues/{n}/comments", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.comments = append(f.comments, commentCall{Path: r.URL.Path, Body: body.Body})
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})

	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests++
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(counted)
	t.Cleanup(srv.Close)
	return f, gh.New("test-token", discardLogger(), gh.WithBaseURL(srv.URL))
}

func (f *ghFake) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knight.db"), discardLogger())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func baseJob(issueID string) core.Job {
	return core.Job{
		ID:          "job-1",
		Repo:        "o/r",
		IssueNumber: 1,
		IssueID:     issueID,
		Kind:        core.EventIssueOpened,
		Author:      "alice",
		Mode:        core.ModeImplement,
	}
}

func TestFinalizePlanModeIsNoOp(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "change.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake, ghc := newGHFake(t, "main")
	st := openStore(t)
	commits := &fakeCommitMessager{}
	f := NewFinalizer(ghc, commits, st, discardLogger())

	job := baseJob("o/r#1")
	job.Mode = core.ModePlan

	result, err := f.Finalize(ctx, FinalizeInput{
		Job: job, Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if result != (FinalizeResult{}) {
		t.Errorf("plan mode result = %+v, want zero value", result)
	}
	if fake.requestCount() != 0 {
		t.Errorf("plan mode made %d GitHub requests, want 0", fake.requestCount())
	}
	if commits.calls != 0 {
		t.Errorf("plan mode called CommitMessager %d times, want 0", commits.calls)
	}
}

func TestFinalizeNoChangesNoExistingPR(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	fake, ghc := newGHFake(t, "main")
	st := openStore(t)
	f := NewFinalizer(ghc, &fakeCommitMessager{}, st, discardLogger())

	result, err := f.Finalize(ctx, FinalizeInput{
		Job: baseJob("o/r#1"), Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if result != (FinalizeResult{}) {
		t.Errorf("no-changes result = %+v, want zero value", result)
	}

	if len(fake.comments) != 1 {
		t.Fatalf("got %d comments, want 1", len(fake.comments))
	}
	want := "Hey @alice! I reviewed the codebase but didn't find anything to change.\n\n" +
		"Tag me with `@knight` if I missed something or you'd like me to try a different approach."
	if fake.comments[0].Body != want {
		t.Errorf("comment body = %q, want %q", fake.comments[0].Body, want)
	}
}

func TestFinalizeNoChangesWithExistingPR(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	fake, ghc := newGHFake(t, "main")
	fake.existingPRURL = "https://example.test/o/r/pull/9"
	fake.existingPRNumber = 9
	st := openStore(t)
	f := NewFinalizer(ghc, &fakeCommitMessager{}, st, discardLogger())

	_, err = f.Finalize(ctx, FinalizeInput{
		Job: baseJob("o/r#1"), Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	if len(fake.comments) != 1 {
		t.Fatalf("got %d comments, want 1", len(fake.comments))
	}
	want := "Hey @alice! Looks like I already worked on this — there's a PR with my changes here: https://example.test/o/r/pull/9\n\n" +
		"Tag me with `@knight` if you'd like me to make any adjustments."
	if fake.comments[0].Body != want {
		t.Errorf("comment body = %q, want %q", fake.comments[0].Body, want)
	}
}

func TestFinalizeNoChangesEmptyAuthor(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	fake, ghc := newGHFake(t, "main")
	st := openStore(t)
	f := NewFinalizer(ghc, &fakeCommitMessager{}, st, discardLogger())

	job := baseJob("o/r#1")
	job.Author = ""

	_, err = f.Finalize(ctx, FinalizeInput{
		Job: job, Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if len(fake.comments) != 1 || !strings.HasPrefix(fake.comments[0].Body, "Hey! ") {
		t.Fatalf("comment = %+v, want body starting with \"Hey! \"", fake.comments)
	}
}

func TestFinalizeCommitsPushesAndCreatesPR(t *testing.T) {
	originDir, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "feature.txt"), []byte("new feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake, ghc := newGHFake(t, "main")
	st := openStore(t)
	if err := st.UpsertBranch(ctx, store.Branch{
		Repository: "o/r", IssueID: "o/r#1", BaseBranch: "main",
		AgentBranch: wt.Branch, Status: "open",
	}); err != nil {
		t.Fatalf("seeding branch row: %v", err)
	}

	commits := &fakeCommitMessager{subject: "Add feature", changelog: "Added a new feature file."}
	f := NewFinalizer(ghc, commits, st, discardLogger())

	var stages []string
	progress := func(stage, msg string) { stages = append(stages, stage) }

	job := baseJob("o/r#1")
	job.IssueNumber = 5

	result, err := f.Finalize(ctx, FinalizeInput{
		Job: job, Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, progress)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	if !result.HasChanges || !result.CommitCreated || !result.PushCompleted {
		t.Fatalf("result = %+v, want all three bools true", result)
	}
	if result.CommitSHA == "" {
		t.Error("CommitSHA empty")
	}
	wantMsg := "Add feature\n\nCo-authored-by: Knight <bot@knight.test>"
	if result.CommitMessage != wantMsg {
		t.Errorf("CommitMessage = %q, want %q", result.CommitMessage, wantMsg)
	}
	if result.PRURL != "https://example.test/o/r/pull/42" {
		t.Errorf("PRURL = %q, want the created PR URL", result.PRURL)
	}

	for _, want := range []string{core.StageCommitting, core.StagePushing, core.StageCreatingPR, core.StageNotifying} {
		found := false
		for _, s := range stages {
			if s == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("progress stages %v missing %q", stages, want)
		}
	}

	// Push landed the branch (with the commit) in the bare origin.
	out := runGit(t, originDir, "show-ref", "refs/heads/"+wt.Branch)
	if strings.TrimSpace(out) == "" {
		t.Fatal("origin missing pushed branch")
	}
	log := runGit(t, originDir, "log", "-1", "--format=%B", wt.Branch)
	if !strings.Contains(log, "Co-authored-by: Knight <bot@knight.test>") {
		t.Errorf("pushed commit missing co-author trailer: %q", log)
	}

	// PR created with the right title/head/base/body.
	if len(fake.createPRCalls) != 1 {
		t.Fatalf("got %d CreatePR calls, want 1", len(fake.createPRCalls))
	}
	pr := fake.createPRCalls[0]
	wantTitle := fmt.Sprintf("feat: %s for o/r#1", core.EventIssueOpened)
	if pr.Title != wantTitle {
		t.Errorf("PR title = %q, want %q", pr.Title, wantTitle)
	}
	if pr.Head != wt.Branch {
		t.Errorf("PR head = %q, want %q", pr.Head, wt.Branch)
	}
	if pr.Base != "main" {
		t.Errorf("PR base = %q, want main", pr.Base)
	}
	wantBody := "Added a new feature file.\n\n---\n\nResolves #5\n\n---\n\n🤖 This PR was created by Knight on behalf of @alice."
	if pr.Body != wantBody {
		t.Errorf("PR body = %q, want %q", pr.Body, wantBody)
	}

	// Issue notified with the "opened a PR" message and commit trailer.
	if len(fake.comments) != 1 {
		t.Fatalf("got %d notify comments, want 1", len(fake.comments))
	}
	wantComment := "Hey @alice! I've opened a PR for your review: https://example.test/o/r/pull/42\n\n" +
		"<!-- knight -->\nCommit: `" + result.CommitSHA + "`"
	if fake.comments[0].Body != wantComment {
		t.Errorf("notify comment = %q, want %q", fake.comments[0].Body, wantComment)
	}

	// Branch status updated to "pushed".
	branch, err := st.GetBranch(ctx, "o/r", "o/r#1")
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if branch.Status != "pushed" {
		t.Errorf("branch status = %q, want pushed", branch.Status)
	}
}

func TestFinalizeCommentsOnExistingPRInsteadOfCreating(t *testing.T) {
	_, cloneDir := newFixture(t)
	worktreesRoot := filepath.Join(t.TempDir(), "worktrees")
	p := NewProvisioner(cloneDir, worktreesRoot, discardLogger())
	ctx := context.Background()

	wt, err := p.Prepare(ctx, "o/r#1", "", "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "fix.txt"), []byte("a fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake, ghc := newGHFake(t, "main")
	fake.existingPRURL = "https://example.test/o/r/pull/9"
	fake.existingPRNumber = 9
	st := openStore(t)
	if err := st.UpsertBranch(ctx, store.Branch{
		Repository: "o/r", IssueID: "o/r#1", BaseBranch: "main",
		AgentBranch: wt.Branch, Status: "open",
	}); err != nil {
		t.Fatalf("seeding branch row: %v", err)
	}

	commits := &fakeCommitMessager{subject: "Fix bug", changelog: "Fixed the bug."}
	f := NewFinalizer(ghc, commits, st, discardLogger())

	result, err := f.Finalize(ctx, FinalizeInput{
		Job: baseJob("o/r#1"), Wt: wt,
		GitUserName: "Knight Bot", GitUserEmail: "bot@test.local",
		BotName: "Knight", BotEmail: "bot@knight.test",
	}, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	if len(fake.createPRCalls) != 0 {
		t.Fatalf("CreatePR called %d times, want 0 (existing PR found)", len(fake.createPRCalls))
	}
	if result.PRURL != "https://example.test/o/r/pull/9" {
		t.Errorf("PRURL = %q, want existing PR URL", result.PRURL)
	}

	// Two comments: the changelog on the PR, then the issue notification.
	if len(fake.comments) != 2 {
		t.Fatalf("got %d comments, want 2, got %+v", len(fake.comments), fake.comments)
	}
	if fake.comments[0].Body != "Fixed the bug." {
		t.Errorf("PR comment body = %q, want changelog", fake.comments[0].Body)
	}
	wantNotify := "Hey @alice! I've pushed updates to the existing PR: https://example.test/o/r/pull/9\n\n" +
		"<!-- knight -->\nCommit: `" + result.CommitSHA + "`"
	if fake.comments[1].Body != wantNotify {
		t.Errorf("notify comment = %q, want %q", fake.comments[1].Body, wantNotify)
	}
}
