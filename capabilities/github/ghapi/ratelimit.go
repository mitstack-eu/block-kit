package ghapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

// ErrRateLimited matches the error of a call GitHub refused for its rate limit, and of every call held unsent on that token after it.
var ErrRateLimited = errors.New("GitHub's rate limit is reached")

// A refusal holds its token for firstHold, doubled by each refusal in a row up to longestHold, ending sooner when GitHub names an earlier reset.
const (
	firstHold   = time.Minute
	longestHold = time.Hour
)

// maxRefusalBytes bounds the read of an answer that may be a refusal, which only says whether it names a rate limit.
const maxRefusalBytes = 64 << 10

// RateLimited is a refused or held call's error until Until, the hold's end, read as callhold.Held describes.
type RateLimited struct {
	Until time.Time
}

func (e *RateLimited) held() *callhold.Held { return &callhold.Held{Service: "GitHub", Until: e.Until} }

func (e *RateLimited) Error() string { return e.held().Error() }

func (e *RateLimited) Is(target error) bool { return target == ErrRateLimited }

func (e *RateLimited) Unwrap() error { return e.held() }

type Holds struct{ held *callhold.Holds }

// NewHolds holds tokens by the clock now; a block keeps one for its process, so every client on a token shares its hold.
func NewHolds(now func() time.Time) *Holds {
	return &Holds{held: callhold.New(now, firstHold, longestHold)}
}

func (h *Holds) transport(next http.RoundTripper) http.RoundTripper {
	return &callhold.Transport{Holds: h.held, Next: next, IsRefusal: rateLimitedAnswer, ResetAt: resetTime, Limited: limited}
}

func limited(until time.Time) error { return &RateLimited{Until: until} }

// rateLimitedAnswer reads whether resp is GitHub's rate-limit refusal, which its GraphQL API can send in a 200, closing its body when it is and restoring it for the caller when it is not.
func rateLimitedAnswer(resp *http.Response) (bool, error) {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		_ = resp.Body.Close()
		return true, nil
	case http.StatusForbidden:
	case http.StatusOK:
		if resp.Request == nil || !strings.HasSuffix(resp.Request.URL.Path, "/graphql") {
			return false, nil
		}
	default:
		return false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRefusalBytes))
	if err != nil {
		_ = resp.Body.Close()
		return false, err
	}
	refused := graphLimited(body)
	if resp.StatusCode == http.StatusForbidden {
		refused = !refusesForGood(resp.StatusCode, resp.Header, answerMessage(body))
	}
	if !refused {
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
		return false, nil
	}
	_ = resp.Body.Close()
	return true, nil
}

// graphLimited reads a rate limit from a GraphQL answer's own messages, never from its data or an error typed as something else, since both can quote the words from a repository.
func graphLimited(body []byte) bool {
	var answer struct {
		Message string `json:"message"`
		Errors  []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return false
	}
	text := answer.Message
	for _, e := range answer.Errors {
		if e.Type == "" || strings.HasPrefix(e.Type, "RATE_LIMIT") {
			text += "\n" + e.Message
		}
	}
	return strings.Contains(strings.ToLower(text), "rate limit")
}

type readCloser struct {
	io.Reader
	io.Closer
}

func resetTime(header http.Header, now time.Time) (time.Time, bool) {
	if secs, err := strconv.ParseInt(header.Get("Retry-After"), 10, 64); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second), true
	}
	if secs, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && secs > 0 {
		return time.Unix(secs, 0), true
	}
	return time.Time{}, false
}
