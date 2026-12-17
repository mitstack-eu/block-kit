package reqcache_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

func counted(calls *atomic.Int64) func() (int, error) {
	return func() (int, error) { return int(calls.Add(1)), nil }
}

func TestImmutable_ReadsOnceInARequestAndEveryTimeOutsideOne(t *testing.T) {
	var inRequest, bare atomic.Int64
	ctx := reqcache.With(context.Background())
	for range 3 {
		_, _ = reqcache.Immutable(ctx, "k", counted(&inRequest))
		_, _ = reqcache.Immutable(context.Background(), "k", counted(&bare))
	}
	if inRequest.Load() != 1 || bare.Load() != 3 {
		t.Errorf("three reads made %d reads in a request and %d outside one, want 1 and 3", inRequest.Load(), bare.Load())
	}
}

func TestImmutable_KeepsNoFailureAndKeepsEachKeyApart(t *testing.T) {
	ctx := reqcache.With(context.Background())
	failed := errors.New("unreachable")
	if _, err := reqcache.Immutable(ctx, "k", func() (int, error) { return 0, failed }); !errors.Is(err, failed) {
		t.Fatalf("first read error = %v, want %v", err, failed)
	}
	if got, err := reqcache.Immutable(ctx, "k", func() (int, error) { return 7, nil }); got != 7 || err != nil {
		t.Errorf("read after a failure = %d, %v, want 7 from a new read", got, err)
	}
	if got, _ := reqcache.Immutable(ctx, "other", func() (int, error) { return 8, nil }); got != 8 {
		t.Errorf("another key = %d, want its own read 8", got)
	}
}

func TestViewed_RemembersOnlyUnderASnapshot(t *testing.T) {
	var outside, inside atomic.Int64
	ctx := reqcache.With(context.Background())
	snapshot := reqcache.Snapshot(ctx)
	for range 3 {
		_, _ = reqcache.Viewed(ctx, "k", counted(&outside))
		_, _ = reqcache.Viewed(snapshot, "k", counted(&inside))
	}
	if outside.Load() != 3 || inside.Load() != 1 {
		t.Errorf("three reads made %d reads outside a snapshot and %d under one, want 3 and 1", outside.Load(), inside.Load())
	}
}

func TestWith_KeepsTheScopeTheContextAlreadyHolds(t *testing.T) {
	var calls atomic.Int64
	ctx := reqcache.With(context.Background())
	_, _ = reqcache.Immutable(ctx, "k", counted(&calls))
	_, _ = reqcache.Immutable(reqcache.With(ctx), "k", counted(&calls))
	if calls.Load() != 1 {
		t.Errorf("a read through With of a context already holding a scope made %d reads, want the first one's answer", calls.Load())
	}
}

func TestSnapshot_EachViewReadsAfreshAndKeepsItsOwnAnswer(t *testing.T) {
	var calls atomic.Int64
	ctx := reqcache.With(context.Background())
	before := reqcache.Snapshot(ctx)
	first, _ := reqcache.Viewed(before, "server", counted(&calls))
	after := reqcache.Snapshot(ctx)
	second, _ := reqcache.Viewed(after, "server", counted(&calls))
	again, _ := reqcache.Viewed(before, "server", counted(&calls))
	if first != 1 || second != 2 || again != 1 {
		t.Errorf("a view, a second view opened after it, then the first again read %d, %d and %d, want 1, 2 and 1: each view reads once for itself", first, second, again)
	}
}

func TestSnapshot_SharesTheRequestsImmutableReadsBetweenViews(t *testing.T) {
	var calls atomic.Int64
	ctx := reqcache.With(context.Background())
	_, _ = reqcache.Immutable(reqcache.Snapshot(ctx), "commit", counted(&calls))
	_, _ = reqcache.Immutable(reqcache.Snapshot(ctx), "commit", counted(&calls))
	_, _ = reqcache.Immutable(ctx, "commit", counted(&calls))
	if calls.Load() != 1 {
		t.Errorf("an unchanging read in two views and outside them made %d reads, want 1 for the whole request", calls.Load())
	}
}
