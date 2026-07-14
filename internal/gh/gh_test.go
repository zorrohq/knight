package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New("test-token", discardLogger(), WithBaseURL(srv.URL))
}

// requestCounter wraps a handler and counts requests.
type requestCounter struct {
	mu    sync.Mutex
	count int
	next  http.Handler
}

func (rc *requestCounter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	rc.count++
	rc.mu.Unlock()
	rc.next.ServeHTTP(w, r)
}

func (rc *requestCounter) Count() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.count
}

const issueJSON = `{"number":1,"title":"fix bug","body":"details","state":"open",
	"user":{"login":"alice"},"html_url":"https://example.test/o/r/issues/1",
	"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`

// --- Conditional request flow -----------------------------------------------

func TestListIssuesSinceConditionalFlow(t *testing.T) {
	const etag = `W/"deadbeef"`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		for param, want := range map[string]string{
			"state": "all", "sort": "updated", "direction": "asc", "per_page": "100",
		} {
			if got := q.Get(param); got != want {
				t.Errorf("query %s = %q, want %q", param, got, want)
			}
		}
		if q.Get("since") == "" {
			t.Error("since query param missing")
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		fmt.Fprintf(w, "[%s]", issueJSON)
	})
	c := newTestClient(t, handler)

	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	issues, newETag, notModified, err := c.ListIssuesSince(context.Background(), "o", "r", since, "")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if notModified {
		t.Fatal("first call: notModified = true, want false")
	}
	if newETag != etag {
		t.Fatalf("first call: etag = %q, want %q", newETag, etag)
	}
	if len(issues) != 1 {
		t.Fatalf("first call: got %d issues, want 1", len(issues))
	}
	got := issues[0]
	if got.Number != 1 || got.Title != "fix bug" || got.Body != "details" ||
		got.State != "open" || got.User != "alice" || got.IsPR ||
		got.HTMLURL != "https://example.test/o/r/issues/1" {
		t.Fatalf("unexpected issue mapping: %+v", got)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("timestamps not mapped: %+v", got)
	}

	issues, newETag, notModified, err = c.ListIssuesSince(context.Background(), "o", "r", since, etag)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !notModified {
		t.Fatal("second call: notModified = false, want true")
	}
	if len(issues) != 0 || newETag != "" {
		t.Fatalf("second call: want zero returns, got %d issues, etag %q", len(issues), newETag)
	}
}

func TestListIssueCommentsSinceConditionalFlow(t *testing.T) {
	const etag = `W/"cafe"`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/comments" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		fmt.Fprint(w, `[{"id":77,"body":"@knight do it","user":{"login":"bob"},
			"html_url":"https://example.test/o/r/issues/1#issuecomment-77",
			"issue_url":"https://api.example.test/repos/o/r/issues/1",
			"created_at":"2026-01-03T00:00:00Z","updated_at":"2026-01-03T00:00:00Z"}]`)
	})
	c := newTestClient(t, handler)

	comments, newETag, notModified, err := c.ListIssueCommentsSince(context.Background(), "o", "r", time.Now(), "")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if notModified || newETag != etag || len(comments) != 1 {
		t.Fatalf("first call: notModified=%v etag=%q n=%d", notModified, newETag, len(comments))
	}
	cm := comments[0]
	if cm.CommentID != 77 || cm.Body != "@knight do it" || cm.User != "bob" ||
		cm.IssueURL != "https://api.example.test/repos/o/r/issues/1" {
		t.Fatalf("unexpected comment mapping: %+v", cm)
	}

	_, _, notModified, err = c.ListIssueCommentsSince(context.Background(), "o", "r", time.Now(), etag)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !notModified {
		t.Fatal("second call: notModified = false, want true")
	}
}

func TestListReviewCommentsSinceConditionalFlow(t *testing.T) {
	const etag = `W/"beef"`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/comments" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		fmt.Fprint(w, `[{"id":88,"body":"nit","user":{"login":"carol"},
			"html_url":"https://example.test/o/r/pull/2#discussion_r88",
			"pull_request_url":"https://api.example.test/repos/o/r/pulls/2",
			"created_at":"2026-01-04T00:00:00Z","updated_at":"2026-01-04T00:00:00Z"}]`)
	})
	c := newTestClient(t, handler)

	comments, newETag, notModified, err := c.ListReviewCommentsSince(context.Background(), "o", "r", time.Now(), "")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if notModified || newETag != etag || len(comments) != 1 {
		t.Fatalf("first call: notModified=%v etag=%q n=%d", notModified, newETag, len(comments))
	}
	rc := comments[0]
	if rc.CommentID != 88 || rc.Body != "nit" || rc.User != "carol" ||
		rc.PullRequestURL != "https://api.example.test/repos/o/r/pulls/2" {
		t.Fatalf("unexpected review comment mapping: %+v", rc)
	}

	_, _, notModified, err = c.ListReviewCommentsSince(context.Background(), "o", "r", time.Now(), etag)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !notModified {
		t.Fatal("second call: notModified = false, want true")
	}
}

// --- Pagination --------------------------------------------------------------

func TestPaginationFollowedAcrossTwoPages(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	var srvURL string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		page := r.URL.Query().Get("page")
		switch page {
		case "", "1":
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues?page=2>; rel="next", <%s/repos/o/r/issues?page=2>; rel="last"`, srvURL, srvURL))
			fmt.Fprint(w, `[{"number":1,"title":"a"},{"number":2,"title":"b"}]`)
		case "2":
			fmt.Fprint(w, `[{"number":3,"title":"c"}]`)
		default:
			t.Errorf("unexpected page %q", page)
			fmt.Fprint(w, `[]`)
		}
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	srvURL = srv.URL
	c := New("t", discardLogger(), WithBaseURL(srv.URL))

	issues, _, _, err := c.ListIssuesSince(context.Background(), "o", "r", time.Now(), "")
	if err != nil {
		t.Fatalf("ListIssuesSince: %v", err)
	}
	if len(issues) != 3 {
		t.Fatalf("got %d issues, want 3", len(issues))
	}
	if requests != 2 {
		t.Fatalf("server saw %d requests, want 2", requests)
	}
	if issues[2].Number != 3 {
		t.Fatalf("page order wrong: %+v", issues)
	}
}

func TestPaginationCappedAtFivePages(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	var srvURL string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		// Always advertise another page.
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues?page=%d>; rel="next"`, srvURL, n+1))
		fmt.Fprintf(w, `[{"number":%d,"title":"x"}]`, n)
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	srvURL = srv.URL
	c := New("t", discardLogger(), WithBaseURL(srv.URL))

	issues, _, _, err := c.ListIssuesSince(context.Background(), "o", "r", time.Now(), "")
	if err != nil {
		t.Fatalf("ListIssuesSince: %v", err)
	}
	if requests != 5 {
		t.Fatalf("server saw %d requests, want 5 (pagination cap)", requests)
	}
	if len(issues) != 5 {
		t.Fatalf("got %d issues, want 5", len(issues))
	}
}

// --- PR filtering ------------------------------------------------------------

func TestListIssuesSinceFiltersOutPRs(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"number":1,"title":"real issue"},
			{"number":2,"title":"a PR","pull_request":{"url":"https://api.example.test/repos/o/r/pulls/2"}},
			{"number":3,"title":"another issue"}
		]`)
	})
	c := newTestClient(t, handler)

	issues, _, _, err := c.ListIssuesSince(context.Background(), "o", "r", time.Now(), "")
	if err != nil {
		t.Fatalf("ListIssuesSince: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("got %d issues, want 2 (PR filtered)", len(issues))
	}
	for _, is := range issues {
		if is.Number == 2 {
			t.Fatal("PR (number 2) was not filtered out")
		}
		if is.IsPR {
			t.Fatalf("issue %d has IsPR = true", is.Number)
		}
	}
}

// --- Retry transport ----------------------------------------------------------

// newRetryTransport builds a retryTransport with recorded, non-sleeping waits.
func newRetryTransport(next http.RoundTripper) (*retryTransport, *[]time.Duration) {
	delays := &[]time.Duration{}
	rt := &retryTransport{
		next:       next,
		maxRetries: 3,
		baseDelay:  time.Second,
		logger:     discardLogger(),
		sleep: func(_ context.Context, d time.Duration) error {
			*delays = append(*delays, d)
			return nil
		},
	}
	return rt, delays
}

func TestRetryGetSucceedsAfterTwo500s(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)

	rt, delays := newRetryTransport(http.DefaultTransport)
	client := &http.Client{Transport: rt}

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if attempts != 3 {
		t.Fatalf("server saw %d attempts, want 3", attempts)
	}
	// Exponential backoff with jitter: 1s and 2s bases, jitter adds up to 50%.
	if len(*delays) != 2 {
		t.Fatalf("recorded %d delays, want 2", len(*delays))
	}
	if d := (*delays)[0]; d < time.Second || d > 1500*time.Millisecond {
		t.Fatalf("first backoff %v outside [1s, 1.5s]", d)
	}
	if d := (*delays)[1]; d < 2*time.Second || d > 3*time.Second {
		t.Fatalf("second backoff %v outside [2s, 3s]", d)
	}
}

func TestRetry429HonorsRetryAfter(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(srv.Close)

	rt, delays := newRetryTransport(http.DefaultTransport)
	client := &http.Client{Transport: rt}

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if attempts != 2 {
		t.Fatalf("server saw %d attempts, want 2", attempts)
	}
	if len(*delays) != 1 || (*delays)[0] != 7*time.Second {
		t.Fatalf("delays = %v, want exactly [7s] from Retry-After", *delays)
	}
}

func TestRetryPostNotRetriedAfter500(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	rt, delays := newRetryTransport(http.DefaultTransport)
	client := &http.Client{Transport: rt}

	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if attempts != 1 {
		t.Fatalf("server saw %d attempts, want exactly 1 (no mutating retry after 5xx)", attempts)
	}
	if len(*delays) != 0 {
		t.Fatalf("delays = %v, want none", *delays)
	}
}

func TestRetryPostRetriedOn429(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"k":"v"}` {
			t.Errorf("retried POST body = %q, want original body", body)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)

	rt, _ := newRetryTransport(http.DefaultTransport)
	client := &http.Client{Transport: rt}

	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{"k":"v"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if attempts != 2 {
		t.Fatalf("server saw %d attempts, want 2 (mutating retry allowed on 429)", attempts)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRetryPostRetriedOnTransportError(t *testing.T) {
	attempts := 0
	next := rtFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			// Transport error: no response ever received → safe to retry
			// even a mutating request.
			return nil, errors.New("connection reset by peer")
		}
		return &http.Response{
			StatusCode: http.StatusCreated,
			Body:       io.NopCloser(strings.NewReader("{}")),
			Header:     http.Header{},
			Request:    r,
		}, nil
	})

	rt, _ := newRetryTransport(next)
	req, _ := http.NewRequest(http.MethodPost, "http://unit.test/x", strings.NewReader("{}"))
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", resp.StatusCode)
	}
	if attempts != 2 {
		t.Fatalf("saw %d attempts, want 2 (transport error before response is retryable)", attempts)
	}
}

func TestRetryGivesUpAfterMaxRetries(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	rt, _ := newRetryTransport(http.DefaultTransport)
	client := &http.Client{Transport: rt}

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if attempts != 4 {
		t.Fatalf("server saw %d attempts, want 4 (1 initial + 3 retries)", attempts)
	}
}

// --- PRs ----------------------------------------------------------------------

func TestFindOpenPRNone(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("head") != "o:knight/issue-1" {
			t.Errorf("head = %q, want %q", q.Get("head"), "o:knight/issue-1")
		}
		if q.Get("state") != "open" {
			t.Errorf("state = %q, want open", q.Get("state"))
		}
		fmt.Fprint(w, `[]`)
	})
	c := newTestClient(t, handler)

	url, number, err := c.FindOpenPR(context.Background(), "o", "r", "knight/issue-1")
	if err != nil {
		t.Fatalf("FindOpenPR: %v", err)
	}
	if url != "" || number != 0 {
		t.Fatalf("got (%q, %d), want (\"\", 0)", url, number)
	}
}

func TestFindOpenPROne(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"number":5,"html_url":"https://example.test/o/r/pull/5"}]`)
	})
	c := newTestClient(t, handler)

	url, number, err := c.FindOpenPR(context.Background(), "o", "r", "knight/issue-1")
	if err != nil {
		t.Fatalf("FindOpenPR: %v", err)
	}
	if url != "https://example.test/o/r/pull/5" || number != 5 {
		t.Fatalf("got (%q, %d), want PR 5", url, number)
	}
}

func TestCreatePRSendsFields(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/pulls" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Title string `json:"title"`
			Head  string `json:"head"`
			Base  string `json:"base"`
			Body  string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding PR body: %v", err)
		}
		if body.Title != "My title" || body.Head != "knight/issue-1" ||
			body.Base != "main" || body.Body != "PR body text" {
			t.Errorf("unexpected PR fields: %+v", body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"number":9,"html_url":"https://example.test/o/r/pull/9"}`)
	})
	c := newTestClient(t, handler)

	url, number, err := c.CreatePR(context.Background(), "o", "r", "My title", "knight/issue-1", "main", "PR body text")
	if err != nil {
		t.Fatalf("CreatePR: %v", err)
	}
	if url != "https://example.test/o/r/pull/9" || number != 9 {
		t.Fatalf("got (%q, %d), want PR 9", url, number)
	}
}

// --- Reactions ----------------------------------------------------------------

func TestReactToComment404IsSuccess(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/comments/42/reactions" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	c := newTestClient(t, handler)

	if err := c.ReactToComment(context.Background(), "o", "r", 42, "eyes"); err != nil {
		t.Fatalf("ReactToComment on 404 = %v, want nil", err)
	}
}

func TestReactToCommentOtherErrorPropagates(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"nope"}`)
	})
	c := newTestClient(t, handler)

	err := c.ReactToComment(context.Background(), "o", "r", 42, "eyes")
	if err == nil {
		t.Fatal("ReactToComment on 403 = nil, want error")
	}
	if !strings.Contains(err.Error(), "o/r") {
		t.Fatalf("error %q missing owner/repo context", err)
	}
}

// --- AuthenticatedUser caching --------------------------------------------------

func TestAuthenticatedUserCached(t *testing.T) {
	counter := &requestCounter{next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"login":"knight-bot"}`)
	})}
	c := newTestClient(t, counter)

	login, err := c.AuthenticatedUser(context.Background())
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if login != "knight-bot" {
		t.Fatalf("login = %q, want knight-bot", login)
	}
	if counter.Count() != 1 {
		t.Fatalf("server saw %d requests after first call, want 1", counter.Count())
	}

	login, err = c.AuthenticatedUser(context.Background())
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if login != "knight-bot" {
		t.Fatalf("cached login = %q, want knight-bot", login)
	}
	if counter.Count() != 1 {
		t.Fatalf("server saw %d requests after second call, want 1 (cached)", counter.Count())
	}
}

// --- Misc methods & base URL propagation ----------------------------------------

func TestAllMethodsUseInjectedBaseURL(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		fmt.Fprint(w, `{"login":"knight-bot"}`)
	})
	mux.HandleFunc("GET /rate_limit", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"resources":{"core":{"limit":5000,"remaining":4321,"used":679,"reset":1767225600}}}`)
	})
	mux.HandleFunc("GET /repos/o/r/issues", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("GET /repos/o/r/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("GET /repos/o/r/pulls/comments", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("GET /repos/o/r/issues/7", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number":7,"title":"t"}`)
	})
	mux.HandleFunc("POST /repos/o/r/issues/comments/9/reactions", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1,"content":"eyes"}`)
	})
	mux.HandleFunc("POST /repos/o/r/issues/7/reactions", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":2,"content":"eyes"}`)
	})
	mux.HandleFunc("POST /repos/o/r/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":3}`)
	})
	mux.HandleFunc("GET /repos/o/r", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"name":"r","default_branch":"main"}`)
	})
	mux.HandleFunc("GET /repos/o/r/pulls", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc("POST /repos/o/r/pulls", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"number":11,"html_url":"https://example.test/o/r/pull/11"}`)
	})

	counter := &requestCounter{next: mux}
	c := newTestClient(t, counter)
	ctx := context.Background()

	if _, err := c.AuthenticatedUser(ctx); err != nil {
		t.Fatalf("AuthenticatedUser: %v", err)
	}
	scopes, err := c.TokenScopes(ctx)
	if err != nil {
		t.Fatalf("TokenScopes: %v", err)
	}
	if len(scopes) != 2 || scopes[0] != "repo" || scopes[1] != "read:org" {
		t.Fatalf("scopes = %v, want [repo read:org]", scopes)
	}
	remaining, resetAt, err := c.RateLimit(ctx)
	if err != nil {
		t.Fatalf("RateLimit: %v", err)
	}
	if remaining != 4321 {
		t.Fatalf("remaining = %d, want 4321", remaining)
	}
	if resetAt.Unix() != 1767225600 {
		t.Fatalf("resetAt = %v, want unix 1767225600", resetAt)
	}
	if _, _, _, err := c.ListIssuesSince(ctx, "o", "r", time.Now(), ""); err != nil {
		t.Fatalf("ListIssuesSince: %v", err)
	}
	if _, _, _, err := c.ListIssueCommentsSince(ctx, "o", "r", time.Now(), ""); err != nil {
		t.Fatalf("ListIssueCommentsSince: %v", err)
	}
	if _, _, _, err := c.ListReviewCommentsSince(ctx, "o", "r", time.Now(), ""); err != nil {
		t.Fatalf("ListReviewCommentsSince: %v", err)
	}
	issue, err := c.GetIssue(ctx, "o", "r", 7)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if issue.Number != 7 {
		t.Fatalf("issue.Number = %d, want 7", issue.Number)
	}
	if err := c.ReactToComment(ctx, "o", "r", 9, "eyes"); err != nil {
		t.Fatalf("ReactToComment: %v", err)
	}
	if err := c.ReactToIssue(ctx, "o", "r", 7, "eyes"); err != nil {
		t.Fatalf("ReactToIssue: %v", err)
	}
	if err := c.PostIssueComment(ctx, "o", "r", 7, "hello"); err != nil {
		t.Fatalf("PostIssueComment: %v", err)
	}
	if err := c.PostPRComment(ctx, "o", "r", 7, "hello"); err != nil {
		t.Fatalf("PostPRComment: %v", err)
	}
	branch, err := c.DefaultBranch(ctx, "o", "r")
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}
	if branch != "main" {
		t.Fatalf("branch = %q, want main", branch)
	}
	if _, _, err := c.FindOpenPR(ctx, "o", "r", "b"); err != nil {
		t.Fatalf("FindOpenPR: %v", err)
	}
	if _, _, err := c.CreatePR(ctx, "o", "r", "t", "h", "main", "b"); err != nil {
		t.Fatalf("CreatePR: %v", err)
	}
	if err := c.RepoAccessible(ctx, "o", "r"); err != nil {
		t.Fatalf("RepoAccessible: %v", err)
	}

	// 15 method calls → 15 requests, every one of them against the
	// injected base URL (any leak to api.github.com would 404 the counter).
	if counter.Count() != 15 {
		t.Fatalf("server saw %d requests, want 15", counter.Count())
	}
}

// --- Error context ---------------------------------------------------------------

func TestErrorsIncludeOwnerRepoContext(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	c := newTestClient(t, handler)
	ctx := context.Background()

	checks := []struct {
		name string
		call func() error
	}{
		{"ListIssuesSince", func() error {
			_, _, _, err := c.ListIssuesSince(ctx, "own", "rep", time.Now(), "")
			return err
		}},
		{"GetIssue", func() error {
			_, err := c.GetIssue(ctx, "own", "rep", 3)
			return err
		}},
		{"DefaultBranch", func() error {
			_, err := c.DefaultBranch(ctx, "own", "rep")
			return err
		}},
		{"RepoAccessible", func() error {
			return c.RepoAccessible(ctx, "own", "rep")
		}},
		{"PostIssueComment", func() error {
			return c.PostIssueComment(ctx, "own", "rep", 3, "x")
		}},
	}
	for _, tc := range checks {
		err := tc.call()
		if err == nil {
			t.Errorf("%s: err = nil, want error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), "own/rep") {
			t.Errorf("%s: error %q missing owner/repo context", tc.name, err)
		}
	}
}
