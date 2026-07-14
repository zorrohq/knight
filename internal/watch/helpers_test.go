package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/gitops"
	"github.com/prnsh/knight/internal/harness/fake"
	"github.com/prnsh/knight/internal/prompts"
	"github.com/prnsh/knight/internal/store"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// configType lets test callbacks name the config type without importing
// internal/config in every test file.
type configType = config.Config

// gitFixture creates a bare "origin" repo and a "user clone" of it with one
// commit on main. Cribbed from internal/gitops/fixture_test.go.
func gitFixture(t *testing.T) (originDir, cloneDir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "fixture@test.local")
	t.Setenv("GIT_COMMITTER_NAME", "Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "fixture@test.local")

	root := t.TempDir()
	originDir = filepath.Join(root, "origin.git")
	cloneDir = filepath.Join(root, "clone")
	seedDir := filepath.Join(root, "seed")

	mustGit(t, root, "init", "--bare", "-b", "main", originDir)

	mustGit(t, root, "init", "-b", "main", seedDir)
	mustGit(t, seedDir, "config", "user.name", "Seed")
	mustGit(t, seedDir, "config", "user.email", "seed@test.local")
	if err := os.WriteFile(filepath.Join(seedDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seedDir, "add", "README.md")
	mustGit(t, seedDir, "commit", "-m", "initial commit")
	mustGit(t, seedDir, "remote", "add", "origin", originDir)
	mustGit(t, seedDir, "push", "origin", "main")

	mustGit(t, root, "clone", originDir, cloneDir)
	mustGit(t, cloneDir, "config", "user.name", "User")
	mustGit(t, cloneDir, "config", "user.email", "user@test.local")

	return originDir, cloneDir
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

// ---- gh fake ----

type ghFake struct {
	mu               sync.Mutex
	defaultBranch    string
	existingPRURL    string
	existingPRNumber int
	issueTitle       string
	issueBody        string
	comments         []commentCall
	createPRCalls    []prCreateCall
	reactions        []string
}

type commentCall struct {
	Path string
	Body string
}
type prCreateCall struct{ Title, Head, Base, Body string }

func newGHFake(t *testing.T) (*ghFake, *gh.Client) {
	t.Helper()
	f := &ghFake{defaultBranch: "main", issueTitle: "Issue title", issueBody: "Issue body"}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"default_branch":%q}`, f.defaultBranch)
	})
	mux.HandleFunc("GET /repos/o/r/issues/{n}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprintf(w, `{"number":1,"title":%q,"body":%q,"user":{"login":"alice"}}`, f.issueTitle, f.issueBody)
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
	mux.HandleFunc("POST /repos/o/r/issues/{n}/reactions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reactions = append(f.reactions, "issue")
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	mux.HandleFunc("POST /repos/o/r/issues/comments/{id}/reactions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reactions = append(f.reactions, "comment")
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
	})
	mux.HandleFunc("GET /rate_limit", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"resources":{"core":{"limit":5000,"remaining":4999,"reset":0}}}`)
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"login":"knight-bot"}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected gh request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, gh.New("test-token", discardLogger(), gh.WithBaseURL(srv.URL))
}

func (f *ghFake) commentBodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.comments))
	for i, c := range f.comments {
		out[i] = c.Body
	}
	return out
}

// ---- fake commit messager ----

type fakeCommitMessager struct {
	subject   string
	changelog string
}

func (f *fakeCommitMessager) GenerateBoth(ctx context.Context, job core.Job, diff string) (string, string) {
	return f.subject, f.changelog
}

// ---- stub event source ----

type stubSource struct {
	mu      sync.Mutex
	batches [][]core.Event
	idx     int
}

func (s *stubSource) Poll(ctx context.Context) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idx < len(s.batches) {
		b := s.batches[s.idx]
		s.idx++
		return b, nil
	}
	return nil, nil
}

// ---- test engine wiring ----

type testEnv struct {
	engine  *Engine
	gh      *ghFake
	source  *stubSource
	harness *fake.Harness
	store   *store.Store
	paths   config.Paths
	cfg     *config.Config
	clone   string
	origin  string
}

func newTestEngine(t *testing.T, configure func(*config.Config)) *testEnv {
	t.Helper()
	origin, clone := gitFixture(t)

	dataDir := filepath.Join(t.TempDir(), "data")
	paths := config.Paths{DataDir: dataDir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}

	st, err := store.Open(paths.DBFile(), discardLogger())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := &config.Config{
		TriggerKeyword:        "@knight",
		PollIntervalSeconds:   3600,
		Concurrency:           1,
		Harness:               "fake",
		MaxSteps:              5,
		CommandTimeoutSeconds: 60,
		JobTimeoutMinutes:     140,
		MaxAttempts:           2,
		GitUserName:           "Knight Bot",
		GitUserEmail:          "bot@test.local",
		BotName:               "Knight",
		BotEmail:              "bot@knight.test",
	}
	if configure != nil {
		configure(cfg)
	}

	ghFakeSrv, ghc := newGHFake(t)
	src := &stubSource{}
	h := &fake.Harness{}
	prov := gitops.NewProvisioner(clone, paths.SandboxesDir(), discardLogger())
	fin := gitops.NewFinalizer(ghc, &fakeCommitMessager{subject: "Apply changes", changelog: "- did stuff"}, st, discardLogger())
	ps := prompts.NewStore(paths.PromptsDir())

	eng := New(Deps{
		Cfg:     cfg,
		Env:     config.Env{"OPENAI_API_KEY": "key-123"},
		Paths:   paths,
		RepoInf: config.RepoInfo{Dir: clone, Repo: "o/r", Remote: origin},
		Store:   st,
		GH:      ghc,
		Source:  src,
		Harness: h,
		Prompts: ps,
		Prov:    prov,
		Fin:     fin,
		Logger:  discardLogger(),
	})
	eng.skipInitial = true
	eng.retryDelay = 20 * time.Millisecond
	eng.reRunWait = 10 * time.Millisecond

	return &testEnv{
		engine:  eng,
		gh:      ghFakeSrv,
		source:  src,
		harness: h,
		store:   st,
		paths:   paths,
		cfg:     cfg,
		clone:   clone,
		origin:  origin,
	}
}

func waitForStatus(t *testing.T, st *store.Store, id string, want core.JobStatus, timeout time.Duration) core.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		job, err := st.GetJob(context.Background(), id)
		if err == nil && job.Status == want {
			return job
		}
		time.Sleep(5 * time.Millisecond)
	}
	job, _ := st.GetJob(context.Background(), id)
	t.Fatalf("job %s did not reach status %s within %s (last status %s, err %q)", id, want, timeout, job.Status, job.LastError)
	return core.Job{}
}

func stageSet(t *testing.T, st *store.Store, id string) map[string]bool {
	t.Helper()
	events, err := st.ListJobEvents(context.Background(), id)
	if err != nil {
		t.Fatalf("ListJobEvents: %v", err)
	}
	set := make(map[string]bool)
	for _, e := range events {
		set[e.Stage] = true
	}
	return set
}
