package config

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initGitRepo creates a real git repository in a fresh temp dir and, if
// originURL is non-empty, adds it as the "origin" remote.
func initGitRepo(t *testing.T, originURL string) string {
	t.Helper()
	dir := t.TempDir()
	runGitT(t, dir, "init", "-q")
	runGitT(t, dir, "config", "user.email", "test@example.com")
	runGitT(t, dir, "config", "user.name", "test")
	if originURL != "" {
		runGitT(t, dir, "remote", "add", "origin", originURL)
	}
	return dir
}

func runGitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestDetectRepo_HTTPSWithDotGit(t *testing.T) {
	dir := initGitRepo(t, "https://github.com/octocat/hello-world.git")

	got, err := DetectRepo(context.Background(), dir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if got.Repo != "octocat/hello-world" {
		t.Errorf("Repo = %q, want octocat/hello-world", got.Repo)
	}
	if got.Dir != dir {
		// t.TempDir() may resolve symlinks (e.g. /tmp -> /private/tmp on
		// macOS); compare the base name at least.
		if filepath.Base(got.Dir) != filepath.Base(dir) {
			t.Errorf("Dir = %q, want %q", got.Dir, dir)
		}
	}
}

func TestDetectRepo_HTTPSWithoutDotGit(t *testing.T) {
	dir := initGitRepo(t, "https://github.com/octocat/hello-world")

	got, err := DetectRepo(context.Background(), dir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if got.Repo != "octocat/hello-world" {
		t.Errorf("Repo = %q, want octocat/hello-world", got.Repo)
	}
}

func TestDetectRepo_HTTP(t *testing.T) {
	dir := initGitRepo(t, "http://github.com/octocat/hello-world.git")

	got, err := DetectRepo(context.Background(), dir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if got.Repo != "octocat/hello-world" {
		t.Errorf("Repo = %q, want octocat/hello-world", got.Repo)
	}
}

func TestDetectRepo_SSH(t *testing.T) {
	dir := initGitRepo(t, "git@github.com:octocat/hello-world.git")

	got, err := DetectRepo(context.Background(), dir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if got.Repo != "octocat/hello-world" {
		t.Errorf("Repo = %q, want octocat/hello-world", got.Repo)
	}
}

func TestDetectRepo_NoOriginIsError(t *testing.T) {
	dir := initGitRepo(t, "")

	_, err := DetectRepo(context.Background(), dir)
	if err == nil {
		t.Fatal("DetectRepo: want error for missing origin, got nil")
	}
	if !strings.Contains(err.Error(), "origin") {
		t.Errorf("error = %v, want mention of origin remote", err)
	}
}

func TestDetectRepo_NotAGitRepoIsError(t *testing.T) {
	dir := t.TempDir()

	_, err := DetectRepo(context.Background(), dir)
	if err == nil {
		t.Fatal("DetectRepo: want error for non-git dir, got nil")
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("error = %v, want \"not a git repository\"", err)
	}
}

func TestDetectRepo_NonGitHubHostIsError(t *testing.T) {
	dir := initGitRepo(t, "https://gitlab.com/octocat/hello-world.git")

	_, err := DetectRepo(context.Background(), dir)
	if err == nil {
		t.Fatal("DetectRepo: want error for non-github host, got nil")
	}
	if !strings.Contains(err.Error(), "github.com") {
		t.Errorf("error = %v, want mention of github.com", err)
	}
}

func TestDetectRepo_SubdirectoryResolvesToToplevel(t *testing.T) {
	dir := initGitRepo(t, "https://github.com/octocat/hello-world.git")
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	got, err := DetectRepo(context.Background(), sub)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if filepath.Base(got.Dir) != filepath.Base(dir) {
		t.Errorf("Dir = %q, want toplevel %q", got.Dir, dir)
	}
	if got.Repo != "octocat/hello-world" {
		t.Errorf("Repo = %q, want octocat/hello-world", got.Repo)
	}
}
