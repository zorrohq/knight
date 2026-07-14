package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockStaleAfter is how long a .repo.lock file may be held before another
// process treats it as abandoned (its holder likely crashed) and takes it
// over.
const lockStaleAfter = 10 * time.Minute

// lockPollInterval is how often a blocked caller retries acquiring the lock.
const lockPollInterval = 100 * time.Millisecond

// acquireRepoLock creates <worktreesRoot>/.repo.lock exclusively (recording
// the current PID), serializing worktree operations across knight
// processes/workers on the same worktreesRoot. It retries until acquired or
// ctx is done, taking over a lock file older than lockStaleAfter. The
// returned release func must be called (typically via defer) to drop the
// lock.
func acquireRepoLock(ctx context.Context, worktreesRoot string) (release func(), err error) {
	if err := os.MkdirAll(worktreesRoot, 0o700); err != nil {
		return nil, fmt.Errorf("creating worktrees root %s: %w", worktreesRoot, err)
	}
	lockPath := filepath.Join(worktreesRoot, ".repo.lock")

	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("creating lock file %s: %w", lockPath, err)
		}

		if info, statErr := os.Stat(lockPath); statErr == nil {
			if time.Since(info.ModTime()) > lockStaleAfter {
				// Stale takeover: the previous holder likely crashed without
				// releasing the lock. Remove it and retry the exclusive
				// create on the next loop iteration.
				_ = os.Remove(lockPath)
				continue
			}
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("acquiring repo lock %s: %w", lockPath, ctx.Err())
		case <-time.After(lockPollInterval):
		}
	}
}
