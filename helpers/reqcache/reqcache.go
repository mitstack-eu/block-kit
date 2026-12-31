// Package reqcache, an optional helper, remembers what one request, or the requests of one health check, read from a source, so a block's passes over the same data cost one read each.
package reqcache

import (
	"context"
	"sync"
)

type scopeKey struct{}

type snapshotKey struct{}

type scope struct {
	mu      sync.Mutex
	answers map[any]*answer
}

type answer struct {
	ended chan struct{}
	got   any
	kept  bool
}

func With(ctx context.Context) context.Context {
	if _, ok := ctx.Value(scopeKey{}).(*scope); ok {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, &scope{answers: map[any]*answer{}})
}

// Snapshot opens a view of its own, in which Viewed reads data that changes over time once for the rest of a call, apart from any other view, and keeps the view ctx already holds; a poll that waits for a change must not run under it.
func Snapshot(ctx context.Context) context.Context {
	if _, ok := ctx.Value(snapshotKey{}).(*scope); ok {
		return ctx
	}
	return context.WithValue(With(ctx), snapshotKey{}, &scope{answers: map[any]*answer{}})
}

// Immutable reads key once per request, shares that read with every caller asking meanwhile and remembers a success only; a ctx with no cache reads every time, and read must not ask for key itself.
func Immutable[T any](ctx context.Context, key any, read func() (T, error)) (T, error) {
	return remember(ctx, key, false, read)
}

// Kept answers what an Immutable read of key already returned in this request, and neither reads nor waits for a read still open.
func Kept[T any](ctx context.Context, key any) (T, bool) {
	var none T
	s, ok := ctx.Value(scopeKey{}).(*scope)
	if !ok {
		return none, false
	}
	s.mu.Lock()
	a, asked := s.answers[key]
	s.mu.Unlock()
	if !asked {
		return none, false
	}
	select {
	case <-a.ended:
		if a.kept {
			return a.got.(T), true
		}
	default:
	}
	return none, false
}

// Viewed is Immutable for data that changes over time, and remembers only within the Snapshot that ctx carries.
func Viewed[T any](ctx context.Context, key any, read func() (T, error)) (T, error) {
	return remember(ctx, key, true, read)
}

func remember[T any](ctx context.Context, key any, changing bool, read func() (T, error)) (T, error) {
	var holder any = scopeKey{}
	if changing {
		holder = snapshotKey{}
	}
	s, ok := ctx.Value(holder).(*scope)
	if !ok {
		return read()
	}
	return share(ctx, s, key, read)
}

func share[T any](ctx context.Context, s *scope, key any, read func() (T, error)) (T, error) {
	for {
		s.mu.Lock()
		a, asked := s.answers[key]
		if !asked {
			a = &answer{ended: make(chan struct{})}
			s.answers[key] = a
		}
		s.mu.Unlock()
		if !asked {
			return ask(s, key, a, read)
		}
		select {
		case <-a.ended:
		case <-ctx.Done():
		}
		select {
		// Asked again because a kept answer stands though ctx ended too, and one still open leaves the caller its own read's error.
		case <-a.ended:
			if a.kept {
				return a.got.(T), nil
			}
		default:
			return read()
		}
	}
}

// ask forgets a before it ends, unless read succeeds, so a caller that waited for it asks anew.
func ask[T any](s *scope, key any, a *answer, read func() (T, error)) (T, error) {
	defer func() {
		if !a.kept {
			s.mu.Lock()
			delete(s.answers, key)
			s.mu.Unlock()
		}
		close(a.ended)
	}()
	got, err := read()
	a.got, a.kept = got, err == nil
	return got, err
}
