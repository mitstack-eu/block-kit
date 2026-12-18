package scripts_test

// credential-runner.sh passes the runner a credential job would take, credential-runs-on or else the CREDENTIAL_RUNS_ON variable, only when it is a runner GitHub hosts or the variable's own value, and fails naming the value and the variable otherwise.

import (
	"strings"
	"testing"
)

func TestCredentialRunner_PassesOnlyAHostedRunnerOrTheOrganisationsAcceptedOne(t *testing.T) {
	const hosted, pool = `["ubuntu-latest"]`, `["self-hosted","shared-pool"]`
	for _, c := range []struct{ name, requested, accepted, naming string }{
		{name: "a caller passing runs-on alone, with the variable naming a hosted runner, passes", accepted: hosted},
		{name: "a caller passing a hosted label beside the same variable passes", requested: hosted, accepted: hosted},
		{name: "a caller passing a hosted label with no variable set passes", requested: hosted},
		{name: "a caller passing a dated hosted label passes", requested: `["ubuntu-24.04"]`, accepted: hosted},
		{name: "a caller passing the variable's own value passes, since the variable is where the organisation accepts a runner", requested: pool, accepted: pool},
		{name: "a caller passing the variable's value spaced otherwise passes, since the two are compared as JSON", requested: `[ "self-hosted", "shared-pool" ]`, accepted: pool},
		{name: "a caller passing runs-on alone, with the variable naming its own runner, passes", accepted: pool},
		{name: "an organisation with no variable and a call with no input fails naming the missing variable", naming: "CREDENTIAL_RUNS_ON"},
		{name: "a caller passing a runner the variable does not name fails naming the value and the variable", requested: pool, accepted: hosted, naming: `credential-runs-on ["self-hosted","shared-pool"] is neither a runner GitHub hosts nor the CREDENTIAL_RUNS_ON variable's value ["ubuntu-latest"]`},
		{name: "a caller passing a runner group fails", requested: `{"group":"shared-pool"}`, accepted: hosted, naming: `{"group":"shared-pool"}`},
		{name: "a caller adding a label to a hosted one fails, since a job needs every label and no hosted runner carries the second", requested: `["ubuntu-latest","self-hosted"]`, accepted: hosted, naming: `["ubuntu-latest","self-hosted"]`},
		{name: "a caller passing a label outside a JSON list fails naming it", requested: "ubuntu-latest", accepted: hosted, naming: "is no JSON"},
		{name: "a variable that is no JSON, with no input, fails naming it", accepted: "shared-pool", naming: "is no JSON"},
		{name: "a variable holding null, with no input, fails rather than matching itself", accepted: "null", naming: "the CREDENTIAL_RUNS_ON variable null is no runner"},
		{name: "a caller passing an empty list beside the same variable fails, since no job runs on no label", requested: "[]", accepted: "[]", naming: "is no runner"},
		{name: "a caller passing a hosted label with a trailing newline fails, since no runner carries that label", requested: `["ubuntu-latest\n"]`, accepted: hosted, naming: "is no runner"},
		{name: "a caller passing a runner group with an empty name beside the same variable fails", requested: `{"group":""}`, accepted: `{"group":""}`, naming: "is no runner"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, exit := runBash(t, []string{"REQUESTED=" + c.requested, "ACCEPTED=" + c.accepted}, "credential-runner.sh")

			if (exit == 0) != (c.naming == "") || !strings.Contains(out, c.naming) {
				t.Errorf("REQUESTED=%q ACCEPTED=%q: exit %d, output:\n%s\nwant passing=%v naming %q", c.requested, c.accepted, exit, out, c.naming == "", c.naming)
			}
		})
	}
}
