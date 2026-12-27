package credentialrunner

import "testing"

func TestFor_GivesTheBoundRunnerOnlyWhenItsIsolatesJobsReadsExactlyTrueAndOtherwiseGitHubsHostedOne(t *testing.T) {
	const own, hosted = `["pool-small"]`, `["ubuntu-latest"]`
	for name, c := range map[string][3]string{"an isolating runner takes the job": {"true", own, own}, "an empty isolatesJobs, as a missing one reads, gives the hosted runner": {"", own, hosted}, "false gives the hosted runner": {"false", own, hosted},
		"True is not exactly true, so it gives the hosted runner": {"True", own, hosted}, "an isolating runner with no label gives the hosted runner": {"true", "", hosted}, "a runner with no outputs gives the hosted runner": {"", "", hosted}} {
		if got := For(map[string]string{"isolatesJobs": c[0], "runsOn": c[1]}); got != c[2] {
			t.Errorf("%s: For = %s; want %s", name, got, c[2])
		}
	}
}
