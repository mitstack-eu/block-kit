package landingtest_test

// The fake answers the routes landing, ghapi and upstream read the way GitHub does, and lets a test change what it holds.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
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
	resp, err := f.Client().Get(f.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decoding GET %s: %v", path, err)
	}
	return resp.StatusCode
}
