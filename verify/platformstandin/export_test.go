package platformstandin

import "context"

func SetDelivery(c *Config, deliver func(ctx context.Context, address string) error) {
	c.deliver = func(ctx context.Context, h host) error { return deliver(ctx, h.address) }
}
