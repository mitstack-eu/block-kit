package scripts_test

// The Go CI template and its security workflows push only what every gate passed, sign in a job that runs no caller code, and give a caller no input or file that loosens a scan.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func templateFields(t *testing.T, name string) map[string]string {
	t.Helper()
	return workflowFields(readFile(t, "../.github/workflows/"+name))
}

func jobSteps(all map[string]string, job string) []map[string]string {
	return listItems(all, "jobs."+job+".steps")
}

// listItems returns the fields of every item in the list at path, one map per item, keyed below the item.
func listItems(all map[string]string, path string) []map[string]string {
	var items []map[string]string
	for i := 0; ; i++ {
		prefix := path + "." + strconv.Itoa(i)
		if _, ok := all[prefix]; !ok {
			return items
		}
		item := map[string]string{}
		for p, v := range all {
			if rest, ok := strings.CutPrefix(p, prefix+"."); ok {
				item[rest] = v
			}
		}
		items = append(items, item)
	}
}

func jobsOf(all map[string]string) []string {
	var jobs []string
	for path := range all {
		parts := strings.Split(path, ".")
		if len(parts) == 2 && parts[0] == "jobs" {
			jobs = append(jobs, parts[1])
		}
	}
	slices.Sort(jobs)
	return jobs
}

func needsOf(all map[string]string, job string) []string {
	v := strings.Trim(fieldOf(all, "jobs."+job+".needs"), "[]")
	var needs []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" && n != "<absent>" {
			needs = append(needs, n)
		}
	}
	return needs
}

var pinnedAction = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

func TestGoTemplateWorkflows_PinEveryActionKeepNoCheckoutTokenAndPutNoExpressionInARunLine(t *testing.T) {
	for _, name := range []string{"ci-go.yml", "security.yml", "scan-sbom.yml"} {
		all := templateFields(t, name)
		for _, job := range jobsOf(all) {
			for i, step := range jobSteps(all, job) {
				where := name + " " + job + " step " + strconv.Itoa(i)
				if uses := step["uses"]; uses != "" && !pinnedAction.MatchString(uses) {
					t.Errorf("%s uses %q; want an action pinned by its full commit sha", where, uses)
				}
				if strings.HasPrefix(step["uses"], "actions/checkout@") && step["with.persist-credentials"] != "false" {
					t.Errorf("%s checks out with persist-credentials %q; want false", where, step["with.persist-credentials"])
				}
				if strings.Contains(step["run"], "${{") {
					t.Errorf("%s run line holds an expression; want each value passed through env:\n%s", where, step["run"])
				}
			}
		}
		if fieldOf(all, "permissions") != "{}" {
			t.Errorf("%s top-level permissions = %q; want {}, so each job grants only what it needs", name, fieldOf(all, "permissions"))
		}
	}
}

func TestGoTemplate_TakesTheImagesARegistryALoginMethodAndOneExtraCheck(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	cases := []struct{ name, got, want string }{
		{"a caller passes its images as JSON", fieldOf(all, "on.workflow_call.inputs.images.required") + " " + fieldOf(all, "on.workflow_call.inputs.images.type"), "true string"},
		{"a caller passes the registry address, naming no vendor by default", fieldOf(all, "on.workflow_call.inputs.registry.type") + " " + fieldOf(all, "on.workflow_call.inputs.registry.default"), "string ''"},
		{"a caller passes a login method", fieldOf(all, "on.workflow_call.inputs.login.type") + " " + fieldOf(all, "on.workflow_call.inputs.login.default"), "string ''"},
		{"a caller turns signing off only by its sign input", fieldOf(all, "on.workflow_call.inputs.sign.type") + " " + fieldOf(all, "on.workflow_call.inputs.sign.default"), "boolean true"},
		{"a caller adds one extra check", fieldOf(all, "on.workflow_call.inputs.extra-check.type") + " " + fieldOf(all, "on.workflow_call.inputs.extra-check.default"), "string ''"},
		{"a caller sets its coverage floor", fieldOf(all, "on.workflow_call.inputs.coverage-floor.type"), "number"},
		{"the template hands the pushed digests to its caller", fieldOf(all, "on.workflow_call.outputs.digests.value"), "${{ jobs.push.outputs.digests }}"},
		{"the template runs the security workflow from its own repository and commit, not its caller's", fieldOf(all, "jobs.security.uses"), "$/.github/workflows/security.yml"},
		{"the report runs whatever failed before it", fieldOf(all, "jobs.report.if"), "always()"},
	}
	checkFields(t, "ci-go.yml", "", cases)
	for _, input := range []string{"severity", "ignore-unfixed", "exceptions", "skip", "trivyignore", "config"} {
		if v := fieldOf(all, "on.workflow_call.inputs."+input); v != "<absent>" {
			t.Errorf("ci-go.yml takes an input %q; want no input that loosens a scan", input)
		}
	}
}

func TestGoTemplate_PushesOnlyAfterEveryGateAndNeverOnAPullRequestOrMergeQueue(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	needs := needsOf(all, "push")
	for _, gate := range []string{"build", "govulncheck", "image", "security"} {
		if !slices.Contains(needs, gate) {
			t.Errorf("ci-go.yml push needs %q; want it to need %s", needs, gate)
		}
	}
	cond := fieldOf(all, "jobs.push.if")
	for _, want := range []string{"github.event_name == 'push'", "github.event_name == 'workflow_dispatch'", "inputs.push"} {
		if !strings.Contains(cond, want) {
			t.Errorf("ci-go.yml push if = %q; want it to hold %q", cond, want)
		}
	}
	if strings.Contains(cond, "github.event_name !=") {
		t.Errorf("ci-go.yml push if = %q; want only the events it names to push, so an event added later never pushes", cond)
	}
	if strings.Contains(cond, "always()") || strings.Contains(cond, "failure()") {
		t.Errorf("ci-go.yml push if = %q; want no condition that runs it past a failed gate", cond)
	}
	if v := fieldOf(all, "jobs.sign.needs"); v != "push" {
		t.Errorf("ci-go.yml sign needs %q; want push, so only a pushed digest is signed", v)
	}
}

func TestGoTemplate_SignsInAJobThatChecksOutOnlyTheKit(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	if v := fieldOf(all, "jobs.sign.permissions.id-token"); v != "write" {
		t.Errorf("ci-go.yml sign permissions.id-token = %q; want write, for the keyless signature", v)
	}
	for _, job := range jobsOf(all) {
		if !slices.Contains([]string{"source", "push", "sign"}, job) && fieldOf(all, "jobs."+job+".permissions.id-token") == "write" {
			t.Errorf("ci-go.yml %s grants id-token: write; want it on source, push and sign alone, none of which runs the caller's code", job)
		}
	}
	steps := jobSteps(all, "sign")
	if len(steps) == 0 {
		t.Fatal("ci-go.yml has no sign job")
	}
	for i, step := range steps {
		if strings.HasPrefix(step["uses"], "actions/checkout@") && step["with.repository"] != "mitstack-eu/block-kit" {
			t.Errorf("ci-go.yml sign step %d checks out %q; want the kit alone, so no caller code runs beside the signing token", i, step["with.repository"])
		}
		if strings.HasPrefix(step["uses"], "actions/download-artifact@") || strings.Contains(step["run"], "EXTRA_CHECK") {
			t.Errorf("ci-go.yml sign step %d runs caller material: %v", i, step)
		}
	}
	var signs bool
	for _, step := range steps {
		signs = signs || strings.Contains(step["run"], "scripts/sign-images.sh")
	}
	if !signs {
		t.Error("ci-go.yml sign job never runs scripts/sign-images.sh, which signs and verifies")
	}
}

func TestSecurityWorkflow_RunsEachScannerBehindThePolicyAndCachesItsDatabaseForADay(t *testing.T) {
	all := templateFields(t, "security.yml")
	if v := fieldOf(all, "on.workflow_call"); v == "<absent>" {
		t.Fatal("security.yml is not callable")
	}
	tools := fieldOf(all, "jobs.scan.strategy.matrix.tool")
	for _, tool := range []string{"gitleaks", "osv-scanner", "trivy-config", "semgrep", "zizmor"} {
		if !strings.Contains(tools, tool) {
			t.Errorf("security.yml scan matrix = %q; want %s", tools, tool)
		}
	}
	if v := fieldOf(all, "jobs.scan.strategy.fail-fast"); v != "false" {
		t.Errorf("security.yml fail-fast = %q; want false, so every scanner reports", v)
	}
	if !slices.Contains(needsOf(all, "scan"), "policy") {
		t.Errorf("security.yml scan needs %q; want policy, which refuses a silencing file first", needsOf(all, "scan"))
	}
	var policy, cache bool
	for _, step := range jobSteps(all, "policy") {
		policy = policy || strings.Contains(step["run"], "scripts/refuse-silencers.sh")
	}
	for _, step := range jobSteps(all, "scan") {
		cache = cache || strings.HasPrefix(step["uses"], "actions/cache@") && strings.Contains(step["with.key"], "-db-") && strings.Contains(step["with.key"], "steps.day.outputs.day")
	}
	if !policy {
		t.Error("security.yml policy job never runs scripts/refuse-silencers.sh")
	}
	if !cache {
		t.Error("security.yml scan job caches no scanner database under a daily key")
	}
}

func TestSecurityWorkflow_HandsGitleaksTheDefaultBranchAndNeverScansTheWholeTree(t *testing.T) {
	all := templateFields(t, "security.yml")
	var named bool
	for i, step := range jobSteps(all, "scan") {
		named = named || strings.Contains(step["env.SCAN_DEFAULT_REF"], "github.event.repository.default_branch")
		if strings.Contains(step["run"], "whole tree") {
			t.Errorf("security.yml scan step %d still falls back to the whole tree: %q", i, step["run"])
		}
	}
	if !named {
		t.Error("security.yml scan job hands gitleaks no SCAN_DEFAULT_REF naming the default branch, so a run with no range cannot find where its branch began")
	}
}

func TestGoTemplate_HandsItsGoVersionAndSignerToTheScansAndThePush(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	if v := fieldOf(all, "jobs.security.with.go-version"); v != "${{ inputs.go-version }}" {
		t.Errorf("ci-go.yml security with.go-version = %q; want the caller's go-version, so the scans build with the Go the build used", v)
	}
	var push bool
	for _, step := range jobSteps(all, "push") {
		if strings.Contains(step["run"], "scripts/push-images.sh") {
			push = strings.Contains(step["run"], `"$IDENTITY"`) && step["env.IDENTITY"] == "${{ github.server_url }}/${{ job.workflow_ref }}"
		}
	}
	if !push {
		t.Error("ci-go.yml push never hands push-images.sh the template's signer identity, so a re-run cannot tell a signed tag it may reuse")
	}
}

func TestScanSBOMWorkflow_ScansAStoredSBOMWithTheTemplatesGate(t *testing.T) {
	all := templateFields(t, "scan-sbom.yml")
	if v := fieldOf(all, "on.workflow_call.inputs.sbom.required"); v != "true" {
		t.Errorf("scan-sbom.yml sbom input required = %q; want true", v)
	}
	var scans bool
	for _, job := range jobsOf(all) {
		for _, step := range jobSteps(all, job) {
			scans = scans || strings.Contains(step["run"], "scripts/scan-sbom.sh")
		}
	}
	if !scans {
		t.Error("scan-sbom.yml never runs scripts/scan-sbom.sh")
	}
}

func TestScanSBOM_FailsAStoredSBOMHoldingAFixableVulnerability(t *testing.T) {
	sbom := t.TempDir() + "/app.cdx.json"
	writeFile(t, sbom, `{"bomFormat":"CycloneDX","components":[]}`)
	for _, c := range []struct {
		name, report, trivyExit string
		exit                    int
	}{{"a clean SBOM passes", `{"Results":[]}`, "0", 0}, {"a fixable vulnerability fails", fixableImage, "0", 1}, {"a scan exiting 1 with a clean report fails", `{"Results":[]}`, "1", 2}} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"trivy"})
			g.answer("trivy", c.report, c.trivyExit)

			text, exit := g.run(nil, "scan-sbom.sh", sbom, t.TempDir())

			wantNaming(t, "scan-sbom.sh", text, exit, c.exit)
			args := g.args("trivy")
			if args[0] != "sbom" || !slices.Contains(args, sbom) {
				t.Errorf("trivy args = %q; want trivy sbom on the stored file", args)
			}
			for _, flag := range []string{"--config", "--ignorefile"} {
				if !emptyFlag(args, flag) {
					t.Errorf("trivy sbom args %q; want %s \"\", so no file where the rescan runs is read", args, flag)
				}
			}
		})
	}
}

// stepIndex returns the index of the first step for which match holds, or -1.
func stepIndex(steps []map[string]string, match func(map[string]string) bool) int {
	return slices.IndexFunc(steps, match)
}

func runs(script string) func(map[string]string) bool {
	return func(step map[string]string) bool { return strings.Contains(step["run"], script) }
}

func uses(action string) func(map[string]string) bool {
	return func(step map[string]string) bool { return strings.HasPrefix(step["uses"], action+"@") }
}

func TestGoTemplate_TakesTheGenericInputsEveryCallerMayUseWithDefaultsThatChangeNothing(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	input := func(name string) string {
		return fieldOf(all, "on.workflow_call.inputs."+name+".type") + " " + fieldOf(all, "on.workflow_call.inputs."+name+".default")
	}
	checkFields(t, "ci-go.yml", "", []struct{ name, got, want string }{
		{"repository names the code to build, by default the caller's own", input("repository"), "string ''"},
		{"ref names the commit to build, by default the caller's own", input("ref"), "string ''"},
		{"checkout-token-url names the route that exchanges the run's identity", input("checkout-token-url"), "string ''"},
		{"checkout-token-audience names the audience of that identity", input("checkout-token-audience"), "string ''"},
		{"runs-on lists the runner labels of every job holding no OIDC grant", input("runs-on"), `string '["ubuntu-latest"]'`},
		{"credential-runs-on lists the runner labels of every job holding one", input("credential-runs-on"), `string '["ubuntu-latest"]'`},
		{"setup is a command run before the build and tests", input("setup"), "string ''"},
		{"race runs the tests with the race detector", input("race"), "boolean false"},
		{"private-images fails a push whose image reads as public", input("private-images"), "boolean false"},
		{"refuse-fixable-exceptions refuses an exception for a fixable vulnerability", input("refuse-fixable-exceptions"), "boolean false"},
		{"the template outputs the joined coverage", fieldOf(all, "on.workflow_call.outputs.coverage.value"), "${{ jobs.build.outputs.coverage }}"},
		{"the template outputs each image's base images", fieldOf(all, "on.workflow_call.outputs.base-images.value"), "${{ jobs.image.outputs.base-images }}"},
		{"the template outputs each gate's result and the verdict", fieldOf(all, "on.workflow_call.outputs.gates.value"), "${{ jobs.report.outputs.gates }}"},
	})
}

func TestGoTemplate_OneSourceJobExchangesTheIdentityAndHandsTheCodeOnSoNoJobRunningItCanMintOne(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	checkFields(t, "ci-go.yml", "source ", []struct{ name, got, want string }{
		{"holds the OIDC grant", fieldOf(all, "jobs.source.permissions.id-token"), "write"},
		{"reads contents", fieldOf(all, "jobs.source.permissions.contents"), "read"},
		{"runs on the credential runners", fieldOf(all, "jobs.source.runs-on"), "${{ fromJSON(inputs.credential-runs-on) }}"},
		{"outputs the commit it checked out", fieldOf(all, "jobs.source.outputs.commit"), "${{ steps.commit.outputs.commit || steps.fetch.outputs.commit }}"},
	})
	steps := jobSteps(all, "source")
	fetch := stepIndex(steps, runs("scripts/fetch-source.sh"))
	if fetch < 0 {
		t.Fatal("ci-go.yml source job never runs scripts/fetch-source.sh")
	}
	for key, want := range map[string]string{
		"id": "fetch", "if": "inputs.repository != ''", "env.REPOSITORY": "${{ inputs.repository }}", "env.REF": "${{ inputs.ref }}",
		"env.CHECKOUT_TOKEN_URL": "${{ inputs.checkout-token-url }}", "env.CHECKOUT_TOKEN_AUDIENCE": "${{ inputs.checkout-token-audience }}",
	} {
		if got := steps[fetch][key]; got != want {
			t.Errorf("ci-go.yml source fetch-source step %s = %q; want %q", key, got, want)
		}
	}
	upload := stepIndex(steps, func(s map[string]string) bool {
		return uses("actions/upload-artifact")(s) && s["with.name"] == "ci-go-source"
	})
	if upload < fetch || steps[upload]["if"] != "inputs.repository != ''" {
		t.Errorf("ci-go.yml source job uploads no ci-go-source artifact after the fetch, only when a repository is named: %v", steps)
	}
	for i, step := range steps {
		for _, caller := range []string{"build-go.sh", "image-gates.sh", "scan-govulncheck.sh", "SETUP", "EXTRA_CHECK", "setup-go"} {
			if strings.Contains(step["run"], caller) || strings.Contains(step["uses"], caller) || step["env."+caller] != "" {
				t.Errorf("ci-go.yml source step %d runs %s beside the OIDC grant", i, caller)
			}
		}
	}
	for _, job := range jobsOf(all) {
		if job == "source" {
			continue
		}
		for i, step := range jobSteps(all, job) {
			if step["env.CHECKOUT_TOKEN_URL"] != "" || strings.Contains(step["run"], "fetch-source.sh") {
				t.Errorf("ci-go.yml %s step %d exchanges a checkout token; want the source job alone to", job, i)
			}
		}
	}
	for _, job := range []string{"build", "govulncheck", "image", "security"} {
		if !slices.Contains(needsOf(all, job), "source") {
			t.Errorf("ci-go.yml %s needs %q; want source, whose artifact holds the named code", job, needsOf(all, job))
		}
	}
	for _, job := range []string{"build", "govulncheck", "image"} {
		steps := jobSteps(all, job)
		own := stepIndex(steps, func(s map[string]string) bool { return uses("actions/checkout")(s) && s["with.repository"] == "" })
		download := stepIndex(steps, func(s map[string]string) bool {
			return uses("actions/download-artifact")(s) && s["with.name"] == "ci-go-source"
		})
		unpack := stepIndex(steps, runs("source.tar"))
		switch {
		case own < 0 || steps[own]["if"] != "inputs.repository == ''" || steps[own]["with.ref"] != "${{ inputs.ref }}":
			t.Errorf("ci-go.yml %s checks out the caller's tree with no ref input, or when a repository is named: %v", job, steps)
		case download < 0 || steps[download]["if"] != "inputs.repository != ''":
			t.Errorf("ci-go.yml %s never downloads ci-go-source when a repository is named", job)
		case unpack < download || steps[unpack]["if"] != "inputs.repository != ''":
			t.Errorf("ci-go.yml %s never unpacks source.tar after downloading it", job)
		}
	}
	checkFields(t, "ci-go.yml", "security ", []struct{ name, got, want string }{
		{"scans the commit the ref input names", fieldOf(all, "jobs.security.with.ref"), "${{ inputs.ref }}"},
		{"scans the source job's artifact when a repository is named", fieldOf(all, "jobs.security.with.source-artifact"), "${{ inputs.repository != '' && 'ci-go-source' || '' }}"},
	})
}

func TestGoTemplate_PushesOnARepositoryDispatchAndTagsTheCommitTheSourceJobCheckedOut(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	if cond := fieldOf(all, "jobs.push.if"); !strings.Contains(cond, "github.event_name == 'repository_dispatch'") {
		t.Errorf("ci-go.yml push if = %q; want repository_dispatch among the events that push", cond)
	}
	if !slices.Contains(needsOf(all, "push"), "source") {
		t.Errorf("ci-go.yml push needs %q; want source, whose commit names the tag", needsOf(all, "push"))
	}
	steps := jobSteps(all, "push")
	push := stepIndex(steps, runs("scripts/push-images.sh"))
	if push < 0 {
		t.Fatal("ci-go.yml push job never runs scripts/push-images.sh")
	}
	if steps[push]["env.COMMIT"] != "${{ needs.source.outputs.commit }}" || !strings.Contains(steps[push]["run"], `"$COMMIT"`) || strings.Contains(steps[push]["run"], "GITHUB_SHA") {
		t.Errorf("ci-go.yml push tags with %q, env COMMIT %q; want the source job's commit, not the run's own", steps[push]["run"], steps[push]["env.COMMIT"])
	}
	if got := steps[push]["env.PRIVATE_IMAGES"]; got != "${{ inputs.private-images }}" {
		t.Errorf("ci-go.yml push env PRIVATE_IMAGES = %q; want the private-images input", got)
	}
}

func TestGoTemplate_RunsEachJobOnTheRunnersItsGrantAllows(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	for job, want := range map[string]string{
		"build": "${{ fromJSON(inputs.runs-on) }}", "govulncheck": "${{ fromJSON(inputs.runs-on) }}", "image": "${{ fromJSON(inputs.runs-on) }}",
		"report": "${{ fromJSON(inputs.runs-on) }}", "source": "${{ fromJSON(inputs.credential-runs-on) }}",
		"push": "${{ fromJSON(inputs.credential-runs-on) }}", "sign": "${{ fromJSON(inputs.credential-runs-on) }}",
	} {
		if got := fieldOf(all, "jobs."+job+".runs-on"); got != want {
			t.Errorf("ci-go.yml %s runs-on = %q; want %q", job, got, want)
		}
	}
	if got := fieldOf(all, "jobs.security.with.runs-on"); got != "${{ inputs.runs-on }}" {
		t.Errorf("ci-go.yml security with.runs-on = %q; want the runs-on input", got)
	}
	sec := templateFields(t, "security.yml")
	if got := fieldOf(sec, "on.workflow_call.inputs.runs-on.default"); got != `'["ubuntu-latest"]'` {
		t.Errorf("security.yml runs-on default = %q; want '[\"ubuntu-latest\"]'", got)
	}
	for _, job := range jobsOf(sec) {
		if got := fieldOf(sec, "jobs."+job+".runs-on"); got != "${{ fromJSON(inputs.runs-on) }}" {
			t.Errorf("security.yml %s runs-on = %q; want the runs-on input", job, got)
		}
		if got := fieldOf(sec, "jobs."+job+".permissions.id-token"); got != "<absent>" {
			t.Errorf("security.yml %s grants id-token %q; want no scan job able to mint an identity", job, got)
		}
	}
}

func TestGoTemplate_RunsTheSetupCommandAfterTheToolchainAndBeforeTheBuildAndPassesRaceAndCoverage(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	steps := jobSteps(all, "build")
	setupGo := stepIndex(steps, uses("actions/setup-go"))
	setup := stepIndex(steps, func(s map[string]string) bool { return s["env.SETUP"] != "" })
	build := stepIndex(steps, runs("scripts/build-go.sh"))
	if setup < 0 || build < 0 {
		t.Fatalf("ci-go.yml build job has no setup step (%d) or build step (%d)", setup, build)
	}
	if setup < setupGo || setup > build {
		t.Errorf("ci-go.yml build runs setup at step %d; want it after setup-go (%d) and before the build (%d)", setup, setupGo, build)
	}
	checkFields(t, "ci-go.yml", "build ", []struct{ name, got, want string }{
		{"runs setup only when given", steps[setup]["if"], "inputs.setup != ''"},
		{"hands setup the command through env", steps[setup]["env.SETUP"], "${{ inputs.setup }}"},
		{"runs the command as written", steps[setup]["run"], `bash -c "$SETUP"`},
		{"hands the build the race input", steps[build]["env.RACE"], "${{ inputs.race }}"},
		{"names the build step for its output", steps[build]["id"], "build"},
		{"outputs the joined coverage", fieldOf(all, "jobs.build.outputs.coverage"), "${{ steps.build.outputs.coverage }}"},
		{"grants setup no more than contents read", fieldOf(all, "jobs.build.permissions.id-token") + " " + fieldOf(all, "jobs.build.permissions.contents"), "<absent> read"},
	})
	for key := range steps[setup] {
		if strings.HasPrefix(key, "env.") && key != "env.SETUP" {
			t.Errorf("ci-go.yml setup step carries %s; want the command alone", key)
		}
	}
}

func TestGoTemplate_SignsInToECRWithTheRunnersOwnCredentialsWhenNoRoleIsNamed(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	for _, job := range []string{"push", "sign"} {
		steps := jobSteps(all, job)
		aws := stepIndex(steps, uses("aws-actions/configure-aws-credentials"))
		if aws < 0 {
			t.Errorf("ci-go.yml %s has no AWS credentials step", job)
			continue
		}
		if got := steps[aws]["if"]; got != "inputs.login == 'ecr' && inputs.aws-role != ''" {
			t.Errorf("ci-go.yml %s AWS credentials if = %q; want it skipped when no role is named, so the runner's own credentials log in", job, got)
		}
	}
}

func TestGoTemplate_HandsTheStrictExceptionSettingToEveryJudgingStep(t *testing.T) {
	const strict = "${{ inputs.refuse-fixable-exceptions }}"
	all := templateFields(t, "ci-go.yml")
	for job, script := range map[string]string{"govulncheck": "scripts/scan-govulncheck.sh", "image": "scripts/image-gates.sh"} {
		steps := jobSteps(all, job)
		if i := stepIndex(steps, runs(script)); i < 0 || steps[i]["env.REFUSE_FIXABLE_EXCEPTIONS"] != strict {
			t.Errorf("ci-go.yml %s never hands %s the refuse-fixable-exceptions input", job, script)
		}
	}
	if got := fieldOf(all, "jobs.security.with.refuse-fixable-exceptions"); got != strict {
		t.Errorf("ci-go.yml security with.refuse-fixable-exceptions = %q; want %q", got, strict)
	}
	sec := templateFields(t, "security.yml")
	if got := fieldOf(sec, "on.workflow_call.inputs.refuse-fixable-exceptions.type") + " " + fieldOf(sec, "on.workflow_call.inputs.refuse-fixable-exceptions.default"); got != "boolean false" {
		t.Errorf("security.yml refuse-fixable-exceptions = %q; want boolean false", got)
	}
	steps := jobSteps(sec, "scan")
	if i := stepIndex(steps, runs("scripts/scan-source.sh")); i < 0 || steps[i]["env.REFUSE_FIXABLE_EXCEPTIONS"] != strict {
		t.Error("security.yml scan never hands scan-source.sh the refuse-fixable-exceptions input")
	}
}

func TestSecurityWorkflow_ScansTheNamedRefOrTheSourceArtifactWithItsOwnHistory(t *testing.T) {
	all := templateFields(t, "security.yml")
	checkFields(t, "security.yml", "", []struct{ name, got, want string }{
		{"takes the ref to scan", fieldOf(all, "on.workflow_call.inputs.ref.type") + " " + fieldOf(all, "on.workflow_call.inputs.ref.default"), "string ''"},
		{"takes the artifact holding the code", fieldOf(all, "on.workflow_call.inputs.source-artifact.type") + " " + fieldOf(all, "on.workflow_call.inputs.source-artifact.default"), "string ''"},
	})
	for _, job := range []string{"policy", "scan"} {
		steps := jobSteps(all, job)
		own := stepIndex(steps, func(s map[string]string) bool { return uses("actions/checkout")(s) && s["with.repository"] == "" })
		download := stepIndex(steps, uses("actions/download-artifact"))
		unpack := stepIndex(steps, runs("source.tar"))
		switch {
		case own < 0 || steps[own]["if"] != "inputs.source-artifact == ''" || steps[own]["with.ref"] != "${{ inputs.ref }}":
			t.Errorf("security.yml %s checks out the caller's tree with no ref, or even when an artifact is named: %v", job, steps)
		case download < 0 || steps[download]["if"] != "inputs.source-artifact != ''" || steps[download]["with.name"] != "${{ inputs.source-artifact }}":
			t.Errorf("security.yml %s never downloads the named source artifact", job)
		case unpack < download || steps[unpack]["if"] != "inputs.source-artifact != ''":
			t.Errorf("security.yml %s never unpacks source.tar after downloading it", job)
		}
	}
	steps := jobSteps(all, "scan")
	if i := stepIndex(steps, runs("scripts/scan-source.sh")); i < 0 || steps[i]["env.SCAN_DEFAULT_REF"] != "origin/${{ inputs.source-artifact != '' && 'HEAD' || github.event.repository.default_branch }}" {
		t.Error("security.yml scan names no default branch the fetched history holds, so gitleaks on a named repository cannot find where its branch began")
	}
}

func TestGoTemplate_ReportsTheNamedRepositoryAndCommitAndOutputsTheGatesAndBaseImages(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	if !slices.Contains(needsOf(all, "report"), "source") {
		t.Errorf("ci-go.yml report needs %q; want source", needsOf(all, "report"))
	}
	steps := jobSteps(all, "report")
	write := stepIndex(steps, runs("securitygate report"))
	gates := stepIndex(steps, func(s map[string]string) bool { return s["id"] == "gates" })
	if write < 0 || gates < write {
		t.Fatalf("ci-go.yml report writes no report (%d) or reads no gates after it (%d)", write, gates)
	}
	checkFields(t, "ci-go.yml", "report ", []struct{ name, got, want string }{
		{"names the built repository", steps[write]["env.REPOSITORY"], "${{ needs.source.outputs.repository || github.repository }}"},
		{"names the built commit", steps[write]["env.COMMIT"], "${{ needs.source.outputs.commit || github.sha }}"},
		{"reads the gates whatever failed", steps[gates]["if"], "always()"},
		{"outputs the gates", fieldOf(all, "jobs.report.outputs.gates"), "${{ steps.gates.outputs.gates }}"},
		{"outputs the base images", fieldOf(all, "jobs.image.outputs.base-images"), "${{ steps.images.outputs.base-images }}"},
	})
	if run := steps[write]["run"]; !strings.Contains(run, `-repository "$REPOSITORY" -commit "$COMMIT"`) {
		t.Errorf("ci-go.yml report run = %q; want -repository \"$REPOSITORY\" -commit \"$COMMIT\"", run)
	}
	if run := steps[gates]["run"]; !strings.Contains(run, "{gates, verdict}") || !strings.Contains(run, "GITHUB_OUTPUT") {
		t.Errorf("ci-go.yml report gates step = %q; want {gates, verdict} of the report written to GITHUB_OUTPUT", run)
	}
	images := jobSteps(all, "image")
	if i := stepIndex(images, runs("scripts/image-gates.sh")); i < 0 || images[i]["id"] != "images" || !strings.Contains(images[i]["run"], "base-images.json") {
		t.Error("ci-go.yml image step does not join each image's base-images.json into its output")
	}
}
