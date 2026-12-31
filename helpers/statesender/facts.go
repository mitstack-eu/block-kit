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
	// read is on the clock that is never set, so a step of the wall clock does not move the fact's time.
	read time.Time
	// sent is the newest form of the fact mitstack may have stored.
	sent contract.Fact
}

type factLedger struct {
	current map[factName]heldFact
	pending map[factName]bool
	refused refusalLog[factName]
	said    saidLines
}

func newFactLedger() factLedger {
	return factLedger{current: map[factName]heldFact{}, pending: map[factName]bool{}, refused: newRefusalLog[factName]("fact"), said: saidLines{}}
}

// takeFacts records the facts of now and returns the log lines they ask for.
func (l *ledger) takeFacts(facts []contract.Fact, wall, now time.Time) []string {
	next := map[factName]heldFact{}
	var lines, leftOut []string
	for _, fact := range facts {
		value, valid := canonical(fact.Value)
		name := factName(fact.Name)
		_, twice := next[name]
		switch {
		case !l.isName(fact.Name):
			lines = append(lines, fmt.Sprintf("the fact %q is left out, since its name is no text of 1 to %d characters",
				oneLine(fact.Name, l.limits.MaxLogChars), l.limits.MaxNameChars))
			continue
		// mitstack would drop another name for this one, and the two would take turns.
		case !twice && len(next) == l.limits.MaxFactNames:
			leftOut = append(leftOut, fact.Name)
			continue
		// A reader waits on null, and would go on with the last value of a fact left out.
		case !valid:
			value = json.RawMessage("null")
			lines = append(lines, fmt.Sprintf("%s is stated as null, since its value is no JSON", name))
		case len(value) > l.limits.MaxFactBytes:
			value = json.RawMessage("null")
			lines = append(lines, fmt.Sprintf("%s is stated as null, since its value is over %d bytes", name, l.limits.MaxFactBytes))
		}
		if twice {
			lines = append(lines, fmt.Sprintf("%s is listed twice, and its last entry counts", name))
		}
		read := now
		if !fact.At.IsZero() {
			read = now.Add(-max(wall.Sub(fact.At), 0))
		}
		next[name] = heldFact{value: value, read: read, sent: l.facts.current[name].sent}
	}
	if len(leftOut) > 0 {
		lines = slices.Insert(lines, 0, fmt.Sprintf("facts left out, since mitstack keeps %d names of one sender: %d, from %s on", l.limits.MaxFactNames, len(leftOut), leftOut[0]))
	}
	l.facts.replace(next)
	return l.facts.said.fresh(lines, l.limits.MaxLogLines)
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
	for name := range f.current {
		f.pending[name] = true
	}
}

// moment is one point in time as the request states it and as the clock that is never set gives it.
type moment struct{ sentAt, now time.Time }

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

// at is the fact as a request of that moment states it, and a changed value lies past the one mitstack may hold, or mitstack would keep that one.
func (h heldFact) at(name factName, m moment) contract.Fact {
	read := m.sentAt.Add(h.read.Sub(m.now)).Truncate(precision)
	if !bytes.Equal(h.value, h.sent.Value) && !read.After(h.sent.At) {
		read = h.sent.At.Add(precision)
	}
	return contract.Fact{Name: string(name), Value: h.value, At: read}
}

// went records facts that left in a request, which mitstack may have stored.
func (f *factLedger) went(facts []contract.Fact) {
	for _, fact := range facts {
		if held, listed := f.current[factName(fact.Name)]; listed {
			held.sent = fact
			f.current[factName(fact.Name)] = held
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
	taken json.RawMessage
	// refused is the reason mitstack last gave against the current set.
	refused string
	// againAt is when a refused set goes again.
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

// unprovenKeySet returns the key set the next request at now states and mitstack may not know yet, or nil.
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
