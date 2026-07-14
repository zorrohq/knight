package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/prnsh/knight/internal/core"
)

func testResolveFunc(provider, model, apiKey string, temperature float64) ResolveFunc {
	return func(repo string) (string, string, string, float64) {
		return provider, model, apiKey, temperature
	}
}

func testJob() core.Job {
	return core.Job{
		ID:      "job-1",
		Repo:    "acme/widgets",
		Kind:    core.EventIssueComment,
		IssueID: "acme/widgets#42",
	}
}

func TestGenerateBoth_HappyPath(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"commit\":\"Fix the widget bug\",\"changelog\":\"- Fixed the bug\\n- Added a test\"}"}}]}`))
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	subject, changelog := svc.GenerateBoth(context.Background(), testJob(), "diff --git a/x b/x\n+hello\n")
	if subject != "Fix the widget bug" {
		t.Errorf("subject = %q", subject)
	}
	if changelog != "- Fixed the bug\n- Added a test" {
		t.Errorf("changelog = %q", changelog)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
}

func TestGenerateBoth_FencedResponseTolerated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := "```json\n{\"commit\":\"Add feature X\",\"changelog\":\"- did a thing\"}\n```"
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": content}},
			},
		})
		w.WriteHeader(http.StatusOK)
		w.Write(payload)
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	subject, changelog := svc.GenerateBoth(context.Background(), testJob(), "some diff")
	if subject != "Add feature X" {
		t.Errorf("subject = %q", subject)
	}
	if changelog != "- did a thing" {
		t.Errorf("changelog = %q", changelog)
	}
}

func TestGenerateBoth_MalformedJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"not json at all"}}]}`))
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	job := testJob()
	subject, changelog := svc.GenerateBoth(context.Background(), job, "some diff")
	wantSubject := "Apply " + string(job.Kind) + " changes for " + job.IssueID
	if subject != wantSubject {
		t.Errorf("subject = %q, want %q", subject, wantSubject)
	}
	if changelog != "- Automated changes by Knight." {
		t.Errorf("changelog = %q", changelog)
	}
}

func TestGenerateBoth_EmptyDiffNoHTTPCall(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"commit\":\"x\",\"changelog\":\"- y\"}"}}]}`))
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	job := testJob()
	subject, changelog := svc.GenerateBoth(context.Background(), job, "")
	wantSubject := "Apply " + string(job.Kind) + " changes for " + job.IssueID
	if subject != wantSubject {
		t.Errorf("subject = %q, want %q", subject, wantSubject)
	}
	if changelog != "- Automated changes by Knight." {
		t.Errorf("changelog = %q", changelog)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("calls = %d, want 0", got)
	}
}

func TestGenerateBoth_NoModelConfiguredFallback(t *testing.T) {
	llmClient := New(testLogger())
	svc := NewCommitMessageService(llmClient, testResolveFunc("", "", "", 0), testLogger())

	job := testJob()
	subject, changelog := svc.GenerateBoth(context.Background(), job, "some diff")
	wantSubject := "Apply " + string(job.Kind) + " changes for " + job.IssueID
	if subject != wantSubject {
		t.Errorf("subject = %q, want %q", subject, wantSubject)
	}
	if changelog != "- Automated changes by Knight." {
		t.Errorf("changelog = %q", changelog)
	}
}

func TestGenerateBoth_CacheHit(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"commit\":\"Fix thing\",\"changelog\":\"- fixed\"}"}}]}`))
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	job := testJob()
	diff := "diff --git a/x b/x\n+same diff\n"

	s1, c1 := svc.GenerateBoth(context.Background(), job, diff)
	s2, c2 := svc.GenerateBoth(context.Background(), job, diff)

	if s1 != s2 || c1 != c2 {
		t.Errorf("cache mismatch: (%q,%q) vs (%q,%q)", s1, c1, s2, c2)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d, want 1 (cache should prevent 2nd HTTP call)", got)
	}
}

func TestGenerateBoth_ListChangelogJoined(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"commit":"Refactor stuff","changelog":["- item one","- item two","- item three"]}`
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": content}},
			},
		})
		w.WriteHeader(http.StatusOK)
		w.Write(payload)
	}))
	defer srv.Close()

	llmClient := New(testLogger(), WithBaseURL("openai", srv.URL))
	svc := NewCommitMessageService(llmClient, testResolveFunc("openai", "gpt-5", "sk", 0), testLogger())

	subject, changelog := svc.GenerateBoth(context.Background(), testJob(), "some diff")
	if subject != "Refactor stuff" {
		t.Errorf("subject = %q", subject)
	}
	want := "- item one\n- item two\n- item three"
	if changelog != want {
		t.Errorf("changelog = %q, want %q", changelog, want)
	}
}
