package upstream_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/capabilities/github/upstream"
	"github.com/mitstack-eu/block-kit/handler"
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

const oneCommit = "c0ffee0000000000000000000000000000000009"

// serveChecks is a client on a project whose main holds oneCommit alone, its check runs answered page by page by answer.
func serveChecks(t *testing.T, answer func(page string) (int, string)) *ghapi.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + project + "/commits":
			fmt.Fprintf(w, `[{"sha":%q}]`, oneCommit)
		case "/repos/" + project + "/commits/" + oneCommit + "/check-runs":
			status, body := answer(r.URL.Query().Get("page"))
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return ghapi.NewClient(srv.URL, token, nil)
}

// runsPage is a check-runs answer counting total runs and listing one completed run per conclusion.
func runsPage(total int, conclusions ...string) string {
	runs := make([]string, len(conclusions))
	for i, c := range conclusions {
		runs[i] = fmt.Sprintf(`{"status":"completed","conclusion":%q}`, c)
	}
	return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, total, strings.Join(runs, ","))
}

func newest(c *ghapi.Client) (string, error) {
	return upstream.NewestPassing(context.Background(), c, upstream.Follow{Project: project, Branch: "main", Limit: 20})
}

func TestNewestPassing_JudgesACommitByTheRunsOnEveryPageOfItsChecks(t *testing.T) {
	full := slices.Repeat([]string{"success"}, 100)
	for _, tc := range []struct {
		name string
		last string
		want string
	}{
		{"a failed run on the second page fails the commit", "failure", ""},
		{"a passing run on the second page passes it", "success", oneCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := serveChecks(t, func(page string) (int, string) {
				if page == "2" {
					return http.StatusOK, runsPage(101, tc.last)
				}
				return http.StatusOK, runsPage(101, full...)
			})

			got, err := newest(c)

			if err != nil || got != tc.want {
				t.Errorf("NewestPassing = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestNewestPassing_RefusesAnAnswerListingFewerRunsThanItCounts(t *testing.T) {
	c := serveChecks(t, func(string) (int, string) { return http.StatusOK, runsPage(5, "success", "success") })

	got, err := newest(c)

	if err == nil {
		t.Errorf("NewestPassing = %q, nil; want an error, since three of the five runs GitHub counts went unread", got)
	}
}

func TestNewestPassing_ReturnsTheCauseWhenAProjectsChecksCannotBeRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		is     error
	}{
		{"a commit GitHub no longer finds wraps ErrRepoNotFound", http.StatusNotFound, `{"message":"Not Found"}`, ghapi.ErrRepoNotFound},
		{"a server error names GitHub's answer", http.StatusBadGateway, `{"message":"bad gateway for ` + token + `"}`, nil},
		{"an answer that is no JSON object names the decode", http.StatusOK, `{"total_count":`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := serveChecks(t, func(string) (int, string) { return tc.status, tc.body })

			got, err := newest(c)

			switch {
			case err == nil:
				t.Fatalf("NewestPassing = %q, nil; want the read's error", got)
			case tc.is != nil && !errors.Is(err, tc.is):
				t.Errorf("error = %v; want it to wrap %v", err, tc.is)
			case strings.Contains(err.Error(), token):
				t.Errorf("error = %v; want the token scrubbed", err)
			}
		})
	}
}

func TestNewestPassing_AnswersWaitingUntilGitHubsResetWhenTheProjectsReadsAreRateLimited(t *testing.T) {
	f := landingtest.New(t, project)
	pushed(f, 1)
	reset := time.Now().Add(30 * time.Second).Truncate(time.Second)
	f.LimitRateUntil(reset)
	c := ghapi.NewClient(f.URL, token, nil)
	c.Holds = ghapi.NewHolds(time.Now)

	_, err := newest(c)

	var w *handler.Waiting
	if !errors.As(err, &w) || !w.LookAgainAt.Equal(reset) {
		t.Errorf("NewestPassing error = %v; want a handler.Waiting looking again at the reset %s", err, reset)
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
