// The guard's own checks refuse a value Smokescreen could hand them that a request through the proxy never builds.
package guard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stripe/goproxy"
	"github.com/stripe/smokescreen/pkg/smokescreen"
	acl "github.com/stripe/smokescreen/pkg/smokescreen/acl/v1"
)

const FirstBackoff = firstBackoff

// SetFetchLimit bounds each fetch of the reach route by limit until the test ends.
func SetFetchLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	before := fetchLimit
	fetchLimit = limit
	t.Cleanup(func() { fetchLimit = before })
}

func TestChecks_RefuseAnUnreadableHostAnUnverifiedTokenAndADialWithNoTunnelHostCountingOnlyThoseDials(t *testing.T) {
	g, err := New(Options{Log: io.Discard, MaxSetAge: time.Hour, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("dialled") }})
	if err != nil {
		t.Fatal(err)
	}
	g.held.Store(&heldSet{blockOf: map[string]string{"": "first-block"}, reaches: map[string]map[hostPort]bool{"first-block": {{"", 0}: true}}})
	dial := func(decision *smokescreen.ACLDecision) error {
		ctx := context.WithValue(t.Context(), goproxy.ProxyContextKey, &goproxy.ProxyCtx{UserData: &smokescreen.SmokescreenContext{Decision: decision}})
		_, err := g.dialGated(ctx, "tcp", "203.0.113.10:443", time.Second)
		return err
	}
	_, noProxy := g.dialGated(t.Context(), "tcp", "203.0.113.10:443", time.Second)
	decision, _ := decider{g}.Decide(acl.DecideArgs{Service: "first-block", Req: &http.Request{Method: http.MethodConnect, Host: "no-port"}})
	_, unverified := g.roleFromRequest(&http.Request{Header: http.Header{"Proxy-Authorization": {"Bearer not-a-token"}}})
	for name, check := range map[string]struct{ got, want string }{
		"Decide on a host with no port":          {decision.Reason, "names no host and port"},
		"roleFromRequest on an unverified token": {fmt.Sprint(unverified), "not a compact JWS"},
		"a dial with no proxy context":           {fmt.Sprint(noProxy), "no proxy context"},
		"a dial with no decision":                {fmt.Sprint(dial(nil)), "no Smokescreen decision"},
		"a dial whose tunnel host has no port":   {fmt.Sprint(dial(&smokescreen.ACLDecision{OutboundHost: "no-port"})), "cannot be read"},
		"a dial that fails upstream":             {fmt.Sprint(dial(&smokescreen.ACLDecision{OutboundHost: "api.example.com:443"})), "dialled"},
	} {
		if !strings.Contains(check.got, check.want) {
			t.Errorf("%s answered %q; want it refused, naming %q", name, check.got, check.want)
		}
	}

	families, err := g.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	counted := map[string]float64{}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if value := metric.GetCounter().GetValue(); value > 0 {
					counted[label.GetValue()] += value
				}
			}
		}
	}
	if want := map[string]float64{"tunnel_host_unknown": 3}; fmt.Sprint(counted) != fmt.Sprint(want) {
		t.Fatalf("the guard counted the refusals %v; want %v, and no count for the dial that failed upstream", counted, want)
	}
}
