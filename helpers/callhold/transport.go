package callhold

import (
	"net/http"
	"strings"
	"time"
)

// Transport holds a bearer credential after a rate-limit refusal: IsRefusal must close a refusal's body and leave any other answer readable, a ResetAt sooner than the doubled pause ends the hold early, and Limited gets a zero end once the hold ended untested.
type Transport struct {
	Holds     *Holds
	Next      http.RoundTripper
	IsRefusal func(resp *http.Response) (bool, error)
	ResetAt   func(header http.Header, now time.Time) (time.Time, bool)
	Limited   func(until time.Time) error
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
