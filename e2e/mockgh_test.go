//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file implements a mock GitHub REST API server backing the e2e
// scenarios. It exercises the real internal/gh client and internal/poller
// against httptest, including conditional-request (ETag/If-None-Match/304)
// and `since` query-param semantics for the three since-list endpoints the
// poller depends on: issues, issue comments, and PR review comments.

// ghUser is the local mirror of go-github's minimal user representation.
type ghUser struct {
	Login string `json:"login"`
}

// ghIssue mirrors the subset of github.Issue fields the client reads.
type ghIssue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	State     string    `json:"state"`
	User      ghUser    `json:"user"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ghComment mirrors both github.IssueComment and github.PullRequestComment
// (review comments); the two only differ in which of IssueURL /
// PullRequestURL is populated.
type ghComment struct {
	ID             int64     `json:"id"`
	Body           string    `json:"body"`
	User           ghUser    `json:"user"`
	HTMLURL        string    `json:"html_url"`
	IssueURL       string    `json:"issue_url,omitempty"`
	PullRequestURL string    `json:"pull_request_url,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ghPR mirrors the subset of github.PullRequest fields FindOpenPR/CreatePR
// need.
type ghPR struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Title   string `json:"title"`
	Head    struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// reactionCall records one reaction POST.
type reactionCall struct {
	Target string // "issue:<number>" or "comment:<id>"
	Emoji  string
}

// commentCall records one comment POST (issue or PR — same endpoint).
type commentCall struct {
	Number int
	Body   string
}

// prCreateCall records one PR-creation POST.
type prCreateCall struct {
	Title, Head, Base, Body string
}

// fixture is the mutable in-memory state backing the mock GitHub server. It
// is safe for concurrent use: the httptest server runs its handlers in
// goroutines, and tests mutate the fixture mid-run (e.g. appending a
// comment) from the test goroutine.
type fixture struct {
	mu sync.Mutex

	botLogin      string
	defaultBranch string

	issue          ghIssue
	issueComments  []ghComment
	reviewComments []ghComment
	prs            []ghPR
	nextPRNumber   int
	nextCommentID  int64

	reactions      []reactionCall
	postedComments []commentCall
	createPRCalls  []prCreateCall
}

func newFixture() *fixture {
	now := time.Now().Add(-time.Hour).UTC()
	return &fixture{
		botLogin:      "knight-bot",
		defaultBranch: "main",
		issue: ghIssue{
			Number:    7,
			Title:     "Add a greeting",
			Body:      "We need a friendly greeting file.",
			State:     "open",
			User:      ghUser{Login: "alice"},
			HTMLURL:   "https://example.test/acme/demo/issues/7",
			CreatedAt: now,
			UpdatedAt: now,
		},
		nextPRNumber:  100,
		nextCommentID: 1000,
	}
}

// addIssueComment appends a new triggering comment to issue #7 and returns
// its ID. Timestamps are set to "now" so the poller's since-cursor picks it
// up on the next cycle.
func (f *fixture) addIssueComment(body, author string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextCommentID
	f.nextCommentID++
	now := time.Now().UTC()
	f.issueComments = append(f.issueComments, ghComment{
		ID:        id,
		Body:      body,
		User:      ghUser{Login: author},
		HTMLURL:   fmt.Sprintf("https://example.test/acme/demo/issues/7#comment-%d", id),
		IssueURL:  "https://example.test/repos/acme/demo/issues/7",
		CreatedAt: now,
		UpdatedAt: now,
	})
	return id
}

func (f *fixture) reactionsSnapshot() []reactionCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]reactionCall, len(f.reactions))
	copy(out, f.reactions)
	return out
}

func (f *fixture) postedCommentsSnapshot() []commentCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]commentCall, len(f.postedComments))
	copy(out, f.postedComments)
	return out
}

func (f *fixture) createPRCallsSnapshot() []prCreateCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]prCreateCall, len(f.createPRCalls))
	copy(out, f.createPRCalls)
	return out
}

// newMockGitHubServer builds the httptest server and wires its mux to f.
// t.Errorf fires for any request path the real gh client should never send
// (keeps the mock honest about what internal/gh actually calls).
func newMockGitHubServer(t *testing.T, f *fixture) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		login := f.botLogin
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, ghUser{Login: login})
	})

	mux.HandleFunc("GET /rate_limit", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"resources":{"core":{"limit":5000,"remaining":4999,"reset":0}}}`)
	})

	mux.HandleFunc("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		branch := f.defaultBranch
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"default_branch": branch})
	})

	mux.HandleFunc("GET /repos/{owner}/{repo}/issues/{number}", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("number"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if n != f.issue.Number {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, f.issue)
	})

	// Since-list: issues (excludes PRs, but this fixture never has any).
	mux.HandleFunc("GET /repos/{owner}/{repo}/issues", func(w http.ResponseWriter, r *http.Request) {
		since := parseSince(r)
		f.mu.Lock()
		var items []ghIssue
		if !f.issue.UpdatedAt.Before(since) {
			items = []ghIssue{f.issue}
		}
		f.mu.Unlock()
		serveSinceList(w, r, items)
	})

	// Since-list: repo-wide issue comments.
	mux.HandleFunc("GET /repos/{owner}/{repo}/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		since := parseSince(r)
		f.mu.Lock()
		var items []ghComment
		for _, c := range f.issueComments {
			if !c.UpdatedAt.Before(since) {
				items = append(items, c)
			}
		}
		f.mu.Unlock()
		serveSinceList(w, r, items)
	})

	// Since-list: repo-wide PR review comments.
	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls/comments", func(w http.ResponseWriter, r *http.Request) {
		since := parseSince(r)
		f.mu.Lock()
		var items []ghComment
		for _, c := range f.reviewComments {
			if !c.UpdatedAt.Before(since) {
				items = append(items, c)
			}
		}
		f.mu.Unlock()
		serveSinceList(w, r, items)
	})

	mux.HandleFunc("POST /repos/{owner}/{repo}/issues/{number}/reactions", func(w http.ResponseWriter, r *http.Request) {
		n := r.PathValue("number")
		f.mu.Lock()
		f.reactions = append(f.reactions, reactionCall{Target: "issue:" + n, Emoji: readReactionContent(r)})
		f.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"id": 1})
	})

	mux.HandleFunc("POST /repos/{owner}/{repo}/issues/comments/{id}/reactions", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f.mu.Lock()
		f.reactions = append(f.reactions, reactionCall{Target: "comment:" + id, Emoji: readReactionContent(r)})
		f.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"id": 1})
	})

	mux.HandleFunc("POST /repos/{owner}/{repo}/issues/{number}/comments", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("number"))
		var body struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.postedComments = append(f.postedComments, commentCall{Number: n, Body: body.Body})
		f.mu.Unlock()
		writeJSON(w, http.StatusCreated, ghComment{ID: 1, Body: body.Body})
	})

	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls", func(w http.ResponseWriter, r *http.Request) {
		head := r.URL.Query().Get("head")
		var wantBranch string
		if idx := strings.Index(head, ":"); idx >= 0 {
			wantBranch = head[idx+1:]
		} else {
			wantBranch = head
		}
		f.mu.Lock()
		var out []ghPR
		for _, pr := range f.prs {
			if wantBranch == "" || pr.Head.Ref == wantBranch {
				out = append(out, pr)
			}
		}
		f.mu.Unlock()
		if out == nil {
			out = []ghPR{}
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("POST /repos/{owner}/{repo}/pulls", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Title, Head, Base, Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)

		f.mu.Lock()
		f.createPRCalls = append(f.createPRCalls, prCreateCall(body))
		num := f.nextPRNumber
		f.nextPRNumber++
		pr := ghPR{Number: num, HTMLURL: fmt.Sprintf("https://example.test/acme/demo/pull/%d", num), State: "open", Title: body.Title}
		pr.Head.Ref = body.Head
		pr.Base.Ref = body.Base
		f.prs = append(f.prs, pr)
		f.mu.Unlock()

		writeJSON(w, http.StatusCreated, pr)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected gh request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// parseSince reads the `since` query parameter as RFC3339, defaulting to
// the zero time (matches everything) when absent or unparseable.
func parseSince(r *http.Request) time.Time {
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

// serveSinceList implements the shared ETag/If-None-Match/304 contract for
// the three since-list endpoints: the ETag is a hash of the (already
// since-filtered) response body, so an unchanged result for the same query
// yields a stable ETag and a real 304 on the next conditional request.
func serveSinceList[T any](w http.ResponseWriter, r *http.Request, items []T) {
	if items == nil {
		items = []T{}
	}
	body, err := json.Marshal(items)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`

	w.Header().Set("ETag", etag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readReactionContent extracts the "content" field from a reaction POST
// body (e.g. "eyes"); the mock doesn't validate it, only records it for
// assertions.
func readReactionContent(r *http.Request) string {
	var body struct {
		Content string `json:"content"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Content
}
