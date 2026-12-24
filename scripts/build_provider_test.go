package scripts_test

// The provider build refuses a source, an input or a result nobody vouched for, packs the same bytes in every run, and publishes them from a job that holds none of the caller's code.

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const (
	providerCommit = "1f0c5b7e9a3d4c2b8e6f1a0d9c8b7a6f5e4d3c2b"
	otherCommit    = "2f0c5b7e9a3d4c2b8e6f1a0d9c8b7a6f5e4d3c2b"
	providerGit    = "#!/usr/bin/env bash\necho \"git $*\" >> \"$CALLS\"\n[ \"$1\" != clone ] || { mkdir -p \"${!#}\"; exit 0; }\necho \"$TAG_COMMIT\"\n"
	providerGo     = "#!/usr/bin/env bash\necho \"$GOOS/$GOARCH/$GOAMD64 cgo=$CGO_ENABLED toolchain=$GOTOOLCHAIN flags=$GOFLAGS$GOEXPERIMENT env=$GOENV fips=$GOFIPS140 work=$GOWORK go $*\" >> \"$CALLS\"\n[ \"$1\" != get ] || echo \"$GO_GET_SAYS\" >&2\n[ \"$1\" = build ] || exit 0\nwhile [ \"$1\" != -o ]; do shift; done\nprintf compiled > \"$2\"\nchmod 755 \"$2\"\n"
)

// lockHash is OpenTofu's h1 hash of a package holding one file.
func lockHash(name, content string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%x  %s\n", sha256.Sum256([]byte(content)), name))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}

// buildProvider runs the build with a git and a go that log each call, over a lock file holding the hash of locked and, in a comment, the hash of what go compiles.
func buildProvider(t *testing.T, locked string, env ...string) (out string, exit int, calls, archive string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir+"/bin/git", providerGit)
	writeFile(t, dir+"/bin/go", providerGo)
	writeFile(t, dir+"/calls", "")
	comment := `"` + lockHash("terraform-provider-cloud", "compiled") + `",`
	writeFile(t, dir+"/lock.hcl", "  hashes = [\n    # "+comment+"\n    \"h1:other\",// "+comment+"\n    \"h1:other\",# "+comment+"\n    \""+lockHash("terraform-provider-cloud", locked)+"\",\n  ]\n")
	out, exit = runBash(t, append([]string{"PATH=" + dir + "/bin:" + os.Getenv("PATH"), "CALLS=" + dir + "/calls", "TAG_COMMIT=" + providerCommit,
		"GOOS=darwin", "GOARCH=arm64", "GOAMD64=v3", "GOFLAGS=-mod=mod", "GOEXPERIMENT=loopvar", "PROVIDER_REPOSITORY=Example/terraform-provider-Cloud", "PROVIDER_VERSION=1.2.3", "PROVIDER_COMMIT=" + providerCommit, "GO_VERSION=1.27.5", "LOCK_FILE=" + dir + "/lock.hcl",
		"MODULES=golang.org/x/net@v0.64.0 golang.org/x/text@v0.31.0", "VERSION_VARIABLE=example.com/cloud/version.Version"}, env...), "build-provider.sh", dir+"/work")
	return out, exit, readFile(t, dir+"/calls"), dir + "/work/provider.tar"
}

func TestBuildProvider_PacksTheProviderTheLockFileHoldsAtItsPluginCachePathWithNoTimeOrOwner(t *testing.T) {
	out, exit, calls, archive := buildProvider(t, "compiled")

	wantNaming(t, "build-provider.sh", out, exit, 0, lockHash("terraform-provider-cloud", "compiled"))
	wantNaming(t, "the build's git and go calls", calls, 0, 0,
		"--branch v1.2.3 https://github.com/Example/terraform-provider-Cloud.git",
		"linux/amd64/v1 cgo=0 toolchain=local flags= env=off fips=off work=off go get golang.org/x/net@v0.64.0 golang.org/x/text@v0.31.0\n",
		"linux/amd64/v1 cgo=0 toolchain=local flags= env=off fips=off work=off go build -p 3 -mod=readonly -trimpath -buildvcs=false -ldflags=-s -w -X 'example.com/cloud/version.Version=1.2.3' ")
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	files := ""
	for r := tar.NewReader(f); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.ModTime.Unix() != 0 || h.Uid != 0 || h.Gid != 0 || h.Uname+h.Gname != "" {
			t.Errorf("%s carries time %v and owner %d:%d %s:%s; want none, since either changes the image's digest", h.Name, h.ModTime, h.Uid, h.Gid, h.Uname, h.Gname)
		}
		if h.Typeflag == tar.TypeReg {
			body, _ := io.ReadAll(r)
			files += fmt.Sprintf("%s %o %s\n", h.Name, h.Mode, body)
		}
	}
	if want := "registry.opentofu.org/example/cloud/1.2.3/linux_amd64/terraform-provider-cloud 755 compiled\n"; files != want {
		t.Errorf("the archive holds %q; want %q", files, want)
	}
}

func TestBuildProvider_RefusesWhatNobodyVouchedForAndPacksNothing(t *testing.T) {
	blockComment := t.TempDir() + "/lock.hcl"
	writeFile(t, blockComment, "/* old\n*/ /* older\n\""+lockHash("terraform-provider-cloud", "compiled")+"\",\n*/\n")
	for _, c := range []struct {
		name, locked, env string
		exit              int
		naming, never     string
	}{
		{"a result the lock file does not hold, naming its hash", "another build", "MODULES=", 1, lockHash("terraform-provider-cloud", "compiled"), "go get"},
		{"the same with no version variable to set", "another build", "VERSION_VARIABLE=", 1, lockHash("terraform-provider-cloud", "compiled"), "-X"},
		{"a missing lock file", "compiled", "LOCK_FILE=/nowhere/lock.hcl", 1, "/nowhere/lock.hcl", "git "},
		{"a lock file with a block comment, which could hold a hash nobody accepts", "compiled", "LOCK_FILE=" + blockComment, 1, "block comment", "git "},
		{"a tag at another commit, before anything compiles", "compiled", "TAG_COMMIT=" + otherCommit, 1, otherCommit, "go "},
		{"a repository that is no provider's", "compiled", "PROVIDER_REPOSITORY=example/cloud", 2, "PROVIDER_REPOSITORY", "git "},
		{"a version that is no release", "compiled", "PROVIDER_VERSION=main", 2, "PROVIDER_VERSION", "git "},
		{"a shortened commit", "compiled", "PROVIDER_COMMIT=" + providerCommit[:12], 2, "PROVIDER_COMMIT", "git "},
		{"a module the release already requires at a newer version", "compiled", "GO_GET_SAYS=go: downgraded golang.org/x/net v0.70.0 => v0.64.0", 1, "::error::MODULES lowers", "go build"},
		{"an empty Go release, for which the runner's own Go would compile", "compiled", "GO_VERSION=", 2, "GO_VERSION", "git "},
		{"modules ending in a line break, in a message that stays on one line", "compiled", "MODULES=golang.org/x/net@v0.64.0\n", 2, "v0.64.0%0A'; want", "git "},
		{"a module that is a flag", "compiled", "MODULES=-modfile=x@v1.0.0", 2, "MODULES", "git "},
		{"a version variable holding a second linker flag", "compiled", "VERSION_VARIABLE=a.B' -extld 'x", 2, "VERSION_VARIABLE", "git "},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, exit, calls, archive := buildProvider(t, c.locked, c.env)

			wantNaming(t, "build-provider.sh", out, exit, c.exit, c.naming)
			if _, err := os.Stat(archive); err == nil || strings.Contains(calls, c.never) {
				t.Errorf("a refused build left an archive (stat: %v) or ran %q:\n%s", err, c.never, calls)
			}
		})
	}
}

func TestBuildProviderWorkflow_CompilesWithReadAccessAndPublishesFromAJobHoldingNoCode(t *testing.T) {
	all := templateFields(t, "build-provider.yml")
	build, kit := stepWhere(all, "build", runs("block-kit/scripts/build-provider.sh")), stepWhere(all, "build", func(s map[string]string) bool { return s["with.repository"] != "" })
	var beside []string
	for _, step := range jobSteps(all, "publish") {
		if step["uses"] != "" {
			beside = append(beside, strings.Split(step["uses"], "@")[0])
		}
	}
	checkFields(t, "build-provider.yml", "", []struct{ name, got, want string }{
		{"the build job reads only", fieldOf(all, "jobs.build.permissions.contents") + " " + fieldOf(all, "jobs.build.permissions.packages"), "read <absent>"},
		{"the publish job writes packages and reads no code", fieldOf(all, "jobs.publish.permissions.packages") + " " + fieldOf(all, "jobs.publish.permissions.contents"), "write <absent>"},
		{"the publish job runs no action but the download", strings.Join(beside, " "), "actions/download-artifact"},
		{"the publish job waits for the build", fieldOf(all, "jobs.publish.needs"), "build"},
		{"Dependabot's pull request, whose token may not write packages, publishes nothing", fieldOf(all, "jobs.publish.if"), "github.event.pull_request.user.login != 'dependabot[bot]'"},
		{"the publish step takes the checksum of the archive the build checked", stepWhere(all, "publish", runs("docker push"))["env.CHECKSUM"], "${{ needs.build.outputs.checksum }}"},
		{"a fork's pull request builds nothing", fieldOf(all, "jobs.build.if"), "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository"},
		{"the script comes from the commit the caller names", kit["with.repository"] + " " + kit["with.ref"], "mitstack-eu/block-kit ${{ job.workflow_sha }}"},
		{"the caller names the machine that compiles", fieldOf(all, "on.workflow_call.inputs.runs-on.required") + " " + fieldOf(all, "jobs.build.runs-on"), "true ${{ fromJSON(inputs.runs-on) }}"},
		{"the publish job runs where the caller keeps credentials", fieldOf(all, "jobs.publish.runs-on"), "${{ fromJSON(inputs.credential-runs-on) }}"},
		{"the script takes the source from the inputs", build["env.PROVIDER_REPOSITORY"] + build["env.PROVIDER_VERSION"] + build["env.PROVIDER_COMMIT"], "${{ inputs.repository }}${{ inputs.version }}${{ inputs.commit }}"},
		{"the script takes the rest from the inputs", build["env.GO_VERSION"] + build["env.MODULES"] + build["env.VERSION_VARIABLE"] + build["env.LOCK_FILE"], "${{ inputs.go-version }}${{ inputs.modules }}${{ inputs.version-variable }}${{ inputs.lock-file }}"},
		{"the build names its artifact by the archive's checksum, so two builds in one run share none", stepWhere(all, "build", uses("actions/upload-artifact"))["with.name"] + " " + fieldOf(all, "jobs.build.outputs.checksum"), "provider-${{ steps.build.outputs.checksum }} ${{ steps.build.outputs.checksum }}"},
		{"the publish job takes the archive its own build made", stepWhere(all, "publish", uses("actions/download-artifact"))["with.name"], "provider-${{ needs.build.outputs.checksum }}"},
	})
}

// publishProvider runs the publish step over an archive, with a docker that logs each call.
func publishProvider(t *testing.T, checksum string) (got kittest.ScriptResult, dir string) {
	t.Helper()
	step, err := kittest.ReadWorkflowScript([]byte(readFile(t, "../.github/workflows/build-provider.yml")), "publish", "Publish the provider as an image and print its reference")
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, "provider/provider.tar"), "archive")
	writeFile(t, dir+"/calls", "")
	return kittest.RunWorkflowScript(t, step, kittest.ScriptRun{
		Fakes: map[string]string{"docker": `echo "$*" >> "$RUNNER_TEMP/calls"; case "$1" in buildx) cat >> "$RUNNER_TEMP/calls" ;; image) printf '%s\n' ghcr.io/example/another@sha256:1 ghcr.io/example/app-cloud-provider@sha256:2 ;; esac`},
		Tools: []string{"sha256sum", "tee", "cat", "grep"},
		Env:   map[string]string{"RUNNER_TEMP": dir, "GITHUB_REPOSITORY": "Example/App", "GITHUB_STEP_SUMMARY": dir + "/summary", "PROVIDER_REPOSITORY": "example/terraform-provider-cloud", "PROVIDER_VERSION": "1.2.3", "CHECKSUM": checksum},
	}), dir
}

func TestBuildProviderWorkflow_PublishesNoArchiveButTheOneTheBuildChecked(t *testing.T) {
	got, dir := publishProvider(t, digestOf("another archive")[len("sha256:"):])

	if calls := readFile(t, dir+"/calls"); got.ExitCode == 0 || calls != "" {
		t.Errorf("publishing another archive than the build checked exits %d and runs docker:\n%s\nwant a failure before any docker call", got.ExitCode, calls)
	}
}

func TestBuildProviderWorkflow_TagsTheImageByItsArchiveAndPrintsTheReferenceTheRegistryHolds(t *testing.T) {
	checksum := digestOf("archive")[len("sha256:"):]
	image := "ghcr.io/example/app-cloud-provider:1.2.3-" + checksum[:12]

	got, dir := publishProvider(t, checksum)

	wantNaming(t, "the publish step", got.Stdout+got.Stderr, got.ExitCode, 0, "Copy the provider from ghcr.io/example/app-cloud-provider@sha256:2\n")
	wantNaming(t, "the run's summary", readFile(t, dir+"/summary"), 0, 0, "Copy the provider from ghcr.io/example/app-cloud-provider@sha256:2\n")
	wantNaming(t, "the publish step's docker calls", readFile(t, dir+"/calls"), 0, 0, "--platform linux/amd64 --provenance=false --build-arg SOURCE_DATE_EPOCH=0 --tag "+image+" ", "FROM scratch\nADD provider.tar /\n", "push "+image+"\n")
}
