package landing_test

// Two instances given one order at once, or one taking over where the other stopped, leave what one undisturbed instance leaves.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/verify/kittest"
)

// overlapping is an order that writes through a pull request, and what stands on GitHub before it.
type overlapping struct {
	name  string
	ready func(t *testing.T, f *landingtest.Fake) landing.Record
	order func(c *ghapi.Client, rec landing.Record) error
}

var overlaps = []overlapping{
	{"a removal", landThree, func(c *ghapi.Client, rec landing.Record) error {
		_, err := remove(c, rec)
		return err
	}},
	{"a withdrawal", landThree, func(c *ghapi.Client, rec landing.Record) error {
		_, err := landing.Withdraw(context.Background(), c, subscription, landing.Landing{Repository: repo, Files: keptFiles, Prior: rec})
		return err
	}},
	{"a first proposal", func(*testing.T, *landingtest.Fake) landing.Record { return landing.Record{} }, proposeSecond},
	{"a newer proposal on the branch of an older one", func(t *testing.T, f *landingtest.Fake) landing.Record {
		if err := propose(f, "COMMIT=1\n"); err != nil {
			t.Fatalf("setup: Propose = %v", err)
		}
		return landing.Record{}
	}, proposeSecond},
}

func landThree(t *testing.T, f *landingtest.Fake) landing.Record {
	return land(t, f, threeFiles, landing.Record{})
}

func proposeSecond(c *ghapi.Client, _ landing.Record) error {
	return landing.Propose(context.Background(), c, proposal("COMMIT=2\n"))
}

func (o overlapping) github(t *testing.T) (*landingtest.Fake, landing.Record) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# weather\n"})
	return f, o.ready(t, f)
}

// settle sends the order until it is done, as mitstack does, and fails on any answer but a wait.
func (o overlapping) settle(c *ghapi.Client, rec landing.Record) error {
	var err error
	for range 8 {
		var w *handler.Waiting
		if err = o.order(c, rec); err == nil {
			return nil
		} else if !errors.As(err, &w) {
			return fmt.Errorf("ended on an error that is no wait: %w", err)
		}
	}
	return fmt.Errorf("never settled: %w", err)
}

// undisturbed is what one instance alone leaves.
func (o overlapping) undisturbed(t *testing.T) string {
	f, rec := o.github(t)
	if err := o.settle(client(f), rec); err != nil {
		t.Fatalf("one undisturbed instance %v", err)
	}
	left, _ := leftOn(f)
	return left
}

// instanceOf reaches f at an address of its own, since the kit paces writes and remembers uploads by address for the whole process.
func instanceOf(t *testing.T, f *landingtest.Fake, transport http.RoundTripper) *ghapi.Client {
	to, err := url.Parse(f.URL)
	if err != nil {
		t.Fatalf("parsing the fake's address %q: %v", f.URL, err)
	}
	door := httptest.NewServer(httputil.NewSingleHostReverseProxy(to))
	t.Cleanup(door.Close)
	return ghapi.NewClient(door.URL, token, &http.Client{Transport: transport})
}

// leftOn names what an order leaves on f, and counts apart the pull requests closed unmerged.
func leftOn(f *landingtest.Fake) (left string, closed int) {
	open, merged := 0, 0
	for _, p := range f.Pulls() {
		switch {
		case p.Open:
			open++
		case p.Merged:
			merged++
		default:
			closed++
		}
	}
	return fmt.Sprintf("main %q, branches %q, %d pull requests open and %d merged", f.Main(), f.Branches(), open, merged), closed
}

func TestOverlap_AnOrderEndsAsAnUndisturbedOneWhereverAnInstanceStops(t *testing.T) {
	for _, o := range overlaps {
		t.Run(o.name, func(t *testing.T) {
			want, runs, extra := o.undisturbed(t), 0, 0
			for stop := range kittest.StopAtEachCall(kittest.EgressTransport()) {
				f, rec := o.github(t)
				first, second := instanceOf(t, f, stop), instanceOf(t, f, kittest.EgressTransport())
				var firstErr, secondErr error
				stop.Between(func() { firstErr = o.settle(first, rec) }, func() { secondErr = o.settle(second, rec) })
				if stop.CutOff() {
					firstErr = nil
				}
				if err := errors.Join(firstErr, secondErr, o.settle(second, rec)); err != nil {
					t.Errorf("%s: an instance %v", stop, err)
				}
				left, closed := leftOn(f)
				if left != want || closed > 1 {
					t.Errorf("%s: left %s and %d pull requests closed; want %s and at most one closed", stop, left, closed, want)
				}
				runs, extra = runs+1, extra+closed
			}
			t.Logf("%d runs, %d of them left a second pull request closed", runs, extra)
		})
	}
}

func TestOverlap_TwoInstancesGivenOneOrderAtOnceEndAsOneDoes(t *testing.T) {
	const rounds = 60
	for _, o := range overlaps {
		t.Run(o.name, func(t *testing.T) {
			want, wrong, extra := o.undisturbed(t), 0, 0
			for range rounds {
				f, rec := o.github(t)
				var errs [2]error
				var together sync.WaitGroup
				for i := range errs {
					c := instanceOf(t, f, kittest.EgressTransport())
					together.Go(func() { errs[i] = o.settle(c, rec) })
				}
				together.Wait()
				left, closed := leftOn(f)
				if err := errors.Join(errs[:]...); err != nil || left != want || closed > 1 {
					wrong++
					t.Errorf("left %s and %d closed, an instance answering %v; want %s", left, closed, err, want)
				}
				extra += closed
			}
			t.Logf("%d rounds, %d wrong, %d left a second pull request closed", rounds, wrong, extra)
		})
	}
}

func TestOverlap_AProposalWhoseBranchIsDeletedMeanwhileLandsNothing(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# weather\n"})
	f.BeforeWrite(func(method, path string) error {
		if method == http.MethodPost && strings.HasSuffix(path, "/pulls") {
			if _, err := remove(client(f), landing.Record{Repository: repo}); err != nil {
				t.Errorf("setup: the unsubscribe that overtakes the proposal = %v", err)
			}
		}
		return nil
	})

	err := propose(f, "COMMIT=1\n")

	var w *handler.Waiting
	if !errors.As(err, &w) || !w.Redrive {
		t.Errorf("Propose whose branch an unsubscribe deleted = %v; want a wait that is sent again", err)
	}
	if left, closed := leftOn(f); left != `main map["README.md":"# weather\n"], branches [], 0 pull requests open and 0 merged` || closed != 0 {
		t.Errorf("the proposal left %s and %d closed; want main as it was and nothing else", left, closed)
	}
}
