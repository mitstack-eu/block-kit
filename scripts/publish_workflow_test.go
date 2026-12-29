package scripts_test

// publish-block.yml keeps no token in any checkout, hands a Go block's build, tests, scans, image gates, push and signing to the Go template at its own release and an OpenTofu block's scans and image gates to the template's scripts, runs a block's rule tests on every event before publish, publishes only for a caller naming its image registry, hands blockverify in either conformance job what a pull request changes, asks the platform for its verdict and its attestation where a starter turns them on, copies a release to Harbor under its own digest for a caller naming Harbor, and tags each release it builds at the commit that built it.

import (
	"cmp"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	onTestRuns  = "startsWith(github.ref, 'refs/heads/test-run/')"
	offTestRuns = "!" + onTestRuns
)

// A run of a test-run/ branch starts the test-run job alone, so no job holding a credential starts for it, and a run of any other ref skips that job.
func TestPublishBlockWorkflow_ATestRunBranchStartsTheTestRunJobAlone(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	cases := []struct{ name, got, want string }{
		{"the job runs on a test-run/ branch alone, so a push to main skips it", fieldOf(all, "jobs.test-run.if"), onTestRuns},
		{"the job waits for no job a test run skips", fieldOf(all, "jobs.test-run.needs"), "<absent>"},
		{"the job is granted the read its checkout needs", fieldOf(all, "jobs.test-run.permissions.contents"), "read"},
	}
	for _, job := range jobsOf(all) {
		if job == "test-run" {
			continue
		}
		condition := strings.TrimSuffix(strings.TrimPrefix(fieldOf(all, "jobs."+job+".if"), "${{ "), " }}")
		if (condition == offTestRuns || strings.HasSuffix(condition, " && "+offTestRuns)) && !strings.Contains(condition, "||") {
			condition = "skipped"
		}
		cases = append(cases, struct{ name, got, want string }{job + " is skipped on a test-run/ branch, whatever else its condition asks", condition, "skipped"})
	}

	checkFields(t, "publish-block.yml", "", cases)
}

// The trailer comes from whoever pushed the branch, so go receives its words as they stand, and a trailer holding a character outside the fixed shape stops the job before go runs.
func TestPublishBlockWorkflow_TheTestRunJobRunsTheCommitsGoTestArguments(t *testing.T) {
	const missing, refused = "names no go test arguments in a Go-Test-Args: trailer", "holds a character outside"
	for _, c := range []struct{ name, message, ran, naming string }{
		{name: "one package and one test", message: "Go-Test-Args: ./internal/plan/ -run TestPlan -count=1", ran: "test ./internal/plan/ -run TestPlan -count=1"},
		{name: "a pattern naming two tests reaches go as one unexpanded word", message: "Go-Test-Args: . -run ^TestPlan$|TestApply/a_$HOME -timeout=5m", ran: "test . -run ^TestPlan$|TestApply/a_$HOME -timeout=5m"},
		{name: "a test that fails", message: "Go-Test-Args: . -run TestFails", ran: "test . -run TestFails", naming: "--- FAIL"},
		{name: "a second command", message: "Go-Test-Args: . ; touch owned", naming: refused},
		{name: "a command substitution", message: "Go-Test-Args: . -run $(touch owned)", naming: refused},
		{name: "a backtick", message: "Go-Test-Args: . -run `touch owned`", naming: refused},
		{name: "a redirection", message: "Go-Test-Args: . > owned", naming: refused},
		{name: "a background command", message: "Go-Test-Args: . & touch owned", naming: refused},
		{name: "a second trailer and a carriage return, refused on one line of the log", message: "Go-Test-Args: .\r-v\nGo-Test-Args: ./internal/plan/", naming: "trailer . -v ./internal/plan/ " + refused},
		{name: "a commit with no trailer", message: "It changes the plan.", naming: missing},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, _ := gitRepo(t)
			git(t, dir, "commit", "-q", "--allow-empty", "-m", "Test the plan\n\n"+c.message)
			bin, log := t.TempDir(), filepath.Join(t.TempDir(), "words")
			writeFile(t, filepath.Join(bin, "go"), "#!/bin/sh\nprintf '%s\\n' \"$@\" >'"+log+"'\ncase \"$*\" in *TestFails*) echo '--- FAIL'; exit 1 ;; esac\n")

			out, exit := runNamed(t, "test-run", "Run the go test arguments of the commit's trailer", dir, "", "PATH="+bin+":"+os.Getenv("PATH"))

			if words := strings.Join(strings.Fields(readLog(t, log)), " "); words != c.ran || (exit == 0) != (c.naming == "") || !strings.Contains(out, c.naming) || !strings.Contains(out, c.ran) {
				t.Errorf("go ran %q, exit %d, output:\n%s\nwant go to run %q and the log to show it, or a failure naming %q", words, exit, out, c.ran, c.naming)
			}
			if _, err := os.Stat(filepath.Join(dir, "owned")); err == nil {
				t.Error("the trailer ran a shell command in the job")
			}
		})
	}
}

// The scans check every block's branch protection names stands for the template's scans, gitleaks over the run's commits among them, so it reads the result of the template's call rather than scanning on its own.
func TestPublishBlockWorkflow_ScansEveryEventBeforePublish(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	step := func(job, key, value string) string { return strconv.FormatBool(stepWith(all, job, key, value)) }
	cases := []struct{ name, got, want string }{
		{"the secrets job waits for the Go template's call and the OpenTofu block's scans and runs whatever they ended, so a failed or skipped call reads failed and never skipped, and is granted nothing, since it reads only the two results",
			fieldOf(all, "jobs.secrets.needs") + " " + fieldOf(all, "jobs.secrets.if") + " " + fieldOf(all, "jobs.secrets.permissions"), "[go, security] ${{ !cancelled() && " + offTestRuns + " }} {}"},
		{"the secrets job checks out nothing", step("secrets", "uses", "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1"), "false"},
		{"every event but a test run lints", fieldOf(all, "jobs.scripts.if"), "${{ " + offTestRuns + " }}"},
		{"the scripts job checks the block out beside the kit", step("scripts", "with.path", "block"), "true"},
		{"the scripts job takes its lint from kit-ref", step("scripts", "with.ref", "${{ inputs.kit-ref }}"), "true"},
		{"the scripts job lints the block with the kit's script", step("scripts", "run", "bash block-kit/scripts/lint-scripts.sh block"), "true"},
		{"the scripts job fails a block whose shipped files fetch a tool from a release page", step("scripts", "run", "bash block-kit/scripts/check-runtime-downloads.sh block"), "true"},
		{"an OpenTofu block alone, since the Go template scans a Go block, runs the template's security workflow at this release, refusing an exception for a vulnerability a fixed version clears",
			fieldOf(all, "jobs.security.uses") + " " + fieldOf(all, "jobs.security.if") + " " + fieldOf(all, "jobs.security.with.refuse-fixable-exceptions"), "$/.github/workflows/security.yml inputs.opentofu-only && " + offTestRuns + " true"},
	}
	checkFields(t, "publish-block.yml", "", cases)
}

// The scans check passes exactly where the template's scans for the block's kind passed, and names the result otherwise.
func TestPublishBlockWorkflow_TheScansCheckPassesOnlyWhereTheTemplatesScansPassed(t *testing.T) {
	const name = "Pass only where every scan of the template passed"
	all := templateFields(t, "publish-block.yml")
	env := func(key string) string { return all[stepOf(all, "secrets", "name", name)+"env."+key] }
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{{"the check reads both results and the block's kind",
		env("GO") + " " + env("SECURITY") + " " + env("OPENTOFU_ONLY"), "${{ needs.go.result }} ${{ needs.security.result }} ${{ inputs.opentofu-only }}"}})
	for _, c := range []struct{ name, opentofu, goResult, security, naming string }{
		{"a Go block whose template call passed passes", "false", "success", "skipped", ""},
		{"a Go block whose template call failed fails naming the result", "false", "failure", "skipped", "ci-go.yml ended failure"},
		{"a Go block whose template call was skipped fails naming the result", "false", "skipped", "skipped", "ci-go.yml ended skipped"},
		{"an OpenTofu block whose scans passed passes", "true", "skipped", "success", ""},
		{"an OpenTofu block whose scans failed fails naming the result", "true", "skipped", "failure", "security.yml ended failure"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, exit := runNamed(t, "secrets", name, t.TempDir(), "", "OPENTOFU_ONLY="+c.opentofu, "GO="+c.goResult, "SECURITY="+c.security)

			wantVerdict(t, name, out, exit, c.naming)
		})
	}
}

func keysUnder(all map[string]string, prefix string) string {
	under := slices.DeleteFunc(slices.Sorted(maps.Keys(all)), func(k string) bool { return !strings.HasPrefix(k, prefix) })
	return strings.ReplaceAll(strings.Join(under, " "), prefix, "")
}

// A Go block's build, tests, scans, image gates, push and signing are the Go template's at the release the caller names, which pushes only once every gate and every block-only check passed.
func TestPublishBlockWorkflow_TheGoJobCallsTheGoTemplateAtThisRelease(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the job runs for a Go block alone, once its inputs are named and its credential runner accepted", fieldOf(all, "jobs.go.if"), "${{ !cancelled() && !inputs.opentofu-only && needs.template-inputs.result == 'success' && needs.credential-runner.result == 'success' && " + offTestRuns + " }}"},
		{"the job waits for the block-only checks, whose result decides the push", fieldOf(all, "jobs.go.needs"), "[template-inputs, credential-runner, conformance, scripts]"},
		{"the job grants the template what its push and sign jobs ask for, which GitHub checks even where they are skipped", fieldOf(all, "jobs.go.permissions.contents") + " " + fieldOf(all, "jobs.go.permissions.packages") + " " + fieldOf(all, "jobs.go.permissions.id-token"), "read write write"},
		{"the job hands the template only these inputs, so a new one, a loosening one included, fails here until it is reviewed and listed", keysUnder(all, "jobs.go.with."), "aws-region aws-role credential-runs-on images login private-images push refuse-fixable-exceptions registry runs-on test-shards"},
		{"the template builds the images and pushes to the registry the inputs job names", fieldOf(all, "jobs.go.with.images") + " " + fieldOf(all, "jobs.go.with.registry"),
			"${{ needs.template-inputs.outputs.images }} ${{ needs.template-inputs.outputs.registry }}"},
		{"the template logs in to GitHub's registry for a caller naming ghcr-repository, and to ECR with the publish role through the run's identity for any other", fieldOf(all, "jobs.go.with.login") + " " + fieldOf(all, "jobs.go.with.aws-role") + " " + fieldOf(all, "jobs.go.with.aws-region"),
			"${{ inputs.ghcr-repository != '' && 'github-packages' || 'ecr' }} ${{ vars.AWS_BLOCK_PUBLISH_ROLE_ARN }} ${{ inputs.aws-region }}"},
		{"the template keeps a package from an anonymous reader for a caller naming ghcr-repository, unless its own repository is public", fieldOf(all, "jobs.go.with.private-images"), "${{ " + keptPrivate + " }}"},
		{"the template refuses an exception for a vulnerability a fixed version clears", fieldOf(all, "jobs.go.with.refuse-fixable-exceptions"), "true"},
		{"the template pushes only on a push to main of a caller naming a registry, once the block-only checks passed", fieldOf(all, "jobs.go.with.push"),
			"${{ " + namesARegistry + " && " + onAPushToMain + " && needs.conformance.result == 'success' && needs.scripts.result == 'success' }}"},
		{"the inputs job runs for a Go block alone and is granted nothing", fieldOf(all, "jobs.template-inputs.if") + " " + fieldOf(all, "jobs.template-inputs.permissions"), "${{ !inputs.opentofu-only && " + offTestRuns + " }} {}"},
		{"extra-images is optional and names no image by default", fieldOf(all, "on.workflow_call.inputs.extra-images.required") + " " + inputOf(all, "extra-images"), "false string '[]'"},
		{"test-shards is optional, reaches the template and has the template's own type and default", fieldOf(all, "on.workflow_call.inputs.test-shards.required") + " " + fieldOf(all, "jobs.go.with.test-shards") + " " + inputOf(all, "test-shards"), "false ${{ inputs.test-shards }} " + inputOf(templateFields(t, "ci-go.yml"), "test-shards")},
	})
}

// The block's own image takes the name of the repository the caller names, any further image passes the gates and is never pushed, and the registry is the ghcr.io owner's or that of the publish role's account, which the publish job pushes the record to.
func TestPublishBlockWorkflow_TheInputsJobNamesTheImagesAndTheRegistry(t *testing.T) {
	const name = "Name the images and the registry the template builds and pushes"
	all := templateFields(t, "publish-block.yml")
	env := func(key string) string { return all[stepOf(all, "template-inputs", "name", name)+"env."+key] }
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the step reads the caller's inputs and the publish role its organisation sets through the environment", env("ECR_REPOSITORY") + " " + env("GHCR_REPOSITORY") + " " + env("ECR_REGION") + " " + env("EXTRA_IMAGES") + " " + env("PUBLISH_ROLE"),
			"${{ inputs.ecr-repository }} ${{ inputs.ghcr-repository }} ${{ inputs.aws-region }} ${{ inputs.extra-images }} ${{ vars.AWS_BLOCK_PUBLISH_ROLE_ARN }}"},
		{"the job hands on the images and the registry the step writes", fieldOf(all, "jobs.template-inputs.outputs.images") + " " + fieldOf(all, "jobs.template-inputs.outputs.registry"), "${{ steps.inputs.outputs.images }} ${{ steps.inputs.outputs.registry }}"},
	})
	const role = "arn:aws:iam::123456789012:role/block-publish"
	for _, c := range []struct{ name, repository, ghcr, role, extra, naming, images, registry string }{
		{name: "a caller naming a ghcr.io repository builds its image under that name for its owner's registry, also where the organisation still sets a publish role", ghcr: "shop/billing-db", role: role, extra: "[]",
			images: `[{"name":"billing-db","dockerfile":"Dockerfile","context":"."}]`, registry: "ghcr.io/shop"},
		{name: "a caller naming a registry builds its image under that name in the role's account", repository: "mitstack-postgres-db", role: role, extra: "[]",
			images: `[{"name":"mitstack-postgres-db","dockerfile":"Dockerfile","context":"."}]`, registry: "123456789012.dkr.ecr.eu-central-1.amazonaws.com"},
		{name: "a caller naming no registry and holding no role builds an image named block and names no registry", extra: "[]",
			images: `[{"name":"block","dockerfile":"Dockerfile","context":"."}]`},
		{name: "a further image passes the gates beside the block's and is never pushed, whatever it asks", repository: "mitstack-node-agent", role: role,
			extra:  `[{"name":"agent","dockerfile":"agent/Dockerfile","context":"agent","push":true}]`,
			images: `[{"name":"mitstack-node-agent","dockerfile":"Dockerfile","context":"."},{"name":"agent","dockerfile":"agent/Dockerfile","context":"agent","push":false}]`, registry: "123456789012.dkr.ecr.eu-central-1.amazonaws.com"},
		{name: "further images that are no JSON list fail naming the input", extra: `{"name":"agent"}`, naming: "extra-images"},
		{name: "a further image taking the block image's name fails naming it", repository: "mitstack-node-agent", extra: `[{"name":"mitstack-node-agent","dockerfile":"Dockerfile","context":"."}]`, naming: "mitstack-node-agent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "github-output")
			writeFile(t, output, "")

			out, exit := runNamed(t, "template-inputs", name, t.TempDir(), "", "ECR_REPOSITORY="+c.repository, "GHCR_REPOSITORY="+c.ghcr, "ECR_REGION=eu-central-1", "EXTRA_IMAGES="+c.extra, "PUBLISH_ROLE="+c.role, "GITHUB_OUTPUT="+output)

			want := cmp.Or(c.naming, "images="+c.images+"\nregistry="+c.registry+"\n")
			if got := readFile(t, output); (exit != 0) != (c.naming != "") || !strings.Contains(out, c.naming) || got != want && got != "" {
				t.Errorf("exit %d, output:\n%s\n$GITHUB_OUTPUT = %q; want %q, or a failure naming it and no output", exit, out, got, want)
			}
		})
	}
}

// An OpenTofu block's image is built on the base images the operator's registry holds, so the job judges that very image with the template's image gates at this release, on every event, and pushes nothing.
func TestPublishBlockWorkflow_TheOpenTofuJobRunsTheTemplatesImageGatesOnTheImageItBuilt(t *testing.T) {
	const job, gates = "opentofu-conformance", "Run the template's image gates on the block image"
	all := templateFields(t, "publish-block.yml")
	step := func(name, key string) string { return all[stepOf(all, job, "name", name)+key] }
	template := stepAt(all, job, "with.path", "block-kit-template")
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the template's scripts come from the commit of this workflow, whichever kit-ref the caller names", all["jobs."+job+".steps."+strconv.Itoa(template)+".with.repository"] + " " + all["jobs."+job+".steps."+strconv.Itoa(template)+".with.ref"], "mitstack-eu/block-kit ${{ job.workflow_sha }}"},
		{"the gates carry no if, so every event judges the image", step(gates, "if"), ""},
		{"the gates refuse an exception for a vulnerability a fixed version clears", step(gates, "env.REFUSE_FIXABLE_EXCEPTIONS"), "true"},
		{"the findings and SBOM are kept whatever the verdict", step("Keep the image gates' findings and SBOM", "if") + " " + step("Keep the image gates' findings and SBOM", "with.path"),
			"always() ${{ runner.temp }}/image-gates/*.findings.json\n${{ runner.temp }}/image-gates/*.cdx.json"},
	})
	for _, refused := range []string{"", "CVE-2026-1"} {
		t.Run("the gates refusing "+cmp.Or(refused, "nothing"), func(t *testing.T) {
			temp := t.TempDir()
			writeFile(t, filepath.Join(temp, "block-kit-template", "scripts", "image-gates.sh"), "printf 'gated %s|' \"$@\"; echo\n[ -z \"$REFUSED\" ] || { echo \"FAIL: block: $REFUSED\"; exit 1; }\n")

			out, exit := runNamed(t, job, gates, t.TempDir(), "", "RUNNER_TEMP="+temp, "GITHUB_SHA=c0ffee", "REFUSED="+refused)

			want := `gated .|gated {"name":"block","image":"block:c0ffee","push":false}|gated ` + temp + "/image-gates|"
			if (exit != 0) != (refused != "") || !strings.Contains(out, want) || !strings.Contains(out, refused) {
				t.Errorf("exit %d, output:\n%s\nwant the gates run on the built image as %s, failing the step exactly when they refuse %q", exit, out, want, refused)
			}
		})
	}
}

// The caller's go.mod names the Go its code builds with, and the kit's go.mod the Go of the kit's tools, so no Go release is typed into the workflow.
func TestPublishBlockWorkflow_EveryGoSetupReadsAGoMod(t *testing.T) {
	raw := readFile(t, "../.github/workflows/publish-block.yml")
	if typed := regexp.MustCompile(`scan-image\.sh|go-version:`).FindAllString(raw, -1); len(typed) != 0 {
		t.Errorf("publish-block.yml holds %q; want no typed Go release and no call of the scan the template's image gates replace", typed)
	}
	const block, kit = "go.mod", "block-kit/go.mod"
	want := map[string]string{"conformance": block, "opentofu-conformance": kit, "delivery": kit, "attest": block, "publish": kit, "test-run": block}
	if got := goSetups(workflowFields(raw)); !maps.Equal(got, want) {
		t.Errorf("publish-block.yml sets up Go from %q; want %q", got, want)
	}
}

const (
	onAPushToMain = "github.event_name == 'push' && github.ref == format('refs/heads/{0}', github.event.repository.default_branch)"
	everyCheck    = "[conformance, opentofu-conformance, secrets, scripts, go]"

	namesARegistry = "!(inputs.ecr-repository == '' && inputs.ghcr-repository == '')"
	keptPrivate    = "inputs.ghcr-repository != '' && github.event.repository.visibility != 'public'"
)

func TestPublishBlockWorkflow_PublishesOnlyForACallerNamingARegistry(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	credentials := stepOf(all, "publish", "with.role-to-assume", "${{ vars.AWS_BLOCK_PUBLISH_ROLE_ARN }}")
	if credentials == "" {
		t.Fatal("publish has no step assuming the role vars.AWS_BLOCK_PUBLISH_ROLE_ARN names")
	}
	step := func(name, key string) string { return fieldOf(all, stepOf(all, "publish", "name", name)+key) }
	cases := []struct{ name, got, want string }{
		{"ecr-repository is optional, so a block repository's ci.yml may name no registry", fieldOf(all, "on.workflow_call.inputs.ecr-repository.required"), "false"},
		{"ghcr-repository is optional and empty unless a caller sets it", fieldOf(all, "on.workflow_call.inputs.ghcr-repository.required") + " " + inputOf(all, "ghcr-repository"), "false string ''"},
		{"a caller naming no registry gets no publish on a push to main, and a caller naming either one publishes there",
			fieldOf(all, "jobs.publish.if"), "${{ !cancelled() && !failure() && " + namesARegistry + " && " + onAPushToMain + " && " + offTestRuns + " }}"},
		{"a caller naming ECR with no publish role fails at the credentials step, which every such caller runs and no other", fieldOf(all, credentials+"if"), "inputs.ecr-repository != ''"},
		{"only a caller naming ECR logs in to it", step("Log in to ECR", "if"), "inputs.ecr-repository != ''"},
		{"only a caller naming ghcr.io logs in to it, by the template's own login with the job's token", step(ghcrLogin, "if") + " " + step(ghcrLogin, "env.REGISTRY_TOKEN"), "inputs.ghcr-repository != '' ${{ github.token }}"},
		{"every later step reads the one repository the caller names", fieldOf(all, "jobs.publish.env.REPOSITORY"), "${{ inputs.ecr-repository || inputs.ghcr-repository }}"},
		{"a caller naming no registry gets the no-registry summary on a push to main where publish would have run",
			fieldOf(all, "jobs.no-registry.if"), "${{ !cancelled() && !failure() && inputs.ecr-repository == '' && inputs.ghcr-repository == '' && " + onAPushToMain + " && " + offTestRuns + " }}"},
		{"the no-registry summary waits for every check, as publish does", fieldOf(all, "jobs.no-registry.needs"), everyCheck},
		{"the no-registry summary job is granted nothing, since it only writes the summary", fieldOf(all, "jobs.no-registry.permissions"), "{}"},
	}
	checkFields(t, "publish-block.yml", "", cases)
}

// A block repository naming no registry still gets its checks, its platform verdict and its attestation, since none of those jobs reads the registry.
func TestPublishBlockWorkflow_ACallerNamingNoRegistryGetsItsChecksAndAttestation(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	for _, job := range []string{"conformance", "opentofu-conformance", "secrets", "scripts", "platform-verdict", "attest"} {
		if !slices.Contains(jobsOf(all), job) {
			t.Errorf("publish-block.yml has no job %s", job)
		}
		for path, v := range all {
			if strings.HasPrefix(path, "jobs."+job+".") && (strings.Contains(v, "inputs.ecr-repository") || strings.Contains(v, "inputs.ghcr-repository")) {
				t.Errorf("%s = %q reads the registry, want %s to run whether or not a caller names one", path, v, job)
			}
		}
	}
}

func TestPublishBlockWorkflow_ACallerNamingNoRegistryReadsInTheSummaryThatNothingWasPublished(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")

	out, exit := runNamed(t, "no-registry", "Say that no registry was named and nothing was published", t.TempDir(), "", "GITHUB_STEP_SUMMARY="+summary)

	if got, want := readLog(t, summary), "No image registry was named in the ghcr-repository or ecr-repository input, so nothing was published.\n"; exit != 0 || got != want {
		t.Errorf("exit %d, output:\n%s\nthe run's summary = %q, want %q", exit, out, got, want)
	}
}

const (
	ghcrLogin   = "Log in to GitHub's registry"
	ghcrListed  = "Refuse a package an anonymous reader can list"
	ghcrPrivate = "Refuse an image an anonymous reader can read"
)

// Every job that pushes waits for the credential runner gate, so a registry refused there receives nothing.
func TestPublishBlockWorkflow_ARegistryNoReleaseCanGoToIsRefusedBeforeAnyPush(t *testing.T) {
	const name = "Refuse a registry this release cannot go to"
	all := templateFields(t, "publish-block.yml")
	step := func(key string) string { return fieldOf(all, stepOf(all, "credential-runner", "name", name)+key) }
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"a caller naming no ghcr.io repository skips the check", step("if"), "inputs.ghcr-repository != ''"},
		{"the kit's script checks both inputs", step("run") + " " + step("env.ECR_REPOSITORY") + " " + step("env.GHCR_REPOSITORY"), "bash block-kit/scripts/release-registry.sh ${{ inputs.ecr-repository }} ${{ inputs.ghcr-repository }}"},
	})
	for _, c := range []struct{ name, ecr, ghcr, naming string }{
		{"a package of the calling repository's owner passes, in the lower case GitHub's registry takes", "", "shop/billing-db", ""},
		{"a package beside an ECR repository is refused, since a release goes to one", "billing-db", "shop/billing-db", "name one of them"},
		{"a package of another owner is refused, since the job's token cannot push there", "", "other/billing-db", "owner shop"},
		{"a package written with the registry's host is refused", "", "ghcr.io/shop/billing-db", "'ghcr.io/shop/billing-db' is not <owner>/<name>"},
		{"a package holding a tag is refused", "", "shop/billing-db:v1", "'shop/billing-db:v1' is not <owner>/<name>"},
		{"a package holding a capital letter is refused", "", "shop/Billing", "'shop/Billing' is not <owner>/<name>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, exit := runBash(t, []string{"GITHUB_REPOSITORY_OWNER=Shop", "ECR_REPOSITORY=" + c.ecr, "GHCR_REPOSITORY=" + c.ghcr}, "release-registry.sh")

			wantVerdict(t, name, out, exit, c.naming)
		})
	}
}

// kitAtTemplate returns a RUNNER_TEMP holding this kit where publish keeps the template's checkout.
func kitAtTemplate(t *testing.T) string {
	t.Helper()
	kit, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	if err := os.Symlink(kit, filepath.Join(temp, "block-kit-template")); err != nil {
		t.Fatal(err)
	}
	return temp
}

func TestPublishBlockWorkflow_TheGitHubRegistryLoginHandsOnTheRegistryAndTheJobsToken(t *testing.T) {
	g := newGateRun(t, "", []string{"crane"})
	g.stub("crane", "#!/usr/bin/env bash\nprintf '%s < %s\\n' \"$*\" \"$(cat)\" >> \"$STUB_LOG/calls\"\n")
	env := filepath.Join(t.TempDir(), "github-env")
	writeFile(t, env, "")

	out, exit := runNamed(t, "publish", ghcrLogin, t.TempDir(), "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "REGISTRY_TOKEN=ghs_job", "GITHUB_ACTOR=bot", "GITHUB_ENV="+env)...)

	wantVerdict(t, ghcrLogin, out, exit)
	if got, want := g.calls(), "auth login ghcr.io -u bot --password-stdin < ghs_job\n"; got != want {
		t.Errorf("crane was called with %q; want %q, the token on stdin alone", got, want)
	}
	if got := readFile(t, env); got != "REGISTRY=ghcr.io\n" {
		t.Errorf("$GITHUB_ENV = %q; want the registry every later step reads", got)
	}
}

func TestPublishBlockWorkflow_TheProbeReadsGitHubsRegistryAndGuessesNothing(t *testing.T) {
	const probe, commit = "Probe the version tag and its provenance record", "0123456789abcdef0123456789abcdef01234567"
	ours, other := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	record := "sha256-" + strings.Repeat("a", 64) + ".prov"
	for _, c := range []struct{ name, version, record, commit, recorded, unread, naming, want string }{
		{name: "a record of another version of the same image fails naming that version", version: ours, record: other, commit: ours, recorded: "1.1.0", naming: "describes v1.1.0"},
		{name: "a version the package does not hold is published by this run", want: "tag=v1.2.0\npublished=false\nrecord=false\nbuilt=true\n"},
		{name: "a version this commit built with its record needs no write", version: ours, record: other, commit: ours, want: "tag=v1.2.0\npublished=true\ndigest=" + ours + "\nbuilt=true\nrecord=true\n"},
		{name: "a version this commit built with no record has it completed", version: ours, commit: ours, want: "tag=v1.2.0\npublished=true\ndigest=" + ours + "\nbuilt=true\nrecord=false\n"},
		{name: "a version another commit built with no record fails naming the commit", version: ours, commit: other, naming: commit},
		{name: "a refused read fails with the registry's answer, and is never read as absent", unread: "DENIED: permission_denied: read_package", naming: "permission_denied: read_package"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"crane"})
			g.stub("crane", `#!/usr/bin/env bash
case "$*" in
  "digest ghcr.io/shop/billing-db:v1.2.0") held=$HELD_VERSION ;;
  "digest ghcr.io/shop/billing-db:`+record+`") held=$HELD_RECORD ;;
  "digest ghcr.io/shop/billing-db:$GITHUB_SHA") held=$HELD_COMMIT ;;
  "manifest ghcr.io/shop/billing-db:`+record+`") held='{"layers":[{"digest":"sha256:cccc"}]}' ;;
  "blob ghcr.io/shop/billing-db@sha256:cccc") held='{"payload":{"blockVersion":"'${RECORDED:-1.2.0}'"}}' ;;
  *) echo "no such call: $*" >&2; exit 99 ;;
esac
[ -z "$held" ] || { echo "$held"; exit 0; }
echo "${UNREAD:-MANIFEST_UNKNOWN: manifest unknown}" >&2
exit 1
`)
			block, files := t.TempDir(), t.TempDir()
			writeFile(t, filepath.Join(block, "manifest.yaml"), "spec:\n  version: 1.2.0\n")
			output, env := filepath.Join(files, "output"), filepath.Join(files, "env")
			writeFile(t, output, "")
			writeFile(t, env, "")

			out, exit := runNamed(t, "publish", probe, block, "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "REGISTRY=ghcr.io", "REPOSITORY=shop/billing-db", "GITHUB_SHA="+commit, "GITHUB_OUTPUT="+output, "GITHUB_ENV="+env,
				"HELD_VERSION="+c.version, "HELD_RECORD="+c.record, "HELD_COMMIT="+c.commit, "RECORDED="+c.recorded, "UNREAD="+c.unread)...)

			wantVerdict(t, probe, out, exit, c.naming)
			if got := readFile(t, output); c.naming == "" && got != c.want {
				t.Errorf("$GITHUB_OUTPUT = %q; want %q", got, c.want)
			}
		})
	}
}

// GitHub never makes a public package private again, so an OpenTofu block's package is judged before publish pushes to it and its image after.
func TestPublishBlockWorkflow_AnOpenTofuPackageAnAnonymousReaderCanReadStopsTheRelease(t *testing.T) {
	const push, digest = "Push the image", "sha256:aaaa"
	all := templateFields(t, "publish-block.yml")
	at := func(name string) int { return stepAt(all, "publish", "name", name) }
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the package is judged for an OpenTofu block whose repository is not public", fieldOf(all, stepOf(all, "publish", "name", ghcrListed)+"if"), "inputs.opentofu-only && " + keptPrivate},
		{"the image is judged for a Go block too, since a re-run of publish alone skips the template's check", fieldOf(all, stepOf(all, "publish", "name", ghcrPrivate)+"if"), keptPrivate},
		{"the package is judged before the push, and the image after it and before the record is signed and the release tag cut",
			strconv.FormatBool(at(ghcrListed) >= 0 && at(ghcrListed) < at(push) && at(push) < at(ghcrPrivate) && at(ghcrPrivate) < at("blockprov build")), "true"},
	})
	for step, read := range map[string]string{ghcrListed: "ls ghcr.io/shop/billing-db", ghcrPrivate: "manifest ghcr.io/shop/billing-db@" + digest} {
		_, ref, _ := strings.Cut(read, " ")
		for _, c := range []struct{ name, refusal, naming string }{
			{"a private package, and one GitHub does not hold yet, passes", "DENIED: requested access to the resource is denied", ""},
			{"one an anonymous reader can read fails naming it", "", ref + " reads as public"},
			{"a network error fails closed", "dial tcp: connection refused", "connection refused"},
			{"a rate limit fails closed", "TOOMANYREQUESTS: status code 429", "429"},
			{"a server error fails closed", "unexpected status code 503 Service Unavailable", "503"},
		} {
			t.Run(step+": "+c.name, func(t *testing.T) {
				g := newGateRun(t, "", []string{"crane"})
				g.stub("crane", craneStub)

				out, exit := runNamed(t, "publish", step, t.TempDir(), "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "REGISTRY=ghcr.io", "REPOSITORY=shop/billing-db", "IMAGE_DIGEST="+digest, "BEFORE="+c.refusal, "AFTER="+c.refusal)...)

				wantVerdict(t, step, out, exit, c.naming)
				if got := g.calls(); got != read+"\n" {
					t.Errorf("crane was called with %q; want one anonymous %s", got, read)
				}
			})
		}
	}
}

// ghcr.io lets a push move a tag, so the version tag is read once the image's digest is known and before it is pushed.
func TestPublishBlockWorkflow_AnOpenTofuPushNeverMovesAVersionTagOnGitHubsRegistry(t *testing.T) {
	const step, image, digest = "Push the image", "ghcr.io/shop/billing-db", "sha256:aaaa"
	for _, c := range []struct{ name, existing, unread, naming string }{
		{"a version the package does not hold is pushed", "", "MANIFEST_UNKNOWN", ""},
		{"a version naming the same digest is pushed again", digest, "", ""},
		{"a version naming another digest is refused", "sha256:bbbb", "", image + ":v1.2.0 already names sha256:bbbb"},
		{"a version whose read fails is refused", "", "status code 503", "503"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"crane"})
			g.stub("crane", craneStub)
			writeFile(t, filepath.Join(g.bin, "docker"), "#!/usr/bin/env bash\necho \"docker $1 ${*: -1}\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != inspect ] || echo "+image+"@"+digest+"\n")
			block := t.TempDir()
			writeFile(t, filepath.Join(block, "manifest.yaml"), "spec:\n  version: 1.2.0\n")

			out, exit := runNamed(t, "publish", step, block, "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "REGISTRY=ghcr.io", "REPOSITORY=shop/billing-db", "GITHUB_SHA=c0ffee", "GITHUB_ENV="+filepath.Join(block, "github-env"), "EXISTING="+c.existing, "UNREAD="+c.unread)...)

			wantVerdict(t, step, out, exit, c.naming)
			read, pushed := strings.Index(g.calls(), "digest "+image+":v1.2.0\n"), strings.Index(g.calls(), "docker push "+image+":v1.2.0\n")
			if read < strings.Index(g.calls(), "docker push "+image+":c0ffee\n") || (pushed > read) != (c.naming == "") || (pushed < 0) != (c.naming != "") {
				t.Errorf("calls:\n%s\nwant the version tag read after the commit's push, and pushed only where it is free or the same", g.calls())
			}
		})
	}
}

// GitHub cancels an older waiting run of a group, so a group holds one version of one package, and a caller naming ECR, whose tags never move, waits for no other run.
func TestPublishBlockWorkflow_TwoRunsReleasingOneVersionToGitHubsRegistryTakeTurns(t *testing.T) {
	const step = "Read the version the release waits its turn by"
	all := templateFields(t, "publish-block.yml")
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the group names the package and its version, or this run alone", fieldOf(all, "jobs.publish.concurrency.group"),
			"block-release-${{ github.ref }}-${{ inputs.ghcr-repository != '' && format('{0}-v{1}', inputs.ghcr-repository, needs.scripts.outputs.version) || format('{0}-{1}', inputs.block-id, github.run_id) }}"},
		{"a release in progress is never cancelled", fieldOf(all, "jobs.publish.concurrency.cancel-in-progress"), "false"},
		{"the version comes from the job that reads the block's tree", fieldOf(all, "jobs.scripts.outputs.version"), "${{ steps.version.outputs.version }}"},
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "block", "manifest.yaml"), "spec:\n  version: 1.2.0\n")

	out, exit := runNamed(t, "scripts", step, dir, "", "GITHUB_OUTPUT="+filepath.Join(dir, "output"))

	if got := readLog(t, filepath.Join(dir, "output")); exit != 0 || got != "version=1.2.0\n" {
		t.Errorf("exit %d, output:\n%s\n$GITHUB_OUTPUT = %q; want the manifest's version", exit, out, got)
	}
}

const (
	kitScript   = `bash "$RUNNER_TEMP/block-kit/scripts/`
	writePRBase = kitScript + `write-pr-base.sh" "$BASE_SHA" "$RUNNER_TEMP"`
)

// stepAt returns the index of job's first step whose key holds value, or -1.
func stepAt(all map[string]string, job, key, value string) int {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(stepOf(all, job, key, value), "jobs."+job+".steps."), "."))
	if err != nil {
		return -1
	}
	return n
}

// Both conformance jobs hand blockverify a pull request's base manifest and changed files through the kit's two scripts, so the version rule reads one implementation, and the platform's address, so the type snapshot is compared on every event, and both run the block's alert rule tests, since either one is the block's required conformance check.
func TestPublishBlockWorkflow_BothConformanceJobsHandBlockverifyItsInputsAndRunTheBlocksRuleTests(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	jobs := []struct{ job, judge string }{
		{"conformance", kitScript + `run-blockverify.sh" ./blockverify blockverify-report.json "$EVENT_NAME" "$RUNNER_TEMP" --api-url "$API_URL"`},
		{"opentofu-conformance", kitScript + `run-blockverify.sh" "$RUNNER_TEMP/blockverify" "$RUNNER_TEMP/blockverify-report.json" "$EVENT_NAME" "$RUNNER_TEMP" --opentofu-only --api-url "$API_URL"`},
	}
	for _, j := range jobs {
		moved, wrote, judged, polled := stepAt(all, j.job, "run", `mv block-kit "$RUNNER_TEMP/block-kit"`), stepAt(all, j.job, "run", writePRBase), stepAt(all, j.job, "run", j.judge), stepAt(all, j.job, "run", `"$RUNNER_TEMP/checkpolls" -base "$BASE_SHA"`)
		tested := stepAt(all, j.job, "run", kitScript+`run-rule-tests.sh" .`)
		step := func(i int, key string) string { return all["jobs."+j.job+".steps."+strconv.Itoa(i)+"."+key] }
		cases := []struct{ name, got, want string }{
			{"the kit reaches RUNNER_TEMP before the write, the write comes before blockverify and checkpolls, and checkpolls, built from the kit checkout, judges a pull request alone against its base", strconv.FormatBool(moved >= 0 && moved < wrote && wrote < judged && wrote < polled && stepWith(all, j.job, "run", `go build -o "$RUNNER_TEMP/checkpolls" ./cmd/checkpolls`)) + " " + step(polled, "if") + " " + step(polled, "env.BASE_SHA"), "true github.event_name == 'pull_request' ${{ github.event.pull_request.base.sha }}"},
			{"the write runs on a pull request alone, since a push has no base commit", step(wrote, "if"), "github.event_name == 'pull_request'"},
			{"blockverify learns the event and the platform's address", step(judged, "env.EVENT_NAME") + " " + step(judged, "env.API_URL"), "${{ github.event_name }} ${{ inputs.api-url }}"},
			{"the fetch takes the job's token, since the checkout keeps none", step(wrote, "env.FETCH_TOKEN"), "${{ github.token }}"},
			{"the block's alert rule tests run from the kit once it reaches RUNNER_TEMP", strconv.FormatBool(moved >= 0 && moved < tested), "true"},
			{"the rule tests carry no if, so whichever job is the required conformance check runs them", fieldOf(all, "jobs."+j.job+".steps."+strconv.Itoa(tested)+".if"), "<absent>"},
		}
		checkFields(t, "publish-block.yml", j.job+": ", cases)
	}
}

// The Go conformance job refuses a block's import of the core module or of another block's module on every event, with the check built from kit-ref and run once the kit checkout has left the block's tree.
func TestPublishBlockWorkflow_TheGoConformanceJobRunsTheImportCheckOnEveryEvent(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	const job = "conformance"
	built := stepAt(all, job, "run", `go build -o "$RUNNER_TEMP/checkimports" ./cmd/checkimports`)
	moved := stepAt(all, job, "run", `mv block-kit "$RUNNER_TEMP/block-kit"`)
	judged := stepAt(all, job, "run", `"$RUNNER_TEMP/checkimports" .`)
	step := func(i int, key string) string { return fieldOf(all, "jobs."+job+".steps."+strconv.Itoa(i)+"."+key) }
	cases := []struct{ name, got, want string }{
		{"the check is built from the kit checkout, outside the block's tree", step(built, "working-directory"), "block-kit"},
		{"the check judges the block once the kit checkout has left its tree, so the kit is not judged as a module nested in it", strconv.FormatBool(built >= 0 && moved >= 0 && built < moved && moved < judged), "true"},
		{"the check carries no if, so every event runs it", step(judged, "if"), "<absent>"},
	}
	checkFields(t, "publish-block.yml", job+": ", cases)
}

// No job pushes to git, so no checkout writes the job's token into the tree where the block's own code and tests run.
func TestPublishBlockWorkflow_EveryCheckoutKeepsNoToken(t *testing.T) {
	raw := readFile(t, "../.github/workflows/publish-block.yml")
	all := workflowFields(raw)
	checkouts := 0
	for _, key := range slices.Sorted(maps.Keys(all)) {
		step, isUses := strings.CutSuffix(key, ".uses")
		if !isUses || !strings.Contains(step, ".steps.") || !strings.HasPrefix(all[key], "actions/checkout@") {
			continue
		}
		checkouts++
		if got := all[step+".with.persist-credentials"]; got != "false" {
			t.Errorf("checkout %s, named %q, sets persist-credentials %q, want false", step, all[step+".name"], got)
		}
	}
	if want := strings.Count(raw, "uses: actions/checkout@"); checkouts != want {
		t.Errorf("the test read %d checkout steps, but publish-block.yml has %d, so it missed some", checkouts, want)
	}
}

// The image copies the block's whole tree, so the OpenTofu job keeps blockverify and its report in RUNNER_TEMP, and it assumes no role, since the base image job pulls the operator image for it.
func TestPublishBlockWorkflow_TheOpenTofuJobBuildsBlockverifyFromItsKitCheckout(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	const job = "opentofu-conformance"
	kit, moved := stepAt(all, job, "with.ref", "${{ inputs.kit-ref }}"), stepAt(all, job, "run", `mv block-kit "$RUNNER_TEMP/block-kit"`)
	built := stepAt(all, job, "run", `go build -o "$RUNNER_TEMP/blockverify" ./verify/blockverify`)
	report := stepOf(all, job, "with.name", "blockverify-report")
	cases := []struct{ name, got, want string }{
		{"blockverify builds from the kit checkout before it leaves the tree", strconv.FormatBool(kit >= 0 && kit < built && built < moved), "true"},
		{"the build runs in the kit checkout", all["jobs."+job+".steps."+strconv.Itoa(built)+".working-directory"], "block-kit"},
		{"the job fetches the base images the base image job uploads, into the directory its build reads", all[stepOf(all, job, "name", "Fetch the base images")+"with.name"] + " " + all[stepOf(all, job, "name", "Fetch the base images")+"with.path"], "base-images ${{ runner.temp }}/base-images"},
		{"the base image job uploads that directory under that name", all[stepOf(all, "base-image", "name", "Hand the base images to the conformance job")+"with.name"] + " " + all[stepOf(all, "base-image", "name", "Hand the base images to the conformance job")+"with.path"], "base-images ${{ runner.temp }}/base-images"},
		{"a rerun of the base image job replaces the images an earlier attempt handed over", all[stepOf(all, "base-image", "name", "Hand the base images to the conformance job")+"with.overwrite"], "true"},
		{"the job assumes no AWS role", strconv.FormatBool(stepWith(all, job, "with.role-to-assume", "${{ vars.AWS_BLOCK_VERIFY_ROLE_ARN }}")), "false"},
		{"the report uploads whatever the verdict", all[report+"if"], "always()"},
		{"the report uploads from RUNNER_TEMP", all[report+"with.path"], "${{ runner.temp }}/blockverify-report.json"},
	}
	checkFields(t, "publish-block.yml", "", cases)
}

func TestPublishBlockWorkflow_AsksThePlatformOnlyWhereAStarterTurnsItOn(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"platform-verdict and post-attestation are off unless a starter sets them, and the sealed token is optional for a caller that turns neither on",
			all["on.workflow_call.inputs.platform-verdict.default"] + " " + all["on.workflow_call.inputs.post-attestation.default"] + " " + all["on.workflow_call.secrets.MITSTACK_API_TOKEN.required"], "false false false"},
		{"the platform's address defaults to production", all["on.workflow_call.inputs.api-url.default"], "https://api.mitstack.dev"},
		{"the verdict runs on a pull request alone", all["jobs.platform-verdict.if"], "inputs.platform-verdict && github.event_name == 'pull_request' && " + offTestRuns},
		{"the attestation runs on a push to the default branch alone, once every check passed", all["jobs.attest.if"] + " " + all["jobs.attest.needs"],
			"inputs.post-attestation && " + onAPushToMain + " && " + offTestRuns + " [credential-runner, conformance, secrets, scripts]"},
	})
}

// A caller whose organisation defines no board address runs the three checks it ran before, and the delivery job reports as skipped.
func TestPublishBlockWorkflow_JudgesDeliveryOnlyForACallerWithABoard(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	run := all[stepOf(all, "delivery", "name", "Judge the commit order and the board keys")+"run"]
	env := func(name string) string {
		return all[stepOf(all, "delivery", "name", "Judge the commit order and the board keys")+"env."+name]
	}
	cases := []struct{ name, got, want string }{
		{"the job runs on a pull request from a caller defining TRACKER_BASE_URL", all["jobs.delivery.if"], "github.event_name == 'pull_request' && vars.TRACKER_BASE_URL != '' && " + offTestRuns},
		{"the job reads contents alone", all["jobs.delivery.permissions.contents"], "read"},
		{"the board token is optional for a caller with no board", all["on.workflow_call.secrets.TRACKER_API_TOKEN.required"], "false"},
		{"the job checks out the full history the commit range needs", strconv.FormatBool(stepWith(all, "delivery", "with.fetch-depth", "0")), "true"},
		{"the job reads only the kit's go.mod from kit-ref, to set up the Go the check is built with", all[stepOf(all, "delivery", "name", "Checkout block-kit")+"with.ref"] + " " + all[stepOf(all, "delivery", "name", "Checkout block-kit")+"with.sparse-checkout"], "${{ inputs.kit-ref }} go.mod"},
		{"the job runs plain-delivery's pr-delivery at the release ci.yml runs, leaving a missing token to it", run, prDeliveryRun},
		{"the job reads the range and the title from the pull request event", env("BASE_SHA") + " " + env("HEAD_SHA") + " " + env("PR_TITLE"),
			"${{ github.event.pull_request.base.sha }} ${{ github.event.pull_request.head.sha }} ${{ github.event.pull_request.title }}"},
		{"the job reads the author's login from the pull request event", env("PR_AUTHOR"), "${{ github.event.pull_request.user.login }}"},
		{"the job reads the board with the caller's address and token", env("TRACKER_BASE_URL") + " " + env("TRACKER_API_TOKEN"), "${{ vars.TRACKER_BASE_URL }} ${{ secrets.TRACKER_API_TOKEN }}"},
		{"the Go conformance job still runs for every Go block", all["jobs.conformance.if"], "${{ !inputs.opentofu-only && " + offTestRuns + " }}"},
	}
	checkFields(t, "publish-block.yml", "", cases)
}

type platformCall struct{ method, uri, auth, body string }

func fakePlatform(t *testing.T, status int, answer string) (string, *[]platformCall) {
	t.Helper()
	var calls []platformCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, platformCall{r.Method, r.RequestURI, r.Header.Get("Authorization"), string(body)})
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

// runNamed runs the run script job names name, in dir, against the platform at apiURL, with override added last to its environment.
func runNamed(t *testing.T, job, name, dir, apiURL string, override ...string) (string, int) {
	t.Helper()
	all := templateFields(t, "publish-block.yml")
	prefix := stepOf(all, job, "name", name)
	if prefix == "" {
		t.Fatalf("%s runs nothing named %q", job, name)
	}
	script := filepath.Join(t.TempDir(), "named.sh")
	writeFile(t, script, all[prefix+"run"])
	env := append([]string{"API_URL=" + apiURL, "MITSTACK_API_TOKEN=mitstack_pat_sealed", "BLOCK_ID=@acme/billing-db"}, override...)
	return runBash(t, env, "-c", `cd "$1" && bash -e "$2"`, "named", dir, script)
}

// A caller that turns a job on without passing the secret, as a fork's pull request does, learns which secret is missing before any call, and a call the platform refuses fails naming the refusal.
func TestPublishBlockWorkflow_EveryPlatformCallSendsTheBlocksFilesAndFailsNamingAMissingSecretOrARefusal(t *testing.T) {
	const judge, fetch, post = "Ask the platform for its verdict on manifest.yaml", "Fetch the platform's manifest", "Post the attestation"
	const manifest, report, sealed, missing = "spec:\n  version: 1.0.0\n", `{"verdict":"pass"}`, "mitstack_pat_sealed", "needs the MITSTACK_API_TOKEN secret"
	const accepted, badField, otherBlock = `{"blockId":"@acme/billing-db","created":false,"dryRun":true}`, `{"error":"spec.params is not a field"}`, `{"error":"this token opens only the manifest, attestations and dry-run apply of block @acme/other"}`
	judged := []platformCall{{"POST", "/v1/blocks/apply?dryRun=true", "Bearer " + sealed, manifest}}
	fetched := []platformCall{{"GET", "/v1/blocks/%40acme%2Fbilling-db/manifest", "Bearer " + sealed, ""}}
	posted := []platformCall{{"POST", "/v1/blocks/%40acme%2Fbilling-db/attestations", "Bearer " + sealed, report}}
	for _, c := range []struct {
		name, job, step, token string
		status                 int
		answer                 string
		fails                  bool
		out, file              string
		calls                  []platformCall
	}{
		{"a verdict with no secret", "platform-verdict", judge, "", 200, accepted, true, missing, "", nil},
		{"a fetch with no secret", "attest", fetch, "", 200, manifest, true, missing, "", nil},
		{"a post with no secret", "attest", post, "", 201, report, true, missing, "", nil},
		{"a refused manifest", "platform-verdict", judge, sealed, 400, badField, true, "::error::The platform refused manifest.yaml with HTTP 400: " + badField, "", judged},
		{"a refused fetch", "attest", fetch, sealed, 403, otherBlock, true, "HTTP 403: " + otherBlock, "", fetched},
		{"a refused post", "attest", post, sealed, 403, otherBlock, true, "HTTP 403: " + otherBlock, "", posted},
		{"an accepted manifest", "platform-verdict", judge, sealed, 200, accepted, false, "The platform accepts manifest.yaml: " + accepted, "", judged},
		{"a fetch writes the platform's manifest over the checked-in one", "attest", fetch, sealed, 201, "metadata:\n  id: '@acme/billing-db'\n", false, "", "manifest.yaml", fetched},
		{"a post keeps the attestation the platform signed", "attest", post, sealed, 201, `{"claims":{}}`, false, "", "attestation.json", posted},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "manifest.yaml"), manifest)
			writeFile(t, filepath.Join(dir, "attestation-report.json"), report)
			apiURL, calls := fakePlatform(t, c.status, c.answer)

			out, exit := runNamed(t, c.job, c.step, dir, apiURL, "MITSTACK_API_TOKEN="+c.token)

			if (exit != 0) != c.fails || !strings.Contains(out, c.out) || !slices.Equal(*calls, c.calls) {
				t.Errorf("exit %d, output:\n%s\nplatform calls %+v; want failing=%v naming %q and calls %+v", exit, out, *calls, c.fails, c.out, c.calls)
			}
			if c.file != "" && readLog(t, filepath.Join(dir, c.file)) != c.answer {
				t.Errorf("%s = %q, want the platform's answer %q", c.file, readLog(t, filepath.Join(dir, c.file)), c.answer)
			}
		})
	}
}

// releaseSteps are the publish job's steps that guard, cut and announce a release tag, in the order they run.
var releaseSteps = []string{"Refuse a version tagged at another commit", "Tag the release at the commit it built", "Start the block's publisher at the release tag"}

// A release tag is cut only by a run that built its image or completes its record from this commit, after both are pushed, so a tag never names a commit that built nothing.
func TestPublishBlockWorkflow_TagsAReleaseOnlyFromTheCommitThatBuiltItsImage(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	step := func(name, key string) string { return all[stepOf(all, "publish", "name", name)+key] }
	cases := []struct{ name, got, want string }{
		{"the publish job may push the tag", all["jobs.publish.permissions.contents"], "write"},
		{"the publish job may start the publisher", all["jobs.publish.permissions.actions"], "write"},
		{"the publisher a caller names is optional", all["on.workflow_call.inputs.publisher-workflow.required"], "false"},
		{"the publisher defaults to release-publisher.yml", all["on.workflow_call.inputs.publisher-workflow.default"], "release-publisher.yml"},
		{"the publisher learns the workflow the caller names", step(releaseSteps[2], "env.PUBLISHER_WORKFLOW"), "${{ inputs.publisher-workflow }}"},
	}
	for _, name := range releaseSteps {
		cases = append(cases,
			struct{ name, got, want string }{name + " runs only where this commit built the image", step(name, "if"), "steps.existing.outputs.built == 'true'"},
			struct{ name, got, want string }{name + " reads the tag the probe named", step(name, "env.TAG"), "${{ steps.existing.outputs.tag }}"},
			struct{ name, got, want string }{name + " calls GitHub with the job's token, never a checkout's", step(name, "env.GITHUB_TOKEN"), "${{ github.token }}"})
	}
	checkFields(t, "publish-block.yml", "", cases)

	for _, job := range []string{"conformance", "base-image", "opentofu-conformance", "scripts", "platform-verdict", "attest", "go", "security"} {
		if got := all["jobs."+job+".permissions.contents"]; got != "read" {
			t.Errorf("publish-block.yml jobs.%s.permissions.contents = %q, want read, since only publish pushes a tag", job, got)
		}
	}
}

// A Go block's release version names the digest the template pushed once every gate passed, and only once its signature verifies as the template's at the release the caller names.
func TestPublishBlockWorkflow_AGoBlocksReleaseTagsTheImageTheTemplatePushedAndSigned(t *testing.T) {
	const name = "Tag the template's image with the release version"
	all := templateFields(t, "publish-block.yml")
	step := func(key string) string { return fieldOf(all, stepOf(all, "publish", "name", name)+key) }
	checkFields(t, "publish-block.yml", "", []struct{ name, got, want string }{
		{"the step runs for a Go block's unpublished version alone", step("if"), "steps.existing.outputs.published == 'false' && !inputs.opentofu-only"},
		{"the step reads the digests the template pushed, the probe's version tag, this workflow's own reference, from which the template's identity follows, and what each registry's login takes",
			step("env.DIGESTS") + " " + step("env.TAG") + " " + step("env.WORKFLOW_REF") + " " + step("env.AWS_REGION") + " " + step("env.REGISTRY_TOKEN") + " " + step("env.LOGIN"),
			"${{ needs.go.outputs.digests }} ${{ steps.existing.outputs.tag }} ${{ github.server_url }}/${{ job.workflow_ref }} ${{ inputs.aws-region }} ${{ inputs.ghcr-repository != '' && github.token || '' }} ${{ inputs.ghcr-repository != '' && 'github-packages' || 'ecr' }}"},
	})
	const (
		digest  = "sha256:abababababababababababababababababababababababababababababababab"
		release = "https://github.com/mitstack-eu/block-kit/.github/workflows/"
	)
	digests := `{"mitstack-postgres-db":"r/mitstack-postgres-db@` + digest + `","billing-db":"ghcr.io/shop/billing-db@` + digest + `"}`
	for _, c := range []struct{ name, repository, login, workflowRef, exit, naming, wantCall, wantEnv string }{
		{"the template's image takes the version once its signature verifies as the template's", "mitstack-postgres-db", "ecr", release + "publish-block.yml@refs/tags/v0.99.0", "0", "",
			digests + "|mitstack-postgres-db|v1.2.0|" + release + "ci-go.yml@refs/tags/v0.99.0|ecr|", "IMAGE_DIGEST=" + digest + "\n"},
		{"a ghcr.io package's image is the one the template pushed under the package's own name", "shop/billing-db", "github-packages", release + "publish-block.yml@refs/tags/v0.99.0", "0", "",
			digests + "|billing-db|v1.2.0|" + release + "ci-go.yml@refs/tags/v0.99.0|github-packages|", "IMAGE_DIGEST=" + digest + "\n"},
		{"a signature that does not verify fails the step and names no digest", "mitstack-postgres-db", "ecr", release + "publish-block.yml@refs/tags/v0.99.0", "1", "does not verify",
			digests + "|mitstack-postgres-db|v1.2.0|" + release + "ci-go.yml@refs/tags/v0.99.0|ecr|", ""},
		{"a reference naming no publish-block.yml fails before any call, naming it", "mitstack-postgres-db", "ecr", release + "renamed.yml@refs/tags/v0.99.0", "0", "renamed.yml", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			temp := t.TempDir()
			calls, env := filepath.Join(temp, "calls"), filepath.Join(temp, "github-env")
			writeFile(t, env, "")
			writeFile(t, filepath.Join(temp, "block-kit-template", "scripts", "tag-image.sh"), "printf '%s|' \"$@\" >> \""+calls+"\"\n[ \"$STUB_EXIT\" = 0 ] || { echo 'FAIL: the signature does not verify'; exit 1; }\n")

			out, exit := runNamed(t, "publish", name, t.TempDir(), "", "RUNNER_TEMP="+temp, "REPOSITORY="+c.repository, "LOGIN="+c.login, "DIGESTS="+digests, "TAG=v1.2.0",
				"WORKFLOW_REF="+c.workflowRef, "GITHUB_ENV="+env, "STUB_EXIT="+c.exit)

			wantVerdict(t, name, out, exit, c.naming)
			if got := readLog(t, calls); got != c.wantCall {
				t.Errorf("tag-image.sh called with %q; want %q", got, c.wantCall)
			}
			if got := readFile(t, env); got != c.wantEnv {
				t.Errorf("$GITHUB_ENV = %q; want %q", got, c.wantEnv)
			}
		})
	}
}

// githubAPI stands in for the GitHub REST API the release steps call, holding each tag's commit and logging every call.
type githubAPI struct {
	url   string
	tags  map[string]string
	calls []string
}

const (
	jobToken     = "ghs_job"
	annotatedTag = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
)

// fakeGitHub serves the tags in tags, a tag object at annotatedTag naming the commit tags holds under "annotated", and refuses every call with refuse when it is set.
func fakeGitHub(t *testing.T, tags map[string]string, refuse int) *githubAPI {
	t.Helper()
	g := &githubAPI{tags: map[string]string{}}
	maps.Copy(g.tags, tags)
	const repo = "/repos/acme/billing-db/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		g.calls = append(g.calls, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		path, inRepo := strings.CutPrefix(r.URL.Path, repo)
		tag, isRef := strings.CutPrefix(path, "git/ref/tags/")
		switch {
		case r.Header.Get("Authorization") != "Bearer "+jobToken || !inRepo:
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		case refuse != 0:
			http.Error(w, `{"message":"Server Error"}`, refuse)
		case r.Method == http.MethodGet && isRef && tag == "annotated":
			_, _ = io.WriteString(w, `{"object":{"type":"tag","sha":"`+annotatedTag+`"}}`)
		case r.Method == http.MethodGet && isRef && g.tags[tag] != "":
			_, _ = io.WriteString(w, `{"object":{"type":"commit","sha":"`+g.tags[tag]+`"}}`)
		case r.Method == http.MethodGet && isRef:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case r.Method == http.MethodGet && path == "git/tags/"+annotatedTag:
			_, _ = io.WriteString(w, `{"object":{"type":"commit","sha":"`+g.tags["annotated"]+`"}}`)
		case r.Method == http.MethodPost && path == "git/refs":
			var ref struct{ Ref, Sha string }
			if err := json.Unmarshal(body, &ref); err != nil {
				http.Error(w, `{"message":"Problems parsing JSON"}`, http.StatusBadRequest)
				return
			}
			g.tags[strings.TrimPrefix(ref.Ref, "refs/tags/")] = ref.Sha
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && path == "actions/workflows/release-publisher.yml/dispatches":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, `{"message":"the stand-in does not answer this call"}`, http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

const (
	builtCommit = "c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeec0ff"
	laterCommit = "decafdecafdecafdecafdecafdecafdecafdecaf"
)

// Each release step runs the kit's own script from RUNNER_TEMP, so the cases copy it there and answer GitHub through the stand-in.
func TestPublishBlockWorkflow_TheReleaseStepsCutOneTagThatNeverMoves(t *testing.T) {
	const tag = "v1.2.0"
	read := "GET /repos/acme/billing-db/git/ref/tags/" + tag
	cut := "POST /repos/acme/billing-db/git/refs " + `{"ref":"refs/tags/` + tag + `","sha":"` + builtCommit + `"}`
	start := "POST /repos/acme/billing-db/actions/workflows/release-publisher.yml/dispatches " + `{"ref":"` + tag + `","inputs":{"tag":"` + tag + `"}}`
	cases := []struct {
		name, step string
		tags       map[string]string
		publisher  bool
		refuse     int
		wantFail   string
		wantCalls  []string
		wantTagAt  string
	}{
		{"the refusal passes a version with no tag yet", releaseSteps[0], nil, false, 0, "", []string{read}, ""},
		{"the refusal passes a version already tagged at this commit", releaseSteps[0], map[string]string{tag: builtCommit}, false, 0, "", []string{read}, builtCommit},
		{"the refusal fails a version tagged at another commit, naming the tag and both commits", releaseSteps[0], map[string]string{tag: laterCommit}, false, 0,
			tag + " already names commit " + laterCommit + ", and this run built commit " + builtCommit, []string{read}, laterCommit},
		{"the refusal fails when GitHub cannot say whether the tag exists, naming its answer", releaseSteps[0], nil, false, http.StatusBadGateway,
			"GitHub answered HTTP 502", []string{read}, ""},
		{"the tag step cuts the tag at this commit", releaseSteps[1], nil, false, 0, "", []string{read, cut}, builtCommit},
		{"the tag step on a rerun finds the tag at this commit and pushes nothing", releaseSteps[1], map[string]string{tag: builtCommit}, false, 0, "", []string{read}, builtCommit},
		{"the tag step never moves a tag another commit holds", releaseSteps[1], map[string]string{tag: laterCommit}, false, 0,
			tag + " already names commit " + laterCommit, []string{read}, laterCommit},
		{"a block holding the publisher starts it at the tag", releaseSteps[2], map[string]string{tag: builtCommit}, true, 0, "", []string{start}, builtCommit},
		{"a publisher GitHub refuses to start fails the step, naming its answer", releaseSteps[2], map[string]string{tag: builtCommit}, true, http.StatusInternalServerError,
			"could not start release-publisher.yml at " + tag + ": GitHub answered HTTP 500", []string{start}, builtCommit},
		{"a block holding no publisher starts nothing and passes", releaseSteps[2], map[string]string{tag: builtCommit}, false, 0, "", nil, builtCommit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, exit, github := runReleaseStep(t, tc.step, tag, tc.tags, tc.publisher, tc.refuse)
			wantVerdict(t, tc.step, out, exit, tc.wantFail)
			if !slices.Equal(github.calls, tc.wantCalls) {
				t.Errorf("GitHub calls = %q, want %q", github.calls, tc.wantCalls)
			}
			if got := github.tags[tag]; got != tc.wantTagAt {
				t.Errorf("%s names commit %q after the step, want %q", tag, got, tc.wantTagAt)
			}
		})
	}
}

// A tag someone cut by hand as an annotated tag names a tag object, so the refusal reads the commit that object names.
func TestPublishBlockWorkflow_TheRefusalReadsTheCommitAnAnnotatedTagNames(t *testing.T) {
	for _, tc := range []struct {
		name, commit string
		wantExit     int
	}{
		{"an annotated tag at this commit passes", builtCommit, 0},
		{"an annotated tag at another commit fails", laterCommit, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, exit, github := runReleaseStep(t, releaseSteps[0], "annotated", map[string]string{"annotated": tc.commit}, false, 0)
			if exit != tc.wantExit || (exit != 0 && !strings.Contains(out, "already names commit "+tc.commit)) {
				t.Errorf("exit %d, output:\n%s\nwant exit %d naming commit %s", exit, out, tc.wantExit, tc.commit)
			}
			want := []string{"GET /repos/acme/billing-db/git/ref/tags/annotated", "GET /repos/acme/billing-db/git/tags/" + annotatedTag}
			if !slices.Equal(github.calls, want) {
				t.Errorf("GitHub calls = %q, want %q", github.calls, want)
			}
		})
	}
}

// runReleaseStep runs the publish step named step for tag against a GitHub holding tags, with the kit's release-tag.sh copied where the job keeps the kit.
func runReleaseStep(t *testing.T, step, tag string, tags map[string]string, publisher bool, refuse int) (string, int, *githubAPI) {
	t.Helper()
	dir, temp := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(temp, "block-kit", "scripts", "release-tag.sh"), readFile(t, "release-tag.sh"))
	if publisher {
		writeFile(t, filepath.Join(dir, ".github", "workflows", "release-publisher.yml"), "name: release-publisher\n")
	}
	github := fakeGitHub(t, tags, refuse)
	out, exit := runNamed(t, "publish", step, dir, "", "RUNNER_TEMP="+temp, "TAG="+tag, "GITHUB_SHA="+builtCommit, "GITHUB_API_URL="+github.url,
		"GITHUB_REPOSITORY=acme/billing-db", "GITHUB_TOKEN="+jobToken, "PUBLISHER_WORKFLOW=release-publisher.yml")
	return out, exit, github
}

// wantVerdict wants a passing step where naming is empty, and otherwise a failing one whose output holds all of naming.
func wantVerdict(t *testing.T, step, out string, exit int, naming ...string) {
	t.Helper()
	wantNaming(t, step, out, min(exit, 1), min(len(strings.Join(naming, "")), 1), naming...)
}

// harborSteps are the steps that touch Harbor: publish's check, login, release copy and logout, the no-registry job's refusal, then publish's copy of the earlier images.
var harborSteps = []string{"Refuse a Harbor registry named by only some of its inputs", "Log in to Harbor for this run alone", "Copy the image to Harbor under the digest the release holds", "End the run's Harbor login", "Refuse a Harbor registry named beside no registry the release goes to", "Copy each earlier image to Harbor under a tag naming its digest"}

// Only a caller naming a Harbor input runs any of these steps, and no other step or job, test-run included, touches Harbor, so a failed login or copy stops every later step but the logout.
func TestPublishBlockWorkflow_OnlyACallerNamingHarborLogsInToItAndOnlyInThePublishJob(t *testing.T) {
	const named, kitScript, loginInputs = "inputs.harbor-registry != ''", `bash "$RUNNER_TEMP/block-kit-template/scripts/` + loginScript + `" `, " openbao-jwt ${{ inputs.harbor-login-address }} ${{ inputs.harbor-registry }}"
	all := templateFields(t, "publish-block.yml")
	step := func(i int, key string) string { return all[stepOf(all, "publish", "name", harborSteps[i])+key] }
	login := func(i int) string {
		return strings.Join([]string{step(i, "run"), step(i, "env.REGISTRY_LOGIN_METHOD"), step(i, "env.REGISTRY_LOGIN_ADDRESS"), step(i, "env.REGISTRY_LOGIN_REGISTRY")}, " ")
	}
	granted := func(job string) string {
		return fieldOf(all, "jobs."+job+".permissions.contents") + " " + fieldOf(all, "jobs."+job+".permissions.id-token") + " " + fieldOf(all, "jobs."+job+".permissions.actions")
	}
	at := func(name string) int { return stepAt(all, "publish", "name", name) }
	earlierInOrder := slices.IsSorted([]int{at(ghcrLogin), at(harborSteps[1]), at(harborSteps[5]), at("Tag the template's image with the release version"), at("Push the image")})
	cases := []struct{ name, got, want string }{
		{"publish is granted what it was before Harbor", granted("publish"), "write write write"},
		{"test-run is granted the read of its checkout alone", granted("test-run"), "read <absent> <absent>"},
		{"a call naming any Harbor input has all of them checked", step(0, "if"), named + " || inputs.harbor-repository != '' || inputs.harbor-login-address != '' || inputs.harbor-earlier-images != ''"},
		{"the earlier images are copied whenever a caller names them, also where its version is already released, and the copy ends when a registry stalls", step(5, "if") + " | " + step(5, "timeout-minutes"), "inputs.harbor-earlier-images != '' | 10"},
		{"the earlier images are copied after both logins and before the version is tagged, so a failed copy releases nothing", strconv.FormatBool(earlierInOrder), "true"},
		{"the earlier images go to the repository the caller names", step(5, "env.HARBOR_REGISTRY") + step(5, "env.HARBOR_REPOSITORY") + step(5, "env.EARLIER_IMAGES"), "${{ inputs.harbor-registry }}${{ inputs.harbor-repository }}${{ inputs.harbor-earlier-images }}"},
		{"the check reads the earlier images", step(0, "env.EARLIER_IMAGES"), "${{ inputs.harbor-earlier-images }}"},
		{"a call naming any Harbor input and no registry the release goes to is refused", all[stepOf(all, "no-registry", "name", harborSteps[4])+"if"], step(0, "if")},
		{"the login and the copy run for a caller naming Harbor, and the copy ends when the registry stalls", step(1, "if") + " | " + step(2, "if") + " | " + step(2, "timeout-minutes"), named + " | " + named + " | 10"},
		{"the check reads each input under its own name", step(0, "env.HARBOR_REGISTRY") + step(0, "env.HARBOR_REPOSITORY") + step(0, "env.HARBOR_LOGIN_ADDRESS"), "${{ inputs.harbor-registry }}${{ inputs.harbor-repository }}${{ inputs.harbor-login-address }}"},
		{"the copy goes to the repository the caller names, at the version's tag", step(2, "env.HARBOR_REGISTRY") + step(2, "env.HARBOR_REPOSITORY") + step(2, "env.TAG"), "${{ inputs.harbor-registry }}${{ inputs.harbor-repository }}${{ steps.existing.outputs.tag }}"},
		{"the login runs the kit's own script from the checkout at this workflow's commit", login(1), kitScript + "login" + loginInputs},
		{"the logout runs after a failed or cancelled step too, wherever the login ran", step(1, "id") + " | " + step(3, "if"), "harbor-login | always() && " + named + " && steps.harbor-login.outcome != 'skipped'"},
		{"the logout ends the login this run opened", login(3), kitScript + "logout" + loginInputs},
	}
	for _, input := range []string{"harbor-registry", "harbor-repository", "harbor-login-address", "harbor-earlier-images"} {
		path := "on.workflow_call.inputs." + input
		cases = append(cases, struct{ name, got, want string }{input + " is optional and empty unless a caller sets it", fieldOf(all, path+".required") + " " + fieldOf(all, path+".default"), "false ''"})
	}
	checkFields(t, "publish-block.yml", "", cases)

	touches, outlivesAFailure := regexp.MustCompile(`(?i)harbor|registry-login`), regexp.MustCompile(`(always|failure|cancelled)\(\)`)
	for _, job := range jobsOf(all) {
		for _, fields := range jobSteps(all, job) {
			for key, v := range fields {
				if i := slices.Index(harborSteps, fields["name"]); fields["name"] != ghcrLogin && touches.MatchString(v) && (i < 0 || job != "publish" && (i != 4 || job != "no-registry")) {
					t.Errorf("jobs.%s step %q %s = %q touches Harbor outside the Harbor steps", job, fields["name"], key, v)
				}
			}
			if job == "publish" && fields["name"] != harborSteps[3] && (outlivesAFailure.MatchString(fields["if"]) || fields["continue-on-error"] != "") {
				t.Errorf("publish step %q runs after a failed step or hides its own failure", fields["name"])
			}
		}
	}
}

func TestPublishBlockWorkflow_AHarborRegistryBesideNoRegistryTheReleaseGoesToFailsTheRun(t *testing.T) {
	out, exit := runNamed(t, "no-registry", harborSteps[4], t.TempDir(), "")

	wantVerdict(t, harborSteps[4], out, exit, "::error::", "ghcr-repository and ecr-repository are both empty")
}

func TestPublishBlockWorkflow_AHarborRegistryIsRefusedUnlessAllItsInputsNameIt(t *testing.T) {
	const registry, repository, address = "registry.example.test", "shop/billing-db", "https://openbao.example.test"
	const notByDigest = "' in harbor-earlier-images is not <registry>/<name>@sha256:<digest>"
	earlier := "ghcr.example.test/shop/old/billing-db@sha256:" + strings.Repeat("a", 64)
	for _, c := range []struct{ name, registry, repository, address, earlier, naming string }{
		{"all three inputs pass", registry, repository, address, "", ""},
		{"a nested repository passes", registry, "shop/blocks/billing_db", address, "", ""},
		{"a missing registry", "", repository, address, "", "harbor-registry is empty"},
		{"a missing repository", registry, "", address, "", "harbor-repository is empty"},
		{"a missing login address", registry, repository, "", "", "harbor-login-address is empty"},
		{"a repository naming no project", registry, "billing-db", address, "", "harbor-repository 'billing-db' is not <project>/<name>"},
		{"a repository holding a tag", registry, repository + ":v1", address, "", "harbor-repository 'shop/billing-db:v1' is not <project>/<name>"},
		{"earlier images named by digest pass, one a line or beside each other", registry, repository, address, earlier + "\nregistry.example.test:5000/billing-db@sha256:" + strings.Repeat("b", 64) + " " + earlier + "\n", ""},
		{"earlier images beside no Harbor registry", "", "", "", earlier, "harbor-registry is empty"},
		{"an earlier image named by a tag, after one named by digest", registry, repository, address, earlier + "\nghcr.example.test/shop/billing-db:v1", "'ghcr.example.test/shop/billing-db:v1" + notByDigest},
		{"an earlier image with a cut digest", registry, repository, address, strings.TrimSuffix(earlier, "a"), notByDigest},
		{"an earlier image naming no registry", registry, repository, address, "shop/billing-db@sha256:" + strings.Repeat("a", 64), notByDigest},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, exit := runNamed(t, "publish", harborSteps[0], t.TempDir(), "", "HARBOR_REGISTRY="+c.registry, "HARBOR_REPOSITORY="+c.repository, "HARBOR_LOGIN_ADDRESS="+c.address, "EARLIER_IMAGES="+c.earlier)

			wantVerdict(t, harborSteps[0], out, exit, c.naming)
		})
	}
}

// The copy passes only where Harbor holds the digest the release's registry holds, and a Harbor tag naming another digest is never moved.
func TestPublishBlockWorkflow_TheCopyPassesOnlyWhereHarborHoldsTheDigestTheReleaseHolds(t *testing.T) {
	const from, to = "ecr.example.test/billing-db", "registry.example.test/shop/billing-db:v1.2.0"
	ours, other := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	for _, c := range []struct {
		name, digest, held, unread, copyExit, after string
		copies                                      bool
		naming                                      []string
	}{
		{name: "a version Harbor does not hold is copied by its digest", digest: ours, unread: "MANIFEST_UNKNOWN", after: ours, copies: true},
		{name: "a repository Harbor does not hold yet is copied to", digest: ours, unread: "NOT_FOUND: repository shop/billing-db not found", after: ours, copies: true},
		{name: "a rerun finds the digest in Harbor and copies nothing", digest: ours, held: ours},
		{name: "a version Harbor holds at another digest is never moved", digest: ours, held: other, naming: []string{to, other, ours, "refused"}},
		{name: "a read Harbor does not answer copies nothing", digest: ours, unread: "dial tcp 192.0.2.1:4040: timeout", naming: []string{to, "cannot be read", "timeout"}},
		{name: "a copy that fails fails the run", digest: ours, unread: "MANIFEST_UNKNOWN", copyExit: "1", copies: true, naming: []string{to, "copying"}},
		{name: "another digest in Harbor after the copy fails the run naming both", digest: ours, unread: "MANIFEST_UNKNOWN", after: other, copies: true, naming: []string{to, other, ours}},
		{name: "no digest in Harbor after the copy fails the run", digest: ours, unread: "MANIFEST_UNKNOWN", copies: true, naming: []string{to, "cannot be read"}},
		{name: "an image named by no digest is refused before any call", naming: []string{"names no digest"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"crane"})
			g.stub("crane", `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
if [ "$1" = copy ]; then touch "$STUB_LOG/copied"; exit "${COPY_EXIT:-0}"; fi
if [ -f "$STUB_LOG/copied" ]; then HELD=$AFTER; fi
if [ -n "$HELD" ]; then echo "$HELD"; else echo "$UNREAD" >&2; exit 1; fi
`)

			out, exit := runNamed(t, "publish", harborSteps[2], t.TempDir(), "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "REGISTRY=ecr.example.test", "REPOSITORY=billing-db", "IMAGE_DIGEST="+c.digest,
				"HARBOR_REGISTRY=registry.example.test", "HARBOR_REPOSITORY=shop/billing-db", "TAG=v1.2.0", "HELD="+c.held, "UNREAD="+c.unread, "COPY_EXIT="+c.copyExit, "AFTER="+c.after)...)

			wantVerdict(t, "copy-image.sh", out, exit, c.naming...)
			if copied := strings.Contains(g.calls(), "copy "+from+"@"+ours+" "+to+"\n"); copied != c.copies || strings.Count(g.calls(), "copy ") > 1 {
				t.Errorf("crane copied the digest to the version tag = %v; want %v, once at most\n%s", copied, c.copies, g.calls())
			}
		})
	}
}

// A failed image leaves the run red and the others copied, and only one the run cannot read asks for access to its package.
func TestPublishBlockWorkflow_EachEarlierImageIsHeldInHarborUnderATagNamingItsDigest(t *testing.T) {
	const pkg, to = "ghcr.example.test/shop/old/billing-db", "registry.example.test/shop/billing-db:sha256-"
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	copyOf := func(hex string) string { return "copy " + pkg + "@sha256:" + hex + " " + to + hex + "\n" }
	for _, c := range []struct {
		name, held, unreadable, copyExit, copies string
		naming                                   []string
	}{
		{name: "images Harbor lacks are each copied", copies: copyOf(a) + copyOf(b)},
		{name: "an image Harbor holds is skipped and the next one copied", held: to + a, copies: copyOf(b)},
		{name: "an image the run cannot read names its package and the access it needs, and the next one is copied", unreadable: pkg + "@sha256:" + a, copies: copyOf(a) + copyOf(b), naming: []string{"MANIFEST_UNKNOWN", "acme/billing-db needs Read on the package " + pkg + "\n"}},
		{name: "a copy Harbor refuses fails the run and asks for no access", copyExit: "1", copies: copyOf(a) + copyOf(b), naming: []string{"copying " + pkg + "@sha256:" + a, "copying " + pkg + "@sha256:" + b}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"crane"})
			writeFile(t, filepath.Join(g.log, "held"), c.held+"\n")
			g.stub("crane", `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
if [ "$2" = "$UNREADABLE" ]; then echo "MANIFEST_UNKNOWN: manifest unknown" >&2; exit 1; fi
if [ "$1" = copy ]; then [ -z "$COPY_EXIT" ] || exit "$COPY_EXIT"; echo "$3" >> "$STUB_LOG/held"; exit 0; fi
case "$2" in
  *@sha256:*) echo "${2##*@}" ;;
  *) grep -qxF "$2" "$STUB_LOG/held" || { echo "MANIFEST_UNKNOWN" >&2; exit 1; }; echo "sha256:${2##*:sha256-}" ;;
esac
`)

			out, exit := runNamed(t, "publish", harborSteps[5], t.TempDir(), "", append(g.env, "RUNNER_TEMP="+kitAtTemplate(t), "GITHUB_REPOSITORY=acme/billing-db", "HARBOR_REGISTRY=registry.example.test", "HARBOR_REPOSITORY=shop/billing-db",
				"EARLIER_IMAGES="+pkg+"@sha256:"+a+"\n"+pkg+"@sha256:"+b+"\n", "UNREADABLE="+c.unreadable, "COPY_EXIT="+c.copyExit)...)

			wantVerdict(t, harborSteps[5], out, exit, c.naming...)
			if got := strings.Join(regexp.MustCompile(`(?m)^copy .*\n`).FindAllString(g.calls(), -1), ""); got != c.copies {
				t.Errorf("crane copied\n%swant\n%s", got, c.copies)
			}
			if asks := strings.Contains(out, "needs Read"); asks != (c.unreadable != "") {
				t.Errorf("the run asks for access to a package = %v; want %v\n%s", asks, c.unreadable != "", out)
			}
		})
	}
}

// Only the Go template's call and publish may write packages, and only the OpenTofu job, which builds the block's image after logging in to ghcr.io with its own token, may read them.
func TestPublishBlockWorkflow_OnlyTheJobsThatBuildOrReleaseTheImageAreGrantedPackages(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	builders := map[string]string{"opentofu-conformance": "Build the block image"}

	for _, job := range jobsOf(all) {
		if job == "go" {
			continue
		}
		if job == "publish" {
			if got := all["jobs.publish.permissions.packages"]; got != "write" {
				t.Errorf("publish-block.yml jobs.publish.permissions.packages = %q, want write", got)
			}
			continue
		}
		firstBuild, builds := builders[job]
		if !builds {
			if got, ok := all["jobs."+job+".permissions.packages"]; ok {
				t.Errorf("publish-block.yml jobs.%s.permissions.packages = %q, want it absent", job, got)
			}
			continue
		}
		login := stepAt(all, job, "run", `printf '%s' "$GHCR_TOKEN" | docker login ghcr.io --username "$GHCR_USER" --password-stdin`)
		step := func(key string) string { return all["jobs."+job+".steps."+strconv.Itoa(login)+"."+key] }
		checkFields(t, "publish-block.yml", job+": ", []struct{ name, got, want string }{
			{"the job may read packages", all["jobs."+job+".permissions.packages"], "read"},
			{"the login takes the job's own token and actor", step("env.GHCR_TOKEN") + " " + step("env.GHCR_USER"), "${{ github.token }} ${{ github.actor }}"},
			{"the login comes before the job's first build", strconv.FormatBool(login >= 0 && login < stepAt(all, job, "name", firstBuild)), "true"},
		})
	}
}

// Every job that reads a secret or is granted a write runs on credential-runs-on or else the CREDENTIAL_RUNS_ON variable, never on runs-on, and needs the credential-runner gate; every other job but the gate stays on runs-on.
func TestPublishBlockWorkflow_RunsTheJobsHoldingACredentialOnTheCredentialRunnerTheGateAccepted(t *testing.T) {
	const gate = "credential-runner"
	all := templateFields(t, "publish-block.yml")
	holders := []string{"attest", "base-image", "delivery", "go", "platform-verdict", "publish"}
	says := map[bool]string{false: "reads no secret and is granted no write, so it runs on runs-on for every caller", true: "reads a secret or is granted a write, so it runs on credential-runs-on or else the CREDENTIAL_RUNS_ON variable, never on runs-on"}
	runsOn := map[bool]string{false: "${{ fromJSON(inputs.runs-on) }}", true: "${{ fromJSON(inputs.credential-runs-on || vars.CREDENTIAL_RUNS_ON) }}"}
	calledOn := map[bool]string{false: "${{ inputs.runs-on }} <absent>", true: "${{ inputs.runs-on }} ${{ inputs.credential-runs-on || vars.CREDENTIAL_RUNS_ON }}"}
	needsGate := regexp.MustCompile(`(^|[\[ ,])` + gate + `([\], ]|$)`)
	gateStep := stepOf(all, gate, "name", "Refuse a credential runner the organisation has not accepted")
	input := "on.workflow_call.inputs.credential-runs-on."
	cases := []struct{ name, got, want string }{
		{"credential-runs-on is optional and has no default, so a caller passing runs-on alone calls the workflow as before", fieldOf(all, input+"required") + " " + fieldOf(all, input+"default"), "false <absent>"},
		{"the gate runs on every event but a test run, granted only the read its checkout needs", fieldOf(all, "jobs."+gate+".if") + " " + keysUnder(all, "jobs."+gate+".permissions.") + " " + fieldOf(all, "jobs."+gate+".permissions.contents"),
			"${{ " + offTestRuns + " }} contents read"},
		{"a caller whose organisation set CREDENTIAL_RUNS_ON gets the gate on that runner, whether or not it passes a credential input, one with no variable gets it on ubuntu-latest, and a variable that is not JSON fails at fromJSON", fieldOf(all, "jobs."+gate+".runs-on"),
			`${{ fromJSON(vars.CREDENTIAL_RUNS_ON || '["ubuntu-latest"]') }}`},
		{"the gate never runs on a runner a call names, so a call naming one unaccepted runner in both inputs is not judged on it", strconv.FormatBool(strings.Contains(fieldOf(all, "jobs."+gate+".runs-on"), "inputs.")), "false"},
		{"the gate checks out the kit alone, at the commit of this workflow whichever kit-ref the caller names, keeping no credential, and never the caller's code", fieldOf(all, "jobs."+gate+".steps.0.with.repository") + " " + fieldOf(all, "jobs."+gate+".steps.0.with.ref") + " " + fieldOf(all, "jobs."+gate+".steps.0.with.persist-credentials") + " " + fieldOf(all, "jobs."+gate+".steps.3"),
			"mitstack-eu/block-kit ${{ job.workflow_sha }} false <absent>"},
		{"the gate runs the kit's script on the caller's input and variable, read through the environment", fieldOf(all, gateStep+"run") + " " + fieldOf(all, gateStep+"env.REQUESTED") + " " + fieldOf(all, gateStep+"env.ACCEPTED"),
			"bash block-kit/scripts/credential-runner.sh ${{ inputs.credential-runs-on }} ${{ vars.CREDENTIAL_RUNS_ON }}"},
	}

	for _, path := range slices.Sorted(maps.Keys(all)) {
		job, isJob := strings.CutPrefix(path, "jobs.")
		if !isJob || strings.Contains(job, ".") || job == gate {
			continue
		}
		holds, named := false, slices.Contains(holders, job)
		for key, v := range all {
			holds = holds || strings.HasPrefix(key, path+".") && strings.Contains(v, "${{ secrets.") || strings.HasPrefix(key, path+".permissions.") && v == "write"
		}
		got, want := strconv.FormatBool(holds)+" "+fieldOf(all, path+".runs-on"), strconv.FormatBool(named)+" "+runsOn[named]
		if _, called := all[path+".uses"]; called {
			got, want = strconv.FormatBool(holds)+" "+fieldOf(all, path+".with.runs-on")+" "+fieldOf(all, path+".with.credential-runs-on"), strconv.FormatBool(named)+" "+calledOn[named]
		}
		cases = append(cases, struct{ name, got, want string }{job + " " + says[named], got, want})
		if named {
			cases = append(cases, struct{ name, got, want string }{job + " needs the gate, so an unaccepted runner starts it nowhere", strconv.FormatBool(needsGate.MatchString(fieldOf(all, path+".needs"))), "true"})
		}
	}

	checkFields(t, "publish-block.yml", "", cases)
}

// GitHub refuses to start a called workflow whose jobs ask for more than its caller grants, and counts the Go template's push and sign jobs, which ask for packages: write, even where an ECR login skips them, so every caller the docs show grants packages: write; the platform records a release only from publish-block.yml at a release tag, so each shown call pins one.
func TestBlockChecksDoc_EveryCallerExampleGrantsPackagesWrite(t *testing.T) {
	callers := 0

	for _, fence := range strings.Split(readFile(t, "../docs/block-checks.md"), "```yaml")[1:] {
		example, _, _ := strings.Cut(fence, "```")
		all := workflowFields(example)
		if strings.HasPrefix(all["jobs.block.uses"], "mitstack-eu/block-kit/.github/workflows/publish-block.yml@") {
			callers++
			if got := all["jobs.block.permissions.packages"]; got != "write" {
				t.Errorf("the caller example using %s grants packages %q, want write", all["jobs.block.uses"], got)
			}
			if got := fieldOf(all, "jobs.block.with.go-version"); got != "<absent>" {
				t.Errorf("the caller example using %s passes go-version %q, an input the workflow no longer takes", all["jobs.block.uses"], got)
			}
			if _, ref, _ := strings.Cut(all["jobs.block.uses"], "@"); !regexp.MustCompile(`^(v[0-9]+\.[0-9]+\.[0-9]+|<tag>)$`).MatchString(ref) {
				t.Errorf("the caller example pins publish-block.yml at %q, which the platform refuses to record a release from; pin a release tag", ref)
			}
		}
	}

	if callers == 0 {
		t.Fatal("docs/block-checks.md shows no caller of publish-block.yml, so the check read nothing")
	}
}

// A rerun whose base image job fails could otherwise build on the images an earlier attempt handed over.
func TestPublishBlockWorkflow_TheOpenTofuJobStopsWhereTheBaseImageJobDidNotSucceed(t *testing.T) {
	all := templateFields(t, "publish-block.yml")
	const job, name = "opentofu-conformance", "Stop where the base image job did not succeed"
	stop := stepOf(all, job, "name", name)
	cases := []struct{ name, got, want string }{
		{"the stop runs for every result but success", all[stop+"if"], "needs.base-image.result != 'success'"},
		{"the stop learns how the base image job ended", all[stop+"env.RESULT"], "${{ needs.base-image.result }}"},
	}
	checkFields(t, "publish-block.yml", "", cases)

	out, exit := runNamed(t, job, name, t.TempDir(), "", "RESULT=failure")

	wantVerdict(t, name, out, exit, "::error::the base image job ended failure")
}

func TestPublishBlockWorkflow_TheOpenTofuJobBuildsOnTheBaseImagesItWasHanded(t *testing.T) {
	const load, build, handed = "docker load --input TEMP/base-images/images.tar", " --iidfile TEMP/block.iid -t block:c0ffee .", "id=sha256:feed\n"
	list := []string{operatorImage + " base-image:0\n"}
	for _, tc := range []struct {
		name       string
		references []string
		fail       string
		wantExit   bool
		wantOut    string
		wantDocker string
		wantOutput string
	}{
		{"the build reads each handed-over image as the context for its reference", list, "", true, "", load + "\ndocker buildx build --build-context " + operatorImage + "=docker-image://base-image:0" + build, handed},
		{"an empty list loads nothing and builds with no context", []string{}, "", true, "", "docker buildx build" + build, handed},
		{"a directory holding no list fails before any build, since the base image job handed nothing over", nil, "", false, "holds no references file", "", ""},
		{"images that cannot be loaded fail the step before any build", list, "load", false, "", load, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, log := stubbedDocker(t)
			temp, output := t.TempDir(), filepath.Join(t.TempDir(), "github-output")
			writeFile(t, filepath.Join(temp, "block-kit", "scripts", "base-images.sh"), readFile(t, "base-images.sh"))
			if tc.references != nil {
				writeFile(t, filepath.Join(temp, "base-images", "references"), strings.Join(tc.references, ""))
			}
			writeFile(t, output, "")

			out, exit := runNamed(t, "opentofu-conformance", "Build the block image", t.TempDir(), "", append(env, "STUB_FAIL="+tc.fail, "RUNNER_TEMP="+temp, "GITHUB_SHA=c0ffee", "GITHUB_OUTPUT="+output)...)

			if (exit == 0) != tc.wantExit || !strings.Contains(out, tc.wantOut) {
				t.Fatalf("exit %d, output:\n%s\nwant success %v and output naming %q", exit, out, tc.wantExit, tc.wantOut)
			}
			if got := strings.ReplaceAll(dockerCalls(t, log), temp, "TEMP"); got != tc.wantDocker {
				t.Errorf("docker calls =\n%s\nwant\n%s", got, tc.wantDocker)
			}
			if got, _ := os.ReadFile(output); string(got) != tc.wantOutput {
				t.Errorf("$GITHUB_OUTPUT = %q, want %q", got, tc.wantOutput)
			}
		})
	}
}
