// Propose makes the same GitHub requests, in the same order, through a proposal's life.
package landing_test

import (
	"net/url"
	"regexp"
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
)

var sha = regexp.MustCompile(`[0-9a-f]{40}`)

// calls runs one Propose and returns its requests as method and path, each commit id written as {sha}.
func calls(f *landingtest.Fake, content string) []string {
	before := len(f.Requests())
	_ = propose(f, content)
	var out []string
	for _, r := range f.Requests()[before:] {
		out = append(out, r.Method+" "+sha.ReplaceAllString(r.Path, "{sha}"))
	}
	return out
}

func TestPropose_MakesTheSameRequestsInTheSameOrderThroughAProposalsLife(t *testing.T) {
	const (
		r      = "/repos/" + repo
		branch = "mitstack/" + subscription + "/upstream"
	)
	var (
		readFile  = "GET " + r + "/contents/" + pointer + "?ref={sha}"
		openPulls = "GET " + r + "/pulls?head=" + url.QueryEscape("acme:"+branch) + "&state=open"
		standing  = []string{"GET " + r + "/git/ref/heads/main", readFile, "GET " + r + "/git/ref/heads/" + branch, "GET " + r + "/git/commits/{sha}"}
		checks    = []string{"GET " + r + "/branches/main", "GET " + r + "/rules/branches/main", "GET " + r + "/commits/{sha}/check-runs?per_page=100"}
		running   = slices.Concat(checks, []string{"GET " + r + "/commits/{sha}/status"})
		review    = []string{"GET " + r + "/branches/main/protection", "GET " + r + "/rules/branches/main"}
		upload    = []string{"GET " + r + "/git/trees/{sha}?recursive=1", "POST " + r + "/git/blobs"}
		rebuild   = slices.Concat([]string{"GET " + r + "/git/commits/{sha}"}, upload, []string{"POST " + r + "/git/trees", "POST " + r + "/git/commits", "GET " + r, "POST /graphql", openPulls})
		open      = []string{"GET " + r + "/git/ref/heads/main", "POST " + r + "/pulls"}
	)
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck("managed-ci")
	runs := func() { f.RunCheck("managed-ci", "in_progress") }

	for _, step := range []struct {
		name    string
		before  func()
		content string
		want    []string
	}{
		{"a first proposal opens its pull request and waits on the check", func() {}, "COMMIT=1\n",
			slices.Concat(standing, upload, []string{"POST " + r + "/git/trees", "POST " + r + "/git/commits", "POST " + r + "/git/refs", openPulls}, open, running)},
		{"a second call while the check runs only reads", runs, "COMMIT=1\n",
			slices.Concat(standing, []string{readFile, "GET " + r + "/commits/{sha}", openPulls}, running)},
		{"the check passed, so the call merges", func() { f.ReportCheck("managed-ci", "success") }, "COMMIT=1\n",
			slices.Concat(standing, []string{readFile, "GET " + r + "/commits/{sha}", openPulls}, checks, review, []string{"PUT " + r + "/pulls/1/merge"})},
		{"newer files after the merge read that main has no queue, then open a pull request with its description, which no call writes again", runs, "COMMIT=2\n",
			slices.Concat(standing, []string{"GET " + r + "/rules/branches/main"}, rebuild, open, running)},
		{"newer files while that pull request is open write its description again", runs, "COMMIT=3\n",
			slices.Concat(standing, []string{readFile}, rebuild, []string{"PATCH " + r + "/pulls/2"}, running)},
	} {
		step.before()
		if got := calls(f, step.content); !slices.Equal(got, step.want) {
			t.Errorf("%s: requests =\n%q\nwant\n%q", step.name, got, step.want)
		}
	}
}
