package contract_test

// handover_test.go pins the reach-admission body a hand-over sends.

import (
	"encoding/json"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

func TestHandover_EncodesTheAdmissionBodyWithOutputsOnlyWhenItHandsAValueOver(t *testing.T) {
	cases := []struct {
		name     string
		handover contract.Handover
		want     string
	}{
		{"a hand-over names the host, its port and each value under its output name",
			contract.Handover{Host: "a1b2c3.logs.example.cloud", Port: 443, Outputs: map[string]string{"logsSourceId": "a1b2c3"}},
			`{"host":"a1b2c3.logs.example.cloud","port":443,"outputs":{"logsSourceId":"a1b2c3"}}`},
		{"an admission with no value sends no outputs field, the body an older kit sends",
			contract.Handover{Host: "api.example.cloud", Port: 443},
			`{"host":"api.example.cloud","port":443}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.handover)
			if err != nil {
				t.Fatalf("json.Marshal = %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("json.Marshal = %s, want %s", got, tc.want)
			}
		})
	}
}
