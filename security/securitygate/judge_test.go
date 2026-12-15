package main

// Each scanner's report is read into findings under the standard's stop rule for that scanner, and a report that is missing, unreadable or scanned nothing fails its gate.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type judged struct {
	rule, object, severity string
	stops                  bool
}

func findingsOf(t *testing.T, tool, report string) []judged {
	t.Helper()
	res, err := judge(tool, []byte(report))
	if err != nil {
		t.Fatalf("judge(%s): %v", tool, err)
	}
	var got []judged
	for _, f := range res.Findings {
		got = append(got, judged{f.Rule, f.Object, f.Severity, f.Stops})
	}
	return got
}

func sameFindings(t *testing.T, tool string, got, want []judged) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("judge(%s) = %+v; want %+v", tool, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("judge(%s) finding %d = %+v; want %+v", tool, i, got[i], want[i])
		}
	}
}

func TestJudge_GitleaksStopsOnEverySecret(t *testing.T) {
	got := findingsOf(t, "gitleaks", `[{"RuleID":"aws-access-token","File":"config.env","StartLine":1,"Commit":"abc123","Secret":"REDACTED"}]`)

	sameFindings(t, "gitleaks", got, []judged{{"gitleaks:aws-access-token", "config.env", "secret", true}})
	if none := findingsOf(t, "gitleaks", `[]`); len(none) != 0 {
		t.Errorf("judge(gitleaks) of an empty report = %+v; want none", none)
	}
}

func TestJudge_OSVScannerStopsOnEveryVulnerabilityWithOrWithoutAFix(t *testing.T) {
	const report = `{"results":[{"source":{"path":"/src/go.mod","type":"lockfile"},"packages":[
	  {"package":{"name":"golang.org/x/net","version":"0.1.0","ecosystem":"Go"},
	   "vulnerabilities":[{"id":"GO-2026-1","affected":[{"ranges":[{"events":[{"introduced":"0"},{"fixed":"0.2.0"}]}]}]},
	                      {"id":"GO-2026-2","affected":[{"ranges":[{"events":[{"introduced":"0"}]}]}]}],
	   "groups":[{"ids":["GO-2026-1"],"max_severity":"9.8"},{"ids":["GO-2026-2"],"max_severity":""}]}]}]}`

	got := findingsOf(t, "osv-scanner", report)

	sameFindings(t, "osv-scanner", got, []judged{
		{"osv:GO-2026-1", "golang.org/x/net@0.1.0", "critical", true},
		{"osv:GO-2026-2", "golang.org/x/net@0.1.0", "unknown", true},
	})
}

func TestJudge_GovulncheckStopsOnlyOnAVulnerabilityTheCodeCalls(t *testing.T) {
	const stream = `{"config":{"protocol_version":"v1.0.0","scanner_name":"govulncheck"}}
{"osv":{"id":"GO-2026-7"}}
{"finding":{"osv":"GO-2026-7","fixed_version":"v0.3.0","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/language"}]}}
{"finding":{"osv":"GO-2026-7","fixed_version":"v0.3.0","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/language","function":"Parse"},{"module":"example.com/app","package":"example.com/app","function":"main"}]}}
{"finding":{"osv":"GO-2026-8","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/unicode"}]}}
`

	got := findingsOf(t, "govulncheck", stream)

	sameFindings(t, "govulncheck", got, []judged{
		{"govulncheck:GO-2026-7", "golang.org/x/text@v0.2.0", "called", true},
		{"govulncheck:GO-2026-8", "golang.org/x/text@v0.2.0", "imported", false},
	})
}

func TestJudge_TrivyImageStopsOnAFixableVulnerabilityAForbiddenLicenceAndASecret(t *testing.T) {
	const report = `{"Results":[
	  {"Target":"usr/local/bin/app","Class":"lang-pkgs","Vulnerabilities":[
	    {"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"LOW"},
	    {"VulnerabilityID":"CVE-2026-2","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"","Severity":"CRITICAL"}]},
	  {"Target":"OS Packages","Class":"license","Licenses":[
	    {"Severity":"HIGH","Category":"forbidden","PkgName":"ghostscript","Name":"AGPL-3.0"},
	    {"Severity":"MEDIUM","Category":"restricted","PkgName":"bash","Name":"GPL-3.0"}]},
	  {"Target":"/app/config.env","Class":"secret","Secrets":[{"RuleID":"aws-access-key-id","Severity":"CRITICAL","Title":"AWS Access Key ID"}]}]}`

	got := findingsOf(t, "trivy-image", report)

	sameFindings(t, "trivy-image", got, []judged{
		{"trivy:CVE-2026-1", "stdlib@v1.26.0", "low", true},
		{"trivy:CVE-2026-2", "stdlib@v1.26.0", "critical", false},
		{"trivy:license:AGPL-3.0", "ghostscript", "high", true},
		{"trivy:license:GPL-3.0", "bash", "medium", false},
		{"trivy:aws-access-key-id", "/app/config.env", "critical", true},
	})
}

func TestJudge_TrivyConfigStopsOnAFailedHighOrCriticalCheckAndCountsEveryFileItRead(t *testing.T) {
	const report = `{"Results":[
	  {"Target":"Dockerfile","Class":"config","Misconfigurations":[
	    {"ID":"DS-0002","Status":"FAIL","Severity":"HIGH"},
	    {"ID":"DS-0013","Status":"FAIL","Severity":"MEDIUM"},
	    {"ID":"DS-0001","Status":"PASS","Severity":"CRITICAL"}]},
	  {"Target":"deploy/pod.yaml","Class":"config","Misconfigurations":[{"ID":"KSV-0017","Status":"FAIL","Severity":"HIGH"}]},
	  {"Target":"compose.yaml","Class":"config","Misconfigurations":[{"ID":"DS-0001","Status":"PASS","Severity":"LOW"}]}]}`

	res, err := judge("trivy-config", []byte(report))

	if err != nil {
		t.Fatalf("judge(trivy-config): %v", err)
	}
	sameFindings(t, "trivy-config", findingsOf(t, "trivy-config", report), []judged{
		{"trivy:DS-0002", "Dockerfile", "high", true},
		{"trivy:DS-0013", "Dockerfile", "medium", false},
		{"trivy:KSV-0017", "deploy/pod.yaml", "high", true},
	})
	if !res.Counted || res.Scanned != 3 {
		t.Errorf("judge(trivy-config) scanned = %d (counted %v); want 3 files counted", res.Scanned, res.Counted)
	}
}

func TestJudge_SemgrepStopsOnAnErrorRuleAndCountsTheFilesItScanned(t *testing.T) {
	const report = `{"results":[
	  {"check_id":"security.semgrep.go.sql-injection","path":"api/users.go","extra":{"severity":"ERROR","message":"use a query parameter"}},
	  {"check_id":"security.semgrep.go.style","path":"api/users.go","extra":{"severity":"WARNING","message":"style"}}],
	 "paths":{"scanned":["api/users.go","main.go"]},"errors":[]}`

	res, err := judge("semgrep", []byte(report))

	if err != nil {
		t.Fatalf("judge(semgrep): %v", err)
	}
	sameFindings(t, "semgrep", findingsOf(t, "semgrep", report), []judged{
		{"semgrep:security.semgrep.go.sql-injection", "api/users.go", "error", true},
		{"semgrep:security.semgrep.go.style", "api/users.go", "warning", false},
	})
	if !res.Counted || res.Scanned != 2 {
		t.Errorf("judge(semgrep) scanned = %d (counted %v); want 2 files counted", res.Scanned, res.Counted)
	}
}

func TestJudge_ZizmorStopsOnAMediumOrHigherFinding(t *testing.T) {
	const report = `[
	  {"ident":"unpinned-uses","determinations":{"severity":"High","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/ci.yml"}}}}]},
	  {"ident":"artipacked","determinations":{"severity":"Medium","confidence":"Low"},"ignored":true,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/ci.yml"}}}}]},
	  {"ident":"template-injection","determinations":{"severity":"Low","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/release.yml"}}}}]}]`

	got := findingsOf(t, "zizmor", report)

	sameFindings(t, "zizmor", got, []judged{
		{"zizmor:unpinned-uses", ".github/workflows/ci.yml", "high", true},
		{"zizmor:artipacked", ".github/workflows/ci.yml", "medium", true},
		{"zizmor:template-injection", ".github/workflows/release.yml", "low", false},
	})
}

// zizmor names a file as the path it was handed, so the object is cleaned to the repository-relative path an exception names.
func TestJudge_ZizmorNamesAFileByItsRepositoryRelativePath(t *testing.T) {
	const report = `[
	  {"ident":"unpinned-uses","determinations":{"severity":"High","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":"./.github/workflows/ci.yml"}}}}]},
	  {"ident":"unpinned-uses","determinations":{"severity":"High","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":"./setup/action.yml"}}}}]}]`

	got := findingsOf(t, "zizmor", report)

	sameFindings(t, "zizmor", got, []judged{
		{"zizmor:unpinned-uses", ".github/workflows/ci.yml", "high", true},
		{"zizmor:unpinned-uses", "setup/action.yml", "high", true},
	})
}

func TestJudge_ZizmorStopsOnASeverityItDoesNotKnow(t *testing.T) {
	const report = `[
	  {"ident":"new-audit","determinations":{"severity":"Unknown","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/ci.yml"}}}}]},
	  {"ident":"obfuscation","determinations":{"severity":"Informational","confidence":"High"},"ignored":false,"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/ci.yml"}}}}]}]`

	got := findingsOf(t, "zizmor", report)

	sameFindings(t, "zizmor", got, []judged{
		{"zizmor:new-audit", ".github/workflows/ci.yml", "unknown", true},
		{"zizmor:obfuscation", ".github/workflows/ci.yml", "informational", false},
	})
}

func TestJudge_RefusesAnUnreadableReportOrAnUnknownTool(t *testing.T) {
	for _, c := range []struct{ tool, report string }{
		{"gitleaks", ""}, {"trivy-image", "not json"}, {"semgrep", `{"results":[]}`}, {"osv-scanner", `[]`}, {"codeql", `[]`},
	} {
		if _, err := judge(c.tool, []byte(c.report)); err == nil {
			t.Errorf("judge(%s, %q) = no error; want the report refused", c.tool, c.report)
		}
	}
}

func TestApplyExceptions_MarksOnlyTheFindingTheEntryNamesByRuleAndObject(t *testing.T) {
	findings := []Finding{
		{Tool: "trivy-image", Rule: "trivy:CVE-2026-1", Object: "stdlib@v1.26.0", Severity: "high", Stops: true},
		{Tool: "trivy-image", Rule: "trivy:CVE-2026-1", Object: "stdlib@v1.25.0", Severity: "high", Stops: true},
	}
	entry := Exception{Rule: "trivy:CVE-2026-1", Object: "stdlib@v1.26.0", Reason: "r", Proof: "https://x", Expires: "2026-12-31"}

	got, applied := applyExceptions(findings, []Exception{entry})

	if !got[0].Excepted || got[1].Excepted {
		t.Errorf("applyExceptions excepted = %v, %v; want only the finding on stdlib@v1.26.0", got[0].Excepted, got[1].Excepted)
	}
	if len(applied) != 1 || applied[0] != entry {
		t.Errorf("applyExceptions applied = %+v; want [%+v]", applied, entry)
	}
}

func TestRun_JudgeFailsOnAStoppingFindingAndOnAScanThatReadNothing(t *testing.T) {
	const fixable = `{"Results":[{"Target":"app","Class":"lang-pkgs","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"}]}]}`
	cases := []struct {
		name, tool, report, extra string
		exceptions                string
		code                      int
		naming                    string
	}{
		{name: "a fixable vulnerability fails the image gate", tool: "trivy-image", report: fixable, code: 1, naming: "CVE-2026-1"},
		{name: "the same vulnerability under a valid exception passes", tool: "trivy-image", report: fixable, code: 0,
			exceptions: "exceptions:\n  - rule: trivy:CVE-2026-1\n    object: stdlib@v1.26.0\n    reason: r\n    proof: https://example.com/issue\n    expires: 2026-12-31\n"},
		{name: "the same vulnerability under an expired exception fails", tool: "trivy-image", report: fixable, code: 1, naming: "expired",
			exceptions: "exceptions:\n  - rule: trivy:CVE-2026-1\n    object: stdlib@v1.26.0\n    reason: r\n    proof: https://example.com/issue\n    expires: 2026-12-01\n"},
		{name: "semgrep scanning no file where files exist fails", tool: "semgrep", report: `{"results":[],"paths":{"scanned":[]}}`, extra: "3", code: 2, naming: "zero"},
		{name: "semgrep scanning no file in a repository with none passes", tool: "semgrep", report: `{"results":[],"paths":{"scanned":[]}}`, extra: "0", code: 0},
		{name: "a missing report fails", tool: "gitleaks", code: 2, naming: "report"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sub := t.TempDir()
			args := []string{"judge", "-tool", c.tool, "-today", "2026-12-07", "-out", filepath.Join(sub, "findings.json"), "-report", filepath.Join(sub, "absent.json")}
			if c.report != "" {
				args[len(args)-1] = writeTemp(t, sub, "report.json", c.report)
			}
			if c.exceptions != "" {
				args = append(args, "-exceptions", writeTemp(t, sub, "exceptions.yaml", c.exceptions))
			}
			if c.extra != "" {
				args = append(args, "-expect-files", c.extra)
			}

			code, out := run(t, args...)

			if code != c.code || !strings.Contains(out, c.naming) {
				t.Errorf("judge = %d, %q; want %d naming %q", code, out, c.code, c.naming)
			}
			if c.code != 2 {
				if _, err := os.Stat(filepath.Join(sub, "findings.json")); err != nil {
					t.Errorf("judge wrote no findings file: %v", err)
				}
			}
		})
	}
}

func TestRun_JudgeRefusesAnExceptionForAVulnerabilityWithAFixedVersionWhenTheStrictSettingIsOn(t *testing.T) {
	const osvFixable = `{"results":[{"source":{"path":"/src/go.mod","type":"lockfile"},"packages":[
	  {"package":{"name":"golang.org/x/text","version":"0.3.7","ecosystem":"Go"},
	   "vulnerabilities":[{"id":"GO-2022-1059","affected":[{"package":{"name":"golang.org/x/text","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"0.3.8"}]}]}]}],
	   "groups":[{"ids":["GO-2022-1059"],"max_severity":"7.5"}]}]}]}`
	const osvUnfixed = `{"results":[{"source":{"path":"/src/go.mod","type":"lockfile"},"packages":[
	  {"package":{"name":"golang.org/x/text","version":"0.3.7","ecosystem":"Go"},
	   "vulnerabilities":[{"id":"GO-2022-1059","affected":[{"package":{"name":"golang.org/x/text","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}],
	   "groups":[{"ids":["GO-2022-1059"],"max_severity":"7.5"}]}]}]}`
	const govulnFixable = `{"config":{"scanner_name":"govulncheck"}}
{"finding":{"osv":"GO-2026-7","fixed_version":"v0.3.0","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/language","function":"Parse"}]}}
`
	const trivyFixable = `{"Results":[{"Target":"app","Class":"lang-pkgs","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"}]}]}`
	exception := func(rule, object string) string {
		return "exceptions:\n  - rule: " + rule + "\n    object: " + object + "\n    reason: r\n    proof: https://example.com/issue\n    expires: 2026-12-31\n"
	}
	cases := []struct {
		name, tool, report, exceptions string
		strict                         bool
		code                           int
		naming                         []string
	}{
		{name: "an osv-scanner finding with a fixed version under an exception is refused when strict", tool: "osv-scanner", report: osvFixable,
			exceptions: exception("osv:GO-2022-1059", "golang.org/x/text@0.3.7"), strict: true, code: 1, naming: []string{"osv:GO-2022-1059", "0.3.8"}},
		{name: "a govulncheck finding with a fixed version under an exception is refused when strict", tool: "govulncheck", report: govulnFixable,
			exceptions: exception("govulncheck:GO-2026-7", "golang.org/x/text@v0.2.0"), strict: true, code: 1, naming: []string{"govulncheck:GO-2026-7", "v0.3.0"}},
		{name: "a trivy image finding with a fixed version under an exception is refused when strict", tool: "trivy-image", report: trivyFixable,
			exceptions: exception("trivy:CVE-2026-1", "stdlib@v1.26.0"), strict: true, code: 1, naming: []string{"trivy:CVE-2026-1", "1.26.1"}},
		{name: "the same trivy exception passes when the strict setting is off", tool: "trivy-image", report: trivyFixable,
			exceptions: exception("trivy:CVE-2026-1", "stdlib@v1.26.0"), code: 0},
		{name: "an exception for a vulnerability with no fixed version still passes when strict", tool: "osv-scanner", report: osvUnfixed,
			exceptions: exception("osv:GO-2022-1059", "golang.org/x/text@0.3.7"), strict: true, code: 0},
		{name: "a fix named only by a git commit is no released version, so the exception still passes when strict", tool: "osv-scanner",
			report: strings.Replace(osvFixable, `"type":"SEMVER"`, `"type":"GIT"`, 1), exceptions: exception("osv:GO-2022-1059", "golang.org/x/text@0.3.7"), strict: true, code: 0},
		{name: "a finding that would not stop the run keeps its exception when strict", tool: "govulncheck", report: strings.Replace(govulnFixable, `,"function":"Parse"`, "", 1),
			exceptions: exception("govulncheck:GO-2026-7", "golang.org/x/text@v0.2.0"), strict: true, code: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sub := t.TempDir()
			args := []string{"judge", "-tool", c.tool, "-today", "2026-12-07", "-out", filepath.Join(sub, "findings.json"),
				"-report", writeTemp(t, sub, "report.json", c.report), "-exceptions", writeTemp(t, sub, "exceptions.yaml", c.exceptions)}
			if c.strict {
				args = append(args, "-refuse-fixable-exceptions")
			}

			code, out := run(t, args...)

			if code != c.code {
				t.Errorf("judge %s strict=%v = %d, %q; want %d", c.tool, c.strict, code, out, c.code)
			}
			if wantLines := c.code; strings.Count(out, "FAIL:") != wantLines {
				t.Errorf("judge %s strict=%v printed %q; want %d FAIL line(s), one per refused exception", c.tool, c.strict, out, wantLines)
			}
			for _, want := range c.naming {
				if !strings.Contains(out, want) {
					t.Errorf("judge %s strict=%v output %q does not name %q", c.tool, c.strict, out, want)
				}
			}
		})
	}
}

func TestRun_JudgeRefusesASettingsExceptionExpiringMoreThanOneYearAhead(t *testing.T) {
	const report = `{"Results":[{"Target":"deploy/pod.yaml","Class":"config","Misconfigurations":[{"ID":"KSV-0017","Status":"FAIL","Severity":"HIGH"}]}]}`
	cases := []struct {
		name, expires string
		code          int
		naming        string
	}{
		{"an exception expiring exactly one year ahead passes", "2027-12-07", 0, "ok"},
		{"an exception expiring a day past one year ahead is refused", "2027-12-08", 1, "one year"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sub := t.TempDir()
			exceptions := "exceptions:\n  - rule: trivy:KSV-0017\n    object: deploy/pod.yaml\n    reason: r\n    proof: https://example.com/docs\n    expires: " + c.expires + "\n"

			code, out := run(t, "judge", "-tool", "trivy-config", "-today", "2026-12-07", "-out", filepath.Join(sub, "findings.json"),
				"-report", writeTemp(t, sub, "report.json", report), "-exceptions", writeTemp(t, sub, "exceptions.yaml", exceptions))

			if code != c.code || !strings.Contains(out, c.naming) {
				t.Errorf("judge trivy-config with an exception expiring %s = %d, %q; want %d naming %q", c.expires, code, out, c.code, c.naming)
			}
		})
	}
}

func TestJudge_SemgrepStopsOnEveryErrorAWarnLevelPartialParseIncludedNamingIt(t *testing.T) {
	errs := map[string]string{
		"PartialParsing": `{"code":3,"level":"warn","type":["PartialParsing",[{"path":"run.sh","start":{"line":76,"col":1},"end":{"line":76,"col":30}}]],"message":"Syntax error at line run.sh:76","path":"run.sh"}`,
		"Timeout":        `{"code":3,"level":"error","type":"Timeout","rule_id":"go.sql-injection","message":"Timeout when running go.sql-injection on main.go","path":"main.go"}`,
	}
	for kind, e := range errs {
		_, err := judge("semgrep", []byte(`{"results":[],"paths":{"scanned":["run.sh","main.go"]},"errors":[`+e+`]}`))

		if err == nil || !strings.Contains(err.Error(), kind) {
			t.Errorf("judge(semgrep) of a %s error = %v; want the gate stopped, naming it", kind, err)
		}
	}
}
