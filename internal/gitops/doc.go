// Package gitops provisions per-issue git worktrees off the user's existing
// local clone (REV 2: no sandbox clone, no Docker — knight runs inside the
// user's repository) and implements the commit/push/PR finalize pipeline,
// including repo locking, branch reuse, and credential scrubbing.
package gitops
