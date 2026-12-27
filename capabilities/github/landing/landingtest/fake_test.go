package landingtest_test

// The fake answers the routes landing, ghapi and upstream read the way GitHub does, and lets a test change what it holds.

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
)

const repo = "acme/host"

func client(f *landingtest.Fake) *ghapi.Client {
	return ghapi.NewClient(f.URL, "ghs_test-token", f.Client())
}

func TestFake_ListsMainsTreeRecursivelyAndNamesItsHead(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"shop/compose.yaml": "{}\n", "README.md": "host\n"})
	c := client(f)

	head, err := c.HeadCommit(context.Background(), repo)
	if err != nil || head != f.Head() {
		t.Fatalf("HeadCommit = %q, %v; want the fake's head %q", head, err, f.Head())
	}
	tree, err := c.CommitTree(context.Background(), repo, head)
	if err != nil {
		t.Fatalf("CommitTree(%s) = %v", head, err)
	}
	paths, err := c.TreePaths(context.Background(), repo, tree)

	if want := []string{"README.md", "shop/compose.yaml"}; err != nil || !slices.Equal(paths, want) {
		t.Errorf("TreePaths = %q, %v; want %q", paths, err, want)
	}
}

func TestFake_AnswersWhenEachCommitWasCommitted(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"shop/compose.yaml": "{}\n"})

	at, err := client(f).CommittedAt(context.Background(), repo, f.Head())

	if want := f.CommittedAt(f.Head()); err != nil || at.IsZero() || !at.Equal(want) {
		t.Errorf("CommittedAt = %v, %v; want the fake's own time %v", at, err, want)
	}
}

func TestFake_RemoveTakesFilesOffMainInANewCommit(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"shop/compose.yaml": "{}\n", "blog/compose.yaml": "{}\n"})
	before := f.Head()

	f.Remove("shop/compose.yaml", "never/held.txt")

	if got, want := f.Main(), map[string]string{"blog/compose.yaml": "{}\n"}; !maps.Equal(got, want) {
		t.Errorf("Main after Remove = %v; want %v", got, want)
	}
	if f.Head() == before {
		t.Error("Remove left main's head where it was; want a new commit")
	}
}

func TestFake_BeforeWriteRefusesTheWriteItErrsOn(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	var asked []string
	f.BeforeWrite(func(method, path string) error {
		asked = append(asked, method+" "+path)
		if method == http.MethodPost && path == "/repos/"+repo+"/git/trees" {
			return errors.New("broken by the test")
		}
		return nil
	})
	content := "{}\n"

	_, err := client(f).CommitChanges(context.Background(), repo, f.Head(), "lands shop", map[string]*string{"shop/compose.yaml": &content})

	if err == nil || len(f.Main()) != 1 {
		t.Errorf("CommitChanges with its tree refused = %v, leaving %v; want an error and main unchanged", err, f.Main())
	}
	if want := []string{"POST /repos/" + repo + "/git/blobs", "POST /repos/" + repo + "/git/trees"}; !slices.Equal(asked, want) {
		t.Errorf("BeforeWrite was asked about %q; want %q, and never about a read", asked, want)
	}
}

func TestFake_BeforeWriteMayMoveMainSoTheCommitIsNotAFastForward(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	moved := false
	f.BeforeWrite(func(method, _ string) error {
		if method == http.MethodPatch && !moved {
			moved = true
			f.Seed(map[string]string{"blog/compose.yaml": "{}\n"})
		}
		return nil
	})
	content := "{}\n"

	_, err := client(f).CommitChanges(context.Background(), repo, f.Head(), "lands shop", map[string]*string{"shop/compose.yaml": &content})

	if !errors.Is(err, ghapi.ErrNotFastForward) {
		t.Errorf("CommitChanges with main moved under it = %v; want ErrNotFastForward", err)
	}
	if _, landed := f.Main()["blog/compose.yaml"]; !landed {
		t.Errorf("main = %v; want the change BeforeWrite landed", f.Main())
	}
}

func TestFake_RefusesTheSecondOfTwoCallersThatChangeOneBranch(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	read := f.Head()
	f.Seed(map[string]string{"shop/compose.yaml": "{}\n"})
	f.Branch("generated")
	post := func(path, body string) string {
		t.Helper()
		resp, err := f.Client().Post(f.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("reading the answer to POST %s: %v", path, err)
		}
		return string(raw)
	}
	open := `{"head":"generated","base":"main","title":"Generated"}`
	moveTo := func(after, before string) string {
		return post("/graphql", `{"query":"mutation($input: UpdateRefsInput!) { updateRefs(input: $input) { clientMutationId } }","variables":{"input":{"repositoryId":"R_landingtest",`+
			`"refUpdates":[{"name":"refs/heads/generated","beforeOid":"`+before+`","afterOid":"`+after+`","force":true}]}}}`)
	}
	move := func(before string) string { return moveTo(read, before) }

	post("/repos/"+repo+"/pulls", open)
	secondPull, stale, current, again := post("/repos/"+repo+"/pulls", open), move(read), move(f.Head()), move(f.Head())
	noCommit := strings.Repeat("0", 40)
	staleDelete, standing, deleted := moveTo(noCommit, f.Head()), len(f.Branches()), moveTo(noCommit, read)

	if !strings.Contains(secondPull, "already exists") || len(f.Pulls()) != 1 {
		t.Errorf("a second pull request from one branch answered %s with %d open; want GitHub's refusal and one", secondPull, len(f.Pulls()))
	}
	if !strings.Contains(stale, "Something went wrong while executing your query") || strings.Contains(current, `"errors"`) || !strings.Contains(again, `"errors"`) {
		t.Errorf("moving from where the branch does not stand, from where it does, and from there again answered\n%s%s%swant only the second to move it", stale, current, again)
	}
	if !strings.Contains(staleDelete, `"errors"`) || standing != 1 || strings.Contains(deleted, `"errors"`) || len(f.Branches()) != 0 || f.Pulls()[0].Open {
		t.Errorf("moving to no commit from where the branch does not stand and from where it does answered\n%s%swant only the second to delete it and close its pull request", staleDelete, deleted)
	}
}

func TestFake_TakesASecondCreateOfABranchOnlyOnceToldTo(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	older := f.Head()
	f.Seed(map[string]string{"README.md": "newer host\n"})
	f.Branch("generated")
	create := func(branch string) (int, string) {
		t.Helper()
		status := send(t, f, http.MethodPost, "/repos/"+repo+"/git/refs", `{"ref":"refs/heads/`+branch+`","sha":"`+older+`"}`)
		head, err := client(f).BranchHead(context.Background(), repo, branch)
		if err != nil {
			t.Fatalf("reading %s after creating it again: %v", branch, err)
		}
		return status, head
	}

	refused, stood := create("generated")
	f.AcceptSecondRefs()
	taken, moved := create("generated")
	onMain, _ := create("main")

	if refused != http.StatusUnprocessableEntity || stood != f.Head() {
		t.Errorf("a second create answered %d and left the branch at %s; want 422 and it still at %s", refused, stood, f.Head())
	}
	if taken != http.StatusCreated || moved != older {
		t.Errorf("a second create the fake was told to take answered %d and left the branch at %s; want 201 and it at %s", taken, moved, older)
	}
	if onMain != http.StatusUnprocessableEntity || f.Head() == older {
		t.Errorf("a second create of main answered %d and left it at %s; want 422 and main where it was", onMain, f.Head())
	}
}

func TestFake_TellsAMissingBranchFromAMissingRepositoryInThe404OfADelete(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	f.Branch("generated")
	remove := func() string {
		t.Helper()
		status, message := sendFor(t, f, http.MethodDelete, "/repos/"+repo+"/git/refs/heads/generated", "")
		return fmt.Sprintf("%d %s", status, message)
	}

	standing, gone := remove(), remove()
	f.DeleteRepository()
	unseen := remove()

	if got, want := []string{standing, gone, unseen}, []string{"204 ", "404 Reference does not exist", "404 Not Found"}; !slices.Equal(got, want) {
		t.Errorf("deleting a branch that stands, one that is gone and one of a missing repository answered %q; want %q", got, want)
	}
}

func TestFake_AnswersAPushThatLosesMainByWhetherMainMovedBeforeOrDuringIt(t *testing.T) {
	for _, tc := range []struct {
		name, want     string
		during, checks bool
	}{
		{"main moved before the push", "422 Update is not a fast forward", false, false},
		{"another push wins at the same moment", "422 Reference cannot be updated", true, false},
		{"main is protected and moves at the same moment", "422 Protected branch update failed for refs/heads/main.", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"README.md": "host\n"})
			stale := f.Head()
			moveMain := func() { f.Edit("README.md", "moved\n") }
			if tc.during {
				f.BeforeWrite(func(string, string) error { f.BeforeWrite(nil); moveMain(); return nil })
			} else {
				moveMain()
			}
			if tc.checks {
				f.RequireCheck("build")
			}

			status, message := sendFor(t, f, http.MethodPatch, "/repos/"+repo+"/git/refs/heads/main", `{"sha":"`+stale+`"}`)

			if got := fmt.Sprintf("%d %s", status, message); got != tc.want {
				t.Errorf("the push answered %q; want %q", got, tc.want)
			}
		})
	}
}

func TestFake_RefusesACloseThatAnotherRequestOvertakesAndShowsThePullRequestClosed(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	f.Branch("generated")
	pull := "/repos/" + repo + "/pulls/1"
	if status := send(t, f, http.MethodPost, "/repos/"+repo+"/pulls", `{"title":"t","head":"generated","base":"main"}`); status != http.StatusCreated {
		t.Fatalf("opening the pull request answered %d; want 201", status)
	}
	f.BeforeWrite(func(string, string) error { f.BeforeWrite(nil); f.ClosePull(1); return nil })
	req, err := http.NewRequest(http.MethodPatch, f.URL+pull, strings.NewReader(`{"state":"closed"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	var read struct{ State string }

	overtaken := `{"documentation_url":"https://docs.github.com/rest/pulls/pulls#update-a-pull-request","errors":[{"code":"custom","message":"This issue was closed by another request. Reload it and try again.","resource":"PullRequest"}],"message":"Validation Failed","status":"422"}`
	if got := strings.TrimSpace(string(answer)); resp.StatusCode != http.StatusUnprocessableEntity || got != overtaken {
		t.Errorf("the overtaken close answered %d %s; want 422 %s", resp.StatusCode, got, overtaken)
	}
	if status := getJSON(t, f, pull, &read); status != http.StatusOK || read.State != "closed" {
		t.Errorf("reading the pull request answered %d with state %q; want 200 and closed", status, read.State)
	}
	if again := send(t, f, http.MethodPatch, pull, `{"state":"closed"}`); again != http.StatusOK {
		t.Errorf("closing it once more answered %d; want 200, since no other request is closing it", again)
	}
}

func TestFake_MergesAllABranchChangedSinceItLeftMainAndRefusesAPathMainChangedOtherwise(t *testing.T) {
	type change = map[string]*string
	to := func(s string) *string { return &s }
	twoCommits := []change{{"first.txt": to("branch\n")}, {"second.txt": to("branch\n")}}
	for _, tc := range []struct {
		name   string
		branch []change
		main   func(f *landingtest.Fake)
		// want is main once merged, or nil for a refused merge that leaves main as it was.
		want map[string]string
	}{
		{"two commits, main unmoved", twoCommits, func(*landingtest.Fake) {},
			map[string]string{"first.txt": "branch\n", "second.txt": "branch\n", "third.txt": "base\n"}},
		{"two commits, main changed another path", twoCommits, func(f *landingtest.Fake) { f.Edit("third.txt", "main\n") },
			map[string]string{"first.txt": "branch\n", "second.txt": "branch\n", "third.txt": "main\n"}},
		{"main changed a path of the first commit", twoCommits, func(f *landingtest.Fake) { f.Edit("first.txt", "main\n") }, nil},
		{"main changed a path of the last commit", twoCommits, func(f *landingtest.Fake) { f.Edit("second.txt", "main\n") }, nil},
		{"main removed a path the branch changed", twoCommits, func(f *landingtest.Fake) { f.Remove("second.txt") }, nil},
		{"both added one path differently", []change{{"new.txt": to("branch\n")}}, func(f *landingtest.Fake) { f.Edit("new.txt", "main\n") }, nil},
		{"both added one path, one of them empty", []change{{"new.txt": to("branch\n")}}, func(f *landingtest.Fake) { f.Edit("new.txt", "") }, nil},
		{"main changed a path the branch removes", []change{{"first.txt": nil}}, func(f *landingtest.Fake) { f.Edit("first.txt", "main\n") }, nil},
		{"both made one change", []change{{"first.txt": to("same\n")}, {"second.txt": nil}}, func(f *landingtest.Fake) {
			f.Edit("first.txt", "same\n")
			f.Remove("second.txt")
		}, map[string]string{"first.txt": "same\n", "third.txt": "base\n"}},
		{"the last commit takes the first one back, and main changed that path", []change{twoCommits[0], {"first.txt": to("base\n")}},
			func(f *landingtest.Fake) { f.Edit("first.txt", "main\n") }, map[string]string{"first.txt": "main\n", "second.txt": "base\n", "third.txt": "base\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"first.txt": "base\n", "second.txt": "base\n", "third.txt": "base\n"})
			head := f.Head()
			for i, changes := range tc.branch {
				built, err := client(f).BuildCommit(context.Background(), repo, head, fmt.Sprintf("branch commit %d", i+1), changes)
				if err != nil {
					t.Fatalf("setup: BuildCommit = %v", err)
				}
				head = built.SHA
			}
			if err := ghapi.MoveBranch(context.Background(), client(f), repo, ghapi.BranchMove{Branch: "work", To: head}); err != nil {
				t.Fatalf("setup: MoveBranch = %v", err)
			}
			tc.main(f)
			want, status := tc.want, http.StatusOK
			if want == nil {
				want, status = f.Main(), http.StatusMethodNotAllowed
			}

			send(t, f, http.MethodPost, "/repos/"+repo+"/pulls", `{"title":"work","head":"work","base":"main"}`)
			got := send(t, f, http.MethodPut, "/repos/"+repo+"/pulls/1/merge", `{"merge_method":"squash"}`)

			if got != status || f.Pulls()[0].Merged != (status == http.StatusOK) || !maps.Equal(f.Main(), want) {
				t.Errorf("the merge answered %d with pull request %+v and main %q; want %d and main %q", got, f.Pulls()[0], f.Main(), status, want)
			}
			again := send(t, f, http.MethodPut, "/repos/"+repo+"/pulls/1/merge", `{}`)
			if missing := send(t, f, http.MethodPut, "/repos/"+repo+"/pulls/2/merge", `{}`); again != http.StatusMethodNotAllowed || missing != http.StatusNotFound {
				t.Errorf("a second merge answered %d and one of no pull request %d; want 405 and 404", again, missing)
			}
		})
	}
}

func send(t *testing.T, f *landingtest.Fake, method, path, body string) int {
	t.Helper()
	status, _ := sendFor(t, f, method, path, body)
	return status
}

func sendFor(t *testing.T, f *landingtest.Fake, method, path, body string) (status int, message string) {
	t.Helper()
	req, err := http.NewRequest(method, f.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	resp, err := f.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var answer struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&answer)
	return resp.StatusCode, answer.Message
}

func TestFake_AnswersAPullRequestWithItsPageUnderTheHostItServesPagesOn(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	f.Branch("mitstack/sub_1/remove")
	f.ServePagesUnder("https://code.acme.example")

	resp, err := f.Client().Post(f.URL+"/repos/"+repo+"/pulls", "application/json", strings.NewReader(`{"title":"remove","head":"mitstack/sub_1/remove","base":"main"}`))
	if err != nil {
		t.Fatalf("POST /pulls: %v", err)
	}
	defer resp.Body.Close()
	var opened struct {
		HTMLURL string `json:"html_url"`
	}
	err = json.NewDecoder(resp.Body).Decode(&opened)

	if want := "https://code.acme.example/" + repo + "/pull/1"; err != nil || opened.HTMLURL != want || f.PullURL(1) != want {
		t.Errorf("the opened pull request's html_url = %q, %v, and PullURL(1) = %q; want both %q", opened.HTMLURL, err, f.PullURL(1), want)
	}
}

func TestFake_AnswersTheRepositorysNameVisibilityAndDefaultBranchAsItChanges(t *testing.T) {
	f := landingtest.New(t, repo)
	read := func() ghapi.Repository {
		t.Helper()
		got, err := client(f).ReadRepository(context.Background(), repo)
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		return got
	}

	public := read()
	f.MakePrivate()
	private := read()
	f.RenameTo("acme/renamed")
	renamed := read()

	if want := (ghapi.Repository{FullName: repo, DefaultBranch: "main"}); public != want {
		t.Errorf("the repository = %+v; want %+v", public, want)
	}
	if !private.Private {
		t.Errorf("the repository after MakePrivate = %+v; want it private", private)
	}
	if renamed.FullName != "acme/renamed" {
		t.Errorf("the repository after RenameTo = %+v; want it to answer its new name, as GitHub's redirect does", renamed)
	}
}

func TestFake_ListsMainsCommitsNewestFirst(t *testing.T) {
	f := landingtest.New(t, repo)
	var pushed []string
	for _, v := range []string{"1", "2", "3"} {
		f.Seed(map[string]string{"VERSION": v})
		pushed = append([]string{f.Head()}, pushed...)
	}

	got, err := client(f).RecentCommits(context.Background(), repo, "main", 2)

	if err != nil || !slices.Equal(got, pushed[:2]) {
		t.Errorf("RecentCommits(2) = %q, %v; want the two newest, %q", got, err, pushed[:2])
	}
}

func TestFake_ListsAPathsCommitsWithTheirMessagesOnlyWhereACommitChangedThePath(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	content, seeded := "1", f.Head()
	added, err := client(f).CommitChanges(context.Background(), repo, seeded, "add VERSION", map[string]*string{"VERSION": &content})
	if err != nil {
		t.Fatalf("CommitChanges: %v", err)
	}
	f.Edit("README.md", "changed\n")
	f.Remove("VERSION")
	removed := f.Head()
	f.Edit("README.md", "changed again\n")

	var got []struct {
		SHA     string `json:"sha"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	getJSON(t, f, "/repos/"+repo+"/commits?path=VERSION&sha="+f.Head(), &got)

	if len(got) != 2 || got[0].SHA != removed || got[1].SHA != added || got[1].Commit.Message != "add VERSION" {
		t.Fatalf("the commits that changed VERSION = %+v; want %s, which removed it, then %s, which added it with its message", got, removed, added)
	}
	if len(got[1].Parents) != 1 || got[1].Parents[0].SHA != seeded {
		t.Errorf("the commit that added VERSION lists the parents %+v; want %s alone", got[1].Parents, seeded)
	}
}

func TestFake_AnswersACommitsCheckRunsWithTheFieldsTheUpstreamGoldenRecords(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"VERSION": "1"})
	f.ReportCheckOn(f.Head(), "test", "success")
	f.RunCheckOn(f.Head(), "lint", "in_progress")
	golden := goldenRunFields(t)

	var answer map[string]any
	status := getJSON(t, f, "/repos/"+repo+"/commits/"+f.Head()+"/check-runs?per_page=100", &answer)

	runs, _ := answer["check_runs"].([]any)
	if status != http.StatusOK || len(runs) != 2 {
		t.Fatalf("the check-run answer = %d %v; want 200 with the two runs reported on the commit", status, answer)
	}
	for _, r := range runs {
		run, _ := r.(map[string]any)
		for _, field := range golden {
			if _, ok := run[field]; !ok {
				t.Errorf("the fake's run %v carries no %q; want every field the golden's runs carry that a reader decodes", run, field)
			}
		}
	}
}

func TestFake_ReportsACommitsCheckOnThatCommitAlone(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"VERSION": "1"})
	older := f.Head()
	f.Seed(map[string]string{"VERSION": "2"})
	f.ReportCheckOn(f.Head(), "test", "success")

	var answer struct {
		TotalCount int `json:"total_count"`
	}
	getJSON(t, f, "/repos/"+repo+"/commits/"+older+"/check-runs", &answer)

	if answer.TotalCount != 0 {
		t.Errorf("the older commit's check runs = %d; want none, since the check was reported on the newer commit alone", answer.TotalCount)
	}
}

func TestFake_AnswersEveryCallWithGitHubsRateLimitUntilItsReset(t *testing.T) {
	f := landingtest.New(t, repo)
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	f.LimitRateUntil(reset)

	resp, err := f.Client().Get(f.URL + "/repos/" + repo)
	if err != nil {
		t.Fatalf("GET the repository: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("X-RateLimit-Remaining") != "0" || resp.Header.Get("X-RateLimit-Reset") != strconv.FormatInt(reset.Unix(), 10) {
		t.Errorf("the answer = %d remaining %q reset %q; want 403, 0 and %d", resp.StatusCode, resp.Header.Get("X-RateLimit-Remaining"), resp.Header.Get("X-RateLimit-Reset"), reset.Unix())
	}
}

// The ids are git's own for each content, and the tree id is a fixed value, so a change to how the fake keeps them cannot change one.
func TestFake_AnswersTheSameIDsHoweverOftenAFileIsReadOrChangedBack(t *testing.T) {
	const host, empty, edited = "c70dc2dfaf07d9ed71d94a4895c3bdd145331a7a", "0967ef424bce6791893e9a57bb952f80fd536e93", "00519b2d65c4bc4698c4f394c86810deaad1acce"
	const firstTree = "1b360ec83ca6b6937be59ee162c5f0d0920c76b9"
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n", "shop/compose.yaml": "{}\n", "blog/compose.yaml": "{}\n"})
	first := map[string]string{"README.md": host, "shop/compose.yaml": empty, "blog/compose.yaml": empty}

	for _, step := range []struct {
		name, content string
		want          map[string]string
	}{
		{"the first read", "{}\n", first},
		{"a second read of the same files", "{}\n", first},
		{"a read after one of two equal files changed", `{"image":"b"}` + "\n", map[string]string{"README.md": host, "shop/compose.yaml": edited, "blog/compose.yaml": empty}},
		{"a read after that file changed back", "{}\n", first},
	} {
		f.Edit("shop/compose.yaml", step.content)

		tree, listed, contents := readIDs(t, f)

		if !maps.Equal(listed, step.want) || !maps.Equal(contents, step.want) {
			t.Errorf("%s: the tree lists %v and the contents answer %v; want %v", step.name, listed, contents, step.want)
		}
		if same := maps.Equal(step.want, first); same != (tree == firstTree) {
			t.Errorf("%s: the tree is %s; want %s only for the first files", step.name, tree, firstTree)
		}
	}
}

// Hashing a file copies it, so reads that allocate less than one copy of it between them hash nothing again.
func TestFake_ReadingAnUnchangedCommitAndTreeHashesNoFileAgain(t *testing.T) {
	const reads = 10
	large := strings.Repeat("a report line\n", 1<<19)
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"report.json": large})
	readCommitTree(t, f)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range reads {
		readCommitTree(t, f)
	}
	runtime.ReadMemStats(&after)

	if got := after.TotalAlloc - before.TotalAlloc; got >= uint64(len(large)) {
		t.Errorf("%d reads of an unchanged commit and its tree allocated %d bytes; want less than the %d bytes of its one file", reads, got, len(large))
	}
}

func TestFake_AnswersEachContentsOwnIDWhileMainChanges(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"VERSION": "0"})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 25 {
				var file struct{ SHA, Content string }
				if _, err := readJSON(f, "/repos/"+repo+"/contents/VERSION?ref="+f.Head(), &file); err != nil {
					t.Error(err)
					return
				}
				content, err := base64.StdEncoding.DecodeString(file.Content)
				if want := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(content), content))); err != nil || file.SHA != want {
					t.Errorf("VERSION holding %q, %v, answers the id %s; want %s", content, err, file.SHA, want)
				}
			}
		})
	}

	for n := range 100 {
		f.Edit("VERSION", strconv.Itoa(n))
	}
	readers.Wait()
}

// readCommitTree reads no file's contents, so the allocation bound on an unchanged read covers the commit and its tree alone.
func readCommitTree(t *testing.T, f *landingtest.Fake) (string, map[string]string) {
	t.Helper()
	var commit struct{ Tree struct{ SHA string } }
	getJSON(t, f, "/repos/"+repo+"/git/commits/"+f.Head(), &commit)
	var listing struct{ Tree []struct{ Path, SHA string } }
	getJSON(t, f, "/repos/"+repo+"/git/trees/"+commit.Tree.SHA+"?recursive=1", &listing)
	listed := map[string]string{}
	for _, entry := range listing.Tree {
		listed[entry.Path] = entry.SHA
	}
	return commit.Tree.SHA, listed
}

func readIDs(t *testing.T, f *landingtest.Fake) (tree string, listed, contents map[string]string) {
	t.Helper()
	tree, listed = readCommitTree(t, f)
	contents = map[string]string{}
	for path := range listed {
		var file struct{ SHA string }
		getJSON(t, f, "/repos/"+repo+"/contents/"+path+"?ref="+f.Head(), &file)
		contents[path] = file.SHA
	}
	return tree, listed, contents
}

// goldenRunFields are the fields a reader decodes that every run of the upstream golden carries.
func goldenRunFields(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../upstream/testdata/upstream-check-runs.golden.json")
	if err != nil {
		t.Fatalf("reading the upstream golden: %v", err)
	}
	var answer struct {
		Runs []map[string]any `json:"check_runs"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Runs) == 0 {
		t.Fatalf("the upstream golden holds no run: %v", err)
	}
	var fields []string
	for _, field := range []string{"name", "status", "conclusion", "html_url"} {
		if _, ok := answer.Runs[0][field]; ok {
			fields = append(fields, field)
		}
	}
	return fields
}

func getJSON(t *testing.T, f *landingtest.Fake, path string, out any) int {
	t.Helper()
	status, err := readJSON(f, path, out)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

// readJSON is getJSON for a goroutine of a test, where Go allows no t.Fatal.
func readJSON(f *landingtest.Fake, path string, out any) (int, error) {
	resp, err := f.Client().Get(f.URL + path)
	if err != nil {
		return 0, fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return 0, fmt.Errorf("decoding GET %s: %w", path, err)
	}
	return resp.StatusCode, nil
}
