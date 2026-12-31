package ghapi_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/handler"
)

// heldClient is a client on f whose rate-limit holds start empty and read the clock now.
func heldClient(t *testing.T, f *fakeGitHub, tok string, now func() time.Time) *ghapi.Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := ghapi.NewClient(srv.URL, tok, srv.Client())
	c.Holds = ghapi.NewHolds(now)
	return c
}

func TestRateLimit_ARefusalAnswersTheStepWaitingUntilGitHubsResetAndSendsNoCallOnThatTokenBeforeIt(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	reset := now.Add(30 * time.Second)
	for _, tc := range []struct {
		name    string
		status  int
		headers http.Header
	}{
		{"a 403 with no requests left", http.StatusForbidden, http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)}}},
		{"a 429 asking to retry after a while", http.StatusTooManyRequests, http.Header{"Retry-After": {"30"}}},
		{"a 403 asking to retry after a while", http.StatusForbidden, http.Header{"Retry-After": {"30"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := get(widget)
			f := &fakeGitHub{
				routes:  map[string][]reply{route: {{tc.status, `{"message":"API rate limit exceeded for installation ID 1."}`}}},
				headers: map[string]http.Header{route: tc.headers},
			}
			c := heldClient(t, f, token, func() time.Time { return now })

			_, first := c.ReadRepository(context.Background(), "acme/widget")
			_, second := c.ReadRepository(context.Background(), "acme/widget")

			for i, err := range []error{first, second} {
				var w *handler.Waiting
				if !errors.As(err, &w) || !w.LookAgainAt.Equal(reset) {
					t.Errorf("call %d error = %v; want a handler.Waiting looking again at the reset %s", i+1, err, reset)
				}
				if !errors.Is(err, ghapi.ErrRateLimited) {
					t.Errorf("call %d error = %v; want it to match ghapi.ErrRateLimited", i+1, err)
				}
			}
			if got := len(f.keys()); got != 1 {
				t.Errorf("requests sent = %q; want the refused one alone, the second held unsent until the reset", f.keys())
			}
		})
	}
}

func TestRateLimit_AGraphQLRefusalInA200HoldsTheTokenWhileAnyOther200ReachesTheCallerWhole(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	quoted := strings.Repeat("rate limit ", 10_000)
	for name, tc := range map[string]struct {
		path, body string
		held       bool
	}{
		"a spent limit":               {"/graphql", `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for installation ID 1."}]}`, true},
		"a secondary limit":           {"/graphql", `{"message":"You have exceeded a secondary rate limit."}`, true},
		"another refusal":             {"/graphql", `{"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by integration"}]}`, false},
		"a check named for a limit":   {"/graphql", `{"errors":[{"type":"UNPROCESSABLE","message":"Required status check \"rate limit\" is in progress."}]}`, false},
		"data that quotes a limit":    {"/graphql", `{"data":{"body":"` + quoted + `"}}`, false},
		"a REST answer about a limit": {widget, `{"message":"rate limit"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeGitHub{
				routes:  map[string][]reply{get(tc.path): {{0, tc.body}}},
				headers: map[string]http.Header{get(tc.path): {"Retry-After": {"30"}, "X-Ratelimit-Remaining": {"0"}}},
			}
			c := heldClient(t, f, token, func() time.Time { return now })

			resp, err := c.HTTPClient().Get(c.Base + tc.path)

			var w *handler.Waiting
			if tc.held {
				if !errors.As(err, &w) || !w.LookAgainAt.Equal(now.Add(30*time.Second)) || !errors.Is(err, ghapi.ErrRateLimited) {
					t.Errorf("the call = %v; want a rate-limit wait looking again in 30 seconds", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the call = %v; want GitHub's answer", err)
			}
			defer resp.Body.Close()
			if got, err := io.ReadAll(resp.Body); err != nil || string(got) != tc.body {
				t.Errorf("the caller read %d bytes, %v; want all %d of GitHub's answer", len(got), err, len(tc.body))
			}
		})
	}
}

func TestRateLimit_AHeldCallToCreateDeleteOrSetAVariableNamesTheHoldAndNeverReadsAsGitHubUnreachable(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	c := limitedOnce(t, &now)
	if _, err := c.ReadRepository(context.Background(), "acme/widget"); !errors.Is(err, ghapi.ErrRateLimited) {
		t.Fatalf("the first read = %v; want GitHub's rate-limit refusal, which holds the token", err)
	}

	for call, err := range map[string]error{
		"EnsureRepo":      func() error { _, err := c.EnsureRepo(context.Background(), "acme", "widget", "12345"); return err }(),
		"DeleteRepo":      c.DeleteRepo(context.Background(), "acme", "widget"),
		"SetVariable":     c.SetVariable(context.Background(), "acme/widget", "PORT", "8080"),
		"DeleteVariables": ghapi.DeleteVariables(context.Background(), c, "acme/widget", "PORT"),
	} {
		if !errors.Is(err, ghapi.ErrRateLimited) || strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "call failed") {
			t.Errorf("%s on the held token = %v; want the rate-limit hold named, never GitHub unreachable or a failed call", call, err)
		}
	}
}

func TestRateLimit_ARefusalMetWhileLookingAgainForARulesetKeepsItsResetAndSendsNothingMore(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	limited, untilReset := reply{http.StatusTooManyRequests, `{"message":"API rate limit exceeded"}`}, http.Header{"Retry-After": {"30"}}
	for _, tc := range []struct {
		name     string
		create   reply
		listings []reply
		refused  string
		requests []string
	}{
		{"the second listing is refused", empty500, []reply{listingNothing, limited}, get(listed), []string{get(widget), get(listed), post(rulesets), get(listed)}},
		{"the create is refused, which holds the second listing", limited, []reply{listingNothing}, post(rulesets), []string{get(widget), get(listed), post(rulesets)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeGitHub{
				routes:  map[string][]reply{get(widget): {{}}, get(listed): tc.listings, post(rulesets): {tc.create}},
				headers: map[string]http.Header{tc.refused: untilReset},
			}

			_, err := heldClient(t, f, token, func() time.Time { return now }).EnsureRepo(context.Background(), "acme", "widget", appID)

			var w *handler.Waiting
			if !errors.Is(err, ghapi.ErrRateLimited) || !errors.As(err, &w) || !w.LookAgainAt.Equal(now.Add(30*time.Second)) {
				t.Errorf("error = %v; want it to match ghapi.ErrRateLimited and look again at the reset", err)
			}
			if !slices.Equal(f.keys(), tc.requests) {
				t.Errorf("requests = %q; want %q", f.keys(), tc.requests)
			}
		})
	}
}

// limitedOnce is a client on a GitHub that refuses its first repository read for the rate limit until 20 seconds past now, then answers.
func limitedOnce(t *testing.T, now *time.Time) *ghapi.Client {
	route := get(widget)
	f := &fakeGitHub{
		routes: map[string][]reply{route: {
			{http.StatusForbidden, `{"message":"API rate limit exceeded"}`},
			{0, `{"full_name":"acme/widget","private":false,"default_branch":"main"}`},
		}},
		headers: map[string]http.Header{route: {"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(now.Add(20*time.Second).Unix(), 10)}}},
	}
	return heldClient(t, f, token, func() time.Time { return *now })
}

func TestRateLimit_AHeldTokenHoldsNoOtherToken(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	held := limitedOnce(t, &now)
	other := ghapi.NewClient(held.Base, "ghs_another-installation-token-123", held.HTTP)
	other.Holds = held.Holds

	_, _ = held.ReadRepository(context.Background(), "acme/widget")
	_, err := other.ReadRepository(context.Background(), "acme/widget")

	if errors.Is(err, ghapi.ErrRateLimited) {
		t.Errorf("another token's call = %v; want it sent, since GitHub limits each installation token apart", err)
	}
}

func TestRateLimit_AHeldTokenSendsItsNextCallOnceTheResetPasses(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	held := limitedOnce(t, &now)

	_, _ = held.ReadRepository(context.Background(), "acme/widget")
	now = now.Add(21 * time.Second)
	repo, err := held.ReadRepository(context.Background(), "acme/widget")

	if err != nil || repo.FullName != "acme/widget" {
		t.Errorf("the call after the reset = %+v, %v; want it sent and answered", repo, err)
	}
}

func TestRateLimit_A403ThatNamesNoRateLimitReachesTheCallerWithItsMessageAndHoldsNothing(t *testing.T) {
	route := get(widget)
	refusal := reply{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`}
	f := &fakeGitHub{routes: map[string][]reply{route: {refusal, refusal}}}
	c := heldClient(t, f, token, time.Now)

	_, first := c.ReadRepository(context.Background(), "acme/widget")
	_, second := c.ReadRepository(context.Background(), "acme/widget")

	for i, err := range []error{first, second} {
		if err == nil || errors.Is(err, ghapi.ErrRateLimited) || !strings.Contains(err.Error(), "Resource not accessible by integration") {
			t.Errorf("call %d error = %v; want GitHub's refusal with its message, not a rate-limit hold", i+1, err)
		}
	}
	if got := len(f.keys()); got != 2 {
		t.Errorf("requests sent = %q; want both, since a refusal that is no rate limit holds nothing", f.keys())
	}
}
