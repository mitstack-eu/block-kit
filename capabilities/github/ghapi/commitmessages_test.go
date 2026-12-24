package ghapi_test

// CommitMessages lists a branch's commit messages a page at a time, and only as far as its caller reads.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/handler"
)

func messages(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("commit %d", i))
	}
	return out
}

// messagePage is GitHub's listing of commits from through to, counted from the newest.
func messagePage(from, to int) string {
	var commits []string
	for _, message := range messages(from, to) {
		commits = append(commits, fmt.Sprintf(`{"commit":{"message":%q}}`, message))
	}
	return "[" + strings.Join(commits, ",") + "]"
}

func commitsPage(n int, branchQuery string) string {
	return get(fmt.Sprintf("%s/commits?page=%d&per_page=100%s", widget, n, branchQuery))
}

func trunkPage(n int) string { return commitsPage(n, "&sha=trunk") }

// firstMessages reads at most n messages, and returns those it read beside the error that ended the listing.
func firstMessages(branch string, n int) func(*ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) {
		var out []string
		for message, err := range c.CommitMessages(context.Background(), "acme/widget", branch) {
			if err != nil {
				return out, err
			}
			if out = append(out, message); len(out) == n {
				break
			}
		}
		return out, nil
	}
}

func TestCommitMessages_ListsNewestFirstAndReadsAPageOnlyWhenTheCallerGetsThere(t *testing.T) {
	first, second, onDefault := trunkPage(1), trunkPage(2), commitsPage(1, "")
	twoPages := map[string][]reply{first: {{0, messagePage(1, 100)}}, second: {{0, messagePage(101, 120)}}}
	for _, c := range []struct {
		name, branch string
		stopAt       int
		routes       map[string][]reply
		want         []string
		requests     []string
	}{
		{"a full page leads to the next, and a short one ends the listing", "trunk", 1000, twoPages, messages(1, 120), []string{first, second}},
		{"a caller that stops on the first page reads no second one", "trunk", 100, twoPages, messages(1, 100), []string{first}},
		{"no branch lists the default one", "", 1000, map[string][]reply{onDefault: {{0, messagePage(1, 1)}}}, messages(1, 1), []string{onDefault}},
		{"a repository with no commit lists none", "trunk", 1000, map[string][]reply{first: {{http.StatusConflict, `{"message":"Git Repository is empty."}`}}}, nil, []string{first}},
	} {
		runAPICases(t, []apiCase{{name: c.name, routes: c.routes, call: firstMessages(c.branch, c.stopAt), want: c.want, requests: c.requests}})
	}
}

func TestCommitMessages_AFailureEndsTheListingWithItsError(t *testing.T) {
	first, second := trunkPage(1), trunkPage(2)
	runAPICases(t, []apiCase{
		{
			name:   "a missing repository or branch wraps ErrRepoNotFound",
			routes: map[string][]reply{first: {notFound}},
			call:   firstMessages("trunk", 1000), want: []string(nil), err: ghapi.ErrRepoNotFound, requests: []string{first},
		},
		{
			name:   "a later page that fails keeps the messages before it",
			routes: map[string][]reply{first: {{0, messagePage(1, 100)}}, second: {{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}},
			call:   firstMessages("trunk", 1000), want: messages(1, 100), err: errAny, errHas: "502", retryable: true, requests: []string{first, second},
		},
		{
			name: "a branch climbing out of the route is refused before any request",
			call: firstMessages("../../", 1000), want: []string(nil), err: errAny,
		},
	})
}

func TestCommitMessages_ARateLimitEndsTheListingWaitingUntilTheResetAndIsNeverCalledUnreachable(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	route := trunkPage(1)
	f := &fakeGitHub{
		routes:  map[string][]reply{route: {{http.StatusTooManyRequests, `{"message":"API rate limit exceeded"}`}}},
		headers: map[string]http.Header{route: {"Retry-After": {"30"}}},
	}
	c := heldClient(t, f, token, func() time.Time { return now })

	_, first := firstMessages("trunk", 1000)(c)
	_, second := firstMessages("trunk", 1000)(c)

	for i, err := range []error{first, second} {
		var w *handler.Waiting
		if !errors.As(err, &w) || !w.LookAgainAt.Equal(now.Add(30*time.Second)) || strings.Contains(err.Error(), "unreachable") {
			t.Errorf("listing %d = %v; want a wait until the reset, 30 seconds on, that names the rate limit", i+1, err)
		}
	}
	if got := f.keys(); !slices.Equal(got, []string{route}) {
		t.Errorf("requests sent = %q; want the refused one alone, since the hold answers the second listing", got)
	}
}
