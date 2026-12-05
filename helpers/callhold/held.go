package callhold

import (
	"time"

	"github.com/mitstack-eu/block-kit/handler"
)

// Held is the error of a call Service refused for its rate limit, or held unsent until Until, zero once the hold ended untested, and waits the step until Until so the platform asks again then rather than at once.
type Held struct {
	Service string
	Until   time.Time
}

func (e *Held) Error() string {
	if e.Until.IsZero() {
		return e.Service + " refused this token's calls for its rate limit, and no call has shown the limit passed since its hold ended"
	}
	return e.Service + " refused this token's calls for its rate limit, so none is sent until " + e.Until.UTC().Format(time.RFC3339)
}

func (e *Held) Unwrap() error {
	return &handler.Waiting{Detail: e.Error(), LookAgainAt: e.Until}
}
