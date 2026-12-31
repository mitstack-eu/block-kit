package statesender

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

// FactsFreshFor is the greatest age of a fact whose sender still runs and hands it over each round: the time between two complete lists and the time mitstack allows a late one.
const FactsFreshFor = (listSeconds + nextBySeconds) * time.Second

type factName string

func (n factName) String() string { return "the fact " + string(n) }

type heldFact struct {
	value json.RawMessage
	read  reading
	// ahead is whether its time lay ahead of the clock, so nobody knows how old the reading is.
	ahead bool
	// sent is the newest form of the fact mitstack may have stored.
	sent contract.Fact
	// refused is whether mitstack refused this value, which goes as null until it changes or the next list, since a reader would go on with the value before it.
	refused bool
}

var null = json.RawMessage("null")

func (h heldFact) stated() json.RawMessage {
	if h.refused {
		return null
	}
	return h.value
}

type factLedger struct {
	current map[factName]heldFact
	pending map[factName]bool
	refused refusalLog[factName]
	said    saidLines
	vouched vouching
	// dropped is how many facts mitstack dropped at the last request it took.
	dropped int
}

func newFactLedger() factLedger {
	return factLedger{current: map[factName]heldFact{}, pending: map[factName]bool{}, refused: newRefusalLog[factName]("fact"), said: saidLines{}}
}

func (l *ledger) takeFacts(facts []contract.Fact, wall, now time.Time) []string {
	next := map[factName]heldFact{}
	var lines, leftOut []string
	size := 0
	for _, fact := range facts {
		if !l.isName(fact.Name) {
			lines = append(lines, fmt.Sprintf("the fact %q is left out, since its name is no text of 1 to %d characters",
				oneLine(fact.Name, l.limits.MaxLogChars), l.limits.MaxNameChars))
			continue
		}
		name := factName(fact.Name)
		value, fault := l.statable(fact.Value)
		earlier, twice := next[name]
		size -= len(earlier.value)
		// mitstack would drop another name for one past its limits, and the two would take turns.
		if !twice && len(next) == l.limits.MaxFactNames || size+len(value) > l.limits.MaxFactsBytes {
			delete(next, name)
			leftOut = append(leftOut, fact.Name)
			continue
		}
		size += len(value)
		if fault != "" {
			lines = append(lines, fmt.Sprintf("%s is stated as null, since %s", name, fault))
		}
		if twice {
			lines = append(lines, fmt.Sprintf("%s is listed twice, and its last entry counts", name))
		}
		before := l.facts.current[name]
		same := bytes.Equal(before.value, value)
		held := heldFact{value: value, read: reading{mono: now, wall: wall}, sent: before.sent, refused: before.refused && same}
		switch age := wall.Sub(fact.At); {
		case fact.At.IsZero():
		case age >= 0:
			held.read = reading{mono: now.Add(-age), wall: fact.At}
		default:
			held.ahead = true
			if same {
				held.read = before.read
			}
		}
		next[name] = held
	}
	if len(leftOut) > 0 {
		lines = slices.Insert(lines, 0, fmt.Sprintf("facts left out, since mitstack keeps %d names and %d bytes of values of one sender: %d, from %s on",
			l.limits.MaxFactNames, l.limits.MaxFactsBytes, len(leftOut), leftOut[0]))
	}
	l.facts.replace(next)
	l.facts.vouched.handedOver(next, l.quietUntil)
	return l.facts.said.fresh(lines, l.limits.MaxLogLines)
}

// statable returns value as mitstack takes it, or null and the reason, since a reader waits on null and would go on with the last value of a fact left out.
func (l *ledger) statable(value json.RawMessage) (json.RawMessage, string) {
	text, valid := canonical(value)
	switch {
	case !valid:
		return null, "its value is no JSON"
	case len(text) > l.limits.MaxFactBytes:
		return null, fmt.Sprintf("its value is over %d bytes", l.limits.MaxFactBytes)
	}
	return text, ""
}

func (f *factLedger) replace(next map[factName]heldFact) {
	for name, held := range next {
		if before, known := f.current[name]; !known || !bytes.Equal(before.value, held.value) {
			f.pending[name] = true
		}
	}
	f.current = next
	gone := func(name factName) bool { _, listed := next[name]; return !listed }
	maps.DeleteFunc(f.pending, func(name factName, _ bool) bool { return gone(name) })
	maps.DeleteFunc(f.refused.logged, func(name factName, _ string) bool { return gone(name) })
}

func (f *factLedger) listAll() {
	for name, held := range f.current {
		held.refused = false
		f.current[name] = held
		f.pending[name] = true
	}
}

// leave takes the facts of a request that goes out off the pending ones.
func (f *factLedger) leave(facts []contract.Fact) {
	for _, fact := range facts {
		delete(f.pending, factName(fact.Name))
	}
	f.vouched.unsure(facts)
}

// accepted records the facts of a request mitstack took, and returns the log lines that asks for.
func (f *factLedger) accepted(req request, got taking, quietUntil time.Time, most int) []string {
	refused := f.refusedOf(req, got)
	for _, fact := range req.facts {
		name := factName(fact.Name)
		if held, listed := f.current[name]; refused[name] && listed && bytes.Equal(held.value, fact.Value) && !bytes.Equal(fact.Value, null) {
			held.refused = true
			f.current[name], f.pending[name] = held, true
		}
	}
	lines := f.refused.lines(factNames(req.facts), got.refusedFacts, most)
	if got.factsDropped > 0 && f.dropped == 0 {
		lines = append(lines, fmt.Sprintf("mitstack dropped facts of this sender to hold its limits: %d", got.factsDropped))
	}
	f.dropped = got.factsDropped
	f.vouched.taken(req, refused, got.factsHoldAtRefused)
	f.vouched.check(f.current, quietUntil)
	return lines
}

func (f *factLedger) refusedOf(req request, got taking) map[factName]bool {
	refused := map[factName]bool{}
	for _, r := range got.refusedFacts {
		if r.Index >= 0 && r.Index < len(req.facts) {
			refused[factName(req.facts[r.Index].Name)] = true
		}
	}
	return refused
}

// moment is one point in time as the request states it and as the sender's two clocks give it.
type moment struct {
	sentAt time.Time
	now    reading
}

// stamp is read as the request states it, by its greater age of the two: the wall clock can be set, and the other one stands still while the host sleeps.
func (m moment) stamp(read reading) time.Time {
	return m.sentAt.Add(-max(m.now.mono.Sub(read.mono), m.now.wall.Sub(read.wall))).Truncate(precision)
}

// fittingFacts returns the pending facts that fit into room bytes, by name, with the JSON member that states them.
func (l *ledger) fittingFacts(at moment, room int) ([]contract.Fact, []byte, error) {
	const start, end = `,"facts":[`, `]`
	room -= len(start) + len(end)
	var facts []contract.Fact
	var texts [][]byte
	for _, name := range slices.Sorted(maps.Keys(l.facts.pending)) {
		fact := l.facts.current[name].at(name, at)
		text, err := encoded(fact)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		room -= len(text) + len(",")
		if len(facts) == l.limits.MaxFacts || room < 0 {
			break
		}
		facts, texts = append(facts, fact), append(texts, text)
	}
	if len(facts) == 0 {
		return nil, nil, nil
	}
	return facts, slices.Concat([]byte(start), bytes.Join(texts, []byte(",")), []byte(end)), nil
}

// at is the fact as a request of that moment states it: never before the time mitstack may hold, and a changed value past it, or mitstack would pass this one over.
func (h heldFact) at(name factName, m moment) contract.Fact {
	earliest := h.sent.At
	if !bytes.Equal(h.stated(), h.sent.Value) {
		earliest = earliest.Add(precision)
	}
	read := latest(m.stamp(h.read), earliest)
	return contract.Fact{Name: string(name), Value: h.stated(), At: read}
}

func (f *factLedger) went(facts []contract.Fact) {
	for _, fact := range facts {
		if held, listed := f.current[factName(fact.Name)]; listed {
			held.sent = fact
			f.current[factName(fact.Name)] = held
		}
	}
}

// ranAhead takes back each time past accepted, the newest request mitstack took, since mitstack refuses a fact from ahead of its clock.
func (f *factLedger) ranAhead(accepted time.Time) {
	for name, held := range f.current {
		if held.sent.At.After(accepted) {
			held.sent.At = accepted
			f.current[name] = held
		}
	}
}

func factNames(facts []contract.Fact) []factName {
	names := make([]factName, len(facts))
	for i, fact := range facts {
		names[i] = factName(fact.Name)
	}
	return names
}

type keySetLedger struct {
	current json.RawMessage
	pending bool
	// taken is the set mitstack surely pinned, which needs no proof to be stated again.
	taken   json.RawMessage
	refused string
	againAt time.Time
	said    saidLines
}

// provenKeySet is a key set with the proof its old key gave of it, or none.
type provenKeySet struct {
	keySet json.RawMessage
	proof  string
}

func (l *ledger) takeKeySet(keySet json.RawMessage) []string {
	var lines []string
	text, valid := canonical(keySet)
	switch {
	case !valid || text[0] != '{' || len(text) > l.limits.MaxKeySetBytes:
		lines = append(lines, fmt.Sprintf("the key set is left out, since it is no JSON object of at most %d bytes", l.limits.MaxKeySetBytes))
	case !bytes.Equal(text, l.keySet.current):
		l.keySet.current, l.keySet.pending, l.keySet.refused = text, true, ""
	}
	return l.keySet.said.fresh(lines, l.limits.MaxLogLines)
}

func (l *ledger) unprovenKeySet(now time.Time) json.RawMessage {
	if !l.keySet.due(now, l.listDue(now)) || bytes.Equal(l.keySet.current, l.keySet.taken) {
		return nil
	}
	return l.keySet.current
}

// due is whether a request at now states the key set: with a complete list, once it changed, and again a while after mitstack refused it.
func (k *keySetLedger) due(now time.Time, list bool) bool {
	return list || k.pending || k.refused != "" && !now.Before(k.againAt)
}

// state returns the key set's members for a request it is due in, and leaves a set that proven does not hold for the next request.
func (k *keySetLedger) state(due bool, proven provenKeySet) ([]byte, provenKeySet, error) {
	if len(k.current) == 0 || !due {
		return nil, provenKeySet{}, nil
	}
	stated := provenKeySet{keySet: k.current}
	if !bytes.Equal(k.current, k.taken) {
		if !bytes.Equal(k.current, proven.keySet) {
			k.pending = true
			return nil, provenKeySet{}, nil
		}
		stated.proof = proven.proof
	}
	k.pending = false
	member := slices.Concat([]byte(`,"keySet":`), stated.keySet)
	if stated.proof == "" {
		return member, stated, nil
	}
	proof, err := encoded(stated.proof)
	return slices.Concat(member, []byte(`,"jwksProof":`), proof), stated, err
}

// unsure records that mitstack may hold the set of a request without an answer, so the set it took before needs a proof again.
func (k *keySetLedger) unsure(stated json.RawMessage) {
	if stated != nil && !bytes.Equal(stated, k.taken) {
		k.taken = nil
	}
}

// settle records what mitstack answered to the key set of a request it took, and that a refused one goes again at againAt.
func (k *keySetLedger) settle(stated json.RawMessage, refused string, againAt time.Time) []string {
	if stated == nil {
		return nil
	}
	if refused == "" {
		k.taken = stated
	}
	// A set handed over since then has no answer yet.
	said := ""
	if bytes.Equal(stated, k.current) {
		said, k.refused, k.againAt = k.refused, refused, againAt
	}
	if refused == said || refused == "" {
		return nil
	}
	return []string{fmt.Sprintf("mitstack refused the key set (%s)", refused)}
}

// canonical is raw as the compact JSON both forms write, with its keys in order and its numbers as they stand.
func canonical(raw json.RawMessage) (json.RawMessage, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	var value any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	text, err := encoded(value)
	return text, err == nil
}
