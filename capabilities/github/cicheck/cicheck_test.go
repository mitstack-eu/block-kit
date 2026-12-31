package cicheck_test

// A contribution is written as the JSON the ciCheckContribution output carries, and reads back as it was written.

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/cicheck"
)

func TestContribution_WritesAndReadsTheOutputsJSON(t *testing.T) {
	offered := cicheck.Contribution{Checks: []cicheck.Check{
		{Name: "lint", Uses: "acme/checks/.github/workflows/lint.yml@main", When: cicheck.OnPullRequest, With: map[string]string{"folder": "ui"}, NeedsAppRepo: true},
		{Name: "report", Uses: "acme/checks/.github/workflows/report.yml@main", When: cicheck.OnDelivery, Secrets: []string{"REPORT_TOKEN"}},
		{Name: "pages", When: cicheck.OnPullRequest, Script: "process.exit(0)\n", Runtime: cicheck.RuntimeNode, MustPass: true},
		{Name: "links", When: cicheck.OnPullRequest, Script: "exit 0\n", Runtime: cicheck.RuntimeBash},
	}}
	const want = `{"checks":[{"name":"lint","uses":"acme/checks/.github/workflows/lint.yml@main","when":"pull_request","with":{"folder":"ui"},"needsAppRepo":true},` +
		`{"name":"report","uses":"acme/checks/.github/workflows/report.yml@main","when":"delivery","secrets":["REPORT_TOKEN"]},` +
		`{"name":"pages","when":"pull_request","script":"process.exit(0)\n","runtime":"node","mustPass":true},` +
		`{"name":"links","when":"pull_request","script":"exit 0\n","runtime":"bash"}]}`
	written, err := json.Marshal(offered)
	var read cicheck.Contribution
	if err != nil || string(written) != want || json.Unmarshal(written, &read) != nil || !reflect.DeepEqual(read, offered) {
		t.Errorf("the contribution writes %s, %v, and reads back %+v; want %s", written, err, read, want)
	}
}
