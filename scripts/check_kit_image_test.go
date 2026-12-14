package scripts_test

import (
	"strings"
	"testing"
)

func TestCheckKitImage_ChecksEachKitImageByItsNameAndRefusesAnUnknownOne(t *testing.T) {
	cases := []struct {
		name, ref, wantCall string
		wantExit            int
	}{
		{"the tools image runs the tools image's checks", "block-kit-ci/block-kit-tools:abc123", "test -tags toolsimage", 0},
		{"the egress guard's image runs the guard image's checks", "block-kit-ci/egress-guard:abc123", "-C cmd/egress-guard test -tags guardimage", 0},
		{"an image the kit does not build is refused", "block-kit-ci/unknown:abc123", "", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateRun(t, ".", nil, "go")

			out, exit := g.run(nil, "check-kit-image.sh", tc.ref)

			calls := g.calls()
			if exit != tc.wantExit || (tc.wantCall == "" && calls != "") || !strings.Contains(calls, tc.wantCall) {
				t.Fatalf("check-kit-image.sh %s exited %d running %q:\n%s\nwant exit %d running %q", tc.ref, exit, calls, out, tc.wantExit, tc.wantCall)
			}
		})
	}
}
