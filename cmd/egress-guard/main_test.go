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

func TestStart_RefusesAMaxSetAgeNoLongerThanAHeldFetch(t *testing.T) {
	var out strings.Builder

	code := start([]string{"-origin", "https://platform.example", "-subscription", "example0123", "-token-file", "/token", "-deny", "10.0.0.0/8",
		"-listen", "203.0.113.1:1", "-max-set-age", "1m"}, &out)

	if code != 1 || !strings.Contains(out.String(), "maximum age") || !strings.Contains(out.String(), "held fetch") {
		t.Fatalf("start with -max-set-age 1m exited %d writing %q; want 1 and a refusal naming the maximum age and a held fetch", code, out.String())
	}
}

func TestStart_RefusesToStartWhenItCannotServeItsMetrics(t *testing.T) {
	var out strings.Builder

	code := start([]string{"-origin", "https://platform.example", "-subscription", "example0123", "-token-file", "/token", "-deny", "10.0.0.0/8",
		"-listen", "127.0.0.1:0", "-metrics-listen", "203.0.113.1:1"}, &out)

	if code != 1 || !strings.Contains(out.String(), "metrics") || !strings.Contains(out.String(), "203.0.113.1:1") {
		t.Fatalf("start with an address it cannot serve metrics on exited %d writing %q; want 1 and a refusal naming the metrics address", code, out.String())
	}
}

func TestStart_RefusesToStartWithNoDenyListNamingTheMissingList(t *testing.T) {
	var out strings.Builder

	code := start([]string{"-origin", "https://platform.example", "-subscription", "example0123", "-token-file", "/token", "-listen", "203.0.113.1:1"}, &out)

	var line struct{ Level, Msg, Error string }
	if code != 1 || json.Unmarshal([]byte(out.String()), &line) != nil || !strings.Contains(line.Error, "-deny is required") {
		t.Fatalf("start with no -deny exited %d writing %q; want 1 and one JSON error line naming -deny as required", code, out.String())
	}
}
