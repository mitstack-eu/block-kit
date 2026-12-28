package landing_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	endsOnceApproved       = "The wait ends once an approving review is given, or once the pull request is merged or closed"
	endsOnceMergedOrClosed = "the wait ends once it is merged or closed"
)

func endsOnceItPasses(check string) string {
	return `The wait ends once "` + check + `" passes, or once the pull request is merged or closed`
}

// waiting is the wait err carries, whose detail names each of words.
func waiting(t *testing.T, err error, words ...string) handler.Waiting {
	t.Helper()
	var w *handler.Waiting
	if !errors.As(err, &w) {
		t.Fatalf("the call answered %v, want a handler.Waiting, so it stays unsettled and is re-driven", err)
	}
	for _, word := range words {
		if !strings.Contains(w.Detail, word) {
			t.Errorf("the call waits with %q, want it to name %q", w.Detail, word)
		}
	}
	return *w
}

func TestUnsubscribe_UnderARequiredCheckReachesMainOnlyThroughItsPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		require func(f *landingtest.Fake, check string)
	}{
		{"by branch protection", (*landingtest.Fake).RequireCheck},
		{"by a ruleset", (*landingtest.Fake).RequireCheckByRuleset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landed(t)
			tc.require(f, "managed-ci")
			mark := len(f.Writes())

			_, err := remove(client(f), rec)
			waiting(t, err, "managed-ci")
			f.ReportCheck("managed-ci", "failure")
			_, err = remove(client(f), rec)
			waiting(t, err, "managed-ci")
			if left := leftOn(f); left.main != fmt.Sprintf("%q", threeFiles) || left.open != 1 || left.merged+left.closed != 0 {
				t.Fatalf("the removal left %+v before the check passed, want main untouched and one pull request, open", left)
			}
			if asked := f.Writes(); slices.ContainsFunc(asked, func(r landingtest.Request) bool { return r.Method == http.MethodPut }) {
				t.Fatalf("writes before the required check passed = %+v, want no merge asked of GitHub", asked)
			}

			f.ReportCheck("managed-ci", "success")
			if _, err := remove(client(f), rec); err != nil {
				t.Fatalf("Remove once the check passed: %v", err)
			}
			if got, want := leftOn(f), (ending{main: "map[]", branches: "[]", merged: 1}); got != want {
				t.Errorf("the removal left %+v, want every landed file removed by one merged pull request, %+v", got, want)
			}
			if sent := f.Writes()[mark:]; slices.ContainsFunc(sent, func(r landingtest.Request) bool { return strings.HasSuffix(r.Path, "/git/refs/heads/main") }) {
				t.Errorf("writes = %+v, want main reached only through the pull request", sent)
			}
		})
	}
}

// The platform reads the trailer to start no build for the merge and to still check the teardown's own pull request.
func TestUnsubscribe_TheRemovalCommitAndItsSquashCarryTheSubscriptionTrailer(t *testing.T) {
	f, rec := waitingRemoval(t)
	head := f.Message("mitstack/" + subscription + "/remove")
	f.ReportCheck("managed-ci", "success")

	if _, err := remove(client(f), rec); err != nil {
		t.Fatalf("Remove once the check passed: %v", err)
	}

	trailer := "Mitstack-Subscription: " + subscription
	for name, message := range map[string]string{"the pull request's head commit": head, "the squash merged onto main": f.Message("main")} {
		if !strings.HasSuffix(message, "\n\n"+trailer) {
			t.Errorf("%s has message %q, want its last paragraph to be the trailer %q", name, message, trailer)
		}
	}
}

func TestUnsubscribe_LeavesNoBranchUnderTheSubscriptionsPrefix(t *testing.T) {
	f, rec := landed(t)
	f.Branch("mitstack/" + subscription + "/land")
	f.Branch("mitstack/" + subscription + "5/land")
	f.Branch("feature/app-work")

	_, err := remove(client(f), rec)
	if want := []string{"feature/app-work", "mitstack/" + subscription + "5/land"}; err != nil || !reflect.DeepEqual(f.Branches(), want) {
		t.Errorf("Remove = %v and left the branches %v, want only those outside the subscription's prefix, %v", err, f.Branches(), want)
	}
}

func TestUnsubscribe_AnswersAProvenDeletedRepositoryAbsentWithNoWrite(t *testing.T) {
	f, rec := landed(t)
	f.DeleteRepository()
	mark := len(f.Writes())

	if obs := observe(t, client(f), rec); obs.State != contract.Absent {
		t.Errorf("observe = %s (%s), want absent for a repository proven deleted", obs.State, obs.StatusDetail)
	}
	_, err := remove(client(f), rec)
	if w := f.Writes()[mark:]; err != nil || len(w) != 0 {
		t.Errorf("Remove = %v after the writes %+v, want nothing left to remove and no write", err, w)
	}
	if listing := (landingtest.Request{Method: http.MethodGet, Path: "/installation/repositories?per_page=1", Authorization: "Bearer " + token}); !slices.Contains(f.Requests(), listing) {
		t.Errorf("requests = %+v, want the installation's repository list read with the same token, since a 404 alone proves no deletion", f.Requests())
	}
}

func TestUnsubscribe_AnswersAnUnreadableRepositoryUnknownWithNoWrite(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *landingtest.Fake)
		token string
	}{
		{"the repository answers 403", func(f *landingtest.Fake) { f.Answer(http.MethodGet, "/repos/"+repo, http.StatusForbidden) }, token},
		{"main's ref answers a rate limit", func(f *landingtest.Fake) {
			f.Answer(http.MethodGet, "/repos/"+repo+"/git/ref/heads/main", http.StatusTooManyRequests)
		}, token},
		{"a landed file's read answers 500", func(f *landingtest.Fake) {
			f.Answer(http.MethodGet, "/repos/"+repo+"/contents/Dockerfile", http.StatusInternalServerError)
		}, token},
		{"the repository answers 404 to a token covering selected repositories", func(f *landingtest.Fake) {
			f.DeleteRepository()
			f.CoverSelectedRepositories()
		}, token},
		{"the repository answers 404 and the installation's list answers 500", func(f *landingtest.Fake) {
			f.DeleteRepository()
			f.Answer(http.MethodGet, "/installation/repositories", http.StatusInternalServerError)
		}, token},
		{"no token", func(*landingtest.Fake) {}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landed(t)
			tc.setup(f)
			mark := len(f.Writes())
			c := ghapi.NewClient(f.URL, tc.token, nil)

			if obs := observe(t, c, rec); obs.State != contract.Unknown {
				t.Errorf("observe = %s (%s), want unknown", obs.State, obs.StatusDetail)
			}
			_, err := remove(c, rec)
			waiting(t, err, repo)
			if w := f.Writes()[mark:]; len(w) != 0 {
				t.Errorf("writes = %+v, want none from a read that failed", w)
			}
		})
	}
}

func TestUnsubscribe_RebuildsItsRemovalOntoMainWhenTheAppChangesAFileWhileItWaits(t *testing.T) {
	f, rec := waitingRemoval(t)

	f.Edit("index.html", "<h1>my weather</h1>\n")
	f.ReportCheck("managed-ci", "success")
	got, err := remove(client(f), rec)
	if err != nil {
		t.Fatalf("Remove after main moved: %v, want the removal rebuilt onto main's new head and merged", err)
	}
	if want := map[string]string{"index.html": "<h1>my weather</h1>\n"}; !reflect.DeepEqual(f.Main(), want) {
		t.Errorf("main = %v, want only the file the app changed while the removal waited, %v", f.Main(), want)
	}
	if want := []landing.Kept{{Repository: repo, Path: "index.html", Reason: "changed"}}; !reflect.DeepEqual(got.Kept, want) {
		t.Errorf("Kept = %+v, want %+v", got.Kept, want)
	}
}

// GitHub answers 409 when the head it was sent is not the one that stands, so another call moved it.
func TestUnsubscribe_WaitsWhileGitHubRefusesTheMergeAndIsSentAgainAtOnceOnlyWhenTheHeadMoved(t *testing.T) {
	for status, again := range map[int]bool{http.StatusMethodNotAllowed: false, http.StatusConflict: true} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f, rec := landed(t)
			f.Answer(http.MethodPut, "/repos/"+repo+"/pulls/1/merge", status)

			_, err := remove(client(f), rec)
			if w := waiting(t, err, "#1", f.PullURL(1), endsOnceMergedOrClosed); w.Redrive != again {
				t.Errorf("Remove = %#v, want a wait whose Redrive is %v", w, again)
			}
			if left, branch := leftOn(f), `["mitstack/`+subscription+`/remove"]`; left.open != 1 || left.merged+left.closed != 0 || left.branches != branch {
				t.Errorf("the refused removal left %+v, want its pull request open and its branch %s kept while it waits", left, branch)
			}
		})
	}
}

func TestUnsubscribe_OpensTheRemovalAgainWhenSomeoneClosedIt(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ClosePull(1)

	_, err := remove(client(f), rec)
	waiting(t, err, "("+f.PullURL(2)+")")
	if strings.Contains(err.Error(), f.PullURL(1)+")") {
		t.Errorf("Remove waits on %q, want the closed pull request %s left unnamed", err, f.PullURL(1))
	}
	f.ReportCheck("managed-ci", "success")
	if _, err := remove(client(f), rec); err != nil {
		t.Fatalf("Remove after the removal was closed: %v", err)
	}
	if got, want := leftOn(f), (ending{main: "map[]", branches: "[]", merged: 1, closed: 1}); got != want {
		t.Errorf("the removal left %+v, want every landed file removed, the closed pull request left and a second merged, %+v", got, want)
	}
}

// waitingRemoval lands the starter under a required managed-ci check and leaves its removal pull request #1 open on it.
func waitingRemoval(t *testing.T) (*landingtest.Fake, landing.Record) {
	t.Helper()
	f, rec := landed(t)
	f.RequireCheck("managed-ci")
	_, err := remove(client(f), rec)
	waiting(t, err, "managed-ci")
	return f, rec
}

func observeRemoval(t *testing.T, f *landingtest.Fake, rec landing.Record, unsubscribing bool) contract.Observation {
	return observeAs(t, client(f), rec, unsubscribing)
}

func observeAs(t *testing.T, c *ghapi.Client, rec landing.Record, unsubscribing bool) contract.Observation {
	t.Helper()
	identity := identityOf(t, rec)
	o := landing.Observer{Client: func(context.Context, contract.Desired) (*ghapi.Client, error) { return c, nil }}
	ref := contract.ResourceRef{Name: "starter", Type: "github.scaffold-commit", Identity: identity, Unsubscribing: unsubscribing,
		Desired: contract.Desired{Identity: contract.Identity{SubscriptionID: subscription}}}
	obs, err := o.ObserveResource(context.Background(), ref)
	if err != nil {
		t.Fatalf("ObserveResource: %v", err)
	}
	return obs
}

// The unsubscribe and the observer read one judgement of the required checks, so the wait the unsubscribe answers is the one the observer names.
func TestUnsubscribeAndObserver_NameTheSameWaitWhileARequiredCheckIsQueuedRunningOrFailed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *landingtest.Fake)
		check   string
		naming  string
		// run is the page the wait names when a commit status, not a check run, reports the check.
		run string
	}{
		{"its required check is queued", func(f *landingtest.Fake) { f.RunCheck("managed-ci", "queued") }, "managed-ci", "is queued", ""},
		{"its required check is running", func(f *landingtest.Fake) { f.RunCheck("managed-ci", "in_progress") }, "managed-ci", "is running", ""},
		{"its required check failed", func(f *landingtest.Fake) { f.ReportCheck("managed-ci", "failure") }, "managed-ci", "failed", ""},
		{"its required check failed while a review is also required", func(f *landingtest.Fake) {
			f.RequireReviews(1)
			f.ReportCheck("managed-ci", "failure")
		}, "managed-ci", "failed", ""},
		{"one required check failed while another runs", func(f *landingtest.Fake) {
			f.RunCheck("managed-ci", "in_progress")
			f.RequireCheck("lint")
			f.ReportCheck("lint", "failure")
		}, "lint", "failed", ""},
		{"its required check reports a failed commit status", func(f *landingtest.Fake) {
			f.ReportStatus("managed-ci", "failure", "https://ci.example/builds/7")
		}, "managed-ci", "failed", "https://ci.example/builds/7"},
		{"its check run failed and a commit status of that check is pending, which is further along", func(f *landingtest.Fake) {
			f.ReportCheck("managed-ci", "failure")
			f.ReportStatus("managed-ci", "pending", "https://ci.example/builds/8")
		}, "managed-ci", "is queued", "https://ci.example/builds/8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := waitingRemoval(t)
			tc.arrange(f)
			run := cmp.Or(tc.run, f.RunURL(tc.check))

			_, err := remove(client(f), rec)
			obs := observeRemoval(t, f, rec, true)

			w := waiting(t, err)
			if !w.Removal {
				t.Errorf("Remove once %s = %#v, want Removal set", tc.name, w)
			}
			if obs.State != contract.Present || obs.Removing == nil {
				t.Fatalf("observe once %s = %s with removing %+v (%s), want present with removing", tc.name, obs.State, obs.Removing, obs.StatusDetail)
			}
			if w.Detail != obs.Removing.WaitsOn {
				t.Errorf("once %s the unsubscribe waits on %q and the observer on %q, want one wait", tc.name, w.Detail, obs.Removing.WaitsOn)
			}
			for _, naming := range []string{"#1", repo, f.PullURL(1), `"` + tc.check + `"`, tc.naming, run, endsOnceItPasses(tc.check)} {
				if !strings.Contains(obs.Removing.WaitsOn, naming) {
					t.Errorf("waitsOn = %q, want it to name %q", obs.Removing.WaitsOn, naming)
				}
			}
		})
	}
}

// Any CI may post a status, and some carry a token in its target_url, so the wait names the page alone.
func TestUnsubscribeAndObserver_NameACommitStatusPageWithoutItsCredentialsQueryOrFragment(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ReportStatus("managed-ci", "failure", "https://bot:hunter2@ci.example/builds/9?token=abc123#log")

	_, err := remove(client(f), rec)
	obs := observeRemoval(t, f, rec, true)

	w := waiting(t, err)
	if obs.Removing == nil {
		t.Fatalf("observe once the status failed = %+v, want it removing", obs)
	}
	for name, wait := range map[string]string{"the unsubscribe": w.Detail, "the observer": obs.Removing.WaitsOn} {
		if !strings.Contains(wait, "(run https://ci.example/builds/9)") {
			t.Errorf("%s waits on %q, want it to name the run page https://ci.example/builds/9", name, wait)
		}
		for _, leaked := range []string{"bot", "hunter2", "token", "abc123", "#log"} {
			if strings.Contains(wait, leaked) {
				t.Errorf("%s waits on %q, want no %q from the status's target_url", name, wait, leaked)
			}
		}
	}
}

func TestObserver_NamesNoRunPageForAStatusTargetThatIsNoWebAddress(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ReportStatus("managed-ci", "failure", "javascript:alert(1)")

	obs := observeRemoval(t, f, rec, true)

	if obs.Removing == nil || strings.Contains(obs.Removing.WaitsOn, "run ") {
		t.Errorf("observe removing = %+v, want a wait naming the failed check and no run page for a target that is no http or https address", obs.Removing)
	}
}

func TestObserver_ReadsNoRemovalUnderWayOnceNothingMovesIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *landingtest.Fake)
	}{
		{"it closed unmerged while its check runs", func(f *landingtest.Fake) {
			f.RunCheck("managed-ci", "in_progress")
			f.ClosePull(1)
		}},
		{"its required check has not started", func(*landingtest.Fake) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := waitingRemoval(t)
			tc.arrange(f)

			obs := observeRemoval(t, f, rec, true)

			if obs.State != contract.Present || obs.Removing != nil {
				t.Errorf("observe once %s = %s with removing %+v (%s), want present with no removing, so the attempt budget applies", tc.name, obs.State, obs.Removing, obs.StatusDetail)
			}
		})
	}
}

func TestObserver_OutsideAnUnsubscribeReadsNoRemovalAndNoPullRequest(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.RunCheck("managed-ci", "in_progress")
	mark := len(f.Requests())

	obs := observeRemoval(t, f, rec, false)

	if obs.State != contract.Present || obs.Removing != nil {
		t.Errorf("observe outside an unsubscribe = %s with removing %+v, want present with no removing", obs.State, obs.Removing)
	}
	if asked := f.Requests()[mark:]; slices.ContainsFunc(asked, func(r landingtest.Request) bool { return strings.Contains(r.Path, "/pulls") }) {
		t.Errorf("observe outside an unsubscribe called %+v, want no pull request read", asked)
	}
}

func TestObserver_ReadsAnUnreadableRemovalPullRequestUnknown(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.RunCheck("managed-ci", "in_progress")
	f.Answer(http.MethodGet, "/repos/"+repo+"/pulls", http.StatusInternalServerError)

	obs := observeRemoval(t, f, rec, true)

	if obs.State != contract.Unknown {
		t.Errorf("observe while the removal pull request cannot be read = %s (%s), want unknown, since a failed read proves nothing", obs.State, obs.StatusDetail)
	}
}

// reviewHeldRemoval lands the starter under a required review and leaves its removal pull request #1 open, which GitHub holds back for approvals.
func reviewHeldRemoval(t *testing.T, approvals int) (*landingtest.Fake, landing.Record) {
	t.Helper()
	f, rec := landed(t)
	f.RequireReviews(approvals)
	_, err := remove(client(f), rec)
	waiting(t, err, "#1")
	return f, rec
}

func TestObserver_ReadsARemovalHeldBackForAReviewAsRemovingNamingTheReview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *landingtest.Fake)
		naming  []string
	}{
		{"no review given", func(*landingtest.Fake) {}, []string{"an approving review", endsOnceApproved}},
		{"only a ruleset requires the review", func(f *landingtest.Fake) {
			f.RequireReviews(0)
			f.RequireReviewsByRuleset(1)
		}, []string{"an approving review", endsOnceApproved}},
		{"a review given and a reviewer who then requested changes", func(f *landingtest.Fake) {
			f.Review(1, "ana", "APPROVED")
			f.Review(1, "bo", "CHANGES_REQUESTED")
		}, []string{"an approving review", "requested changes", "The wait ends once an approving review leaves no reviewer requesting changes, or once the pull request is merged or closed"}},
		{"its required check passed", func(f *landingtest.Fake) {
			f.RequireCheck("managed-ci")
			f.ReportCheck("managed-ci", "success")
		}, []string{"an approving review", endsOnceApproved}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := reviewHeldRemoval(t, 1)
			tc.arrange(f)

			obs := observeRemoval(t, f, rec, true)

			if obs.State != contract.Present || obs.Removing == nil {
				t.Fatalf("observe with %s = %s with removing %+v (%s), want present with removing", tc.name, obs.State, obs.Removing, obs.StatusDetail)
			}
			for _, naming := range append([]string{"#1", repo, f.PullURL(1)}, tc.naming...) {
				if !strings.Contains(obs.Removing.WaitsOn, naming) {
					t.Errorf("waitsOn = %q, want it to name %q", obs.Removing.WaitsOn, naming)
				}
			}
		})
	}
}

func TestUnsubscribeAndObserver_NameThePullRequestsAddressAndWhatEndsTheWaitWhileARequiredReviewIsMissing(t *testing.T) {
	f, rec := reviewHeldRemoval(t, 1)

	_, err := remove(client(f), rec)
	obs := observeRemoval(t, f, rec, true)

	w := waiting(t, err)
	if obs.Removing == nil {
		t.Fatalf("observe while the required review is missing = %+v, want it removing", obs)
	}
	for _, tc := range []struct{ name, wait, ends string }{
		{"the unsubscribe", w.Detail, endsOnceMergedOrClosed},
		{"the observer", obs.Removing.WaitsOn, endsOnceApproved},
	} {
		for _, naming := range []string{"(" + f.PullURL(1) + ")", tc.ends} {
			if !strings.Contains(tc.wait, naming) {
				t.Errorf("%s waits on %q, want it to name %q", tc.name, tc.wait, naming)
			}
		}
	}
}

func TestUnsubscribeAndObserver_NameThePullRequestUnderTheHostGitHubServesItsPagesOn(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ServePagesUnder("https://code.acme.example")
	f.ReportCheck("managed-ci", "failure")

	_, err := remove(client(f), rec)
	obs := observeRemoval(t, f, rec, true)

	w := waiting(t, err)
	if obs.Removing == nil {
		t.Fatalf("observe once the check failed = %+v, want it removing", obs)
	}
	for name, wait := range map[string]string{"the unsubscribe": w.Detail, "the observer": obs.Removing.WaitsOn} {
		if want := "(https://code.acme.example/" + repo + "/pull/1)"; !strings.Contains(wait, want) {
			t.Errorf("%s waits on %q, want it to name the address GitHub answered, %s", name, wait, want)
		}
		if strings.Contains(wait, "github.com") {
			t.Errorf("%s waits on %q, want no host GitHub did not answer", name, wait)
		}
	}
}

func TestObserver_ReadsNoRemovingWhenNoReviewHoldsTheRemovalBack(t *testing.T) {
	reviewHeld := func(t *testing.T) (*landingtest.Fake, landing.Record) { return reviewHeldRemoval(t, 1) }
	for _, tc := range []struct {
		name    string
		waiting func(t *testing.T) (*landingtest.Fake, landing.Record)
		arrange func(f *landingtest.Fake)
	}{
		{"main requires no review", waitingRemoval, func(f *landingtest.Fake) { f.ReportCheck("managed-ci", "success") }},
		{"the required review was given", reviewHeld, func(f *landingtest.Fake) { f.Review(1, "ana", "APPROVED") }},
		{"a reviewer approved, then another only commented", reviewHeld, func(f *landingtest.Fake) {
			f.Review(1, "ana", "APPROVED")
			f.Review(1, "bo", "COMMENTED")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := tc.waiting(t)
			tc.arrange(f)

			obs := observeRemoval(t, f, rec, true)

			if obs.State != contract.Present || obs.Removing != nil {
				t.Errorf("observe once %s = %s with removing %+v (%s), want present with no removing", tc.name, obs.State, obs.Removing, obs.StatusDetail)
			}
		})
	}
}

func TestObserver_ReadsUnknownNamingTheReviewReadThatFailed(t *testing.T) {
	for _, path := range []string{"/branches/main/protection", "/rules/branches/main", "/pulls/1/reviews"} {
		t.Run(path, func(t *testing.T) {
			f, rec := reviewHeldRemoval(t, 1)
			f.Answer(http.MethodGet, "/repos/"+repo+path, http.StatusInternalServerError)

			obs := observeRemoval(t, f, rec, true)

			if obs.State != contract.Unknown || !strings.Contains(obs.StatusDetail, path) {
				t.Errorf("observe while GET %s fails = %s (%s), want unknown naming the read, since a failed read proves nothing", path, obs.State, obs.StatusDetail)
			}
		})
	}
}

func TestUnsubscribeAndObserver_ReadTheRemovalUnderWayWhileItsCheckRunsAndGitHubRefusesTheStatusRead(t *testing.T) {
	for _, status := range []string{"queued", "in_progress"} {
		t.Run(status, func(t *testing.T) {
			f, rec := waitingRemoval(t)
			f.RunCheck("managed-ci", status)
			f.RefuseCommitStatus()

			_, err := remove(client(f), rec)

			if w := waiting(t, err); !w.Removal {
				t.Errorf("Remove while its check is %s and the status read answers 403 = %#v, want a handler.Waiting with Removal set, so the wait spends no attempt", status, err)
			}
			if obs := observeRemoval(t, f, rec, true); obs.State != contract.Present || obs.Removing == nil {
				t.Errorf("observe while the check is %s and the status read answers 403 = %s with removing %+v (%s), want present with removing", status, obs.State, obs.Removing, obs.StatusDetail)
			}
		})
	}
}

func TestUnsubscribe_NamesThePermissionAndTheInstallationWhenGitHubRefusesTheStatusRead(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.RefuseCommitStatus()

	_, err := remove(client(f), rec)

	waiting(t, err, "the installation of acme lacks the permission statuses=read", `"managed-ci"`, f.PullURL(1), "waits until its checks can be read or it is merged or closed")
}

func TestUnsubscribe_WaitsNamingTheFailedCheckWhenGitHubRefusesTheStatusRead(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ReportCheck("managed-ci", "failure")
	f.RefuseCommitStatus()

	_, err := remove(client(f), rec)

	waiting(t, err, "managed-ci")
	if pulls := f.Pulls(); len(pulls) != 1 || pulls[0].Merged {
		t.Errorf("pull requests = %+v, want one, unmerged, since a failed check never lets it past", pulls)
	}
}

func TestUnsubscribe_MergesOnAPassedCheckWhileGitHubRefusesTheStatusRead(t *testing.T) {
	f, rec := waitingRemoval(t)
	f.ReportCheck("managed-ci", "success")
	f.RefuseCommitStatus()

	_, err := remove(client(f), rec)

	if left := leftOn(f); err != nil || left.merged != 1 || left.open+left.closed != 0 {
		t.Errorf("Remove once the check passed with the status read refused = %v and left %+v, want the one removal merged", err, left)
	}
}

func removeForAppDelete(c *ghapi.Client, rec landing.Record) (landing.Result, error) {
	return landing.Remove(contract.WithAppDeleting(context.Background()), c, landing.Removal{Subscription: subscription, Records: []landing.Record{rec}})
}

func TestUnsubscribe_ForAnAppsDeleteLeavesEveryLandedFileChangedOrNotAndReportsNoneKept(t *testing.T) {
	f, rec := landed(t)
	f.Edit("index.html", "<h1>my weather</h1>\n")
	main, mark := f.Main(), len(f.Writes())

	got, err := removeForAppDelete(client(f), rec)

	if err != nil || len(got.Kept) != 0 {
		t.Errorf("Remove for an app's delete = %+v, %v; want nothing kept, since the whole repository stays", got, err)
	}
	if w := f.Writes()[mark:]; len(w) != 0 || !reflect.DeepEqual(f.Main(), main) {
		t.Errorf("writes = %+v and main = %v, want no write, with no removal open and no branch under the subscription's prefix, and main as the app had it, %v", w, f.Main(), main)
	}
}

func TestUnsubscribe_ForAnAppsDeleteWritesNothingToARepositoryThatIsGoneOrCannotBeRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		arrange  func(f *landingtest.Fake)
		waitsFor string
	}{
		{"the repository is proven deleted", (*landingtest.Fake).DeleteRepository, ""},
		{"the repository answers 403", func(f *landingtest.Fake) { f.Answer(http.MethodGet, "/repos/"+repo, http.StatusForbidden) }, repo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := waitingRemoval(t)
			tc.arrange(f)
			mark := len(f.Writes())

			_, err := removeForAppDelete(client(f), rec)

			if tc.waitsFor != "" {
				waiting(t, err, tc.waitsFor)
			} else if err != nil {
				t.Errorf("Remove = %v, want nothing left to close", err)
			}
			if w := f.Writes()[mark:]; len(w) != 0 {
				t.Errorf("writes = %+v, want none", w)
			}
		})
	}
}

func TestUnsubscribe_ForAnAppsDeleteTakesARefusedCloseForDoneOnlyOnceAnotherRequestClosedThePullRequest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refusal error
		read    string
		done    bool
	}{
		{"another request closes it at the same moment", nil, `{"state":"closed"}`, true},
		{"GitHub says so, and it still reads open", nil, `{"state":"open"}`, false},
		{"GitHub says so, and it cannot be read", nil, "<html>", false},
		{"GitHub refuses the close for another reason", errors.New("Validation Failed"), `{"state":"closed"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := waitingRemoval(t)
			f.BeforeWrite(func(string, string) error { f.BeforeWrite(nil); f.ClosePull(1); return tc.refusal })
			answers := http.NewServeMux()
			answers.Handle("/", f.Config.Handler)
			answers.HandleFunc("GET /repos/"+repo+"/pulls/1", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, tc.read) })
			github := httptest.NewServer(answers)
			defer github.Close()

			if _, err := removeForAppDelete(ghapi.NewClient(github.URL, token, nil), rec); (err == nil) != tc.done || (len(f.Branches()) == 0) != tc.done {
				t.Errorf("Remove = %v and left the branches %q; want the close taken for done %v", err, f.Branches(), tc.done)
			}
		})
	}
}

func TestUnsubscribe_SentAgainLeavesAFileAddedSinceItsRemovalMergedAndRemovesOneItsSubscriptionLandedAgain(t *testing.T) {
	dockerfile := map[string]string{"Dockerfile": threeFiles["Dockerfile"]}
	for _, tc := range []struct {
		name     string
		addAgain func(t *testing.T, f *landingtest.Fake)
		observed contract.State
		main     map[string]string
	}{
		{"another holder of the repository added it", func(_ *testing.T, f *landingtest.Fake) { f.Seed(dockerfile) }, contract.Absent, dockerfile},
		{"another holder added it after a person merged the removal under its title alone", func(t *testing.T, f *landingtest.Fake) {
			mustLand(t, f, marked(dockerfile))
			title := "mitstack: remove the files subscription " + subscription + " landed (#2)"
			if _, err := client(f).CommitChanges(context.Background(), repo, f.Head(), title, map[string]*string{"Dockerfile": nil}); err != nil {
				t.Fatalf("setup: CommitChanges = %v", err)
			}
			f.Seed(dockerfile)
		}, contract.Absent, dockerfile},
		{"its subscription landed it", func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, marked(dockerfile)) }, contract.Present, map[string]string{}},
		{"its subscription withdrew it and landed it with no trailer", func(t *testing.T, f *landingtest.Fake) {
			if _, err := withdraw(f, nil, mustLand(t, f, marked(dockerfile))); err != nil {
				t.Fatalf("setup: Withdraw = %v", err)
			}
			land(t, f, dockerfile, landing.Record{})
		}, contract.Present, map[string]string{}},
		{"GitHub does not say who added it", func(_ *testing.T, f *landingtest.Fake) {
			f.Seed(dockerfile)
			f.Answer(http.MethodGet, commitsPath, http.StatusInternalServerError)
		}, contract.Unknown, dockerfile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landed(t)
			if _, err := remove(client(f), rec); err != nil {
				t.Fatalf("setup: Remove = %v", err)
			}
			tc.addAgain(t, f)

			obs := observeRemoval(t, f, rec, true)
			_, err := remove(client(f), rec)

			if unread := tc.observed == contract.Unknown; obs.State != tc.observed || (err != nil) != unread {
				t.Errorf("observe = %s (%s), then Remove = %v; want %s, and a wait only while the history cannot be read", obs.State, obs.StatusDetail, err, tc.observed)
			} else if unread {
				waiting(t, err, repo+" cannot be read")
			}
			wantMain(t, f, tc.main)
		})
	}
}

func TestObserver_DuringAnAppsDeleteReadsALandingLeftOnMainAbsentOnceNoBranchOfItsSubscriptionIsLeft(t *testing.T) {
	observer := func(c *ghapi.Client) handler.Observer {
		return landing.Observer{Client: func(context.Context, contract.Desired) (*ghapi.Client, error) { return c, nil }}
	}
	offer := func(c *ghapi.Client) handler.Observer {
		return landing.OfferObserver{Client: func(context.Context, contract.Desired) (*ghapi.Client, error) { return c, nil }}
	}
	nothing := func(*landingtest.Fake) {}
	branch := func(name string) func(*landingtest.Fake) { return func(f *landingtest.Fake) { f.Branch(name) } }
	for _, tc := range []struct {
		name          string
		observer      func(c *ghapi.Client) handler.Observer
		arrange       func(f *landingtest.Fake)
		unsubscribing bool
		want          contract.State
	}{
		{"Observer during the delete's unsubscribe", observer, nothing, true, contract.Absent},
		{"OfferObserver during the delete's unsubscribe", offer, nothing, true, contract.Absent},
		{"only a branch of the app's own left", observer, branch("feature/app-work"), true, contract.Absent},
		{"the repository proven deleted", observer, (*landingtest.Fake).DeleteRepository, true, contract.Absent},
		{"the subscription's removal branch left", observer, branch("mitstack/" + subscription + "/remove"), true, contract.Present},
		{"the subscription's removal branch left, read through OfferObserver", offer, branch("mitstack/" + subscription + "/remove"), true, contract.Present},
		{"the repository answering 403", observer, func(f *landingtest.Fake) { f.Answer(http.MethodGet, "/repos/"+repo, http.StatusForbidden) }, true, contract.Unknown},
		{"Observer outside an unsubscribe", observer, nothing, false, contract.Present},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			identity := identityOf(t, land(t, f, threeFiles, landing.Record{}))
			tc.arrange(f)
			ref := contract.ResourceRef{Name: "starter", Type: "github.scaffold-commit", Identity: identity, Unsubscribing: tc.unsubscribing,
				Desired: contract.Desired{Identity: contract.Identity{SubscriptionID: subscription}}}

			obs, err := tc.observer(client(f)).ObserveResource(contract.WithAppDeleting(context.Background()), ref)

			if err != nil || obs.State != tc.want {
				t.Errorf("observe with main carrying every landed file = %s (%s), %v; want %s", obs.State, obs.StatusDetail, err, tc.want)
			}
		})
	}
}
