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

// keptFiles is threeFiles without its Dockerfile, the path each withdrawal below drops.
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

func TestWithdraw_AsksGitHubNothingWhileTheNewSetDropsNoFile(t *testing.T) {
	f, rec := landedWithProposal(t)
	mark := len(f.Requests())

	if _, err := withdraw(f, threeFiles, rec); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}

	if got := f.Requests()[mark:]; len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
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

func TestWithdraw_KeepsAnEditTheAppMakesWhileItBuildsItsCommit(t *testing.T) {
	f, rec := landedWithProposal(t)
	f.BeforeWrite(func(_, path string) error {
		if strings.HasSuffix(path, "/git/trees") {
			f.Edit("Dockerfile", "FROM scratch\n")
		}
		return nil
	})

	_, err := withdraw(f, keptFiles, rec)

	withdrawalWaits(t, err, "has not merged")
	if got := f.Main()["Dockerfile"]; got != "FROM scratch\n" {
		t.Errorf("main's Dockerfile = %q, want the app's edit", got)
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
	f.Answer(http.MethodGet, "/repos/"+repo, http.StatusInternalServerError)
	_, unread := withdraw(f, keptFiles, rec)

	if !errors.Is(refused, contract.ErrReadOnly) {
		t.Errorf("Withdraw for a read-only context = %v, want an error wrapping contract.ErrReadOnly", refused)
	}
	withdrawalWaits(t, unread, repo, "cannot be read")
	if got := f.Writes()[mark:]; len(got) != 0 {
		t.Errorf("writes = %+v, want none", got)
	}
}
