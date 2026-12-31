package credentialrunner

import "cmp"

const Hosted = `["ubuntu-latest"]`

func For(runner map[string]string) string {
	if runner["isolatesJobs"] == "true" {
		return cmp.Or(runner["runsOn"], Hosted)
	}
	return Hosted
}

// BySize returns the bound runner's label for each of the sizes small, medium and large it publishes one for, for a job that holds no credential.
func BySize(runner map[string]string) map[string]string {
	labels := map[string]string{}
	for size, output := range map[string]string{"small": "runsOn", "medium": "runsOnMedium", "large": "runsOnLarge"} {
		if label := runner[output]; label != "" {
			labels[size] = label
		}
	}
	return labels
}
