package callhold_test

// A held call's error names the service and the hold's end, and the step it fails waits until that end.

import (
	"errors"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

func TestHeld_NamesTheServiceAndTheHoldsEndAndWaitsTheStepUntilIt(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		until      time.Time
	}{
		{"a hold with an end", "GitHub refused this token's calls for its rate limit, so none is sent until 2026-11-27T09:01:00Z", refusedAt.Add(first)},
		{"a hold that ended untested", "GitHub refused this token's calls for its rate limit, and no call has shown the limit passed since its hold ended", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error = &callhold.Held{Service: "GitHub", Until: tc.until}
			if err.Error() != tc.want {
				t.Fatalf("Error() = %q; want %q", err.Error(), tc.want)
			}
			var w *handler.Waiting
			if !errors.As(err, &w) || w.Detail != tc.want || !w.LookAgainAt.Equal(tc.until) {
				t.Fatalf("errors.As(Held, *handler.Waiting) = %+v; want detail %q looking again at %v", w, tc.want, tc.until)
			}
		})
	}
}
