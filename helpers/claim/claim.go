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

// CleanUp returns a context for a clean-up that goes on after ctx ended, for limit at most, as a child of the claim With recorded, so that it ends in the same moment as the claim, since another copy may then work on the same resources.
func CleanUp(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	claim, held := ctx.Value(claimKey{}).(context.Context)
	if !held {
		return context.WithTimeout(context.WithoutCancel(ctx), limit)
	}
	cleanUp, cancel := context.WithTimeout(claim, limit)
	return withCallValues{cleanUp, ctx}, cancel
}

type withCallValues struct {
	context.Context
	call context.Context
}

func (c withCallValues) Value(key any) any {
	if v := c.Context.Value(key); v != nil {
		return v
	}
	return c.call.Value(key)
}
