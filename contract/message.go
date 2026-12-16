package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

// The kinds of message a copy sends the platform about a job it holds, besides the job's result.
const (
	MessageProgress  = "progress"
	MessageCompleted = "completed"
	MessageFailed    = "failed"
	MessageUnhealthy = "unhealthy"
)

// Message is one event a copy sends the platform about a fetched job, as ADR 0150 shows it.
type Message struct {
	Kind     string         `json:"kind"`
	Job      string         `json:"job"`
	Claim    int            `json:"claim"`
	Sequence int64          `json:"sequence"`
	At       time.Time      `json:"at"`
	Facts    map[string]any `json:"facts,omitempty"`
	Text     string         `json:"text,omitempty"`
}

type factType int

const (
	factText factType = iota
	factCount
)

// messageFacts is each kind's schema: the facts it may carry and the type of each.
var messageFacts = map[string]map[string]factType{
	MessageProgress:  {"stage": factText, "done": factCount, "of": factCount},
	MessageCompleted: {},
	MessageFailed:    {},
	MessageUnhealthy: {"resource": factText},
}

// TextFacts names the facts of kind that hold text, sorted, so a filter reads each of them.
func TextFacts(kind string) []string {
	var names []string
	for name, typ := range messageFacts[kind] {
		if typ == factText {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// CheckFacts refuses a kind the contract does not name, and a fact its kind does not declare or of a type other than declared.
func CheckFacts(kind string, facts map[string]any) error {
	schema, ok := messageFacts[kind]
	if !ok {
		return fmt.Errorf("message kind %q is not one the contract names", kind)
	}
	for name, value := range facts {
		typ, declared := schema[name]
		switch {
		case !declared:
			return fmt.Errorf("fact %q is not one a %s message carries", name, kind)
		case typ == factText && !isText(value):
			return fmt.Errorf("fact %q must be text", name)
		case typ == factCount && !isCount(value):
			return fmt.Errorf("fact %q must be a whole number of zero or more", name)
		}
	}
	return nil
}

func isText(v any) bool {
	_, ok := v.(string)
	return ok
}

func isCount(v any) bool {
	switch n := v.(type) {
	case int:
		return n >= 0
	case int64:
		return n >= 0
	case float64:
		return n >= 0 && n == math.Trunc(n) && !math.IsInf(n, 0)
	case json.Number:
		i, err := n.Int64()
		return err == nil && i >= 0
	}
	return false
}
