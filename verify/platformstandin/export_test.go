package platformstandin

import (
	"context"
	"strings"

	"golang.org/x/crypto/ssh"
)

func SetDelivery(c *Config, deliver func(ctx context.Context, address, authorizedKey string) error) {
	c.deliver = func(ctx context.Context, h host) error {
		return deliver(ctx, h.address, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(h.signer.PublicKey()))))
	}
}
