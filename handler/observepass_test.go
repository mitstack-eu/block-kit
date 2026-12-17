package handler_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

type viewedServerKey struct{}

// viewedServer is a server whose observer reads it twice through reqcache.Viewed, as two observers of one host do.
type viewedServer struct {
	present atomic.Bool
	reads   atomic.Int64
}

func (s *viewedServer) read(ctx context.Context) (bool, error) {
	return reqcache.Viewed(ctx, viewedServerKey{}, func() (bool, error) {
		s.reads.Add(1)
		return s.present.Load(), nil
	})
}

func (s *viewedServer) ObserveResource(ctx context.Context, _ contract.ResourceRef) (contract.Observation, error) {
	var present bool
	for range 2 {
		var err error
		if present, err = s.read(ctx); err != nil {
			return contract.Observation{}, err
		}
	}
	if present {
		return contract.Observation{State: contract.Present}, nil
	}
	return contract.Observation{State: contract.Absent}, nil
}

// viewedBlock creates the server, and deletes it after reading it in a view of its own, answering a removal still under way when removal is set.
type viewedBlock struct {
	s       *viewedServer
	removal bool
}

func (b viewedBlock) Ensure(context.Context, contract.Desired) error {
	b.s.present.Store(true)
	return nil
}

func (b viewedBlock) Delete(ctx context.Context, _ contract.Desired) (map[string]string, error) {
	if _, err := b.s.read(reqcache.Snapshot(ctx)); err != nil {
		return nil, err
	}
	b.s.present.Store(false)
	if b.removal {
		return nil, &handler.Waiting{Removal: true, Detail: "the server is still being removed"}
	}
	return nil, nil
}

func TestSubscribe_ObservesItsResourcesInOneViewOfWhatTheyRead(t *testing.T) {
	s := &viewedServer{}
	x := newHarness(t, viewedBlock{s: s}, observing(s))

	status, resp := x.answer(map[string]any{"operation": "subscribe"})

	if status != http.StatusOK || resp.Error != "" || resp.Pending {
		t.Fatalf("subscribe answered %d (%s), pending %v, want the server present", status, resp.Error, resp.Pending)
	}
	if got := s.reads.Load(); got != 1 {
		t.Errorf("an observer reading the server twice after the subscribe created it read it %d times, want once", got)
	}
}

func TestUnsubscribe_ObservesAfterTheDeleteInAViewOfItsOwnThatSeesTheServerGone(t *testing.T) {
	s := &viewedServer{}
	s.present.Store(true)
	x := newHarness(t, viewedBlock{s: s}, observing(s))

	status, resp := x.answer(map[string]any{"operation": "unsubscribe"})

	if status != http.StatusOK || resp.Error != "" || resp.Absent == nil || !*resp.Absent {
		t.Fatalf("unsubscribe answered %d (%s), absent %v, want absent: the pass after the delete must not see the delete's own reading", status, resp.Error, resp.Absent)
	}
	if got := s.reads.Load(); got != 2 {
		t.Errorf("the delete's read and an observer reading the server twice after it read it %d times, want 2: once before the delete and once after", got)
	}
}

func TestUnsubscribe_ARemovalStillUnderWayObservesInOneView(t *testing.T) {
	s := &viewedServer{}
	s.present.Store(true)
	x := newHarness(t, viewedBlock{s: s, removal: true}, observing(s))

	status, resp := x.answer(map[string]any{"operation": "unsubscribe"})

	if status != http.StatusOK || resp.Error != "" || resp.Absent == nil || *resp.Absent {
		t.Fatalf("unsubscribe answered %d (%s), absent %v, want absent:false while the removal is under way", status, resp.Error, resp.Absent)
	}
	if got := s.reads.Load(); got != 2 {
		t.Errorf("the delete's read and an observer reading the server twice after it read it %d times, want 2: once before the delete and once after", got)
	}
}
