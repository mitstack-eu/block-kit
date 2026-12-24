package gitops_test

// The kit asks a History for the last changes of a block's files four at a time, and judges the answers in the files' order.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
)

type lastChange struct {
	of   int
	last string
	err  error
}

// gatedHistory answers a last change only once the test sends it, over commits c1 to c9 in order, which hold no commit x of another branch.
type gatedHistory struct {
	gitops.Repository
	mu          sync.Mutex
	gates       map[string]chan lastChange
	asked, most int
}

func (h *gatedHistory) Head(context.Context) (string, error) { return "c9", nil }

func (h *gatedHistory) Changed(context.Context, string) (string, []string, error) {
	return "c8", nil, nil
}

func (h *gatedHistory) Holds(_ context.Context, revision, commit string) (bool, error) {
	return revision >= commit && commit[0] == 'c', nil
}

func (h *gatedHistory) LastChange(ctx context.Context, _, path string) (string, error) {
	gate := make(chan lastChange)
	h.mu.Lock()
	h.gates[path] = gate
	h.asked, h.most = h.asked+1, max(h.most, len(h.gates))
	h.mu.Unlock()
	a := lastChange{}
	select {
	case a = <-gate:
	case <-ctx.Done():
		a.err = ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.gates, path)
	return a.last, a.err
}

func TestTheLastChangesOfABlocksFilesAreReadFourAtATimeAndJudgedInOrder(t *testing.T) {
	paths := strings.Fields("f0 f1 f2 f3 f4 f5 f6")
	own := func(ctx context.Context, h *gatedHistory) (string, error) {
		return gitops.LastChanged(ctx, h, "c9", paths)
	}
	moved := func(ctx context.Context, h *gatedHistory) (string, error) {
		owned := func(context.Context, string) ([]string, error) { return paths, nil }
		_, err := gitops.Revert(ctx, h, nil, gitops.BlockRevert{App: homeApp, Failed: "c5", Owned: owned})
		return "", err
	}
	for _, tc := range []struct {
		name    string
		ask     func(context.Context, *gatedHistory) (string, error)
		answers []lastChange
		asked   int
		want    string
	}{
		{"the newest of the last changes is the block's own commit", own, []lastChange{{of: 3, last: "c2"}, {of: 0, last: "c1"}, {of: 1, last: "c7"}, {of: 2}, {of: 6, last: "c3"}, {of: 5}, {of: 4}}, 7, "c7 <nil>"},
		{"of two failed reads the earlier file's fails the call", own, []lastChange{{of: 2, err: errors.New("later")}, {of: 1, err: errors.New("earlier")}, {of: 0}}, 5, " gitops: reading the last change of f1 at c9: earlier"},
		{"two commits of branches a merge joined leave the revision itself, whatever a later file's read says", own, []lastChange{{of: 2, err: errors.New("unjudged")}, {of: 1, last: "x2"}, {of: 0, last: "x1"}}, 5, "c9 <nil>"},
		{"the first file moved is named, though a later one answered first", moved, []lastChange{{of: 2, last: "c8"}, {of: 2}, {of: 1, last: "c7"}, {of: 1}, {of: 0, last: "c5"}}, 7, " " + gitops.ErrHeadMoved.Error() + ": c7 changed f1 after c5"},
		{"a cancelled search for the block's own commit asks for no further file", own, nil, 4, " gitops: reading the last change of f0 at c9: context canceled"},
		{"a cancelled search for a moved file asks for no further file", moved, nil, 4, " gitops: reading the last change of f0 at c9: context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &gatedHistory{gates: map[string]chan lastChange{}}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan string, 1)
				go func() { got, err := tc.ask(ctx, h); done <- fmt.Sprint(got, " ", err) }()
				for _, a := range tc.answers {
					synctest.Wait()
					gate, waits := h.gates[paths[a.of]]
					if !waits {
						t.Fatalf("no read of %s waits for its answer, only %d other", paths[a.of], len(h.gates))
					}
					gate <- a
				}
				synctest.Wait()
				cancel()
				if got := <-done; got != tc.want || h.asked != tc.asked || h.most != 4 {
					t.Errorf("answer %q after %d reads, at most %d at once; want %q after %d, at most 4", got, h.asked, h.most, tc.want, tc.asked)
				}
			})
		})
	}
}
