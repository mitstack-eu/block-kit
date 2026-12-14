package scripts_test

// The Go CI template and its security workflows push only what every gate passed, sign in a job that runs no caller code, and give a caller no input or file that loosens a scan.

import (
	"fmt"
	"maps"
	"path/filepath"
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
		{"no input or event skips a gate job, so a merge runs every gate again", fieldOf(all, "jobs.build.if") + fieldOf(all, "jobs.govulncheck.if") + fieldOf(all, "jobs.image.if") + fieldOf(all, "jobs.security.if"), "<absent><absent><absent><absent>"},
		{"the push waits for every gate, and the signing for the push alone, so only a pushed digest is signed", fieldOf(all, "jobs.push.needs") + " " + fieldOf(all, "jobs.sign.needs"), "[source, build, govulncheck, image, security] push"},
	}
	checkFields(t, "ci-go.yml", "", cases)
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
	var signs bool
	for i, step := range jobSteps(all, "sign") {
		if strings.HasPrefix(step["uses"], "actions/checkout@") && step["with.repository"] != "mitstack-eu/block-kit" {
			t.Errorf("ci-go.yml sign step %d checks out %q; want the kit alone, so no caller code runs beside the signing token", i, step["with.repository"])
		}
		if strings.HasPrefix(step["uses"], "actions/download-artifact@") || strings.Contains(step["run"], "EXTRA_CHECK") {
			t.Errorf("ci-go.yml sign step %d runs caller material: %v", i, step)
		}
		signs = signs || strings.Contains(step["run"], "scripts/sign-images.sh")
	}
	if !signs {
		t.Error("ci-go.yml sign job never runs scripts/sign-images.sh, which signs and verifies")
	}
}

// The push job signs what the image job saved as this commit's build, so an image the template did not build is refused before any gate runs.
func TestGoTemplate_RefusesAnImageTheTemplateDidNotBuild(t *testing.T) {
	temp := t.TempDir()
	writeFile(t, filepath.Join(temp, "block-kit", "scripts", "image-gates.sh"), "echo gated\n")

	out, exit := runBash(t, []string{"RUNNER_TEMP=" + temp, `IMAGES=[{"name":"app","image":"block-kit-ci/app:old"}]`}, "-c", stepWhere(templateFields(t, "ci-go.yml"), "image", runs("scripts/image-gates.sh"))["run"])

	if exit == 0 || strings.Contains(out, "gated") || !strings.Contains(out, "app") {
		t.Errorf("exit %d, output:\n%s\nwant a failure naming the image app before any gate runs", exit, out)
	}
}

func TestSecurityWorkflow_RunsEachScannerBehindThePolicyAndCachesItsDatabaseForADay(t *testing.T) {
	all := templateFields(t, "security.yml")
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

// goSetups maps each job of all that sets up Go to the go.mod its setup-go steps read, or to "typed <version>" for a step given a version.
func goSetups(all map[string]string) map[string]string {
	got := map[string]string{}
	for _, job := range jobsOf(all) {
		for _, step := range slices.DeleteFunc(jobSteps(all, job), func(s map[string]string) bool { return !uses("actions/setup-go")(s) }) {
			file := step["with.go-version-file"]
			if typed, ok := step["with.go-version"]; ok {
				file = "typed " + typed
			}
			got[job] = strings.TrimSpace(got[job] + " " + file)
		}
	}
	return got
}

// The caller's code builds and is scanned with the Go its own go.mod names, so govulncheck reports the standard library the build used, and the template's tools build with the Go the kit's go.mod names.
func TestGoTemplate_EveryGoSetupReadsItsGoFromAGoMod(t *testing.T) {
	const kitMoved = "${{ runner.temp }}/block-kit/go.mod"
	for file, want := range map[string]map[string]string{
		"ci-go.yml":    {"build": "go.mod", "govulncheck": "go.mod", "image": kitMoved, "report": "go.mod"},
		"security.yml": {"policy": kitMoved, "scan": kitMoved, "report": "go.mod"},
	} {
		if got := goSetups(templateFields(t, file)); !maps.Equal(got, want) {
			t.Errorf("%s sets up Go from %q; want %q", file, got, want)
		}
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

func runs(script string) func(map[string]string) bool {
	return func(step map[string]string) bool { return strings.Contains(step["run"], script) }
}

func uses(action string) func(map[string]string) bool {
	return func(step map[string]string) bool { return strings.HasPrefix(step["uses"], action+"@") }
}

func moves(action, artifact string) func(map[string]string) bool {
	return func(step map[string]string) bool { return uses(action)(step) && step["with.name"] == artifact }
}

func withID(id string) func(map[string]string) bool {
	return func(step map[string]string) bool { return step["id"] == id }
}

// pinnedRef is the commit the source job resolved a named ref to, so a branch moving mid-run changes no job's checkout.
const pinnedRef = "${{ inputs.ref && needs.source.outputs.commit || '' }}"

// stepWhere returns the fields of job's first step for which match holds, or no field when none does.
func stepWhere(all map[string]string, job string, match func(map[string]string) bool) map[string]string {
	steps := jobSteps(all, job)
	if i := slices.IndexFunc(steps, match); i >= 0 {
		return steps[i]
	}
	return map[string]string{}
}

func inputOf(all map[string]string, name string) string {
	return fieldOf(all, "on.workflow_call.inputs."+name+".type") + " " + fieldOf(all, "on.workflow_call.inputs."+name+".default")
}

func TestGoTemplate_TakesTheGenericInputsAndHandsEachToTheStepThatUsesIt(t *testing.T) {
	ci, sec := templateFields(t, "ci-go.yml"), templateFields(t, "security.yml")
	const strict = "${{ inputs.refuse-fixable-exceptions }}"
	fetch := stepWhere(ci, "source", runs("scripts/fetch-source.sh"))
	hasSetup := func(s map[string]string) bool { return s["env.SETUP"] != "" }
	setup, build := stepWhere(ci, "build", hasSetup), stepWhere(ci, "build", runs("scripts/build-go.sh"))
	steps, setupAt := jobSteps(ci, "build"), slices.IndexFunc(jobSteps(ci, "build"), hasSetup)
	order := slices.IndexFunc(steps, uses("actions/setup-go")) < setupAt && setupAt < slices.IndexFunc(steps, runs("scripts/build-go.sh"))
	variables := len(slices.DeleteFunc(slices.Collect(maps.Keys(setup)), func(k string) bool { return !strings.HasPrefix(k, "env.") }))
	push, report, gates := stepWhere(ci, "push", runs("scripts/push-images.sh")), stepWhere(ci, "report", runs("securitygate report")), stepWhere(ci, "report", withID("gates"))
	notInput := func(k string) bool { return strings.Count(k, ".") != 3 || !strings.Contains(k, ".inputs.") }
	scan, scanned, secReport := stepWhere(sec, "scan", runs("scripts/scan-source.sh")), stepWhere(sec, "policy", withID("scanned")), stepWhere(sec, "report", runs("securitygate report"))
	checkFields(t, "ci-go.yml or security.yml", "", []struct{ name, got, want string }{
		{"the two workflows take these inputs alone, so a new one, a loosening one included, fails here until it is reviewed and listed", strings.ReplaceAll(fmt.Sprint(slices.DeleteFunc(slices.Sorted(maps.Keys(ci)), notInput), " ", slices.DeleteFunc(slices.Sorted(maps.Keys(sec)), notInput)), "on.workflow_call.inputs.", ""), "[aws-region aws-role checkout-token-audience checkout-token-url coverage-floor credential-runs-on extra-check images login private-images push race ref refuse-fixable-exceptions registry repository runs-on setup sign] [ref refuse-fixable-exceptions report runs-on source-artifact]"},
		{"repository, ref, checkout-token-url and checkout-token-audience name the code to build, by default the caller's own, and the route and audience that exchange the run's identity",
			inputOf(ci, "repository") + " " + inputOf(ci, "ref") + " " + inputOf(ci, "checkout-token-url") + " " + inputOf(ci, "checkout-token-audience"), "string '' string '' string '' string ''"},
		{"runs-on and credential-runs-on list the runner labels of every job holding no OIDC grant and of every job holding one", inputOf(ci, "runs-on") + " " + inputOf(ci, "credential-runs-on"), `string '["ubuntu-latest"]' string '["ubuntu-latest"]'`},
		{"setup is a command run before the build and tests", inputOf(ci, "setup"), "string ''"},
		{"race runs the tests with the race detector, private-images fails a push whose image reads as public, and refuse-fixable-exceptions refuses an exception for a fixable vulnerability",
			inputOf(ci, "race") + " " + inputOf(ci, "private-images") + " " + inputOf(ci, "refuse-fixable-exceptions"), "boolean false boolean false boolean false"},
		{"the template outputs the joined coverage, each image's base images, and each gate's result and the verdict", fieldOf(ci, "on.workflow_call.outputs.coverage.value") + " " + fieldOf(ci, "on.workflow_call.outputs.base-images.value") + " " + fieldOf(ci, "on.workflow_call.outputs.gates.value"),
			"${{ jobs.build.outputs.coverage }} ${{ jobs.image.outputs.base-images }} ${{ jobs.report.outputs.gates }}"},
		{"source holds the OIDC grant and reads contents", fieldOf(ci, "jobs.source.permissions.id-token") + " " + fieldOf(ci, "jobs.source.permissions.contents"), "write read"},
		{"source outputs the commit it checked out", fieldOf(ci, "jobs.source.outputs.commit"), "${{ steps.commit.outputs.commit || steps.fetch.outputs.commit }}"},
		{"source fetches under the id its output reads, only when a repository is named", fetch["id"] + " " + fetch["if"], "fetch inputs.repository != ''"},
		{"source fetches the named repository and ref, exchanging through the named route for the named audience", fetch["env.REPOSITORY"] + " " + fetch["env.REF"] + " " + fetch["env.CHECKOUT_TOKEN_URL"] + " " + fetch["env.CHECKOUT_TOKEN_AUDIENCE"],
			"${{ inputs.repository }} ${{ inputs.ref }} ${{ inputs.checkout-token-url }} ${{ inputs.checkout-token-audience }}"},
		{"security scans the commit the source job resolved the ref input to, and the source job's artifact when a repository is named, on the runs-on input with the strict exception setting",
			fieldOf(ci, "jobs.security.with.ref") + " " + fieldOf(ci, "jobs.security.with.source-artifact") + " " + fieldOf(ci, "jobs.security.with.runs-on") + " " + fieldOf(ci, "jobs.security.with.refuse-fixable-exceptions"),
			pinnedRef + " ${{ inputs.repository != '' && 'ci-go-source' || '' }} ${{ inputs.runs-on }} " + strict},
		{"push tags the source job's commit", push["env.COMMIT"], "${{ needs.source.outputs.commit }}"},
		{"push tags $COMMIT, never the run's own commit", fmt.Sprint(strings.Contains(push["run"], `"$COMMIT"`), strings.Contains(push["run"], "GITHUB_SHA")), "true false"},
		{"push runs on push, workflow_dispatch and repository_dispatch alone", fieldOf(ci, "jobs.push.if"), "inputs.push && inputs.images != '[]' && (github.event_name == 'push' || github.event_name == 'workflow_dispatch' || github.event_name == 'repository_dispatch')"},
		{"push is handed the private-images input", push["env.PRIVATE_IMAGES"], "${{ inputs.private-images }}"},
		{"push hands push-images.sh the template's signer identity, so a re-run can tell a signed tag it may reuse", fmt.Sprint(strings.Contains(push["run"], `"$IDENTITY"`), " ", push["env.IDENTITY"]),
			"true ${{ github.server_url }}/${{ job.workflow_ref }}"},
		{"build runs setup only when given", setup["if"], "inputs.setup != ''"},
		{"build runs setup after the toolchain and before the build", fmt.Sprint(order), "true"},
		{"build hands setup the command through env, and no other variable", fmt.Sprint(variables, " ", setup["env.SETUP"]), "1 ${{ inputs.setup }}"},
		{"build runs the setup command as written, stopping at its first failing command", setup["run"], `bash -eo pipefail -c "$SETUP"`},
		{"build is handed the race input", build["env.RACE"], "${{ inputs.race }}"},
		{"build names its step for its output", build["id"], "build"},
		{"build outputs the joined coverage", fieldOf(ci, "jobs.build.outputs.coverage"), "${{ steps.build.outputs.coverage }}"},
		{"build grants setup no more than contents read", fieldOf(ci, "jobs.build.permissions.id-token") + " " + fieldOf(ci, "jobs.build.permissions.contents"), "<absent> read"},
		{"push assumes an AWS role only when one is named", stepWhere(ci, "push", uses("aws-actions/configure-aws-credentials"))["if"], "inputs.login == 'ecr' && inputs.aws-role != ''"},
		{"sign assumes an AWS role only when one is named", stepWhere(ci, "sign", uses("aws-actions/configure-aws-credentials"))["if"], "inputs.login == 'ecr' && inputs.aws-role != ''"},
		{"govulncheck is handed the strict exception setting and only a vulnerability database cached or fetched in the job's temp folder, which the runner empties per job", fmt.Sprint(stepWhere(ci, "govulncheck", runs("scripts/scan-govulncheck.sh"))["env.REFUSE_FIXABLE_EXCEPTIONS"], " ", stepWhere(ci, "govulncheck", uses("actions/cache"))["with.path"], " ", strings.Count(stepWhere(ci, "govulncheck", runs("vulndb.zip"))["run"], "govulndb"), strings.Count(stepWhere(ci, "govulncheck", runs("vulndb.zip"))["run"], "$RUNNER_TEMP/govulndb")), strict + " ${{ runner.temp }}/govulndb 4 4"},
		{"image is handed the strict exception setting", stepWhere(ci, "image", runs("scripts/image-gates.sh"))["env.REFUSE_FIXABLE_EXCEPTIONS"], strict},
		{"image names its step for its base-images output", stepWhere(ci, "image", runs("scripts/image-gates.sh"))["id"], "images"},
		{"image outputs the base images", fieldOf(ci, "jobs.image.outputs.base-images"), "${{ steps.images.outputs.base-images }}"},
		{"image reads each image's base-image record", fmt.Sprint(strings.Contains(stepWhere(ci, "image", runs("scripts/image-gates.sh"))["run"], "base-images.json")), "true"},
		{"report names the built repository", report["env.REPOSITORY"], "${{ needs.source.outputs.repository || github.repository }}"},
		{"report names the built commit, and never the caller's for a named repository or ref", report["env.COMMIT"],
			"${{ needs.source.outputs.commit || (inputs.repository == '' && inputs.ref == '' && github.sha || '') }}"},
		{"security.yml names no commit range of the caller's event for a fetched repository or a named ref",
			stepWhere(sec, "scan", runs(`echo "SCAN_RANGE=$base..$head"`))["if"], "inputs.source-artifact == '' && inputs.ref == ''"},
		{"security.yml's policy job names the commit and repository its scans read", fmt.Sprint(strings.Contains(scanned["run"], "git rev-parse HEAD"),
			strings.Contains(scanned["run"], "git remote get-url origin")), "true true"},
		{"security.yml outputs the scanned commit and repository", fieldOf(sec, "jobs.policy.outputs.commit") + " " + fieldOf(sec, "jobs.policy.outputs.repository"),
			"${{ steps.scanned.outputs.commit }} ${{ steps.scanned.outputs.repository }}"},
		{"security.yml's report names the commit and repository it scanned", secReport["env.COMMIT"] + " " + secReport["env.REPOSITORY"] + " " +
			fmt.Sprint(strings.Contains(secReport["run"], `-repository "$REPOSITORY" -commit "$COMMIT"`)), "${{ needs.policy.outputs.commit }} ${{ needs.policy.outputs.repository }} true"},
		{"report hands securitygate the built repository and commit", fmt.Sprint(strings.Contains(report["run"], `-repository "$REPOSITORY" -commit "$COMMIT"`)), "true"},
		{"report reads the gates whatever failed", gates["if"], "always()"},
		{"report writes the gates and the verdict as its output", fmt.Sprint(strings.Contains(gates["run"], "{gates, verdict}"), strings.Contains(gates["run"], "GITHUB_OUTPUT")), "true true"},
		{"report outputs the gates", fieldOf(ci, "jobs.report.outputs.gates"), "${{ steps.gates.outputs.gates }}"},
		{"security.yml takes the ref to scan and the artifact holding the code, runs on the GitHub runners by default, and takes the strict exception setting",
			inputOf(sec, "ref") + " " + inputOf(sec, "source-artifact") + " " + inputOf(sec, "runs-on") + " " + inputOf(sec, "refuse-fixable-exceptions"), `string '' string '' string '["ubuntu-latest"]' boolean false`},
		{"security.yml hands the scan the strict exception setting", scan["env.REFUSE_FIXABLE_EXCEPTIONS"], strict},
		{"security.yml names a default branch the fetched history holds", scan["env.SCAN_DEFAULT_REF"], "origin/${{ inputs.source-artifact != '' && 'HEAD' || github.event.repository.default_branch }}"},
	})
}

// wantSourceSteps fails unless job checks out the caller's tree at the ref input while input is empty, and otherwise downloads artifact and unpacks its source.tar.
func wantSourceSteps(t *testing.T, file string, all map[string]string, job, input, artifact, ref string) {
	t.Helper()
	steps := jobSteps(all, job)
	own := slices.IndexFunc(steps, func(s map[string]string) bool { return uses("actions/checkout")(s) && s["with.repository"] == "" })
	download := slices.IndexFunc(steps, moves("actions/download-artifact", artifact))
	unpack := slices.IndexFunc(steps, runs("source.tar"))
	switch {
	case own < 0 || steps[own]["if"] != input+" == ''" || steps[own]["with.ref"] != ref:
		t.Errorf("%s %s checks out the caller's tree at a ref other than %s, or even when %s is set: %v", file, job, ref, input, steps)
	case download < 0 || steps[download]["if"] != input+" != ''":
		t.Errorf("%s %s never downloads %s when %s is set", file, job, artifact, input)
	case unpack < download || steps[unpack]["if"] != input+" != ''" || !strings.HasPrefix(steps[unpack]["run"], `find "$GITHUB_WORKSPACE" -mindepth 1 -delete && `):
		t.Errorf("%s %s never unpacks source.tar into a workspace emptied of an earlier run's files after downloading it", file, job)
	}
}

func TestGoTemplate_OneSourceJobExchangesTheIdentityAndHandsTheCodeOnSoNoJobRunningItCanMintOne(t *testing.T) {
	all, sec := templateFields(t, "ci-go.yml"), templateFields(t, "security.yml")
	steps := jobSteps(all, "source")
	fetch := slices.IndexFunc(steps, runs("scripts/fetch-source.sh"))
	upload := slices.IndexFunc(steps, moves("actions/upload-artifact", "ci-go-source"))
	if fetch < 0 || upload < fetch || steps[upload]["if"] != "inputs.repository != ''" {
		t.Errorf("ci-go.yml source job uploads no ci-go-source artifact after running fetch-source.sh, only when a repository is named: %v", steps)
	}
	for i, step := range steps {
		for _, caller := range []string{"build-go.sh", "image-gates.sh", "scan-govulncheck.sh", "SETUP", "EXTRA_CHECK", "setup-go"} {
			if strings.Contains(step["run"], caller) || strings.Contains(step["uses"], caller) || step["env."+caller] != "" {
				t.Errorf("ci-go.yml source step %d runs %s beside the OIDC grant", i, caller)
			}
		}
	}
	for _, job := range jobsOf(all) {
		if job != "source" && slices.ContainsFunc(jobSteps(all, job), func(s map[string]string) bool { return s["env.CHECKOUT_TOKEN_URL"] != "" || runs("fetch-source.sh")(s) }) {
			t.Errorf("ci-go.yml %s exchanges a checkout token; want the source job alone to", job)
		}
		if job != "source" && job != "sign" && !slices.Contains(needsOf(all, job), "source") {
			t.Errorf("ci-go.yml %s needs %q; want source, whose artifact holds the named code and whose output names the commit", job, needsOf(all, job))
		}
	}
	for _, job := range []string{"build", "govulncheck", "image"} {
		wantSourceSteps(t, "ci-go.yml", all, job, "inputs.repository", "ci-go-source", pinnedRef)
	}
	for _, job := range []string{"policy", "scan"} {
		wantSourceSteps(t, "security.yml", sec, job, "inputs.source-artifact", "${{ inputs.source-artifact }}", "${{ inputs.ref }}")
	}
}

func TestGoTemplate_RunsEachJobOnTheRunnersItsGrantAllows(t *testing.T) {
	all, sec := templateFields(t, "ci-go.yml"), templateFields(t, "security.yml")
	for _, job := range jobsOf(all) {
		want := "${{ fromJSON(inputs.runs-on) }}"
		if slices.Contains([]string{"source", "push", "sign"}, job) {
			want = "${{ fromJSON(inputs.credential-runs-on) }}"
		}
		if got := fieldOf(all, "jobs."+job+".runs-on"); job != "security" && got != want {
			t.Errorf("ci-go.yml %s runs-on = %q; want %q", job, got, want)
		}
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

// The build and image jobs build the caller's images, so each reads packages and logs in to ghcr.io with the job's own token before its build, and only for the caller's own code, since a named repository's code must never run beside the token.
func TestGoTemplate_TheJobsThatBuildTheCallersImagesLogInToGhcrReadOnlyWithTheJobsOwnToken(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	builders := map[string]string{"build": "scripts/build-go.sh", "image": "scripts/image-gates.sh"}
	writers := []string{"push", "sign"}
	const login = `printf '%s' "$GHCR_TOKEN" | docker login ghcr.io --username "$GHCR_USER" --password-stdin`
	type field = struct{ name, got, want string }

	var cases []field
	for _, job := range jobsOf(all) {
		want := "<absent>"
		switch {
		case builders[job] != "":
			want = "read"
		case slices.Contains(writers, job):
			want = "write"
		}
		cases = append(cases, field{job + " reads packages only to build the caller's images, and writes them only to push and sign", fieldOf(all, "jobs."+job+".permissions.packages"), want})
		if builders[job] == "" {
			cases = append(cases, field{job + " runs no docker login", strconv.FormatBool(slices.ContainsFunc(jobSteps(all, job), runs("docker login"))), "false"})
		}
	}
	// The caller's setup command may pull an image too, so the build job logs in before it.
	callerCode := map[string][]string{"build": {`"$SETUP"`, builders["build"]}, "image": {builders["image"]}}
	for _, job := range slices.Sorted(maps.Keys(builders)) {
		steps := jobSteps(all, job)
		at, out := slices.IndexFunc(steps, runs("docker login ghcr.io")), slices.IndexFunc(steps, runs("docker logout ghcr.io"))
		first, last := len(steps), -1
		for _, script := range callerCode[job] {
			i := slices.IndexFunc(steps, runs(script))
			first, last = min(first, i), max(last, i)
		}
		step := stepWhere(all, job, runs("docker login ghcr.io"))
		cases = append(cases,
			field{job + " logs in with the token on standard input", step["run"], login},
			field{job + " logs in with the job's own token and actor", step["env.GHCR_TOKEN"] + " " + step["env.GHCR_USER"], "${{ github.token }} ${{ github.actor }}"},
			field{job + " logs in only for the caller's own code", step["if"], "inputs.repository == ''"},
			field{job + " logs in before any of the caller's code runs", strconv.FormatBool(at >= 0 && first >= 0 && at < first), "true"},
			// A self-hosted runner keeps its home folder, where docker stores the login, between runs.
			field{job + " logs out after the caller's code, however it ended", strconv.FormatBool(out > last), "true"},
			field{job + " logs out whenever it logged in", stepWhere(all, job, runs("docker logout ghcr.io"))["if"], "always() && inputs.repository == ''"},
		)
	}

	checkFields(t, "ci-go.yml", "", cases)
}
