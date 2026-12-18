package kittest

// settingsOver keeps the test process's own enrolment settings away from the block's process.

import (
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/sender"
)

func TestSettingsOver_DropsATokenFileTheTestProcessHoldsSoNoClusterTokenReachesTheStandIn(t *testing.T) {
	environ := []string{"PATH=/bin", sender.TokenFileSetting + "=/var/run/secrets/mitstack/token"}

	got := settingsOver(environ, []string{"LISTEN=127.0.0.1:1"})

	if want := []string{"PATH=/bin", "LISTEN=127.0.0.1:1"}; !slices.Equal(got, want) {
		t.Errorf("settingsOver = %q; want %q, with no %s from the test process", got, want, sender.TokenFileSetting)
	}
}
