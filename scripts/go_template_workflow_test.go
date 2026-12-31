package scripts_test

// The Go CI template and its security workflows push only what every gate passed, sign in a job that runs no caller code, and give a caller no input or file that loosens a scan.

import (
	"cmp"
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

// publish-block.yml is held to the pins and the checkouts alone: it reads contents in every job and passes GitHub's own names in a run line.
func TestReusableWorkflows_PinEveryActionKeepNoCheckoutTokenAndPutNoExpressionInARunLine(t *testing.T) {
	for _, name := range []string{"ci-go.yml", "security.yml", "scan-sbom.yml", "build-provider.yml", "publish-block.yml"} {
		all, template, checkouts := templateFields(t, name), name != "publish-block.yml", 0
		for _, job := range jobsOf(all) {
			for i, step := range jobSteps(all, job) {
				where := name + " " + job + " step " + strconv.Itoa(i)
				if strings.HasPrefix(step["uses"], "actions/checkout@") {
					checkouts++
				}
				if uses := step["uses"]; uses != "" && !pinnedAction.MatchString(uses) {
					t.Errorf("%s uses %q; want an action pinned by its full commit sha", where, uses)
				}
				if strings.HasPrefix(step["uses"], "actions/checkout@") && step["with.persist-credentials"] != "false" {
					t.Errorf("%s checks out with persist-credentials %q; want false", where, step["with.persist-credentials"])
				}
				if template && strings.Contains(step["run"], "${{") {
					t.Errorf("%s run line holds an expression; want each value passed through env:\n%s", where, step["run"])
				}
			}
		}
		if want := strings.Count(readFile(t, "../.github/workflows/"+name), "uses: actions/checkout@"); checkouts != want {
			t.Errorf("the test read %d checkout steps, but %s has %d, so it missed some", checkouts, name, want)
		}
		if template && fieldOf(all, "permissions") != "{}" {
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
		{"the push waits for every gate, and the signing for the push alone, so only a pushed digest is signed", fieldOf(all, "jobs.push.needs") + " " + fieldOf(all, "jobs.sign.needs"), "[source, build, coverage, govulncheck, image, security] push"},
	}
	checkFields(t, "ci-go.yml", "", cases)
}

func TestGoTemplate_SignsInAJobThatChecksOutOnlyTheKit(t *testing.T) {
	steps := jobSteps(templateFields(t, "ci-go.yml"), "sign")
	for i, step := range steps {
		if uses("actions/checkout")(step) && step["with.repository"] != "mitstack-eu/block-kit" {
			t.Errorf("ci-go.yml sign step %d checks out %q; want the kit alone, so no caller code runs beside the signing token", i, step["with.repository"])
		}
		if uses("actions/download-artifact")(step) || runs("EXTRA_CHECK")(step) {
			t.Errorf("ci-go.yml sign step %d runs caller material: %v", i, step)
		}
	}
	if !slices.ContainsFunc(steps, runs("scripts/sign-images.sh")) {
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

// Each image's gates read standard input and write a digest for app into both records, as an extra check could.
func TestGoTemplate_ImageJobHandsOnTheDigestsEachImagesGatesRecordedWhateverALaterImageDoes(t *testing.T) {
	const gates = `name=$(jq -r .name <<<"$2")
cat; mkdir -p "$3"
echo '{"app":{"image":"sha256:changed"}}' > "$3/app.stored-digests.json"
echo "{\"app\":{\"sbom\":\"sha256:$name\"},\"$name\":{\"sbom\":\"sha256:$name\"}}" > "$3/$name.stored-digests.json"
[ "$name" != worker ] || exit 1
`
	for _, c := range []struct {
		name, images, want string
		exit               int
	}{
		{"two images, the second failing its gates, are both reported", `[{"name":"app"},{"name":"worker"}]`, `{"app":{"sbom":"sha256:app"},"worker":{"sbom":"sha256:worker"}}`, 1},
		{"an empty image list reports an empty object", `[]`, `{}`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			temp := t.TempDir()
			writeFile(t, filepath.Join(temp, "block-kit", "scripts", "image-gates.sh"), gates)
			env := []string{"RUNNER_TEMP=" + temp, "GITHUB_OUTPUT=" + temp + "/output", "IMAGES=" + c.images}

			out, exit := runBash(t, env, "-ec", stepWhere(templateFields(t, "ci-go.yml"), "image", withID("images"))["run"])

			if got := readLog(t, temp+"/output"); exit != c.exit || !strings.Contains(got, "stored-digests="+c.want+"\n") {
				t.Errorf("exit %d, output %q; want exit %d and stored-digests=%s\n%s", exit, got, c.exit, c.want, out)
			}
		})
	}
}

func TestGoTemplate_ReportStoresAnSBOMAgainOnlyWithTheDigestTheImageJobReported(t *testing.T) {
	const sbom, image, own = "the scanned SBOM", "findings-trivy-image/", "findings-installed-images/"
	const oneImage, ended = `[{"name":"app"}]`, "the stored-sboms gate ended failure"
	const vulnerable = `[{"tool":"trivy-image","rule":"trivy:CVE-2026-1","object":"stdlib@v1.26.0","severity":"high","stops":true}]`
	reported, missing := storedDigests{"app": {"sbom": digestOf(sbom)}}.json(), []string{"FAIL: app", digestOf(sbom), ended}
	ci := templateFields(t, "ci-go.yml")
	report, gates := stepWhere(ci, "report", runs("securitygate report")), stepWhere(ci, "report", withID("gates"))
	cases := []struct {
		name, images, reported, sbom, findings string
		// at is the folder the image job's artifact is unpacked to, and alone leaves out every other findings artifact.
		at, verdict string
		alone, kept bool
		naming      []string
	}{
		{name: "an SBOM with its reported digest is stored again, and the verdict is pass", images: oneImage, reported: reported, sbom: sbom, at: image, kept: true, verdict: "pass"},
		{name: "an SBOM changed after the image job is left out, and the verdict is fail", images: oneImage, reported: reported, sbom: "changed", at: image, verdict: "fail",
			naming: append(slices.Clone(missing), digestOf("changed"))},
		{name: "an SBOM with no reported digest is left out, and the verdict is fail", images: oneImage, reported: `{"app":{}}`, sbom: sbom, at: image, verdict: "fail", naming: missing},
		{name: "an SBOM beside an empty output is left out, and the verdict is fail", images: oneImage, sbom: sbom, at: image, verdict: "fail", naming: missing},
		{name: "a reported digest whose SBOM is gone makes the verdict fail", images: oneImage, reported: reported, at: image, verdict: "fail", naming: missing},
		{name: "a changed SBOM unpacked with no folder of its own is left out, and one of no listed image is kept", images: oneImage, reported: reported, sbom: "changed", alone: true, verdict: "fail",
			naming: []string{"FAIL: app", digestOf("changed"), ended}},
		{name: "a changed SBOM is left out even when the image list cannot be read, so no report is written", images: `[{"name":"app"},"x"]`, reported: reported, sbom: "changed", at: image, naming: missing[:2]},
		{name: "an image that failed a gate has its findings in the report and its SBOM stored again, and the verdict is fail", images: oneImage, reported: reported, sbom: sbom, findings: vulnerable, at: image,
			kept: true, verdict: "fail", naming: []string{"trivy:CVE-2026-1", "the image gate ended failure"}},
		{name: "a caller's own SBOM is kept when the image job failed and stored nothing", images: oneImage, findings: vulnerable, at: own, verdict: "fail", naming: []string{"the image gate ended failure"}},
		{name: "a caller's own findings and SBOM need no digest, and an empty image list passes", images: "[]", reported: "{}", at: image, verdict: "pass"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			temp, result := t.TempDir(), map[bool]string{true: "success", false: "failure"}[c.findings == ""]
			found := func(path string) string { return filepath.Join(temp, "findings", path) }
			proxy := found(map[bool]string{false: own}[c.alone] + "proxy")
			if !c.alone {
				for _, tool := range []string{"govulncheck", "gitleaks", "osv-scanner", "trivy-config", "semgrep", "zizmor"} {
					writeFile(t, found("findings-"+tool+"/"+tool+".findings.json"), `{"tool":"`+tool+`"}`)
				}
			}
			writeFile(t, proxy+".findings.json", `{"tool":"trivy-image","image":"proxy"}`)
			writeFile(t, proxy+".cdx.json", "the caller's own SBOM")
			if c.images != "[]" {
				writeFile(t, found(c.at+"app.trivy-image.findings.json"), `{"tool":"trivy-image","image":"app","findings":`+cmp.Or(c.findings, "[]")+`}`)
			}
			if c.sbom != "" {
				writeFile(t, found(c.at+"app.cdx.json"), c.sbom)
			}
			env := []string{"RUNNER_TEMP=" + temp, "GITHUB_OUTPUT=" + temp + "/output", "GITHUB_STEP_SUMMARY=" + temp + "/summary",
				"GITHUB_SERVER_URL=https://github.com", "GITHUB_REPOSITORY=example/app", "GITHUB_RUN_ID=1", "REPOSITORY=example/app", "COMMIT=c0ffee",
				"DIGESTS=", "IMAGES=" + c.images, "STORED_DIGESTS=" + c.reported, `NEEDS={"image":{"result":"` + result + `","outputs":{}},"push":{"result":"skipped","outputs":{}}}`}

			out, exit := runBash(t, env, "-ec", "cd ..\n"+report["run"])
			handed, _ := runBash(t, env, "-ec", gates["run"])

			wantNaming(t, "the report step", out, exit, map[string]int{"pass": 0, "fail": 1, "": 5}[c.verdict], c.naming...)
			if got := readLog(t, temp+"/output"); (c.verdict != "" || got != "") && !strings.Contains(got, `"verdict":"`+c.verdict+`"`) {
				t.Errorf("gates output = %q; want the verdict %s\n%s", got, c.verdict, handed)
			}
			if kept := readLog(t, found("app.cdx.json"))+readLog(t, found(image+"app.cdx.json")) != ""; kept != c.kept {
				t.Errorf("the image's SBOM is left for security-report = %v; want %v", kept, c.kept)
			}
			if readLog(t, proxy+".cdx.json") == "" {
				t.Error("the caller's own SBOM was removed; want it stored with no digest asked")
			}
		})
	}
}

func TestSecurityWorkflow_RunsEachScannerBehindThePolicyAndCachesItsDatabaseForADay(t *testing.T) {
	all := templateFields(t, "security.yml")
	tools := fieldOf(all, "jobs.scan.strategy.matrix.tool")
	daily := func(s map[string]string) bool {
		return uses("actions/cache")(s) && strings.Contains(s["with.key"], "-db-") && strings.Contains(s["with.key"], "steps.day.outputs.day")
	}
	checkFields(t, "security.yml", "", []struct{ name, got, want string }{
		{"the scan matrix leaves out no scanner", fmt.Sprint(slices.DeleteFunc([]string{"gitleaks", "osv-scanner", "trivy-config", "semgrep", "zizmor"}, func(tool string) bool { return strings.Contains(tools, tool) })), "[]"},
		{"every scanner reports, whichever fails first", fieldOf(all, "jobs.scan.strategy.fail-fast"), "false"},
		{"the scan waits for the policy job, which refuses a silencing file first", fmt.Sprint(slices.Contains(needsOf(all, "scan"), "policy")), "true"},
		{"the policy job runs refuse-silencers.sh", fmt.Sprint(slices.ContainsFunc(jobSteps(all, "policy"), runs("scripts/refuse-silencers.sh"))), "true"},
		{"the scan job caches a scanner database under a daily key", fmt.Sprint(slices.ContainsFunc(jobSteps(all, "scan"), daily)), "true"},
	})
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

// callerGoMod is the go.mod of the built tree naming the newest Go, which the go-mod step finds wherever the tree's modules sit.
const callerGoMod = "${{ steps.go-mod.outputs.file }}"

// The caller's code builds and is scanned with the Go its own go.mod names, so govulncheck reports the standard library the build used, and the template's tools build with the Go the kit's go.mod names.
func TestGoTemplate_EveryGoSetupReadsItsGoFromAGoMod(t *testing.T) {
	const kitMoved = "${{ runner.temp }}/block-kit/go.mod"
	for file, want := range map[string]map[string]string{
		"ci-go.yml":    {"build": callerGoMod, "coverage": "go.mod", "govulncheck": callerGoMod, "image": kitMoved, "report": "go.mod"},
		"security.yml": {"policy": kitMoved, "scan": kitMoved, "report": "go.mod"},
	} {
		if got := goSetups(templateFields(t, file)); !maps.Equal(got, want) {
			t.Errorf("%s sets up Go from %q; want %q", file, got, want)
		}
	}
}

// A tree whose modules all sit in subfolders has no go.mod at its root, so the build and govulncheck jobs name the go.mod to read once the tree is in place.
func TestGoTemplate_NamesTheCallersGoModOnceItsTreeIsInPlaceAndBeforeGoIsSetUp(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	for _, job := range []string{"build", "govulncheck"} {
		steps := jobSteps(all, job)
		find := slices.IndexFunc(steps, withID("go-mod"))
		tree := max(slices.IndexFunc(steps, runs("source.tar")), slices.IndexFunc(steps, func(s map[string]string) bool { return uses("actions/checkout")(s) && s["with.repository"] == "" }))
		setup := slices.IndexFunc(steps, uses("actions/setup-go"))
		if find < 0 || !strings.Contains(steps[find]["run"], `scripts/go-version-file.sh" .`) || find < tree || find > setup {
			t.Errorf("ci-go.yml %s names its go.mod at step %d, after the tree at %d and before setup-go at %d; want go-version-file.sh run on the caller's tree between them", job, find, tree, setup)
		}
	}
}

// The build job builds each frontend the caller's Go code embeds after the setup command and before the Go build, on the Node the frontend declares, with no package cache a later run could read.
func TestGoTemplate_BuildsEachFrontendTheGoCodeEmbedsBeforeTheGoBuild(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	steps := jobSteps(all, "build")
	const found = "steps.frontends.outputs.found == 'true'"
	at := func(match func(map[string]string) bool) int { return slices.IndexFunc(steps, match) }
	order := []int{at(uses("actions/setup-go")), at(func(s map[string]string) bool { return s["env.SETUP"] != "" }), at(withID("frontends")), at(uses("actions/setup-node")), at(runs(`embedded-frontends.sh" build .`)), at(runs("scripts/build-go.sh"))}
	node, build := stepWhere(all, "build", uses("actions/setup-node")), stepWhere(all, "build", runs(`embedded-frontends.sh" build .`))
	checkFields(t, "ci-go.yml", "", []struct{ name, got, want string }{
		{"build sets up Go, runs the setup command, finds the frontends, sets up Node, builds them, then builds the Go, in that order", fmt.Sprint(slices.IsSorted(order), !slices.Contains(order, -1)), "true true"},
		{"the find step lists the frontends of the caller's tree", fmt.Sprint(strings.Contains(stepWhere(all, "build", withID("frontends"))["run"], `embedded-frontends.sh" list .`)), "true"},
		{"Node is set up only when a frontend was found", node["if"], found},
		{"Node is set up from the version file or the default the find step named", node["with.node-version-file"] + " " + node["with.node-version"], "${{ steps.frontends.outputs.node-version-file }} ${{ steps.frontends.outputs.node-version }}"},
		{"Node keeps no package cache between runs", node["with.package-manager-cache"], "false"},
		{"the frontends are built only when one was found", build["if"], found},
	})
}

func TestScanSBOMWorkflow_ScansAStoredSBOMWithTheTemplatesGate(t *testing.T) {
	all := templateFields(t, "scan-sbom.yml")
	scans := slices.ContainsFunc(jobsOf(all), func(job string) bool { return slices.ContainsFunc(jobSteps(all, job), runs("scripts/scan-sbom.sh")) })
	checkFields(t, "scan-sbom.yml", "", []struct{ name, got, want string }{
		{"a caller must name the stored SBOM", fieldOf(all, "on.workflow_call.inputs.sbom.required"), "true"},
		{"a job runs scripts/scan-sbom.sh", fmt.Sprint(scans), "true"},
	})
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
			if args[0] != "sbom" || !slices.Contains(args, sbom) || !emptyFlag(args, "--config") || !emptyFlag(args, "--ignorefile") {
				t.Errorf("trivy args = %q; want trivy sbom on the stored file with --config \"\" and --ignorefile \"\", so no file where the rescan runs is read", args)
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
		{"the two workflows take these inputs alone, so a new one, a loosening one included, fails here until it is reviewed and listed", strings.ReplaceAll(fmt.Sprint(slices.DeleteFunc(slices.Sorted(maps.Keys(ci)), notInput), " ", slices.DeleteFunc(slices.Sorted(maps.Keys(sec)), notInput)), "on.workflow_call.inputs.", ""), "[aws-region aws-role build-runs-on checkout-token-audience checkout-token-url coverage-floor coverage-runs-on credential-runs-on extra-check govulncheck-runs-on image-runs-on images judge-images-against-base login private-images push race ref refuse-fixable-exceptions registry repository runs-on setup sign test-shards third-party-files] [ref refuse-fixable-exceptions report runs-on source-artifact third-party-files]"},
		{"repository, ref, checkout-token-url and checkout-token-audience name the code to build, by default the caller's own, and the route and audience that exchange the run's identity",
			inputOf(ci, "repository") + " " + inputOf(ci, "ref") + " " + inputOf(ci, "checkout-token-url") + " " + inputOf(ci, "checkout-token-audience"), "string '' string '' string '' string ''"},
		{"runs-on and credential-runs-on list the runner labels of every job holding no OIDC grant and of every job holding one", inputOf(ci, "runs-on") + " " + inputOf(ci, "credential-runs-on"), `string '["ubuntu-latest"]' string '["ubuntu-latest"]'`},
		{"build-runs-on, coverage-runs-on, govulncheck-runs-on and image-runs-on are empty by default, so a caller passing none keeps each job on runs-on",
			inputOf(ci, "build-runs-on") + " " + inputOf(ci, "coverage-runs-on") + " " + inputOf(ci, "govulncheck-runs-on") + " " + inputOf(ci, "image-runs-on"), "string '' string '' string '' string ''"},
		{"setup is a command run before the build and tests", inputOf(ci, "setup"), "string ''"},
		{"race runs the tests with the race detector, private-images fails a push whose image reads as public, and refuse-fixable-exceptions refuses an exception for a fixable vulnerability",
			inputOf(ci, "race") + " " + inputOf(ci, "private-images") + " " + inputOf(ci, "refuse-fixable-exceptions"), "boolean false boolean false boolean false"},
		{"the template outputs the joined coverage, each image's base images, and each gate's result and the verdict", fieldOf(ci, "on.workflow_call.outputs.coverage.value") + " " + fieldOf(ci, "on.workflow_call.outputs.base-images.value") + " " + fieldOf(ci, "on.workflow_call.outputs.gates.value"),
			"${{ jobs.coverage.outputs.coverage }} ${{ jobs.image.outputs.base-images }} ${{ jobs.report.outputs.gates }}"},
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
		{"coverage outputs the joined coverage", fieldOf(ci, "jobs.coverage.outputs.coverage"), "${{ steps.coverage.outputs.coverage }}"},
		{"build grants setup no more than contents read", fieldOf(ci, "jobs.build.permissions.id-token") + " " + fieldOf(ci, "jobs.build.permissions.contents"), "<absent> read"},
		{"push assumes an AWS role only when one is named", stepWhere(ci, "push", uses("aws-actions/configure-aws-credentials"))["if"], "inputs.login == 'ecr' && inputs.aws-role != ''"},
		{"sign assumes an AWS role only when one is named", stepWhere(ci, "sign", uses("aws-actions/configure-aws-credentials"))["if"], "inputs.login == 'ecr' && inputs.aws-role != ''"},
		{"govulncheck is handed the strict exception setting and only a vulnerability database cached or fetched in the job's temp folder, which the runner empties per job", fmt.Sprint(stepWhere(ci, "govulncheck", runs("scripts/scan-govulncheck.sh"))["env.REFUSE_FIXABLE_EXCEPTIONS"], " ", stepWhere(ci, "govulncheck", uses("actions/cache"))["with.path"], " ", strings.Count(stepWhere(ci, "govulncheck", runs("vulndb.zip"))["run"], "govulndb"), strings.Count(stepWhere(ci, "govulncheck", runs("vulndb.zip"))["run"], "$RUNNER_TEMP/govulndb")), strict + " ${{ runner.temp }}/govulndb 4 4"},
		{"image is handed the strict exception setting", stepWhere(ci, "image", runs("scripts/image-gates.sh"))["env.REFUSE_FIXABLE_EXCEPTIONS"], strict},
		{"image names its step for its base-images output", stepWhere(ci, "image", runs("scripts/image-gates.sh"))["id"], "images"},
		{"image outputs the base images", fieldOf(ci, "jobs.image.outputs.base-images"), "${{ steps.images.outputs.base-images }}"},
		{"the template outputs the digests its image job recorded, which are there on a pull request that pushed nothing",
			fieldOf(ci, "on.workflow_call.outputs.stored-digests.value") + " " + fieldOf(ci, "jobs.image.outputs.stored-digests"), "${{ jobs.image.outputs.stored-digests }} ${{ steps.images.outputs.stored-digests }}"},
		{"report stores no SBOM when the step that compares it never ran", report["id"] + " " + stepWhere(ci, "report", uses("actions/upload-artifact"))["if"], "report always() && steps.report.outcome != 'skipped'"},
		{"image hands the digests on before it uploads the files they name", fmt.Sprint(slices.IndexFunc(jobSteps(ci, "image"), withID("images")) < slices.IndexFunc(jobSteps(ci, "image"), uses("actions/upload-artifact"))), "true"},
		{"push and report are handed the image job's digests, never ones read from an artifact", push["env.STORED_DIGESTS"] + " " + report["env.STORED_DIGESTS"], "${{ needs.image.outputs.stored-digests }} ${{ needs.image.outputs.stored-digests }}"},
		{"image reads each image's base-image record", fmt.Sprint(strings.Contains(stepWhere(ci, "image", runs("scripts/image-gates.sh"))["run"], "base-images.json")), "true"},
		{"report names the built repository", report["env.REPOSITORY"], "${{ needs.source.outputs.repository || github.repository }}"},
		{"report names the built commit, and never the caller's for a named repository or ref", report["env.COMMIT"],
			"${{ needs.source.outputs.commit || (inputs.repository == '' && inputs.ref == '' && github.sha || '') }}"},
		{"security.yml names no commit range of the caller's event for a fetched repository or a named ref",
			stepWhere(sec, "scan", runs("scripts/scan-range.sh"))["if"], "inputs.source-artifact == '' && inputs.ref == ''"},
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

func TestGoTemplate_JudgesTheImagesAndSettingsAgainstTheBaseCommitOfTheCallersOwnEvent(t *testing.T) {
	ci, sec := templateFields(t, "ci-go.yml"), templateFields(t, "security.yml")
	scanRange := func(all map[string]string, job string) string {
		step := stepWhere(all, job, runs("scripts/scan-range.sh"))
		return fmt.Sprint(step["if"], " ", step["env.EVENT"], " ", step["env.PR_BASE"], " ", step["env.QUEUE_BASE"], " ", step["env.BEFORE"], " ", step["env.REF"], " ", step["env.DEFAULT_BRANCH"])
	}
	steps := jobSteps(ci, "image")
	ownCheckout := stepWhere(ci, "image", func(s map[string]string) bool { return uses("actions/checkout")(s) && s["with.repository"] == "" })
	gates := stepWhere(ci, "image", runs("scripts/image-gates.sh"))
	at := slices.IndexFunc(steps, runs("scripts/scan-range.sh"))
	order := at > slices.IndexFunc(steps, runs("mv block-kit-template")) && at < slices.IndexFunc(steps, runs("scripts/image-gates.sh"))
	const event = " ${{ github.event_name }} ${{ github.event.pull_request.base.sha }} ${{ github.event.merge_group.base_sha }} ${{ github.event.before }} ${{ github.ref }} ${{ github.event.repository.default_branch }}"
	checkFields(t, "ci-go.yml or security.yml", "", []struct{ name, got, want string }{
		{"third-party-files is a command naming the files the caller takes from another project", inputOf(ci, "third-party-files") + " " + inputOf(sec, "third-party-files"), "string '' string ''"},
		{"security and its scan step are handed it", fieldOf(ci, "jobs.security.with.third-party-files") + " " + stepWhere(sec, "scan", runs("scripts/scan-source.sh"))["env.THIRD_PARTY_FILES"],
			"${{ inputs.third-party-files }} ${{ inputs.third-party-files }}"},
		{"judge-images-against-base asks the image gates to judge each image against the same image built from the base commit", inputOf(ci, "judge-images-against-base"), "boolean false"},
		{"image hands the gates the input, and the registry, its own signing identity and the default branch, which prove a published base image", fmt.Sprint(gates["env.JUDGE_AGAINST_BASE"], " ", gates["env.REGISTRY"], " ", gates["env.SIGNER_IDENTITY"], " ", gates["env.DEFAULT_BRANCH"]),
			"${{ inputs.judge-images-against-base }} ${{ inputs.registry }} ${{ github.server_url }}/${{ job.workflow_ref }} ${{ github.event.repository.default_branch }}"},
		{"image builds the run's own commit when the caller names neither input, as the gates assume of a published base image", ownCheckout["if"] + " " + ownCheckout["with.ref"],
			"inputs.repository == '' ${{ inputs.ref && needs.source.outputs.commit || '' }}"},
		{"image checks out the caller's whole history only when asked, so the base commit is there to build", ownCheckout["with.fetch-depth"], "${{ inputs.judge-images-against-base && '0' || '1' }}"},
		{"image names the commits the caller's own event brings only when asked, after the kit is in place and before the gates", scanRange(ci, "image") + " " + fmt.Sprint(order),
			"inputs.judge-images-against-base && inputs.repository == '' && inputs.ref == ''" + event + " true"},
		{"security.yml names them with the same script", scanRange(sec, "scan"), "inputs.source-artifact == '' && inputs.ref == ''" + event},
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
		if slices.Contains([]string{"build", "coverage", "govulncheck", "image"}, job) {
			want = "${{ fromJSON(inputs." + job + "-runs-on || inputs.runs-on) }}"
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

// Only the build and image jobs, which build the caller's images, read packages alone and run docker login, with the job's own token and only for the caller's own code, since a named repository's code must never run beside the token.
func TestGoTemplate_TheJobsThatBuildTheCallersImagesLogInToGhcrReadOnlyWithTheJobsOwnToken(t *testing.T) {
	all := templateFields(t, "ci-go.yml")
	// The caller's setup command may pull an image too, so the build job logs in before it.
	callerCode := map[string][]string{"build": {`"$SETUP"`, `embedded-frontends.sh" build`, "scripts/build-go.sh"}, "image": {"scripts/image-gates.sh"}}
	// Each job's packages and id-token grants: only source, push and sign mint an identity, and none of them runs the caller's code.
	grants := map[string]string{"build": "read <absent>", "image": "read <absent>", "source": "<absent> write", "push": "write write", "sign": "write write"}
	type field = struct{ name, got, want string }
	var cases []field
	for _, job := range jobsOf(all) {
		cases = append(cases, field{job + " reads packages only to build the caller's images, and writes them and mints an identity only to push and sign", fieldOf(all, "jobs."+job+".permissions.packages") + " " + fieldOf(all, "jobs."+job+".permissions.id-token"), cmp.Or(grants[job], "<absent> <absent>")})
		steps := jobSteps(all, job)
		in, out := slices.IndexFunc(steps, runs("docker login")), slices.IndexFunc(steps, runs("docker logout ghcr.io"))
		if callerCode[job] == nil {
			cases = append(cases, field{job + " runs no docker login", strconv.Itoa(in), "-1"})
			continue
		}
		first, last := len(steps), -1
		for _, script := range callerCode[job] {
			i := slices.IndexFunc(steps, runs(script))
			first, last = min(first, i), max(last, i)
		}
		login := stepWhere(all, job, runs("docker login"))
		cases = append(cases, field{job + " logs in to ghcr.io with the job's own token on standard input, only for the caller's own code", login["run"] + " " + login["env.GHCR_TOKEN"] + " " + login["env.GHCR_USER"] + " " + login["if"],
			`printf '%s' "$GHCR_TOKEN" | docker login ghcr.io --username "$GHCR_USER" --password-stdin ${{ github.token }} ${{ github.actor }} inputs.repository == ''`})
		// A self-hosted runner keeps its home folder, where docker stores the login, between runs.
		cases = append(cases, field{job + " logs in before any of the caller's code runs, and out after it however it ended, whenever it logged in",
			fmt.Sprint(in >= 0 && first >= 0 && in < first, out > last, " ", stepWhere(all, job, runs("docker logout ghcr.io"))["if"]), "true true always() && inputs.repository == ''"})
	}
	checkFields(t, "ci-go.yml", "", cases)
}

// A caller whose tests outlast one runner splits them into shards, each on its own runner, and the floor is judged once on every shard's profiles joined.
func TestGoTemplate_SplitsTheTestsIntoShardsAndJudgesTheFloorOnceOnTheirJoinedCoverage(t *testing.T) {
	ci := templateFields(t, "ci-go.yml")
	build, upload := stepWhere(ci, "build", runs("scripts/build-go.sh")), stepWhere(ci, "build", uses("actions/upload-artifact"))
	reaches := stepWhere(ci, "coverage", runs("scripts/join-reaches.sh"))
	checkout, download, join := stepWhere(ci, "coverage", uses("actions/checkout")), stepWhere(ci, "coverage", uses("actions/download-artifact")), stepWhere(ci, "coverage", runs("scripts/join-coverage.sh"))
	checkFields(t, "ci-go.yml", "", []struct{ name, got, want string }{
		{"test-shards is a number, one by default", inputOf(ci, "test-shards"), "number 1"},
		{"source lists the shards from the test-shards input", fieldOf(ci, "jobs.source.outputs.shards") + " " + stepWhere(ci, "source", withID("shards"))["env.TEST_SHARDS"], "${{ steps.shards.outputs.shards }} ${{ inputs.test-shards }}"},
		{"build runs once per shard, and every shard runs to its end when another fails", fieldOf(ci, "jobs.build.strategy.matrix.shard") + " " + fieldOf(ci, "jobs.build.strategy.fail-fast"), "${{ fromJSON(needs.source.outputs.shards) }} false"},
		{"build keeps its check name for one shard and numbers each of several", fieldOf(ci, "jobs.build.name"), "${{ inputs.test-shards > 1 && format('build and test {0}', matrix.shard) || 'build and test' }}"},
		{"build hands build-go.sh its shard and the shard count", build["env.SHARD"] + " " + build["env.SHARDS"], "${{ matrix.shard }} ${{ inputs.test-shards }}"},
		{"each shard uploads its coverage profiles and the spec.reaches entries it left unreached under its own name, failing when it wrote none", upload["with.name"] + " " + strings.Join(strings.Fields(upload["with.path"]), " ") + " " + upload["with.if-no-files-found"], "ci-go-coverage-${{ matrix.shard }} ${{ runner.temp }}/build/coverage-*.out ${{ runner.temp }}/build/reaches-*.json error"},
		{"a shard whose tests failed still uploads its profiles, and the join still runs, so the coverage output holds a figure", upload["if"] + " " + fieldOf(ci, "jobs.coverage.if"), "${{ !cancelled() }} ${{ !cancelled() && needs.source.result == 'success' }}"},
		{"coverage waits for every shard", fieldOf(ci, "jobs.coverage.needs"), "[source, build]"},
		{"coverage checks out the kit alone and reads contents alone", checkout["with.repository"] + " " + fieldOf(ci, "jobs.coverage.permissions.contents") + " " + fieldOf(ci, "jobs.coverage.permissions.packages"), "mitstack-eu/block-kit read <absent>"},
		{"coverage downloads every shard's profiles", download["with.pattern"] + " " + download["with.path"], "ci-go-coverage-* ${{ runner.temp }}/coverage"},
		{"coverage judges the floor on the joined profiles under the id its output reads", join["id"] + " " + join["env.FLOOR"], "coverage ${{ inputs.coverage-floor }}"},
		{"coverage judges the unreached spec.reaches entries of several shards joined, below the coverage floor too", reaches["if"] + " " + reaches["env.SHARDS"] + " " + reaches["run"], `${{ !cancelled() && inputs.test-shards > 1 }} ${{ inputs.test-shards }} bash scripts/join-reaches.sh "$RUNNER_TEMP/coverage"`},
		{"the report reads the coverage gate", fieldOf(ci, "jobs.report.needs"), "[source, build, coverage, govulncheck, image, security, push, sign]"},
	})
}

func TestGoTemplate_ListsOneShardPerTestShardAndRefusesAnyCountButAWholeNumberFromOne(t *testing.T) {
	run := stepWhere(templateFields(t, "ci-go.yml"), "source", withID("shards"))["run"]
	for _, c := range []struct{ shards, want string }{{"1", "shards=[1]"}, {"3", "shards=[1,2,3]"}, {"0", ""}, {"-1", ""}, {"2.5", ""}, {"", ""}} {
		output := filepath.Join(t.TempDir(), "github-output")
		writeFile(t, output, "")

		out, exit := runBash(t, []string{"TEST_SHARDS=" + c.shards, "GITHUB_OUTPUT=" + output}, "-c", run)

		got := strings.TrimSpace(readLog(t, output))
		if c.want != "" && (exit != 0 || got != c.want) {
			t.Errorf("test-shards %q: exit %d, output %q; want exit 0 and %q\n%s", c.shards, exit, got, c.want, out)
		}
		if c.want == "" && (exit == 0 || got != "" || !strings.Contains(out, "test-shards")) {
			t.Errorf("test-shards %q: exit %d, output %q; want a failure naming test-shards and no shard list\n%s", c.shards, exit, got, out)
		}
	}
}
