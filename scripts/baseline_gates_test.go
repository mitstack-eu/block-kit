package scripts_test

// The image gates, the settings scan and scan-image.sh judge a finding a third-party artifact carried at the base commit as recorded, and still stop on a new finding ID and on the repository's own code.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gobinary is a Trivy report of one Go binary at target built from root, holding each fixable vulnerability id.
func gobinary(target, root string, ids ...string) string {
	var v []string
	for _, id := range ids {
		v = append(v, `{"VulnerabilityID":"`+id+`","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"}`)
	}
	return `{"Results":[{"Target":"` + target + `","Class":"lang-pkgs","Type":"gobinary","Packages":[{"Name":"` + root + `","Relationship":"root"}],"Vulnerabilities":[` + strings.Join(v, ",") + `]}]}`
}

// stubTrivyByTarget answers a scan whose last argument matches base with trivy-base.report and any other with trivy.report.
const stubTrivyByTarget = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
out="" prev="" last=""
for a; do
  case "$prev" in --output) out=$a ;; esac
  prev=$a last=$a
done
report="$STUB_LOG/trivy.report"
if [ "$1" = convert ]; then report="$STUB_LOG/trivy.sbom"
elif [[ "$last" == $STUB_BASE ]]; then report="$STUB_LOG/trivy-base.report"
fi
cp "$report" "$out"
`

func TestImageGates_JudgesEachThirdPartyFindingAgainstTheSameImageBuiltFromTheBaseCommit(t *testing.T) {
	t.Parallel()
	kubectl := func(ids ...string) string { return gobinary("usr/local/bin/kubectl", "k8s.io/kubernetes", ids...) }
	own := gobinary("usr/local/bin/app", "example.com/app", "CVE-2026-20")
	sibling := gobinary("usr/local/bin/tool", "github.com/acme/tool", "CVE-2026-21")
	snakeoil := `{"Results":[{"Target":"/etc/ssl/private/ssl-cert-snakeoil.key","Class":"secret","Secrets":[{"RuleID":"private-key","Severity":"HIGH"}]}]}`
	const spec, goMod = `{"name":"app","dockerfile":"Dockerfile","context":"."}`, "module example.com/app\n\ngo 1.26\n"
	cases := []struct {
		name, base, head            string
		noRange, notAsked, buildArg bool
		modPath, mod                string
		exit                        int
		naming                      []string
		notNaming                   string
	}{
		{name: "a raised binary carrying a new finding ID fails naming that ID alone", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10", "CVE-2026-11"),
			exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-11", "FAIL: app failed the image gates"}, notNaming: "FAIL: trivy-image trivy:CVE-2026-10"},
		{name: "the same raise with no new finding ID passes", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"), naming: []string{"1 carried", "the binaries of the 1 Go module(s)", "ok: app passed every image gate"}},
		{name: "a binary built from the repository's own module fails on a finding its base carried", base: own, head: own, exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-20"}},
		{name: "a secret the image built from the base commit held in the same file still fails", base: snakeoil, head: snakeoil, exit: 1, naming: []string{"FAIL: trivy-image trivy:private-key"}},
		{name: "a binary of another module of the repository's owner fails on a finding its base carried", base: sibling, head: sibling, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-21", "the binaries of a Go module whose path names the owner acme stay strict"}},
		{name: "with no base commit every finding is judged as new, saying so", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"), noRange: true, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-10", "no base commit is named for this run, so every finding is judged as new"}},
		{name: "a caller that did not ask for the base commit's judgement has every finding judged as new", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"), notAsked: true, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-10"}},
		{name: "an image built with the caller's build arguments has every finding judged as new, since the base would build with the head's",
			base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"), buildArg: true, exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-10", "build-args"}},
		{name: "a binary of a module declared under a path git quotes stays strict", base: own, head: own, modPath: "dir/ä/go.mod", exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-20"}},
		{name: "a go.mod declaring no module has every finding judged as new", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"), mod: "go 1.26\n", exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-10", "judged as new"}},
		{name: "a binary of a module declared as a raw string stays strict", base: own, head: own, mod: "module `example.com/app`\n\ngo 1.26\n", exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-20"}},
		{name: "a binary of a module declared in a block stays strict", base: own, head: own, mod: "module (\n\texample.com/app\n)\n\ngo 1.26\n", exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-20"}},
		{name: "a binary of a module declared in a go.mod with Windows line endings stays strict", base: own, head: own, mod: "module example.com/app\r\n\r\ngo 1.26\r\n", exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-20"}},
		{name: "a repository declaring no Go module has every finding judged as new, saying so", base: kubectl("CVE-2026-10"), head: kubectl("CVE-2026-10"),
			modPath: "README.md", mod: "# app\n", exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-10", "the repository declares no Go module, so every finding is judged as new"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			modPath, mod, image := "go.mod", goMod, spec
			if c.modPath != "" {
				modPath = c.modPath
			}
			if c.mod != "" {
				mod = c.mod
			}
			if c.buildArg {
				image = `{"name":"app","dockerfile":"Dockerfile","context":".","build-args":{"V":"1"}}`
			}
			repo, shas := gitRepo(t, writes(modPath, mod), writes("Dockerfile", "FROM scratch\n"), writes("Dockerfile", "FROM scratch\nLABEL raised=true\n"))
			g := newGateRun(t, repo, []string{"trivy"}, "docker")
			g.stub("trivy", stubTrivyByTarget)
			g.answer("trivy", c.head, "0")
			writeFile(t, filepath.Join(g.log, "trivy-base.report"), c.base)
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			env := []string{"STUB_BASE=*:base", "GITHUB_REPOSITORY_OWNER=Acme"}
			if !c.noRange {
				env = append(env, "SCAN_RANGE="+shas[1]+".."+shas[2])
			}
			if !c.notAsked {
				env = append(env, "JUDGE_AGAINST_BASE=true")
			}

			text, exit := g.run(env, "image-gates.sh", repo, image, t.TempDir())

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			if c.notNaming != "" && strings.Contains(text, c.notNaming) {
				t.Errorf("image-gates.sh stopped on a finding the base carried, %q:\n%s", c.notNaming, text)
			}
			if scansBase := strings.Contains(g.calls(), "block-kit-ci/app:base"); scansBase == (c.noRange || c.notAsked || c.buildArg) {
				t.Errorf("trivy calls:\n%s\nwant the image built from the base commit scanned exactly when the caller asks and a base commit is named", g.calls())
			}
		})
	}
}

// layerDocker is recordDocker answering docker image inspect of an image the gate built from $STUB_LOG/image.json, and
// of any other image from $STUB_LOG/inspect.json, which with $STUB_LOG/absent the store holds only once pulled, as a
// runner's store holds no base image BuildKit pulled.
const layerDocker = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
prev=""
case "$1" in
  build)
    for a; do
      if [ "$prev" = --metadata-file ]; then cp "$STUB_LOG/metadata.json" "$a"; fi
      prev=$a
    done ;;
  pull) touch "$STUB_LOG/pulled" ;;
  image)
    [ "$2" = inspect ] || exit 0
    case "${@: -1}" in
      block-kit-ci/*) cat "$STUB_LOG/image.json" ;;
      *) if [ -e "$STUB_LOG/absent" ] && [ ! -e "$STUB_LOG/pulled" ]; then echo "Error: No such image: ${@: -1}" >&2; exit 1; fi
         cat "$STUB_LOG/inspect.json" ;;
    esac ;;
  save) for a; do [ "$prev" != -o ] || echo image > "$a"; prev=$a; done ;;
esac
exit 0
`

func TestImageGates_CarriesAFindingInTheLayersOfTheBaseImageTheBuildPulledWhateverItsLanguage(t *testing.T) {
	t.Parallel()
	digest := "sha256:" + strings.Repeat("c", 64)
	npm := func(layer string) string {
		return `{"Results":[{"Target":"Node.js","Class":"lang-pkgs","Type":"node-pkg","Vulnerabilities":[` +
			`{"VulnerabilityID":"CVE-2026-70","PkgName":"cross-spawn","InstalledVersion":"7.0.3","FixedVersion":"7.0.5","Severity":"HIGH","Layer":{"DiffID":"` + layer + `"}}]}]}`
	}
	metadata := func(name string, tagOnly bool) string {
		pin := "digest=" + digest + "&"
		if tagOnly {
			pin = ""
		}
		return `{"buildx.build.provenance":{"materials":[{"uri":"pkg:docker/` + name + `@22?` + pin + `platform=linux%2Famd64","digest":{"sha256":"` + strings.Repeat("c", 64) + `"}}]}}`
	}
	cases := []struct {
		name, layer, from, layers string
		tagOnly, absent           bool
		exit                      int
		naming                    []string
	}{
		{name: "a package in the base image's layers carrying its base's finding ID passes", layer: "sha256:a1", from: "node", layers: `["sha256:a1"]`,
			naming: []string{"1 carried", "1 layer(s) of node:22@" + digest}},
		{name: "a base image the runner's store lacks is pulled by its digest for the image's platform, and its layers carry", layer: "sha256:a1", from: "node", layers: `["sha256:a1"]`,
			absent: true, naming: []string{"1 carried", "1 layer(s) of node:22@" + digest}},
		{name: "the same package in a layer the Dockerfile adds stops", layer: "sha256:b2", from: "node", layers: `["sha256:a1"]`, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-70"}},
		{name: "a base image of the repository's own owner is no other project's, so its layers stay strict", layer: "sha256:a1", from: "ghcr.io/example/base", layers: `["sha256:a1"]`, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-70", "ghcr.io/example/base:22@" + digest + " is the repository owner's own"}},
		{name: "a base image whose layers the image does not start with stays strict", layer: "sha256:a1", from: "node", layers: `["sha256:z9"]`, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-70", "no base image the build pulled starts this image"}},
		{name: "a base image named by its tag alone stays strict, since the base commit's build would pull whatever the tag names then", layer: "sha256:a1", from: "node", layers: `["sha256:a1"]`,
			tagOnly: true, exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-70", "node:22 is not pinned by its digest"}},
		{name: "a base image of the repository's owner served under another registry's path stays strict", layer: "sha256:a1", from: "harbor.example.net/proxy/ghcr.io/example/base",
			layers: `["sha256:a1"]`, exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-70", "harbor.example.net/proxy/ghcr.io/example/base:22@" + digest + " is the repository owner's own"}},
		{name: "a base image whose layers cannot be read stays strict, saying which", layer: "sha256:a1", from: "node", layers: `null`, exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-70", "the layers of node:22@" + digest + " cannot be read"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			from := "FROM " + c.from + ":22@" + digest + "\n"
			if c.tagOnly {
				from = "FROM " + c.from + ":22\n"
			}
			repo, shas := gitRepo(t, writes("go.mod", "module example.com/app\n\ngo 1.26\n"), writes("Dockerfile", from), writes("Dockerfile", from+"LABEL raised=true\n"))
			g := newGateRun(t, repo, []string{"trivy"})
			writeFile(t, filepath.Join(g.bin, "docker"), layerDocker)
			g.stub("trivy", stubTrivyByTarget)
			g.answer("trivy", npm(c.layer), "0")
			writeFile(t, filepath.Join(g.log, "image.json"), `[{"Os":"linux","Architecture":"arm64","RootFS":{"Layers":["sha256:a1","sha256:b2"]}}]`)
			writeFile(t, filepath.Join(g.log, "trivy-base.report"), npm(c.layer))
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			writeFile(t, filepath.Join(g.log, "metadata.json"), metadata(c.from, c.tagOnly))
			writeFile(t, filepath.Join(g.log, "inspect.json"), `[{"RepoDigests":["`+c.from+`@`+digest+`"],"RootFS":{"Layers":`+c.layers+`}}]`)
			if c.absent {
				writeFile(t, filepath.Join(g.log, "absent"), "")
			}
			env := []string{"STUB_BASE=*:base", "SCAN_RANGE=" + shas[1] + ".." + shas[2], "JUDGE_AGAINST_BASE=true", "GITHUB_REPOSITORY_OWNER=Example"}

			text, exit := g.run(env, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, t.TempDir())

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			if pull := "pull --platform linux/arm64 " + c.from + "@" + digest; c.absent && !strings.Contains(g.calls(), pull) {
				t.Errorf("docker calls:\n%s\nwant %q, the base image fetched for the platform the image was built for", g.calls(), pull)
			}
		})
	}
}

// downloadDocker is layerDocker answering docker create with the side of the image, base or head, and docker cp with
// a tar of the file $STUB_LOG/files/<side>/<path>.
const downloadDocker = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
prev=""
case "$1" in
  build)
    for a; do
      if [ "$prev" = --metadata-file ]; then cp "$STUB_LOG/metadata.json" "$a"; fi
      prev=$a
    done ;;
  create)
    if [ -e "$STUB_LOG/create.fails" ]; then echo "no space left on device" >&2; exit 1; fi
    case "${@: -2:1}" in *:base) echo base ;; *) echo head ;; esac ;;
  cp) tar -C "$STUB_LOG/files/${2%%:*}" -cf - "${2#*:/}" ;;
  image) [ "$2" != inspect ] || echo '[{"RootFS":{"Layers":["sha256:a1"]}}]' ;;
  save) for a; do [ "$prev" != -o ] || echo image > "$a"; prev=$a; done ;;
esac
exit 0
`

// hashingSha256sum is a sha256sum that hashes for real while still passing every --check of the stubbed pinned tools.
func hashingSha256sum(t *testing.T) string {
	t.Helper()
	hasher, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Fatalf("no sha256sum to hash with: %v", err)
	}
	return "#!/usr/bin/env bash\ncase \" $* \" in *\" --check \"*) cat >/dev/null; exit 0 ;; esac\nexec " + hasher + " \"$@\"\n"
}

func TestImageGates_CarriesAFindingInAFileTheBuildDownloadedAtAPinnedChecksumAtBothCommits(t *testing.T) {
	t.Parallel()
	rustAt := func(extraTargets int, ids ...string) string {
		var v []string
		for _, id := range ids {
			v = append(v, `{"VulnerabilityID":"`+id+`","PkgName":"openssl","InstalledVersion":"0.10.60","FixedVersion":"0.10.72","Severity":"HIGH"}`)
		}
		results := []string{`{"Target":"usr/local/bin/tool","Class":"lang-pkgs","Type":"rust-binary","Vulnerabilities":[` + strings.Join(v, ",") + `]}`}
		for i := range extraTargets {
			results = append(results, fmt.Sprintf(`{"Target":"app/lib-%03d.jar","Class":"lang-pkgs","Type":"jar"}`, i))
		}
		return `{"Results":[` + strings.Join(results, ",") + `]}`
	}
	rust := func(ids ...string) string { return rustAt(0, ids...) }
	const v1, v2 = "tool v1\n", "tool v2\n"
	const upstream = "https://downloads.upstream.test/tool-"
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	add := func(content, url string) string {
		return "FROM scratch\nADD --checksum=sha256:" + sum(content) + " " + url + " /usr/local/bin/tool\n"
	}
	provenance := func(url string) string {
		return `{"buildx.build.provenance":{"materials":[{"uri":"` + url + `1","digest":{"sha256":"` + sum(v1) + `"}},` +
			`{"uri":"` + url + `2","digest":{"sha256":"` + sum(v2) + `"}}]}}`
	}
	cases := []struct {
		name, baseFile, headFile, headExtra, base, head string
		url, metadata, owner                            string
		createFails                                     bool
		exit                                            int
		naming                                          []string
		notNaming                                       string
	}{
		{name: "a file downloaded at a pinned checksum at both commits carrying its base's finding ID passes", baseFile: v1, headFile: v2,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"),
			naming: []string{"1 carried", "usr/local/bin/tool is a download pinned by its checksum at both commits"}},
		{name: "the same download raised to a version with a new finding ID fails naming that ID alone", baseFile: v1, headFile: v2,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80", "CVE-2026-81"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-81"}, notNaming: "FAIL: trivy-image trivy:CVE-2026-80"},
		{name: "a downloaded file changed after its download stays strict", baseFile: v1, headFile: "tool v2 patched\n",
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-80"}},
		{name: "a file the base commit's build did not download stays strict", baseFile: "tool v1 built here\n", headFile: v2,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1, naming: []string{"FAIL: trivy-image trivy:CVE-2026-80"}},
		{name: "a Dockerfile fetching a URL with ADD and no checksum keeps every download strict, saying so", baseFile: v1, headFile: v2,
			headExtra: "ADD \\\n  https://example.com/notes /usr/share/notes\n", base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "pins no checksum"}},
		{name: "an ADD fetching a URL through a variable with no checksum keeps every download strict, saying so", baseFile: v1, headFile: v2,
			headExtra: "ARG NOTES=https://downloads.upstream.test/notes\nADD ${NOTES} /usr/share/notes\n", base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "pins no checksum"}},
		{name: "a download from a URL naming the repository's owner is the owner's own, so it stays strict", baseFile: v1, headFile: v2,
			url: "https://github.com/Example/app/releases/download/tool-", base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "https://github.com/Example/app/releases/download/tool-2 names the repository owner"}},
		{name: "with no repository owner set no download counts as another project's, saying so", baseFile: v1, headFile: v2, owner: "-",
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "GITHUB_REPOSITORY_OWNER is not set, so no download counts as another project's"}},
		{name: "a build that recorded no provenance keeps every download strict, saying so", baseFile: v1, headFile: v2, metadata: `{}`,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "the build recorded no provenance, so no download counts as another project's"}},
		{name: "an image no container can be made from keeps every download strict, saying why", baseFile: v1, headFile: v2, createFails: true,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "no space left on device"}},
		{name: "a file that cannot be copied out of the head image stays strict, saying so", baseFile: v1,
			base: rust("CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "1 file(s) could not be copied out of"}},
		{name: "a file past the number checked for a download stays strict, saying how many were left", baseFile: v1, headFile: v2,
			base: rustAt(200, "CVE-2026-80"), head: rust("CVE-2026-80"), exit: 1,
			naming: []string{"FAIL: trivy-image trivy:CVE-2026-80", "1 of the 201 files"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			url := upstream
			if c.url != "" {
				url = c.url
			}
			repo, shas := gitRepo(t, writes("go.mod", "module example.com/app\n\ngo 1.26\n"), writes("Dockerfile", add(v1, url+"1")),
				writes("Dockerfile", add(v2, url+"2")+c.headExtra))
			g := newGateRun(t, repo, []string{"trivy"})
			writeFile(t, filepath.Join(g.bin, "docker"), downloadDocker)
			writeFile(t, filepath.Join(g.bin, "sha256sum"), hashingSha256sum(t))
			g.stub("trivy", stubTrivyByTarget)
			g.answer("trivy", c.head, "0")
			writeFile(t, filepath.Join(g.log, "trivy-base.report"), c.base)
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			metadata := provenance(url)
			if c.metadata != "" {
				metadata = c.metadata
			}
			writeFile(t, filepath.Join(g.log, "metadata.json"), metadata)
			writeFile(t, filepath.Join(g.log, "files", "base", "usr", "local", "bin", "tool"), c.baseFile)
			if c.headFile != "" {
				writeFile(t, filepath.Join(g.log, "files", "head", "usr", "local", "bin", "tool"), c.headFile)
			}
			if c.createFails {
				writeFile(t, filepath.Join(g.log, "create.fails"), "")
			}
			owner := "GITHUB_REPOSITORY_OWNER=Example"
			if c.owner == "-" {
				owner = "GITHUB_REPOSITORY_OWNER="
			}
			env := []string{"STUB_BASE=*:base", "SCAN_RANGE=" + shas[1] + ".." + shas[2], "JUDGE_AGAINST_BASE=true", owner}

			text, exit := g.run(env, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, t.TempDir())

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			if c.notNaming != "" && strings.Contains(text, c.notNaming) {
				t.Errorf("image-gates.sh stopped on a finding the base carried, %q:\n%s", c.notNaming, text)
			}
		})
	}
}

func TestScanSource_TrivyConfigJudgesOnlyAThirdPartyFileAgainstTheBaseCommit(t *testing.T) {
	t.Parallel()
	config := func(file string) string {
		return `{"Results":[{"Target":"` + file + `","Class":"config","Misconfigurations":[{"ID":"KSV-0041","Status":"FAIL","Severity":"HIGH"}]}]}`
	}
	cases := []struct {
		name, file, thirdParty string
		exit                   int
		naming                 []string
	}{
		{name: "a vendored chart carrying its base's finding passes", file: "charts/app.yaml", thirdParty: "printf 'charts/app.yaml\\n'"},
		{name: "a file the repository writes stops on its base's finding", file: "deploy/pod.yaml", thirdParty: "printf 'charts/app.yaml\\n'", exit: 1},
		{name: "with no third-party command every file stops on its base's finding", file: "charts/app.yaml", exit: 1},
		{name: "a listing pipeline whose earlier stage fails lists nothing, saying so", file: "charts/app.yaml", thirdParty: "false | printf 'charts/app.yaml\\n'", exit: 1,
			naming: []string{"the command naming the third-party settings files failed in the base commit"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			repo, shas := gitRepo(t, writes(c.file, "kind: Pod\n"), writes(c.file, "kind: Pod\nmetadata: {}\n"))
			g := newGateRun(t, repo, []string{"trivy"})
			g.stub("trivy", stubTrivyByTarget)
			g.answer("trivy", config(c.file), "0")
			writeFile(t, filepath.Join(g.log, "trivy-base.report"), config(c.file))
			env := []string{"SCAN_RANGE=" + shas[0] + ".." + shas[1], "STUB_BASE=" + "!(" + repo + ")", "THIRD_PARTY_FILES=" + c.thirdParty}
			check := g.watchJudge()

			text, exit := g.run(env, "scan-source.sh", "trivy-config", repo, t.TempDir())

			wantNaming(t, "scan-source.sh trivy-config", text, exit, c.exit, c.naming...)
			check(1)
			if c.exit == 1 && !strings.Contains(text, "KSV-0041 on "+c.file) {
				t.Errorf("scan-source.sh does not name the stopping finding:\n%s", text)
			}
		})
	}
}

// stubTrivyByImage answers a scan of the image under test with STUB_REPORT and any other image with STUB_BASE_REPORT.
const stubTrivyByImage = `#!/usr/bin/env bash
if [ "$1" = convert ]; then exit 0; fi
printf '%s\n' "${@: -1}" >> "$STUB_LOG/trivy-images"
while [ $# -gt 1 ]; do [ "$1" = --output ] && out=$2; shift; done
if [ "$1" = block:test ]; then cp "$STUB_REPORT" "$out"; else cp "$STUB_BASE_REPORT" "$out"; fi
exit 3
`

func TestScanImage_RefusesOnlyAFindingIDNoBaseImageCarried(t *testing.T) {
	t.Parallel()
	carried := finding{"vuln", "usr/bin/app", "CVE-2026-1", "stdlib", "v1.26.0", "1.26.1"}
	added := finding{"vuln", "usr/bin/app", "CVE-2026-2", "stdlib", "v1.26.0", "1.26.1"}
	const snakeoil = "/etc/ssl/private/ssl-cert-snakeoil.key"
	stock := finding{"secret", snakeoil, "private-key", "", "", ""}
	cases := []struct {
		name  string
		head  []finding
		bases []string
		exit  int
		want  string
		scans string
	}{
		{"a raised image carrying a new finding ID is refused on it", []finding{carried, added}, []string{"block:old"}, 1, "refused CVE-2026-2 in usr/bin/app", "block:test\nblock:old"},
		{"the same raise with no new finding ID passes", []finding{carried}, []string{"block:old"}, 0, "1 finding(s) block:old carried", "block:test\nblock:old"},
		{"an unchanged image with findings passes, scanned once", []finding{carried, added}, []string{"block:test"}, 0, "2 finding(s) block:test carried", "block:test"},
		{"with no base image every finding is refused", []finding{carried}, nil, 1, "refused CVE-2026-1 in usr/bin/app", "block:test"},
		{"the finding ID a base held in another binary is refused", []finding{{"vuln", "usr/bin/other", "CVE-2026-1", "stdlib", "v1.26.0", "1.26.1"}}, []string{"block:old"},
			1, "refused CVE-2026-1 in usr/bin/other", "block:test\nblock:old"},
		{"the finding ID a base held in another package of the same binary is refused", []finding{{"vuln", "usr/bin/app", "CVE-2026-1", "golang.org/x/net", "v0.1.0", "0.1.1"}},
			[]string{"block:old"}, 1, "refused CVE-2026-1 in usr/bin/app", "block:test\nblock:old"},
		{"an unchanged image holding a secret passes", []finding{stock}, []string{"block:test"}, 0, "carried secret private-key in " + snakeoil, "block:test"},
		{"a raise holding the secret its base held in the same file passes", []finding{stock}, []string{"block:old"}, 0, "carried secret private-key in " + snakeoil, "block:test\nblock:old"},
		{"the secret rule a base held in another file is refused", []finding{{"secret", "/root/.ssh/id_rsa", "private-key", "", "", ""}}, []string{"block:old"}, 1, "refused secret private-key in /root/.ssh/id_rsa", "block:test\nblock:old"},
		{"another secret rule in a file a base held one in is refused", []finding{{"secret", snakeoil, "aws-access-key-id", "", "", ""}}, []string{"block:old"}, 1, "refused secret aws-access-key-id in " + snakeoil, "block:test\nblock:old"},
		{"with no base image a secret is refused", []finding{stock}, nil, 1, "refused secret private-key in " + snakeoil, "block:test"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cache, bin, log := t.TempDir(), t.TempDir(), t.TempDir()
			writeFile(t, filepath.Join(cache, "block-kit", "trivy-0.76.0", "trivy"), stubTrivyByImage)
			writeFile(t, filepath.Join(bin, "docker"), stubDocker)
			writeFile(t, filepath.Join(bin, "sha256sum"), "#!/usr/bin/env bash\ncat >/dev/null\n")
			writeFile(t, filepath.Join(bin, "uname"), "#!/usr/bin/env bash\necho Linux x86_64\n")
			env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "XDG_CACHE_HOME=" + cache, "STUB_LOG=" + log,
				"STUB_REPORT=" + trivyReport(t, c.head...), "STUB_BASE_REPORT=" + trivyReport(t, carried, stock), "STUB_IMAGE=" + t.TempDir()}

			out, exit := runBash(t, env, append([]string{"scan-image.sh", scanned}, c.bases...)...)

			wantOutput(t, out, exit, c.exit, []string{c.want}, "")
			if got := strings.TrimSpace(readLog(t, filepath.Join(log, "trivy-images"))); got != c.scans {
				t.Errorf("Trivy scanned %q; want %q", got, c.scans)
			}
		})
	}
}

func TestScanRange_NamesTheCommitsOnlyAnEventWithAKnownBaseBrings(t *testing.T) {
	t.Parallel()
	const base, head = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	cases := []struct{ name, event, before, ref, want string }{
		{"a pull request names its base and head", "pull_request", "", "refs/pull/1/merge", "SCAN_RANGE=" + base + ".." + head},
		{"a push to the default branch names the commit it moved from", "push", base, "refs/heads/main", "SCAN_RANGE=" + base + ".." + head},
		{"a push to any other branch names none, since its author chose the commit it moved from", "push", base, "refs/heads/feature", ""},
		{"a push creating the branch names none", "push", "0000000000000000000000000000000000000000", "refs/heads/main", ""},
		{"a manual run names none", "workflow_dispatch", base, "refs/heads/main", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			env := filepath.Join(t.TempDir(), "env")
			writeFile(t, env, "")

			out, exit := runBash(t, []string{"EVENT=" + c.event, "PR_BASE=" + base, "PR_HEAD=" + head, "BEFORE=" + c.before, "GITHUB_SHA=" + head,
				"REF=" + c.ref, "DEFAULT_BRANCH=main", "GITHUB_ENV=" + env}, "scan-range.sh")

			if got := strings.TrimSpace(readLog(t, env)); exit != 0 || got != c.want {
				t.Errorf("scan-range.sh = %d, wrote %q; want 0, %q\n%s", exit, got, c.want, out)
			}
		})
	}
}
