package scripts_test

// run-rule-tests.sh passes a block whose promtool rule tests pass, fails one whose test fails, whose rule file promtool refuses or whose tests it cannot find, and fetches no promtool for a block holding no rule test.

import (
	"path/filepath"
	"strings"
	"testing"
)

const diskGroup = `name: block-disk
interval: 1m
rules:
  - alert: DiskAlmostFull
    expr: disk_used_ratio > 0.8
    for: 5m
    labels:
      severity: warning
`

func diskTest(usedRatio string) string {
	return `rule_files:
  - metrics/disk.yaml
evaluation_interval: 1m
tests:
  - name: a disk at 90% used fires DiskAlmostFull
    interval: 1m
    input_series:
      - series: 'disk_used_ratio{host="h1"}'
        values: '` + usedRatio + `x10'
    alert_rule_test:
      - eval_time: 10m
        alertname: DiskAlmostFull
        exp_alerts:
          - exp_labels: {severity: warning, host: h1}
`
}

const quietTestOfAMissingGroup = `rule_files:
  - metrics/dsk.yaml
evaluation_interval: 1m
tests:
  - name: a disk at 50% used stays quiet
    interval: 1m
    input_series:
      - series: 'disk_used_ratio{host="h1"}'
        values: '0.5x10'
    alert_rule_test:
      - eval_time: 10m
        alertname: DiskAlmostFull
        exp_alerts: []
`

func TestRunRuleTests(t *testing.T) {
	judgeRepos(t, "run-rule-tests.sh", []repoCase{
		{name: "a rule test whose alert fires on its fixture passes", exit: 0,
			repo:   []change{writes("rules/metrics/disk.yaml", diskGroup), writes("testdata/rules/disk.yaml", diskTest("0.9"))},
			naming: []string{"SUCCESS", "passed 1 rule test file"}},
		{name: "a rule test whose alert stays quiet fails, naming the test group", exit: 1,
			repo:   []change{writes("rules/metrics/disk.yaml", diskGroup), writes("testdata/rules/disk.yaml", diskTest("0.7"))},
			naming: []string{"FAILED", "a disk at 90% used fires DiskAlmostFull"}},
		{name: "a rule group holding a field promtool does not know fails, naming the field", exit: 1,
			repo:   []change{writes("rules/metrics/disk.yaml", strings.Replace(diskGroup, "labels:", "lables:", 1)), writes("testdata/rules/disk.yaml", diskTest("0.9"))},
			naming: []string{"lables"}},
		{name: "a quiet rule test naming a group the block does not hold fails, naming the file", exit: 1,
			repo:   []change{writes("rules/metrics/disk.yaml", diskGroup), writes("testdata/rules/disk.yaml", quietTestOfAMissingGroup)},
			naming: []string{"metrics/dsk.yaml", "does not hold"}},
		{name: "a testdata/rules directory holding no yaml test file fails, naming the directory", exit: 1,
			repo:   []change{writes("rules/metrics/disk.yaml", diskGroup), writes("testdata/rules/disk.yml", diskTest("0.9"))},
			naming: []string{"testdata/rules/", "no *.yaml test file"}},
		{name: "a test file promtool would skip beside a passing one fails, naming each skipped file", exit: 1,
			repo: []change{writes("rules/metrics/disk.yaml", diskGroup), writes("testdata/rules/disk.yaml", diskTest("0.9")),
				writes("testdata/rules/quiet.yml", diskTest("0.7")), writes("testdata/rules/nested/quiet.yaml", diskTest("0.7"))},
			naming: []string{"testdata/rules/quiet.yml is no *.yaml test file", "testdata/rules/nested/quiet.yaml is no *.yaml test file"}},
	})
}

func TestRunRuleTests_ABlockHoldingNoRuleTestPassesWithoutFetchingPromtool(t *testing.T) {
	repo, _ := gitRepo(t, writes("rules/metrics/disk.yaml", diskGroup))
	cache := t.TempDir()

	out, exit := runBash(t, []string{"XDG_CACHE_HOME=" + cache}, "run-rule-tests.sh", repo)

	wantNaming(t, "run-rule-tests.sh", out, exit, 0, "holds no rule test")
	if fetched, _ := filepath.Glob(filepath.Join(cache, "block-kit", "promtool-*")); len(fetched) > 0 {
		t.Errorf("run-rule-tests.sh fetched %v for a block holding no rule test", fetched)
	}
}
