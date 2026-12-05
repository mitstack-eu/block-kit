package upstream_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/capabilities/github/upstream"
)

const (
	project = "upstream-org/tracker"
	token   = "ghs_upstreamtest0001"
	golden  = "testdata/upstream-check-runs.golden.json"
)

// pushed seeds n commits onto the project's main, oldest first, and returns their SHAs in that order.
func pushed(f *landingtest.Fake, n int) []string {
	shas := make([]string, n)
	for i := range shas {
		f.Seed(map[string]string{"VERSION": fmt.Sprint(i)})
		shas[i] = f.Head()
	}
	return shas
}

func follow(t *testing.T, f *landingtest.Fake, since string) (string, int) {
	t.Helper()
	before := len(f.Requests())
	got, err := upstream.NewestPassing(context.Background(), ghapi.NewClient(f.URL, token, nil), upstream.Follow{Project: project, Branch: "main", Since: since, Limit: 20})
	if err != nil {
		t.Fatalf("NewestPassing: %v", err)
	}
	return got, len(f.Requests()) - before
}

func TestNewestPassing_NamesTheNewestCommitEveryOneOfWhoseChecksCompletedAsSuccessNeutralOrSkipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report func(f *landingtest.Fake, shas []string)
		want   int
	}{
		{"the newest commit passing is chosen", func(f *landingtest.Fake, s []string) {
			f.ReportCheckOn(s[2], "test", "success")
			f.ReportCheckOn(s[1], "test", "success")
		}, 2},
		{"a newest commit with no check run is passed over", func(f *landingtest.Fake, s []string) {
			f.ReportCheckOn(s[1], "test", "success")
		}, 1},
		{"a newest commit with a check still running is passed over", func(f *landingtest.Fake, s []string) {
			f.ReportCheckOn(s[2], "lint", "success")
			f.RunCheckOn(s[2], "test", "in_progress")
			f.ReportCheckOn(s[1], "test", "success")
		}, 1},
		{"a newest commit with one failed check is passed over", func(f *landingtest.Fake, s []string) {
			f.ReportCheckOn(s[2], "lint", "success")
			f.ReportCheckOn(s[2], "test", "failure")
			f.ReportCheckOn(s[0], "test", "success")
		}, 0},
		{"neutral and skipped checks pass", func(f *landingtest.Fake, s []string) {
			f.ReportCheckOn(s[2], "lint", "neutral")
			f.ReportCheckOn(s[2], "docs", "skipped")
		}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, project)
			shas := pushed(f, 3)
			tc.report(f, shas)

			got, _ := follow(t, f, "")

			if got != shas[tc.want] {
				t.Errorf("NewestPassing = %q; want commit %d of 3, %q", got, tc.want+1, shas[tc.want])
			}
		})
	}
}

func TestNewestPassing_NeverNamesACommitAtOrOlderThanTheOneFollowedAndReadsNoChecksOfIt(t *testing.T) {
	f := landingtest.New(t, project)
	shas := pushed(f, 3)
	f.ReportCheckOn(shas[0], "test", "success")
	f.ReportCheckOn(shas[1], "test", "success")
	f.RunCheckOn(shas[2], "test", "queued")

	got, calls := follow(t, f, shas[1])

	if got != "" {
		t.Errorf("NewestPassing since commit 2 = %q; want \"\", since no newer commit passed", got)
	}
	if calls != 2 {
		t.Errorf("calls = %d; want 2, the commit list and the checks of the one newer commit", calls)
	}
}

func TestNewestPassing_NamesNoCommitOfAProjectWhoseCommitsCarryNoCheckRun(t *testing.T) {
	f := landingtest.New(t, project)
	pushed(f, 2)

	got, _ := follow(t, f, "")

	if got != "" {
		t.Errorf("NewestPassing = %q; want \"\", since a commit with no check run proves nothing", got)
	}
}

func TestNewestPassing_ReadsGitHubsCheckRunAnswerAsTheGoldenRecordsIt(t *testing.T) {
	answer, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading %s: %v", golden, err)
	}
	sha := "c0ffee0000000000000000000000000000000003"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/"+project+"/commits":
			fmt.Fprintf(w, `[{"sha":%q}]`, sha)
		case strings.HasPrefix(r.URL.Path, "/repos/"+project+"/commits/"+sha+"/"):
			_, _ = w.Write(answer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	got, err := upstream.NewestPassing(context.Background(), ghapi.NewClient(srv.URL, token, nil), upstream.Follow{Project: project, Branch: "main", Limit: 20})

	if err != nil || got != sha {
		t.Errorf("NewestPassing over the golden answer = %q, %v; want %q, whose runs completed as success, neutral and skipped", got, err, sha)
	}
}

func TestNewestPassing_RefusesAMalformedFollowBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		follow upstream.Follow
	}{
		{"a project that is no owner/name", upstream.Follow{Project: "../tracker", Branch: "main", Limit: 20}},
		{"a since that is no full commit SHA", upstream.Follow{Project: project, Branch: "main", Since: "main", Limit: 20}},
		{"no commit to examine", upstream.Follow{Project: project, Branch: "main", Limit: 0}},
		{"more commits than one page holds", upstream.Follow{Project: project, Branch: "main", Limit: 101}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, project)

			_, err := upstream.NewestPassing(context.Background(), ghapi.NewClient(f.URL, token, nil), tc.follow)

			if err == nil {
				t.Errorf("NewestPassing(%+v) = nil error; want it refused", tc.follow)
			}
			if got := f.Requests(); len(got) != 0 {
				t.Errorf("requests = %+v; want none", got)
			}
		})
	}
}
