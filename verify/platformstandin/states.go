package platformstandin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
)

const (
	stateBodyLimit    = 1 << 20
	stateMessagesMax  = 10_000
	stateTextLimit    = 256
	stateNameLimit    = 200
	stateRequestsKept = 50
	// keySetWait is how many seconds the platform asks a sender to wait whose key set it does not hold yet.
	keySetWait = "30"

	sentAtAhead = "sent_at_ahead"
)

// BindPath is where a test binds another subscription to a sender's own, whose resources the sender may then speak for too.
func BindPath(subscriptionID, boundID string) string {
	return "/stand-in/v1/subscriptions/" + subscriptionID + "/bound/" + boundID
}

// NextStateRequestPath is where a test waits for the next request of state messages a subscription's sender gets taken, the first past ?after=.
func NextStateRequestPath(subscriptionID string) string {
	return "/stand-in/v1/subscriptions/" + subscriptionID + "/next-state-request"
}

// ReceivedStateRequest is a request of state messages the stand-in took: Sequence counts the subscription's from 1, Body is the JSON it held, and Refused are the messages in it that do not count.
type ReceivedStateRequest struct {
	Sequence   int64           `json:"sequence"`
	ReceivedAt time.Time       `json:"receivedAt"`
	Body       json.RawMessage `json:"body"`
	Refused    []StateRefusal  `json:"refused"`
}

// StateRefusal is one message of a request, by its place from 0, with the platform's reason to refuse it.
type StateRefusal struct {
	Index        int    `json:"index"`
	Subscription string `json:"subscription"`
	Resource     string `json:"resource"`
	Reason       string `json:"reason"`
}

type stateKey struct{ subscription, resource string }

// heldState is the newest state of one resource, by its own time and then by its request's.
type heldState struct {
	message contract.StateMessage
	sentAt  time.Time
}

// senderStates is what a subscription's sender has said, and for whom it may speak.
type senderStates struct {
	bound   map[string]bool
	held    map[stateKey]heldState
	facts   map[string]heldFact
	vouched vouched
	// list is the newest complete list, with no request while one that was sent before it arrived last.
	list     arrival
	requests []ReceivedStateRequest
	taken    int64
}

func newSenderStates() senderStates {
	return senderStates{bound: map[string]bool{}, held: map[stateKey]heldState{}, facts: map[string]heldFact{}}
}

func (p *Platform) bind(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "the stand-in's token is required")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[r.PathValue("id")]
	if sub == nil {
		refuse(w, http.StatusNotFound, "subscription not found")
		return
	}
	sub.states.bound[r.PathValue("bound")] = true
	w.WriteHeader(http.StatusNoContent)
}

func (p *Platform) stateMessages(w http.ResponseWriter, r *http.Request) {
	subID, body, change, ok := p.provenStates(w, r)
	if !ok {
		return
	}
	now := time.Now().UTC()
	req, problem := readStateRequest(body, now)
	if problem != nil {
		answer(w, http.StatusBadRequest, problem)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[subID]
	if change.keySet != nil {
		sub.keySet = change.keySet
	}
	stored, refusals := 0, []StateRefusal{}
	for i, raw := range req.messages {
		message, reason := readStateMessage(raw, now)
		if reason == "" && message.Subscription != subID && !sub.states.bound[message.Subscription] {
			reason = "the subscription is neither the sender's own nor bound to it"
		}
		switch {
		case reason != "":
			refusals = append(refusals, StateRefusal{Index: i, Subscription: message.Subscription, Resource: message.Resource, Reason: reason})
		case sub.states.store(message, req.sentAt):
			stored++
		}
	}
	sub.states.keep(ReceivedStateRequest{ReceivedAt: now, Body: body, Refused: refusals})
	close(p.arrived)
	p.arrived = make(chan struct{})
	refusedFacts, dropped := sub.states.storeFacts(req.facts, req.sentAt, now)
	answer(w, http.StatusOK, stateAnswer{Stored: stored, Unchanged: len(req.messages) - stored - len(refusals), Refused: refusals, RefusedFacts: refusedFacts,
		FactsDropped: dropped, FactsHoldAtRefused: sub.states.vouch(req, len(refusedFacts) > 0, now), KeySetRefused: change.refusal})
}

type stateAnswer struct {
	Stored             int            `json:"stored"`
	Unchanged          int            `json:"unchanged"`
	Refused            []StateRefusal `json:"refused"`
	RefusedFacts       []FactRefusal  `json:"refusedFacts,omitempty"`
	FactsDropped       int            `json:"factsDropped,omitempty"`
	FactsHoldAtRefused string         `json:"factsHoldAtRefused,omitempty"`
	KeySetRefused      string         `json:"keySetRefused,omitempty"`
}

// provenStates returns the sender's subscription, the body its key signed and the key set the body states, or answers the refusal itself in the order the platform checks.
func (p *Platform) provenStates(w http.ResponseWriter, r *http.Request) (string, []byte, keySetChange, bool) {
	p.mu.Lock()
	subID, ok := p.reportTokens[hexSHA256(bearer(r))]
	var pinned json.RawMessage
	if ok {
		pinned = p.subs[subID].keySet
	}
	p.mu.Unlock()
	if !ok {
		refuse(w, http.StatusUnauthorized, reportTokenRefused)
		return "", nil, keySetChange{}, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, stateBodyLimit))
	if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
		refuse(w, http.StatusRequestEntityTooLarge, "state messages body is over 1 MiB")
		return "", nil, keySetChange{}, false
	}
	if err != nil {
		refuse(w, http.StatusBadRequest, "could not read the state messages body")
		return "", nil, keySetChange{}, false
	}
	stated, proof := statedKeySet(body)
	if pinned == nil && stated == nil {
		w.Header().Set("Retry-After", keySetWait)
		refuse(w, http.StatusServiceUnavailable, "no key set recorded to check the signature against")
		return "", nil, keySetChange{}, false
	}
	now := time.Now()
	change := p.judgeStatedKeySet(pinned, stated, proof, now)
	signing := pinned
	if change.keySet != nil {
		signing = change.keySet
	}
	if err := reportproof.Verify(r.Header.Get(reportproof.Header), body, signing, p.origin, now); err != nil {
		reason := "the request needs a valid " + reportproof.Header + " of its body"
		if change.refusal != "" {
			reason += ", and the key set it states is refused: " + change.refusal
		}
		refuse(w, http.StatusUnauthorized, reason)
		return "", nil, keySetChange{}, false
	}
	return subID, body, change, true
}

// stateRequest is a request the stand-in takes, with its messages, its facts and its factsHoldAt still unread.
type stateRequest struct {
	sentAt          time.Time
	complete        bool
	messages, facts []json.RawMessage
	factsHoldAt     json.RawMessage
}

// readStateRequest returns the request, or the body that refuses it whole.
func readStateRequest(body []byte, now time.Time) (stateRequest, map[string]string) {
	var in struct {
		SentAt      string            `json:"sentAt"`
		NextBy      string            `json:"nextBy"`
		Complete    bool              `json:"complete"`
		Messages    []json.RawMessage `json:"messages"`
		Facts       []json.RawMessage `json:"facts"`
		FactsHoldAt json.RawMessage   `json:"factsHoldAt"`
	}
	if json.Unmarshal(body, &in) != nil || in.Messages == nil {
		return stateRequest{}, map[string]string{"error": `the body must be a JSON object with "sentAt", "nextBy" and an array "messages", and "complete" true or false and "facts" an array if they are there`}
	}
	sentAt, sentErr := time.Parse(time.RFC3339, in.SentAt)
	nextBy, nextErr := time.Parse(time.RFC3339, in.NextBy)
	switch {
	case len(in.Messages) > stateMessagesMax:
		return stateRequest{}, map[string]string{"error": "one request holds at most 10000 messages"}
	case len(in.Facts) > factsMax:
		return stateRequest{}, map[string]string{"error": "one request holds at most 1000 facts"}
	case sentErr != nil || nextErr != nil:
		return stateRequest{}, map[string]string{"error": "sentAt and nextBy must be times in RFC 3339 form"}
	case !nextBy.After(sentAt):
		return stateRequest{}, map[string]string{"error": "nextBy must lie after sentAt"}
	case sentAt.After(now.Add(reportproof.Leeway)):
		return stateRequest{}, map[string]string{"error": "sentAt lies ahead of mitstack's clock", "code": sentAtAhead}
	}
	return stateRequest{sentAt: sentAt, complete: in.Complete, messages: in.Messages, facts: in.Facts, factsHoldAt: in.FactsHoldAt}, nil
}

// readStateMessage returns the message and why the platform refuses it, or "", and leaves either name empty when it is no name.
func readStateMessage(raw json.RawMessage, now time.Time) (contract.StateMessage, string) {
	var in struct {
		Subscription  string                `json:"subscription"`
		Resource      string                `json:"resource"`
		State         contract.MessageState `json:"state"`
		Reason        string                `json:"reason"`
		At            string                `json:"at"`
		JudgedAgainst string                `json:"judgedAgainst"`
	}
	malformed := json.Unmarshal(raw, &in) != nil || raw[0] != '{'
	message := contract.StateMessage{State: in.State, Reason: in.Reason, JudgedAgainst: in.JudgedAgainst}
	if isStateName(in.Subscription) {
		message.Subscription = in.Subscription
	}
	if isStateName(in.Resource) {
		message.Resource = in.Resource
	}
	at, err := time.Parse(time.RFC3339, in.At)
	message.At = at
	known := []contract.MessageState{contract.StateOK, contract.StateDegraded, contract.StateDown, contract.StateChanging}
	switch {
	case malformed:
		return message, "the message is not an object of text fields"
	case message.Subscription == "" || message.Resource == "":
		return message, "the subscription or the resource is not a name"
	case !slices.Contains(known, in.State):
		return message, "the state is not one of ok, degraded, down and changing"
	case in.State != contract.StateOK && strings.TrimSpace(in.Reason) == "":
		return message, "a state other than ok needs a reason"
	case utf8.RuneCountInString(in.Reason) > stateTextLimit:
		return message, "the reason is over 256 characters"
	case strings.ContainsFunc(in.Reason, unicode.IsControl):
		return message, "the reason holds a control character"
	case !isStateText(in.JudgedAgainst, stateTextLimit):
		return message, "judgedAgainst is over 256 characters or holds a control character"
	case err != nil:
		return message, "at is not a time in RFC 3339 form"
	case at.After(now.Add(reportproof.Leeway)):
		return message, "at lies ahead of mitstack's clock"
	}
	return message, ""
}

func isStateText(s string, longest int) bool {
	return utf8.RuneCountInString(s) <= longest && !strings.ContainsFunc(s, unicode.IsControl)
}

// store keeps the newest message of each resource, and returns whether it says something the one before did not.
func (s *senderStates) store(message contract.StateMessage, sentAt time.Time) bool {
	key := stateKey{message.Subscription, message.Resource}
	before, held := s.held[key]
	if held && (message.At.Before(before.message.At) || message.At.Equal(before.message.At) && !sentAt.After(before.sentAt)) {
		return false
	}
	s.held[key] = heldState{message: message, sentAt: sentAt}
	return !held || message.State != before.message.State || message.Reason != before.message.Reason || message.JudgedAgainst != before.message.JudgedAgainst
}

func (s *senderStates) keep(request ReceivedStateRequest) {
	s.taken++
	request.Sequence = s.taken
	s.requests = append(s.requests, request)
	if over := len(s.requests) - stateRequestsKept; over > 0 {
		s.requests = slices.Delete(s.requests, 0, over)
	}
}

// nextStateRequest holds the read until the request it asks for is taken or the read ends, and sets no limit of its own.
func (p *Platform) nextStateRequest(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "the stand-in's token is required")
		return
	}
	wait, err := readReportWait(r.URL.Query())
	if err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	for {
		request, arrived, known := p.stateRequestAfter(r.PathValue("id"), wait.after)
		switch {
		case !known:
			refuse(w, http.StatusNotFound, "subscription not found")
			return
		case request.Sequence > 0:
			answer(w, http.StatusOK, request)
			return
		}
		select {
		case <-arrived:
		case <-r.Context().Done():
			refuse(w, http.StatusServiceUnavailable, "the read ended before a request arrived")
			return
		}
	}
}

// stateRequestAfter returns the oldest kept request past after, or one of sequence 0 with the channel that closes when the next lands, and false for an unknown subscription.
func (p *Platform) stateRequestAfter(subscriptionID string, after int64) (ReceivedStateRequest, <-chan struct{}, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[subscriptionID]
	if sub == nil {
		return ReceivedStateRequest{}, nil, false
	}
	for _, request := range sub.states.requests {
		if request.Sequence > after {
			return request, p.arrived, true
		}
	}
	return ReceivedStateRequest{}, p.arrived, true
}
