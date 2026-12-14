// A guard that cannot start says why in one JSON line of its log and exits non-zero.
package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStart_ExitsWithOneJSONLineNamingWhyItCannotStart(t *testing.T) {
	for _, tc := range []struct{ name, want string }{{"-subscription", "-origin is required"}, {"-no-such-flag", "no-such-flag"}} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder

			code := start([]string{tc.name, "sub_example0123", "-token-file", "/token"}, &out)

			var line struct{ Level, Msg, Error string }
			if code != 1 || strings.Count(out.String(), "\n") != 1 || json.Unmarshal([]byte(out.String()), &line) != nil || line.Level != "error" || !strings.Contains(line.Error, tc.want) {
				t.Fatalf("start exited %d writing %q; want 1 and one JSON error line naming %q", code, out.String(), tc.want)
			}
		})
	}
}
