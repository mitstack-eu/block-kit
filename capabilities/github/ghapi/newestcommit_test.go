package ghapi_test

// NewestCommitMessage finds the newest commit that opens with a subject, on main or on the default branch once main is gone, and says when it stopped before the history ended.

import (
	"context"
	"net/http"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

func history(branchQuery string, commits int) (pages map[string][]reply, requestsToReadAll []string) {
	pages = map[string][]reply{}
	for page := 1; page == 1 || (page-1)*100 <= commits; page++ {
		route := commitsPage(page, branchQuery)
		pages[route] = []reply{{0, messagePage((page-1)*100+1, min(page*100, commits))}}
		requestsToReadAll = append(requestsToReadAll, route)
	}
	return pages, requestsToReadAll
}

func newestMessage(subject string) func(*ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) {
		return c.NewestCommitMessage(context.Background(), "acme/widget", subject)
	}
}

func TestNewestCommitMessage_FindsTheNewestOfTheSubjectAndAnswersNoneOnlyAtTheHistorysEnd(t *testing.T) {
	long, onMain := history("&sha=main", 1200)
	renamed, onDefault := history("", 120)
	runAPICases(t, []apiCase{
		{name: "the newest of several, and none that only quotes the subject", routes: map[string][]reply{onMain[0]: {{0, `[{"commit":{"message":"by hand\n\nseed: first files"}},{"commit":{"message":"seed: second files\n\nBy: one"}},{"commit":{"message":"seed: first files"}}]`}}}, call: newestMessage("seed: "), want: "seed: second files\n\nBy: one", requests: onMain[:1]},
		{name: "a commit on the first page reads no second one", routes: long, call: newestMessage("commit 100"), want: "commit 100", requests: onMain[:1]},
		{name: "the default branch once a person renamed main", routes: renamed, call: newestMessage("commit 120"), want: "commit 120", requests: append([]string{onMain[0]}, onDefault...)},
		{name: "a main that ends without one is not looked for elsewhere", routes: map[string][]reply{onMain[0]: {{0, messagePage(1, 2)}}}, call: newestMessage("seed: "), want: "", requests: onMain[:1]},
		{name: "the last commit the search reads", routes: long, call: newestMessage("commit 1000"), want: "commit 1000", requests: onMain[:10]},
		{name: "a commit further back is out of reach, not missing", routes: long, call: newestMessage("commit 1001"), want: "", err: ghapi.ErrCommitOutOfReach, errHas: "1000", requests: onMain[:10]},
	})
}

func TestNewestCommitMessage_AFailedReadOrAnEmptySubjectIsAnError(t *testing.T) {
	onMain := commitsPage(1, "&sha=main")
	runAPICases(t, []apiCase{
		{name: "a repository that is gone", call: newestMessage("seed: "), want: "", err: ghapi.ErrRepoNotFound, requests: []string{onMain, commitsPage(1, "")}},
		{name: "a main that cannot be read is not looked for elsewhere", routes: map[string][]reply{onMain: {{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}}, call: newestMessage("seed: "), want: "", err: errAny, errHas: "502", retryable: true, requests: []string{onMain}},
		{name: "an empty subject, which any person's commit opens with", call: newestMessage(""), want: "", err: errAny, errHas: "subject"},
	})
}
