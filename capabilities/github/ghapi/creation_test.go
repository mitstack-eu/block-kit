package ghapi_test

// A repository's description names the subscription that created it, so an order cut off right after the create can finish it, and one anybody else made, or added a commit or branch to, stays theirs.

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

var (
	branchesPath = get(widget + "/branches?per_page=2")
	newestTwo    = get(widget + "/commits?per_page=2")
)

func about(fullName, description string) string {
	return fmt.Sprintf(`{"full_name":%q,"default_branch":"main","description":%s}`, fullName, description)
}

// commitBy is one listed commit, with the reason GitHub gives for its verdict on the signature.
func commitBy(email, message, reason string) string {
	return fmt.Sprintf(`[{"commit":{"message":%q,"committer":{"email":%q},"verification":{"verified":%t,"reason":%q}}}]`, message, email, reason == "valid", reason)
}

// asCreated is what GitHub answers about a repository nobody touched since creator's create, with some answers replaced.
func asCreated(replaced map[string]string) map[string][]reply {
	routes := map[string][]reply{
		get(widget):     {{0, about("Acme/widget", fmt.Sprintf("%q", ghapi.CreationDescription(creator)))}},
		get(topicsPath): topicsAnswer(),
		branchesPath:    {{0, `[{"name":"main"}]`}},
		newestTwo:       {{0, commitBy("noreply@github.com", "Initial commit", "valid")}},
	}
	for route, body := range replaced {
		routes[route] = []reply{{0, body}}
	}
	return routes
}

func asCreatedFor(subscriptionID string) func(*ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) {
		return ghapi.Creator{Client: c, SubscriptionID: subscriptionID}.AsCreated(context.Background(), "acme/widget")
	}
}

func TestCreator_AsCreatedIsTrueOnlyForARepositoryNobodyTouchedSinceTheSubscriptionsOwnCreate(t *testing.T) {
	reads := []string{get(widget), get(topicsPath), branchesPath, newestTwo}
	described := func(description string) map[string]string {
		return map[string]string{get(widget): about("acme/widget", description)}
	}
	first := commitBy("noreply@github.com", "Initial commit", "valid")
	commits := func(listed string) map[string]string { return map[string]string{newestTwo: listed} }
	topics := func(names ...string) map[string]string {
		return map[string]string{get(topicsPath): topicsAnswer(names...)[0].body}
	}
	cases := []apiCase{
		{name: "one cut off before its mark", routes: asCreated(nil), want: true, requests: reads},
		{name: "one that holds no commit yet", routes: asCreated(map[string]string{branchesPath: `[]`}), want: true, requests: reads[:3]},
		{name: "one that already carries the subscription's mark", routes: asCreated(topics("mitstack-widgets", observe.GitHubSubscriptionTopic(creator))), want: true, requests: reads},
		{name: "one a person made", routes: asCreated(described(`"Our widgets"`)), want: false, requests: reads[:1]},
		{name: "one with no description", routes: asCreated(described("null")), want: false, requests: reads[:1]},
		{name: "one a longer subscription id created", routes: asCreated(described(fmt.Sprintf("%q", ghapi.CreationDescription(creator+"_2")))), want: false, requests: reads[:1]},
		{name: "one another subscription marked since", routes: asCreated(topics(observe.GitHubSubscriptionTopic("sub_second"))), want: false, requests: reads[:2]},
		{name: "one with work on a second branch", routes: asCreated(map[string]string{branchesPath: `[{"name":"main"},{"name":"work"}]`}), want: false, requests: reads[:3]},
		{name: "one written to since", routes: asCreated(commits(messagePage(1, 2))), want: false, requests: reads},
		{name: "one with a second commit GitHub signed under the first one's message", routes: asCreated(commits(strings.TrimSuffix(first, "]") + "," + strings.TrimPrefix(first, "["))), want: false, requests: reads},
		{name: "one whose first commit a person amended", routes: asCreated(commits(commitBy("noreply@github.com", "Initial commit", "unsigned"))), want: false, requests: reads},
		{name: "one whose history a person replaced by a signed commit", routes: asCreated(commits(commitBy("ada@example.com", "Initial commit", "valid"))), want: false, requests: reads},
		{name: "one whose history was replaced on GitHub's own pages", routes: asCreated(commits(commitBy("noreply@github.com", "Our start", "valid"))), want: false, requests: reads},
		{name: "one whose signature GitHub could not check for now", routes: asCreated(commits(commitBy("noreply@github.com", "Initial commit", "gpgverify_unavailable"))), want: false, err: errAny, errHas: "gpgverify_unavailable", retryable: true, requests: reads},
		{name: "one whose signature check failed at GitHub", routes: asCreated(commits(commitBy("noreply@github.com", "Initial commit", "gpgverify_error"))), want: false, err: errAny, errHas: "gpgverify_error", retryable: true, requests: reads},
		{name: "one that is plainly not its own while GitHub could not check the signature", routes: asCreated(commits(commitBy("ada@example.com", "Our start", "gpgverify_error"))), want: false, requests: reads},
		{name: "one whose branch lists no commit", routes: asCreated(commits(`[]`)), want: false, err: errAny, errHas: "no commit", retryable: true, requests: reads},
		{name: "one a person renamed, which GitHub answers under its old name", routes: asCreated(map[string]string{get(widget): about("acme/kept", fmt.Sprintf("%q", ghapi.CreationDescription(creator)))}), want: false, err: ghapi.ErrRepoRenamed, errHas: "acme/kept", requests: reads[:1]},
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

func TestCreator_CreateRepo(t *testing.T) {
	createFor := func(ctx context.Context, name, subscriptionID string) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return nil, ghapi.Creator{Client: c, SubscriptionID: subscriptionID}.CreateRepo(ctx, "acme", name)
		}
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
		{name: "a refusal for a name that leads to a renamed repository is refused with GitHub's message",
			routes: map[string][]reply{get(widget): {{0, about("acme/kept", "null")}}, post(createRepos): {{http.StatusUnprocessableEntity, nameAnswer}}},
			call:   createFor(ctx, "widget", creator), err: errAny, refused: true, errHas: nameTaken, requests: thenRead},
		{name: "a refusal cut off on its way stays retryable", routes: answering(http.StatusUnprocessableEntity, invalidAnswer),
			headers: map[string]http.Header{post(createRepos): {"Content-Length": {"4000"}}},
			call:    createFor(ctx, "widget", creator), err: errAny, retryable: true, errHas: "returned 422", requests: create},
		{name: "a name that is no repository's is refused before any request", call: createFor(ctx, "../widget", creator), err: errAny},
		{name: "an empty subscription id is refused before any request", call: createFor(ctx, "widget", ""), err: errAny, errHas: "subscription"},
		{name: "a subscription id that breaks the line is refused before any request", call: createFor(ctx, "widget", creator+"\nx"), err: errAny, errHas: "subscription"},
		{name: "a context that may not write sends nothing", call: createFor(contract.WithReadOnly(ctx), "widget", creator), err: contract.ErrReadOnly},
	})
}

func TestCreator_CreateRepoWaitsWheneverARefusedNameTurnsOutToStand(t *testing.T) {
	for answer, said := range map[string]string{nameAnswer: nameTaken, invalidAnswer: "Validation Failed"} {
		f := &fakeGitHub{routes: map[string][]reply{get(widget): {{0, about("Acme/widget", "null")}}, post(createRepos): {{http.StatusUnprocessableEntity, answer}}}}

		err := ghapi.Creator{Client: serve(t, f), SubscriptionID: creator}.CreateRepo(context.Background(), "acme", "widget")

		var wait *handler.Waiting
		if !errors.As(err, &wait) || !wait.Redrive || !strings.Contains(wait.Detail, "acme/widget") || !strings.Contains(wait.Detail, said) {
			t.Errorf("after GitHub's %s the error is %#v, want a wait that names acme/widget, says %q and sends the subscribe again", answer, err, said)
		}
	}
}
