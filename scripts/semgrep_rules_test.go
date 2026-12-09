package scripts_test

// Each Semgrep rule the template runs flags every line its test file marks ruleid, no line it marks ok, and names the weakness it catches.

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Go test files sit in testdata, which Go's tools and the comment check leave out, since their ruleid and ok markers are Semgrep's, not comments on code.
var semgrepTests = map[string]string{"go": "tests/go/testdata", "shell": "tests/shell"}

// semgrepTestReport is the part of semgrep --test --json this test reads, keyed by rule file and then by rule id.
type semgrepTestReport struct {
	ConfigMissingTests []json.RawMessage `json:"config_missing_tests"`
	ConfigWithErrors   []json.RawMessage `json:"config_with_errors"`
	Results            map[string]struct {
		Checks map[string]struct {
			Passed  bool `json:"passed"`
			Matches map[string]struct {
				ExpectedLines []int `json:"expected_lines"`
				ReportedLines []int `json:"reported_lines"`
			} `json:"matches"`
		} `json:"checks"`
	} `json:"results"`
}

func TestSemgrepRules_FlagEveryRuleidLineAndNoOkLine(t *testing.T) {
	version, _, sum := pinnedTool(t, "semgrep")
	kit, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	image := "docker.io/semgrep/semgrep:" + version + "@sha256:" + sum
	for _, lang := range []string{"go", "shell"} {
		t.Run(lang, func(t *testing.T) {
			rules, _ := filepath.Glob("../security/semgrep/" + lang + "/*.yaml")
			if len(rules) == 0 {
				t.Fatalf("security/semgrep/%s holds no rule", lang)
			}

			report := runSemgrepTest(t, kit, image, lang)

			// One subtest per rule file, so a verbose run names each rule as passing or failing.
			for _, rule := range rules {
				name := filepath.Base(rule)
				t.Run(strings.TrimSuffix(name, ".yaml"), func(t *testing.T) {
					result, ok := report.Results["/kit/security/semgrep/"+lang+"/"+name]
					if !ok || len(result.Checks) == 0 {
						t.Fatalf("semgrep --test ran no check for %s, so the rule never met its test file", name)
					}
					for id, check := range result.Checks {
						if len(check.Matches) == 0 {
							t.Errorf("rule %s matched no test file", id)
						}
						for file, match := range check.Matches {
							if !check.Passed || len(match.ExpectedLines) == 0 {
								t.Errorf("rule %s on %s: passed %v, reported lines %v; want exactly its ruleid lines %v, at least one", id, file, check.Passed, match.ReportedLines, match.ExpectedLines)
							}
						}
					}
				})
			}
		})
	}
}

// runSemgrepTest runs semgrep --test over one language's rules and their test files, failing t when semgrep fails or reports a rule with no test or an error.
func runSemgrepTest(t *testing.T, kit, image, lang string) semgrepTestReport {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command("docker", "run", "--rm", "--network", "none", "-v", kit+":/kit:ro", image,
		"semgrep", "--test", "--json", "--metrics=off", "--config", "/kit/security/semgrep/"+lang, "/kit/security/semgrep/"+semgrepTests[lang])
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var report semgrepTestReport
	if jsonErr := json.Unmarshal(out, &report); jsonErr != nil {
		t.Fatalf("semgrep --test on the %s rules gave no report (exit %v, reading it: %v)\n%s%s", lang, err, jsonErr, out, stderr.Bytes())
	}
	// A failing rule makes semgrep exit non-zero, and the caller's subtests still name which one.
	if err != nil {
		t.Errorf("semgrep --test on the %s rules: %v\n%s", lang, err, stderr.Bytes())
	}
	if len(report.ConfigMissingTests) > 0 || len(report.ConfigWithErrors) > 0 {
		t.Errorf("semgrep --test on the %s rules found rules with no test %s or with errors %s", lang, report.ConfigMissingTests, report.ConfigWithErrors)
	}
	return report
}

func TestSemgrepRules_EachRuleNamesItsCWEStopsTheRunAndHasATestFile(t *testing.T) {
	cwe := regexp.MustCompile(`(?m)^\s+cwe:\s*\S*CWE-\d+`)
	for _, lang := range []string{"go", "shell"} {
		rules, err := filepath.Glob("../security/semgrep/" + lang + "/*.yaml")
		if err != nil || len(rules) == 0 {
			t.Fatalf("security/semgrep/%s holds no rule (err %v)", lang, err)
		}
		for _, rule := range rules {
			raw, err := os.ReadFile(rule)
			if err != nil {
				t.Fatal(err)
			}
			if !cwe.Match(raw) {
				t.Errorf("%s names no CWE in its metadata", rule)
			}
			if !strings.Contains(string(raw), "severity: ERROR") {
				t.Errorf("%s is not severity ERROR, so its finding would not stop the run", rule)
			}
			base := strings.TrimSuffix(filepath.Base(rule), ".yaml")
			ext := map[string]string{"go": ".go", "shell": ".sh"}[lang]
			if _, err := os.Stat("../security/semgrep/" + semgrepTests[lang] + "/" + base + ext); err != nil {
				t.Errorf("%s has no test file %s%s beside its fellows", rule, base, ext)
			}
		}
	}
}
