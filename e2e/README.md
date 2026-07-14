# e2e — Knight's end-to-end test tier

This package exercises the full Knight pipeline — real `internal/poller`, real
`internal/watch.Engine`, real `internal/gitops` (actual `git` subprocesses against
real repositories on disk), real `internal/store` (SQLite) — against a mock GitHub
REST server (`net/http/httptest`) and a scripted harness
(`internal/harness/fake.Harness`). Nothing here talks to the real network, spawns
Docker, or shells out to `claude`/`pi`.

## Test tiers

Knight has three tiers of tests, in increasing order of what they touch:

1. **Unit tests — `go test ./...`**
   Every package's own `*_test.go` files. No Docker, no real network, no `git`
   remotes beyond local `t.TempDir()` fixtures. Runs anywhere, including CI with no
   special setup. This tier does **not** include this package: every file in `e2e/`
   carries a `//go:build e2e` tag, so a plain `go test ./...` skips the directory
   entirely (confirm with `go test ./... -v` — you will not see any `e2e` package
   test names in the output).

2. **e2e — `make e2e` (`go test -tags e2e ./e2e/...`)**
   This package. It stands up:
   - a bare git "origin" repo plus a "user clone" of it, both in `t.TempDir()`
     (mirroring `internal/watch`'s test fixtures);
   - an `httptest.Server` implementing the subset of the GitHub REST API Knight's
     `internal/gh` client actually calls — issues/comments/review-comments
     since-lists (with real `ETag` / `If-None-Match` / `304` and `since`
     query-param filtering), `GET` single issue, `GET /user`, reactions, comment
     POSTs, repo GET (`default_branch`), and PR GET/POST;
   - a real `poller.Poller` (not a stub `EventSource`) polling that mock server;
   - a real `watch.Engine` wired with a `fake.Harness` standing in for
     `claude`/`pi`.

   No Docker, no real GitHub, no real harness binary, no outbound network — safe to
   run anywhere `git` is installed. Run it with:

   ```sh
   make e2e
   # or directly:
   go test -tags e2e ./e2e/...
   ```

3. **Manual real-harness runs — not automated**
   Running Knight against a *real* `claude` or `pi` binary and a *real* GitHub repo
   is deliberately **not** part of any automated suite: it needs live credentials
   (a GitHub PAT, and for `pi` a provider API key) and a scratch repository you're
   willing to have an agent push branches and open PRs against. To exercise this
   path by hand:

   ```sh
   knight init                 # wizard: harness, GITHUB_TOKEN, keyword, etc.
   cd /path/to/a/scratch/repo  # any repo with a github.com "origin" remote
   knight watch                # or: knight watch --headless
   # comment "@knight <task>" on an issue in that repo and watch it work
   ```

   Use a disposable repository. Nothing in this project runs this tier in CI.

## Scenarios

Each scenario is one `Test...` function in `e2e/scenario_*_test.go`:

| Test | Covers |
|---|---|
| `TestImplementFlow` | comment → 👀 reaction → worktree off the user's clone (clone itself untouched) → fake harness writes a file → commit lands on `knight/acme-demo-7` in the bare origin → PR POST captured (title/head/base/body) → PR-link issue comment → job `completed` with `PRURL` → session persisted to the store |
| `TestPlanThenConfirm` | `@knight PLAN ...` → plan comment + `pending_confirmation` branch record → `@knight CONFIRM` → the implement run's prompt embeds the approved plan (contains `"Approved Plan"`) → PR flow completes |
| `TestFailureComment` | fake harness fails on its one attempt (`MaxAttempts=1`) → job ends `failed` → an error comment is posted to the issue. See "Why 'failure comment' instead of 'retry'" below. |
| `TestContinuation` | a second issue comment (after job 1 completes) triggers a second run → the materialized `SessionPath` file's content round-trips run 1's `SessionData` byte-for-byte through the store → the continuation run's prompt takes the continuation template's form (`internal/prompts/defaults/continuation.md`), not the fresh-run system template |

### Why "failure comment" instead of "retry"

Spec 51 originally called for a retry scenario (fail once, succeed on attempt 2,
with a short injected retry delay). `internal/watch.Engine`'s retry delay
(`retryDelay`) is an unexported test seam only reachable from tests *inside* the
`watch` package — this package is external (`package e2e`, gated by `//go:build
e2e`) and has no access to it. Waiting out the real default retry delay
(`defaultRetry = 90s`) in an e2e test would make the suite slow for no additional
coverage, since the retry timing/backoff behavior itself is already covered by
`internal/watch/engine_test.go` and `internal/watch/pipeline_test.go` against that
seam.

`TestFailureComment` instead configures `MaxAttempts: 1`, so the job is exhausted
on its first (and only) attempt and goes straight to `failed` with an error comment
— no retry is scheduled, so this scenario needs no engine-internal timing access at
all. This is the one deviation from spec 51 §1 beyond what's explicitly described
there; it was called for ahead of implementation and is recorded here.

## Timing

Scenarios drive the engine with `PollIntervalSeconds: 1` and wait on
`store.GetJob`/`ListJobs` polling loops with generous timeouts (15-20s) rather than
asserting on `Engine.Notifications()` directly, since a poll cycle's first run only
anchors the poller's cursor (by design — the poller never replays history), and the
mock GitHub fixture is mutated mid-test (a comment is appended) to simulate the
"trigger arrives after watch is already running" scenario spec 51 describes. Full
runs of this package take low tens of seconds, not minutes.
