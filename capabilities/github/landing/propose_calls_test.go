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
	)
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.RequireCheck("managed-ci")

	for _, step := range []struct {
		name   string
		before func()
		want   []string
	}{
		{"a first proposal opens its pull request and waits on the check", func() {},
			slices.Concat(standing, []string{"POST " + r + "/git/trees", "POST " + r + "/git/commits", "POST " + r + "/git/refs", openPulls, "POST " + r + "/pulls"},
				checks, []string{"GET " + r + "/commits/{sha}/status"})},
		{"a second call while the check runs only reads", func() { f.RunCheck("managed-ci", "in_progress") },
			slices.Concat(standing, []string{readFile, openPulls}, checks, []string{"GET " + r + "/commits/{sha}/status"})},
		{"the check passed, so the call merges", func() { f.ReportCheck("managed-ci", "success") },
			slices.Concat(standing, []string{readFile, openPulls}, checks, []string{"PUT " + r + "/pulls/1/merge"})},
	} {
		step.before()
		if got := calls(f, "COMMIT=1\n"); !slices.Equal(got, step.want) {
			t.Errorf("%s: requests =\n%q\nwant\n%q", step.name, got, step.want)
		}
	}
}
