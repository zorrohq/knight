package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prnsh/knight/internal/core"
)

const (
	defaultOpenAIBaseURL    = "https://api.openai.com"
	defaultAnthropicBaseURL = "https://api.anthropic.com"
	defaultGoogleBaseURL    = "https://generativelanguage.googleapis.com"

	anthropicVersion = "2023-06-01"

	defaultMaxTokens = 1024
	requestTimeout   = 60 * time.Second
	retryBackoff     = 2 * time.Second
)

// Client implements core.LLM via direct provider REST calls (no SDKs).
type Client struct {
	logger *slog.Logger
	hc     *http.Client

	baseURLs map[string]string // provider -> base URL override
}

// Option configures a Client.
type Option func(*Client)

// WithBaseURL overrides the base URL for a given provider ("openai",
// "anthropic", "google-genai"). Intended for tests (httptest servers).
func WithBaseURL(provider, url string) Option {
	return func(c *Client) {
		c.baseURLs[provider] = url
	}
}

// New builds a Client. logger must not be nil.
func New(logger *slog.Logger, opts ...Option) *Client {
	c := &Client{
		logger:   logger,
		hc:       &http.Client{Timeout: requestTimeout},
		baseURLs: map[string]string{},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Client) baseURL(provider, def string) string {
	if v, ok := c.baseURLs[provider]; ok && v != "" {
		return v
	}
	return def
}

// Complete implements core.LLM.
func (c *Client) Complete(ctx context.Context, req core.CompletionRequest) (string, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxTokens
	}

	c.logger.Debug("llm completion request",
		slog.String("provider", req.Provider),
		slog.String("model", req.Model),
		slog.String("prompt_preview", truncate(req.Prompt, 500)),
	)

	switch req.Provider {
	case "openai":
		return c.completeOpenAI(ctx, req, maxTokens)
	case "anthropic":
		return c.completeAnthropic(ctx, req, maxTokens)
	case "google-genai":
		return c.completeGoogle(ctx, req, maxTokens)
	default:
		return "", fmt.Errorf("llm: unknown provider %q (valid: openai, anthropic, google-genai)", req.Provider)
	}
}

// -- OpenAI --------------------------------------------------------------

type openAIRequest struct {
	Model               string          `json:"model"`
	Messages            []openAIMessage `json:"messages"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	Temperature         *float64        `json:"temperature,omitempty"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *Client) completeOpenAI(ctx context.Context, req core.CompletionRequest, maxTokens int) (string, error) {
	url := c.baseURL("openai", defaultOpenAIBaseURL) + "/v1/chat/completions"

	temp := req.Temperature
	build := func(includeTemp bool) openAIRequest {
		body := openAIRequest{
			Model:               req.Model,
			Messages:            []openAIMessage{{Role: "user", Content: req.Prompt}},
			MaxCompletionTokens: maxTokens,
		}
		if includeTemp {
			body.Temperature = &temp
		}
		return body
	}

	headers := map[string]string{
		"Authorization": "Bearer " + req.APIKey,
	}

	respBody, status, err := c.doJSON(ctx, url, build(true), headers)
	if err != nil {
		return "", err
	}
	if status == http.StatusBadRequest && strings.Contains(strings.ToLower(string(respBody)), "temperature") {
		// Some reasoning models reject the temperature field. Retry once without it.
		respBody, status, err = c.doJSON(ctx, url, build(false), headers)
		if err != nil {
			return "", err
		}
	}
	if status != http.StatusOK {
		return "", providerError("openai", status, respBody)
	}

	var out openAIResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("llm: openai: decoding response: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("llm: openai: empty choices in response")
	}
	return out.Choices[0].Message.Content, nil
}

// -- Anthropic -------------------------------------------------------------

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	Messages  []anthropicMessage `json:"messages"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResponse struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

func (c *Client) completeAnthropic(ctx context.Context, req core.CompletionRequest, maxTokens int) (string, error) {
	url := c.baseURL("anthropic", defaultAnthropicBaseURL) + "/v1/messages"

	body := anthropicRequest{
		Model:     req.Model,
		MaxTokens: maxTokens,
		Messages:  []anthropicMessage{{Role: "user", Content: req.Prompt}},
	}

	headers := map[string]string{
		"x-api-key":         req.APIKey,
		"anthropic-version": anthropicVersion,
	}

	respBody, status, err := c.doJSON(ctx, url, body, headers)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", providerError("anthropic", status, respBody)
	}

	var out anthropicResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("llm: anthropic: decoding response: %w", err)
	}
	if len(out.Content) == 0 {
		return "", fmt.Errorf("llm: anthropic: empty content in response")
	}
	return out.Content[0].Text, nil
}

// -- Google Gen AI -----------------------------------------------------------

type googleRequest struct {
	Contents         []googleContent `json:"contents"`
	GenerationConfig googleGenConfig `json:"generationConfig"`
}

type googleContent struct {
	Parts []googlePart `json:"parts"`
}

type googlePart struct {
	Text string `json:"text"`
}

type googleGenConfig struct {
	MaxOutputTokens int     `json:"maxOutputTokens"`
	Temperature     float64 `json:"temperature"`
}

type googleResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

func (c *Client) completeGoogle(ctx context.Context, req core.CompletionRequest, maxTokens int) (string, error) {
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", c.baseURL("google-genai", defaultGoogleBaseURL), req.Model)

	body := googleRequest{
		Contents: []googleContent{{Parts: []googlePart{{Text: req.Prompt}}}},
		GenerationConfig: googleGenConfig{
			MaxOutputTokens: maxTokens,
			Temperature:     req.Temperature,
		},
	}

	headers := map[string]string{
		"x-goog-api-key": req.APIKey,
	}

	respBody, status, err := c.doJSON(ctx, url, body, headers)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", providerError("google-genai", status, respBody)
	}

	var out googleResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("llm: google-genai: decoding response: %w", err)
	}
	if len(out.Candidates) == 0 || len(out.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("llm: google-genai: empty candidates in response")
	}
	return out.Candidates[0].Content.Parts[0].Text, nil
}

// -- shared HTTP plumbing ----------------------------------------------------

// doJSON POSTs the JSON-encoded body to url with the given headers, retrying
// once on 429/5xx/transport error after a fixed backoff. It returns the raw
// response body and status code for the caller to interpret (so callers can
// implement provider-specific retry logic, e.g. openai's temperature
// rejection, on top of this).
func (c *Client) doJSON(ctx context.Context, url string, body any, headers map[string]string) ([]byte, int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, 0, fmt.Errorf("llm: encoding request: %w", err)
	}

	respBody, status, err := c.doOnce(ctx, url, payload, headers)
	if err == nil && status != http.StatusTooManyRequests && status < 500 {
		return respBody, status, nil
	}
	if err != nil || status == http.StatusTooManyRequests || status >= 500 {
		// One retry after backoff.
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(retryBackoff):
		}
		respBody, status, err = c.doOnce(ctx, url, payload, headers)
		if err != nil {
			return nil, 0, fmt.Errorf("llm: request failed after retry: %w", err)
		}
	}
	return respBody, status, nil
}

func (c *Client) doOnce(ctx context.Context, url string, payload []byte, headers map[string]string) ([]byte, int, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, fmt.Errorf("llm: building request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := c.hc.Do(httpReq)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("llm: reading response: %w", err)
	}
	return respBody, resp.StatusCode, nil
}

func providerError(provider string, status int, body []byte) error {
	if status == http.StatusUnauthorized {
		return fmt.Errorf("llm: %s: unauthorized (status 401) — check the %s API key configured via 'knight init' / .env: %s",
			provider, provider, truncate(string(body), 300))
	}
	return fmt.Errorf("llm: %s: request failed (status %d): %s", provider, status, truncate(string(body), 300))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
