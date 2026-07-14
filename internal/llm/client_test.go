package llm

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prnsh/knight/internal/core"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestComplete_OpenAI_RequestAndResponse(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"hello from openai"}}]}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("openai", srv.URL))
	out, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider:    "openai",
		Model:       "gpt-5",
		Prompt:      "say hi",
		MaxTokens:   50,
		Temperature: 0.2,
		APIKey:      "sk-test",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if out != "hello from openai" {
		t.Errorf("got %q", out)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotBody["model"] != "gpt-5" {
		t.Errorf("model = %v", gotBody["model"])
	}
	if gotBody["max_completion_tokens"] != float64(50) {
		t.Errorf("max_completion_tokens = %v", gotBody["max_completion_tokens"])
	}
	if gotBody["temperature"] != 0.2 {
		t.Errorf("temperature = %v", gotBody["temperature"])
	}
	msgs, ok := gotBody["messages"].([]any)
	if !ok || len(msgs) != 1 {
		t.Fatalf("messages = %v", gotBody["messages"])
	}
	msg := msgs[0].(map[string]any)
	if msg["role"] != "user" || msg["content"] != "say hi" {
		t.Errorf("message = %v", msg)
	}
}

func TestComplete_Anthropic_RequestAndResponse(t *testing.T) {
	var gotPath string
	var gotAPIKey, gotVersion string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"content":[{"text":"hello from anthropic"}]}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("anthropic", srv.URL))
	out, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider: "anthropic",
		Model:    "claude-x",
		Prompt:   "say hi",
		APIKey:   "ak-test",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if out != "hello from anthropic" {
		t.Errorf("got %q", out)
	}
	if gotPath != "/v1/messages" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAPIKey != "ak-test" {
		t.Errorf("x-api-key = %q", gotAPIKey)
	}
	if gotVersion != anthropicVersion {
		t.Errorf("anthropic-version = %q", gotVersion)
	}
	if gotBody["model"] != "claude-x" {
		t.Errorf("model = %v", gotBody["model"])
	}
	// MaxTokens 0 -> default 1024.
	if gotBody["max_tokens"] != float64(1024) {
		t.Errorf("max_tokens = %v", gotBody["max_tokens"])
	}
}

func TestComplete_Google_RequestAndResponse(t *testing.T) {
	var gotPath string
	var gotAPIKey string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"hello from gemini"}]}}]}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("google-genai", srv.URL))
	out, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider:    "google-genai",
		Model:       "gemini-x",
		Prompt:      "say hi",
		MaxTokens:   99,
		Temperature: 0.5,
		APIKey:      "gk-test",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if out != "hello from gemini" {
		t.Errorf("got %q", out)
	}
	if gotPath != "/v1beta/models/gemini-x:generateContent" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAPIKey != "gk-test" {
		t.Errorf("x-goog-api-key = %q", gotAPIKey)
	}
	contents, ok := gotBody["contents"].([]any)
	if !ok || len(contents) != 1 {
		t.Fatalf("contents = %v", gotBody["contents"])
	}
	genCfg, ok := gotBody["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("generationConfig = %v", gotBody["generationConfig"])
	}
	if genCfg["maxOutputTokens"] != float64(99) {
		t.Errorf("maxOutputTokens = %v", genCfg["maxOutputTokens"])
	}
	if genCfg["temperature"] != 0.5 {
		t.Errorf("temperature = %v", genCfg["temperature"])
	}
}

func TestComplete_RetriesOn500ThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":"boom"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"content":[{"text":"ok after retry"}]}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("anthropic", srv.URL))
	out, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider: "anthropic",
		Model:    "claude-x",
		Prompt:   "hi",
		APIKey:   "ak",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if out != "ok after retry" {
		t.Errorf("got %q", out)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("calls = %d, want 2", got)
	}
}

func TestComplete_401ImmediateError(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("openai", srv.URL))
	_, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider: "openai",
		Model:    "gpt-5",
		Prompt:   "hi",
		APIKey:   "bad-key",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "openai") {
		t.Errorf("error should mention provider: %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "knight init") && !strings.Contains(err.Error(), ".env") {
		t.Errorf("error should hint at knight init / .env: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d, want 1 (no retry on 401)", got)
	}
}

func TestComplete_OpenAI_TemperatureRejectionRetry(t *testing.T) {
	var calls int32
	var sawTemperature []bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		body, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		json.Unmarshal(body, &parsed)
		_, hasTemp := parsed["temperature"]
		sawTemperature = append(sawTemperature, hasTemp)

		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'temperature' is not supported with this model."}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok without temperature"}}]}`))
	}))
	defer srv.Close()

	c := New(testLogger(), WithBaseURL("openai", srv.URL))
	out, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider:    "openai",
		Model:       "o1",
		Prompt:      "hi",
		Temperature: 0.7,
		APIKey:      "sk",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if out != "ok without temperature" {
		t.Errorf("got %q", out)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
	if len(sawTemperature) != 2 || sawTemperature[0] != true || sawTemperature[1] != false {
		t.Errorf("sawTemperature = %v, want [true false]", sawTemperature)
	}
}

func TestComplete_UnknownProvider(t *testing.T) {
	c := New(testLogger())
	_, err := c.Complete(context.Background(), core.CompletionRequest{
		Provider: "bogus",
		Model:    "x",
		Prompt:   "hi",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"openai", "anthropic", "google-genai"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention valid provider %q", err.Error(), want)
		}
	}
}
