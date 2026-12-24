package ghapi_test

// ReadMarks says whose a repository is from its topics and its newest commit of one subject, and AddTopics writes only the topics it lacks.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

const topicsPath = widget + "/topics"

var firstClaim = observe.GitHubClaim{SubscriptionID: "sub_first", HolderID: "app_one"}

func topicsAnswer(topics ...string) []reply {
	names, _ := json.Marshal(append([]string{}, topics...))
	return []reply{{0, fmt.Sprintf(`{"names":%s}`, names)}}
}

func readMarks(c *ghapi.Client) (any, error) {
	return ghapi.ReadMarks(context.Background(), c, "acme/widget", firstClaim, "seed: ")
}

func readMarksWithNoHolder(c *ghapi.Client) (any, error) {
	return ghapi.ReadMarks(context.Background(), c, "acme/widget", observe.GitHubClaim{SubscriptionID: "sub_first"}, "seed: ")
}

func addTopics(carried []string, wanted ...string) func(*ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) {
		return ghapi.AddTopics(context.Background(), c, "acme/widget", carried, wanted...)
	}
}

func sentTopics(want string) func(*testing.T, *fakeGitHub) {
	return func(t *testing.T, f *fakeGitHub) {
		t.Helper()
		sent := f.bodies(put(topicsPath))
		if len(sent) != 1 || !slices.Equal(sent[0]["names"].([]any), jsonBody(t, want)["names"].([]any)) {
			t.Errorf("PUT %s bodies = %v, want one, %s", topicsPath, sent, want)
		}
	}
}

func TestReadMarks_AnswersTheOwnershipWithTheTopicsAndTheCommitItFollowsFrom(t *testing.T) {
	const byFirst, bySecond = "seed: files\n\nMitstack-Holder: app_one\nMitstack-Subscription: sub_first", "seed: files\n\nMitstack-Holder: app_two\nMitstack-Subscription: sub_second"
	commit := func(message string) []reply { return []reply{{0, fmt.Sprintf(`[{"commit":{"message":%q}}]`, message)}} }
	onMain := commitsPage(1, "&sha=main")
	read := []string{get(topicsPath), onMain}
	own, others := firstClaim.Topics(), observe.GitHubClaim{SubscriptionID: "sub_second", HolderID: "app_two"}.Topics()
	runAPICases(t, []apiCase{
		{name: "the commit names the claim's holder", routes: map[string][]reply{get(topicsPath): topicsAnswer("go"), onMain: commit(byFirst)}, call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubOwn, Topics: []string{"go"}, Message: byFirst}, requests: read},
		{name: "the commit names another holder and the topics this one", routes: map[string][]reply{get(topicsPath): topicsAnswer(own...), onMain: commit(bySecond)}, call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubOthers, Topics: own, Message: bySecond}, requests: read},
		{name: "no commit of the subject, and another holder's topics", routes: map[string][]reply{get(topicsPath): topicsAnswer(others...), onMain: commit("by hand")}, call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubOthers, Topics: others}, requests: read},
		{name: "nothing marks it", routes: map[string][]reply{get(topicsPath): topicsAnswer(), onMain: commit("by hand")}, call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubUnmarked, Topics: []string{}}, requests: read},
		{name: "a claim with no holder takes the one its subscription's commit names", routes: map[string][]reply{get(topicsPath): topicsAnswer(own...), onMain: commit(byFirst)}, call: readMarksWithNoHolder, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubOwn, Topics: own, Message: byFirst}, requests: read},
	})
}

func TestReadMarks_JudgesByTheTopicsAloneWhenTheCommitIsOutOfReach(t *testing.T) {
	long, pages := history("&sha=main", 1200)
	with := func(topics ...string) map[string][]reply {
		routes := maps.Clone(long)
		routes[get(topicsPath)] = topicsAnswer(topics...)
		return routes
	}
	read, own := append([]string{get(topicsPath)}, pages[:10]...), firstClaim.Topics()
	runAPICases(t, []apiCase{
		{name: "both of the claim's topics", routes: with(own...), call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubOwn, Topics: own, OutOfReach: true}, requests: read},
		{name: "topics that name nobody leave it untold, not unmarked", routes: with("go"), call: readMarks, want: ghapi.Marks{Claim: firstClaim, Ownership: observe.GitHubUntold, Topics: []string{"go"}, OutOfReach: true}, requests: read},
	})
}

func TestReadMarks_AFailedReadIsAnErrorAndNeverAnOwnership(t *testing.T) {
	onMain := commitsPage(1, "&sha=main")
	badGateway := []reply{{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}
	runAPICases(t, []apiCase{
		{name: "the topics", routes: map[string][]reply{get(topicsPath): badGateway}, call: readMarks, want: ghapi.Marks{}, err: errAny, errHas: "topics", retryable: true, requests: []string{get(topicsPath)}},
		{name: "the commits", routes: map[string][]reply{get(topicsPath): topicsAnswer(firstClaim.Topics()...), onMain: badGateway}, call: readMarks, want: ghapi.Marks{}, err: errAny, errHas: "commit", retryable: true, requests: []string{get(topicsPath), onMain}},
		{name: "commits GitHub refuses to show", routes: map[string][]reply{get(topicsPath): topicsAnswer(firstClaim.Topics()...), onMain: {{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`}}}, call: readMarks, want: ghapi.Marks{}, err: errAny, errHas: "commit", refused: true, requests: []string{get(topicsPath), onMain}},
		{name: "a repository that is gone", call: readMarks, want: ghapi.Marks{}, err: ghapi.ErrRepoNotFound, requests: []string{get(topicsPath)}},
	})
}

func TestReadMarks_RefusesAnAnswerThatHoldsNoListOfTopics(t *testing.T) {
	cases := []apiCase{}
	for _, answer := range []string{`{}`, `{"names":null}`, `null`} {
		cases = append(cases, apiCase{name: answer, routes: map[string][]reply{get(topicsPath): {{0, answer}}}, call: readMarks, want: ghapi.Marks{}, err: errAny, errHas: "GET /repos/acme/widget/topics", requests: []string{get(topicsPath)}})
	}
	runAPICases(t, cases)
}

func TestAddTopics_WritesTheWholeListOnceAndOnlyWhenATopicIsMissing(t *testing.T) {
	stored := map[string][]reply{put(topicsPath): topicsAnswer()}
	runAPICases(t, []apiCase{
		{name: "one missing", routes: stored, call: addTopics([]string{"go", "one"}, "one", "two"), want: []string{"go", "one", "two"}, requests: []string{put(topicsPath)}, check: sentTopics(`{"names":["go","one","two"]}`)},
		{name: "none carried", routes: stored, call: addTopics(nil, "one"), want: []string{"one"}, requests: []string{put(topicsPath)}, check: sentTopics(`{"names":["one"]}`)},
		{name: "none missing", call: addTopics([]string{"two", "go", "one"}, "one", "two"), want: []string{"two", "go", "one"}},
		{name: "one asked for twice", routes: stored, call: addTopics([]string{"go"}, "one", "one"), want: []string{"go", "one"}, requests: []string{put(topicsPath)}, check: sentTopics(`{"names":["go","one"]}`)},
		{name: "GitHub refuses the list", routes: map[string][]reply{put(topicsPath): {{http.StatusUnprocessableEntity, `{"message":"Validation Failed"}`}}}, call: addTopics([]string{"go"}, "one"), want: []string(nil), err: errAny, errHas: "Validation Failed", refused: true, requests: []string{put(topicsPath)}},
	})
}

func TestAddTopics_LeavesTheCallersListAsItWas(t *testing.T) {
	c := serve(t, &fakeGitHub{routes: map[string][]reply{put(topicsPath): topicsAnswer()}})
	backing := []string{"go", "kept"}

	if _, err := ghapi.AddTopics(context.Background(), c, "acme/widget", backing[:1], "one"); err != nil {
		t.Fatal(err)
	}

	if backing[1] != "kept" {
		t.Errorf("the caller's list = %q, want it untouched", backing)
	}
}

func TestReplaceTopics_CanEmptyTheListAndRefusesAnUnsafeNameOrAReadOnlyContextUnsent(t *testing.T) {
	replace := func(ctx context.Context, repo string) func(*ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return nil, c.ReplaceTopics(ctx, repo, nil) }
	}
	runAPICases(t, []apiCase{
		{name: "no topic left", routes: map[string][]reply{put(topicsPath): topicsAnswer()}, call: replace(context.Background(), "acme/widget"), requests: []string{put(topicsPath)}, check: sentTopics(`{"names":[]}`)},
		{name: "a name climbing out of the route", call: replace(context.Background(), "acme/../widget"), err: errAny},
		{name: "a context that may not write", call: replace(contract.WithReadOnly(context.Background()), "acme/widget"), err: contract.ErrReadOnly},
	})
	if _, err := serve(t, &fakeGitHub{}).Topics(context.Background(), "acme/../widget"); err == nil || errors.Is(err, ghapi.ErrRepoNotFound) {
		t.Errorf("Topics of an unsafe name = %v, want a refusal before any request", err)
	}
}
