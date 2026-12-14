package scripts_test

// open-kit-bumps.yml mints the bump App's token only for the repositories its caller lists, and skips the bump job while the App or the list is unset.

import "testing"

const createAppToken = "actions/create-github-app-token@64ab729a6294000f5aa4a4bc0b73d1f32bc45510"

// The action mints a token for every repository of the installation when owner is set and repositories is empty, so an unset list skips the job.
func TestOpenKitBumpsWorkflow_MintsTheTokenOnlyForTheListedRepositoriesAndOnlyOnceTheAppAndTheListAreSet(t *testing.T) {
	all := templateFields(t, "open-kit-bumps.yml")
	mint := stepOf(all, "bump", "uses", createAppToken)
	if mint == "" {
		t.Fatalf("open-kit-bumps.yml has no bump step using %s", createAppToken)
	}
	cases := []struct{ name, got, want string }{
		{"the token reaches only the repositories the caller's variable lists", fieldOf(all, mint+"with.repositories"), "${{ vars.MITSTACK_KIT_BUMP_REPOSITORIES }}"},
		{"the job runs only once both the App and the list of repositories are set", fieldOf(all, "jobs.bump.if"), "vars.MITSTACK_KIT_BUMP_APP_ID != '' && vars.MITSTACK_KIT_BUMP_REPOSITORIES != ''"},
	}
	checkFields(t, "open-kit-bumps.yml", "", cases)
}
