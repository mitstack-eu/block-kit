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

// reachRoute stands in for the platform's reach route: it answers each fetch with the next job, holding a fetch whose after already names the job it would send.
type reachRoute struct {
	server  *httptest.Server
	jobs    chan guard.Job
	asked   chan url.Values
	refused chan string
}

func newReachRoute(t *testing.T) *reachRoute {
	t.Helper()
	route := &reachRoute{jobs: make(chan guard.Job, 4), asked: make(chan url.Values, 8), refused: make(chan string, 8)}
	route.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/reach/"+subscription || r.Header.Get("Authorization") != "Bearer "+reachToken {
			route.refused <- r.URL.Path
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		route.asked <- r.URL.Query()
		select {
		case next := <-route.jobs:
			_ = json.NewEncoder(w).Encode(next)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(route.server.Close)
	return route
}

func (route *reachRoute) nextFetch(t *testing.T) url.Values {
	t.Helper()
	select {
	case query := <-route.asked:
		return query
	case path := <-route.refused:
		t.Fatalf("the stand-in route refused a fetch of %s; want the subscription's path and the guard's token", path)
	case <-time.After(waitLimit):
		t.Fatal("the guard sent no fetch; want it to ask again once it applied a set")
	}
	return nil
}

func follow(t *testing.T, r *rig, route *reachRoute) {
	t.Helper()
	tokenFile := filepath.Join(t.TempDir(), "reach-token")
	if err := os.WriteFile(tokenFile, []byte(reachToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- r.guard.Follow(ctx, guard.ReachRoute{Origin: route.server.URL, Subscription: subscription,
			Caller: caller, TokenFile: tokenFile, Client: route.server.Client()})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Follow returned %v once its context ended; want context.Canceled", err)
		}
	})
}

func TestFollow_AppliesAChangedSetAndClosesEveryTunnelToAHostItRemoved(t *testing.T) {
	c, r, route := newCluster(t), newRig(t), newReachRoute(t)
	both := job(c, "both", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com", "old.example.net")})
	trimmed := job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
	route.jobs <- both
	follow(t, r, route)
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

	route.jobs <- trimmed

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

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
