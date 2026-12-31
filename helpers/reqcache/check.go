package reqcache

import (
	"context"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
)

// keptFor frees the lists of a removed subscription, which has no next check, and a check that takes longer reads again.
const keptFor = 5 * time.Minute

// Checks holds what one health check of each subscription read, the one that asked last; its zero value is ready to use, and an operator holds one for as long as it runs.
type Checks struct {
	mu     sync.Mutex
	newest map[string]check
}

type check struct {
	id    string
	reads *scope
}

type checkKey struct {
	checks *Checks
	key    any
}

// PerCheck shares one read of key among the requests of ctx's health check for up to keptFor, remembers a success only and hands each caller the same value, which none may change; in any other request it is Viewed, and ends what the subscription's check kept, since that request may write.
func PerCheck[T any](ctx context.Context, checks *Checks, key any, read func() (T, error)) (T, error) {
	env, _ := events.EnvelopeFrom(ctx)
	reads := checks.of(env.SubscriptionID, env.CheckID)
	if reads == nil {
		return Viewed(ctx, checkKey{checks, key}, read)
	}
	return share(ctx, reads, key, read)
}

func (c *Checks) of(subscription, id string) *scope {
	c.mu.Lock()
	defer c.mu.Unlock()
	if subscription == "" || id == "" {
		delete(c.newest, subscription)
		return nil
	}
	if kept, ok := c.newest[subscription]; ok && kept.id == id {
		return kept.reads
	}
	if c.newest == nil {
		c.newest = map[string]check{}
	}
	reads := &scope{answers: map[any]*answer{}}
	c.newest[subscription] = check{id: id, reads: reads}
	time.AfterFunc(keptFor, func() { c.end(subscription, reads) })
	return reads
}

func (c *Checks) end(subscription string, reads *scope) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.newest[subscription].reads == reads {
		delete(c.newest, subscription)
	}
}
