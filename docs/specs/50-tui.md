# Spec 50 — `internal/tui` — REV 2

Bubble Tea front-end of **watch mode** (not a separate dashboard): `knight watch`
calls `tui.Run(engine, view)` after starting the Engine. Also fill in
`internal/cli`'s `runTUI` hook.

```go
// Backend abstraction so tests inject fakes; *watch.Engine + a thin store reader
// satisfy it via a small adapter constructed in this package.
type Backend interface {
	Status() watch.Status
	Notifications() <-chan watch.Notification
	Jobs(ctx context.Context, status string, limit int) ([]core.Job, error)   // store-backed
	JobEvents(ctx context.Context, id string) ([]store.JobEvent, error)
	JobLogPath(id string) string
	Trigger(ctx context.Context, issueNumber int, instructions string) (core.Job, error)
	Cancel(id string) error
	Retry(id string) error
	Pause()
	Resume()
}
func Run(b Backend) error            // full-screen program, alt screen
func NewBackend(e *watch.Engine, st *store.Store, paths config.Paths) Backend
```

Libraries: bubbletea, bubbles (table, viewport, spinner, help, textinput),
lipgloss with AdaptiveColor (readable light+dark). Relayout on WindowSizeMsg; no
fixed widths.

## Layout

```
┌ knight ─ owner/repo ─ ● watching · queue 1/1 · rate 4980 · harness claude ┐ header
│ [Jobs] [Activity]                                                          │ tabs
│ …                                                                          │
└ context keybinds (bubbles/help) ───────────────────────────────────────────┘ footer
```

Data flow: one goroutine-owned tea.Cmd drains Notifications into messages; jobs
list refreshed on any notification + 5 s ticker; status every 2 s tick. The update
loop never blocks; all I/O in Cmds.

### Jobs tab (default)
- Table: STATUS (colored badge; running shows spinner), ID(8), ISSUE (#n or "repo"),
  MODE, ATTEMPTS, AGE, PR(✓).
- `f` cycles status filter (all→pending→running→completed→failed).
- Enter → detail view: metadata card (id/trace/branch/status/attempts/PR/error
  wrapped), stage timeline from JobEvents (`queued ✓ → preparing ✓ → running_agent ⠸`),
  log viewport tailing JobLogPath (poll 200 ms Cmd; follow toggle `F`, autoscroll
  unless scrolled up). Keys: `c` cancel (inline y/n confirm), `r` retry (failed
  only), `esc` back.
- `n`: new manual job — textinput flow (issue number [blank = repo-level] →
  instructions) → Trigger.

### Activity tab
Scrolling feed of Notifications (time · job(8) · stage · message), viewport,
newest at bottom, autoscroll semantics as above.

Global keys: `p` pause/resume (header reflects ● watching / ⏸ paused), `q`/ctrl-c
quit (returns; watch then engine.Stop()s), `?` toggles full help.

Errors from Backend → transient footer notice (3 s), never a crash.

## Required tests (drive Update with messages; fake Backend records calls)

- Notification message appends to activity + triggers jobs refresh.
- Filter cycling; enter opens detail and starts log tail Cmd.
- Cancel confirm: `c` then `y` → one Cancel call; `c` then `n` → zero.
- `n` flow produces Trigger with parsed issue number and instructions.
- `p` toggles Pause/Resume calls; header text switches.
- WindowSizeMsg at 40×10 and 200×60 → no panic, non-empty View().
- Autoscroll preserved/pinned logic on log append.
