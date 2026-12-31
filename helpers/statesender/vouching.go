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

// reading is when a value was read, on the clock that is never set and on the wall clock.
type reading struct{ mono, wall time.Time }

func (r reading) isZero() bool { return r.mono.IsZero() }

func (r reading) after(other reading) bool { return r.mono.After(other.mono) }

// vouching decides until when mitstack may take every fact it holds of this sender as still true, which covers no value that was not read again.
type vouching struct {
	// round is when the oldest fact of the newest hand-over was read, or zero while a fact of it gives no time it can have been read at.
	round reading
	// stated is what mitstack holds since the newest complete list it took, with no value where that is unsure, and nil without such a list.
	stated map[factName]json.RawMessage
	// held is the newest round mitstack holds in full, and told the newest one it was told of.
	held, told reading
	// listAt is when a complete list must take out a name that is no longer handed over, or zero.
	listAt time.Time
	// said is the line that says why mitstack is not told, until it is told again.
	said string
}

func (v *vouching) holds(list bool) reading {
	if list || !v.held.after(v.told) {
		return reading{}
	}
	return v.held
}

func (v *vouching) handedOver(facts map[factName]heldFact, quietUntil time.Time) {
	v.round = reading{}
	for _, held := range facts {
		if held.ahead {
			v.round = reading{}
			break
		}
		if v.round.isZero() || v.round.after(held.read) {
			v.round = held.read
		}
	}
	// mitstack still holds the round before this one, unless a request says otherwise.
	before := v.held
	if v.check(facts, quietUntil); v.held.isZero() {
		v.held = before
	}
}

func (v *vouching) unsure(facts []contract.Fact) {
	if v.stated == nil {
		return
	}
	for _, fact := range facts {
		v.stated[factName(fact.Name)] = nil
	}
}

func (v *vouching) failed() {
	v.stated, v.held, v.listAt = nil, reading{}, time.Time{}
}

// check sets held to the newest round when mitstack holds each of its facts and no other, and has a complete list go at quietUntil when it holds another.
func (v *vouching) check(current map[factName]heldFact, quietUntil time.Time) {
	same, gone := len(current) > 0 && len(v.stated) == len(current), false
	for name, value := range v.stated {
		fact, listed := current[name]
		gone = gone || !listed
		same = same && listed && bytes.Equal(value, fact.value)
	}
	v.held = reading{}
	if same {
		v.held = v.round
	}
	if !gone {
		v.listAt = time.Time{}
	} else if v.listAt.IsZero() {
		v.listAt = quietUntil
	}
}

func (v *vouching) taken(req request, refusedFacts map[factName]bool, refused string) {
	if req.complete {
		v.stated = map[factName]json.RawMessage{}
	}
	for _, fact := range req.facts {
		if name := factName(fact.Name); v.stated != nil && !refusedFacts[name] {
			v.stated[name] = fact.Value
		}
	}
	if req.list && req.round.after(v.told) {
		v.told = req.round
	}
	if refused == "" && !req.holds.isZero() {
		v.told = req.holds
	}
}

// vouchingLines says once why mitstack is not told that the facts still hold, and once that it is told again.
func (l *ledger) vouchingLines(req request, got taking) []string {
	v := &l.facts.vouched
	line := ""
	if why := l.untold(l.facts.refusedOf(req, got)); why != "" {
		line = "mitstack is not told that the facts still hold, since " + why
	} else if got.factsHoldAtRefused != "" {
		line = fmt.Sprintf("mitstack refused factsHoldAt (%s)", got.factsHoldAtRefused)
	}
	switch {
	case line != "" && line != v.said:
		v.said = line
		return []string{line}
	case line == "" && v.said != "" && !req.holds.isZero():
		v.said = ""
		return []string{"mitstack is told again that the facts still hold"}
	}
	return nil
}

// untold is what keeps every fact from being vouched for until something other than a sign of life ends it, or "".
func (l *ledger) untold(refused map[factName]bool) string {
	for _, name := range slices.Sorted(maps.Keys(l.facts.current)) {
		switch held := l.facts.current[name]; {
		case held.ahead:
			return fmt.Sprintf("the time of %s lies ahead of the clock", name)
		case held.refused || refused[name]:
			return fmt.Sprintf("it refused %s", name)
		}
	}
	needsList := len(l.facts.current) > 0 && (l.facts.vouched.stated == nil || !l.facts.vouched.listAt.IsZero())
	switch {
	case needsList && l.leftOut:
		return "an entry of the states was left out and no list is complete"
	case needsList && l.saidNoFit:
		return "the states do not fit one request and no list is complete"
	}
	return ""
}
