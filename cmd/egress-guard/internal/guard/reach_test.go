// The guard follows the reach route's held fetch, applying each changed set and closing every tunnel to a host it removed.
package guard_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/cmd/egress-guard/internal/guard"
)

const (
	subscription = "sub_example0123"
	caller       = "egress-guard-0"
	reachToken   = "reach-token-example"
)

// reachRoute stands in for the platform's reach route: it answers each fetch with the next reply queued, and holds the fetch until one is.
type reachRoute struct {
	server  *httptest.Server
	replies chan reply
	asked   chan fetch
}

// reply is one answer of the stand-in route, a 200 carrying job unless status names another, with its last cut bytes left off.
type reply struct {
	status, cut int
	retryAfter  string
	job         guard.Job
}

type fetch struct {
	url.Values
	at time.Time
}

func newReachRoute(t *testing.T) *reachRoute {
	t.Helper()
	route := &reachRoute{replies: make(chan reply, 4), asked: make(chan fetch, 8)}
	route.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/reach/"+subscription || r.Header.Get("Authorization") != "Bearer "+reachToken {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		route.asked <- fetch{r.URL.Query(), time.Now()}
		select {
		case next := <-route.replies:
			w.Header().Set("Retry-After", next.retryAfter)
			w.WriteHeader(max(next.status, http.StatusOK))
			body, _ := json.Marshal(next.job)
			_, _ = w.Write(body[:len(body)-next.cut])
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(route.server.Close)
	return route
}

func (route *reachRoute) nextFetch(t *testing.T) fetch {
	t.Helper()
	return within(t, route.asked, "the guard sent no fetch the stand-in route accepts; want it to ask again with the subscription's path and its token")
}

// follow runs Follow with token in its token file until the test ends, and returns what Follow returned before then.
func follow(t *testing.T, r *rig, route *reachRoute, token string) <-chan error {
	t.Helper()
	tokenFile := filepath.Join(t.TempDir(), "reach-token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- r.guard.Follow(ctx, guard.ReachRoute{Origin: route.server.URL, Subscription: subscription,
			Caller: caller, TokenFile: tokenFile, Client: route.server.Client()})
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		if err, open := <-done; open && !errors.Is(err, context.Canceled) {
			t.Errorf("Follow returned %v once its context ended; want context.Canceled", err)
		}
	})
	return done
}

func TestFollow_AppliesAChangedSetAndClosesEveryTunnelToAHostItRemoved(t *testing.T) {
	c, r, route := newCluster(t), newRig(t), newReachRoute(t)
	both := job(c, "both", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com", "old.example.net")})
	trimmed := job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
	route.replies <- reply{job: both}
	follow(t, r, route, reachToken)
	first := route.nextFetch(t)
	held := route.nextFetch(t)
	old := r.vendors["203.0.113.11:443"]
	client := tls.Client(r.open(t, c, "old.example.net:443"), &tls.Config{ServerName: "old.example.net", RootCAs: old.roots, MinVersion: tls.VersionTLS12})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS through the tunnel to old.example.net: %v", err)
	}

	route.replies <- reply{job: trimmed}

	if _, err := client.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("reading the open tunnel to old.example.net answered %v; want it closed once the set removed the host", err)
	}
	again := route.nextFetch(t)
	if first.Get("after") != "" || first.Get("caller") != caller || held.Get("after") != both.Version || again.Get("after") != trimmed.Version {
		t.Fatalf("the guard asked after %q, %q, %q as %q; want none, then each version it applied, as %q",
			first.Get("after"), held.Get("after"), again.Get("after"), first.Get("caller"), caller)
	}
	refused, _ := r.ask(t, http.MethodConnect, "old.example.net:443", c.bearerA(t))
	kept, _ := r.ask(t, http.MethodConnect, "api.example.com:443", c.bearerA(t))
	if refused.StatusCode != http.StatusProxyAuthRequired || kept.StatusCode != http.StatusOK {
		t.Fatalf("under the changed set old.example.net answered %s and api.example.com %s; want 407 and 200", refused.Status, kept.Status)
	}
}

func TestFollow_EndsOnARefusedTokenOrAGoneSubscriptionSoARestartReadsItsTokenAfresh(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone} {
		r, route := newRig(t), newReachRoute(t)
		route.replies <- reply{status: status}

		stalled := fmt.Sprintf("Follow kept retrying after a %d; want it to end so the guard restarts", status)
		if err := within(t, follow(t, r, route, reachToken), stalled); err == nil || !strings.Contains(err.Error(), http.StatusText(status)) {
			t.Fatalf("Follow returned %v; want an error naming the %d the route answered", err, status)
		}
	}
}

func TestFollow_RefusesARouteWhoseAddressItCannotTrust(t *testing.T) {
	g := newRig(t).guard
	for want, route := range map[string]guard.ReachRoute{
		"is no https origin":           {Origin: "http://platform.example", Subscription: subscription},
		"names no single path segment": {Origin: "https://platform.example", Subscription: "sub_example0123/../other"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := g.Follow(ctx, route); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Follow(%+v) = %v; want it refused at once, since the route %s", route, err, want)
		}
	}
}

func TestFollow_GivesUpAFetchHeldPastItsLimitAndAsksAgain(t *testing.T) {
	guard.SetFetchLimit(t, 100*time.Millisecond)
	r, route := newRig(t), newReachRoute(t)
	follow(t, r, route, reachToken)

	route.nextFetch(t)
	route.nextFetch(t)
}

func TestFollow_WaitsBeforeAskingAgainWhenTheRouteRepeatsTheVersionAtOnce(t *testing.T) {
	c, r, route := newCluster(t), newRig(t), newReachRoute(t)
	for range 3 {
		route.replies <- reply{job: twoBlocks(c)}
	}
	follow(t, r, route, reachToken)

	route.nextFetch(t)
	second, third := route.nextFetch(t), route.nextFetch(t)

	if gap := third.at.Sub(second.at); gap < guard.FirstBackoff/2 || strings.Count(r.log.String(), "egress guard applied a set") != 1 {
		t.Fatalf("the guard asked again %s after an unchanged answer and logged %q; want at least %s and one set applied", gap, r.log.String(), guard.FirstBackoff/2)
	}
}

func TestFollow_LogsAnAnswerItCannotUseAppliesNothingAndRetries(t *testing.T) {
	c := newCluster(t)
	noVersion := twoBlocks(c)
	noVersion.Version = ""
	cases := []struct {
		name, token, want string
		replies           []reply
	}{
		{"a token file holding only blanks is never sent", " ", "holds no token", nil},
		{"a refusal carrying a set", reachToken, "503", []reply{{status: http.StatusServiceUnavailable, job: twoBlocks(c)}}},
		{"an answer naming no version", reachToken, "names no version", []reply{{job: noVersion}}},
		{"an answer cut off after its version", reachToken, "cannot be read", []reply{{job: twoBlocks(c), cut: 10}}},
		{"a Retry-After past the longest backoff waits the longest backoff", reachToken, `"retry_in":"30s"`, []reply{{status: http.StatusServiceUnavailable, retryAfter: "99999"}}},
		{"a second failure in a row waits twice the first backoff", reachToken, `"retry_in":"2s"`, []reply{{status: http.StatusServiceUnavailable}, {status: http.StatusServiceUnavailable}}},
		{"a Retry-After that is no number of seconds is named", reachToken, "soon", []reply{{status: http.StatusServiceUnavailable, retryAfter: "soon"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, route := newRig(t), newReachRoute(t)
			for _, next := range tc.replies {
				route.replies <- next
			}

			follow(t, r, route, tc.token)

			awaitEither(t, tc.want, r.log, newSyncBuffer())
			resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", c.bearerA(t))
			if resp.StatusCode != http.StatusProxyAuthRequired {
				t.Fatalf("CONNECT answered %s; want 407, since no set was applied", resp.Status)
			}
			if got, want := r.refusals(t), map[string]float64{"no_set": 1}; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("the guard counted the refusals %v; want %v", got, want)
			}
		})
	}
}

func TestFollow_KeepsTheWorkingKeySetWhenAFetchedOneFailsItsCheckAndAsksAgainAfterABackoff(t *testing.T) {
	c, r, route := newCluster(t), newRig(t), newReachRoute(t)
	working := twoBlocks(c)
	broken := job(c, "broken keys", working.Blocks...)
	broken.Keys = json.RawMessage(`{"keys":[{"kty":"RSA","kid":"k"}]}`)
	route.replies <- reply{job: working}
	follow(t, r, route, reachToken)
	route.nextFetch(t)
	route.nextFetch(t)

	sent := time.Now()
	route.replies <- reply{job: broken}
	again := route.nextFetch(t)
	route.replies <- reply{job: broken}
	third := route.nextFetch(t)

	var failures []logged
	for _, line := range logLines(t, r.log) {
		if line.Level == "error" && strings.Contains(line.Error, "cannot be used") && line.Version == broken.Version {
			failures = append(failures, line)
		}
	}
	if len(failures) != 2 || strings.Count(r.log.String(), "egress guard applied a set") != 1 {
		t.Fatalf("the guard logged %q; want two errors naming the key set that cannot be used and its version %s, with one set applied", r.log.String(), broken.Version)
	}
	if again.Get("after") != "" || third.Get("after") != "" {
		t.Fatalf("the guard asked after %q, then %q; want no after, so the route answers its current set at once", again.Get("after"), third.Get("after"))
	}
	if first, second := again.at.Sub(sent), third.at.Sub(again.at); first < guard.FirstBackoff || second < 2*guard.FirstBackoff {
		t.Fatalf("the guard asked again %s, then %s after each set it refused; want at least %s, then %s", first, second, guard.FirstBackoff, 2*guard.FirstBackoff)
	}
	r.open(t, c, "api.example.com:443")

	route.replies <- reply{job: working}
	good := route.nextFetch(t)
	route.replies <- reply{job: broken}
	if gap := route.nextFetch(t).at.Sub(good.at); gap < guard.FirstBackoff || gap >= 2*guard.FirstBackoff {
		t.Fatalf("the guard asked again %s after a set it refused following a good one; want the backoff reset to %s", gap, guard.FirstBackoff)
	}
}

func TestFollow_AppliesInFullTheSetItHeldOnceTheRouteServesItAgainAfterARefusedSet(t *testing.T) {
	c, r, route := newCluster(t), newRig(t), newReachRoute(t)
	working := twoBlocks(c)
	broken := job(c, "broken keys", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
	broken.Keys = json.RawMessage(`{"keys":[{"kty":"RSA","kid":"k"}]}`)
	route.replies <- reply{job: working}
	follow(t, r, route, reachToken)
	route.nextFetch(t)
	route.nextFetch(t)

	route.replies <- reply{job: broken}
	route.nextFetch(t)
	route.replies <- reply{job: working}
	held := route.nextFetch(t)

	if held.Get("after") != working.Version {
		t.Fatalf("the guard asked after %q once it applied the set again; want its version %s, so the route holds the fetch", held.Get("after"), working.Version)
	}
	r.open(t, c, "old.example.net:443")
}

func TestFollow_RefusesEveryTunnelOnceItsNewestGoodAnswerIsOlderThanTheMaxAgeThoughTheRouteServesARefusedSet(t *testing.T) {
	const maxAge = 2 * time.Minute
	c, r, route := newCluster(t), newRig(t, func(o *guard.Options) { o.MaxSetAge = maxAge }), newReachRoute(t)
	working := twoBlocks(c)
	broken := job(c, "broken keys", working.Blocks...)
	broken.Keys = json.RawMessage(`{"keys":[{"kty":"RSA","kid":"k"}]}`)
	route.replies <- reply{job: working}
	follow(t, r, route, reachToken)
	route.nextFetch(t)
	route.nextFetch(t)

	r.elapsed.Store(int64(maxAge / 2))
	route.replies <- reply{job: broken}
	route.nextFetch(t)
	r.elapsed.Store(int64(maxAge + time.Second))

	stale, _ := r.ask(t, http.MethodConnect, "api.example.com:443", c.bearerA(t))
	if got, want := r.refusals(t), map[string]float64{"stale_set": 1}; stale.StatusCode != http.StatusProxyAuthRequired || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("a set last answered well 2m1s ago, refused once since, answered CONNECT %s and counted %v; want 407 and %v", stale.Status, got, want)
	}
}

func TestFollow_RefusesEveryTunnelOnceItsNewestAnswerIsOlderThanTheMaxAgeUntilAGoodFetch(t *testing.T) {
	const maxAge = 2 * time.Minute
	c, r, route := newCluster(t), newRig(t, func(o *guard.Options) { o.MaxSetAge = maxAge }), newReachRoute(t)
	route.replies <- reply{job: twoBlocks(c)}
	follow(t, r, route, reachToken)
	route.nextFetch(t)
	route.nextFetch(t)

	r.elapsed.Store(int64(maxAge - time.Second))
	r.open(t, c, "api.example.com:443")

	route.replies <- reply{status: http.StatusServiceUnavailable}
	route.nextFetch(t)
	r.elapsed.Store(int64(maxAge + time.Second))
	stale, _ := r.ask(t, http.MethodConnect, "api.example.com:443", c.bearerA(t))
	if logged := r.log.String(); stale.StatusCode != http.StatusProxyAuthRequired || !strings.Contains(logged, "2m1s old") || !strings.Contains(logged, "maximum age of 2m0s") {
		t.Fatalf("a set answered 2m1s ago answered CONNECT %s and logged %q; want 407 and a refusal naming its age 2m1s and the maximum age 2m0s", stale.Status, logged)
	}
	if got, want := r.refusals(t), map[string]float64{"stale_set": 1}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the guard counted the refusals %v; want %v", got, want)
	}

	route.replies <- reply{job: twoBlocks(c)}
	route.nextFetch(t)
	r.open(t, c, "api.example.com:443")
}
