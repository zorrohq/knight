# Spec 10 — Scaffold (Wave 1a)

Create the Go module skeleton so all other packages can be built in parallel.
Read `00-conventions.md` and `01-interfaces.md` first.

## Deliverables

1. `go.mod` — module `github.com/prnsh/knight`, Go 1.26. Run `go mod tidy` at the end.
2. `internal/core/` — implement **exactly** the types/interfaces/constants from
   `01-interfaces.md` across files `job.go`, `event.go`, `exec.go`, `agent.go`,
   `llm.go`. Implement `CanTransition` and add `core/job_test.go` covering every
   entry of `ValidTransitions` (legal and illegal transitions, including terminal
   states and unknown statuses).
3. `internal/version/version.go` — `var Version = "0.1.0-dev"` (set via
   `-ldflags "-X github.com/prnsh/knight/internal/version.Version=…"`).
4. `cmd/knight/main.go` — minimal main that prints
   `knight <version> — run 'knight --help'` and exits 0. (Wave 4b replaces this with
   the cobra root; keep main tiny so there's no conflict.)
5. Package directories with doc-comment-only `doc.go` placeholders so `go build ./...`
   passes: `internal/config`, `internal/store`, `internal/gh`, `internal/gitops`,
   `internal/executor`, `internal/llm`, `internal/agent`, `internal/poller`,
   `internal/daemon`, `internal/daemonapi`, `internal/cli`, `internal/tui`.
   Each `doc.go` contains only the package clause and a one-paragraph doc comment
   describing the package's role (crib from `docs/core.md` module table).
6. `Makefile` with targets: `build` (`go build -o bin/knight ./cmd/knight`), `test`
   (`go test ./...`), `vet`, `fmt-check` (`test -z "$(gofmt -l .)"`), `lint`
   (vet + fmt-check), `agent-image` (`docker build -f docker/Dockerfile.agent -t
   knight-agent:dev .` — the Dockerfile arrives in wave 5b; target may fail until then).
7. `.github/workflows/ci.yml` — on push/PR: setup-go (1.26.x), `make lint`, `make test`
   with working-directory `client` (this repo is a monorepo; workflow lives at
   `client/.github/workflows/ci.yml` for now — note in report that it must move to the
   repo root to actually run).
8. `.gitignore` — `bin/`, `*.db`, `.env`.

## Constraints

- Do NOT implement any behavior beyond `internal/core`. The doc.go files must contain
  no code.
- `internal/core` imports stdlib only.
- Add `github.com/google/uuid` to go.mod (used by nearly every later package) with a
  trivial usage in a `//go:build ignore` file? No — instead leave go.mod minimal;
  later waves add their own deps. Only require what `internal/core` itself needs
  (stdlib only) — go.mod may end up with no requires; that is fine.

## Required tests

- `internal/core/job_test.go` as described above.

## Done when

`go build ./... && go vet ./... && gofmt -l . && go test ./...` all pass in `client/`.
