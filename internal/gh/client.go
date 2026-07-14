package gh

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v75/github"
)

// Client wraps *github.Client with retry/backoff, conditional-request
// support, and local DTOs so that no other Knight package needs to import
// go-github directly.
type Client struct {
	gc     *github.Client
	logger *slog.Logger

	mu          sync.Mutex
	cachedLogin string // AuthenticatedUser is cached after its first success.
}

// Option configures a Client at construction time.
type Option func(*clientConfig)

type clientConfig struct {
	baseURL string
}

// WithBaseURL overrides the GitHub API base URL. Intended for pointing the
// client at an httptest server in tests and at GitHub Enterprise base URLs
// in e2e runs.
func WithBaseURL(baseURL string) Option {
	return func(c *clientConfig) {
		c.baseURL = baseURL
	}
}

// New constructs a Client authenticated with a GitHub personal access
// token. The underlying HTTP client has a 30 s timeout and retries
// transient failures (see retryTransport).
func New(token string, logger *slog.Logger, opts ...Option) *Client {
	cfg := &clientConfig{}
	for _, opt := range opts {
		opt(cfg)
	}

	httpClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &retryTransport{
			next:       http.DefaultTransport,
			maxRetries: 3,
			baseDelay:  time.Second,
			logger:     logger,
		},
	}

	gc := github.NewClient(httpClient).WithAuthToken(token)

	if cfg.baseURL != "" {
		u, err := url.Parse(cfg.baseURL)
		if err != nil {
			// New has no error return (frozen signature); being loud beats
			// silently falling back to api.github.com.
			logger.Warn("invalid gh base URL; falling back to api.github.com",
				slog.String("base_url", cfg.baseURL),
				slog.String("error", err.Error()),
			)
		} else {
			if !strings.HasSuffix(u.Path, "/") {
				u.Path += "/"
			}
			gc.BaseURL = u
		}
	}

	return &Client{gc: gc, logger: logger}
}

// AuthenticatedUser returns the login of the token's owner (GET /user).
// The result is cached in-memory after the first successful call.
func (c *Client) AuthenticatedUser(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.cachedLogin != "" {
		login := c.cachedLogin
		c.mu.Unlock()
		return login, nil
	}
	c.mu.Unlock()

	user, _, err := c.gc.Users.Get(ctx, "")
	if err != nil {
		return "", fmt.Errorf("getting authenticated user: %w", err)
	}

	login := user.GetLogin()
	c.mu.Lock()
	c.cachedLogin = login
	c.mu.Unlock()

	return login, nil
}

// TokenScopes reports the OAuth scopes granted to the PAT, read from the
// X-OAuth-Scopes header on GET /user. Used by `knight doctor`.
func (c *Client) TokenScopes(ctx context.Context) ([]string, error) {
	req, err := c.gc.NewRequest(http.MethodGet, "user", nil)
	if err != nil {
		return nil, fmt.Errorf("building token scopes request: %w", err)
	}

	resp, err := c.gc.Do(ctx, req, &github.User{})
	if err != nil {
		return nil, fmt.Errorf("getting token scopes: %w", err)
	}

	raw := resp.Header.Get("X-OAuth-Scopes")
	if raw == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	scopes := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			scopes = append(scopes, p)
		}
	}
	return scopes, nil
}

// RateLimit returns the remaining core-category request budget and its
// reset time.
func (c *Client) RateLimit(ctx context.Context) (int, time.Time, error) {
	limits, _, err := c.gc.RateLimit.Get(ctx)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("getting rate limit: %w", err)
	}
	if limits.Core == nil {
		return 0, time.Time{}, fmt.Errorf("rate limit response missing core category")
	}
	return limits.Core.Remaining, limits.Core.Reset.Time, nil
}
