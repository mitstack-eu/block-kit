package callhold

import (
	"net/http"
	"strings"
	"time"
)

// Transport sends each call through Next unless its bearer credential is held, and holds that credential once the service refuses a call for its rate limit.
type Transport struct {
	Holds *Holds
	Next  http.RoundTripper
	// IsRefusal reads whether an answer below 500 is the service's rate-limit refusal, closing its body when it is and leaving it readable when it is not.
	IsRefusal func(resp *http.Response) (bool, error)
	// ResetAt reads when a refusal's headers say calls may resume, which shortens the hold when it comes sooner.
	ResetAt func(header http.Header, now time.Time) (time.Time, bool)
	// Limited is the error a refused or held call returns, given the hold's end, which is zero once the hold ended while the call sent to test it has no answer yet.
	Limited func(until time.Time) error
}

// RoundTrip answers a held call with Limited, unsent, and leaves the hold for the next call to test when the call is lost or the service fails, since neither says the limit has passed.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	call, until, ok := t.Holds.Admit(KeyOf(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")))
	if !ok {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, t.Limited(until)
	}
	defer call.Inconclusive()
	resp, err := t.Next.RoundTrip(req)
	if err != nil || resp.StatusCode >= http.StatusInternalServerError {
		return resp, err
	}
	refused, err := t.IsRefusal(resp)
	if err != nil {
		return nil, err
	}
	if !refused {
		call.Answered()
		return resp, nil
	}
	return nil, t.Limited(call.Refused(func(now, until time.Time) time.Time {
		if reset, ok := t.ResetAt(resp.Header, now); ok && reset.After(now) && reset.Before(until) {
			return reset
		}
		return until
	}))
}
