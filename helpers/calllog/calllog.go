// Package calllog writes one log line for each outbound HTTP call a kit client makes, naming its subscription, resource, check, method, host, route, answer, milliseconds and the response's RateLimit-Remaining figure, and never a query, any other header value or a body.
package calllog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const (
	idSegment = "{id}"
	unnamed   = "-"
)

var (
	wordSegment = regexp.MustCompile(`^(?:[a-z]+(?:[-_][a-z]+)*|v[0-9]+)$`)
	hostLabel   = regexp.MustCompile(`^(?:[a-z]+(?:-[a-z]+)*|[0-9]+)$`)
)

type contextKey int

const (
	subscriptionKey contextKey = iota
	resourceKey
	checkIDKey
)

// WithSubscription returns ctx carrying the subscription each call made under it names.
func WithSubscription(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, subscriptionKey, id)
}

// WithResource returns ctx carrying the resource each call made under it names.
func WithResource(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, resourceKey, name)
}

// WithCheckID returns ctx carrying the check id each call made under it names.
func WithCheckID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, checkIDKey, id)
}

func carried(ctx context.Context, key contextKey) string {
	v, _ := ctx.Value(key).(string)
	return v
}

// fieldFormat writes an empty field as unnamed, so a reader that splits a line on spaces finds a value in every field.
func fieldFormat(secrets []string) func(string) string {
	return func(v string) string { return safe.LogSafe(cmp.Or(v, unnamed), secrets...) }
}

type Line struct {
	Subscription, Resource, CheckID, Method, Host, Route, Answer string
	// RateLimitRemaining is the response's RateLimit-Remaining header, set only when it reads as a whole number.
	RateLimitRemaining string
	Took               time.Duration
}

// Format renders the line with each field made safe to log and every secret scrubbed.
func (l Line) Format(secrets ...string) string {
	field := fieldFormat(secrets)
	line := fmt.Sprintf("calllog: subscription=%s resource=%s check=%s method=%s host=%s route=%s answer=%s ms=%d",
		field(l.Subscription), field(l.Resource), field(l.CheckID), field(l.Method), field(l.Host), field(l.Route), field(l.Answer), l.Took.Milliseconds())
	if l.RateLimitRemaining != "" {
		line += " RateLimit-Remaining=" + field(l.RateLimitRemaining)
	}
	return line
}

type countsKey struct{}

type counts struct {
	mu     sync.Mutex
	byHost map[string]int
}

// Counting returns ctx counting each call made under it by host, and a ctx already counting as it is, so a call is counted once.
func Counting(ctx context.Context) context.Context {
	if _, ok := ctx.Value(countsKey{}).(*counts); ok {
		return ctx
	}
	return context.WithValue(ctx, countsKey{}, &counts{byHost: map[string]int{}})
}

func count(ctx context.Context, host string) {
	c, ok := ctx.Value(countsKey{}).(*counts)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byHost[host]++
}

// Counted is the line naming ctx's subscription, verb and calls by host, and false when ctx counted no call.
func Counted(ctx context.Context, verb string, secrets ...string) (string, bool) {
	c, ok := ctx.Value(countsKey{}).(*counts)
	if !ok {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.byHost) == 0 {
		return "", false
	}
	field := fieldFormat(secrets)
	var line strings.Builder
	fmt.Fprintf(&line, "calls: subscription=%s verb=%s", field(carried(ctx, subscriptionKey)), field(verb))
	for _, host := range slices.Sorted(maps.Keys(c.byHost)) {
		fmt.Fprintf(&line, " %s=%d", field(host), c.byHost[host])
	}
	return line.String(), true
}

// Ended is the line a validate whose request ended writes, naming the resource it had Reached beside the one Resource its request named.
type Ended struct {
	Subscription, Reached, Resource, CheckID string
	Took                                     time.Duration
}

// Format renders the ended line with each field made safe to log and every secret scrubbed.
func (e Ended) Format(secrets ...string) string {
	field, at := fieldFormat(secrets), "before any resource"
	if e.Reached != "" {
		at = fmt.Sprintf("at resource %q", field(e.Reached))
	}
	return fmt.Sprintf("validate: subscription %s: the request ended after %s %s resource=%s check=%s",
		field(e.Subscription), e.Took.Round(time.Millisecond), at, field(e.Resource), field(e.CheckID))
}

// Option shapes how a wrapped transport names its calls.
type Option func(*transport)

// FixedSegments names every fixed segment of a client's routes, for an API whose identifiers read as words: any other segment then reads {id}.
func FixedSegments(words ...string) Option {
	return func(t *transport) { t.fixed = words }
}

type transport struct {
	next  http.RoundTripper
	fixed []string
}

// Transport wraps next, or when nil the http.DefaultTransport of each call's time, so each call it carries writes one line; a transport already wrapped comes back as it is.
func Transport(next http.RoundTripper, opts ...Option) http.RoundTripper {
	if wrapped, ok := next.(*transport); ok {
		return wrapped
	}
	t := &transport{next: next}
	for _, opt := range opts {
		opt(t)
	}
	return t
}

// Client returns a copy of c, or of a zero client when c is nil, whose transport writes one line per call; a client already wrapped comes back as it is.
func Client(c *http.Client, opts ...Option) *http.Client {
	if c == nil {
		c = &http.Client{}
	}
	if _, ok := c.Transport.(*transport); ok {
		return c
	}
	wrapped := *c
	wrapped.Transport = Transport(c.Transport, opts...)
	return &wrapped
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	started := time.Now()
	resp, err := next.RoundTrip(req)
	line := Line{
		Subscription:       carried(req.Context(), subscriptionKey),
		Resource:           carried(req.Context(), resourceKey),
		CheckID:            carried(req.Context(), checkIDKey),
		Method:             req.Method,
		Host:               Host(req.URL.Host),
		Route:              Route(req.URL.EscapedPath(), t.fixed...),
		Answer:             answer(req.Context(), resp, err),
		RateLimitRemaining: remaining(resp, err),
		Took:               time.Since(started),
	}
	count(req.Context(), line.Host)
	log.Print(line.Format(headerSecrets(req.Header)...))
	return resp, err
}

// remaining keeps RateLimit-Remaining only as a whole number, since any other value could carry what a log line must not.
func remaining(resp *http.Response, err error) string {
	if err != nil || resp == nil {
		return ""
	}
	n, parseErr := strconv.ParseUint(resp.Header.Get("RateLimit-Remaining"), 10, 63)
	if parseErr != nil {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

func answer(ctx context.Context, resp *http.Response, err error) string {
	if err == nil && resp != nil {
		return strconv.Itoa(resp.StatusCode)
	}
	var netErr net.Error
	// A client's timeout over a wrapped transport closes the request's Cancel channel, which can end the call before ctx.Err reads the passed deadline.
	deadline, bounded := ctx.Deadline()
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), bounded && !time.Now().Before(deadline), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	}
	return "error"
}

// Route names path with each segment that is no word as {id}, or, when fixed is given, each segment not in fixed.
func Route(path string, fixed ...string) string {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		if s == "" || keptSegment(s, fixed) {
			continue
		}
		segments[i] = idSegment
	}
	if route := strings.Join(segments, "/"); route != "" {
		return route
	}
	return "/"
}

func keptSegment(s string, fixed []string) bool {
	if len(fixed) > 0 {
		return slices.Contains(fixed, s)
	}
	return wordSegment.MatchString(s)
}

// Host names host with each label that is neither a word nor a number as {id}, keeping its port.
func Host(host string) string {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = host, ""
	}
	labels := strings.Split(name, ".")
	for i, l := range labels {
		if !hostLabel.MatchString(l) {
			labels[i] = idSegment
		}
	}
	if port == "" {
		return strings.Join(labels, ".")
	}
	return net.JoinHostPort(strings.Join(labels, "."), port)
}

// headerSecrets lists every header value and each of its space-separated parts, so a credential such as a bearer token is scrubbed wherever it reappears.
func headerSecrets(h http.Header) []string {
	var secrets []string
	for _, values := range h {
		for _, v := range values {
			secrets = append(secrets, v)
			secrets = append(secrets, strings.Fields(v)...)
		}
	}
	return secrets
}
