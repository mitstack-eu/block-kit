package ghapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

func TestReadRepository_AnswersTheNameVisibilityAndDefaultBranchGitHubGives(t *testing.T) {
	runAPICases(t, []apiCase{
		{
			name:     "a public repository",
			routes:   map[string][]reply{get(widget): {{0, `{"full_name":"acme/widget","private":false,"default_branch":"trunk"}`}}},
			call:     func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "acme/widget") },
			want:     ghapi.Repository{FullName: "acme/widget", DefaultBranch: "trunk"},
			requests: []string{get(widget)},
		},
		{
			name:     "a private repository",
			routes:   map[string][]reply{get(widget): {{0, `{"full_name":"acme/widget","private":true,"default_branch":"main"}`}}},
			call:     func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "acme/widget") },
			want:     ghapi.Repository{FullName: "acme/widget", Private: true, DefaultBranch: "main"},
			requests: []string{get(widget)},
		},
		{
			name:     "a renamed repository answers its new name",
			routes:   map[string][]reply{get(widget): {{0, `{"full_name":"acme/gadget","private":false,"default_branch":"main"}`}}},
			call:     func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "acme/widget") },
			want:     ghapi.Repository{FullName: "acme/gadget", DefaultBranch: "main"},
			requests: []string{get(widget)},
		},
		{
			name:     "a deleted repository or one the token cannot see wraps ErrRepoNotFound",
			routes:   map[string][]reply{get(widget): {notFound}},
			call:     func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "acme/widget") },
			want:     ghapi.Repository{},
			err:      ghapi.ErrRepoNotFound,
			requests: []string{get(widget)},
		},
		{name: "a refusal after a renamed repository's redirect keeps GitHub's message", headers: map[string]http.Header{get(widget): {"Location": {"/repositories/1"}}},
			routes: map[string][]reply{get(widget): {{status: http.StatusMovedPermanently}}, get("/repositories/1"): {{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`}}},
			call:   func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "acme/widget") }, want: ghapi.Repository{},
			err: errAny, errHas: "returned 403: Resource not accessible by integration", refused: true, requests: []string{get(widget), get("/repositories/1")}},
		{
			name:     "a name that is no owner/name is refused before any request",
			call:     func(c *ghapi.Client) (any, error) { return c.ReadRepository(context.Background(), "../widget") },
			want:     ghapi.Repository{},
			err:      errAny,
			requests: nil,
		},
	})
}

func TestRecentCommits_ListsTheNewestCommitsOnABranchNewestFirst(t *testing.T) {
	list := widget + "/commits?per_page=3&sha=trunk"
	recent := func(branch string, n int) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.RecentCommits(context.Background(), "acme/widget", branch, n)
		}
	}
	runAPICases(t, []apiCase{
		{
			name:     "the newest commits",
			routes:   map[string][]reply{get(list): {{0, fmt.Sprintf(`[{"sha":"%s"},{"sha":"%s"},{"sha":"%s"}]`, mainSHA(3), mainSHA(2), mainSHA(1))}}},
			call:     recent("trunk", 3),
			want:     []string{mainSHA(3), mainSHA(2), mainSHA(1)},
			requests: []string{get(list)},
		},
		{
			name:     "a commit GitHub answers with no full SHA is refused",
			routes:   map[string][]reply{get(list): {{0, `[{"sha":"abc"}]`}}},
			call:     recent("trunk", 3),
			want:     []string(nil),
			err:      errAny,
			requests: []string{get(list)},
		},
		{
			name:     "an empty listing is refused, since a branch always holds a commit",
			routes:   map[string][]reply{get(list): {{0, `[]`}}},
			call:     recent("trunk", 3),
			want:     []string(nil),
			err:      errAny,
			requests: []string{get(list)},
		},
		{
			name:     "a deleted repository wraps ErrRepoNotFound",
			routes:   map[string][]reply{get(list): {notFound}},
			call:     recent("trunk", 3),
			want:     []string(nil),
			err:      ghapi.ErrRepoNotFound,
			requests: []string{get(list)},
		},
		{
			name:     "more commits than one page holds is refused before any request",
			call:     recent("trunk", 101),
			want:     []string(nil),
			err:      errAny,
			requests: nil,
		},
		{
			name:     "a branch climbing out of the route is refused before any request",
			call:     recent(strings.Repeat("../", 2), 3),
			want:     []string(nil),
			err:      errAny,
			requests: nil,
		},
	})
}
