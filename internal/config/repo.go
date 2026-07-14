package config

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
)

// RepoInfo is the repository Knight will watch, derived from the local git
// clone knight is invoked inside.
type RepoInfo struct {
	Dir    string // git toplevel
	Repo   string // "owner/name" parsed from origin URL
	Remote string // raw origin URL
}

// scpLikePattern matches the scp-like ssh syntax git uses for remote URLs,
// e.g. "git@github.com:owner/repo.git" (no scheme, host:path separated by a
// colon rather than a slash).
var scpLikePattern = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// DetectRepo derives the "owner/name" GitHub repository knight should watch
// from the git repository rooted at (or above) dir: it finds the toplevel of
// the working tree and parses the "origin" remote URL. Only github.com
// remotes are supported (https, http, and ssh forms, with or without a
// trailing ".git").
func DetectRepo(ctx context.Context, dir string) (RepoInfo, error) {
	toplevel, err := runGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return RepoInfo{}, fmt.Errorf(
			"not a git repository — run knight inside the repo you want to watch: %w", err,
		)
	}
	toplevel = strings.TrimSpace(toplevel)

	remote, err := runGit(ctx, toplevel, "remote", "get-url", "origin")
	if err != nil {
		return RepoInfo{}, fmt.Errorf(
			"no \"origin\" remote configured — add one with 'git remote add origin <url>': %w", err,
		)
	}
	remote = strings.TrimSpace(remote)

	repo, err := parseGitHubRepo(remote)
	if err != nil {
		return RepoInfo{}, err
	}

	return RepoInfo{Dir: toplevel, Repo: repo, Remote: remote}, nil
}

// runGit runs `git -C dir <args>` and returns trimmed stdout.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// parseGitHubRepo extracts "owner/name" from a git remote URL in https,
// http, or ssh (scp-like or URL) form. Only github.com hosts are supported.
func parseGitHubRepo(remote string) (string, error) {
	var host, path string

	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		// https://github.com/owner/repo(.git)?, http://…,
		// ssh://git@github.com/owner/repo(.git)?
		host = u.Hostname()
		path = strings.TrimPrefix(u.Path, "/")
	} else if m := scpLikePattern.FindStringSubmatch(remote); m != nil {
		// git@github.com:owner/repo.git
		host = m[1]
		path = m[2]
	} else {
		return "", fmt.Errorf("could not parse a repository from remote URL %q", remote)
	}

	if host != "github.com" {
		return "", fmt.Errorf("only github.com remotes are supported (got host %q)", host)
	}

	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("could not parse owner/repo from remote URL %q", remote)
	}

	return parts[0] + "/" + parts[1], nil
}
