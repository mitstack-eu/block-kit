// Package claim, an optional helper tied to no provider, ends a clean-up that outlives its call once this copy of the operator no longer holds the job.
package claim

import (
	"context"
	"time"
)

type claimKey struct{}

// With returns ctx for the handler of a job, where ctx itself ends as soon as this copy no longer holds that job.
func With(ctx context.Context) context.Context {
	return context.WithValue(ctx, claimKey{}, ctx)
}

// CleanUp returns a context for a clean-up that goes on after ctx ended, for limit at most, and ends with the claim With recorded, since another copy may then work on the same resources.
func CleanUp(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	cleanUp, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	claim, held := ctx.Value(claimKey{}).(context.Context)
	if !held {
		return cleanUp, cancel
	}
	if claim.Err() != nil {
		// AfterFunc alone would end it only a moment after the clean-up's first call.
		cancel()
	}
	stop := context.AfterFunc(claim, cancel)
	return cleanUp, func() {
		stop()
		cancel()
	}
}
