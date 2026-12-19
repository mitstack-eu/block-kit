package ghapi

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

// GitHub publishes a limit of contentPerWindow content-creating requests in each contentWindow without naming the endpoints it counts, so every create-blob, create-tree and create-commit request counts as one.
const (
	contentPerWindow = 80
	contentWindow    = time.Minute
)

// ContentPace keeps the content-creating requests each token sends to one API base at or under GitHub's published limit, holding back each request that would pass it.
type ContentPace struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error

	mu   sync.Mutex
	sent map[paceKey][]time.Time
}

type paceKey struct {
	base  string
	token callhold.Key
}

// NewContentPace paces by the clock now and waits with sleep, which returns ctx's error when ctx ends first.
func NewContentPace(now func() time.Time, sleep func(context.Context, time.Duration) error) *ContentPace {
	return &ContentPace{now: now, sleep: sleep, sent: map[paceKey][]time.Time{}}
}

// processPace paces every client that names no pace of its own, so all the clients a process holds on one token share one count.
var processPace = NewContentPace(time.Now, sleepFor)

func (c *Client) pace() *ContentPace {
	if c.Pace != nil {
		return c.Pace
	}
	return processPace
}

// wait books the next moment the token's window allows a content-creating request and sleeps until then.
func (p *ContentPace) wait(ctx context.Context, base, token string) error {
	delay := p.book(paceKey{base: base, token: callhold.KeyOf(token)})
	if delay <= 0 {
		return nil
	}
	if err := p.sleep(ctx, delay); err != nil {
		return fmt.Errorf("waiting %v to keep within GitHub's %d content-creating requests a minute: %w", delay, contentPerWindow, err)
	}
	return nil
}

// book keeps the times of the key's last contentPerWindow requests, booked in order, so the next falls a whole window after the oldest of them.
func (p *ContentPace) book(key paceKey) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.forgetQuietKeys(now)
	sent := p.sent[key]
	slot := now
	if len(sent) == contentPerWindow {
		slot = later(now, sent[0].Add(contentWindow))
		sent = sent[1:]
	}
	p.sent[key] = append(sent, slot)
	return slot.Sub(now)
}

// forgetQuietKeys drops each key whose newest request is a whole window old, so a process that sees tokens rotate keeps no count for a spent one.
func (p *ContentPace) forgetQuietKeys(now time.Time) {
	for key, sent := range p.sent {
		if !sent[len(sent)-1].Add(contentWindow).After(now) {
			delete(p.sent, key)
		}
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func sleepFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
