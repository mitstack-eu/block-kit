package landing_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	requiredCheck    = "app build"
	standingProposal = "mitstack/" + subscription + "/upstream"
)

var keptFiles = map[string]string{"CLAUDE.md": threeFiles["CLAUDE.md"], "index.html": threeFiles["index.html"]}

// landedWithProposal is a main holding threeFiles as the returned record has them, beside another branch the subscription keeps open.
func landedWithProposal(t *testing.T) (*landingtest.Fake, landing.Record) {
	t.Helper()
	f := landingtest.New(t, repo)
	rec := land(t, f, threeFiles, landing.Record{})
	f.Branch(standingProposal)
	return f, rec
}

func withdraw(f *landingtest.Fake, files map[string]string, prior landing.Record) (landing.Result, error) {
	return landing.Withdraw(context.Background(), client(f), subscription, landing.Landing{Repository: repo, Files: files, Prior: prior})
}

func withdrawalWaits(t *testing.T, err error, words ...string) {
	t.Helper()
	var w *handler.Waiting
	if !errors.As(err, &w) || w.Removal {
		t.Fatalf("Withdraw = %#v, want a handler.Waiting that is no removal wait, since nothing is unsubscribing", err)
	}
	for _, word := range words {
		if !strings.Contains(w.Detail, word) {
			t.Errorf("Withdraw waits with %q, want it to name %q", w.Detail, word)
		}
	}
}

func wantMain(t *testing.T, f *landingtest.Fake, want map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(f.Main(), want) {
		t.Errorf("main = %v, want %v", f.Main(), want)
	}
}

func wantBranches(t *testing.T, f *landingtest.Fake, want ...string) {
	t.Helper()
	if got := f.Branches(); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("branches = %v, want %v", got, want)
	}
}

func TestWithdraw_TakesADroppedUnchangedFileOffMainOnceTheRequiredCheckPassesAndLeavesTheOtherBranch(t *testing.T) {
	f, rec := landedWithProposal(t)
	f.RequireCheck(requiredCheck)
	f.ReportCheck(requiredCheck, "failure")

	for range 2 {
		_, err := withdraw(f, keptFiles, rec)
		withdrawalWaits(t, err, "withdrawal pull request #1", f.PullURL(1), requiredCheck, "failed")
	}
	wantMain(t, f, threeFiles)

	f.ReportCheck(requiredCheck, "success")
	got, err := withdraw(f, keptFiles, rec)

	if err != nil || len(got.Kept) != 0 {
		t.Fatalf("Withdraw once the check passed = %+v, %v, want nothing kept and no error", got, err)
	}
	wantMain(t, f, keptFiles)
	wantBranches(t, f, standingProposal)
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged || !strings.Contains(pulls[0].Body, "`Dockerfile`") {
		t.Errorf("pull requests = %+v, want one, merged, naming the Dockerfile", pulls)
	}
	if want := "\n\nMitstack-Subscription: " + subscription; !strings.HasSuffix(f.Message("main"), want) {
		t.Errorf("the merge's message = %q, want it to end with the trailer %q", f.Message("main"), want)
	}
}

func TestWithdraw_LeavesMainAsItIsWhenItHoldsNoUnchangedFileTheNewSetDrops(t *testing.T) {
	edited := maps.Clone(threeFiles)
	edited["Dockerfile"] = "FROM scratch\n"
	kept := []landing.Kept{{Repository: repo, Path: "Dockerfile", Reason: "changed"}}
	for _, tc := range []struct {
		name     string
		onMain   map[string]string
		dropped  landing.File
		wantKept []landing.Kept
	}{
		{"the app edited it", edited, landing.File{Path: "Dockerfile", Created: true}, kept},
		{"it never reached main", keptFiles, landing.File{Path: "Dockerfile", Created: true}, nil},
		{"main held it before the landing", threeFiles, landing.File{Path: "Dockerfile"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(tc.onMain)
			tc.dropped.Blob = landing.BlobHash([]byte(threeFiles["Dockerfile"]))

			got, err := withdraw(f, keptFiles, landing.Record{Repository: repo, Files: []landing.File{tc.dropped}})

			if err != nil || len(got.Kept)+len(tc.wantKept) > 0 && !reflect.DeepEqual(got.Kept, tc.wantKept) {
				t.Errorf("Withdraw = %+v, %v, want kept %+v", got, err, tc.wantKept)
			}
			if w := f.Writes(); len(w) != 0 {
				t.Errorf("writes = %+v, want none", w)
			}
		})
	}
}

func TestWithdraw_ReadsOnlyItsOwnBranchWhileTheNewSetDropsNoFile(t *testing.T) {
	f, rec := landedWithProposal(t)
	mark := len(f.Requests())

	if _, err := withdraw(f, threeFiles, rec); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}

	got := f.Requests()[mark:]
	if len(got) != 1 || got[0].Method != http.MethodGet || !strings.HasSuffix(got[0].Path, "/withdrawal") {
		t.Errorf("requests = %+v, want one read of the withdrawal's branch", got)
	}
}

func TestWithdraw_LeavesOnMainAFileTheLandingListsAgainWhileItsWithdrawalWaits(t *testing.T) {
	onlyClaude := map[string]string{"CLAUDE.md": threeFiles["CLAUDE.md"]}
	for _, tc := range []struct {
		name  string
		again map[string]string
	}{
		{"every dropped file", threeFiles},
		{"one of two dropped files", keptFiles},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landedWithProposal(t)
			f.RequireCheck(requiredCheck)
			_, err := withdraw(f, onlyClaude, rec)
			withdrawalWaits(t, err, requiredCheck)
			f.ReportCheck(requiredCheck, "success")

			_, err = withdraw(f, tc.again, rec)

			if err != nil {
				t.Fatalf("Withdraw: %v", err)
			}
			wantMain(t, f, tc.again)
			wantBranches(t, f, standingProposal)
			if p := f.Pulls()[0]; p.Open || p.Merged && strings.Contains(p.Body, "index.html") {
				t.Errorf("pull request = %+v, want it merged or closed, and naming no file the landing lists again", p)
			}
		})
	}
}

func TestWithdraw_JudgesEveryLandingOfTheRepositoryTogether(t *testing.T) {
	onlyIndex := map[string]string{"index.html": threeFiles["index.html"]}
	for _, tc := range []struct {
		name      string
		other     map[string]string
		wantMain  map[string]string
		wantPulls int
	}{
		{"another landing drops nothing", onlyIndex, keptFiles, 1},
		{"another landing lists the dropped file", threeFiles, threeFiles, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			first := land(t, f, map[string]string{"CLAUDE.md": threeFiles["CLAUDE.md"], "Dockerfile": threeFiles["Dockerfile"]}, landing.Record{})
			second := land(t, f, onlyIndex, landing.Record{})
			f.RequireCheck(requiredCheck)
			both := func() error {
				_, err := landing.Withdraw(context.Background(), client(f), subscription,
					landing.Landing{Repository: repo, Files: map[string]string{"CLAUDE.md": threeFiles["CLAUDE.md"]}, Prior: first},
					landing.Landing{Repository: repo, Files: tc.other, Prior: second})
				return err
			}

			for range tc.wantPulls {
				withdrawalWaits(t, both(), requiredCheck)
			}
			f.ReportCheck(requiredCheck, "success")
			err := both()

			if err != nil || len(f.Pulls()) != tc.wantPulls {
				t.Errorf("Withdraw = %v after %d pull requests, want no error after %d", err, len(f.Pulls()), tc.wantPulls)
			}
			wantMain(t, f, tc.wantMain)
		})
	}
}

func TestWithdraw_RefusesAnythingButTheLandingsOfOneRepository(t *testing.T) {
	f := landingtest.New(t, repo)
	for name, landings := range map[string][]landing.Landing{
		"no landing":       nil,
		"two repositories": {{Repository: repo}, {Repository: "acme/shop"}},
	} {
		_, withdrawn := landing.Withdraw(context.Background(), client(f), subscription, landings...)
		_, read := landing.ReadWithdrawal(context.Background(), client(f), subscription, landings...)

		if withdrawn == nil || read == nil || len(f.Requests()) != 0 {
			t.Errorf("%s: Withdraw = %v and ReadWithdrawal = %v after %d requests, want each refused before any", name, withdrawn, read, len(f.Requests()))
		}
	}
}

func TestWithdraw_FollowsTheLandThatBringsTheReplacement(t *testing.T) {
	f, rec := landedWithProposal(t)
	replaced := map[string]string{"CLAUDE.md": threeFiles["CLAUDE.md"], "index.html": threeFiles["index.html"], "Containerfile": "FROM nginx:1.27\n"}

	again := land(t, f, replaced, rec)
	f.RequireCheck(requiredCheck)
	_, err := withdraw(f, replaced, rec)
	withdrawalWaits(t, err, requiredCheck)
	f.ReportCheck(requiredCheck, "success")
	_, err = withdraw(f, replaced, again)

	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	wantMain(t, f, replaced)
}

func TestReadWithdrawal_SaysWhatAWithdrawWouldDoAndWithdrawThenDoesIt(t *testing.T) {
	opened := func(t *testing.T, f *landingtest.Fake, rec landing.Record) {
		t.Helper()
		f.RequireCheck(requiredCheck)
		_, err := withdraw(f, keptFiles, rec)
		withdrawalWaits(t, err, requiredCheck)
	}
	for _, tc := range []struct {
		name             string
		arrange          func(t *testing.T, f *landingtest.Fake, rec landing.Record)
		carried, changes bool
		waitsOn          string
	}{
		{"no pull request is open", func(*testing.T, *landingtest.Fake, landing.Record) {}, false, true, ""},
		{"the required check has not reported", opened, false, false, "withdrawal pull request #1"},
		{"the required check passed", func(t *testing.T, f *landingtest.Fake, rec landing.Record) {
			opened(t, f, rec)
			f.ReportCheck(requiredCheck, "success")
		}, false, true, ""},
		{"the required check passed and a required review is missing", func(t *testing.T, f *landingtest.Fake, rec landing.Record) {
			opened(t, f, rec)
			f.ReportCheck(requiredCheck, "success")
			f.RequireReviews(1)
		}, false, false, "waits on an approving review"},
		{"the app deleted the file", func(_ *testing.T, f *landingtest.Fake, _ landing.Record) { f.Remove("Dockerfile") }, true, false, ""},
		{"the app edited the file", func(_ *testing.T, f *landingtest.Fake, _ landing.Record) { f.Edit("Dockerfile", "FROM scratch\n") }, true, false, ""},
		{"the file left main while the pull request is open", func(t *testing.T, f *landingtest.Fake, rec landing.Record) {
			opened(t, f, rec)
			f.Remove("Dockerfile")
		}, false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landedWithProposal(t)
			tc.arrange(t, f, rec)
			mark := len(f.Writes())

			state, err := landing.ReadWithdrawal(context.Background(), client(f), subscription, landing.Landing{Repository: repo, Files: keptFiles, Prior: rec})
			read := len(f.Writes())
			_, _ = withdraw(f, keptFiles, rec)
			wrote := len(f.Writes()) > read

			if err != nil || state.Carried != tc.carried || state.Changes() != tc.changes || !strings.Contains(state.WaitsOn, tc.waitsOn) {
				t.Errorf("ReadWithdrawal = %+v, %v, want carried %v, changes %v and a wait naming %q", state, err, tc.carried, tc.changes, tc.waitsOn)
			}
			if read != mark || wrote != tc.changes {
				t.Errorf("ReadWithdrawal made %d writes and the Withdraw after it wrote %v, want none and %v", read-mark, wrote, tc.changes)
			}
		})
	}
}

func TestReadWithdrawal_WhileTheNewSetDropsNoFileReportsAPullRequestLeftOpenInOneRequest(t *testing.T) {
	for _, leftOpen := range []bool{false, true} {
		f, rec := landedWithProposal(t)
		if leftOpen {
			f.RequireCheck(requiredCheck)
			_, err := withdraw(f, keptFiles, rec)
			withdrawalWaits(t, err, requiredCheck)
		}
		mark := len(f.Requests())

		state, err := landing.ReadWithdrawal(context.Background(), client(f), subscription, landing.Landing{Repository: repo, Files: threeFiles, Prior: rec})

		if err != nil || state.Carried == leftOpen || state.Changes() != leftOpen || len(f.Requests())-mark != 1 {
			t.Errorf("with a pull request left open %v: ReadWithdrawal = %+v, %v after %d requests, want it carried only without one, after one request", leftOpen, state, err, len(f.Requests())-mark)
		}
	}
}

func TestWithdraw_EndsItsPullRequestUnmergedWhenTheFileChangesWhileItWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		change   func(f *landingtest.Fake)
		wantKept int
	}{
		"the app edits it":   {func(f *landingtest.Fake) { f.Edit("Dockerfile", "FROM scratch\n") }, 1},
		"the app deletes it": {func(f *landingtest.Fake) { f.Remove("Dockerfile") }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, rec := landedWithProposal(t)
			f.RequireCheck(requiredCheck)
			_, err := withdraw(f, keptFiles, rec)
			withdrawalWaits(t, err, requiredCheck)
			tc.change(f)
			main := f.Main()

			got, err := withdraw(f, keptFiles, rec)

			if err != nil || len(got.Kept) != tc.wantKept {
				t.Errorf("Withdraw = %+v, %v, want %d files kept and no error", got, err, tc.wantKept)
			}
			wantMain(t, f, main)
			wantBranches(t, f, standingProposal)
			if p := f.Pulls()[0]; p.Open || p.Merged {
				t.Errorf("pull request = %+v, want it closed unmerged", p)
			}
		})
	}
}

func TestWithdraw_AfterItsPullRequestWasClosedAndMainMovedOpensAnotherWithoutWritingItsDescriptionAgain(t *testing.T) {
	f, rec := landedWithProposal(t)
	f.RequireCheck(requiredCheck)
	_, err := withdraw(f, keptFiles, rec)
	withdrawalWaits(t, err, "withdrawal pull request #1")
	f.ClosePull(1)
	f.Edit("README.md", "# shop\n")
	mark := len(f.Writes())

	_, err = withdraw(f, keptFiles, rec)

	withdrawalWaits(t, err, "withdrawal pull request #2")
	for _, w := range f.Writes()[mark:] {
		if w.Method == http.MethodPatch && strings.Contains(w.Path, "/pulls/") {
			t.Errorf("Withdraw sent %s %s, want no write to the pull request it opened with its description", w.Method, w.Path)
		}
	}
}

func TestWithdraw_KeepsAnEditTheAppMakesWhileItRuns(t *testing.T) {
	for before, wait := range map[string]string{"/git/trees": "main of acme/weather changed", "/merge": "has not merged"} {
		f, rec := landedWithProposal(t)
		f.BeforeWrite(func(_, path string) error {
			if strings.HasSuffix(path, before) {
				f.Edit("Dockerfile", "FROM scratch\n")
			}
			return nil
		})

		_, err := withdraw(f, keptFiles, rec)

		withdrawalWaits(t, err, wait)
		if got := f.Main()["Dockerfile"]; got != "FROM scratch\n" {
			t.Errorf("main's Dockerfile after an edit just before %s = %q, want the app's edit", before, got)
		}
	}
}

func TestRemove_WhileAWithdrawalWaitsEndsItWithTheUnsubscribe(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		wantMain map[string]string
	}{
		{"an unsubscribe removes the dropped file with the rest", context.Background(), map[string]string{}},
		{"an app's delete leaves every file", contract.WithAppDeleting(context.Background()), threeFiles},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rec := landedWithProposal(t)
			f.RequireCheck(requiredCheck)
			_, err := withdraw(f, keptFiles, rec)
			withdrawalWaits(t, err, requiredCheck)
			f.ReportCheck(requiredCheck, "success")
			again := offer(t, f, keptFiles, rec)

			_, err = landing.Remove(tc.ctx, client(f), landing.Removal{Subscription: subscription, Records: []landing.Record{again}})

			if err != nil {
				t.Fatalf("Remove: %v", err)
			}
			wantMain(t, f, tc.wantMain)
			wantBranches(t, f)
			if f.Pulls()[0].Open {
				t.Errorf("the withdrawal pull request is open after the unsubscribe, want it closed")
			}
		})
	}
}

func TestWithdraw_WaitsWhileTheRepositoryCannotBeReadAndRefusesAReadOnlyContext(t *testing.T) {
	f, rec := landedWithProposal(t)
	mark := len(f.Writes())
	readOnly := contract.WithReadOnly(context.Background())

	_, refused := landing.Withdraw(readOnly, client(f), subscription, landing.Landing{Repository: repo, Files: keptFiles, Prior: rec})
	f.Answer(http.MethodGet, "/repos/"+repo+"/git/ref/heads/mitstack/"+subscription+"/withdrawal", http.StatusBadGateway)
	_, branchUnread := withdraw(f, threeFiles, rec)
	f.Answer(http.MethodGet, "/repos/"+repo, http.StatusInternalServerError)
	_, unread := withdraw(f, keptFiles, rec)

	if !errors.Is(refused, contract.ErrReadOnly) {
		t.Errorf("Withdraw for a read-only context = %v, want an error wrapping contract.ErrReadOnly", refused)
	}
	withdrawalWaits(t, branchUnread, repo, "cannot be read")
	withdrawalWaits(t, unread, repo, "cannot be read")
	if got := f.Writes()[mark:]; len(got) != 0 {
		t.Errorf("writes = %+v, want none", got)
	}
}
