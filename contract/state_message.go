package contract

import (
	"encoding/json"
	"fmt"
	"log"
	"time"
)

// MessageState is the word a state message gives its resource, and a later platform may send one this kit does not name, so handle an unknown word like no message.
type MessageState string

const (
	StateOK       MessageState = "ok"
	StateDegraded MessageState = "degraded"
	StateDown     MessageState = "down"
	StateChanging MessageState = "changing"
)

// StateMessage is what a program on a user's machine last told the platform about one resource of one subscription.
type StateMessage struct {
	Subscription string       `json:"subscription"`
	Resource     string       `json:"resource"`
	State        MessageState `json:"state"`
	Reason       string       `json:"reason,omitempty"`
	At           time.Time    `json:"at"`
	// JudgedAgainst is the order the sender compared the resource with, such as an image digest, and differs from the request's own while an update is under way.
	JudgedAgainst string `json:"judgedAgainst,omitempty"`
}

type StateMessages []StateMessage

// UnmarshalJSON leaves out an entry it cannot read, so one bad hint never fails the check, though a value that is not a list still does.
func (s *StateMessages) UnmarshalJSON(raw []byte) error {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return fmt.Errorf("envelope field %q must be a list", "stateMessages")
	}
	var read StateMessages
	for _, entry := range entries {
		var m StateMessage
		if json.Unmarshal(entry, &m) == nil && m.Subscription != "" && m.Resource != "" && m.State != "" && !m.At.IsZero() {
			read = append(read, m)
		}
	}
	if left := len(entries) - len(read); left > 0 {
		// The decode error stays out of the log, since it repeats the value sent.
		log.Printf("contract: left out %d of %d state messages that cannot be read", left, len(entries))
	}
	*s = read
	return nil
}

// NewerMessage is the resource's state message when it is newer than readAt, the time of what the observer read, and a zero readAt means the observer read nothing.
func (r ResourceRef) NewerMessage(readAt time.Time) (StateMessage, bool) {
	if r.StateMessage == nil || !r.StateMessage.At.After(readAt) {
		return StateMessage{}, false
	}
	return *r.StateMessage, true
}
