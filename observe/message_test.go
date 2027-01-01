package observe_test

// WithMessage puts a checked message beside a present resource alone.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

func TestWithMessage(t *testing.T) {
	message := contract.OperatorMessage{Title: "A clean-up is still open", Text: "Your app works. mitstack merges it.", WhoActs: contract.MitstackActs}
	untitled := message
	untitled.Title = ""
	present := contract.Observation{State: contract.Present, Outputs: map[string]string{"url": "https://shop.example"}}
	told := present
	told.OperatorMessage = &message
	absent := contract.Observation{State: contract.Absent}
	unknown := contract.Observation{State: contract.Unknown, StatusDetail: "the provider did not answer"}
	cases := []struct {
		label   string
		obs     contract.Observation
		message contract.OperatorMessage
		want    contract.Observation
		err     string
	}{
		{"a present resource carries the message beside what it reported", present, message, told, ""},
		{"an absent resource answers without the message", absent, message, absent, ""},
		{"an unknown resource answers without the message", unknown, message, unknown, ""},
		{"a message the contract refuses is an error naming the field", present, untitled, contract.Observation{}, "title"},
		{"a refused message is an error beside an absent resource too", absent, untitled, contract.Observation{}, "title"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got, err := observe.WithMessage(tc.obs, tc.message)

			if (err != nil) != (tc.err != "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("WithMessage() error = %v, want one naming %q", err, tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("WithMessage() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
