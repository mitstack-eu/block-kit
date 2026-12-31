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

	// MaxFacts is the most facts of one request, and mitstack keeps MaxFactNames names and MaxFactsBytes of values of one sender.
	MaxFacts       int `json:"maxFacts"`
	MaxFactNames   int `json:"maxFactNames"`
	MaxFactBytes   int `json:"maxFactBytes"`
	MaxFactsBytes  int `json:"maxFactsBytes"`
	MaxKeySetBytes int `json:"maxKeySetBytes"`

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

	refused refusalLog[resourceKey]
	// refusedAgainAt is when the refused states go again although facts or a key set leave no quiet for a sign of life.
	refusedAgainAt time.Time

	saidOfStates saidLines
	saidNoFit    bool

	facts  factLedger
	keySet keySetLedger
}

func newLedger(kept times) ledger {
	kept.issued = kept.Counts
	return ledger{limits: defaultLimits, times: kept, needList: true, current: map[resourceKey]contract.StateMessage{},
		saidOfStates: saidLines{}, refused: newRefusalLog[resourceKey]("message"), facts: newFactLedger(), keySet: keySetLedger{said: saidLines{}}}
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
	maps.DeleteFunc(l.refused.logged, func(key resourceKey, _ string) bool {
		_, listed := next[key]
		return !listed
	})
	if !l.needList {
		l.pending = append(l.pending, sorted(changed)...)
	}
	return l.saidOfStates.fresh(lines, l.limits.MaxLogLines)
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

// saidLines are the lines the newest list of its kind gave.
type saidLines map[string]bool

// fresh returns the lines the list before did not give already, so a fault that stays is logged once.
func (s saidLines) fresh(lines []string, most int) []string {
	said := saidLines{}
	fresh := logLines{most: most}
	for _, line := range lines {
		if !said[line] && (s[line] || fresh.add(line)) {
			said[line] = true
		}
	}
	clear(s)
	maps.Copy(s, said)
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

// untaken returns the line a sender ends with while it still has something to send.
func (l *ledger) untaken() []string {
	switch {
	case l.known && (l.needList || len(l.pending) > 0):
		return []string{"the sender ends with states mitstack did not take"}
	case l.pendingBesideStates():
		return []string{"the sender ends with facts or a key set mitstack did not take"}
	}
	return nil
}

func (l *ledger) pendingBesideStates() bool { return len(l.facts.pending) > 0 || l.keySet.pending }

func (l *ledger) listDue(now time.Time) bool { return l.needList || !now.Before(l.nextList()) }

// nextList is when the next list goes: each hour, and early to take a fact's name out, which only a list that can be complete does.
func (l *ledger) nextList() time.Time {
	early := l.facts.vouched.listAt
	if early.IsZero() || l.leftOut || l.saidNoFit {
		return l.listAt
	}
	return earliest(early, l.listAt)
}

// due is when the next request goes out, and false while no states are known.
func (l *ledger) due() (time.Time, bool) {
	switch {
	case !l.known:
		return time.Time{}, false
	case l.needList || len(l.pending) > 0 || l.pendingBesideStates():
		return l.notBefore, true
	}
	return latest(l.notBefore, earliest(l.nextList(), l.quietUntil)), true
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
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

	facts  []contract.Fact
	keySet provenKeySet

	list, complete bool
	// round is the newest round of facts at its making, and holds the one it vouches for or zero.
	round, holds reading
}

// envelope is a request without its messages, which are put between the brackets that end it.
type envelope struct {
	SentAt   time.Time  `json:"sentAt"`
	NextBy   time.Time  `json:"nextBy"`
	Complete bool       `json:"complete"`
	Messages []struct{} `json:"messages"`
}

const envelopeEnd = "]}"

// request makes the next request, marked complete when a list is due, its states fit and no entry was left out; facts wait until no state is left over.
func (l *ledger) request(wall, now time.Time, proven provenKeySet) (request, error) {
	sentAt := l.times.next(wall)
	list := l.listDue(now)
	at := moment{sentAt: sentAt, now: reading{mono: now, wall: wall}}
	req := request{sentAt: sentAt, countedBefore: l.times.Counts, list: list, round: l.facts.vouched.round, holds: l.facts.vouched.holds(list)}
	l.times.Counts = sentAt
	switch {
	case list:
		l.pending = l.statesAt(sentAt, slices.Collect(maps.Keys(l.current)))
		l.facts.listAll()
	case len(l.pending) == 0 && (!now.Before(l.refusedAgainAt) || !l.pendingBesideStates()):
		l.pending = l.statesAt(sentAt, slices.Collect(maps.Keys(l.refused.logged)))
	}
	head := envelope{SentAt: sentAt, NextBy: sentAt.Add(seconds(l.limits.NextBySeconds)), Messages: []struct{}{}}
	keySet, stated, err := l.keySet.state(l.keySet.due(now, list), proven)
	if err != nil {
		return req, err
	}
	var holds []byte
	if !req.holds.isZero() {
		holds = fmt.Appendf(nil, `,"factsHoldAt":%q`, at.stamp(req.holds).Format(time.RFC3339Nano))
	}
	texts, size, err := l.fitting(head, len(keySet)+len(holds))
	if err != nil {
		return req, err
	}
	if list {
		fits := len(texts) == len(l.pending)
		if !fits && !l.saidNoFit {
			req.lines = []string{"the states of all resources do not fit one request, so they go in several and mitstack gets no complete list"}
		}
		head.Complete = fits && !l.leftOut
		req.complete = head.Complete
		l.saidNoFit = !fits
		l.needList, l.listAt = false, now.Add(seconds(l.limits.ListSeconds))
	}
	envelopeText, err := encoded(head)
	if err != nil {
		return req, err
	}
	req.messages, req.left, req.keySet = l.pending[:len(texts)], l.pending[len(texts):], stated
	var facts []byte
	if len(req.left) == 0 {
		if req.facts, facts, err = l.fittingFacts(at, l.limits.MaxBodyBytes-size); err != nil {
			return req, err
		}
	}
	req.body = slices.Concat(bytes.TrimSuffix(envelopeText, []byte(envelopeEnd)), bytes.Join(texts, []byte(",")), []byte("]"), facts, keySet, holds, []byte("}"))
	l.pending = nil
	l.facts.leave(req.facts)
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

// fitting returns the pending messages one request holds beside taken bytes, as JSON, and that request's size at most.
func (l *ledger) fitting(head envelope, taken int) ([][]byte, int, error) {
	text, err := encoded(head)
	if err != nil {
		return nil, 0, err
	}
	size := len(text) + taken
	var texts [][]byte
	for _, message := range l.pending {
		text, err := encoded(message)
		if err != nil {
			return nil, 0, fmt.Errorf("the state of %s: %w", keyOf(message), err)
		}
		added := len(text) + len(",")
		if len(texts) > 0 && (len(texts) == l.limits.MaxMessages || size+added > l.limits.MaxBodyBytes) {
			break
		}
		size += added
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
	if !got.storedNothing() {
		l.facts.went(req.facts)
	}
	if got.taken {
		return l.accepted(req, got, now)
	}
	if !got.storedNothing() {
		l.keySet.unsure(req.keySet.keySet)
	}
	l.failures++
	switch {
	case got.ahead:
		l.times.Counts = l.times.Accepted
		l.facts.ranAhead(l.times.Accepted)
	case got.storedNothing():
		l.times.Counts = req.countedBefore
	}
	if got.storedNothing() {
		l.times.issued = l.times.Counts
	}
	l.pending, l.needList = nil, true
	l.facts.vouched.failed()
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
	if len(got.refused) > 0 {
		l.refusedAgainAt = l.quietUntil
	}
	resources := make([]resourceKey, len(req.messages))
	for i, message := range req.messages {
		resources[i] = keyOf(message)
	}
	return slices.Concat(lines, l.refused.lines(resources, got.refused, l.limits.MaxLogLines),
		l.facts.accepted(req, got.taking, l.quietUntil, l.limits.MaxLogLines),
		l.vouchingLines(req, got.taking),
		l.keySet.settle(req.keySet.keySet, got.keySetRefused, l.quietUntil))
}

// refusalLog holds what mitstack refused in its newest form, with the reason that was logged, or notLogged.
type refusalLog[K interface {
	comparable
	fmt.Stringer
}] struct {
	what   string
	logged map[K]string
}

func newRefusalLog[K interface {
	comparable
	fmt.Stringer
}](what string) refusalLog[K] {
	return refusalLog[K]{what: what, logged: map[K]string{}}
}

// lines returns a line for each refused one of sent, a request's in order, that was not logged with that reason already.
func (l refusalLog[K]) lines(sent []K, refused []refusal, most int) []string {
	said := map[K]string{}
	lines := logLines{most: most}
	for _, r := range refused {
		if r.Index < 0 || r.Index >= len(sent) {
			lines.add(fmt.Sprintf("mitstack refused a %s %d, which this request does not hold", l.what, r.Index))
			continue
		}
		key := sent[r.Index]
		if l.logged[key] == r.Reason || said[key] == r.Reason || lines.add(fmt.Sprintf("mitstack refused %s (%s)", key, r.Reason)) {
			said[key] = r.Reason
		} else {
			said[key] = notLogged
		}
	}
	for _, key := range sent {
		delete(l.logged, key)
	}
	maps.Copy(l.logged, said)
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
