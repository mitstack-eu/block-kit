package ghapi_test

// A repository's description names the subscription that created it, so an order cut off before it marked its repository finishes it, and another's repository of that name stays foreign.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const creator = "sub_first"

var creationMark = []string{"mitstack-widgets", "mitstack-sub-first"}

func describedAs(description string) []reply {
	return []reply{{0, fmt.Sprintf(`{"full_name":"acme/widget","private":true,"default_branch":"main","description":%s}`, description)}}
}

func createdBy(subscriptionID string) []reply {
	return describedAs(fmt.Sprintf("%q", ghapi.CreationDescription(subscriptionID)))
}

func readRepoMark(c *ghapi.Client) (any, error) {
	return c.ReadRepoMark(context.Background(), "acme/widget", creator, creationMark...)
}

func TestReadRepoMark_TellsAnOrdersOwnUnfinishedRepositoryFromAnothers(t *testing.T) {
	commits := commitsPage(1, "")
	holding := func(n int) []reply { return []reply{{0, messagePage(1, n)}} }
	described, marked := []string{get(widget), get(topicsPath)}, topicsAnswer(creationMark...)
	searched := append(slices.Clone(described), commits)
	foreign := func(topics ...string) ghapi.RepoMark {
		return ghapi.RepoMark{State: ghapi.RepoForeign, Topics: append([]string{}, topics...)}
	}
	runAPICases(t, []apiCase{
		{name: "no repository is there", call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoMissing}, requests: []string{get(widget)}},
		{name: "a repository deleted between the two reads is missing", routes: map[string][]reply{get(widget): createdBy(creator)},
			call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoMissing}, requests: described},
		{name: "a whole mark needs no proof of its creation", routes: map[string][]reply{get(widget): describedAs("null"), get(topicsPath): marked},
			call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoMarked, Topics: creationMark}, requests: described},
		{name: "one this subscription created and nobody wrote to is unfinished", routes: map[string][]reply{get(widget): createdBy(creator), get(topicsPath): topicsAnswer(), commits: holding(1)},
			call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoUnfinished, Topics: []string{}}, requests: searched},
		{name: "one this subscription created that holds no commit yet is unfinished", routes: map[string][]reply{get(widget): createdBy(creator), get(topicsPath): topicsAnswer(), commits: {{http.StatusConflict, `{"message":"Git Repository is empty."}`}}},
			call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoUnfinished, Topics: []string{}}, requests: searched},
		{name: "one a person made is foreign", routes: map[string][]reply{get(widget): describedAs(`"Our widgets"`), get(topicsPath): topicsAnswer("go")},
			call: readRepoMark, want: foreign("go"), requests: described},
		{name: "one with no description is foreign", routes: map[string][]reply{get(widget): describedAs("null"), get(topicsPath): topicsAnswer()},
			call: readRepoMark, want: foreign(), requests: described},
		{name: "one another subscription created is foreign", routes: map[string][]reply{get(widget): createdBy("sub_first_2"), get(topicsPath): topicsAnswer()},
			call: readRepoMark, want: foreign(), requests: described},
		{name: "half a mark is foreign", routes: map[string][]reply{get(widget): describedAs("null"), get(topicsPath): topicsAnswer(creationMark[0])},
			call: readRepoMark, want: foreign(creationMark[0]), requests: described},
		{name: "one written to since, whose mark a person took off, is foreign", routes: map[string][]reply{get(widget): createdBy(creator), get(topicsPath): topicsAnswer(), commits: holding(2)},
			call: readRepoMark, want: foreign(), requests: append(slices.Clone(searched), get(topicsPath))},
		{name: "one another instance marked and wrote to between the reads is marked", routes: map[string][]reply{get(widget): createdBy(creator), get(topicsPath): append(topicsAnswer(), marked...), commits: holding(2)},
			call: readRepoMark, want: ghapi.RepoMark{State: ghapi.RepoMarked, Topics: creationMark}, requests: append(slices.Clone(searched), get(topicsPath))},
	})
}

func TestReadRepoMark_AFailedReadIsAnErrorThatLeavesTheRepositoryForeign(t *testing.T) {
	commits := commitsPage(1, "")
	readable := map[string][]reply{get(widget): createdBy(creator), get(topicsPath): topicsAnswer(), commits: {{0, messagePage(1, 1)}}}
	inOrder := []string{get(widget), get(topicsPath), commits}
	for i, failing := range inOrder {
		routes := maps.Clone(readable)
		routes[failing] = []reply{{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}
		runAPICases(t, []apiCase{{name: failing, routes: routes, call: readRepoMark, want: ghapi.RepoMark{}, err: errAny, errHas: "returned 502", retryable: true, requests: inOrder[:i+1]}})
	}
}

func TestReadRepoMark_RefusesWhatWouldMatchAnyRepositoryBeforeARequest(t *testing.T) {
	read := func(subscriptionID string, mark ...string) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.ReadRepoMark(context.Background(), "acme/widget", subscriptionID, mark...)
		}
	}
	runAPICases(t, []apiCase{
		{name: "an empty mark", call: read(creator), want: ghapi.RepoMark{}, err: errAny, errHas: "mark"},
		{name: "an empty subscription id", call: read("", creationMark...), want: ghapi.RepoMark{}, err: errAny, errHas: "subscription"},
	})
}

func TestCreateRepoFor(t *testing.T) {
	createFor := func(ctx context.Context, name, subscriptionID string) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return nil, c.CreateRepoFor(ctx, "acme", name, subscriptionID) }
	}
	ctx, create := context.Background(), []string{post(createRepos)}
	runAPICases(t, []apiCase{
		{name: "creates a private repository whose description names the subscription", routes: map[string][]reply{post(createRepos): {{http.StatusCreated, `{"full_name":"acme/widget"}`}}},
			call: createFor(ctx, "widget", creator), requests: create,
			check: func(t *testing.T, f *fakeGitHub) {
				sent := f.bodies(post(createRepos))[0]
				want := map[string]any{"name": "widget", "private": true, "auto_init": true, "description": ghapi.CreationDescription(creator)}
				if !maps.Equal(sent, want) || !strings.Contains(ghapi.CreationDescription(creator), creator) {
					t.Errorf("created with %v, want %v, its description naming %s", sent, want, creator)
				}
			}},
		{name: "a create GitHub refuses as invalid is refused with its message", routes: map[string][]reply{post(createRepos): {{http.StatusUnprocessableEntity, invalidAnswer}}},
			call: createFor(ctx, "widget", creator), err: errAny, refused: true, errHas: "Validation Failed", requests: create},
		{name: "a create GitHub fails stays retryable", routes: map[string][]reply{post(createRepos): {{http.StatusBadGateway, "bad gateway"}}},
			call: createFor(ctx, "widget", creator), err: errAny, retryable: true, errHas: "returned 502", requests: create},
		{name: "a name that is no repository's is refused before any request", call: createFor(ctx, "../widget", creator), err: errAny},
		{name: "an empty subscription id is refused before any request", call: createFor(ctx, "widget", ""), err: errAny, errHas: "subscription"},
		{name: "a subscription id that breaks the line is refused before any request", call: createFor(ctx, "widget", "sub_first\nx"), err: errAny, errHas: "subscription"},
		{name: "a context that may not write sends nothing", call: createFor(contract.WithReadOnly(ctx), "widget", creator), err: contract.ErrReadOnly},
	})
}

func TestCreateRepoFor_ATakenNameWaitsForTheSubscribeToReadTheRepository(t *testing.T) {
	echoing := strings.Replace(nameAnswer, nameTaken, nameTaken+" for {auth}", 1)
	f := &fakeGitHub{routes: map[string][]reply{post(createRepos): {{http.StatusUnprocessableEntity, echoing}}}}

	err := serve(t, f).CreateRepoFor(context.Background(), "acme", "widget", creator)

	var wait *handler.Waiting
	if !errors.As(err, &wait) || !wait.Redrive {
		t.Fatalf("error = %#v, want a wait that sends the subscribe again", err)
	}
	if !strings.Contains(wait.Detail, "acme/widget") || strings.Contains(wait.Detail, token) {
		t.Errorf("detail = %q, want it to name acme/widget and never the token", wait.Detail)
	}
}
