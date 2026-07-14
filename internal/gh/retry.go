package gh

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// retryTransport wraps an http.RoundTripper with retry/backoff for GitHub
// API calls.
//
// Key invariant (see docs/core.md and spec 13): GET requests always retry on
// 429, 5xx, and transport errors. Mutating requests (anything but GET/HEAD)
// only retry on 429 or on a transport error that occurred before any
// response was received — never after a 5xx response, to avoid
// double-posting comments/PRs.
type retryTransport struct {
	next       http.RoundTripper
	maxRetries int
	baseDelay  time.Duration
	logger     *slog.Logger

	// sleep, when non-nil, replaces the real timer-based wait. Used by tests
	// to avoid real backoff delays.
	sleep func(ctx context.Context, d time.Duration) error
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	isMutating := req.Method != http.MethodGet && req.Method != http.MethodHead

	// A body that cannot be replayed (no GetBody) makes any retry unsafe
	// because the first attempt consumes it. go-github always buffers its
	// request bodies, so this only disables retries for exotic hand-built
	// requests.
	if req.Body != nil && req.GetBody == nil {
		return t.next.RoundTrip(req)
	}

	for attempt := 0; ; attempt++ {
		attemptReq := req
		if attempt > 0 {
			attemptReq = req.Clone(req.Context())
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				attemptReq.Body = body
			}
		}

		resp, err := t.next.RoundTrip(attemptReq)

		retry, delay := t.shouldRetry(attempt, isMutating, resp, err)
		if !retry {
			return resp, err
		}

		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}

		if t.logger != nil {
			t.logger.Warn("retrying github request",
				slog.String("method", req.Method),
				slog.String("url", req.URL.String()),
				slog.Int("attempt", attempt+1),
				slog.Duration("delay", delay),
			)
		}

		if werr := t.wait(req.Context(), delay); werr != nil {
			return nil, werr
		}
	}
}

// shouldRetry decides whether attemptResp/attemptErr from the given
// (0-indexed) attempt warrants another try, and if so, how long to wait
// first.
func (t *retryTransport) shouldRetry(attempt int, isMutating bool, resp *http.Response, err error) (bool, time.Duration) {
	if attempt >= t.maxRetries {
		return false, 0
	}

	if err != nil {
		// Transport error: no response was ever received, so it's always
		// safe to retry, even for mutating requests.
		return true, t.backoff(attempt, nil)
	}

	if resp == nil {
		return false, 0
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return true, t.backoff(attempt, resp)
	case resp.StatusCode >= 500:
		if isMutating {
			// A response was received; retrying now risks double-posting.
			return false, 0
		}
		return true, t.backoff(attempt, resp)
	default:
		return false, 0
	}
}

// backoff computes the delay before the next attempt: the Retry-After
// header if present, otherwise exponential backoff (1s, 2s, 4s, ...) plus
// jitter.
func (t *retryTransport) backoff(attempt int, resp *http.Response) time.Duration {
	if resp != nil {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
				return time.Duration(secs) * time.Second
			}
			if when, err := http.ParseTime(ra); err == nil {
				if d := time.Until(when); d > 0 {
					return d
				}
			}
		}
	}

	base := t.baseDelay << attempt // 1s, 2s, 4s for attempt 0, 1, 2
	jitter := time.Duration(rand.Float64() * float64(base) * 0.5)
	return base + jitter
}

func (t *retryTransport) wait(ctx context.Context, d time.Duration) error {
	if t.sleep != nil {
		return t.sleep(ctx, d)
	}

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
