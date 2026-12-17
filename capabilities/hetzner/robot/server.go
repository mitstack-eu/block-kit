package robot

import (
	"context"
	"fmt"
	"strings"

	"github.com/mitstack-eu/block-kit/handler"
)

// NamePrefix starts every name a block gives a server, so a server another subscription adopted is recognised.
const NamePrefix = "mitstack-"

// Name is the name a block gives the server a subscription adopts, keeping the whole id so no other subscription's matches.
func Name(subscriptionID string) string {
	return NamePrefix + strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, strings.ToLower(subscriptionID))
}

// Adopt names a ready server name, refusing one that is cancelled, taken, absent or without a firewall before any write.
func (c *Client) Adopt(ctx context.Context, number int64, name string) (Server, error) {
	ctx = afresh(ctx)
	server, err := c.Adoptable(ctx, number, name)
	if err != nil || server.Name == name {
		return server, err
	}
	if err := c.SetServerName(ctx, number, name); err != nil {
		return server, fmt.Errorf("naming dedicated server %d %s: %w", number, name, err)
	}
	// Of two subscriptions naming one server at once only the last write's owner may go on.
	if server, err = c.GetServer(ctx, number); err != nil {
		return server, fmt.Errorf("reading dedicated server %d: %w", number, err)
	}
	if server.Name != name {
		return server, handler.Refuse("server-taken", "dedicated server %d is named %s right after this subscription named it, so another subscription adopted it", number, server.Name)
	}
	return server, nil
}

// Adoptable reads the server and makes every refusal Adopt makes before its write, writing nothing.
func (c *Client) Adoptable(ctx context.Context, number int64, name string) (Server, error) {
	server, _, err := c.adoptable(ctx, number, name)
	return server, err
}

// adoptable answers the firewall Adoptable reads too, so a caller acting on it reads it no second time.
func (c *Client) adoptable(ctx context.Context, number int64, name string) (Server, Firewall, error) {
	if !strings.HasPrefix(name, NamePrefix) {
		return Server{}, Firewall{}, fmt.Errorf("the name %q does not begin with %s", name, NamePrefix)
	}
	ctx = afresh(ctx)
	server, err := c.GetServer(ctx, number)
	switch {
	case ErrorCode(err) == "SERVER_NOT_FOUND":
		return server, Firewall{}, handler.Refuse("server-not-found", "Robot holds no server %d in this account, so there is nothing to adopt", number)
	case err != nil:
		return server, Firewall{}, fmt.Errorf("reading dedicated server %d: %w", number, err)
	case server.Cancelled:
		return server, Firewall{}, handler.Refuse("server-cancelled", "dedicated server %d is cancelled, so no block installs over it", number)
	case server.Name != name && strings.HasPrefix(server.Name, NamePrefix):
		return server, Firewall{}, handler.Refuse("server-taken", "dedicated server %d is named %s, the name of another mitstack subscription, so nothing was changed", number, server.Name)
	case server.Status != "ready":
		return server, Firewall{}, fmt.Errorf("dedicated server %d is %q in Robot, not ready yet", number, server.Status)
	}
	firewall, err := c.GetFirewall(ctx, number)
	if ErrorCode(err) == "FIREWALL_NOT_AVAILABLE" {
		return server, firewall, handler.Refuse("firewall-unavailable", "Robot offers no firewall for server %d, and a block adopts a server only behind one, so nothing was changed", number)
	} else if err != nil {
		return server, firewall, fmt.Errorf("reading the firewall of dedicated server %d: %w", number, err)
	}
	return server, firewall, nil
}

// Release clears the rescue, keys and name, and opens a firewall Robot will not disable; it spares other names' servers.
// It waits on nothing: while Robot applies another firewall change it keeps the name and answers *Settling, so a later
// call finds the server its own and finishes.
func (c *Client) Release(ctx context.Context, number int64, name string) error {
	ctx = afresh(ctx)
	server, err := c.GetServer(ctx, number)
	if ErrorCode(err) == "SERVER_NOT_FOUND" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading dedicated server %d: %w", number, err)
	}
	if server.Name != name {
		return nil
	}
	if err := c.DeactivateRescue(ctx, number); err != nil {
		return fmt.Errorf("clearing the rescue activation of dedicated server %d: %w", number, err)
	}
	if err := c.DeleteKeys(ctx, name+"-"); err != nil {
		return err
	}
	released := Firewall{Status: "active", WhitelistHOS: true, Input: []Rule{{Name: "allow all", Action: "accept"}}}
	if err := c.PutBackFirewall(ctx, number, released); err != nil {
		return fmt.Errorf("resetting the firewall of dedicated server %d: %w", number, err)
	}
	if err := c.SetServerName(ctx, number, ""); err != nil {
		return fmt.Errorf("clearing the name of dedicated server %d: %w", number, err)
	}
	return nil
}
