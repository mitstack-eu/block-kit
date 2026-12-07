package scripts_test

// Each Semgrep rule the template runs flags every line its test file marks ruleid, no line it marks ok, and names the weakness it catches.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Go test files sit in testdata, which Go's tools and the comment check leave out, since their ruleid and ok markers are Semgrep's, not comments on code.
var semgrepTests = map[string]string{"go": "tests/go/testdata", "shell": "tests/shell"}

func TestSemgrepRules_FlagEveryRuleidLineAndNoOkLine(t *testing.T) {
	version, _, sum := pinnedTool(t, "semgrep")
	kit, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	image := "docker.io/semgrep/semgrep:" + version + "@sha256:" + sum
	for _, lang := range []string{"go", "shell"} {
		t.Run(lang, func(t *testing.T) {
			out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", kit+":/kit:ro", image,
				"semgrep", "--test", "--metrics=off", "--config", "/kit/security/semgrep/"+lang, "/kit/security/semgrep/"+semgrepTests[lang]).CombinedOutput()

			if err != nil {
				t.Errorf("semgrep --test on the %s rules: %v\n%s", lang, err, out)
			}
			// semgrep --test exits 0 when it finds no rule to test, so the count it reports must match the rules.
			rules, _ := filepath.Glob("../security/semgrep/" + lang + "/*.yaml")
			if want := fmt.Sprintf("%d/%d: ✓ All tests passed", len(rules), len(rules)); len(rules) == 0 || !strings.Contains(string(out), want) {
				t.Errorf("semgrep --test on the %s rules did not report %q, so not every rule ran against its test file:\n%s", lang, want, out)
			}
		})
	}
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
