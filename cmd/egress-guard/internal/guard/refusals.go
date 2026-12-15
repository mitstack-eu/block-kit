package guard

import (
	"context"
	"net/http"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/stripe/smokescreen/pkg/smokescreen"
)

const (
	reasonNoSet             = "no_set"
	reasonNoToken           = "no_token"
	reasonTokenRefused      = "token_refused"
	reasonAccountUnmapped   = "account_unmapped"
	reasonNotConnect        = "not_connect"
	reasonOnwardProxy       = "onward_proxy"
	reasonNoHostPort        = "no_host_port"
	reasonStaleSet          = "stale_set"
	reasonHostNotReached    = "host_not_reached"
	reasonAddressRefused    = "address_refused"
	reasonRequestUnreadable = "request_unreadable"
	reasonHelloRefused      = "hello_refused"
	reasonHelloTimeout      = "hello_timeout"
	reasonTunnelHostUnknown = "tunnel_host_unknown"
)

type verdictKey struct{}

// verdict carries a request's counted reason to Smokescreen's refusal handler, whose own context holds only a free-text reason.
type verdict struct{ reason string }

func newRefusedTunnels() (*prometheus.CounterVec, *prometheus.Registry) {
	refused := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: egressnames.RefusedTunnelsMetric,
		Help: "Tunnels the egress guard refused, by the reason it refused them.",
	}, []string{egressnames.RefusedTunnelsReasonLabel})
	registry := prometheus.NewRegistry()
	registry.MustRegister(refused)
	return refused, registry
}

func (g *Guard) Metrics() http.Handler {
	return promhttp.HandlerFor(g.registry, promhttp.HandlerOpts{ErrorLog: g.ErrorLog("metrics")})
}

func (g *Guard) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), verdictKey{}, &verdict{})))
	})
}

func note(req *http.Request, reason string) {
	if req == nil {
		return
	}
	if v, ok := req.Context().Value(verdictKey{}).(*verdict); ok {
		v.reason = reason
	}
}

// A 407 that no check of the guard noted is one Smokescreen made reading the request.
func (g *Guard) countRejection(_ *smokescreen.SmokescreenContext, resp *http.Response) {
	if resp.StatusCode != http.StatusProxyAuthRequired {
		return
	}
	reason := reasonRequestUnreadable
	if resp.Request != nil {
		if v, ok := resp.Request.Context().Value(verdictKey{}).(*verdict); ok && v.reason != "" {
			reason = v.reason
		}
	}
	g.countRefusal(reason)
}

func (g *Guard) countRefusal(reason string) { g.refused.WithLabelValues(reason).Inc() }
