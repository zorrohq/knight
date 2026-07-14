//go:build e2e

package e2e

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/prnsh/knight/internal/config"
	"github.com/prnsh/knight/internal/core"
	"github.com/prnsh/knight/internal/gh"
	"github.com/prnsh/knight/internal/gitops"
	"github.com/prnsh/knight/internal/harness/fake"
	"github.com/prnsh/knight/internal/poller"
	"github.com/prnsh/knight/internal/prompts"
	"github.com/prnsh/knight/internal/store"
	"github.com/prnsh/knight/internal/watch"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// gitFixture creates a bare "origin" repo and a "user clone" of it with one
// commit on main, mirroring internal/watch/helpers_test.go's gitFixture (the
// e2e package can't import that _test.go file, so this is a deliberate,
// intentionally identical copy).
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

// fakeCommitMessager is a deterministic gitops.CommitMessager stand-in — the
// e2e tests never exercise internal/llm (no network).
type fakeCommitMessager struct{}

func (fakeCommitMessager) GenerateBoth(ctx context.Context, job core.Job, diff string) (string, string) {
	return "Apply changes", "- did stuff"
}

// env bundles one scenario's fully-wired dependencies.
type env struct {
	engine  *watch.Engine
	fix     *fixture
	harness *fake.Harness
	store   *store.Store
	paths   config.Paths
	cfg     *config.Config
	clone   string
	origin  string
}

// newEnv wires a watch.Engine against the mock GitHub server and a real
// poller.Poller (not a stub event source — that's the point of this
// package: exercise the real polling path, ETag/since semantics included).
// configure may mutate cfg before the engine is constructed (e.g. to set
// MaxAttempts for the failure-comment scenario).
func newEnv(t *testing.T, configure func(*config.Config)) *env {
	t.Helper()
	origin, clone := gitFixture(t)

	dataDir := filepath.Join(t.TempDir(), "data")
	t.Setenv("KNIGHT_DATA_DIR", dataDir)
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
		PollIntervalSeconds:   1,
		Concurrency:           1,
		Harness:               "fake",
		MaxSteps:              5,
		CommandTimeoutSeconds: 60,
		JobTimeoutMinutes:     5,
		MaxAttempts:           2,
		GitUserName:           "Knight Bot",
		GitUserEmail:          "bot@test.local",
		BotName:               "Knight",
		BotEmail:              "bot@knight.test",
	}
	if configure != nil {
		configure(cfg)
	}

	fix := newFixture()
	srv := newMockGitHubServer(t, fix)
	ghc := gh.New("test-token", discardLogger(), gh.WithBaseURL(srv.URL))

	h := &fake.Harness{}
	prov := gitops.NewProvisioner(clone, paths.SandboxesDir(), discardLogger())
	fin := gitops.NewFinalizer(ghc, fakeCommitMessager{}, st, discardLogger())
	ps := prompts.NewStore(paths.PromptsDir())
	src := poller.New(ghc, st, "acme/demo", cfg.TriggerKeyword, discardLogger())

	eng := watch.New(watch.Deps{
		Cfg:     cfg,
		Env:     config.Env{},
		Paths:   paths,
		RepoInf: config.RepoInfo{Dir: clone, Repo: "acme/demo", Remote: origin},
		Store:   st,
		GH:      ghc,
		Source:  src,
		Harness: h,
		Prompts: ps,
		Prov:    prov,
		Fin:     fin,
		Logger:  discardLogger(),
	})

	return &env{
		engine:  eng,
		fix:     fix,
		harness: h,
		store:   st,
		paths:   paths,
		cfg:     cfg,
		clone:   clone,
		origin:  origin,
	}
}

// waitForStatus polls the store until job id reaches want or timeout
// elapses.
func waitForStatus(t *testing.T, st *store.Store, id string, want core.JobStatus, timeout time.Duration) core.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		job, err := st.GetJob(context.Background(), id)
		if err == nil && job.Status == want {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := st.GetJob(context.Background(), id)
	t.Fatalf("job %s did not reach status %s within %s (last status %s, err %q)", id, want, timeout, job.Status, job.LastError)
	return core.Job{}
}

// waitForJob polls the store until exactly one job exists for repo (created
// by the poller off a triggering event) and returns it.
func waitForJob(t *testing.T, st *store.Store, repo string, timeout time.Duration) core.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		jobs, err := st.ListJobs(context.Background(), store.JobFilter{Repo: repo, Limit: 10})
		if err == nil && len(jobs) > 0 {
			return jobs[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no job appeared for repo %s within %s", repo, timeout)
	return core.Job{}
}

// waitForJobCount polls the store until at least n jobs exist for repo.
func waitForJobCount(t *testing.T, st *store.Store, repo string, n int, timeout time.Duration) []core.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		jobs, err := st.ListJobs(context.Background(), store.JobFilter{Repo: repo, Limit: 10})
		if err == nil && len(jobs) >= n {
			return jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("fewer than %d jobs appeared for repo %s within %s", n, repo, timeout)
	return nil
}

func stopEngine(t *testing.T, eng *watch.Engine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := eng.Stop(ctx); err != nil {
		t.Errorf("engine.Stop: %v", err)
	}
}
