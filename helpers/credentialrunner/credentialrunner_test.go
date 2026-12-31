package credentialrunner

import (
	"maps"
	"testing"
)

func TestBySize_GivesALabelForEachSizeTheRunnerPublishesAndNoneForTheOthers(t *testing.T) {
	for name, c := range map[string][2]map[string]string{
		"a runner of three sizes gives three labels":        {{"runsOn": `["s"]`, "runsOnMedium": `["m"]`, "runsOnLarge": `["l"]`, "isolatesJobs": "true"}, {"small": `["s"]`, "medium": `["m"]`, "large": `["l"]`}},
		"a runner with one label gives the small size only": {{"runsOn": `["s"]`}, {"small": `["s"]`}},
		"an empty output is a size the runner lacks":        {{"runsOn": `["s"]`, "runsOnMedium": "", "runsOnLarge": `["l"]`}, {"small": `["s"]`, "large": `["l"]`}},
		"a runner with no outputs gives no size":            {nil, {}},
	} {
		if got := BySize(c[0]); !maps.Equal(got, c[1]) {
			t.Errorf("%s: BySize(%v) = %v; want %v", name, c[0], got, c[1])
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
