package landing_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const pointer = ".mitstack/upstream.env"

func proposal(content string) landing.Proposal {
	return landing.Proposal{Subscription: subscription, Repository: repo, Name: "upstream", Title: "mitstack: follow the project's newest passing commit",
		Files: map[string]string{pointer: content}}
}

func propose(f *landingtest.Fake, content string) error {
	return landing.Propose(context.Background(), client(f), proposal(content))
}

func proposalWaits(t *testing.T, err error, words ...string) {
	t.Helper()
	var w *handler.Waiting
	if !errors.As(err, &w) {
		t.Fatalf("Propose = %v; want a handler.Waiting, so the step stays unsettled and is re-driven", err)
	}
	for _, word := range words {
		if !strings.Contains(w.Detail, word) {
			t.Errorf("Propose waits with %q; want it to name %q", w.Detail, word)
		}
	}
}

func TestPropose_OnAMainRequiringNoCheckMergesOnePullRequestCarryingTheFilesUnderTheSubscriptionTrailer(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})

	err := propose(f, "COMMIT=1\n")

	if err != nil {
		t.Fatalf("Propose on a main requiring no check = %v; want the files merged", err)
	}
	if got := f.Main()[pointer]; got != "COMMIT=1\n" {
		t.Errorf("main's %s = %q; want %q", pointer, got, "COMMIT=1\n")
	}
	if got := f.Main()["Dockerfile"]; got != "FROM scratch\n" {
		t.Errorf("main's Dockerfile = %q; want it kept as the app had it", got)
	}
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged {
		t.Errorf("pull requests = %+v; want one, merged", pulls)
	}
	trailer := "Mitstack-Subscription: " + subscription
	if paragraphs := strings.Split(f.Message("main"), "\n\n"); paragraphs[len(paragraphs)-1] != trailer {
		t.Errorf("main's squash message = %q; want its last paragraph to be %q", f.Message("main"), trailer)
	}
}

func TestPropose_WritesNothingWhileMainAlreadyCarriesTheFiles(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{pointer: "COMMIT=1\n"})
	writes := len(f.Writes())

	err := propose(f, "COMMIT=1\n")

	if err != nil {
		t.Fatalf("Propose of what main carries = %v; want nil", err)
	}
	if got := f.Writes()[writes:]; len(got) != 0 {
		t.Errorf("writes = %+v; want none, since main already carries the files", got)
	}
}

func TestPropose_HoldsThePullRequestUnmergedUntilItsRequiredCheckPasses(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck("managed-ci")

	proposalWaits(t, propose(f, "COMMIT=1\n"), "pull request #1", f.PullURL(1), `"managed-ci" has not reported`)
	f.ReportCheck("managed-ci", "failure")
	proposalWaits(t, propose(f, "COMMIT=1\n"), "pull request #1", `"managed-ci" failed`, f.RunURL("managed-ci"))
	if _, ok := f.Main()[pointer]; ok {
		t.Fatalf("main carries %s while its required check failed; want main untouched", pointer)
	}
	f.ReportCheck("managed-ci", "success")
	err := propose(f, "COMMIT=1\n")

	if err != nil {
		t.Fatalf("Propose once the check passed = %v; want it merged", err)
	}
	if got := f.Main()[pointer]; got != "COMMIT=1\n" {
		t.Errorf("main's %s = %q; want %q", pointer, got, "COMMIT=1\n")
	}
}

func TestPropose_ANewerFileSetMovesTheOpenPullRequestsBranchAndKeepsOnePullRequestOpen(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck("managed-ci")
	proposalWaits(t, propose(f, "COMMIT=1\n"))

	proposalWaits(t, propose(f, "COMMIT=2\n"), "pull request #1")
	f.ReportCheck("managed-ci", "success")
	err := propose(f, "COMMIT=2\n")

	if err != nil {
		t.Fatalf("Propose once the check passed = %v; want it merged", err)
	}
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged {
		t.Errorf("pull requests = %+v; want the one, merged, its branch moved onto the newer files", pulls)
	}
	if got := f.Main()[pointer]; got != "COMMIT=2\n" {
		t.Errorf("main's %s = %q; want the newer %q and never the older one", pointer, got, "COMMIT=2\n")
	}
}

func TestPropose_RefusesAContextMarkedReadOnlyBeforeAnyWrite(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	writes := len(f.Writes())

	err := landing.Propose(contract.WithReadOnly(context.Background()), client(f), proposal("COMMIT=1\n"))

	if !errors.Is(err, contract.ErrReadOnly) {
		t.Errorf("Propose for a read-only context = %v; want an error wrapping contract.ErrReadOnly", err)
	}
	if got := len(f.Writes()); got != writes {
		t.Errorf("the repository took %d writes; want %d", got, writes)
	}
}

func TestPropose_RefusesAMalformedProposalBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(p *landing.Proposal)
	}{
		{"a subscription that is no subscription id", func(p *landing.Proposal) { p.Subscription = "sub/../x" }},
		{"a repository that is no owner/name", func(p *landing.Proposal) { p.Repository = "../weather" }},
		{"a name that is no branch segment", func(p *landing.Proposal) { p.Name = "a/b" }},
		{"the name the removal uses", func(p *landing.Proposal) { p.Name = "remove" }},
		{"no file", func(p *landing.Proposal) { p.Files = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			p := proposal("COMMIT=1\n")
			tc.edit(&p)

			err := landing.Propose(context.Background(), client(f), p)

			if err == nil {
				t.Errorf("Propose(%+v) = nil; want it refused", p)
			}
			if got := f.Requests(); len(got) != 0 {
				t.Errorf("requests = %+v; want none before the proposal is refused", got)
			}
		})
	}
}

func TestPropose_ARateLimitedRepositoryWaitsUntilGitHubsReset(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	reset := time.Now().Add(30 * time.Second).Truncate(time.Second)
	f.LimitRateUntil(reset)
	c := client(f)
	c.Holds = ghapi.NewHolds(time.Now)

	err := landing.Propose(context.Background(), c, proposal("COMMIT=1\n"))

	var w *handler.Waiting
	if !errors.As(err, &w) || !w.LookAgainAt.Equal(reset) || !errors.Is(err, ghapi.ErrRateLimited) {
		t.Errorf("Propose = %v; want a handler.Waiting looking again at the reset %s and matching ghapi.ErrRateLimited", err, reset)
	}
}

func TestPropose_ARepositoryGoneOrHiddenIsAnErrorRatherThanAWait(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.DeleteRepository()

	err := propose(f, "COMMIT=1\n")

	var w *handler.Waiting
	if errors.As(err, &w) || !errors.Is(err, ghapi.ErrRepoNotFound) {
		t.Errorf("Propose = %v; want an error wrapping ghapi.ErrRepoNotFound, since no re-drive brings the repository back", err)
	}
}

func TestPropose_AnUnreadableRepositoryWaitsAndWritesNothing(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.Answer(http.MethodGet, "/repos/"+repo+"/git/ref/heads/main", http.StatusBadGateway)
	writes := len(f.Writes())

	proposalWaits(t, propose(f, "COMMIT=1\n"), repo)

	if got := len(f.Writes()); got != writes {
		t.Errorf("the repository took %d writes; want %d", got, writes)
	}
}
