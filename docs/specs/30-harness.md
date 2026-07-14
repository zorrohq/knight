# Spec 30 — `internal/harness` — REV 2 (replaces 30-agent.md and 21-executor.md)

The `core.Harness` implementations. Both run **directly on the host** as
subprocesses in the worktree directory, inheriting the user's environment (that's
the point: claude uses the user's existing login, settings, and skills). Depends on
`internal/core` only. Package layout:

```
internal/harness/harness.go      // Registry: New(name, cfg…) (core.Harness, error); Names()
internal/harness/pi.go           // pi JSONL RPC harness (port of v1 service.py)
internal/harness/claude.go       // claude CLI stream-json harness
internal/harness/assets/plan_extension.ts  // verbatim copy of client_v1/knight/agents/plan_extension.ts (go:embed)
internal/harness/fake/fake.go    // scripted fake core.Harness for watch/tui tests
```

Common rules:
- `Available()`: `exec.LookPath(binary)`; error includes an install hint
  (pi: `npm install -g @mariozechner/pi-coding-agent`; claude: link to
  claude.com/claude-code).
- Subprocess env = `os.Environ()` + harness-specific additions. cwd = WorktreePath.
- `req.Config.ExtraArgs` appended to the command line verbatim.
- Timeout: `req.Timeout` (or ctx) expiring before natural completion → kill process
  group, return `RunResult{Status:"max_iterations_reached", FinalMessage:"Agent run
  timed out.", Iterations:<so far>}` with err == nil.
- Start processes with their own process group (`Setpgid`) and kill the group
  (harnesses spawn children).
- Stderr captured to a 4 KiB truncated buffer → RunResult.Stderr.
- `req.OnEvent` nil-safe; events truncated to 2000 chars.

## `pi` harness (port v1 `service.py` — the invariants in docs/core.md §1–3 are law)

Command: `pi --mode rpc --session-dir <tmp> --provider <p> --model <m>`
(+ `-e <planExtPath>` when Mode==plan). Details:

- provider mapping: `google-genai → google`, else passthrough.
- Missing Provider/Model/APIKey → return error BEFORE launching (the watcher turns
  this into a failed job with remediation).
- Env additions: `<PROVIDER_ENV_VAR>=req.Config.APIKey` (OPENAI_API_KEY /
  ANTHROPIC_API_KEY / GOOGLE_API_KEY), `NO_COLOR=1`.
- Session temp dir: `os.MkdirTemp("", "knight-pi-")`; when req.SessionPath exists,
  copy its CONTENT into `<tmp>/<original file name>` (SessionPath content = pi
  session JSONL; the original pi file name is preserved in the store's SessionFile
  and passed via… simplest: name it `session.jsonl` always — pi accepts any name;
  keep that). Plan mode: write the embedded plan extension to `<tmp>/plan_extension.ts`
  and pass that path to `-e`. Remove tmp dir when done.
- Stdin writes in order: set_auto_compaction(true), set_auto_retry(true),
  follow_up (only when req.FollowUp != ""), then EITHER switch_session (continuation:
  SessionPath existed and Mode != plan) OR prompt.
- Single reader goroutine (bufio.Scanner, 10 MiB max token) handling, exactly as v1:
  - switch_session wait: hold the prompt until `{"type":"response","command":
    "switch_session"}`; 30 s deadline (timer-based so an idle stream still fires)
    then send anyway with a warning. Keep auto-responding to UI requests while
    waiting.
  - `extension_ui_request`: confirm → `{"type":"extension_ui_response","id":…,
    "confirmed":true}`; select/input/editor → `{…,"value":options[0] or ""}`.
  - tool_execution_start/end → OnEvent tool_start/tool_end (+iterations++ on end;
    result text from `result.content[0].text`, guard nils).
  - message_end (assistant) → capture first text block as finalMessage; OnEvent.
  - agent_end → record reason, break.
- After agent_end or timeout: close stdin, kill process group, wait. Exit code
  is irrelevant post-kill (v1 killed too).
- Status mapping: no agent_end → "error"; reason contains "max" →
  "max_iterations_reached"; contains "error" → "error"; else "completed".
  FinalMessage fallback "Agent run completed.".
- Session capture (Mode != plan): newest `*.jsonl` in tmp dir → SessionData +
  SessionFile. Plan mode: nil (invariant #8).

## `claude` harness

Uses Claude Code's headless mode. **Verify flags against `claude --help` on this
machine before finalizing** (claude is installed); adjust ONLY flag spellings if
they differ, and note it in your report.

Command (fresh run):
`claude -p <prompt> --output-format stream-json --verbose --dangerously-skip-permissions --append-system-prompt <system>`
plus `--model <m>` when Config.Model != "".

- The watcher passes `req.Prompt` PRE-SPLIT via a convention: this harness receives
  the full prompt in req.Prompt and the system portion is NOT separable — so
  instead: claude.go sends req.Prompt as the positional prompt and does NOT use
  --append-system-prompt… **Decision (frozen)**: keep the Harness interface uniform —
  everything goes in the positional prompt; do not use --append-system-prompt. The
  prompt templates already produce one combined document; pi gets it the same way.
- Continuation: SessionPath content (a claude session id string, trimmed) →
  `--resume <id>` and prompt = req.Prompt (the watcher builds the short continuation
  prompt).
- FollowUp: claude has no queued-follow-up equivalent; when req.FollowUp != "",
  append to the prompt: `"\n\n---\n\nBefore finishing: " + req.FollowUp`.
- Plan mode: no extension mechanism — the plan prompt template already restricts
  behavior; additionally pass `--disallowedTools` for edit-ish tools? NO (frozen):
  keep prompt-level only; the watcher discards non-PLAN.md changes by skipping
  finalize in plan mode.
- Parse stream-json lines (one JSON object per line):
  - `{"type":"system","subtype":"init",…"session_id":…}` → capture session id;
    OnEvent info "session <id>".
  - `{"type":"assistant","message":{"content":[…]}}` → for each block:
    `tool_use` → OnEvent tool_start (Tool=name); `text` → running candidate for
    finalMessage + OnEvent assistant_message.
  - `{"type":"user",…}` (tool results) → OnEvent tool_end (Err from
    is_error when present); iterations++ per tool result.
  - `{"type":"result","subtype":…,"result":…,"num_turns":…,"is_error":…}` →
    final: subtype "success" → completed (FinalMessage = result field when
    non-empty); "error_max_turns" → max_iterations_reached; other/is_error →
    error. Iterations = num_turns when present.
- Process exits by itself after result; wait with timeout, kill group on overrun.
- SessionData = []byte(sessionID), SessionFile = "claude.session" (Mode != plan);
  nil for plan mode.
- Non-zero exit with no result event → Status "error", FinalMessage from stderr
  tail.

## Registry

```go
func New(name string, logger *slog.Logger) (core.Harness, error) // "pi"|"claude"; error lists valid names
func Names() []string // {"claude","pi"}
```

## `fake` sub-package

`fake.Harness{Script func(req core.RunRequest) (core.RunResult, error); Recorded []core.RunRequest; NameStr string}`
implementing core.Harness — used by watch/tui/e2e tests. Also a helper
`fake.WriteFile(worktree, name, content)` convenience? No — keep it minimal: just
the scripted harness (tests write files themselves inside Script).

## Required tests (no real pi/claude binaries; fake the subprocess)

Factor subprocess creation behind an internal `startCmd` var (func) that tests
override to run a Go-based stub (`go run` helper via os.Args[0] TestHelperProcess
pattern or a shell script written to t.TempDir).

pi (stub emits scripted JSONL, mirrors spec-30-rev-1 tests):
1. Fresh run stdin sequence exact (auto_compaction, auto_retry, follow_up, prompt).
2. Continuation: prompt held until response/switch_session; deadline path sends anyway
   (shortened deadline injected).
3. UI auto-responses (confirm + select), including during switch wait.
4. Timeout → max_iterations_reached, err nil, process killed.
5. Status mapping table (max/error/absent/completed).
6. Plan mode: `-e` flag present, extension file written, no follow_up, SessionData nil.
7. Session capture newest jsonl; missing provider/model/key → pre-launch error.

claude (stub emits stream-json):
1. Fresh run: flags include -p, --output-format stream-json, --verbose,
   --dangerously-skip-permissions, --model when set; prompt positional.
2. Continuation: --resume with id read from SessionPath file content.
3. Event mapping: init→session captured; assistant text/tool_use, user tool
   results → OnEvent sequence + iterations; result success/error_max_turns/error.
4. FollowUp appended to prompt text.
5. SessionData == session id bytes; plan mode nil.
6. Nonzero exit without result → error status with stderr tail.

Registry: New("claude"/"pi"/"bogus"); Available error hints (LookPath miss).
