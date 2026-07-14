# Spec 22 — `internal/llm` (Wave 2c)

Single-turn completions via direct provider REST (no SDKs, no LangChain), plus the
commit-message/changelog service consumed by gitops. Implements `core.LLM`
(frozen, `01-interfaces.md`). stdlib `net/http` + `encoding/json` only.

## Client

```go
func New(logger *slog.Logger, opts ...Option) *Client   // implements core.LLM
// Option: WithBaseURL(provider, url) — per-provider override for tests.
// Default endpoints:
//   openai:       POST {base=https://api.openai.com}/v1/chat/completions
//                 {"model":…, "messages":[{"role":"user","content":prompt}],
//                  "max_completion_tokens":…, "temperature":…}  → choices[0].message.content
//   anthropic:    POST {base=https://api.anthropic.com}/v1/messages
//                 headers x-api-key, anthropic-version: 2023-06-01
//                 {"model":…, "max_tokens":…, "messages":[{"role":"user","content":prompt}]}
//                 → content[0].text
//   google-genai: POST {base=https://generativelanguage.googleapis.com}/v1beta/models/{model}:generateContent
//                 header x-goog-api-key
//                 {"contents":[{"parts":[{"text":prompt}]}],"generationConfig":{"maxOutputTokens":…,"temperature":…}}
//                 → candidates[0].content.parts[0].text
```

- Timeout 60 s. One retry on 429/5xx/transport error with 2 s backoff.
- MaxTokens 0 → default 1024. Unknown provider → error naming valid ones.
- Never log the prompt at info level (may contain code); debug only, truncated 500
  chars. Never log the API key.
- Temperature: omit the field entirely for openai when 0? No — send as-is; but note:
  if openai rejects `temperature` for the model (some reasoning models), retry once
  without the field (detect via 400 containing "temperature").

## Commit message service (consumed by gitops as `CommitMessager`)

The consumer-side interface lives in gitops (`gitops.CommitMessager`); this package
provides the concrete implementation whose method set matches it structurally —
signature is frozen:

```go
// GenerateBoth(ctx context.Context, job core.Job, diff string) (subject, changelog string)

type CommitMessageService struct{ /* llm core.LLM; resolve func(repo string) (core.AgentConfig-ish low-tier cfg) */ }
func NewCommitMessageService(llm core.LLM, resolve ResolveFunc, logger *slog.Logger) *CommitMessageService
// ResolveFunc gives per-repo (provider, modelLow, temperature, apiKey); wired by daemon
// from config.ResolveRepo + env.ProviderKey.
```

`GenerateBoth` behavior (port of v1 `commit_message.py` + CLT-AR-05 cache):
1. Trim diff to 60 000 chars.
2. No model configured or empty diff → fallback:
   subject `"Apply <kind> changes for <issueID>"`, changelog `"- Automated changes by Knight."`.
3. Cache: key `sha256(model + "\x00" + diff)`, in-memory LRU (size 32) — a retry of the
   same finalize must reuse the previous result, not re-ask the LLM.
4. Prompt (verbatim from v1, adjusted field names):

```
Based on the task and git diff below, produce a JSON object with exactly two keys:
  "commit": a single imperative-mood commit message subject line (<=72 chars)
  "changelog": a markdown bullet list of what changed (max 8 items, plain "- item" format)

Return only the JSON object, no markdown fences or extra text.

Task type: <job.Kind>
Issue id: <job.IssueID or "none">
Instructions: <job.Instructions or "none">
Diff:
<diff>
```

5. Parse response: strip markdown fences if present, `json.Unmarshal`; `commit` first
   line only, trimmed; `changelog` string or []string (join "\n"). Any error / empty →
   fallback (never propagate an error — commit messages must not fail a job).
6. GenerateBoth never returns an error by design; log failures at warn.

## Required tests (httptest per provider)

- Each provider: request body/headers exactly as specced (assert JSON), response
  parsed to text.
- Retry on 500 then success; 401 → immediate error mentioning the provider and hinting
  at `knight init` / .env key.
- openai temperature-rejection retry (400 with "temperature" → second call without it).
- GenerateBoth: happy path (subject+changelog parsed); fenced response tolerated;
  malformed JSON → fallback; empty diff → fallback without HTTP call (assert 0 requests);
  cache hit (2nd identical call → 1 HTTP request total); list-changelog joined.
