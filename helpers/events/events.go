// Package events, an optional helper, lets an operator emit advisory lifecycle events to the request's events callback, or to a sink when one is set, and does nothing when neither is.
package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// Callback carries the ingest URL and bearer token mitstack injects into the signed webhook envelope.
type Callback struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// Envelope is the subset of the operator's decoded request the emit helpers and the call log need, Secrets being the values cut from each event's detail, built by the operator so the kit never knows its request type.
type Envelope struct {
	SubscriptionID string
	Resource       string
	CheckID        string
	Operation      string
	IdempotencyKey string
	Callback       *Callback
	Secrets        []string
}

type envelopeKey struct{}

// WithEnvelope stashes the events envelope on ctx so downstream code can emit, and name the request on each call-log line, without threading the request.
func WithEnvelope(ctx context.Context, env Envelope) context.Context {
	ctx = calllog.WithSubscription(ctx, env.SubscriptionID)
	ctx = calllog.WithResource(ctx, env.Resource)
	ctx = calllog.WithCheckID(ctx, env.CheckID)
	return context.WithValue(ctx, envelopeKey{}, &env)
}

// EnvelopeFrom returns the envelope WithEnvelope stashed on ctx, which may still hold a nil Callback, and false when there is none.
func EnvelopeFrom(ctx context.Context) (Envelope, bool) {
	env, ok := ctx.Value(envelopeKey{}).(*Envelope)
	if !ok || env == nil {
		return Envelope{}, false
	}
	return *env, true
}

const operatorEventsPath = "/v1/webhooks/operator-events"

// platformOrigin admits no address the callback's token must not go to: one without https that is not this machine, and one that hides another host behind a user, a path or a query. A regexp match is the one check CodeQL's go/request-forgery query takes as a barrier.
var platformOrigin = regexp.MustCompile(
	`^(?:https://(?:[A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])|http://(?:localhost|127\.0\.0\.1|\[::1\]))(?::[0-9]{1,5})?$`)

// PlatformFrom returns the platform's base URL, the callback URL without its operator-events path, and the callback's bearer token, so an operator can read a platform route as the request it serves; an address that is neither an https origin nor one on this machine is an error.
func PlatformFrom(ctx context.Context) (baseURL, token string, err error) {
	env, ok := EnvelopeFrom(ctx)
	if !ok || env.Callback == nil {
		return "", "", errors.New("the request carries no events callback to reach the platform through")
	}
	base, found := strings.CutSuffix(env.Callback.URL, operatorEventsPath)
	if !found {
		return "", "", fmt.Errorf("the events callback URL does not end in %s", operatorEventsPath)
	}
	if !platformOrigin.MatchString(base) {
		return "", "", errors.New("the events callback names neither an https origin, such as https://api.example.com, nor an address on this machine")
	}
	return base, env.Callback.Token, nil
}

// Short timeout so a slow or dead ingest endpoint never blocks lifecycle handling for long.
var httpClient = &http.Client{Timeout: 10 * time.Second, Transport: calllog.Transport(nil)}

type operatorEvent struct {
	SubscriptionID string `json:"subscriptionId"`
	Token          string `json:"token"`
	Operation      string `json:"operation"`
	Status         string `json:"status"`
	Detail         string `json:"detail"`
	IdempotencyKey string `json:"idempotencyKey"`
	Sequence       int64  `json:"sequence"`
}

var lastSequence atomic.Int64

// nextSequence reads the microsecond clock, kept rising in this process, so a redrive from a fresh process repeats no number under its key, and every JSON reader reads a value below 2^53 exactly.
func nextSequence() int64 {
	for {
		last := lastSequence.Load()
		next := max(time.Now().UnixMicro(), last+1)
		if lastSequence.CompareAndSwap(last, next) {
			return next
		}
	}
}

func EmitProgress(ctx context.Context, detail string) error { return emit(ctx, "progress", detail) }

func EmitCompleted(ctx context.Context) error { return emit(ctx, "completed", "") }

func EmitFailed(ctx context.Context, detail string) error { return emit(ctx, "failed", detail) }

// Event is one event as a Sink takes it, its detail not yet filtered, since the sink knows the secrets of the job it serves.
type Event struct {
	Status   string
	Detail   string
	Sequence int64
}

type Sink func(context.Context, Event) error

type sinkKey struct{}

// WithSink sends each event emitted under ctx to sink, and none to a callback the request carries.
func WithSink(ctx context.Context, sink Sink) context.Context {
	return context.WithValue(ctx, sinkKey{}, sink)
}

func emit(ctx context.Context, status, detail string) error {
	if sink, ok := ctx.Value(sinkKey{}).(Sink); ok && sink != nil {
		return sink(ctx, Event{Status: status, Detail: detail, Sequence: nextSequence()})
	}
	env, ok := ctx.Value(envelopeKey{}).(*Envelope)
	if !ok || env == nil || env.Callback == nil {
		return nil
	}

	detail, _ = CutSecrets(detail, env.Secrets...)
	ev := operatorEvent{
		SubscriptionID: env.SubscriptionID,
		Token:          env.Callback.Token,
		Operation:      env.Operation,
		Status:         status,
		Detail:         detail,
		IdempotencyKey: env.IdempotencyKey,
		Sequence:       nextSequence(),
	}

	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.Callback.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return nil
}

const redacted = "[REDACTED]"

// secretShape is a secret a text is cut of with no value to look for: the part group names, the whole match when it is 0, gives way to with, unless a shape's looksSecret judges that part a word.
type secretShape struct {
	pattern     *regexp.Regexp
	group       int
	with        string
	looksSecret func(string) bool
}

// shortestLetterBearer is where a word of letters alone stops reading as prose after the word bearer, as "the bearer of the code" does.
const shortestLetterBearer = 20

func looksLikeBearerToken(part string) bool {
	word := strings.TrimRight(part, ".")
	if len(part) >= shortestLetterBearer {
		return true
	}
	_, size := utf8.DecodeRuneInString(word)
	return strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) }) ||
		strings.ContainsFunc(word[size:], unicode.IsUpper)
}

// secretShapes runs a private key block first, so no shorter shape splits one and leaves the rest readable.
var secretShapes = []secretShape{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), 0, redacted, nil},
	{regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s:/@]+:(\S+?)@[^\s@/]+(?:[/\s]|$)`), 1, redacted, nil},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`), 0, redacted, nil},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr|github_pat)_[A-Za-z0-9_]{20,}`), 0, redacted, nil},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), 0, redacted, nil},
	{regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{10,}`), 0, redacted, nil},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), 0, redacted, nil},
	{regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]+)`), 1, redacted, looksLikeBearerToken},
	{regexp.MustCompile(`(?i)(?:token|secret|password|passwd|apikey|api_key|credential|private_key|privatekey)\s*[:=](\s*\S+)`), 1, " " + redacted, nil},
}

// CutSecrets is the one secret filter: it cuts each of secrets the text holds, then each secret shape, and counts the cuts it made.
func CutSecrets(text string, secrets ...string) (string, int) {
	before := strings.Count(text, redacted)
	text = safe.Scrub(text, secrets...)
	cuts := strings.Count(text, redacted) - before
	for _, shape := range secretShapes {
		var n int
		text, n = shape.cut(text)
		cuts += n
	}
	return text, cuts
}

// cut leaves a part that is the marker alone, so a value cut once is not counted again.
func (s secretShape) cut(text string) (string, int) {
	var out strings.Builder
	var last, cuts int
	for _, m := range s.pattern.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[2*s.group], m[2*s.group+1]
		if start < 0 || strings.TrimSpace(text[start:end]) == redacted || (s.looksSecret != nil && !s.looksSecret(text[start:end])) {
			continue
		}
		out.WriteString(text[last:start])
		out.WriteString(s.with)
		last = end
		cuts++
	}
	if cuts == 0 {
		return text, 0
	}
	out.WriteString(text[last:])
	return out.String(), cuts
}

// CutMessage runs CutSecrets on msg's text and on each fact its kind declares as text, and names the field of each cut, a fact as facts.<name>.
func CutMessage(msg *contract.Message, secrets ...string) []string {
	var fields []string
	var cuts int
	msg.Text, cuts = CutSecrets(msg.Text, secrets...)
	for range cuts {
		fields = append(fields, "text")
	}
	for _, name := range contract.TextFacts(msg.Kind) {
		text, ok := msg.Facts[name].(string)
		if !ok {
			continue
		}
		msg.Facts[name], cuts = CutSecrets(text, secrets...)
		for range cuts {
			fields = append(fields, "facts."+name)
		}
	}
	return fields
}

// CutWhole replaces msg's text and each text fact its kind declares with the marker, for a job whose secret values cannot be read.
func CutWhole(msg *contract.Message) {
	if msg.Text != "" {
		msg.Text = redacted
	}
	for _, name := range contract.TextFacts(msg.Kind) {
		if _, ok := msg.Facts[name]; ok {
			msg.Facts[name] = redacted
		}
	}
}
