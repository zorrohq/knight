# Spec 31 — `internal/poller` — REV 2 (single repo)

GitHub polling `core.EventSource` for ONE repository (the repo knight runs in) +
trigger parsing. Depends on `internal/core`, `internal/gh`, `internal/store`.

## Construction

```go
func New(ghc *gh.Client, st *store.Store, repo string /* "owner/name" */,
	keyword string, logger *slog.Logger) *Poller
```

(No watch-list, no config interface — watch constructs one Poller for its repo.)

## `Poll(ctx) ([]core.Event, error)`

Three streams for the repo: `issues`, `comments`, `review_comments`. Per stream:
load `(etag, cursor)` from store poll_state (keyed by repo+stream).

- **First poll ever** (cursor ""): set cursor = now, persist, emit nothing (never
  replay history when you start watching).
- Else call the gh method with since=cursor and etag:
  - notModified → nothing; PERSIST THE OLD ETAG unchanged (gh returns "" on 304).
  - Items → process each; new cursor = max(item.UpdatedAt) − 60 s overlap (dedup
    absorbs it); persist (newETag, cursor) after the batch.
- One stream failing → warn and continue; return error only if ALL streams failed.

### Matching & keys

`kw` matching: case-insensitive substring; `kw == ""` matches everything.
`self` = `ghc.AuthenticatedUser()` (cached) — skip items authored by self
(invariant #7). Skip comment bodies containing `<!-- knight`.

1. **issues**: trigger when title or body contains kw.
   Kind: `issue_opened` when UpdatedAt−CreatedAt ≤ 5 s, else `issue_edited`.
   Key: `"issue:<number>:<hex(sha256(title+"\x00"+body))[:12]>"` (label bumps don't
   retrigger; content edits do).
2. **comments**: body contains kw AND CreatedAt ≥ cursor (created-only).
   Key `"comment:<id>"`. Kind `issue_comment`. Issue number from the comment's
   IssueURL; title/body via `GetIssue` (triggering comments only).
3. **review_comments**: same; Key `"rcomment:<id>"`, Kind `pr_review_comment`,
   number from PullRequestURL.

Every candidate: `store.MarkEventSeen(key, repo)` — false → skip. True → emit
`core.Event{…}` as in rev 1.

## Helpers (exported; watch reuses them)

```go
func ExtractInstructions(body, keyword string) string // strip FIRST case-insensitive keyword occurrence, trim
func BuildIssueContext(title, body string) string     // "## <title>\n\n<body>", trimmed
func EventToJob(ev core.Event, keyword string, maxAttempts int) core.Job
// Same mapping as rev 1: uuid ID/TraceID, IssueID "repo#N", instructions from
// comment body (comment kinds) or issue body (issue kinds); IssueContext:
// comment kinds → BuildIssueContext(title, issueBody); issue kinds →
// BuildIssueContext(title, ""); Mode unresolved; Status pending.
```

After each Poll, log rate remaining; warn under 100.

## Required tests (httptest GitHub via gh.WithBaseURL; real store in TempDir)

Same list as rev 1, minus watch-list cases: first-poll cursor init; keyword
match/case/absent; self-skip; `<!-- knight` skip; overlap dedup; opened-vs-edited;
label-bump no-retrigger vs body-edit retrigger; 304 etag round-trip (assert old etag
persisted); one-stream-500 partial success; review-comment mapping; EventToJob table
test.
