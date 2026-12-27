package landing_test

// Two instances given one order at once, or one taking over where the other stopped, leave what one undisturbed instance leaves, bar at most one spare pull request.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	// secondOpens is true on a GitHub that opens a second pull request from a branch that has one, and takes a second create of a branch.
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
		f.AcceptSecondRefs()
	}
	return f, o.ready(t, f)
}

// settle sends the order until it is done, as mitstack does, and fails on any answer but a wait.
func (o overlapping) settle(c *ghapi.Client, rec landing.Record) (err error) {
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

// allows the branch gone and one pull request more than an undisturbed instance leaves, which is closed or, where GitHub opens a second one, merges with no change in it.
func (o overlapping) allows(got, undisturbed ending) bool {
	extra, closed := got.merged-undisturbed.merged, got.closed
	if got.branches == "[]" {
		got.branches = undisturbed.branches
	}
	got.merged, got.closed = undisturbed.merged, 0
	return got == undisturbed && extra+closed <= 1 && (extra == 0 || extra == 1 && o.secondOpens)
}

var instances atomic.Int64

// instanceOf reaches f at an address no other instance ever has, since the kit paces writes and remembers uploads by address for the whole process, and the system hands a closed port out again.
func instanceOf(t *testing.T, f *landingtest.Fake, transport http.RoundTripper) *ghapi.Client {
	own := fmt.Sprintf("/instance-%d", instances.Add(1))
	door := httptest.NewServer(http.StripPrefix(own, f.Config.Handler))
	t.Cleanup(door.Close)
	return ghapi.NewClient(door.URL+own, token, &http.Client{Transport: transport})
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

func beforeNextWriteTo(f *landingtest.Fake, pathEnd string, then func()) {
	f.BeforeWrite(func(_, path string) error {
		if strings.HasSuffix(path, pathEnd) {
			f.BeforeWrite(nil)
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
		name, write string
		order       func(c *ghapi.Client, rec landing.Record) error
		meanwhile   func(f *landingtest.Fake)
		branches    []string
		open        int
	}{
		{"a proposal whose branch an unsubscribe deletes", "/pulls", proposeSecond, func(f *landingtest.Fake) {
			if err := unsubscribe(client(f), landing.Record{Repository: repo}); err != nil {
				t.Errorf("setup: the unsubscribe that overtakes the proposal = %v", err)
			}
		}, nil, 0},
		{"a proposal another instance opens first while main requires a check", "/pulls", proposeSecond, func(f *landingtest.Fake) {
			f.RequireCheck(requiredCheck)
			_ = propose(f, "COMMIT=2\n")
		}, []string{standingProposal}, 1},
		{"a proposal whose branch moves before it merges", "/merge", proposeSecond, func(f *landingtest.Fake) { f.Branch(standingProposal) },
			[]string{standingProposal}, 1},
		{"a removal whose main moves, beside a repository that cannot be read", "/pulls", removeBesideUnread, func(f *landingtest.Fake) {
			f.CoverSelectedRepositories()
			f.Edit("Dockerfile", dockerfile)
		}, []string{"mitstack/" + subscription + "/remove"}, 1},
		{"a removal whose main moves to a commit GitHub shows only after as many reads as it removes files", "/pulls", unsubscribe, func(f *landingtest.Fake) {
			f.Edit("Dockerfile", dockerfile)
			shown, hidden := f.Config.Handler, len(threeFiles)
			f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hidden--; hidden >= 0 {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				shown.ServeHTTP(w, r)
			})
		}, []string{"mitstack/" + subscription + "/remove"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landed(t)
			beforeNextWriteTo(f, tc.write, func() { tc.meanwhile(f) })

			if w := waiting(t, tc.order(client(f), rec)); !w.Redrive {
				t.Errorf("the overtaken call answered %#v; want a wait that is sent again", w)
			}
			if got, want := leftOn(f), (ending{main: fmt.Sprintf("%q", threeFiles), branches: fmt.Sprintf("%q", tc.branches), open: tc.open}); got != want {
				t.Errorf("the overtaken call left %+v; want %+v", got, want)
			}
		})
	}
}

func TestOverlap_ALateCallDeletingTheSharedBranchFirstFailsNoCall(t *testing.T) {
	for branch, o := range map[string]overlapping{"/remove": overlaps[0], "/withdrawal": overlaps[1]} {
		t.Run(o.name, func(t *testing.T) {
			f, rec := o.github(t)
			var late error
			var lateCall sync.WaitGroup
			opening, deleting := make(chan struct{}), make(chan struct{})
			goOn := sync.OnceFunc(func() { close(deleting) })
			beforeNextWriteTo(f, "/pulls", func() { close(opening); <-deleting })
			lateCall.Go(func() { late = o.order(instanceOf(t, f, kittest.EgressTransport()), rec) })
			<-opening
			beforeNextWriteTo(f, branch, func() { goOn(); lateCall.Wait() })

			err := o.order(instanceOf(t, f, kittest.EgressTransport()), rec)
			goOn()
			lateCall.Wait()

			waiting(t, late, "it moved from")
			if left := leftOn(f); err != nil || left.closed != 1 || !o.allows(left, o.leftByOneAlone(t)) {
				t.Errorf("the call that landed the order answered %v and left %+v; want no error and the late pull request closed", err, left)
			}
		})
	}
}

func TestOverlap_AnUnsubscribeTakesItsBranchForGoneWhenGitHubAnswersItsDeletionWithA422(t *testing.T) {
	f, rec := landed(t)
	f.Answer(http.MethodDelete, "/repos/"+repo+"/git/refs/heads/mitstack/"+subscription+"/remove", http.StatusUnprocessableEntity)
	if err := unsubscribe(client(f), rec); err != nil {
		t.Errorf("the unsubscribe answered %v; want no error, since GitHub gives a 422 as well as a 404 for a branch that is gone", err)
	}
}

// GitHub also answers 404 to a delete in a repository the token cannot see.
func TestOverlap_AnUnsubscribeFailsWhenItsRepositoryGoesBeforeItDeletesItsBranch(t *testing.T) {
	f, rec := landed(t)
	beforeNextWriteTo(f, "/remove", f.DeleteRepository)
	if err := unsubscribe(client(f), rec); err == nil || !strings.Contains(err.Error(), "answered 404") {
		t.Errorf("the unsubscribe answered %v; want GitHub's 404", err)
	}
}

func TestOverlap_APullRequestOpenedAfterItsOrderLandedIsClosedUnlessAnotherCallUsesIt(t *testing.T) {
	type order = func(c *ghapi.Client, rec landing.Record) error
	newer := func(c *ghapi.Client, _ landing.Record) error {
		return landing.Propose(context.Background(), c, proposal("COMMIT=3\n"))
	}
	for _, tc := range []struct {
		name, lateCallNames string
		then                []order
		cleanUpFails        error
		openNumber          int
		next                order
	}{
		{"nobody uses it", "", nil, nil, 0, newer},
		{"a newer order takes it over", "", []order{newer}, nil, 2, newer},
		{"a newer order opens its own after an unsubscribe", "", []order{unsubscribe, newer}, nil, 3, newer},
		{"it stays, and the order comes again", "clearing " + standingProposal, nil, http.ErrHandlerTimeout, 2, proposeSecond},
		{"it stays, and an unsubscribe comes", "clearing " + standingProposal, nil, http.ErrHandlerTimeout, 2, unsubscribe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, bare := landingtest.New(t, repo), landing.Record{Repository: repo}
			f.Seed(threeFiles)
			beforeNextWriteTo(f, "/pulls", func() {
				_ = proposeSecond(client(f), bare)
				f.RequireCheck(requiredCheck)
				f.BeforeWrite(func(_, _ string) error {
					f.BeforeWrite(nil)
					for _, order := range tc.then {
						_ = order(client(f), bare)
					}
					return tc.cleanUpFails
				})
			})
			late := waiting(t, proposeSecond(client(f), bare), tc.lateCallNames).Detail
			if strings.Contains(late, "clearing") != (tc.cleanUpFails != nil) {
				t.Errorf("the late call waits with %q; want it to name a clean-up only when that failed", late)
			}
			if left := leftOn(f); left.open != min(tc.openNumber, 1) || tc.openNumber > 0 && !f.Pulls()[tc.openNumber-1].Open {
				t.Errorf("the late call left %+v; want open only the one numbered %d, none for 0", f.Pulls(), tc.openNumber)
			}
			f.ReportCheck(requiredCheck, "success")
			if err := tc.next(client(f), bare); err != nil || leftOn(f).open != 0 {
				t.Errorf("the next order answered %v and left %+v; want none open", err, f.Pulls())
			}
		})
	}
}
