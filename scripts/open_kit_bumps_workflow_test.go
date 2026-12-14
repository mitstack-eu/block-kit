package scripts_test

// open-kit-bumps.yml mints the bump App's token only for the repositories its caller lists, once a step has checked that list, and runs whenever the App is set.

import (
	"strconv"
	"testing"
)

const createAppToken = "actions/create-github-app-token@64ab729a6294000f5aa4a4bc0b73d1f32bc45510"

// The action mints a token for every repository of the installation when owner is set and repositories is empty, so the mint reads only a checked list.
func TestOpenKitBumpsWorkflow_MintsTheTokenOnlyForTheCheckedListOfRepositories(t *testing.T) {
	all := templateFields(t, "open-kit-bumps.yml")
	mint := stepAt(all, "bump", "uses", createAppToken)
	check := stepAt(all, "bump", "id", "repositories")
	if mint < 0 || check < 0 {
		t.Fatalf("open-kit-bumps.yml bump steps: mint at %d, list check at %d, want both", mint, check)
	}
	mintStep := "jobs.bump.steps." + strconv.Itoa(mint) + "."
	checkStep := "jobs.bump.steps." + strconv.Itoa(check) + "."
	cases := []struct{ name, got, want string }{
		{"the token reaches only the repositories the check printed", fieldOf(all, mintStep+"with.repositories"), "${{ steps.repositories.outputs.list }}"},
		{"the list is checked before the token is minted", strconv.FormatBool(check < mint), "true"},
		{"the check reads the caller's variable through its environment", fieldOf(all, checkStep+"env.MITSTACK_KIT_BUMP_REPOSITORIES"), "${{ vars.MITSTACK_KIT_BUMP_REPOSITORIES }}"},
		{"the check runs in bash with errexit, so a refused list fails the job", fieldOf(all, checkStep+"shell"), "bash"},
		{"the check writes the script's cleaned list as its output and interpolates nothing", fieldOf(all, checkStep+"run"), "list=$(bash scripts/open-kit-bumps.sh --token-repositories)\necho \"list=$list\" >>\"$GITHUB_OUTPUT\""},
		{"the job runs whenever the App is set, so a missing list fails loudly", fieldOf(all, "jobs.bump.if"), "vars.MITSTACK_KIT_BUMP_APP_ID != ''"},
	}
	checkFields(t, "open-kit-bumps.yml", "", cases)
}
