package reqcache_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

func counted(calls *atomic.Int64) func() (int, error) {
	return func() (int, error) { return int(calls.Add(1)), nil }
}

func TestImmutable_ReadsOnceInARequestEvenOnceItsContextEndedAndEveryTimeOutsideOne(t *testing.T) {
	var inRequest, bare atomic.Int64
	ctx, cancel := context.WithCancel(reqcache.With(context.Background()))
	defer cancel()
	for range 100 {
		_, _ = reqcache.Immutable(ctx, "k", counted(&inRequest))
		_, _ = reqcache.Immutable(context.Background(), "k", counted(&bare))
		cancel()
	}
	if inRequest.Load() != 1 || bare.Load() != 100 {
		t.Errorf("a hundred reads made %d reads in a request and %d outside one, want 1 and 100", inRequest.Load(), bare.Load())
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

func TestKept_AnswersOnlyWhatThisRequestReadToItsEndWithoutReadingOrWaiting(t *testing.T) {
	ctx := reqcache.With(context.Background())
	_, _ = reqcache.Immutable(ctx, "read", func() (int, error) { return 7, nil })
	_, _ = reqcache.Immutable(ctx, "failed", func() (int, error) { return 8, errors.New("unreachable") })
	got := map[string]bool{}
	_, _ = reqcache.Immutable(ctx, "open", func() (int, error) {
		_, got["open"] = reqcache.Kept[int](ctx, "open")
		return 9, nil
	})
	seven, read := reqcache.Kept[int](ctx, "read")
	_, got["failed"] = reqcache.Kept[int](ctx, "failed")
	_, got["never asked"] = reqcache.Kept[int](ctx, "never asked")
	_, got["of another request"] = reqcache.Kept[int](reqcache.With(context.Background()), "read")
	_, got["outside a request"] = reqcache.Kept[int](context.Background(), "read")
	if seven != 7 || !read {
		t.Errorf("Kept of an answer read earlier = %d, %v, want 7, true", seven, read)
	}
	for key, kept := range got {
		if kept {
			t.Errorf("Kept of an answer %s said it holds one, want none", key)
		}
	}
}

func TestImmutable_CallersAtTheSameMomentShareOneReadAndNoneGetsAnothersFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		first         func() (int, error)
		reads, served int64
	}{
		"succeeds":           {func() (int, error) { return 7, nil }, 1, 4},
		"fails":              {func() (int, error) { return 0, errors.New("cancelled") }, 2, 3},
		"ends its goroutine": {func() (int, error) { runtime.Goexit(); return 0, nil }, 2, 3},
	} {
		synctest.Test(t, func(t *testing.T) {
			var reads, served atomic.Int64
			ctx, answered := reqcache.With(t.Context()), make(chan struct{})
			for range 4 {
				go func() {
					got, _ := reqcache.Immutable(ctx, "k", func() (int, error) {
						if reads.Add(1) > 1 {
							return 7, nil
						}
						<-answered
						return tc.first()
					})
					served.Add(int64(got / 7))
				}()
			}
			synctest.Wait()
			ended, cancel := context.WithCancel(ctx)
			cancel()
			_, own := reqcache.Immutable(ended, "k", func() (int, error) { return 0, ended.Err() })
			close(answered)
			synctest.Wait()
			if reads.Load() != tc.reads || served.Load() != tc.served || !errors.Is(own, context.Canceled) {
				t.Errorf("when the first read %s, four callers made %d reads and %d got the answer, want %d and %d; one whose context had ended meanwhile got %v, want its own read's error", name, reads.Load(), served.Load(), tc.reads, tc.served, own)
			}
		})
	}
}

func request(token, check string) context.Context {
	return events.WithEnvelope(reqcache.With(context.Background()), events.Envelope{SubscriptionID: token, CheckID: check})
}

func TestPerCheck_TheRequestsOfOneCheckShareOneListAndEveryOtherRequestListsAfresh(t *testing.T) {
	for name, tc := range map[string]struct{ requests, want string }{
		"five requests of one check":                     {"a/check1 a/check1 a/check1 a/check1 a/check1", "a1 a1 a1 a1 a1"},
		"the next check":                                 {"a/check1 a/check1 a/check2 a/check2", "a1 a1 a2 a2"},
		"requests outside a check":                       {"a/ a/", "a1 a2"},
		"a subscribe during a check":                     {"a/check1 a/ a/check1 a/check1", "a1 a2 a3 a3"},
		"a refused list":                                 {"a/check1 a/check1 a/check1", "refused a2 a2"},
		"two tokens whose checks interleave":             {"a/check1 b/check1 a/check1 b/check1", "a1 b2 a1 b2"},
		"requests that name a check and no subscription": {"/check1 /check1", "1 2"},
	} {
		checks, lists, got := new(reqcache.Checks), 0, []string{}
		for asked := range strings.FieldsSeq(tc.requests) {
			token, check, _ := strings.Cut(asked, "/")
			list, err := reqcache.PerCheck(request(token, check), checks, "servers", func() (string, error) {
				if lists++; lists == 1 && strings.HasPrefix(tc.want, "refused") {
					return "", errors.New("refused")
				}
				return fmt.Sprint(token, lists), nil
			})
			got = append(got, cmp.Or(list, fmt.Sprint(err)))
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: the requests got lists %v after %d calls, want %s", name, got, lists, tc.want)
		}
	}
}

func TestPerCheck_RequestsAtTheSameMomentWaitForOneListWhichASubscribeMeanwhileEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lists, served atomic.Int64
		checks, answered := new(reqcache.Checks), make(chan struct{})
		list := func(check string) {
			got, _ := reqcache.PerCheck(request("a", check), checks, "servers", func() (int64, error) {
				n := lists.Add(1)
				<-answered
				return n, nil
			})
			served.Add(got)
		}
		for range 4 {
			go list("1")
		}
		synctest.Wait()
		together := lists.Load()
		go list("")
		synctest.Wait()
		close(answered)
		synctest.Wait()
		list("1")
		if together != 1 || lists.Load() != 3 || served.Load() != 1+1+1+1+2+3 {
			t.Errorf("four requests of one check made %d lists, and with a subscribe meanwhile and the check's next request %d, whose numbers add up to %d; want 1, 3 and 9, since the open list may miss what the subscribe made", together, lists.Load(), served.Load())
		}
	})
}

func TestPerCheck_LetsGoOfAListFiveMinutesAfterItsOwnCheckBegan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checks, calls, got := new(reqcache.Checks), new(atomic.Int64), []int{}
		for _, check := range []string{"1", "2", "2", "2"} {
			list, _ := reqcache.PerCheck(request("a", check), checks, "servers", counted(calls))
			got = append(got, list)
			time.Sleep(3 * time.Minute)
		}
		if !slices.Equal(got, []int{1, 2, 2, 3}) {
			t.Errorf("a check, then the next one asked three times three minutes apart got lists %v, want 1, 2, 2 and 3", got)
		}
	})
}

func TestPerCheck_OutsideACheckOnePassListsOnce(t *testing.T) {
	checks, calls := new(reqcache.Checks), new(atomic.Int64)
	pass := reqcache.Snapshot(request("a", ""))
	_, _ = reqcache.Viewed(pass, "servers", func() (string, error) { return "the block's own", nil })
	for range 5 {
		_, _ = reqcache.PerCheck(pass, checks, "servers", counted(calls))
	}
	if calls.Load() != 1 {
		t.Errorf("five resources of one pass made %d lists, want 1", calls.Load())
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
	within, _ := reqcache.Viewed(reqcache.Snapshot(after), "server", counted(&calls))
	if first != 1 || second != 2 || again != 1 || within != 2 {
		t.Errorf("a view, a second view opened after it, the first again, then a snapshot opened within the second read %d, %d, %d and %d, want 1, 2, 1 and 2: each view reads once for itself, and a snapshot within one keeps it", first, second, again, within)
	}
}
