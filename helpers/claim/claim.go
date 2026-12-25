// Package claim, an optional helper tied to no provider, ends a clean-up that outlives its call once this copy no longer holds the job, which it learns from the context given to With: that one must end as soon as the claim does.
package claim

import (
	"context"
	"time"
)

type claimKey struct{}

func With(ctx context.Context) context.Context {
	return context.WithValue(ctx, claimKey{}, ctx)
}

// CleanUp returns a context for a clean-up that goes on after ctx ended, for limit at most, and ends with the claim With recorded, since another copy may then work on the same resources; after a claim already gone it starts ended, so not even its first call goes out.
func CleanUp(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	cleanUp, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	claim, held := ctx.Value(claimKey{}).(context.Context)
	if !held {
		return cleanUp, cancel
	}
	if claim.Err() != nil {
		cancel()
	}
	stop := context.AfterFunc(claim, cancel)
	return cleanUp, func() {
		stop()
		cancel()
	}
}
