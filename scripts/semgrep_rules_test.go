package scripts_test

// Each Semgrep rule the template runs flags every line its test file marks ruleid, no line it marks ok, and names the weakness it catches.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Go test files sit in testdata, which Go's tools and the comment check leave out, since their ruleid and ok markers are Semgrep's, not comments on code.
var semgrepTests = map[string]string{"go": "tests/go/testdata", "shell": "tests/shell"}
var semgrepTestExt = map[string]string{"go": ".go", "shell": ".sh"}

func TestSemgrepRules_FlagEveryRuleidLineAndNoOkLine(t *testing.T) {
	version, _, sum := pinnedTool(t, "semgrep")
	kit, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	image := "docker.io/semgrep/semgrep:" + version + "@sha256:" + sum
	for _, lang := range []string{"go", "shell"} {
		rules, _ := filepath.Glob("../security/semgrep/" + lang + "/*.yaml")
		for _, rule := range rules {
			base := strings.TrimSuffix(filepath.Base(rule), ".yaml")
			t.Run(lang+"/"+base, func(t *testing.T) {
				out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", kit+":/kit:ro", image, "semgrep", "--test", "--metrics=off", "--config", "/kit/security/semgrep/"+lang+"/"+base+".yaml", "/kit/security/semgrep/"+semgrepTests[lang]+"/"+base+semgrepTestExt[lang]).CombinedOutput()

				// semgrep --test exits 0 when it finds no rule to test, so it must report this rule as tested.
				if err != nil || !strings.Contains(string(out), "1/1: ✓ All tests passed") {
					t.Errorf("semgrep --test on %s against its test file: %v\n%s", rule, err, out)
				}
			})
		}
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
			if _, err := os.Stat("../security/semgrep/" + semgrepTests[lang] + "/" + base + semgrepTestExt[lang]); err != nil {
				t.Errorf("%s has no test file %s%s beside its fellows", rule, base, semgrepTestExt[lang])
			}
		}
	}
}
