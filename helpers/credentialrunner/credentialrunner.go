package credentialrunner

import "cmp"

const Hosted = `["ubuntu-latest"]`

func For(runner map[string]string) string {
	if runner["isolatesJobs"] == "true" {
		return cmp.Or(runner["runsOn"], Hosted)
	}
	return Hosted
}
