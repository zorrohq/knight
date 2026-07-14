package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// credentialPattern matches the userinfo portion of an http(s) URL
// (scheme://user:token@host/...). User-configured remotes may embed a PAT
// this way, so every string that could echo a remote URL must be scrubbed
// before it is logged or returned in an error (invariant #5, docs/core.md).
var credentialPattern = regexp.MustCompile(`(https?://)([^@\s]+@)`)

// ScrubCredentials redacts embedded remote-URL credentials from s.
func ScrubCredentials(s string) string {
	return credentialPattern.ReplaceAllString(s, "$1<redacted>@")
}

// gitTimeout bounds every shelled-out git invocation so a hung network
// operation (e.g. a stalled fetch/push) can't wedge a worker forever.
const gitTimeout = 120 * time.Second

// run executes `git <args...>` in dir with a 120s timeout and returns
// captured stdout. A non-zero exit produces an error whose message has
// already been passed through ScrubCredentials, since stdout/stderr may
// echo a remote URL containing a token.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := fmt.Sprintf("command failed: git %s: %s%s", strings.Join(args, " "), stderr.String(), stdout.String())
		return stdout.String(), errors.New(ScrubCredentials(strings.TrimSpace(msg)))
	}
	return stdout.String(), nil
}
