package cloud_test

// An order Hetzner refuses for want of room in its location reads as no capacity, and every other refusal does not.

import (
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
)

func TestNoCapacity_ReadsOnlyTheCodesOfALocationWithNoRoomAsNoCapacity(t *testing.T) {
	cases := map[string]bool{
		"resource_unavailable":    true,
		"placement_error":         true,
		"rate_limit_exceeded":     false,
		"server_error":            false,
		"resource_limit_exceeded": false,
		"":                        false,
	}
	for code, want := range cases {
		t.Run(code, func(t *testing.T) {
			got := cloud.NoCapacity(code)

			if got != want {
				t.Errorf("NoCapacity(%q) = %v; want %v", code, got, want)
			}
		})
	}
}
