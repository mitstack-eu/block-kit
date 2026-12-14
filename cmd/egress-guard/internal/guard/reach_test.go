// The guard follows the reach route's held fetch, applying each changed set and closing every tunnel to a host it removed.
package guard_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/cmd/egress-guard/internal/guard"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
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
	refused chan string
}

// reply is one answer of the stand-in route, a 200 carrying job unless status names another.
type reply struct {
	status     int
	retryAfter string
	job        guard.Job
}

type fetch struct {
	url.Values
	at time.Time
}

func newReachRoute(t *testing.T) *reachRoute {
	t.Helper()
	route := &reachRoute{replies: make(chan reply, 4), asked: make(chan fetch, 8), refused: make(chan string, 8)}
	route.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/reach/"+subscription || r.Header.Get("Authorization") != "Bearer "+reachToken {
			route.refused <- r.URL.Path
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		route.asked <- fetch{r.URL.Query(), time.Now()}
		select {
		case next := <-route.replies:
			w.Header().Set("Retry-After", next.retryAfter)
			w.WriteHeader(max(next.status, http.StatusOK))
			_ = json.NewEncoder(w).Encode(next.job)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(route.server.Close)
	return route
}

func (route *reachRoute) nextFetch(t *testing.T) fetch {
	t.Helper()
	select {
	case asked := <-route.asked:
		return asked
	case path := <-route.refused:
		t.Fatalf("the stand-in route refused a fetch of %s; want the subscription's path and the guard's token", path)
	case <-time.After(waitLimit):
		t.Fatal("the guard sent no fetch; want it to ask again")
	}
	return fetch{}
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
	resp, conn := r.ask(t, http.MethodConnect, "old.example.net:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("under the first set CONNECT old.example.net:443 answered %s; want 200", resp.Status)
	}
	client := tls.Client(conn, &tls.Config{ServerName: "old.example.net", RootCAs: old.roots, MinVersion: tls.VersionTLS12})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS through the tunnel to old.example.net: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(waitLimit))

	route.replies <- reply{job: trimmed}

	if _, err := client.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("reading the open tunnel to old.example.net answered %v; want it closed once the set removed the host", err)
	}
	again := route.nextFetch(t)
	if first.Get("after") != "" || first.Get("caller") != caller || held.Get("after") != both.Version || again.Get("after") != trimmed.Version {
		t.Fatalf("the guard asked after %q, %q, %q as %q; want none, then each version it applied, as %q",
			first.Get("after"), held.Get("after"), again.Get("after"), first.Get("caller"), caller)
	}
	refused, _ := r.ask(t, http.MethodConnect, "old.example.net:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))
	kept, _ := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))
	if refused.StatusCode != http.StatusProxyAuthRequired || kept.StatusCode != http.StatusOK {
		t.Fatalf("under the changed set old.example.net answered %s and api.example.com %s; want 407 and 200", refused.Status, kept.Status)
	}
}

func TestFollow_EndsOnATokenTheRouteRefusesSoARestartReadsItAfresh(t *testing.T) {
	r, route := newRig(t), newReachRoute(t)

	done := follow(t, r, route, "a-revoked-token")

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("Follow returned %v; want an error naming the 401 the route answered", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("Follow kept retrying a token the route refused; want it to end so the guard restarts")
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
		{"a Retry-After past the longest backoff waits the longest backoff", reachToken, `"retry_in":"30s"`, []reply{{status: http.StatusServiceUnavailable, retryAfter: "99999"}}},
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
			resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))
			if resp.StatusCode != http.StatusProxyAuthRequired {
				t.Fatalf("CONNECT answered %s; want 407, since no set was applied", resp.Status)
			}
		})
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
