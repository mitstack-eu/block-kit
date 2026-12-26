package ghapi_test

// A GitHub answer a retry cannot change is a classed refusal carrying GitHub's message, and a rate limit or a server error stays retryable.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	planMessage   = "Upgrade to GitHub Pro or make this repository public to enable this feature."
	planAnswer    = `{"message":"` + planMessage + `","documentation_url":"https://docs.github.com/rest/repos/rules#create-a-repository-ruleset","status":"403"}`
	nameTaken     = "name already exists on this account"
	nameAnswer    = `{"message":"Repository creation failed.","errors":[{"resource":"Repository","code":"custom","field":"name","message":"` + nameTaken + `"}]}`
	invalidAnswer = `{"message":"Validation Failed"}`
	createRepos   = "/orgs/acme/repos"
	rulesetRoute  = "POST /repos/acme/widget/rulesets"
	secondaryRate = "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."
)

var empty500 = reply{status: http.StatusInternalServerError}

func TestAnswerError(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		header  http.Header
		body    string
		refused bool
		has     []string
	}{
		{name: "a 403 naming the plan GitHub needs is refused with GitHub's message", status: http.StatusForbidden, body: planAnswer,
			refused: true, has: []string{rulesetRoute + " returned 403", planMessage}},
		{name: "a 422 carrying field errors is refused with each of GitHub's messages", status: http.StatusUnprocessableEntity, body: nameAnswer,
			refused: true, has: []string{"Repository creation failed.", nameTaken}},
		{name: "a 403 whose body is no JSON is refused with its text", status: http.StatusForbidden, body: "forbidden by policy",
			refused: true, has: []string{"forbidden by policy"}},
		{name: "a 403 whose message echoes the token is refused without carrying it", status: http.StatusForbidden, body: `{"message":"token ` + token + ` lacks administration"}`,
			refused: true, has: []string{"lacks administration"}},
		{name: "a 429 stays retryable", status: http.StatusTooManyRequests, body: `{"message":"API rate limit exceeded"}`, has: []string{"returned 429"}},
		{name: "a 403 with no requests left in the rate limit stays retryable", status: http.StatusForbidden,
			header: http.Header{"X-Ratelimit-Remaining": {"0"}}, body: `{"message":"API rate limit exceeded for installation."}`, has: []string{"returned 403"}},
		{name: "a 403 asking to retry after a while stays retryable", status: http.StatusForbidden,
			header: http.Header{"Retry-After": {"60"}}, body: `{"message":"forbidden"}`, has: []string{"returned 403"}},
		{name: "a 403 naming a secondary rate limit stays retryable", status: http.StatusForbidden, body: `{"message":"` + secondaryRate + `"}`, has: []string{secondaryRate}},
		{name: "a 502 stays retryable", status: http.StatusBadGateway, body: "<html>bad gateway</html>", has: []string{"returned 502"}},
		{name: "a 404 stays a plain error", status: http.StatusNotFound, body: `{"message":"Not Found"}`, has: []string{"returned 404"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ghapi.AnswerError(rulesetRoute, tc.status, tc.header, []byte(tc.body), token)

			if err == nil {
				t.Fatal("AnswerError returned nil, want an error")
			}
			var refusal *handler.Refused
			if isRefusal := errors.As(err, &refusal); isRefusal != tc.refused || (isRefusal && refusal.Class != ghapi.ClassGitHubRefused) {
				t.Errorf("error = %#v, want refused %v with class %q", err, tc.refused, ghapi.ClassGitHubRefused)
			}
			if tc.refused && !strings.HasPrefix(err.Error(), "refused:"+ghapi.ClassGitHubRefused+": ") {
				t.Errorf("error = %q, want the statusDetail shape refused:%s: <message>", err, ghapi.ClassGitHubRefused)
			}
			for _, want := range tc.has {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to say %q", err, want)
				}
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("error = %q carries the token", err)
			}
		})
	}
}

func TestEnsureRepo_RefusesWhatARetryCannotChangeAndRetriesTheRest(t *testing.T) {
	ensure := ensureWith(appID)
	newRepo := map[string][]reply{get(widget): {notFound}, post(createRepos): {{http.StatusCreated, `{"full_name":"acme/widget"}`}}, get(listed): {listingNothing}}
	with := func(base map[string][]reply, key string, r reply) map[string][]reply {
		out := map[string][]reply{key: {r}}
		for k, v := range base {
			if k != key {
				out[k] = v
			}
		}
		return out
	}
	existing := map[string][]reply{get(widget): {{}}, get(listed): {listingNothing}}
	runAPICases(t, []apiCase{
		{name: "a ruleset create refused for the plan fails with GitHub's message once the listings show none",
			routes: with(newRepo, post(rulesets), reply{http.StatusForbidden, planAnswer}),
			call:   ensure, want: "", err: errAny, refused: true, errHas: planMessage,
			requests: createFails(get(widget), post(createRepos), get(listed))},
		{name: "a rulesets listing refused for the plan fails at once with GitHub's message",
			routes: with(existing, get(listed), reply{http.StatusForbidden, planAnswer}),
			call:   ensure, want: "", err: errAny, refused: true, errHas: planMessage, requests: []string{get(widget), get(listed)}},
		{name: "a ruleset update refused on an upgrade fails at once with GitHub's message",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingOurs}, get(ours): {held(func(r map[string]any) { r["enforcement"] = "disabled" })},
				"PUT " + ours: {{http.StatusForbidden, planAnswer}}},
			call: ensure, want: "", err: errAny, refused: true, errHas: planMessage, requests: []string{get(widget), get(listed), get(ours), "PUT " + ours}},
		{name: "a repository create refused as invalid fails with GitHub's message",
			routes: map[string][]reply{get(widget): {notFound}, post(createRepos): {{http.StatusUnprocessableEntity, invalidAnswer}}},
			call:   ensure, want: "", err: errAny, refused: true, errHas: "Validation Failed", requests: []string{get(widget), post(createRepos), get(widget)}},
		{name: "a repository another call created in the meantime is used as if found",
			routes: map[string][]reply{get(widget): {notFound, {0, about("acme/widget", "null")}}, post(createRepos): {{http.StatusUnprocessableEntity, nameAnswer}}, get(listed): {listingOurs}, get(ours): {held(nil)}},
			call:   ensure, want: "acme/widget", requests: []string{get(widget), post(createRepos), get(widget), get(listed), get(ours)}},
		{name: "a name GitHub calls taken for a repository that still reads missing stays retryable without carrying the token",
			routes: map[string][]reply{get(widget): {notFound}, post(createRepos): {{http.StatusUnprocessableEntity, `{"message":"` + nameTaken + ` for {auth}"}`}}},
			call:   ensure, want: "", err: errAny, retryable: true, errHas: nameTaken, requests: []string{get(widget), post(createRepos), get(widget)}},
		{name: "a taken name whose repository cannot be read stays retryable",
			routes: map[string][]reply{get(widget): {notFound, {http.StatusBadGateway, "bad gateway"}}, post(createRepos): {{http.StatusUnprocessableEntity, nameAnswer}}},
			call:   ensure, want: "", err: errAny, retryable: true, errHas: "returned 502", requests: []string{get(widget), post(createRepos), get(widget)}},
		{name: "a ruleset another call created in the meantime is used as if found after a 422",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingNothing, listingOurs}, post(rulesets): {{http.StatusUnprocessableEntity, invalidAnswer}}, get(ours): {held(nil)}},
			call:   ensure, want: "acme/widget", requests: []string{get(widget), get(listed), post(rulesets), get(listed), get(ours)}},
		{name: "a ruleset another call created in the meantime is used as if found after the empty 500 GitHub sends",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingNothing, listingOurs}, post(rulesets): {empty500}, get(ours): {held(nil)}},
			call:   ensure, want: "acme/widget", requests: []string{get(widget), get(listed), post(rulesets), get(listed), get(ours)}},
		{name: "a ruleset another call created shows in a later listing and is used",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingNothing, listingNothing, listingNothing, listingOurs}, post(rulesets): {empty500}, get(ours): {held(nil)}},
			call:   ensure, want: "acme/widget", requests: []string{get(widget), get(listed), post(rulesets), get(listed), get(listed), get(listed), get(ours)}},
		{name: "a ruleset another call created with other rules is repaired",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingNothing, listingOurs}, post(rulesets): {empty500},
				get(ours): {held(func(r map[string]any) { r["enforcement"] = "disabled" })}, "PUT " + ours: {{}}},
			call: ensure, want: "acme/widget", requests: []string{get(widget), get(listed), post(rulesets), get(listed), get(ours), "PUT " + ours}, check: sent("PUT "+ours, appID)},
		{name: "a ruleset create refused as invalid fails with GitHub's message once the listings show none",
			routes: with(existing, post(rulesets), reply{http.StatusUnprocessableEntity, invalidAnswer}),
			call:   ensure, want: "", err: errAny, refused: true, errHas: "Validation Failed", requests: createFails(get(widget), get(listed))},
		{name: "a failed ruleset create whose next wait would pass the call's deadline fails with GitHub's answer",
			routes: with(existing, post(rulesets), empty500),
			call: func(c *ghapi.Client) (any, error) {
				clock := &fakeClock{now: time.Now().Add(time.Hour)}
				ctx, cancel := context.WithDeadline(context.Background(), clock.Now().Add(2*time.Second))
				defer cancel()
				return pacedOn(c, clock).EnsureRepo(ctx, "acme", "widget", appID)
			},
			want: "", err: errAny, retryable: true, errHas: "returned 500", requests: []string{get(widget), get(listed), post(rulesets), get(listed), get(listed)}},
		{name: "a refused ruleset whose second listing fails stays retryable",
			routes: map[string][]reply{get(widget): {{}}, get(listed): {listingNothing, {http.StatusBadGateway, "bad gateway"}}, post(rulesets): {{http.StatusUnprocessableEntity, invalidAnswer}}},
			call:   ensure, want: "", err: errAny, retryable: true, errHas: "returned 502", requests: []string{get(widget), get(listed), post(rulesets), get(listed)}},
		{name: "a repository create answered 429 stays retryable",
			routes: map[string][]reply{get(widget): {notFound}, post(createRepos): {{http.StatusTooManyRequests, `{"message":"API rate limit exceeded"}`}}},
			call:   ensure, want: "", err: errAny, retryable: true, errHas: "returned 429", requests: []string{get(widget), post(createRepos)}},
		{name: "a ruleset create answered 403 out of rate limit stays retryable",
			routes:  with(newRepo, post(rulesets), reply{http.StatusForbidden, `{"message":"API rate limit exceeded for installation."}`}),
			headers: map[string]http.Header{post(rulesets): {"X-Ratelimit-Remaining": {"0"}}},
			call:    ensure, want: "", err: errAny, retryable: true, errHas: "returned 403",
			requests: []string{get(widget), post(createRepos), get(listed), post(rulesets)}},
		{name: "a ruleset create answered 500 whose ruleset never shows is retried, never refused",
			routes: with(newRepo, post(rulesets), empty500),
			call:   ensure, want: "", err: errAny, retryable: true, errHas: "POST /repos/acme/widget/rulesets returned 500",
			requests: createFails(get(widget), post(createRepos), get(listed))},
		{name: "a re-run once the cause is fixed reuses the repository and adds the ruleset",
			routes: with(existing, post(rulesets), reply{http.StatusCreated, `{"id":42}`}),
			call:   ensure, want: "acme/widget", requests: []string{get(widget), get(listed), post(rulesets)}, check: sent(post(rulesets), appID)},
		{name: "a repository delete answered 503 stays retryable",
			routes: map[string][]reply{"DELETE " + widget: {{http.StatusServiceUnavailable, "unavailable"}}},
			call:   func(c *ghapi.Client) (any, error) { return nil, c.DeleteRepo(context.Background(), "acme", "widget") },
			err:    errAny, retryable: true, errHas: "returned 503", requests: []string{"DELETE " + widget}},
		{name: "a ruleset create answered 429 is returned at once",
			routes: with(existing, post(rulesets), reply{http.StatusTooManyRequests, `{"message":"API rate limit exceeded"}`}),
			call:   ensure, want: "", err: errAny, retryable: true, errHas: "returned 429", requests: []string{get(widget), get(listed), post(rulesets)}},
		{name: "a ruleset create the kit withholds from a read-only call is returned at once",
			routes: with(existing, post(rulesets), empty500),
			call: func(c *ghapi.Client) (any, error) {
				return c.EnsureRepo(contract.WithReadOnly(context.Background()), "acme", "widget", appID)
			},
			want: "", err: contract.ErrReadOnly, requests: []string{get(widget), get(listed)}},
	})
}

func TestEnsureRepo_KeepsGitHubsFirstAnswerWhenListingAgainFails(t *testing.T) {
	ended := errors.New("the caller hung up")
	badGateway := reply{http.StatusBadGateway, "bad gateway"}
	for _, tc := range []struct {
		name     string
		listings []reply
		sleep    error
		errHas   string
		waits    []time.Duration
	}{
		{"the ruleset never shows", []reply{listingNothing}, nil, "Validation Failed", []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}},
		{"a listing fails", []reply{listingNothing, badGateway}, nil, "returned 502", nil},
		{"the call ends during a wait", []reply{listingNothing}, ended, ended.Error(), []time.Duration{time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeGitHub{routes: map[string][]reply{get(widget): {{}}, get(listed): tc.listings, post(rulesets): {{http.StatusUnprocessableEntity, invalidAnswer}}}}
			c := serve(t, f)
			var waits []time.Duration
			c.Pace = ghapi.NewContentPace(time.Now, func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return tc.sleep
			})

			_, err := c.EnsureRepo(context.Background(), "acme", "widget", appID)

			if err == nil || !strings.Contains(err.Error(), "Validation Failed") || !strings.Contains(err.Error(), tc.errHas) {
				t.Errorf("error = %v, want it to say %q and GitHub's first answer", err, tc.errHas)
			}
			if final := len(waits) == 3; errors.As(err, new(*handler.Refused)) != final {
				t.Errorf("error = %#v, want a refusal %v: only listings that all answer prove the ruleset missing", err, final)
			}
			if !slices.Equal(waits, tc.waits) {
				t.Errorf("waits = %v, want %v", waits, tc.waits)
			}
		})
	}
}

func TestWaitOn_KeepsARefusalAndAHoldsResetAndWaitsOnAnyOtherFailedRead(t *testing.T) {
	reset := time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)
	refused := ghapi.AnswerError(rulesetRoute, http.StatusForbidden, nil, []byte(planAnswer), "")
	for _, tc := range []struct {
		name    string
		read    error
		refused bool
		until   time.Time
	}{
		{"a refusal no retry changes stays refused", refused, true, time.Time{}},
		{"a rate-limit hold waits until its reset", &ghapi.RateLimited{Until: reset}, false, reset},
		{"any other failed read waits", errors.New("github answered 502"), false, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ghapi.WaitOn(tc.read, "%s cannot be read", "acme/widget")

			var r *handler.Refused
			var w *handler.Waiting
			if errors.As(err, &r) != tc.refused || errors.As(err, &w) == tc.refused || !strings.HasPrefix(err.Error(), "acme/widget cannot be read: ") {
				t.Fatalf("WaitOn = %v; want refused %v, else waiting, opening with what cannot be read", err, tc.refused)
			}
			if !tc.refused && !w.LookAgainAt.Equal(tc.until) {
				t.Errorf("WaitOn looks again at %v; want %v", w.LookAgainAt, tc.until)
			}
		})
	}
}
