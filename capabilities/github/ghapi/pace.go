package ghapi

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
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

func (p *ContentPace) wait(ctx context.Context, base, token string) error {
	key := paceKey{base: base, token: callhold.KeyOf(token)}
	slot, delay := p.book(key)
	if delay <= 0 {
		return nil
	}
	// A wait the deadline would cut short spends the call's remaining time and sends nothing.
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(slot) {
		p.unbook(key, slot)
		return &turnPastDeadline{delay: delay, slot: slot}
	}
	if err := p.sleep(ctx, delay); err != nil {
		p.unbook(key, slot)
		return fmt.Errorf("waiting %v to keep within GitHub's %d content-creating requests a minute: %w", delay, contentPerWindow, err)
	}
	return nil
}

// turnPastDeadline is a request whose turn falls after its call's deadline. It waits the block's step until that turn with a redrive, so a subscribe is sent again and its commit runs again, and it matches context.DeadlineExceeded.
type turnPastDeadline struct {
	delay time.Duration
	slot  time.Time
}

func (e *turnPastDeadline) Error() string {
	return fmt.Sprintf("GitHub's %d content-creating requests a minute allow the next in %v, after the call's deadline", contentPerWindow, e.delay)
}

func (e *turnPastDeadline) Unwrap() error {
	return &handler.Waiting{Detail: e.Error(), Redrive: true, LookAgainAt: e.slot}
}

func (e *turnPastDeadline) Is(target error) bool { return target == context.DeadlineExceeded }

// book drops the key's bookings a whole window old and books the next request a whole window after the booking contentPerWindow places back, so no window holds more than contentPerWindow.
func (p *ContentPace) book(key paceKey) (slot time.Time, delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.forgetQuietKeys(now)
	sent := p.sent[key]
	for len(sent) > 0 && !sent[0].Add(contentWindow).After(now) {
		sent = sent[1:]
	}
	slot = now
	if len(sent) >= contentPerWindow {
		slot = later(now, sent[len(sent)-contentPerWindow].Add(contentWindow))
	}
	p.sent[key] = append(sent, slot)
	return slot, slot.Sub(now)
}

// unbook gives back the slot of a request that never went out, so it holds back no later request.
func (p *ContentPace) unbook(key paceKey, slot time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sent := p.sent[key]
	if i := slices.IndexFunc(sent, slot.Equal); i >= 0 {
		sent = slices.Delete(sent, i, i+1)
	}
	if len(sent) == 0 {
		delete(p.sent, key)
		return
	}
	p.sent[key] = sent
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
