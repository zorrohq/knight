# Spec 00 — Conventions (read before implementing any package)

These rules apply to every package in `client/`. Deviations require a written note in
your final report.

## Go style

- Go ≥ 1.26. `gofmt` clean, `go vet ./...` clean. No golangci-lint config — keep it to
  gofmt + vet.
- **Constructor injection, no DI framework.** Every service takes its dependencies as
  constructor parameters (`New(store *store.Store, gh gh.Client, …)`). Depend on the
  narrow interfaces defined in `internal/core` (or a locally-defined consumer interface)
  wherever a test needs a fake; depend on concrete types where it doesn't.
- **No package-level mutable state.** No `init()` side effects. No global singletons.
- Errors: wrap with `fmt.Errorf("doing X: %w", err)`. Define sentinel errors
  (`var ErrNotFound = errors.New(…)`) where callers need to branch. Never `panic` in
  library code.
- **Every user-facing error message includes a remediation hint** where one exists
  (e.g. `"docker is not running — start Docker and retry, or run 'knight doctor'"`).
- Context first: any function that does I/O takes `ctx context.Context` as its first
  parameter and honors cancellation.
- Time: inject `now func() time.Time` (or a tiny `clock` field defaulting to
  `time.Now`) into anything that needs testable time. Store timestamps as Unix seconds
  (`INTEGER`) in SQLite, `time.Time` in Go.
- IDs: `github.com/google/uuid`, `uuid.NewString()`.

## Logging

- `log/slog` only. Loggers are injected (`*slog.Logger` constructor param); never use
  the default global logger inside packages. Handlers/writers are wired by the daemon.
- Every log line inside a job's execution path carries `slog.String("trace_id", …)`
  and `slog.String("job_id", …)` — accomplished by deriving a child logger
  (`logger.With(…)`) at job start and passing it down.
- Never log secrets. Git errors must pass through the credential scrubber before
  logging (see gitops spec). Config dumps must pass through redaction.

## Testing

- Standard `testing` package + `net/http/httptest` where HTTP is involved. No testify,
  no gomock — hand-written fakes implementing the `internal/core` interfaces.
- Every package ships `*_test.go` covering the behaviors listed in its spec's
  "Required tests" section. Tests must pass with `go test ./...` on a machine
  **without Docker and without network** — anything needing Docker or real network is
  gated behind `testing.Short()` / build tag `e2e` (see spec 51).
- SQLite tests use a real database in `t.TempDir()` (modernc driver — no CGO, fast).
- Git tests use real `git` against repos created in `t.TempDir()`.

## Comments & docs

- Package doc comment on every package (`// Package store …`).
- Comment only what the code can't say: invariants, protocol quirks, ordering
  constraints. The v1-ported invariants in `docs/core.md` §"Key invariants" MUST be
  restated as comments at the code site that enforces them.
- No TODOs, no placeholder implementations, no `panic("not implemented")` left behind.
  If a spec detail is impossible, stop and report it instead of stubbing.

## Files & processes

- All filesystem paths come from `internal/config` (`config.Paths`); never hardcode
  `~/.knight`. Respect `KNIGHT_DATA_DIR` env override (used heavily by tests/e2e).
- Files containing secrets: `0600`. Directories: `0700` for the data dir. Config JSON:
  atomic write (write `config.json.tmp` in the same dir, then `os.Rename`).
- Subprocess output captured with limits; never let a child process inherit secrets it
  doesn't need.

## Dependency policy

Allowed direct deps (already decided — do not add others without a note):
`spf13/cobra`, `charmbracelet/huh`, `charmbracelet/bubbletea`, `charmbracelet/bubbles`,
`charmbracelet/lipgloss`, `google/go-github` (latest major), `modernc.org/sqlite`,
`github.com/docker/docker` (client + api types), `google/uuid`, `golang.org/x/*`.
Transitive deps of these are fine. Everything else: stdlib.

## Definition of done (every work package)

1. `go build ./... && go vet ./... && gofmt -l .` (empty output) `&& go test ./...`
   all pass from `client/`.
2. All "Required tests" from the spec exist and pass.
3. Public API matches the spec exactly (signatures in `01-interfaces.md` are frozen —
   if you must change one, stop and report why instead of changing it).
4. Your final report lists: files created, deviations (if any), and anything the next
   wave needs to know.
