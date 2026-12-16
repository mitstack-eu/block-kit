package platformstandin

import "context"

// SetDelivery stands in for copying, starting and reaching the stand-in on its server, so a test stops before SSH.
func SetDelivery(c *Config, deliver func(ctx context.Context, address string) error) {
	c.deliver = func(ctx context.Context, h host) error { return deliver(ctx, h.address) }
}
