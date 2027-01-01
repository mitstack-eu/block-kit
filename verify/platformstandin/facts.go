package platformstandin

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
)

const (
	factsMax       = 1000
	factsKept      = 10_000
	factValueLimit = 256 << 10
	factBytesKept  = 64 << 20

	factNotFound = "fact_not_found"
	factTooOld   = "fact_too_old"

	badHoldTime = "factsHoldAt is not a time in RFC 3339 form"

	badKeySet = "keySet is not a set of 1 to 16 public keys, each with a kid and a kty, of at most 16 KiB"
)

// FactRefusal is one fact of a request, by its place from 0, with the platform's reason to refuse it, and its name empty when it is no name.
type FactRefusal struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// heldFact is the newest fact of one name, by its own time and then by its request's, and request counts the sender's requests up to the one that stored it.
type heldFact struct {
	fact    contract.Fact
	sentAt  time.Time
	request int64
}

// storeFacts keeps the newest fact of each name, and returns those the platform refuses and how many it dropped for its limits.
func (s *senderStates) storeFacts(raws []json.RawMessage, sentAt, now time.Time) ([]FactRefusal, int) {
	var refusals []FactRefusal
	newest := map[string]contract.Fact{}
	for i, raw := range raws {
		fact, reason := readFact(raw, now)
		if reason != "" {
			refusals = append(refusals, FactRefusal{Index: i, Name: fact.Name, Reason: reason})
		} else if before, twice := newest[fact.Name]; !twice || !fact.At.Before(before.At) {
			newest[fact.Name] = fact
		}
	}
	sentAt = sentAt.Truncate(time.Microsecond)
	for name, fact := range newest {
		before, held := s.facts[name]
		if !held || fact.At.After(before.fact.At) || fact.At.Equal(before.fact.At) && sentAt.After(before.sentAt) {
			s.facts[name] = heldFact{fact: fact, sentAt: sentAt, request: s.taken}
		}
	}
	return refusals, s.dropOldestFacts()
}

func (s *senderStates) dropOldestFacts() int {
	before := len(s.facts)
	newestFirst := slices.SortedFunc(maps.Values(s.facts), func(a, b heldFact) int {
		return cmp.Or(cmp.Compare(b.request, a.request), cmp.Compare(a.fact.Name, b.fact.Name))
	})
	size := 0
	for i, held := range newestFirst {
		if size += len(held.fact.Value); i >= factsKept || size > factBytesKept {
			delete(s.facts, held.fact.Name)
		}
	}
	return before - len(s.facts)
}

// arrival is when a request was sent, by the sender's clock, and which one of that sender's it was, from 1.
type arrival struct {
	sentAt  time.Time
	request int64
}

// vouched is until when a sender said that its facts hold, by the request that said so and the complete list it was said for.
type vouched struct {
	at       time.Time
	by, list arrival
}

// vouch notes a complete list, and until when a request says that the facts before it hold, and returns why the platform refuses that time, or "".
func (s *senderStates) vouch(req stateRequest, factRefused bool, now time.Time) string {
	by := arrival{sentAt: req.sentAt.Truncate(time.Microsecond), request: s.taken}
	if req.complete && by.sentAt.After(s.list.sentAt) {
		s.list = by
	} else if req.complete {
		// The platform cannot tell what the sender holds after a list that is not the newest sent.
		s.list.request = 0
	}
	if req.factsHoldAt == nil || bytes.Equal(req.factsHoldAt, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(req.factsHoldAt, &text) != nil {
		return badHoldTime
	}
	at, err := time.Parse(time.RFC3339, text)
	at = at.UTC().Truncate(time.Microsecond)
	order := cmp.Or(at.Compare(s.vouched.at), by.sentAt.Compare(s.vouched.by.sentAt))
	switch {
	case err != nil:
		return badHoldTime
	case at.After(now.Add(reportproof.Leeway)):
		return "factsHoldAt lies ahead of mitstack's clock"
	case factRefused:
		return "a fact of this request is refused, so mitstack may hold an older value of it"
	case s.list.sentAt.IsZero():
		return "the sender has sent no complete list yet"
	case req.complete:
		return "a request that starts a complete list vouches for no fact"
	case s.list.request == 0:
		return "vouching waits for the sender's next complete list"
	case !by.sentAt.After(s.list.sentAt):
		return "the request was not sent after the sender's newest complete list"
	case order < 0:
		return "factsHoldAt is before the time the sender vouched for last"
	case order > 0:
		s.vouched = vouched{at: at, by: by, list: s.list}
	}
	return ""
}

// answered is the fact as a read gives it, held for longer only when it was stated from the start of the list the vouched time was given for until the request that gave it, by both clocks.
func (s *senderStates) answered(held heldFact) contract.Fact {
	fact, v := held.fact, s.vouched
	fact.HoldsAt = fact.At
	if v.at.After(fact.At) && !held.sentAt.Before(v.list.sentAt) && held.sentAt.Before(v.by.sentAt) &&
		held.request >= v.list.request && held.request < v.by.request {
		fact.HoldsAt = v.at
	}
	return fact
}

// readFact returns the fact and why the platform refuses it, or "".
func readFact(raw json.RawMessage, now time.Time) (contract.Fact, string) {
	var in struct {
		Name  string          `json:"name"`
		Value json.RawMessage `json:"value"`
		At    string          `json:"at"`
	}
	malformed := json.Unmarshal(raw, &in) != nil || raw[0] != '{'
	at, err := time.Parse(time.RFC3339, in.At)
	fact := contract.Fact{Value: in.Value, At: at.UTC().Truncate(time.Microsecond)}
	if isStateName(in.Name) {
		fact.Name = in.Name
	}
	switch {
	case malformed:
		return fact, "the fact is not an object with a text name, a value and a text at"
	case fact.Name == "":
		return fact, "the name is not 1 to 200 characters without control characters"
	case len(fact.Value) == 0:
		return fact, "the fact has no value"
	case len(fact.Value) > factValueLimit:
		return fact, "the value is over 256 KiB"
	case !utf8.Valid(fact.Value):
		return fact, "the value is not valid UTF-8"
	case err != nil:
		return fact, "at is not a time in RFC 3339 form"
	case at.After(now.Add(reportproof.Leeway)):
		return fact, "at lies ahead of mitstack's clock"
	}
	return fact, ""
}

// sourceFacts answers one fact of a published subscription, which the platform gives only a subscription bound to that one.
func (p *Platform) sourceFacts(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "source facts read refused")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[r.PathValue("id")]
	if sub == nil {
		refuse(w, http.StatusForbidden, "the token's subscription is not bound to this source")
		return
	}
	name, notBefore, problem := factQuery(r.URL.RawQuery)
	if problem != "" {
		refuse(w, http.StatusBadRequest, problem)
		return
	}
	held, known := sub.states.facts[name]
	fact := sub.states.answered(held)
	switch {
	case !known:
		answer(w, http.StatusNotFound, map[string]string{"error": "mitstack holds no fact of this name from the source", "code": factNotFound})
	case fact.HoldsAt.Before(notBefore):
		answer(w, http.StatusConflict, map[string]any{"error": "the source's newest fact of this name is older than notBefore", "code": factTooOld, "at": fact.At, "holdsAt": fact.HoldsAt})
	default:
		answer(w, http.StatusOK, fact)
	}
}

// factQuery returns the name and the oldest time a read takes, or why the platform refuses the query.
func factQuery(raw string) (string, time.Time, string) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return "", time.Time{}, "the query cannot be decoded"
	}
	name := query.Get("name")
	if !isStateName(name) || !utf8.ValidString(name) {
		return "", time.Time{}, "name must be 1 to 200 characters without control characters"
	}
	if !query.Has("notBefore") {
		return name, time.Time{}, ""
	}
	notBefore, err := time.Parse(time.RFC3339, query.Get("notBefore"))
	if err != nil {
		return "", time.Time{}, "notBefore must be a time in RFC 3339 form"
	}
	return name, notBefore.Truncate(time.Microsecond), ""
}

func isStateName(s string) bool { return s != "" && isStateText(s, stateNameLimit) }

// keySetChange is what the key set a request states does to the pinned one: keySet takes its place, or refusal says why it does not, and neither is set for the same set again.
type keySetChange struct {
	keySet  json.RawMessage
	refusal string
}

// statedKeySet returns the body's keySet member as it stands, or nil when there is none, and its jwksProof.
func statedKeySet(body []byte) (json.RawMessage, string) {
	// A map rather than a struct, since encoding/json matches a struct's fields in any letter case.
	var members map[string]json.RawMessage
	if json.Unmarshal(body, &members) != nil || bytes.Equal(members["keySet"], []byte("null")) {
		return nil, ""
	}
	var proof string
	_ = json.Unmarshal(members[keySetProofMember], &proof)
	return members["keySet"], proof
}

// judgeStatedKeySet takes a sender's first key set without a proof, and a changed one only with a pinned key's proof of it.
func (p *Platform) judgeStatedKeySet(pinned, stated json.RawMessage, proof string, now time.Time) keySetChange {
	switch {
	case stated == nil:
		return keySetChange{}
	case !isPublicKeySet(stated):
		return keySetChange{refusal: badKeySet}
	case pinned == nil:
		return keySetChange{keySet: stated}
	case sameJSON(pinned, stated):
		return keySetChange{}
	}
	if err := reportproof.VerifyKeySet(proof, stated, pinned, p.origin, now); err != nil {
		return keySetChange{refusal: err.Error()}
	}
	return keySetChange{keySet: stated}
}

func sameJSON(a, b json.RawMessage) bool {
	var first, second any
	return json.Unmarshal(a, &first) == nil && json.Unmarshal(b, &second) == nil && reflect.DeepEqual(first, second)
}
