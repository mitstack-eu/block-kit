package contract_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

func TestCheckFacts(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		facts   map[string]any
		wantErr string
	}{
		{"a progress message with its stage and counts passes", contract.MessageProgress, map[string]any{"stage": "apply", "done": 3.0, "of": 7.0}, ""},
		{"a message with no facts passes", contract.MessageCompleted, nil, ""},
		{"a count decoded as a JSON number passes", contract.MessageProgress, map[string]any{"done": json.Number("3")}, ""},
		{"a fact its kind does not declare is refused", contract.MessageProgress, map[string]any{"colour": "red"}, `"colour"`},
		{"a text fact holding a number is refused", contract.MessageProgress, map[string]any{"stage": 4.0}, `"stage"`},
		{"a count holding text is refused", contract.MessageProgress, map[string]any{"done": "three"}, `"done"`},
		{"a count holding a fraction is refused", contract.MessageProgress, map[string]any{"done": 2.5}, `"done"`},
		{"a negative count is refused", contract.MessageProgress, map[string]any{"of": -1.0}, `"of"`},
		{"an unhealthy message names its resource as text", contract.MessageUnhealthy, map[string]any{"resource": "web"}, ""},
		{"a completed message carries no fact", contract.MessageCompleted, map[string]any{"stage": "apply"}, `"stage"`},
		{"a kind the kit does not own is refused", "gossip", nil, `"gossip"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := contract.CheckFacts(tc.kind, tc.facts)

			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("CheckFacts(%q, %v) = %v; want nil", tc.kind, tc.facts, err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("CheckFacts(%q, %v) = %v; want an error naming %s", tc.kind, tc.facts, err, tc.wantErr)
			}
		})
	}
}

func TestMessage_DecodesTheWireShapeADR0150Shows(t *testing.T) {
	raw := `{"kind": "progress", "job": "job_8f2c", "claim": 2, "sequence": 5, "at": "2026-12-01T17:02:11Z",
 "facts": {"stage": "apply", "done": 3, "of": 7}, "text": "Applied 3 of 7 resources"}`

	var msg contract.Message
	err := json.Unmarshal([]byte(raw), &msg)

	if err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	want := time.Date(2026, 12, 1, 17, 2, 11, 0, time.UTC)
	if msg.Kind != contract.MessageProgress || msg.Job != "job_8f2c" || msg.Claim != 2 || msg.Sequence != 5 || !msg.At.Equal(want) || msg.Text != "Applied 3 of 7 resources" {
		t.Errorf("decoded %+v; want kind progress, job job_8f2c, claim 2, sequence 5, at %v and its text", msg, want)
	}
	if err := contract.CheckFacts(msg.Kind, msg.Facts); err != nil {
		t.Errorf("CheckFacts on the decoded facts %v = %v; want nil", msg.Facts, err)
	}
}
