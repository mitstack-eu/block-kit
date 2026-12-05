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

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/upstream"
)

const (
	project = "upstream-org/tracker"
	newest  = "c0ffee0000000000000000000000000000000003"
	middle  = "c0ffee0000000000000000000000000000000002"
	oldest  = "c0ffee0000000000000000000000000000000001"
	noRuns  = `{"total_count":0,"check_runs":[]}`
)

// errAny stands for any error a row expects without naming one.
var errAny = errors.New("any error")

// serve is a client on a project whose main lists newest, middle and oldest, answering a commit's check runs with status and runs[commit], runs[commit+"/2"] for the second page, or noRuns.
func serve(t *testing.T, status int, runs map[string]string) *ghapi.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		commit, isChecks := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"+project+"/commits/"), "/check-runs")
		switch {
		case r.URL.Path == "/repos/"+project+"/commits":
			fmt.Fprintf(w, `[{"sha":%q},{"sha":%q},{"sha":%q}]`, newest, middle, oldest)
		case isChecks:
			if page := r.URL.Query().Get("page"); page != "1" {
				commit += "/" + page
			}
			body, ok := runs[commit]
			if !ok {
				body = noRuns
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return ghapi.NewClient(srv.URL, "ghs_upstreamtest0001", nil)
}

// runsPage counts total runs and lists one per outcome: the conclusion of a completed run, or queued or in_progress for one still going.
func runsPage(total int, outcomes ...string) string {
	runs := make([]string, len(outcomes))
	for i, o := range outcomes {
		runs[i] = fmt.Sprintf(`{"status":"completed","conclusion":%q}`, o)
		if o == "queued" || o == "in_progress" {
			runs[i] = fmt.Sprintf(`{"status":%q,"conclusion":null}`, o)
		}
	}
	return fmt.Sprintf(`{"total_count":%d,"check_runs":[%s]}`, total, strings.Join(runs, ","))
}

func TestNewestPassing_NamesTheNewestCommitNewerThanTheFollowedOneWhoseEveryCheckPassed(t *testing.T) {
	golden, err := os.ReadFile("testdata/upstream-check-runs.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	pass, full := runsPage(1, "success"), runsPage(101, slices.Repeat([]string{"success"}, 100)...)
	for _, tc := range []struct {
		name   string
		since  string
		status int
		runs   map[string]string
		want   string
		is     error
	}{
		{"GitHub's answer as the golden records it, completed as success, neutral and skipped, passes", "", 200, map[string]string{newest: string(golden)}, newest, nil},
		{"a newest commit with no check run is passed over", "", 200, map[string]string{middle: pass}, middle, nil},
		{"a newest commit with a check still running is passed over", "", 200, map[string]string{newest: runsPage(2, "success", "in_progress"), middle: pass}, middle, nil},
		{"a newest commit with one failed check is passed over", "", 200, map[string]string{newest: runsPage(2, "success", "failure"), oldest: pass}, oldest, nil},
		{"no commit is named when none carries a check run", "", 200, nil, "", nil},
		{"a failed run on the second page fails the commit", "", 200, map[string]string{newest: full, newest + "/2": runsPage(101, "failure")}, "", nil},
		{"a passing run on the second page passes it", "", 200, map[string]string{newest: full, newest + "/2": runsPage(101, "success")}, newest, nil},
		{"no commit at or older than the followed one is named", middle, 200, map[string]string{newest: runsPage(1, "queued"), middle: pass, oldest: pass}, "", nil},
		{"a followed commit with a 64-character SHA-256 id is accepted", strings.Repeat("a", 64), 200, map[string]string{newest: pass}, newest, nil},
		{"a followed commit that is no full commit SHA is refused", "main", 200, map[string]string{newest: pass}, "", errAny},
		{"an answer listing fewer runs than it counts errs", "", 200, map[string]string{newest: runsPage(5, "success")}, "", errAny},
		{"a commit GitHub no longer finds wraps ErrRepoNotFound", "", 404, map[string]string{newest: `{"message":"Not Found"}`}, "", ghapi.ErrRepoNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := serve(t, tc.status, tc.runs)

			got, err := upstream.NewestPassing(context.Background(), c, upstream.Follow{Project: project, Branch: "main", Since: tc.since, Limit: 20})

			if got != tc.want || (err != nil) != (tc.is != nil) || tc.is != errAny && !errors.Is(err, tc.is) {
				t.Errorf("NewestPassing since %q = %q, %v; want %q, %v", tc.since, got, err, tc.want, tc.is)
			}
		})
	}
}
