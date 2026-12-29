package sender

import (
	"cmp"
	"net/http"
	"sync"
	"time"
)

// longestIdle bounds a connection replaced while a request still used it, which only its idle timeout closes, for a transport that names none.
const longestIdle = 90 * time.Second

type connections struct {
	clock    Clock
	mu       sync.Mutex
	client   *http.Client
	failed   bool
	replaced time.Time
}

func ownConnections(given *http.Client, clock Clock) *connections {
	client := *given
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	return &connections{clock: clock, client: withNewConnections(&client)}
}

func withNewConnections(client *http.Client) *http.Client {
	next := *client
	if given, ok := client.Transport.(*http.Transport); ok {
		own := given.Clone()
		own.IdleConnTimeout = cmp.Or(own.IdleConnTimeout, longestIdle)
		// A clone may keep a caller's own HTTP/2 hook, which reaches the caller's connections, or lose the HTTP/2 net/http chose by itself.
		if _, http2 := given.TLSNextProto["h2"]; http2 {
			own.TLSNextProto, own.ForceAttemptHTTP2 = nil, true
		}
		next.Transport = own
	}
	return &next
}

// current answers the client for the next request, over new connections once one over these has failed; a request in flight ends over the connection it has, which closing idle connections alone would leave open to the next request in HTTP/2.
func (c *connections) current() *http.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Events can fail one right after another, so a replacement comes no sooner than this after the last, and a request sent before then goes out over the connections that failed.
	if now := c.clock.Now(); c.failed && now.Sub(c.replaced) >= FirstBackOff {
		failed := c.client
		c.client, c.failed, c.replaced = withNewConnections(failed), false, now
		closeIdle(failed)
	}
	return c.client
}

func (c *connections) fail(client *http.Client) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed = c.failed || c.client == client
}

func (c *connections) close() { closeIdle(c.current()) }

func closeIdle(client *http.Client) {
	if own, ok := client.Transport.(*http.Transport); ok {
		own.CloseIdleConnections()
	}
}
