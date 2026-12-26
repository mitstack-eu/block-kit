package ghapi_test

// A repository's description names the subscription that created it, so an order cut off right after the create can finish it, and one anybody else made or wrote to stays theirs.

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
	"github.com/mitstack-eu/block-kit/observe"
)

const creator = "sub_first"

var branchesPath = get(widget + "/branches?per_page=2")

// asCreated is what GitHub answers about a repository nobody touched since creator's create, with some answers replaced.
func asCreated(replaced map[string]string) map[string][]reply {
	routes := map[string][]reply{
		get(widget):        {{0, fmt.Sprintf(`{"description":%q}`, ghapi.CreationDescription(creator))}},
		get(topicsPath):    topicsAnswer(),
		branchesPath:       {{0, `[{"name":"main"}]`}},
		commitsPage(1, ""): {{0, `[{"commit":{"message":"Initial commit"}}]`}},
	}
	for route, body := range replaced {
		routes[route] = []reply{{0, body}}
	}
	return routes
}

func asCreatedFor(subscriptionID string) func(*ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) {
		return c.AsCreatedFor(context.Background(), "acme/widget", subscriptionID)
	}
}

func TestAsCreatedFor_IsTrueOnlyForARepositoryNobodyTouchedSinceTheSubscriptionsOwnCreate(t *testing.T) {
	reads := []string{get(widget), get(topicsPath), branchesPath, commitsPage(1, "")}
	described := func(description string) map[string]string {
		return map[string]string{get(widget): fmt.Sprintf(`{"description":%s}`, description)}
	}
	topics := func(names ...string) map[string]string {
		return map[string]string{get(topicsPath): topicsAnswer(names...)[0].body}
	}
	empty := asCreated(map[string]string{branchesPath: `[]`})
	empty[commitsPage(1, "")] = []reply{{http.StatusConflict, `{"message":"Git Repository is empty."}`}}
	cases := []apiCase{
		{name: "one cut off before its mark", routes: asCreated(nil), want: true, requests: reads},
		{name: "one that holds no commit yet", routes: empty, want: true, requests: reads},
		{name: "one that already carries the subscription's mark", routes: asCreated(topics("mitstack-widgets", observe.GitHubSubscriptionTopic(creator))), want: true, requests: reads},
		{name: "one a person made", routes: asCreated(described(`"Our widgets"`)), want: false, requests: reads[:1]},
		{name: "one with no description", routes: asCreated(described("null")), want: false, requests: reads[:1]},
		{name: "one a longer subscription id created", routes: asCreated(described(fmt.Sprintf("%q", ghapi.CreationDescription(creator+"_2")))), want: false, requests: reads[:1]},
		{name: "one another subscription marked since", routes: asCreated(topics(observe.GitHubSubscriptionTopic("sub_second"))), want: false, requests: reads[:2]},
		{name: "one with work on a second branch", routes: asCreated(map[string]string{branchesPath: `[{"name":"main"},{"name":"work"}]`}), want: false, requests: reads[:3]},
		{name: "one written to since", routes: asCreated(map[string]string{commitsPage(1, ""): messagePage(1, 2)}), want: false, requests: reads},
		{name: "one whose history was replaced by one commit", routes: asCreated(map[string]string{commitsPage(1, ""): messagePage(1, 1)}), want: false, requests: reads},
		{name: "none is there", want: false, err: ghapi.ErrRepoNotFound, requests: reads[:1]},
	}
	for i, failing := range reads {
		routes := asCreated(nil)
		routes[failing] = []reply{{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}
		cases = append(cases, apiCase{name: "unanswered " + failing, routes: routes, want: false, err: errAny, errHas: "returned 502", retryable: true, requests: reads[:i+1]})
	}
	for i := range cases {
		cases[i].call = asCreatedFor(creator)
	}
	runAPICases(t, append(cases, apiCase{name: "an empty subscription id is refused before any request", call: asCreatedFor(""), want: false, err: errAny, errHas: "subscription"}))
}

func TestCreateRepoFor(t *testing.T) {
	createFor := func(ctx context.Context, name, subscriptionID string) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return nil, c.CreateRepoFor(ctx, "acme", name, subscriptionID) }
	}
	ctx, create := context.Background(), []string{post(createRepos)}
	thenRead := append(slices.Clone(create), get(widget))
	answering := func(status int, body string) map[string][]reply {
		return map[string][]reply{get(widget): {notFound}, post(createRepos): {{status, body}}}
	}
	runAPICases(t, []apiCase{
		{name: "creates a private repository whose description names the subscription", routes: answering(http.StatusCreated, `{"full_name":"acme/widget"}`),
			call: createFor(ctx, "widget", creator), requests: create,
			check: func(t *testing.T, f *fakeGitHub) {
				sent := f.bodies(post(createRepos))[0]
				want := map[string]any{"name": "widget", "private": true, "auto_init": true, "description": ghapi.CreationDescription(creator)}
				if !maps.Equal(sent, want) || !strings.Contains(ghapi.CreationDescription(creator), creator) {
					t.Errorf("created with %v, want %v, its description naming %s", sent, want, creator)
				}
			}},
		{name: "a create GitHub refuses as invalid is refused with its message", routes: answering(http.StatusUnprocessableEntity, invalidAnswer),
			call: createFor(ctx, "widget", creator), err: errAny, refused: true, errHas: "Validation Failed", requests: thenRead},
		{name: "a taken name that still reads missing stays retryable", routes: answering(http.StatusUnprocessableEntity, nameAnswer),
			call: createFor(ctx, "widget", creator), err: errAny, retryable: true, errHas: nameTaken, requests: thenRead},
		{name: "a name that is no repository's is refused before any request", call: createFor(ctx, "../widget", creator), err: errAny},
		{name: "an empty subscription id is refused before any request", call: createFor(ctx, "widget", ""), err: errAny, errHas: "subscription"},
		{name: "a subscription id that breaks the line is refused before any request", call: createFor(ctx, "widget", creator+"\nx"), err: errAny, errHas: "subscription"},
		{name: "a context that may not write sends nothing", call: createFor(contract.WithReadOnly(ctx), "widget", creator), err: contract.ErrReadOnly},
	})
}

func TestCreateRepoFor_WaitsWheneverARefusedNameTurnsOutToStand(t *testing.T) {
	for _, answer := range []string{nameAnswer, invalidAnswer} {
		f := &fakeGitHub{routes: map[string][]reply{get(widget): {{}}, post(createRepos): {{http.StatusUnprocessableEntity, answer}}}}

		err := serve(t, f).CreateRepoFor(context.Background(), "acme", "widget", creator)

		var wait *handler.Waiting
		if !errors.As(err, &wait) || !wait.Redrive || !strings.Contains(wait.Detail, "acme/widget") {
			t.Errorf("after GitHub's %s the error is %#v, want a wait that names acme/widget and sends the subscribe again", answer, err)
		}
	}
}
