package llm

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/prnsh/knight/internal/core"
)

// maxDiffChars is the diff length CommitMessageService trims prompts to
// before sending them to the LLM (ported from v1 commit_message.py).
const maxDiffChars = 60000

// commitCacheSize bounds the in-memory LRU cache of generated commit
// messages (CLT-AR-05): a retry of the same finalize must reuse the
// previous result rather than re-asking the LLM.
const commitCacheSize = 32

// ResolveFunc resolves the low-tier LLM configuration to use for a given
// repo ("owner/name"). provider/model may be "" if no model is configured
// for the repo, in which case CommitMessageService falls back without
// calling the LLM.
type ResolveFunc func(repo string) (provider, model, apiKey string, temperature float64)

// commitResult is the cached (subject, changelog) pair for a given cache key.
type commitResult struct {
	subject   string
	changelog string
}

// CommitMessageService generates a commit subject line and changelog bullet
// list from a job and its diff, using an LLM. It never returns an error:
// any failure (no model configured, HTTP error, malformed response) falls
// back to a deterministic message so that commit-message generation can
// never fail a job.
type CommitMessageService struct {
	llm     core.LLM
	resolve ResolveFunc
	logger  *slog.Logger

	mu    sync.Mutex
	cache map[string]*list.Element // key -> element in order (front = most recent)
	order *list.List               // list of cacheEntry, front = most recently used
}

type cacheEntry struct {
	key    string
	result commitResult
}

// NewCommitMessageService builds a CommitMessageService.
func NewCommitMessageService(llm core.LLM, resolve ResolveFunc, logger *slog.Logger) *CommitMessageService {
	return &CommitMessageService{
		llm:     llm,
		resolve: resolve,
		logger:  logger,
		cache:   make(map[string]*list.Element),
		order:   list.New(),
	}
}

// GenerateBoth produces a commit subject and changelog for job's diff. It
// never returns an error: failures are logged at warn and a fallback
// message is returned instead.
func (s *CommitMessageService) GenerateBoth(ctx context.Context, job core.Job, diff string) (subject, changelog string) {
	fallbackSubject := fmt.Sprintf("Apply %s changes for %s", fallbackKind(job), fallbackIssueID(job))
	const fallbackChangelog = "- Automated changes by Knight."

	if len(diff) > maxDiffChars {
		diff = diff[:maxDiffChars]
	}

	provider, model, apiKey, temperature := s.resolve(job.Repo)
	if model == "" || strings.TrimSpace(diff) == "" {
		return fallbackSubject, fallbackChangelog
	}

	cacheKey := commitCacheKey(model, diff)
	if cached, ok := s.cacheGet(cacheKey); ok {
		return cached.subject, cached.changelog
	}

	prompt := buildCommitPrompt(job, diff)

	resp, err := s.llm.Complete(ctx, core.CompletionRequest{
		Provider:    provider,
		Model:       model,
		Prompt:      prompt,
		Temperature: temperature,
		APIKey:      apiKey,
	})
	if err != nil {
		s.logger.Warn("commit message generation failed", slog.String("job_id", job.ID), slog.String("error", err.Error()))
		return fallbackSubject, fallbackChangelog
	}

	subj, log, ok := parseCommitResponse(resp)
	if !ok {
		s.logger.Warn("commit message response unparseable, using fallback", slog.String("job_id", job.ID))
		return fallbackSubject, fallbackChangelog
	}

	s.cachePut(cacheKey, commitResult{subject: subj, changelog: log})
	return subj, log
}

func fallbackKind(job core.Job) string {
	if job.Kind != "" {
		return string(job.Kind)
	}
	return "unknown"
}

func fallbackIssueID(job core.Job) string {
	if job.IssueID != "" {
		return job.IssueID
	}
	return "none"
}

func buildCommitPrompt(job core.Job, diff string) string {
	issueID := job.IssueID
	if issueID == "" {
		issueID = "none"
	}
	instructions := job.Instructions
	if instructions == "" {
		instructions = "none"
	}

	var b strings.Builder
	b.WriteString("Based on the task and git diff below, produce a JSON object with exactly two keys:\n")
	b.WriteString("  \"commit\": a single imperative-mood commit message subject line (<=72 chars)\n")
	b.WriteString("  \"changelog\": a markdown bullet list of what changed (max 8 items, plain \"- item\" format)\n")
	b.WriteString("\n")
	b.WriteString("Return only the JSON object, no markdown fences or extra text.\n")
	b.WriteString("\n")
	fmt.Fprintf(&b, "Task type: %s\n", job.Kind)
	fmt.Fprintf(&b, "Issue id: %s\n", issueID)
	fmt.Fprintf(&b, "Instructions: %s\n", instructions)
	b.WriteString("Diff:\n")
	b.WriteString(diff)
	return b.String()
}

// commitLLMResponse mirrors the two-key JSON object requested in the
// prompt. changelog may be a string or a list of strings in the raw LLM
// response, so it is decoded manually below.
type commitLLMResponse struct {
	Commit    string          `json:"commit"`
	Changelog json.RawMessage `json:"changelog"`
}

// parseCommitResponse parses the LLM's response, tolerating markdown code
// fences around the JSON object. Returns ok=false on any parse failure or
// empty result, signalling the caller to fall back.
func parseCommitResponse(resp string) (subject, changelog string, ok bool) {
	cleaned := stripFences(resp)

	var parsed commitLLMResponse
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return "", "", false
	}

	subject = firstLine(parsed.Commit)
	if subject == "" {
		return "", "", false
	}

	changelog, ok = decodeChangelog(parsed.Changelog)
	if !ok || changelog == "" {
		return "", "", false
	}

	return subject, changelog, true
}

func decodeChangelog(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}

	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return strings.TrimSpace(asString), true
	}

	var asList []string
	if err := json.Unmarshal(raw, &asList); err == nil {
		return strings.TrimSpace(strings.Join(asList, "\n")), true
	}

	return "", false
}

// stripFences removes a leading/trailing ```json / ``` fence if present.
func stripFences(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if idx := strings.Index(s, "\n"); idx != -1 {
		// Drop an optional language tag on the fence line (e.g. "json").
		firstLine := strings.TrimSpace(s[:idx])
		if firstLine == "" || !strings.ContainsAny(firstLine, "{}[]") {
			s = s[idx+1:]
		}
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	return strings.TrimSpace(s)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx != -1 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func commitCacheKey(model, diff string) string {
	h := sha256.Sum256([]byte(model + "\x00" + diff))
	return hex.EncodeToString(h[:])
}

func (s *CommitMessageService) cacheGet(key string) (commitResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	el, ok := s.cache[key]
	if !ok {
		return commitResult{}, false
	}
	s.order.MoveToFront(el)
	return el.Value.(*cacheEntry).result, true
}

func (s *CommitMessageService) cachePut(key string, result commitResult) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if el, ok := s.cache[key]; ok {
		el.Value.(*cacheEntry).result = result
		s.order.MoveToFront(el)
		return
	}

	el := s.order.PushFront(&cacheEntry{key: key, result: result})
	s.cache[key] = el

	for s.order.Len() > commitCacheSize {
		oldest := s.order.Back()
		if oldest == nil {
			break
		}
		s.order.Remove(oldest)
		delete(s.cache, oldest.Value.(*cacheEntry).key)
	}
}
