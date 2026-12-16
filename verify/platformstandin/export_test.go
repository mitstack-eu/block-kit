package platformstandin

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func CertificateStep(ctx context.Context, limit time.Duration, name string, call func(context.Context) error) error {
	return certificateOrder{limit: limit, logf: func(string, ...any) {}}.step(ctx, name, call)
}

func SetCutLimit(s *Scratch, limit time.Duration) { s.cutLimit = limit }

func SetCloseLimit(s *Scratch, limit time.Duration) { s.closeLimit = limit }

func SetStrace(t testing.TB, path string) {
	before := stracePath
	stracePath = path
	t.Cleanup(func() { stracePath = before })
}

func SetCaptureLimits(t testing.TB, attach, detach time.Duration) {
	beforeAttach, beforeDetach := attachLimit, detachLimit
	attachLimit, detachLimit = attach, detach
	t.Cleanup(func() { attachLimit, detachLimit = beforeAttach, beforeDetach })
}

func SetDelivery(c *Config, deliver func(ctx context.Context, address, authorizedKey string) error) {
	c.deliver = func(ctx context.Context, h host) error {
		return deliver(ctx, h.address, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(h.signer.PublicKey()))))
	}
}
