package ghapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

// ErrRateLimited matches the error of a call GitHub refused for its rate limit, and of every call held unsent on that token after it.
var ErrRateLimited = errors.New("GitHub's rate limit is reached")

// A refusal holds its token for firstHold, doubled by each refusal in a row up to longestHold, ending sooner when GitHub names an earlier reset.
const (
	firstHold   = time.Minute
	longestHold = time.Hour
)

// maxRefusalBytes bounds the read of a 403's body, which only says whether it names a rate limit.
const maxRefusalBytes = 64 << 10

// RateLimited is a refused or held call's error, which wraps a handler.Waiting so the kit's handler answers the step waiting until the hold ends.
type RateLimited struct {
	// Until is when the hold ends, and zero once it has ended while no call has yet shown the limit passed.
	Until time.Time
}

func (e *RateLimited) Error() string {
	if e.Until.IsZero() {
		return "GitHub refused this token's calls for its rate limit, and no call has shown the limit passed since its hold ended"
	}
	return "GitHub refused this token's calls for its rate limit, so none is sent until " + e.Until.UTC().Format(time.RFC3339)
}

func (e *RateLimited) Is(target error) bool { return target == ErrRateLimited }

func (e *RateLimited) Unwrap() error {
	return &handler.Waiting{Detail: e.Error(), LookAgainAt: e.Until}
}

// Holds keeps each token GitHub rate-limited held, for every Client that shares it.
type Holds struct{ held *callhold.Holds }

// NewHolds holds tokens by the clock now; a block keeps one for its process, so every client on a token shares its hold.
func NewHolds(now func() time.Time) *Holds {
	return &Holds{held: callhold.New(now, firstHold, longestHold)}
}

type holdTransport struct {
	holds *Holds
	next  http.RoundTripper
}

func (t *holdTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	call, until, ok := t.holds.held.Admit(callhold.KeyOf(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")))
	if !ok {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &RateLimited{Until: until}
	}
	defer call.Inconclusive()
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode >= http.StatusInternalServerError {
		return resp, err
	}
	limited, err := rateLimitedAnswer(resp)
	if err != nil {
		return nil, err
	}
	if !limited {
		call.Answered()
		return resp, nil
	}
	return nil, &RateLimited{Until: call.Refused(func(now, until time.Time) time.Time {
		if reset, ok := resetTime(resp.Header, now); ok && reset.After(now) && reset.Before(until) {
			return reset
		}
		return until
	})}
}

// rateLimitedAnswer reads whether resp is GitHub's rate-limit refusal, closing its body when it is and restoring it for the caller when it is not.
func rateLimitedAnswer(resp *http.Response) (bool, error) {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		_ = resp.Body.Close()
		return true, nil
	case http.StatusForbidden:
	default:
		return false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRefusalBytes))
	if err != nil {
		_ = resp.Body.Close()
		return false, err
	}
	if refusesForGood(resp.StatusCode, resp.Header, answerMessage(body)) {
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
		return false, nil
	}
	_ = resp.Body.Close()
	return true, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

// resetTime is when GitHub says calls may resume: Retry-After's seconds from now, else X-RateLimit-Reset's epoch second.
func resetTime(header http.Header, now time.Time) (time.Time, bool) {
	if secs, err := strconv.ParseInt(header.Get("Retry-After"), 10, 64); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second), true
	}
	if secs, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && secs > 0 {
		return time.Unix(secs, 0), true
	}
	return time.Time{}, false
}
