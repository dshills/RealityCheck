package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	openai "github.com/openai/openai-go"
	"google.golang.org/genai"
)

// DefaultTimeout bounds a run's model calls, retries included, in the CLI
// and DefaultCheckOptions. Eval calls took up to three minutes on small
// inputs, and a large report from a reasoning model can take several.
const DefaultTimeout = 10 * time.Minute

// ErrTimeout is returned when a run's model calls did not finish within
// Options.Timeout. The caller should exit with code 4.
var ErrTimeout = errors.New("llm: model calls did not finish within the timeout")

// Retry policy for transient provider failures. The SDKs' own retries are
// turned off so that every provider follows this one policy and attempts
// are not multiplied. Variables so tests can shorten the waits.
var (
	maxAttempts  = 3
	retryBase    = 2 * time.Second
	maxRetryWait = 60 * time.Second
	sleep        = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
)

// transient reports whether a failed call is worth repeating, why (for the
// warning), and how long the provider asked to wait, if it said. A call is
// never repeated once ctx is done: the caller gave up or --timeout ran out.
func transient(ctx context.Context, err error) (retry bool, reason string, after time.Duration) {
	if err == nil || ctx.Err() != nil {
		return false, "", 0
	}
	if status, header, ok := httpStatus(err); ok {
		reason = fmt.Sprintf("HTTP %d", status)
		switch header.Get("x-should-retry") {
		case "true":
			return true, reason, retryAfter(header)
		case "false":
			return false, reason, 0
		}
		switch {
		case status == http.StatusRequestTimeout, status == http.StatusConflict,
			status == http.StatusTooManyRequests, status >= 500:
			return true, reason, retryAfter(header)
		case status == http.StatusPaymentRequired && strings.Contains(err.Error(), "in_flight_budget_exhausted"):
			// OpenRouter refuses requests beyond what the account's credit
			// covers in flight; it clears as other requests finish.
			return true, "OpenRouter in-flight budget exhausted", retryAfter(header)
		}
		return false, reason, 0
	}
	var me *modelError
	if errors.As(err, &me) {
		return me.transient(), "model error in a 200 response", 0
	}
	msg := err.Error()
	if strings.Contains(msg, "received error while streaming") {
		// Anthropic sends overload and server errors as stream events after
		// a 200, which the SDK does not retry.
		for _, kind := range []string{"overloaded_error", "api_error", "rate_limit_error"} {
			if strings.Contains(msg, kind) {
				return true, kind + " while streaming", 0
			}
		}
		return false, "", 0
	}
	var opErr *net.OpError
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EPIPE):
		return true, "connection error", 0
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return true, "connection closed early", 0
	case errors.As(err, &opErr), errors.As(err, &netErr) && netErr.Timeout():
		// A dial, DNS, or read failure, or a network timeout; not a TLS
		// certificate or URL error, which would fail again.
		return true, "network error", 0
	case strings.Contains(msg, "connection reset"), strings.Contains(msg, "GOAWAY"), strings.Contains(msg, "stream error: stream ID"):
		return true, "connection error", 0
	}
	return false, "", 0
}

// httpStatus extracts the HTTP status and headers of a provider API error.
func httpStatus(err error) (int, http.Header, bool) {
	var ae *anthropic.Error
	if errors.As(err, &ae) {
		return ae.StatusCode, responseHeader(ae.Response), true
	}
	var oe *openai.Error
	if errors.As(err, &oe) {
		return oe.StatusCode, responseHeader(oe.Response), true
	}
	var ge genai.APIError
	if errors.As(err, &ge) && ge.Code != 0 {
		return ge.Code, http.Header{}, true
	}
	var gp *genai.APIError
	if errors.As(err, &gp) && gp.Code != 0 {
		return gp.Code, http.Header{}, true
	}
	return 0, nil, false
}

func responseHeader(r *http.Response) http.Header {
	if r == nil {
		return http.Header{}
	}
	return r.Header
}

// retryAfter reads Retry-After-Ms or Retry-After (seconds or an HTTP date).
func retryAfter(h http.Header) time.Duration {
	if v := h.Get("Retry-After-Ms"); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil && ms > 0 {
			return time.Duration(ms * float64(time.Millisecond))
		}
	}
	if v := h.Get("Retry-After"); v != "" {
		if s, err := strconv.ParseFloat(v, 64); err == nil && s > 0 {
			return time.Duration(s * float64(time.Second))
		}
		if t, err := http.ParseTime(v); err == nil {
			return time.Until(t)
		}
	}
	return 0
}

// backoff is the wait before attempt n+1: retryBase doubled per attempt
// with ±25% jitter, at most maxRetryWait, and never less than the provider
// asked for (callWithRetry does not retry when it asked for more than
// maxRetryWait).
func backoff(attempt int, after time.Duration) time.Duration {
	d := retryBase << (attempt - 1)
	d = time.Duration(float64(d) * (0.75 + rand.Float64()/2)) // #nosec G404 -- jitter, not security
	return max(min(d, maxRetryWait), after)
}

// callWithRetry makes a call, repeating it after transient failures up to
// maxAttempts in all. It does not wait past ctx's deadline: when the wait
// would end after it, the last error is returned at once. It returns the
// number of repeated attempts and whether a failed attempt may have been
// charged (it failed after the provider accepted the request).
func callWithRetry(ctx context.Context, warnf func(string, ...any), call func() (Response, error)) (resp Response, retries int, maybeCharged bool, err error) {
	for attempt := 1; ; attempt++ {
		resp, err = call()
		if err == nil {
			return resp, retries, maybeCharged, nil
		}
		retry, reason, after := transient(ctx, err)
		if !retry || attempt >= maxAttempts || after > maxRetryWait {
			// A provider asking for a longer pause than maxRetryWait would
			// only refuse an earlier retry; its error says when to come back.
			return resp, retries, maybeCharged, err
		}
		if _, _, isHTTP := httpStatus(err); !isHTTP {
			maybeCharged = true
		}
		wait := backoff(attempt, after)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
			return resp, retries, maybeCharged, err
		}
		warnf("%s: %v; retrying in %s (attempt %d of %d)", reason, err, wait.Round(100*time.Millisecond), attempt+1, maxAttempts)
		if serr := sleep(ctx, wait); serr != nil {
			return resp, retries, maybeCharged, fmt.Errorf("%w; stopped waiting to retry: %w", err, serr)
		}
		retries++
	}
}
