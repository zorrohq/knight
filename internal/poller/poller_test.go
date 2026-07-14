package poller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/store"
)

// --- test scaffolding --------------------------------------------------

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "knight.db"), discardLogger())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// mockGitHub is a hand-written fake of the GitHub REST endpoints the
// poller touches, dispatched by path. Each stream handler defaults to
// "no items, fresh etag" so tests only need to set the handlers relevant
// to what they're exercising.
type mockGitHub struct {
	login         string
	rateRemaining int

	issuesFn   http.HandlerFunc
	commentsFn http.HandlerFunc
	reviewFn   http.HandlerFunc
	issueFn    func(number int) (gh.Issue, bool) // GetIssue; ok=false -> 404
}

func newMockGitHub() *mockGitHub {
	return &mockGitHub{login: "knight-bot", rateRemaining: 5000}
}

func (m *mockGitHub) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"login":%q}`, m.login)
	})
	mux.HandleFunc("/rate_limit", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"resources":{"core":{"limit":5000,"remaining":%d,"reset":%d}}}`,
			m.rateRemaining, time.Now().Add(time.Hour).Unix())
	})
	mux.HandleFunc("/repos/o/r/issues", func(w http.ResponseWriter, r *http.Request) {
		if m.issuesFn != nil {
			m.issuesFn(w, r)
			return
		}
		w.Header().Set("ETag", `"issues-etag"`)
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("/repos/o/r/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		if m.commentsFn != nil {
			m.commentsFn(w, r)
			return
		}
		w.Header().Set("ETag", `"comments-etag"`)
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("/repos/o/r/pulls/comments", func(w http.ResponseWriter, r *http.Request) {
		if m.reviewFn != nil {
			m.reviewFn(w, r)
			return
		}
		w.Header().Set("ETag", `"review-etag"`)
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("/repos/o/r/issues/", func(w http.ResponseWriter, r *http.Request) {
		// GetIssue single-issue endpoint: /repos/o/r/issues/<number>.
		// (Distinct from the list endpoint registered above at the exact
		// "/repos/o/r/issues" path.)
		var number int
		if _, err := fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/"), "%d", &number); err != nil {
			http.NotFound(w, r)
			return
		}
		if m.issueFn == nil {
			http.NotFound(w, r)
			return
		}
		issue, ok := m.issueFn(number)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number":     issue.Number,
			"title":      issue.Title,
			"body":       issue.Body,
			"state":      issue.State,
			"user":       map[string]string{"login": issue.User},
			"created_at": issue.CreatedAt,
			"updated_at": issue.UpdatedAt,
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// newEnv wires a Poller against a fresh mock GitHub server and a fresh
// store, with poll_state pre-seeded at `since` for all three streams so
// tests can skip the "first poll ever" bootstrap and go straight to
// exercising Poll's item-processing logic.
func newEnv(t *testing.T, m *mockGitHub, keyword string, since time.Time) (*Poller, *store.Store) {
	t.Helper()
	srv := m.server(t)
	ghc := gh.New("test-token", discardLogger(), gh.WithBaseURL(srv.URL))
	st := newTestStore(t)

	ctx := context.Background()
	cursor := timeToCursor(since)
	for _, stream := range []string{"issues", "comments", "review_comments"} {
		if err := st.SetPollState(ctx, "o/r", stream, "", cursor); err != nil {
			t.Fatalf("seeding poll state for %s: %v", stream, err)
		}
	}

	p := New(ghc, st, "o/r", keyword, discardLogger())
	return p, st
}

func issueJSON(number int, title, body, user string, createdAt, updatedAt time.Time) string {
	return fmt.Sprintf(`{"number":%d,"title":%q,"body":%q,"state":"open",
		"user":{"login":%q},"created_at":%q,"updated_at":%q}`,
		number, title, body, user, createdAt.UTC().Format(time.RFC3339), updatedAt.UTC().Format(time.RFC3339))
}

func commentJSON(id int64, body, user, issueURL string, createdAt, updatedAt time.Time) string {
	return fmt.Sprintf(`{"id":%d,"body":%q,"user":{"login":%q},"issue_url":%q,
		"created_at":%q,"updated_at":%q}`,
		id, body, user, issueURL, createdAt.UTC().Format(time.RFC3339), updatedAt.UTC().Format(time.RFC3339))
}

func reviewCommentJSON(id int64, body, user, prURL string, createdAt, updatedAt time.Time) string {
	return fmt.Sprintf(`{"id":%d,"body":%q,"user":{"login":%q},"pull_request_url":%q,
		"created_at":%q,"updated_at":%q}`,
		id, body, user, prURL, createdAt.UTC().Format(time.RFC3339), updatedAt.UTC().Format(time.RFC3339))
}

func jsonArrayHandler(etag string, items ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
	}
}

// --- tests ---------------------------------------------------------------

func TestFirstPollEverSetsCursorAndEmitsNothing(t *testing.T) {
	m := newMockGitHub()
	srv := m.server(t)
	ghc := gh.New("test-token", discardLogger(), gh.WithBaseURL(srv.URL))
	st := newTestStore(t)
	p := New(ghc, st, "o/r", "knight", discardLogger())

	before := time.Now()
	events, err := p.Poll(context.Background())
	after := time.Now()
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("first poll ever: got %d events, want 0", len(events))
	}

	for _, stream := range []string{"issues", "comments", "review_comments"} {
		etag, cursor, err := st.GetPollState(context.Background(), "o/r", stream)
		if err != nil {
			t.Fatalf("GetPollState(%s): %v", stream, err)
		}
		if etag != "" {
			t.Errorf("%s: etag = %q, want empty on first poll", stream, etag)
		}
		got, err := cursorToTime(cursor)
		if err != nil {
			t.Fatalf("%s: cursor %q did not parse: %v", stream, cursor, err)
		}
		if got.Before(before.Add(-time.Second)) || got.After(after.Add(time.Second)) {
			t.Errorf("%s: cursor %v not within poll window [%v, %v]", stream, got, before, after)
		}
	}
}

func TestKeywordMatchCaseInsensitiveAndAbsent(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)
	updated := created

	cases := []struct {
		name    string
		keyword string
		title   string
		body    string
		want    bool
	}{
		{"exact case match in title", "knight", "please KNIGHT fix this", "", true},
		{"different case match in body", "Knight", "bug report", "knight please help", true},
		{"no match", "knight", "unrelated issue", "nothing to see here", false},
		{"empty keyword matches everything", "", "any title", "any body", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockGitHub()
			m.issuesFn = jsonArrayHandler(`"e1"`, issueJSON(1, tc.title, tc.body, "someone-else", created, updated))
			p, _ := newEnv(t, m, tc.keyword, since)

			events, err := p.Poll(context.Background())
			if err != nil {
				t.Fatalf("Poll: %v", err)
			}
			got := len(events) == 1
			if got != tc.want {
				t.Fatalf("matched = %v, want %v (events: %+v)", got, tc.want, events)
			}
		})
	}
}

func TestSelfAuthoredIssueSkipped(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)

	m := newMockGitHub()
	m.login = "knight-bot"
	m.issuesFn = jsonArrayHandler(`"e1"`, issueJSON(1, "knight please fix", "body", "knight-bot", created, created))
	p, _ := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("self-authored issue: got %d events, want 0: %+v", len(events), events)
	}
}

func TestKnightMarkerCommentSkipped(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)

	m := newMockGitHub()
	m.commentsFn = jsonArrayHandler(`"e1"`,
		commentJSON(1, "knight <!-- knight:job-42 --> already handled", "alice", "https://api.example.test/repos/o/r/issues/9", created, created))
	p, _ := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("knight-marker comment: got %d events, want 0: %+v", len(events), events)
	}
}

func TestOpenedVsEditedKind(t *testing.T) {
	since := time.Now().Add(-time.Hour)

	cases := []struct {
		name     string
		delta    time.Duration
		wantKind core.EventKind
	}{
		{"updated within 5s of creation is opened", 2 * time.Second, core.EventIssueOpened},
		{"updated well after creation is edited", time.Hour, core.EventIssueEdited},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			created := since.Add(time.Minute)
			updated := created.Add(tc.delta)

			m := newMockGitHub()
			m.issuesFn = jsonArrayHandler(`"e1"`, issueJSON(1, "knight do it", "body", "alice", created, updated))
			p, _ := newEnv(t, m, "knight", since)

			events, err := p.Poll(context.Background())
			if err != nil {
				t.Fatalf("Poll: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("got %d events, want 1", len(events))
			}
			if events[0].Kind != tc.wantKind {
				t.Errorf("Kind = %s, want %s", events[0].Kind, tc.wantKind)
			}
		})
	}
}

func TestLabelBumpNoRetriggerVsBodyEditRetrigger(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)

	m := newMockGitHub()
	title, body := "knight do it", "original body"
	firstUpdated := created.Add(2 * time.Hour)
	m.issuesFn = jsonArrayHandler(`"e1"`, issueJSON(1, title, body, "alice", created, firstUpdated))
	p, st := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("first poll: got %d events, want 1", len(events))
	}

	// Label bump: same title/body, only UpdatedAt (and hence the poll
	// cursor's source) moves. Re-seed the cursor before firstUpdated so
	// the item is listed again, simulating GitHub returning it because
	// something about it changed.
	labelBumpUpdated := firstUpdated.Add(time.Hour)
	m.issuesFn = jsonArrayHandler(`"e2"`, issueJSON(1, title, body, "alice", created, labelBumpUpdated))
	reseedCursor(t, st, since)

	events, err = p.Poll(context.Background())
	if err != nil {
		t.Fatalf("label-bump poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("label bump: got %d events, want 0 (same content hash): %+v", len(events), events)
	}

	// Body edit: content hash changes, so it must retrigger.
	bodyEditUpdated := labelBumpUpdated.Add(time.Hour)
	m.issuesFn = jsonArrayHandler(`"e3"`, issueJSON(1, title, "edited body", "alice", created, bodyEditUpdated))
	reseedCursor(t, st, since)

	events, err = p.Poll(context.Background())
	if err != nil {
		t.Fatalf("body-edit poll: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("body edit: got %d events, want 1 (different content hash): %+v", len(events), events)
	}
}

func reseedCursor(t *testing.T, st *store.Store, since time.Time) {
	t.Helper()
	ctx := context.Background()
	for _, stream := range []string{"issues", "comments", "review_comments"} {
		etag, _, err := st.GetPollState(ctx, "o/r", stream)
		if err != nil {
			t.Fatalf("GetPollState(%s): %v", stream, err)
		}
		if err := st.SetPollState(ctx, "o/r", stream, etag, timeToCursor(since)); err != nil {
			t.Fatalf("SetPollState(%s): %v", stream, err)
		}
	}
}

func TestOverlapDedupAbsorbsReappearance(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)
	updated := created

	m := newMockGitHub()
	m.issuesFn = jsonArrayHandler(`"e1"`, issueJSON(1, "knight do it", "body", "alice", created, updated))
	p, st := newEnv(t, m, "knight", since)

	first, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("first poll: got %d events, want 1", len(first))
	}

	// The next cursor is max(UpdatedAt) - 60s, which re-lists the same
	// item (this is the 60s overlap window). It must not re-emit because
	// MarkEventSeen already recorded the key.
	_, cursor, err := st.GetPollState(context.Background(), "o/r", "issues")
	if err != nil {
		t.Fatalf("GetPollState: %v", err)
	}
	gotCursor, err := cursorToTime(cursor)
	if err != nil {
		t.Fatalf("parsing cursor: %v", err)
	}
	wantCursor := updated.Add(-overlap)
	if gotCursor.UTC().Truncate(time.Second) != wantCursor.UTC().Truncate(time.Second) {
		t.Fatalf("cursor = %v, want %v (updated - overlap)", gotCursor, wantCursor)
	}

	second, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("second poll: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("second poll (overlap re-list): got %d events, want 0 (dedup)", len(second))
	}
}

func Test304EtagRoundTrip(t *testing.T) {
	since := time.Now().Add(-time.Hour)

	m := newMockGitHub()
	m.issuesFn = func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}
	p, st := newEnv(t, m, "knight", since)

	oldEtag, oldCursor, err := st.GetPollState(context.Background(), "o/r", "issues")
	if err != nil {
		t.Fatalf("GetPollState before: %v", err)
	}

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("304: got %d events, want 0", len(events))
	}

	newEtag, newCursor, err := st.GetPollState(context.Background(), "o/r", "issues")
	if err != nil {
		t.Fatalf("GetPollState after: %v", err)
	}
	if newEtag != oldEtag {
		t.Errorf("etag after 304 = %q, want unchanged old etag %q", newEtag, oldEtag)
	}
	if newCursor != oldCursor {
		t.Errorf("cursor after 304 = %q, want unchanged old cursor %q", newCursor, oldCursor)
	}
}

func TestOneStreamFailurePartialSuccess(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)

	m := newMockGitHub()
	m.issuesFn = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}
	m.commentsFn = jsonArrayHandler(`"e1"`,
		commentJSON(1, "knight please help", "alice", "https://api.example.test/repos/o/r/issues/9", created, created))
	m.issueFn = func(number int) (gh.Issue, bool) {
		if number == 9 {
			return gh.Issue{Number: 9, Title: "some issue", Body: "issue body"}, true
		}
		return gh.Issue{}, false
	}
	p, _ := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v (want no error, issues stream failure alone shouldn't fail Poll)", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1 from the surviving comments stream", len(events))
	}
	if events[0].Kind != core.EventIssueComment {
		t.Errorf("Kind = %s, want %s", events[0].Kind, core.EventIssueComment)
	}
}

func TestAllStreamsFailingReturnsError(t *testing.T) {
	since := time.Now().Add(-time.Hour)

	m := newMockGitHub()
	fail := func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}
	m.issuesFn, m.commentsFn, m.reviewFn = fail, fail, fail
	p, _ := newEnv(t, m, "knight", since)

	_, err := p.Poll(context.Background())
	if err == nil {
		t.Fatal("Poll: want error when all three streams fail, got nil")
	}
}

func TestReviewCommentMapping(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	created := since.Add(time.Minute)

	m := newMockGitHub()
	m.reviewFn = jsonArrayHandler(`"e1"`,
		reviewCommentJSON(55, "knight please address this nit", "carol", "https://api.example.test/repos/o/r/pulls/12", created, created))
	m.issueFn = func(number int) (gh.Issue, bool) {
		if number == 12 {
			return gh.Issue{Number: 12, Title: "pr title", Body: "pr body"}, true
		}
		return gh.Issue{}, false
	}
	p, _ := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	ev := events[0]
	if ev.Kind != core.EventPRReviewComment {
		t.Errorf("Kind = %s, want %s", ev.Kind, core.EventPRReviewComment)
	}
	if ev.Key != "rcomment:55" {
		t.Errorf("Key = %q, want %q", ev.Key, "rcomment:55")
	}
	if ev.IssueNumber != 12 {
		t.Errorf("IssueNumber = %d, want 12", ev.IssueNumber)
	}
	if ev.IssueTitle != "pr title" || ev.IssueBody != "pr body" {
		t.Errorf("issue context = %q/%q, want %q/%q", ev.IssueTitle, ev.IssueBody, "pr title", "pr body")
	}
	if ev.CommentID != 55 || ev.Author != "carol" {
		t.Errorf("CommentID/Author = %d/%q, want 55/carol", ev.CommentID, ev.Author)
	}
}

func TestCommentCreatedOnlySkipsOldEdits(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	// Created well before the cursor, but updated after it (an edit to an
	// old comment) — must NOT trigger.
	created := since.Add(-time.Hour)
	updated := since.Add(time.Minute)

	m := newMockGitHub()
	m.commentsFn = jsonArrayHandler(`"e1"`,
		commentJSON(1, "knight please help", "alice", "https://api.example.test/repos/o/r/issues/9", created, updated))
	p, _ := newEnv(t, m, "knight", since)

	events, err := p.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("edited old comment: got %d events, want 0", len(events))
	}
}

// --- helper function tests ------------------------------------------------

func TestExtractInstructions(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		keyword string
		want    string
	}{
		{"strips first case-insensitive occurrence", "please KNIGHT fix the bug", "knight", "please  fix the bug"},
		{"only first occurrence stripped", "knight knight do it", "knight", "knight do it"},
		{"keyword absent leaves body trimmed", "  just do it  ", "knight", "just do it"},
		{"empty keyword only trims", "  do it  ", "", "do it"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractInstructions(tc.body, tc.keyword)
			if got != tc.want {
				t.Errorf("ExtractInstructions(%q, %q) = %q, want %q", tc.body, tc.keyword, got, tc.want)
			}
		})
	}
}

func TestBuildIssueContext(t *testing.T) {
	got := BuildIssueContext("Fix the bug", "It crashes on startup.")
	want := "## Fix the bug\n\nIt crashes on startup."
	if got != want {
		t.Errorf("BuildIssueContext = %q, want %q", got, want)
	}

	got = BuildIssueContext("No body issue", "")
	want = "## No body issue"
	if got != want {
		t.Errorf("BuildIssueContext with empty body = %q, want %q", got, want)
	}
}

func TestEventToJob(t *testing.T) {
	occurred := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name             string
		ev               core.Event
		wantInstructions string
		wantContext      string
	}{
		{
			name: "issue_opened uses issue body for instructions, empty context body",
			ev: core.Event{
				Key: "issue:1:abc", Repo: "o/r", Kind: core.EventIssueOpened,
				IssueNumber: 1, IssueTitle: "Bug", IssueBody: "knight fix the crash",
				Author: "alice", OccurredAt: occurred,
			},
			wantInstructions: "fix the crash",
			wantContext:      "## Bug",
		},
		{
			name: "issue_edited uses issue body for instructions, empty context body",
			ev: core.Event{
				Key: "issue:1:def", Repo: "o/r", Kind: core.EventIssueEdited,
				IssueNumber: 1, IssueTitle: "Bug", IssueBody: "knight fix it again",
				Author: "alice", OccurredAt: occurred,
			},
			wantInstructions: "fix it again",
			wantContext:      "## Bug",
		},
		{
			name: "issue_comment uses comment body for instructions, issue body in context",
			ev: core.Event{
				Key: "comment:9", Repo: "o/r", Kind: core.EventIssueComment,
				IssueNumber: 2, IssueTitle: "Feature request", IssueBody: "original issue body",
				CommentID: 9, CommentBody: "knight add this", Author: "bob", OccurredAt: occurred,
			},
			wantInstructions: "add this",
			wantContext:      "## Feature request\n\noriginal issue body",
		},
		{
			name: "pr_review_comment uses comment body for instructions, issue body in context",
			ev: core.Event{
				Key: "rcomment:12", Repo: "o/r", Kind: core.EventPRReviewComment,
				IssueNumber: 3, IssueTitle: "PR title", IssueBody: "pr body",
				CommentID: 12, CommentBody: "knight nit: fix this line", Author: "carol", OccurredAt: occurred,
			},
			wantInstructions: "nit: fix this line",
			wantContext:      "## PR title\n\npr body",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := EventToJob(tc.ev, "knight", 3)

			if job.Instructions != tc.wantInstructions {
				t.Errorf("Instructions = %q, want %q", job.Instructions, tc.wantInstructions)
			}
			if job.IssueContext != tc.wantContext {
				t.Errorf("IssueContext = %q, want %q", job.IssueContext, tc.wantContext)
			}
			if job.Repo != tc.ev.Repo {
				t.Errorf("Repo = %q, want %q", job.Repo, tc.ev.Repo)
			}
			if job.IssueNumber != tc.ev.IssueNumber {
				t.Errorf("IssueNumber = %d, want %d", job.IssueNumber, tc.ev.IssueNumber)
			}
			wantIssueID := fmt.Sprintf("%s#%d", tc.ev.Repo, tc.ev.IssueNumber)
			if job.IssueID != wantIssueID {
				t.Errorf("IssueID = %q, want %q", job.IssueID, wantIssueID)
			}
			if job.Kind != tc.ev.Kind {
				t.Errorf("Kind = %s, want %s", job.Kind, tc.ev.Kind)
			}
			if job.EventKey != tc.ev.Key {
				t.Errorf("EventKey = %q, want %q", job.EventKey, tc.ev.Key)
			}
			if job.CommentID != tc.ev.CommentID {
				t.Errorf("CommentID = %d, want %d", job.CommentID, tc.ev.CommentID)
			}
			if job.Author != tc.ev.Author {
				t.Errorf("Author = %q, want %q", job.Author, tc.ev.Author)
			}
			if job.Mode != core.ModeUnresolved {
				t.Errorf("Mode = %q, want unresolved", job.Mode)
			}
			if job.Status != core.StatusPending {
				t.Errorf("Status = %s, want %s", job.Status, core.StatusPending)
			}
			if job.MaxAttempts != 3 {
				t.Errorf("MaxAttempts = %d, want 3", job.MaxAttempts)
			}
			if job.ID == "" || job.TraceID == "" {
				t.Error("ID/TraceID must be non-empty")
			}
		})
	}
}
