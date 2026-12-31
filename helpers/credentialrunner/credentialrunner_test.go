package credentialrunner

import (
	"maps"
	"testing"
)

func TestBySize_GivesALabelForEachSizeTheRunnerPublishesAndNoneForTheOthers(t *testing.T) {
	const small, medium, large = `["pool-small"]`, `["pool-medium"]`, `["pool-large"]`
	for name, c := range map[string]struct{ runner, want map[string]string }{
		"a runner of three sizes gives three labels": {
			map[string]string{"runsOn": small, "runsOnMedium": medium, "runsOnLarge": large, "isolatesJobs": "true"},
			map[string]string{"small": small, "medium": medium, "large": large}},
		"a runner with one label gives the small size only": {map[string]string{"runsOn": small}, map[string]string{"small": small}},
		"an empty output is a size the runner lacks":        {map[string]string{"runsOn": small, "runsOnMedium": "", "runsOnLarge": large}, map[string]string{"small": small, "large": large}},
		"a runner with no outputs gives no size":            {nil, map[string]string{}},
	} {
		if got := BySize(c.runner); !maps.Equal(got, c.want) {
			t.Errorf("%s: BySize(%v) = %v; want %v", name, c.runner, got, c.want)
		}
	}
}

func TestFor_GivesTheBoundRunnerOnlyWhenItsIsolatesJobsReadsExactlyTrueAndOtherwiseGitHubsHostedOne(t *testing.T) {
	const own, hosted = `["pool-small"]`, `["ubuntu-latest"]`
	for name, c := range map[string][3]string{"an isolating runner takes the job": {"true", own, own}, "an empty isolatesJobs, as a missing one reads, gives the hosted runner": {"", own, hosted}, "false gives the hosted runner": {"false", own, hosted},
		"True is not exactly true, so it gives the hosted runner": {"True", own, hosted}, "an isolating runner with no label gives the hosted runner": {"true", "", hosted}, "a runner with no outputs gives the hosted runner": {"", "", hosted}} {
		if got := For(map[string]string{"isolatesJobs": c[0], "runsOn": c[1]}); got != c[2] {
			t.Errorf("%s: For = %s; want %s", name, got, c[2])
		}
	}
}
