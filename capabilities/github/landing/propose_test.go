package landing_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
)

const (
	pointer    = "upstream.env"
	oldPointer = ".mitstack/upstream.env"
)

func proposal(content string) landing.Proposal {
	return landing.Proposal{Subscription: subscription, Repository: repo, Name: "upstream", Title: "mitstack: follow the project's newest passing commit",
		Files: map[string]string{pointer: content}}
}

// moving is a proposal that writes the pointer at the root and removes the pointer's old path.
func moving(content string) landing.Proposal {
	p := proposal(content)
	p.Removes = []string{oldPointer}
	return p
}

func propose(f *landingtest.Fake, content string) error {
	return landing.Propose(context.Background(), client(f), proposal(content))
}

func proposeMove(f *landingtest.Fake, content string) error {
	return landing.Propose(context.Background(), client(f), moving(content))
}

// branchHead returns the commit branch points at and that commit's one parent, read through GitHub's routes as the fake serves them.
func branchHead(t *testing.T, f *landingtest.Fake, branch string) (commit, parent string) {
	t.Helper()
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	getJSON(t, f, "/repos/"+repo+"/git/ref/heads/"+branch, &ref)
	var c struct {
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	getJSON(t, f, "/repos/"+repo+"/git/commits/"+ref.Object.SHA, &c)
	if len(c.Parents) != 1 {
		t.Fatalf("branch %s's commit %s has %d parents; want one", branch, ref.Object.SHA, len(c.Parents))
	}
	return ref.Object.SHA, c.Parents[0].SHA
}

func getJSON(t *testing.T, f *landingtest.Fake, path string, into any) {
	t.Helper()
	resp, err := f.Client().Get(f.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d; want 200", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		t.Fatalf("decoding GET %s: %v", path, err)
	}
}

func filesAt(t *testing.T, f *landingtest.Fake, commit string, paths ...string) map[string]string {
	t.Helper()
	held := map[string]string{}
	for _, path := range paths {
		content, found, err := client(f).ReadFileAt(context.Background(), repo, commit, path)
		if err != nil {
			t.Fatalf("reading %s at %s: %v", path, commit, err)
		}
		if found {
			held[path] = string(content)
		}
	}
	return held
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
	if main, want := f.Main(), map[string]string{pointer: "COMMIT=1\n", "Dockerfile": "FROM scratch\n"}; !maps.Equal(main, want) {
		t.Errorf("main holds %q; want %q, the Dockerfile kept as the app had it", main, want)
	}
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged {
		t.Errorf("pull requests = %+v; want one, merged", pulls)
	}
	trailer := "Mitstack-Subscription: " + subscription
	if paragraphs := strings.Split(f.Message("main"), "\n\n"); paragraphs[len(paragraphs)-1] != trailer {
		t.Errorf("main's squash message = %q; want its last paragraph to be %q", f.Message("main"), trailer)
	}
}

func TestPropose_WritesNothingWhileMainCarriesTheFilesAndHoldsNoPathToRemove(t *testing.T) {
	for name, call := range map[string]func(*landingtest.Fake, string) error{"naming no path to remove": propose, "naming a path main does not hold": proposeMove} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{pointer: "COMMIT=1\n"})
			writes := len(f.Writes())

			err := call(f, "COMMIT=1\n")

			if got := f.Writes()[writes:]; err != nil || len(got) != 0 {
				t.Errorf("Propose of what main carries = %v, writing %+v; want nil and no write", err, got)
			}
		})
	}
}

func TestPropose_OfRemovalsAloneTakesTheFilesOffMainInOnePullRequestThatSaysSo(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{oldPointer: "COMMIT=1\n", "Dockerfile": "FROM scratch\n"})
	removal := moving("")
	removal.Files = nil

	err := landing.Propose(context.Background(), client(f), removal)

	if main, want := f.Main(), map[string]string{"Dockerfile": "FROM scratch\n"}; err != nil || !maps.Equal(main, want) {
		t.Fatalf("Propose of a removal alone = %v, leaving main with %q; want %q", err, main, want)
	}
	if want := "This pull request removes these files, which a mitstack subscription no longer keeps, from main:\n\n- `" + oldPointer + "`\n"; f.Pulls()[0].Body != want {
		t.Errorf("the pull request says %q; want %q", f.Pulls()[0].Body, want)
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

func TestProposeAndReadProposal_RefuseAMalformedProposalBeforeAnyRequest(t *testing.T) {
	calls := []struct {
		name string
		call func(ctx context.Context, c *ghapi.Client, p landing.Proposal) error
	}{
		{"Propose", landing.Propose},
		{"ReadProposal", func(ctx context.Context, c *ghapi.Client, p landing.Proposal) error {
			_, err := landing.ReadProposal(ctx, c, p)
			return err
		}},
	}
	for _, tc := range []struct {
		name string
		edit func(p *landing.Proposal)
	}{
		{"a subscription that is no subscription id", func(p *landing.Proposal) { p.Subscription = "sub/../x" }},
		{"a repository that is no owner/name", func(p *landing.Proposal) { p.Repository = "../weather" }},
		{"a name that is no branch segment", func(p *landing.Proposal) { p.Name = "a/b" }},
		{"the name the removal uses", func(p *landing.Proposal) { p.Name = "remove" }},
		{"the name the withdrawal uses", func(p *landing.Proposal) { p.Name = "withdrawal" }},
		{"no file to write and none to remove", func(p *landing.Proposal) { p.Files = nil }},
		{"a path both written and removed", func(p *landing.Proposal) { p.Removes = []string{pointer} }},
		{"an empty path to remove", func(p *landing.Proposal) { p.Removes = []string{""} }},
	} {
		for _, call := range calls {
			t.Run(call.name+" of "+tc.name, func(t *testing.T) {
				f := landingtest.New(t, repo)
				p := proposal("COMMIT=1\n")
				tc.edit(&p)

				err := call.call(context.Background(), client(f), p)

				if err == nil {
					t.Errorf("%s(%+v) = nil; want it refused", call.name, p)
				}
				if got := f.Requests(); len(got) != 0 {
					t.Errorf("requests = %+v; want none before the proposal is refused", got)
				}
			})
		}
	}
}

// opened proposes content on a main requiring the check managed-ci, leaving its pull request #1 open and waiting.
func opened(t *testing.T, f *landingtest.Fake, content string) {
	t.Helper()
	f.RequireCheck("managed-ci")
	proposalWaits(t, propose(f, content), "pull request #1")
}

func TestReadProposal_SaysWhatAProposeWouldDoAndProposeThenDoesIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(t *testing.T, f *landingtest.Fake)
		// carried and changes are what the read reports, and changes is also whether the Propose after it writes.
		carried, changes bool
		// waitsOn returns the words the read's wait names, and is nil when the proposal does not wait.
		waitsOn func(f *landingtest.Fake) []string
	}{
		{"an open proposal on main's head whose required check has not reported waits and changes nothing",
			func(t *testing.T, f *landingtest.Fake) { opened(t, f, "COMMIT=1\n") },
			false, false, func(*landingtest.Fake) []string { return []string{"pull request #1", `"managed-ci" has not reported`} }},
		{"an open proposal on main's head whose required check runs waits and changes nothing",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.RunCheck("managed-ci", "in_progress")
			},
			false, false, func(f *landingtest.Fake) []string {
				return []string{"pull request #1", `"managed-ci" is running`, f.RunURL("managed-ci")}
			}},
		{"an open proposal on main's head whose required check failed waits on it, before a missing review, and changes nothing",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "failure")
				f.RequireReviews(1)
			},
			false, false, func(f *landingtest.Fake) []string {
				return []string{"pull request #1", `"managed-ci" failed`, f.RunURL("managed-ci")}
			}},
		{"an open proposal built on an older main head changes, since Propose rebuilds it on the head",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "failure")
				f.Seed(map[string]string{"Dockerfile": "FROM alpine\n"})
			},
			false, true, nil},
		{"an open proposal of older files changes, since Propose moves it onto the newer ones",
			func(t *testing.T, f *landingtest.Fake) { opened(t, f, "COMMIT=0\n") },
			false, true, nil},
		{"an open proposal whose required check passed changes, since Propose merges it",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "success")
			},
			false, true, nil},
		{"an open proposal waits while the repository's owner, who administers it, requests changes",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "success")
				f.RequireReviewsByRuleset(1)
				f.Review(1, "acme", "CHANGES_REQUESTED")
			},
			false, false, func(*landingtest.Fake) []string { return []string{"a reviewer requested changes"} }},
		{"an open proposal waits while another App requests changes, whose permission GitHub answers as none",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "success")
				f.RequireReviews(1)
				f.Review(1, "ana", "APPROVED")
				f.Review(1, "reviewer[bot]", "CHANGES_REQUESTED")
			},
			false, false, func(*landingtest.Fake) []string { return []string{"a reviewer requested changes"} }},
		{"an approved proposal changes while only someone from outside the repository requests changes, since GitHub merges it",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ReportCheck("managed-ci", "success")
				f.RequireReviews(1)
				f.Review(1, "ana", "APPROVED")
				f.ReviewFromOutside(1, "eve", "CHANGES_REQUESTED")
			},
			false, true, nil},
		{"a proposal whose pull request was closed changes, since Propose opens another",
			func(t *testing.T, f *landingtest.Fake) {
				opened(t, f, "COMMIT=1\n")
				f.ClosePull(1)
			},
			false, true, nil},
		{"no open proposal changes, since Propose opens one",
			func(t *testing.T, f *landingtest.Fake) { f.RequireCheck("managed-ci") },
			false, true, nil},
		{"main carrying the files is carried and changes nothing",
			func(t *testing.T, f *landingtest.Fake) { f.Seed(map[string]string{pointer: "COMMIT=1\n"}) },
			true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
			tc.arrange(t, f)

			before := len(f.Writes())
			state, err := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))
			read := len(f.Writes())
			_ = landing.Propose(context.Background(), client(f), proposal("COMMIT=1\n"))
			wrote := len(f.Writes()) > read

			if err != nil {
				t.Fatalf("ReadProposal = %v; want what a Propose would do", err)
			}
			if read != before {
				t.Errorf("ReadProposal made %d writes; want none", read-before)
			}
			if state.Carried != tc.carried || state.Changes() != tc.changes {
				t.Errorf("ReadProposal = carried %v, changes %v (waits on %q); want carried %v, changes %v", state.Carried, state.Changes(), state.WaitsOn, tc.carried, tc.changes)
			}
			if wrote != tc.changes {
				t.Errorf("the Propose after the read wrote %v; want %v, as the read said", wrote, tc.changes)
			}
			if failed := strings.Contains(state.WaitsOn, " failed"); state.CheckFailed != failed {
				t.Errorf("ReadProposal = %+v; want CheckFailed %v, as its wait says", state, failed)
			}
			if tc.waitsOn == nil && state.WaitsOn != "" {
				t.Errorf("ReadProposal waits on %q; want no wait, since a Propose would not only wait", state.WaitsOn)
			}
			if tc.waitsOn != nil {
				for _, word := range tc.waitsOn(f) {
					if !strings.Contains(state.WaitsOn, word) {
						t.Errorf("ReadProposal waits on %q; want it to name %q", state.WaitsOn, word)
					}
				}
			}
		})
	}
}

func TestRequiredChecks_NamesEachCheckTheProtectionAndTheRulesetsRequireOnce(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	none, noneErr := landing.RequiredChecks(context.Background(), client(f), repo, "main")
	f.RequireCheck("unit")
	f.RequireCheckByRuleset("lint")
	f.RequireCheckByRuleset("unit")

	got, err := landing.RequiredChecks(context.Background(), client(f), repo, "main")
	f.Answer(http.MethodGet, "/repos/"+repo+"/rules/branches/main", http.StatusForbidden)
	_, refused := landing.RequiredChecks(context.Background(), client(f), repo, "main")

	if noneErr != nil || len(none) != 0 {
		t.Errorf("RequiredChecks of a main that requires none = %q, %v; want none", none, noneErr)
	}
	if want := []string{"lint", "unit"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("RequiredChecks = %q, %v; want %q", got, err, want)
	}
	if refused == nil || !strings.Contains(refused.Error(), "/rules/branches/main") {
		t.Errorf("RequiredChecks with the rulesets refused = %v; want an error naming that read, since a check may be missing from the list", refused)
	}
}

func TestProposeAndReadProposal_NewerFilesOnAMainThatRequiresAReviewWaitOnItAndMergeOnceItIsGiven(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{pointer: "COMMIT=1\n"})
	f.RequireReviews(1)
	opened(t, f, "COMMIT=2\n")
	f.ReportCheck("managed-ci", "success")

	held, err := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=2\n"))
	proposeErr := propose(f, "COMMIT=2\n")
	f.Review(1, "ana", "APPROVED")
	approved, approvedErr := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=2\n"))
	mergeErr := propose(f, "COMMIT=2\n")

	if err != nil || held.Changes() || held.WaitsOn == "" {
		t.Errorf("ReadProposal while the review is missing = %+v, %v; want it waiting on the review and changing nothing", held, err)
	}
	proposalWaits(t, proposeErr, held.WaitsOn, "The wait ends once an approving review is given")
	if approvedErr != nil || !approved.Changes() {
		t.Errorf("ReadProposal once the review is given = %+v, %v; want a change, since Propose merges", approved, approvedErr)
	}
	if mergeErr != nil || f.Main()[pointer] != "COMMIT=2\n" {
		t.Errorf("Propose once the review is given = %v and main's %s = %q; want the newer files merged", mergeErr, pointer, f.Main()[pointer])
	}
}

func TestProposeAndReadProposal_AReviewThatCannotBeReadIsNamedRatherThanTakenAsGiven(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		status     int
	}{
		{"the protection is refused", "/repos/" + repo + "/branches/main/protection", http.StatusForbidden},
		{"the protection is hidden", "/repos/" + repo + "/branches/main/protection", http.StatusNotFound},
		{"the protection fails", "/repos/" + repo + "/branches/main/protection", http.StatusBadGateway},
		{"the reviews are refused", "/repos/" + repo + "/pulls/1/reviews", http.StatusForbidden},
		{"the permission of a reviewer who requested changes is refused", "/repos/" + repo + "/collaborators/bo/permission", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
			f.RequireReviews(1)
			f.Review(1, "bo", "CHANGES_REQUESTED")
			f.Answer(http.MethodGet, tc.path, tc.status)

			proposeErr := propose(f, "COMMIT=1\n")
			_, readErr := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))

			for _, err := range []error{proposeErr, readErr} {
				proposalWaits(t, err, "pull request #1", tc.path, fmt.Sprint(tc.status))
			}
		})
	}
}

func TestPropose_AMainHeldByARulesetAloneTakesTheFilesWithItsProtectionRefused(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.Answer(http.MethodGet, "/repos/"+repo+"/branches/main/protection", http.StatusForbidden)
	f.RequireCheckByRuleset("unit")
	proposalWaits(t, propose(f, "COMMIT=1\n"), "pull request #1")
	f.ReportCheck("unit", "success")

	err := propose(f, "COMMIT=1\n")

	if err != nil || f.Main()[pointer] != "COMMIT=1\n" {
		t.Errorf("Propose = %v and main's %s = %q; want the files merged, since no ruleset requires a review", err, pointer, f.Main()[pointer])
	}
}

func TestProposeAndReadProposal_DeleteAPathToRemoveOnlyWhereMainHoldsItAndLeaveTheOtherFiles(t *testing.T) {
	for _, tc := range []struct {
		name             string
		main             map[string]string
		carried, changes bool
	}{
		{"the files on main and the old path still there changes, since Propose deletes that path alone",
			map[string]string{"Dockerfile": "FROM scratch\n", pointer: "COMMIT=1\n", oldPointer: "COMMIT=0\n"}, false, true},
		{"the files on main and the old path gone is carried",
			map[string]string{"Dockerfile": "FROM scratch\n", pointer: "COMMIT=1\n"}, true, false},
		{"neither on main changes, since Propose writes only the files",
			map[string]string{"Dockerfile": "FROM scratch\n"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(tc.main)

			state, err := landing.ReadProposal(context.Background(), client(f), moving("COMMIT=1\n"))
			read := len(f.Writes())
			proposed := proposeMove(f, "COMMIT=1\n")
			wrote := len(f.Writes()) > read

			if got, want := f.Main(), map[string]string{"Dockerfile": "FROM scratch\n", pointer: "COMMIT=1\n"}; proposed != nil || !maps.Equal(got, want) {
				t.Errorf("Propose = %v, leaving main with %v; want nil and %v", proposed, got, want)
			}
			if err != nil || state.Carried != tc.carried || state.Changes() != tc.changes {
				t.Errorf("ReadProposal = carried %v, changes %v, %v; want carried %v, changes %v", state.Carried, state.Changes(), err, tc.carried, tc.changes)
			}
			if pulls := f.Pulls(); read != 0 || wrote != tc.changes || wrote && (len(pulls) != 1 || !pulls[0].Merged) {
				t.Errorf("ReadProposal made %d writes and Propose wrote %v with pull requests %+v; want none from the read and Propose writing %v through one, merged", read, wrote, pulls, tc.changes)
			}
		})
	}
}

func TestReadProposal_ARepositoryWithNoMainBranchYetWaitsOnItsFirstPushAsProposeDoes(t *testing.T) {
	f := landingtest.New(t, repo)

	state, err := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))

	if err != nil || state.Changes() || !strings.Contains(state.WaitsOn, "has no main branch yet") {
		t.Errorf("ReadProposal = %+v, %v; want it waiting on main's first push and changing nothing", state, err)
	}
	proposalWaits(t, propose(f, "COMMIT=1\n"), "has no main branch yet")
}

func TestProposeAndReadProposal_AnUnreadableRepositoryIsAWaitRatherThanAStateAndTakesNoWrite(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.Answer(http.MethodGet, "/repos/"+repo+"/git/ref/heads/main", http.StatusBadGateway)
	writes := len(f.Writes())

	_, readErr := landing.ReadProposal(context.Background(), client(f), proposal("COMMIT=1\n"))
	proposeErr := propose(f, "COMMIT=1\n")

	proposalWaits(t, readErr, repo)
	proposalWaits(t, proposeErr, repo)
	if got := len(f.Writes()); got != writes {
		t.Errorf("the repository took %d writes; want %d", got, writes)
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

func TestPropose_MainHoldingAPathToRemoveGetsOneCommitThatWritesTheFilesAndDeletesThatPath(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n", oldPointer: "COMMIT=1\n"})
	head := f.Head()
	f.RequireCheck("managed-ci")

	proposalWaits(t, proposeMove(f, "COMMIT=1\n"), "pull request #1")
	commit, parent := branchHead(t, f, landing.BranchPrefix(subscription)+"upstream")
	f.ReportCheck("managed-ci", "success")
	err := proposeMove(f, "COMMIT=1\n")

	if parent != head {
		t.Errorf("the proposal's commit %s sits on %s; want one commit on main's head %s", commit, parent, head)
	}
	if got, want := filesAt(t, f, commit, pointer, oldPointer), map[string]string{pointer: "COMMIT=1\n"}; !maps.Equal(got, want) {
		t.Errorf("the proposal's commit holds %v; want %v, the file written and %s deleted in that one commit", got, want, oldPointer)
	}
	if err != nil {
		t.Fatalf("Propose once the check passed = %v; want it merged", err)
	}
	if got, want := f.Main(), map[string]string{"Dockerfile": "FROM scratch\n", pointer: "COMMIT=1\n"}; !maps.Equal(got, want) {
		t.Errorf("main = %v; want %v", got, want)
	}
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged || !strings.Contains(pulls[0].Body, oldPointer) {
		t.Errorf("pull requests = %+v; want one, merged, its body naming %s as removed", pulls, oldPointer)
	}
}

func TestProposeAndReadProposal_KeepTheOpenPullRequestsCommitOnlyWhileItChangesTheProposalsPathsAndNoOther(t *testing.T) {
	writing := func(paths ...string) landing.Proposal {
		p := moving("COMMIT=1\n")
		for _, path := range paths {
			p.Files[path] = "1\n"
		}
		return p
	}
	listed := make([]string, 3000) // GitHub lists no more files of a commit and says nothing of the others.
	for i := range listed {
		listed[i] = fmt.Sprintf("many/%d", i)
	}
	for name, tc := range map[string]struct {
		earlier, wanted landing.Proposal
		kept            bool
	}{
		"exactly the proposal's paths, one of them removed": {writing(), writing(), true},
		"a file the proposal does not name":                 {writing("left.env"), writing(), false},
		"a removal the proposal does not name":              {writing(), proposal("COMMIT=1\n"), false},
		"more files than GitHub lists":                      {writing(append(listed, "unlisted.env")...), writing(listed...), false},
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{oldPointer: "COMMIT=0\n"})
			f.RequireCheck("build")
			proposalWaits(t, landing.Propose(context.Background(), client(f), tc.earlier), "pull request #1")
			earlier, _ := branchHead(t, f, landing.BranchPrefix(subscription)+"upstream")

			state, err := landing.ReadProposal(context.Background(), client(f), tc.wanted)
			proposalWaits(t, landing.Propose(context.Background(), client(f), tc.wanted), "pull request #1")

			commit, _ := branchHead(t, f, landing.BranchPrefix(subscription)+"upstream")
			if err != nil || state.Changes() == tc.kept || (commit == earlier) != tc.kept {
				t.Errorf("ReadProposal = %+v, %v, and Propose kept the commit %v; want both to keep it %v", state, err, commit == earlier, tc.kept)
			}
			f.ReportCheck("build", "success")
			err = landing.Propose(context.Background(), client(f), tc.wanted)
			want := maps.Clone(tc.wanted.Files)
			if len(tc.wanted.Removes) == 0 {
				want[oldPointer] = "COMMIT=0\n"
			}
			if got := f.Main(); err != nil || !maps.Equal(got, want) {
				t.Errorf("Propose once the check passed = %v, leaving %d files on main; want it merged and exactly the proposal's %d", err, len(got), len(want))
			}
		})
	}
}

func TestPropose_AFailedRequiredCheckHoldsTheMoveAndMainKeepsThePathToRemove(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n", oldPointer: "COMMIT=1\n"})
	f.RequireCheck("managed-ci")
	f.ReportCheck("managed-ci", "failure")

	err := proposeMove(f, "COMMIT=1\n")

	proposalWaits(t, err, "pull request #1", `"managed-ci" failed`, f.RunURL("managed-ci"))
	if got, want := f.Main(), map[string]string{"Dockerfile": "FROM scratch\n", oldPointer: "COMMIT=1\n"}; !maps.Equal(got, want) {
		t.Errorf("main = %v; want %v, untouched while the check fails", got, want)
	}
}

func TestPropose_AfterAnotherMergeMovedMainToTheOlderFilesTheOpenProposalIsRebuiltOnMainAndMergesTheNewerFiles(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n", oldPointer: "COMMIT=0\n"})
	f.RequireCheck("managed-ci")
	proposalWaits(t, proposeMove(f, "COMMIT=1\n"), "pull request #1")
	proposalWaits(t, proposeMove(f, "COMMIT=2\n"), "pull request #1")
	f.Seed(map[string]string{"Dockerfile": "FROM alpine\n", pointer: "COMMIT=1\n"})
	f.Remove(oldPointer)

	proposalWaits(t, proposeMove(f, "COMMIT=2\n"), "pull request #1")
	commit, parent := branchHead(t, f, landing.BranchPrefix(subscription)+"upstream")
	f.ReportCheck("managed-ci", "success")
	err := proposeMove(f, "COMMIT=2\n")

	if err != nil {
		t.Fatalf("Propose once the check passed = %v; want the newer file merged", err)
	}
	if got := filesAt(t, f, parent, pointer)[pointer]; got != "COMMIT=1\n" {
		t.Errorf("the newer proposal's commit %s sits on a main whose %s = %q; want it rebuilt on the moved main holding %q", commit, pointer, got, "COMMIT=1\n")
	}
	if got, want := f.Main(), map[string]string{"Dockerfile": "FROM alpine\n", pointer: "COMMIT=2\n"}; !maps.Equal(got, want) {
		t.Errorf("main = %v; want %v", got, want)
	}
	if pulls := f.Pulls(); len(pulls) != 1 || !pulls[0].Merged {
		t.Errorf("pull requests = %+v; want the one, rebuilt on the moved main and merged", pulls)
	}
}
