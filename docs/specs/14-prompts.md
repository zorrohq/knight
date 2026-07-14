# Spec 14 — `internal/prompts` (REV 2, new)

Editable prompt templates: embedded defaults, materialized to `~/.knight/prompts/`
as `.md` files the user can edit (via `$EDITOR` through the CLI or directly).
Go `text/template` rendering. Depends on stdlib only.

## Templates (embedded under `internal/prompts/defaults/`, same names in PromptsDir)

| Name | File | Purpose / template variables |
|---|---|---|
| `system` | `system.md` | Implement-mode system prompt. Vars: `.WorktreePath .Branch .BaseBranch .Repo .AgentsMD .IsContinuation` |
| `plan` | `plan.md` | Plan-mode system prompt. Vars: `.WorktreePath .Repo .BaseBranch .AgentsMD` |
| `continuation` | `continuation.md` | Whole prompt for continuation runs. Vars: `.WorktreePath .Branch .Instructions` |
| `followup` | `followup.md` | Self-review follow-up message. No vars. |
| `claude-orchestrator` | `claude-orchestrator.md` | Appended to the system/plan prompt ONLY for the claude harness. No vars. |

Default contents:

- `system.md` / `plan.md` / `continuation.md` / `followup.md`: the v1 texts already
  quoted verbatim in `specs/40-watch.md` §Prompts — transcribe them into templates,
  replacing the interpolated values with the template vars above (e.g.
  `` `{{.WorktreePath}}` ``). `system.md` contains the AGENTS.md section via
  `{{.AgentsMD}}` (the CALLER passes the fully-rendered section, i.e. either
  "## Repository Rules (AGENTS.md)\n\n<content>" or the "No AGENTS.md found." fallback
  — keep that logic in watch, not in the template) and the conversation-context block
  guarded by `{{if .IsContinuation}}…{{end}}`.
- `claude-orchestrator.md` default:

```markdown
## Orchestration

You support subagents. For multi-part or parallelizable tasks, act as an
orchestrator: break the task into independent pieces and delegate them to
subagents (e.g. via your Task/Agent tooling), then integrate and verify the
results yourself. For small, focused tasks, just do the work directly — do not
spawn subagents for trivial changes.
```

## API

```go
type Store struct{ /* dir string */ }
func NewStore(promptsDir string) *Store

func (s *Store) Ensure() error
// Write any MISSING template files from embedded defaults (never overwrite
// user-edited files). Called by init and watch startup.
func (s *Store) List() ([]Info, error)     // Info{Name, Path string; Modified bool}
// Modified = differs from the embedded default.
func (s *Store) Render(name string, data any) (string, error)
// Parse the on-disk file (fall back to embedded default if missing/unreadable —
// with a warning via returned error type? No: fall back silently is dangerous;
// return the render of the on-disk file, and a wrapped error if the file exists
// but fails to parse — the caller fails the job with a clear "fix or reset the
// template" message).
func (s *Store) Reset(name string) error   // overwrite file with embedded default
func (s *Store) Path(name string) (string, error) // for `knight prompts edit`
func Names() []string
```

Unknown template name → error listing valid names.

## Required tests

- Ensure materializes all defaults; second Ensure doesn't clobber an edited file.
- Render with vars (system.md renders worktree/branch; continuation renders
  instructions); template syntax error in user file → error mentioning the file path
  and `knight prompts reset`.
- List marks edited file Modified=true.
- Reset restores byte-identical default.
- Embedded defaults themselves parse and render with zero-value data (golden
  smoke test for each name).
