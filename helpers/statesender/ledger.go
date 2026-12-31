package statesender

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

// limits are the bounds and the waits of a sender, which Script hands to the script form.
type limits struct {
	MaxMessages  int `json:"maxMessages"`
	MaxBodyBytes int `json:"maxBodyBytes"`
	MaxNameChars int `json:"maxNameChars"`
	MaxTextChars int `json:"maxTextChars"`

	SignOfLifeSeconds        int `json:"signOfLifeSeconds"`
	NextBySeconds            int `json:"nextBySeconds"`
	ListSeconds              int `json:"listSeconds"`
	SendGapSeconds           int `json:"sendGapSeconds"`
	FirstRetrySeconds        int `json:"firstRetrySeconds"`
	LongestRetrySeconds      int `json:"longestRetrySeconds"`
	LongestRetryAfterSeconds int `json:"longestRetryAfterSeconds"`
	CallTimeoutSeconds       int `json:"callTimeoutSeconds"`

	MaxAnswerBytes int `json:"maxAnswerBytes"`
	MaxLogLines    int `json:"maxLogLines"`
	MaxLogChars    int `json:"maxLogChars"`
}

const (
	noReason = "no reason was given"
	cut      = "…"
	// retrySpread is the share of a wait that random moves.
	retrySpread = 5
	// notLogged is no reason mitstack can give, since a line break is taken out of those.
	notLogged = "\n"
)

type resourceKey struct{ subscription, resource string }

func keyOf(m contract.StateMessage) resourceKey { return resourceKey{m.Subscription, m.Resource} }

func (k resourceKey) String() string { return k.subscription + "/" + k.resource }

// ledger decides what the next request holds and when it is due, and does no I/O of its own.
type ledger struct {
	limits limits
	times  times

	known bool
	// leftOut is whether clean left an entry out, so current is not all that was handed over.
	leftOut  bool
	current  map[resourceKey]contract.StateMessage
	pending  []contract.StateMessage
	needList bool

	// notBefore holds back every request, and quietUntil and listAt are when a sign of life and a complete list are due.
	notBefore, quietUntil, listAt time.Time
	failures                      int

	// refused holds the resources whose newest message mitstack refused, with the reason that was logged, or notLogged.
	refused      map[resourceKey]string
	saidOfStates map[string]bool
	saidNoFit    bool
}

func newLedger(kept times) ledger {
	kept.issued = kept.Counts
	return ledger{limits: defaultLimits, times: kept, needList: true, current: map[resourceKey]contract.StateMessage{},
		saidOfStates: map[string]bool{}, refused: map[resourceKey]string{}}
}

// take records the states of now and returns the log lines they ask for.
func (l *ledger) take(states []contract.StateMessage, wall time.Time) []string {
	next, lines := l.clean(states)
	var changed []contract.StateMessage
	for key, state := range next {
		before, held := l.current[key]
		state.At = before.At
		if held && state == before {
			next[key] = before
			continue
		}
		changed = append(changed, state)
	}
	if len(changed) > 0 {
		at := l.times.next(wall)
		for i := range changed {
			changed[i].At = at
			next[keyOf(changed[i])] = changed[i]
		}
	}
	l.current, l.known = next, true
	maps.DeleteFunc(l.refused, func(key resourceKey, _ string) bool {
		_, listed := next[key]
		return !listed
	})
	if !l.needList {
		l.pending = append(l.pending, sorted(changed)...)
	}
	return l.newLines(lines)
}

func sorted(states []contract.StateMessage) []contract.StateMessage {
	slices.SortFunc(states, func(a, b contract.StateMessage) int {
		return cmp.Or(cmp.Compare(a.Subscription, b.Subscription), cmp.Compare(a.Resource, b.Resource))
	})
	return states
}

// clean turns the states into ones mitstack takes, keyed by resource, and returns the log lines that asks for.
func (l *ledger) clean(states []contract.StateMessage) (map[resourceKey]contract.StateMessage, []string) {
	kept := map[resourceKey]contract.StateMessage{}
	var lines []string
	l.leftOut = false
	for _, state := range states {
		key := keyOf(state)
		if !l.isName(state.Subscription) || !l.isName(state.Resource) {
			lines = append(lines, fmt.Sprintf("the entry %q is left out, since its subscription or its resource is no name of 1 to %d characters",
				oneLine(key.String(), l.limits.MaxLogChars), l.limits.MaxNameChars))
			l.leftOut = true
			continue
		}
		switch state.State {
		case contract.StateOK, contract.StateDegraded, contract.StateDown, contract.StateChanging:
		default:
			lines = append(lines, fmt.Sprintf("%s is left out, since its state is none of ok, degraded, down and changing", key))
			l.leftOut = true
			continue
		}
		state.Reason = oneLine(state.Reason, l.limits.MaxTextChars)
		if state.Reason == "" && state.State != contract.StateOK {
			state.Reason = noReason
			lines = append(lines, fmt.Sprintf("%s is %s without a reason, so mitstack gets %q", key, state.State, noReason))
		}
		if !isText(state.JudgedAgainst, l.limits.MaxTextChars) {
			state.JudgedAgainst = ""
			lines = append(lines, fmt.Sprintf("%s is sent without what it was judged against, since that is over %d characters or holds a control character", key, l.limits.MaxTextChars))
		}
		if _, twice := kept[key]; twice {
			lines = append(lines, fmt.Sprintf("%s is listed twice, and its last entry counts", key))
		}
		kept[key] = state
	}
	return kept, lines
}

func (l *ledger) isName(s string) bool { return s != "" && isText(s, l.limits.MaxNameChars) }

func isText(s string, longest int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= longest && !strings.ContainsFunc(s, unicode.IsControl)
}

// oneLine is s as text mitstack takes: control characters as spaces, trimmed, and cut to longest characters.
func oneLine(s string, longest int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if runes := []rune(s); len(runes) > longest {
		return string(runes[:longest-1]) + cut
	}
	return s
}

// newLines returns the lines the states before did not give already, so a fault that stays is logged once.
func (l *ledger) newLines(lines []string) []string {
	said := map[string]bool{}
	fresh := logLines{most: l.limits.MaxLogLines}
	for _, line := range lines {
		if !said[line] && (l.saidOfStates[line] || fresh.add(line)) {
			said[line] = true
		}
	}
	l.saidOfStates = said
	return fresh.all()
}

// logLines holds the lines of one moment, and counts those past the most, which their caller gives again another time.
type logLines struct {
	lines      []string
	most, more int
}

func (l *logLines) add(line string) bool {
	if len(l.lines) == l.most {
		l.more++
		return false
	}
	l.lines = append(l.lines, line)
	return true
}

func (l *logLines) all() []string {
	if l.more == 0 {
		return l.lines
	}
	return append(l.lines, fmt.Sprintf("more lines like these follow later: %d", l.more))
}

// untaken returns the line a sender ends with while it still has states to send.
func (l *ledger) untaken() []string {
	if !l.known || !l.needList && len(l.pending) == 0 {
		return nil
	}
	return []string{"the sender ends with states mitstack did not take"}
}

// due is when the next request goes out, and false while no states are known.
func (l *ledger) due() (time.Time, bool) {
	switch {
	case !l.known:
		return time.Time{}, false
	case l.needList || len(l.pending) > 0:
		return l.notBefore, true
	case l.listAt.Before(l.quietUntil):
		return latest(l.notBefore, l.listAt), true
	}
	return latest(l.notBefore, l.quietUntil), true
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

type request struct {
	body   []byte
	sentAt time.Time
	// countedBefore counts again once mitstack stored nothing of this request, unless it refused it as sent ahead.
	countedBefore time.Time
	messages      []contract.StateMessage
	// left are the messages a later request carries.
	left  []contract.StateMessage
	lines []string
}

// envelope is a request without its messages, which are put between the brackets that end it.
type envelope struct {
	SentAt   time.Time  `json:"sentAt"`
	NextBy   time.Time  `json:"nextBy"`
	Complete bool       `json:"complete"`
	Messages []struct{} `json:"messages"`
}

const envelopeEnd = "]}"

// request makes the next request, marked complete when a list is due, it fits and no entry was left out.
func (l *ledger) request(wall, now time.Time) (request, error) {
	sentAt := l.times.next(wall)
	req := request{sentAt: sentAt, countedBefore: l.times.Counts}
	l.times.Counts = sentAt
	list := l.needList || !now.Before(l.listAt)
	switch {
	case list:
		l.pending = l.statesAt(sentAt, slices.Collect(maps.Keys(l.current)))
	case len(l.pending) == 0:
		l.pending = l.statesAt(sentAt, slices.Collect(maps.Keys(l.refused)))
	}
	head := envelope{SentAt: sentAt, NextBy: sentAt.Add(seconds(l.limits.NextBySeconds)), Messages: []struct{}{}}
	texts, size, err := l.fitting(head)
	if err != nil {
		return req, err
	}
	if list {
		fits := len(texts) == len(l.pending)
		if !fits && !l.saidNoFit {
			req.lines = []string{"the states of all resources do not fit one request, so they go in several and mitstack gets no complete list"}
		}
		head.Complete = fits && !l.leftOut
		l.saidNoFit = !fits
		l.needList, l.listAt = false, now.Add(seconds(l.limits.ListSeconds))
	}
	envelopeText, err := encoded(head)
	if err != nil {
		return req, err
	}
	req.messages, req.left = l.pending[:len(texts)], l.pending[len(texts):]
	req.body = make([]byte, 0, size)
	req.body = append(req.body, bytes.TrimSuffix(envelopeText, []byte(envelopeEnd))...)
	req.body = append(req.body, bytes.Join(texts, []byte(","))...)
	req.body = append(req.body, envelopeEnd...)
	l.pending = nil
	return req, nil
}

// statesAt lists the current states of keys, none stamped after sentAt, which a clock set right again could leave behind.
func (l *ledger) statesAt(sentAt time.Time, keys []resourceKey) []contract.StateMessage {
	states := make([]contract.StateMessage, 0, len(keys))
	for _, key := range keys {
		state, listed := l.current[key]
		if !listed {
			continue
		}
		if state.At.After(sentAt) {
			state.At = sentAt
			l.current[key] = state
		}
		states = append(states, state)
	}
	return sorted(states)
}

// fitting returns the pending messages one request holds, as JSON, and that request's size at most.
func (l *ledger) fitting(head envelope) ([][]byte, int, error) {
	text, err := encoded(head)
	if err != nil {
		return nil, 0, err
	}
	size := len(text)
	var texts [][]byte
	for _, message := range l.pending {
		text, err := encoded(message)
		if err != nil {
			return nil, 0, fmt.Errorf("the state of %s: %w", keyOf(message), err)
		}
		size += len(text) + len(",")
		if len(texts) > 0 && (len(texts) == l.limits.MaxMessages || size > l.limits.MaxBodyBytes) {
			break
		}
		texts = append(texts, text)
	}
	return texts, size, nil
}

// encoded is v as compact JSON that leaves <, > and & as they are, as the script form writes them.
func encoded(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// settle records what became of req and returns the log lines that asks for.
func (l *ledger) settle(req request, got answer, now time.Time, random float64) []string {
	if got.taken {
		return l.accepted(req, got, now)
	}
	l.failures++
	switch {
	case got.ahead:
		l.times.Counts = l.times.Accepted
	case got.storedNothing():
		l.times.Counts = req.countedBefore
	}
	if got.storedNothing() {
		l.times.issued = l.times.Counts
	}
	l.pending, l.needList = nil, true
	wait := l.retryWait(got.retryAfter, random)
	l.notBefore = now.Add(wait)
	return []string{fmt.Sprintf("%s, so all states go again in %d seconds", got.problem, wait.Round(time.Second)/time.Second)}
}

func (l *ledger) accepted(req request, got answer, now time.Time) []string {
	var lines []string
	if l.failures > 0 {
		lines = append(lines, fmt.Sprintf("mitstack takes the states again, failed sends before this one: %d", l.failures))
	}
	l.failures = 0
	l.times.Accepted = req.sentAt
	l.pending = append(req.left, l.pending...)
	l.notBefore = now.Add(seconds(l.limits.SendGapSeconds))
	l.quietUntil = now.Add(seconds(l.limits.SignOfLifeSeconds))
	return append(lines, l.refusals(req.messages, got.refused)...)
}

// refusals returns a line for each refused message whose resource was not logged with that reason already.
func (l *ledger) refusals(messages []contract.StateMessage, refused []refusal) []string {
	said := map[resourceKey]string{}
	lines := logLines{most: l.limits.MaxLogLines}
	for _, r := range refused {
		if r.Index < 0 || r.Index >= len(messages) {
			lines.add(fmt.Sprintf("mitstack refused a message %d, which this request does not hold", r.Index))
			continue
		}
		key := keyOf(messages[r.Index])
		if l.refused[key] == r.Reason || said[key] == r.Reason || lines.add(fmt.Sprintf("mitstack refused %s (%s)", key, r.Reason)) {
			said[key] = r.Reason
		} else {
			said[key] = notLogged
		}
	}
	for _, message := range messages {
		delete(l.refused, keyOf(message))
	}
	maps.Copy(l.refused, said)
	return lines.all()
}

// retryWait doubles with each failed send in a row up to the longest retry, is never shorter than the Retry-After honoured, and is moved by random so that many senders do not return at once.
func (l *ledger) retryWait(asked time.Duration, random float64) time.Duration {
	wait := callhold.Grow(seconds(l.limits.FirstRetrySeconds), seconds(l.limits.LongestRetrySeconds), l.failures-1)
	return max(wait-part(wait, random), asked+part(asked, random))
}

func part(wait time.Duration, random float64) time.Duration {
	return time.Duration(random * float64(wait) / retrySpread)
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }
