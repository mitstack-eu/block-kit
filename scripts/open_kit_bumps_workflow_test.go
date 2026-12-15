package scripts_test

import (
	"sort"
	"strconv"
	"strings"
	"testing"
)

const createAppToken = "actions/create-github-app-token@64ab729a6294000f5aa4a4bc0b73d1f32bc45510"

const planWritten = "${{ steps.plan.outputs.repositories }}"

const planNamesARepository = "${{ !cancelled() && steps.plan.outputs.repositories != '' }}"

// permissionsOf returns a step's permission inputs as name=level, sorted.
func permissionsOf(step map[string]string) string {
	var granted []string
	for key, level := range step {
		if name, ok := strings.CutPrefix(key, "with.permission-"); ok {
			granted = append(granted, name+"="+level)
		}
	}
	sort.Strings(granted)
	return strings.Join(granted, ",")
}

// Listing an installation's repositories needs a token across the installation, so the one such token reads only, and every write token names the repositories the plan derived from that listing.
func TestOpenKitBumpsWorkflow_MintsOneReadOnlyTokenAcrossTheInstallationAndWriteTokensOnlyForPlannedRepositories(t *testing.T) {
	all := templateFields(t, "open-kit-bumps.yml")
	steps := jobSteps(all, "bump")
	plan, bump := stepAt(all, "bump", "id", "plan"), stepAt(all, "bump", "id", "bump")
	var wide, writes []int
	for i, step := range steps {
		if step["uses"] != createAppToken {
			continue
		}
		if _, named := step["with.repositories"]; named {
			writes = append(writes, i)
		} else {
			wide = append(wide, i)
		}
	}
	if len(wide) != 1 {
		t.Fatalf("open-kit-bumps.yml mints %d tokens across the whole installation (steps %v), want exactly one", len(wide), wide)
	}
	read := wide[0]
	if len(writes) == 0 || plan < 0 || bump < 0 {
		t.Fatalf("open-kit-bumps.yml bump steps: write mints at %v, plan at %d, bump at %d, want all", writes, plan, bump)
	}
	readToken := "${{ steps." + steps[read]["id"] + ".outputs.token }}"
	cases := []struct{ name, got, want string }{
		{"the installation-wide token reads contents and metadata and nothing else", permissionsOf(steps[read]), "contents=read,metadata=read"},
		{"the installation-wide token belongs to the owner the workflow runs under", steps[read]["with.owner"], "${{ github.repository_owner }}"},
		{"the installation-wide token is revoked when the job ends", steps[read]["with.skip-token-revoke"], ""},
		{"the plan runs after the read-only mint", strconv.FormatBool(read < plan), "true"},
		{"the plan reads with the read-only token", steps[plan]["env.GH_TOKEN"], readToken},
		{"the plan runs the script's plan mode", strconv.FormatBool(strings.Contains(steps[plan]["run"], `bash scripts/open-kit-bumps.sh --plan "$RUNNER_TEMP/kit-bumps"`)), "true"},
		{"the bump's go commands fetch modules with the read-only token", steps[bump]["env.MODULE_READ_TOKEN"], readToken},
		{"the bump ends by running the script's bump mode on the plan", strconv.FormatBool(strings.HasSuffix(steps[bump]["run"], `bash scripts/open-kit-bumps.sh --bump "$RUNNER_TEMP/kit-bumps"`)), "true"},
		{"the bump runs only when the plan names a repository", steps[bump]["if"], planNamesARepository},
		{"the job runs whenever the App is set", fieldOf(all, "jobs.bump.if"), "vars.MITSTACK_KIT_BUMP_APP_ID != ''"},
	}
	for _, w := range writes {
		at := "write mint at step " + strconv.Itoa(w) + ": "
		cases = append(cases,
			struct{ name, got, want string }{at + "it names exactly the repositories the plan wrote", steps[w]["with.repositories"], planWritten},
			struct{ name, got, want string }{at + "it runs only when the plan names a repository, so an empty plan mints nothing", steps[w]["if"], planNamesARepository},
			struct{ name, got, want string }{at + "it writes contents, pull requests and workflows and nothing else", permissionsOf(steps[w]), "contents=write,pull-requests=write,workflows=write"},
			struct{ name, got, want string }{at + "it follows the plan", strconv.FormatBool(plan < w), "true"},
			struct{ name, got, want string }{at + "the bump holds its token", steps[bump]["env.GH_TOKEN"], "${{ steps." + steps[w]["id"] + ".outputs.token }}"},
		)
	}
	checkFields(t, "open-kit-bumps.yml", "", cases)
}

// The App's id is the only variable the job reads and its private key reaches the mints alone, so no list of repositories is typed anywhere and no step running go or git holds the key.
func TestOpenKitBumpsWorkflow_ReadsOnlyTheAppsIdAndHandsTheKeyOnlyToTheMints(t *testing.T) {
	all := templateFields(t, "open-kit-bumps.yml")
	for path, value := range all {
		for _, read := range strings.Split(value, "vars.")[1:] {
			if !strings.HasPrefix(read, "MITSTACK_KIT_BUMP_APP_ID") {
				t.Errorf("open-kit-bumps.yml %s reads a variable other than vars.MITSTACK_KIT_BUMP_APP_ID: %q", path, value)
			}
		}
		keyForTokenMint := strings.HasSuffix(path, ".with.private-key") && all[strings.TrimSuffix(path, "with.private-key")+"uses"] == createAppToken
		if strings.Contains(value, "secrets.") && !keyForTokenMint {
			t.Errorf("open-kit-bumps.yml %s reads a secret, want the private key handed to a token mint alone", path)
		}
	}
}
