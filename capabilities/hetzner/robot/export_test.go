package robot

import (
	"context"
	"net/http"
	"time"
)

func (c *Client) SetFirewallSettleTimeout(d time.Duration) { c.firewallSettleTimeout = d }

func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

func (c *Client) StartCouple(ctx context.Context, name string, number int64) error {
	return c.startCouple(ctx, name, number)
}

func (c *Client) Wait(ctx context.Context, what string, done func() (bool, error)) error {
	return c.wait(ctx, what, done)
}
