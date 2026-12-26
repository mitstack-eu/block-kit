// A pull request joins the merge queue of a repository that has one, and in a queue a ruleset requires it keeps its place while main moves.
package landing_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	kitobserve "github.com/mitstack-eu/block-kit/observe"
)

// queueing is a repository whose main merges through a queue by method, with a required check that passed.
func queueing(t *testing.T, method string) *landingtest.Fake {
	t.Helper()
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck(requiredCheck)
	f.ReportCheck(requiredCheck, "success")
	f.RequireMergeQueue(method)
	return f
}

// graphCalls counts the GraphQL requests f received that ask, and those that change something.
func graphCalls(f *landingtest.Fake) (queries, mutations int) {
	for _, r := range f.Requests() {
		switch {
		case r.Path == "/graphql" && r.Query:
			queries++
		case r.Path == "/graphql":
			mutations++
		}
	}
	return queries, mutations
}

func wantQueued(t *testing.T, f *landingtest.Fake, want ...int) {
	t.Helper()
	if got := f.Queued(); !slices.Equal(got, want) {
		t.Errorf("the merge queue holds pull requests %v; want %v", got, want)
	}
}

func TestPropose_JoinsTheMergeQueueOfAMainThatHasOneOnceAndIsDoneWhenTheQueueMerges(t *testing.T) {
	for name, requireQueue := range map[string]func(*landingtest.Fake){
		"a ruleset requires the queue":               func(f *landingtest.Fake) { f.RequireMergeQueue("SQUASH") },
		"the branch's protection requires the queue": func(f *landingtest.Fake) { f.RequireMergeQueueByProtection("SQUASH") },
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
			requireQueue(f)
			f.RequireCheck(requiredCheck)
			waiting(t, propose(f, "COMMIT=1\n"), "pull request #1")
			wantQueued(t, f)
			f.ReportCheck(requiredCheck, "success")

			for range 2 {
				waiting(t, propose(f, "COMMIT=1\n"), "pull request #1", f.PullURL(1), "merge queue")
			}

			wantQueued(t, f, 1)
			if _, joins := graphCalls(f); joins != 1 {
				t.Errorf("two calls asked GitHub to queue the pull request %d times; want once", joins)
			}
			f.RunQueue()
			if err := propose(f, "COMMIT=1\n"); err != nil || f.Main()[pointer] != "COMMIT=1\n" {
				t.Errorf("Propose once the queue merged = %v, with main %v; want it done", err, f.Main())
			}
		})
	}
}

func TestPropose_MergesDirectlyAndAsksNothingOfAQueueWhereMainHasNone(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck(requiredCheck)
	waiting(t, propose(f, "COMMIT=1\n"), "pull request #1")
	f.ReportCheck(requiredCheck, "success")

	err := propose(f, "COMMIT=1\n")

	if queries, joins := graphCalls(f); err != nil || !f.Pulls()[0].Merged || queries+joins != 0 {
		t.Errorf("Propose = %v, pull request %+v, %d queue calls; want it merged at once with none", err, f.Pulls()[0], queries+joins)
	}
}

func TestPropose_TheCommitTheQueueMergesCarriesTheTrailerHoweverGitHubBuildsItsMessage(t *testing.T) {
	for _, tc := range []struct{ method, squash, merge string }{
		{"SQUASH", "COMMIT_MESSAGES", "BLANK"}, {"SQUASH", "PR_BODY", "BLANK"}, {"MERGE", "BLANK", "PR_BODY"}, {"REBASE", "BLANK", "BLANK"},
	} {
		t.Run(tc.method+" "+tc.squash+" "+tc.merge, func(t *testing.T) {
			f := queueing(t, tc.method)
			f.DefaultMessages(tc.squash, tc.merge)

			waiting(t, propose(f, "COMMIT=1\n"), "merge queue")
			f.RunQueue()

			if read := kitobserve.GitHubTrailers(f.Message("main")); read.SubscriptionID != subscription {
				t.Errorf("the queue's commit says %q, in which the observers read subscription %q; want %q", f.Message("main"), read.SubscriptionID, subscription)
			}
		})
	}
}

func TestPropose_QueuesNothingWhereTheRepositorysSettingWouldDropTheTrailer(t *testing.T) {
	for setting, requireQueue := range map[string]func(*landingtest.Fake){
		"squash merging": func(f *landingtest.Fake) { f.RequireMergeQueue("SQUASH"); f.DefaultMessages("BLANK", "PR_BODY") },
		"merge commits": func(f *landingtest.Fake) {
			f.RequireMergeQueueByProtection("MERGE")
			f.DefaultMessages("PR_BODY", "PR_TITLE")
		},
	} {
		t.Run(setting, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
			requireQueue(f)

			err := propose(f, "COMMIT=1\n")

			var w *handler.Waiting
			if err == nil || errors.As(err, &w) || !strings.Contains(err.Error(), "default commit message of "+setting) {
				t.Errorf("Propose = %v; want an error, not a wait, naming the setting to change", err)
			}
			wantQueued(t, f)
		})
	}
}

func TestProposeAndReadProposal_KeepAQueuedCommitWhenMainMovesAndReplaceItForNewerFiles(t *testing.T) {
	f := queueing(t, "SQUASH")
	waiting(t, propose(f, "COMMIT=1\n"), "merge queue")
	queued, _ := branchHead(t, f, standingProposal)
	f.Edit("Dockerfile", "FROM alpine\n")

	state, err := landing.ReadProposal(contract.WithReadOnly(context.Background()), client(f), proposal("COMMIT=1\n"))
	if err != nil || state.Changes() || !strings.Contains(state.WaitsOn, "merge queue") {
		t.Errorf("ReadProposal after main moved = %+v, %v; want it waiting on the merge queue", state, err)
	}
	waiting(t, propose(f, "COMMIT=1\n"), "merge queue")
	if kept, _ := branchHead(t, f, standingProposal); kept != queued {
		t.Errorf("the queued branch moved from %s to %s; want it kept, since a push takes it out of the queue", queued, kept)
	}

	waiting(t, propose(f, "COMMIT=2\n"), "merge queue")
	wantQueued(t, f, 1)
	f.RunQueue()
	wantMain(t, f, map[string]string{"Dockerfile": "FROM alpine\n", pointer: "COMMIT=2\n"})
}

func TestProposeAndReadProposal_LeaveAPullRequestTheQueueDroppedOutOfItUntilItsBranchMoves(t *testing.T) {
	f := queueing(t, "SQUASH")
	waiting(t, propose(f, "COMMIT=1\n"), "merge queue")
	f.DropFromQueue(1, "failed_checks")

	state, err := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))
	if err != nil || state.Changes() || !strings.Contains(state.WaitsOn, "failed_checks") {
		t.Errorf("ReadProposal = %+v, %v; want it waiting and naming why the queue dropped the pull request", state, err)
	}
	waiting(t, propose(f, "COMMIT=1\n"), "pull request #1", "failed_checks")
	wantQueued(t, f)

	f.Edit("Dockerfile", "FROM alpine\n")
	waiting(t, propose(f, "COMMIT=1\n"), "merge queue")
	wantQueued(t, f, 1)
}

func TestProposeAndReadProposal_OfWhatMainAlreadyHoldsEndAnEarlierProposalTheQueueWouldStillMerge(t *testing.T) {
	f := queueing(t, "SQUASH")
	f.Seed(map[string]string{pointer: "COMMIT=1\n"})
	waiting(t, propose(f, "COMMIT=2\n"), "merge queue")

	for _, leftOpen := range []bool{true, false} {
		state, err := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))
		if err != nil || state.Changes() != leftOpen || state.Carried == leftOpen {
			t.Errorf("with the earlier pull request left open %v: ReadProposal = %+v, %v; want it carried only without one", leftOpen, state, err)
		}
		if err := propose(f, "COMMIT=1\n"); err != nil {
			t.Errorf("Propose of main's own files = %v; want it done", err)
		}
	}
	f.RunQueue()
	if f.Main()[pointer] != "COMMIT=1\n" {
		t.Errorf("the queue left main %v; want the files it already held", f.Main())
	}
}

func TestUnsubscribe_TakesTheSubscriptionsProposalOutOfTheMergeQueueBeforeItsRemovalJoins(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	rec := land(t, f, map[string]string{pointer: "COMMIT=1\n"}, landing.Record{})
	f.RequireMergeQueue("SQUASH")
	waiting(t, propose(f, "COMMIT=2\n"), "merge queue")

	_, err := remove(client(f), rec)

	waiting(t, err, "merge queue")
	wantQueued(t, f, 2)
	f.RunQueue()
	if result, err := remove(client(f), rec); err != nil || len(result.Kept) != 0 {
		t.Errorf("Remove once the queue merged = %+v, %v; want it done with nothing kept", result, err)
	}
	wantMain(t, f, map[string]string{"Dockerfile": "FROM scratch\n"})
}

func TestUnsubscribe_TakesTheSubscriptionsProposalOutOfTheMergeQueueWhileItsRemovalWaitsOnACheck(t *testing.T) {
	for name, hold := range map[string]func(*landingtest.Fake){
		"that has not reported": func(*landingtest.Fake) {},
		"that it may not read":  (*landingtest.Fake).RefuseCommitStatus,
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			rec := land(t, f, map[string]string{pointer: "COMMIT=1\n"}, landing.Record{})
			f.RequireMergeQueue("SQUASH")
			waiting(t, propose(f, "COMMIT=2\n"), "merge queue")
			f.RequireCheck(requiredCheck)
			hold(f)

			_, err := remove(client(f), rec)

			waiting(t, err, "removal pull request #2")
			wantQueued(t, f)
		})
	}
}

func TestPropose_WaitsOnlyOnAPullRequestThatCannotBeQueuedYetAndReportsEveryOtherRefusal(t *testing.T) {
	for _, tc := range []struct {
		kind, message string
		waits         bool
	}{
		{"UNPROCESSABLE", `Pull request Required status check "build" is in progress.`, true},
		{"FORBIDDEN", "Resource not accessible by integration", false},
		{"RATE_LIMITED", "API rate limit exceeded", false},
		{"", "Something went wrong while executing your query", false},
	} {
		t.Run("GraphQL error "+tc.kind, func(t *testing.T) {
			f := queueing(t, "SQUASH")
			f.RefuseQueueing(tc.kind, tc.message+" "+token)

			err := propose(f, "COMMIT=1\n")

			var w *handler.Waiting
			if err == nil || errors.As(err, &w) != tc.waits || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), token) {
				t.Errorf("Propose = %v; want a wait %v that gives GitHub's reason and leaves the token out", err, tc.waits)
			}
		})
	}
	t.Run("HTTP 401", func(t *testing.T) {
		f := queueing(t, "SQUASH")
		f.Answer(http.MethodPost, "/graphql", http.StatusUnauthorized)

		err := propose(f, "COMMIT=1\n")

		var w *handler.Waiting
		if err == nil || errors.As(err, &w) || !strings.Contains(err.Error(), "401") {
			t.Errorf("Propose = %v; want an error, not a wait, naming the status", err)
		}
	})
}

func TestPropose_AsksToBeSentAgainWhenItsPullRequestChangesJustBeforeItMergesOrIsQueued(t *testing.T) {
	closed := func(f *landingtest.Fake) {
		f.ClosePull(1)
		f.Answer(http.MethodPut, "/repos/"+repo+"/pulls/1/merge", http.StatusMethodNotAllowed)
	}
	for _, tc := range []struct {
		name, method, write string
		meanwhile           func(*landingtest.Fake)
	}{
		{"closed before it merges", "", "/merge", closed},
		{"closed before it is queued", "SQUASH", "/graphql", closed},
		{"its branch moved before it is queued", "SQUASH", "/graphql", func(f *landingtest.Fake) { f.Branch(standingProposal) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := queueing(t, tc.method)
			f.BeforeWrite(func(_, path string) error {
				if strings.HasSuffix(path, tc.write) {
					tc.meanwhile(f)
				}
				return nil
			})

			if w := waiting(t, propose(f, "COMMIT=1\n"), "pull request #1"); !w.Redrive {
				t.Errorf("Propose = %#v; want a wait that is sent again", w)
			}
		})
	}
}

func TestPropose_WaitsOutTheRateLimitThatRefusesItsPlaceInTheQueueWhenItsClientHoldsTokens(t *testing.T) {
	f := queueing(t, "SQUASH")
	f.RefuseQueueing("RATE_LIMITED", "API rate limit exceeded")
	c := client(f)
	c.Holds = ghapi.NewHolds(time.Now)

	err := landing.Propose(context.Background(), c, proposal("COMMIT=1\n"))

	var w *handler.Waiting
	if !errors.As(err, &w) || w.LookAgainAt.IsZero() || !errors.Is(err, ghapi.ErrRateLimited) {
		t.Errorf("Propose = %v; want a wait on GitHub's rate limit that says when to look again", err)
	}
}

func TestUnsubscribeAndObserver_WaitOnTheMergeQueueAsARemovalAndFinishOnceItMerges(t *testing.T) {
	f, rec := landed(t)
	f.RequireCheck(requiredCheck)
	_, err := remove(client(f), rec)
	waiting(t, err, requiredCheck)
	f.RequireMergeQueue("SQUASH")
	f.ReportCheck(requiredCheck, "success")

	for range 2 {
		_, err := remove(client(f), rec)
		var w *handler.Waiting
		if !errors.As(err, &w) || !w.Removal || !strings.Contains(w.Detail, "merge queue") {
			t.Fatalf("Remove = %#v; want a removal wait naming the merge queue", err)
		}
		if obs := observeRemoval(t, f, rec, true); obs.Removing == nil || obs.Removing.WaitsOn != w.Detail {
			t.Errorf("the observer reads removing %+v (%s); want the unsubscribe's own wait %q", obs.Removing, obs.StatusDetail, w.Detail)
		}
		wantQueued(t, f, 1)
		f.Edit("README.md", "weather\n")
	}

	f.RunQueue()
	if _, err := remove(client(f), rec); err != nil {
		t.Errorf("Remove once the queue merged = %v; want it done", err)
	}
	wantMain(t, f, map[string]string{"README.md": "weather\n"})
	wantBranches(t, f)
}

func TestWithdraw_KeepsItsPullRequestInTheMergeQueueAndDeletesItsBranchOnceItMerges(t *testing.T) {
	f, rec := landedWithProposal(t)
	f.RequireMergeQueue("SQUASH")

	for range 2 {
		_, err := withdraw(f, keptFiles, rec)
		withdrawalWaits(t, err, "withdrawal pull request #1", "merge queue")
		wantQueued(t, f, 1)
		f.Edit("index.html", keptFiles["index.html"])
	}

	f.RunQueue()
	if _, err := withdraw(f, keptFiles, rec); err != nil {
		t.Errorf("Withdraw once the queue merged = %v; want it done", err)
	}
	wantMain(t, f, keptFiles)
	wantBranches(t, f, standingProposal)
}
