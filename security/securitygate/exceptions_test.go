package main

// The exceptions checker reads security/exceptions.yaml, refuses an entry missing a field, past its date or holding an unknown key, and fails closed on a file it cannot parse.

import (
	"strings"
	"testing"
	"time"
)

var today = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

const oneException = `# A comment line is allowed.
exceptions:
  - rule: trivy:CVE-2026-1234
    object: "github.com/example/lib@v1.2.3"
    reason: The fix needs Go 1.27, which no builder runs yet.
    proof: https://github.com/example/lib/issues/42
    expires: 2026-12-31
`

func TestParseExceptions_ReadsEachFieldOfAnEntry(t *testing.T) {
	got, err := parseExceptions([]byte(oneException))

	if err != nil {
		t.Fatalf("parseExceptions: %v", err)
	}
	want := Exception{Rule: "trivy:CVE-2026-1234", Object: "github.com/example/lib@v1.2.3",
		Reason: "The fix needs Go 1.27, which no builder runs yet.", Proof: "https://github.com/example/lib/issues/42", Expires: "2026-12-31"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("parseExceptions = %+v; want [%+v]", got, want)
	}
}

func TestParseExceptions_AcceptsAnEmptyList(t *testing.T) {
	for _, text := range []string{"", "exceptions: []\n", "exceptions:\n"} {
		got, err := parseExceptions([]byte(text))

		if err != nil || len(got) != 0 {
			t.Errorf("parseExceptions(%q) = %v, %v; want no entries and no error", text, got, err)
		}
	}
}

func TestParseExceptions_RefusesWhatItCannotReadExactly(t *testing.T) {
	cases := []struct{ name, text, naming string }{
		{"an unknown key", strings.Replace(oneException, "    expires:", "    owner: someone\n    expires:", 1), "owner"},
		{"a key given twice", strings.Replace(oneException, "    expires:", "    rule: zizmor:x\n    expires:", 1), "rule"},
		{"a top-level key other than exceptions", "ignores:\n  - rule: x\n", "ignores"},
		{"a nested mapping in a value", strings.Replace(oneException, "    reason: The fix needs Go 1.27, which no builder runs yet.", "    reason:\n      text: nested", 1), "reason"},
		{"a tab indent", strings.Replace(oneException, "    proof:", "\tproof:", 1), "line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseExceptions([]byte(c.text))

			if err == nil || !strings.Contains(err.Error(), c.naming) {
				t.Errorf("parseExceptions error = %v; want one naming %q", err, c.naming)
			}
		})
	}
}

func TestValidateExceptions_RefusesAnIncompleteOrExpiredEntry(t *testing.T) {
	valid := Exception{Rule: "osv:GO-2026-1", Object: "example.com/m@v1.0.0", Reason: "No fix released.", Proof: "https://pkg.go.dev/vuln/GO-2026-1", Expires: "2026-12-07"}
	cases := []struct {
		name   string
		edit   func(e *Exception)
		naming string
	}{
		{"an entry with no rule", func(e *Exception) { e.Rule = "" }, "rule"},
		{"an entry with no object", func(e *Exception) { e.Object = "" }, "object"},
		{"an entry with no reason", func(e *Exception) { e.Reason = "" }, "reason"},
		{"an entry with no proof", func(e *Exception) { e.Proof = "" }, "proof"},
		{"an entry whose proof is no https link", func(e *Exception) { e.Proof = "see the ticket" }, "proof"},
		{"an entry whose proof link names no host", func(e *Exception) { e.Proof = "https:///GO-2026-1" }, "proof"},
		{"an entry whose reason is only spaces", func(e *Exception) { e.Reason = "   " }, "reason"},
		{"an entry with no expiry", func(e *Exception) { e.Expires = "" }, "expires"},
		{"an entry whose expiry is no date", func(e *Exception) { e.Expires = "next month" }, "expires"},
		{"an entry past its date", func(e *Exception) { e.Expires = "2026-12-06" }, "expired"},
		{"an entry naming no scanner it can silence", func(e *Exception) { e.Rule = "codeql:go/sql-injection" }, "rule"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := valid
			c.edit(&e)

			errs := validateExceptions([]Exception{e}, today)

			if len(errs) != 1 || !strings.Contains(errs[0].Error(), c.naming) {
				t.Errorf("validateExceptions(%+v) = %v; want one error naming %q", e, errs, c.naming)
			}
		})
	}
	if errs := validateExceptions([]Exception{valid}, today); len(errs) != 0 {
		t.Errorf("validateExceptions of an entry expiring today = %v; want none", errs)
	}
}

func TestRun_ExceptionsFailsTheRunOnAnExpiredEntryAndPassesAMissingFile(t *testing.T) {
	dir := t.TempDir()
	expired := writeTemp(t, dir, "exceptions.yaml", strings.Replace(oneException, "2026-12-31", "2026-11-30", 1))

	code, out := run(t, "exceptions", "-file", expired, "-today", "2026-12-07")

	if code != 1 || !strings.Contains(out, "expired") || !strings.Contains(out, "trivy:CVE-2026-1234") {
		t.Errorf("exceptions on an expired entry = %d, %q; want 1 naming the rule and expired", code, out)
	}
	if code, out := run(t, "exceptions", "-file", dir+"/absent.yaml", "-today", "2026-12-07"); code != 0 {
		t.Errorf("exceptions on a missing file = %d, %q; want 0, since a repository may hold no exception", code, out)
	}
}
