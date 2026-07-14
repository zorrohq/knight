package core

import "context"

// CompletionRequest is the input to LLM.Complete.
type CompletionRequest struct {
	Provider    string // openai|anthropic|google-genai
	Model       string
	Prompt      string
	MaxTokens   int
	Temperature float64
	APIKey      string
}

// LLM performs a single-turn, non-streaming completion.
type LLM interface {
	Complete(ctx context.Context, req CompletionRequest) (string, error)
}
