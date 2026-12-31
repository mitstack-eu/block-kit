package statesender

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

// vouching decides until when mitstack may take every fact it holds of this sender as still true, which covers no value that was not read again.
type vouching struct {
	// round is when the oldest fact of the newest hand-over was read.
	round time.Time
	// stated is what mitstack holds since the newest complete list it took, with no value where that is unsure, and nil without such a list.
	stated map[factName]json.RawMessage
	// held is the newest round mitstack holds in full, and told the newest one it was told of.
	held, told time.Time
	// listAt is when a complete list must take out a name that is no longer handed over, or zero.
	listAt  time.Time
	refused string
}

func (v *vouching) holds(list bool) time.Time {
	if list || !v.held.After(v.told) {
		return time.Time{}
	}
	return v.held
}

func (v *vouching) handedOver(facts map[factName]heldFact, quietUntil time.Time) {
	v.round = time.Time{}
	for _, held := range facts {
		if v.round.IsZero() || held.read.Before(v.round) {
			v.round = held.read
		}
	}
	// mitstack still holds the round before this one, unless a request says otherwise.
	before := v.held
	if v.check(facts, quietUntil); v.held.IsZero() {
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
	v.stated, v.held, v.listAt = nil, time.Time{}, time.Time{}
}

// check sets held to the newest round when mitstack holds each of its facts and no other, and has a complete list go at quietUntil when it holds another.
func (v *vouching) check(current map[factName]heldFact, quietUntil time.Time) {
	same, gone := len(current) > 0 && len(v.stated) == len(current), false
	for name, value := range v.stated {
		fact, listed := current[name]
		gone = gone || !listed
		same = same && listed && bytes.Equal(value, fact.value)
	}
	v.held = time.Time{}
	if same {
		v.held = v.round
	}
	if !gone {
		v.listAt = time.Time{}
	} else if v.listAt.IsZero() {
		v.listAt = quietUntil
	}
}

func (v *vouching) taken(req request, refusedFacts map[factName]bool, refused string) []string {
	if req.complete {
		v.stated = map[factName]json.RawMessage{}
	}
	for _, fact := range req.facts {
		if name := factName(fact.Name); v.stated != nil && !refusedFacts[name] {
			v.stated[name] = fact.Value
		}
	}
	if req.list {
		v.told = req.round
	}
	if req.holds.IsZero() {
		return nil
	}
	before := v.refused
	v.refused = refused
	if refused == "" {
		v.told = req.holds
	} else if refused != before {
		return []string{"mitstack refused factsHoldAt (" + refused + ")"}
	}
	return nil
}
