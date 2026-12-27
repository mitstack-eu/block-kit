package landing_test

// Two instances given one order at once, or one taking over where the other stopped, leave what one undisturbed instance leaves, bar at most one spare pull request.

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
	// secondOpens is true on a GitHub that opens a second pull request from a branch that has one.
	secondOpens bool
}

var overlaps = []overlapping{
	{name: "a removal", ready: landThree, order: unsubscribe},
	{name: "a withdrawal", ready: landThree, order: func(c *ghapi.Client, rec landing.Record) error {
		_, err := landing.Withdraw(context.Background(), c, subscription, landing.Landing{Repository: repo, Files: keptFiles, Prior: rec})
		return err
	}},
	{name: "a first proposal", ready: func(*testing.T, *landingtest.Fake) landing.Record { return landing.Record{} }, order: proposeSecond},
	{name: "a newer proposal on the branch of an older one", ready: func(t *testing.T, f *landingtest.Fake) landing.Record {
		if err := propose(f, "COMMIT=1\n"); err != nil {
			t.Fatalf("setup: Propose = %v", err)
		}
		return landing.Record{}
	}, order: proposeSecond},
}

func onEachGitHub(t *testing.T, run func(t *testing.T, o overlapping)) {
	for _, o := range overlaps {
		for _, o.secondOpens = range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a second pull request opens %v", o.name, o.secondOpens), func(t *testing.T) { run(t, o) })
		}
	}
}

func landThree(t *testing.T, f *landingtest.Fake) landing.Record {
	return land(t, f, threeFiles, landing.Record{})
}

func unsubscribe(c *ghapi.Client, rec landing.Record) error {
	_, err := remove(c, rec)
	return err
}

func proposeSecond(c *ghapi.Client, _ landing.Record) error {
	return landing.Propose(context.Background(), c, proposal("COMMIT=2\n"))
}

func (o overlapping) github(t *testing.T) (*landingtest.Fake, landing.Record) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# weather\n"})
	if o.secondOpens {
		f.AcceptSecondPulls()
	}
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

func (o overlapping) leftByOneAlone(t *testing.T) ending {
	f, rec := o.github(t)
	if err := o.settle(client(f), rec); err != nil {
		t.Fatalf("one undisturbed instance %v", err)
	}
	return leftOn(f)
}

// allows one pull request more than an undisturbed instance leaves, which is closed or, where GitHub opens a second one, merges with no change in it.
func (o overlapping) allows(got, undisturbed ending) bool {
	extra, closed := got.merged-undisturbed.merged, got.closed
	got.merged, got.closed = undisturbed.merged, 0
	return got == undisturbed && extra+closed <= 1 && (extra == 0 || extra == 1 && o.secondOpens)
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

// ending is main's files, the branches, and the pull requests open, merged and closed unmerged once an order is over.
type ending struct {
	main, branches       string
	open, merged, closed int
}

func leftOn(f *landingtest.Fake) ending {
	left := ending{main: fmt.Sprintf("%q", f.Main()), branches: fmt.Sprintf("%q", f.Branches())}
	for _, p := range f.Pulls() {
		switch {
		case p.Open:
			left.open++
		case p.Merged:
			left.merged++
		default:
			left.closed++
		}
	}
	return left
}

func TestOverlap_AnOrderEndsAsAnUndisturbedOneWhereverAnInstanceStops(t *testing.T) {
	onEachGitHub(t, func(t *testing.T, o overlapping) {
		want := o.leftByOneAlone(t)
		for stop := range kittest.StopAtEachCall(kittest.EgressTransport()) {
			f, rec := o.github(t)
			first, second := instanceOf(t, f, stop), instanceOf(t, f, kittest.EgressTransport())
			var firstErr, secondErr error
			// Nobody reads the first one's answer, so its order is not sent again.
			stop.Between(func() { firstErr = o.order(first, rec) }, func() { secondErr = o.settle(second, rec) })
			if w := new(handler.Waiting); stop.CutOff() || errors.As(firstErr, &w) {
				firstErr = nil
			}
			left := leftOn(f)
			if err := errors.Join(firstErr, secondErr); err != nil || !o.allows(left, want) {
				t.Errorf("%s: left %+v, an instance answering %v; want %+v and at most one spare pull request", stop, left, err, want)
			}
			if err := o.settle(second, rec); err != nil || leftOn(f) != left {
				t.Errorf("%s: the order sent once more left %+v, answering %v; want %+v still", stop, leftOn(f), err, left)
			}
		}
	})
}

func TestOverlap_TwoInstancesGivenOneOrderAtOnceEndAsOneDoes(t *testing.T) {
	onEachGitHub(t, func(t *testing.T, o overlapping) {
		want := o.leftByOneAlone(t)
		for range 60 {
			f, rec := o.github(t)
			var errs [2]error
			var together sync.WaitGroup
			for i := range errs {
				c := instanceOf(t, f, kittest.EgressTransport())
				together.Go(func() { errs[i] = o.settle(c, rec) })
			}
			together.Wait()
			left := leftOn(f)
			if err := errors.Join(errs[:]...); err != nil || !o.allows(left, want) {
				t.Errorf("left %+v, an instance answering %v; want %+v and at most one spare pull request", left, err, want)
			}
		}
	})
}

// beforeEach runs then ahead of every write whose path ends in write.
func beforeEach(f *landingtest.Fake, write string, then func()) {
	f.BeforeWrite(func(_, path string) error {
		if strings.HasSuffix(path, write) {
			then()
		}
		return nil
	})
}

func TestOverlap_ACallOvertakenAtItsNextWriteLandsNothingAndAsksToBeSentAgain(t *testing.T) {
	removeBesideUnread := func(c *ghapi.Client, rec landing.Record) error {
		_, err := remove(c, rec, landing.Record{Repository: "acme/hidden", Files: rec.Files})
		return err
	}
	for _, tc := range []struct {
		name, write  string
		order        func(c *ghapi.Client, rec landing.Record) error
		meanwhile    func(f *landingtest.Fake)
		branches     []string
		open, closed int
	}{
		{"a proposal whose branch an unsubscribe deletes", "/pulls", proposeSecond, func(f *landingtest.Fake) {
			if err := unsubscribe(client(f), landing.Record{Repository: repo}); err != nil {
				t.Errorf("setup: the unsubscribe that overtakes the proposal = %v", err)
			}
		}, nil, 0, 0},
		{"a proposal another instance opens first while main requires a check", "/pulls", proposeSecond, func(f *landingtest.Fake) {
			f.RequireCheck(requiredCheck)
			_ = propose(f, "COMMIT=2\n")
		}, []string{standingProposal}, 1, 0},
		{"a proposal whose branch moves before it merges", "/merge", proposeSecond, func(f *landingtest.Fake) { f.Branch(standingProposal) },
			[]string{standingProposal}, 1, 0},
		{"a removal whose main moves, beside a repository that cannot be read", "/pulls", removeBesideUnread, func(f *landingtest.Fake) {
			f.CoverSelectedRepositories()
			f.Edit("Dockerfile", dockerfile)
		}, nil, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landed(t)
			beforeEach(f, tc.write, func() {
				f.BeforeWrite(nil)
				tc.meanwhile(f)
			})

			if w := waiting(t, tc.order(client(f), rec)); !w.Redrive {
				t.Errorf("the overtaken call answered %#v; want a wait that is sent again", w)
			}
			if got, want := leftOn(f), (ending{main: fmt.Sprintf("%q", threeFiles), branches: fmt.Sprintf("%q", tc.branches), open: tc.open, closed: tc.closed}); got != want {
				t.Errorf("the overtaken call left %+v; want %+v", got, want)
			}
		})
	}
}

// onceOpened runs when a pull request has opened, before its instance reads the answer, and an error it returns cuts that instance off.
type onceOpened func() error

func (then onceOpened) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls") {
		if cut := then(); cut != nil {
			return nil, errors.Join(cut, resp.Body.Close())
		}
	}
	return resp, err
}

func TestOverlap_APullRequestOpenedAfterItsOrderLandedIsClosedUnlessAnotherCallUsesIt(t *testing.T) {
	type order = func(c *ghapi.Client, rec landing.Record) error
	newer := func(c *ghapi.Client, _ landing.Record) error {
		return landing.Propose(context.Background(), c, proposal("COMMIT=3\n"))
	}
	for _, tc := range []struct {
		name string
		then []order
		cut  error
		open int
		next order
	}{
		{"nobody uses it", nil, nil, 0, newer},
		{"a newer order takes it over", []order{newer}, nil, 2, newer},
		{"a newer order opens its own after an unsubscribe", []order{unsubscribe, newer}, nil, 3, newer},
		{"cut off, and the order comes again", nil, http.ErrHandlerTimeout, 2, proposeSecond},
		{"cut off, and an unsubscribe comes", nil, http.ErrHandlerTimeout, 2, unsubscribe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, bare := landingtest.New(t, repo), landing.Record{Repository: repo}
			f.Seed(threeFiles)
			beforeEach(f, "/pulls", func() {
				f.BeforeWrite(nil)
				_ = proposeSecond(client(f), bare)
				f.RequireCheck(requiredCheck)
			})
			_ = proposeSecond(instanceOf(t, f, onceOpened(func() error {
				for _, order := range tc.then {
					_ = order(client(f), bare)
				}
				return tc.cut
			})), bare)
			if left := leftOn(f); left.open != min(tc.open, 1) || tc.open > 0 && !f.Pulls()[tc.open-1].Open {
				t.Errorf("the late call left %+v; want open only number %d", f.Pulls(), tc.open)
			}
			f.ReportCheck(requiredCheck, "success")
			if err := tc.next(client(f), bare); err != nil || leftOn(f).open != 0 {
				t.Errorf("the next order answered %v and left %+v; want none open", err, f.Pulls())
			}
		})
	}
}
