package gitops

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// runGit runs `git <args...>` in dir, failing the test on error. It's used
// by fixture setup and by test assertions that inspect repo state directly
// (as opposed to going through the package's own run() helper).
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

// newFixture creates a bare "origin" repository and a "user clone" of it
// (with local git identity configured and one commit on main), isolated
// from the host's global git config via GIT_CONFIG_GLOBAL=/dev/null. It
// returns the origin and clone directories.
func newFixture(t *testing.T) (originDir, cloneDir string) {
	t.Helper()

	// Isolate from the host's global/system git config so tests are
	// hermetic and don't depend on the machine's git identity.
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

	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, originDir, "init", "--bare", "-b", "main")

	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, seedDir, "init", "-b", "main")
	runGit(t, seedDir, "config", "user.name", "Seed")
	runGit(t, seedDir, "config", "user.email", "seed@test.local")
	if err := os.WriteFile(filepath.Join(seedDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, seedDir, "add", "README.md")
	runGit(t, seedDir, "commit", "-m", "initial commit")
	runGit(t, seedDir, "remote", "add", "origin", originDir)
	runGit(t, seedDir, "push", "origin", "main")

	runGit(t, root, "clone", originDir, cloneDir)
	runGit(t, cloneDir, "config", "user.name", "User")
	runGit(t, cloneDir, "config", "user.email", "user@test.local")

	return originDir, cloneDir
}
