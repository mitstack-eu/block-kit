package main

// Each suite judges a fixture block by the lifecycle contract its manifest declares.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const kitHandlerImport = "github.com/mitstack-eu/block-kit/handler"

// scanFailureMarker is the phrase a scan that could not run carries and an absent import does not.
const scanFailureMarker = "could not scan"

func appendTo(name, text string) option {
	return func(_ *testing.T, files map[string]string) { files[name] += text }
}

func githubBlock(file, src string) dirFunc {
	opts := []option{withSource("creds.go", "github-creds.go")}
	if file != "" {
		opts = append(opts, withSource(file, src))
	}
	return fullBlock(opts...)
}

const fixtureKitModule = "github.com/mitstack-eu/fixture-kit"

const fixtureKitPackage = fixtureKitModule + "/clusterrepo"

// importingKit writes the kit module outside the block's tree, so only following the block's imports reaches its source.
func importingKit(kitSource string) option {
	return importingKitFiles(map[string]string{"repository.go": kitSource})
}

// importingKitFiles maps each file name in the kit's clusterrepo package to the fixture source it holds.
func importingKitFiles(sources map[string]string) option {
	return func(t *testing.T, files map[string]string) {
		kit := map[string]string{"go.mod": "module " + fixtureKitModule + "\n\nrequire github.com/mitstack-eu/block-kit v0.4.0\n"}
		for name, src := range sources {
			kit["clusterrepo/"+name] = source(t, src)
		}
		importingKitAt(writeFixture(t, kit))(t, files)
	}
}

func importingKitAt(kitDir string) option {
	return func(t *testing.T, files map[string]string) {
		files["go.mod"] += "\nrequire " + fixtureKitModule + " v0.0.0\n\nreplace " + fixtureKitModule + " => " + kitDir + "\n"
		files["kit.go"] = source(t, "operator-imports-the-kit.go")
	}
}

func importingMissingKit() option {
	return func(t *testing.T, files map[string]string) {
		importingKitAt(filepath.Join(t.TempDir(), "missing"))(t, files)
	}
}

// inAGoWorkspace writes a go.work beside the block that uses every module the test wrote, the kit's included, as a developer's checkout might.
func inAGoWorkspace(t *testing.T, dir string) {
	t.Helper()
	root := filepath.Dir(dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	work := "go " + goVersionOf(t, filepath.Join(dir, "go.mod")) + "\n"
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(root, e.Name(), "go.mod")); err == nil {
			work += "\nuse ./" + e.Name() + "\n"
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte(work), 0o644); err != nil {
		t.Fatal(err)
	}
}

func goVersionOf(t *testing.T, goMod string) string {
	t.Helper()
	for _, line := range strings.Split(readFile(t, goMod), "\n") {
		if v, ok := strings.CutPrefix(line, "go "); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatalf("%s has no go line", goMod)
	return ""
}

func TestTrustPlumbingSuite(t *testing.T) {
	runSuites(t, []string{"trust-plumbing"}, []suiteCase{
		{name: "a kit/v1 block that requires block-kit v0.4.0 passes, naming the kit/v1 rule and the floor", dir: kitV1Block(),
			status: "pass", detail: []string{"kit/v1", "github.com/mitstack-eu/block-kit at or above the floor v0.4.0"}},
		{name: "a block that requires block-kit below the floor fails, naming its version and the floor", dir: kitV1Block(func(t *testing.T, files map[string]string) {
			files["go.mod"] = replaced(t, files["go.mod"], "block-kit v0.4.0", "block-kit v0.3.9")
		}), status: "fail", detail: []string{"v0.3.9", "below the floor v0.4.0"}},
		{name: "a block that also requires operator-kit's root module fails, naming operator-kit", dir: kitV1Block(appendTo("go.mod", "\nrequire github.com/mitstack-eu/operator-kit v1.32.3\n")),
			status: "fail", detail: []string{"github.com/mitstack-eu/operator-kit"}},
		{name: "a block that also requires operator-kit's v2 module fails, naming operator-kit", dir: kitV1Block(appendTo("go.mod", "\nrequire github.com/mitstack-eu/operator-kit/v2 v2.9.0\n")),
			status: "fail", detail: []string{"github.com/mitstack-eu/operator-kit"}},
		{name: "a block that requires operator-kit's v3 module indirectly fails, naming operator-kit", dir: kitV1Block(appendTo("go.mod", "\nrequire (\n\tgithub.com/mitstack-eu/operator-kit/v3 v3.2.1 // indirect\n)\n")),
			status: "fail", detail: []string{"github.com/mitstack-eu/operator-kit"}},
		{name: "a block that requires only operator-kit fails, naming operator-kit", dir: kitV1Block(with("go.mod", "module fixture\n\ngo 1.25\n\nrequire github.com/mitstack-eu/operator-kit/v3 v3.2.1\n")),
			status: "fail", detail: []string{"github.com/mitstack-eu/operator-kit"}},
		{name: "a go.mod that names operator-kit only in a comment passes", dir: kitV1Block(appendTo("go.mod", "\n// The operator moved here from github.com/mitstack-eu/operator-kit/v3.\n")),
			status: "pass", detail: []string{"at or above the floor"}},
		{name: "a block whose manifest declares another contract fails, naming it",
			dir: kitV1Block(with(manifestFile, replaced(t, fullManifest(t), "contract: kit/v1", "contract: kit/v2"))), status: "fail", detail: []string{"kit/v2"}},
		{name: "a block with no manifest fails, naming manifest.yaml", dir: kitV1Block(without(manifestFile)),
			status: "fail", detail: []string{"manifest.yaml"}},
		{name: "a kit/v1 block that redeclares a kit-owned symbol still fails, naming it",
			dir: kitV1Block(withSource("rogue.go", "redeclares-emit-progress.go")), status: "fail", detail: []string{"EmitProgress"}},
		{name: "a kit/v1 block that declares its own fetchJWKS fails, naming it", status: "fail", detail: []string{"fetchJWKS() in rogue.go"},
			dir: kitV1Block(with("rogue.go", "package main\n\nfunc fetchJWKS(jwksURL string) (map[string][]byte, error) { return nil, nil }\n"))},
		{name: "a module that reads no GitHub credential, instance or host is not judged", dir: githubBlock("", ""),
			status: "pass", detail: []string{"manifest.yaml present"}},
		{name: "a module that reads only the GitHub owner, directly or through the kit's helper, and the App id through its helper makes no API call and is not judged",
			dir: githubBlock("owner.go", "github-owner-only.go"), status: "pass", detail: []string{"manifest.yaml present"}},
		{name: "a GitHub read that lives only in a test file is not judged",
			dir: githubBlock("github_test.go", "github-token-in-a-test.go"), status: "pass", detail: []string{"manifest.yaml present"}},
		{name: "a GitHub-consuming module that resolves its base through ghapi.Base passes",
			dir: githubBlock("github.go", "github-through-ghapi-base.go"), status: "pass", detail: []string{"ghapi"}},
		{name: "a GitHub-consuming module that resolves its base through ghapi.BaseFromEnv passes",
			dir: githubBlock("github.go", "github-through-ghapi-base-from-env.go"), status: "pass", detail: []string{"ghapi"}},
		{name: "a GitHub-consuming module that takes its client from ghapi.Connector passes",
			dir: githubBlock("github.go", "github-through-ghapi-connector.go"), status: "pass", detail: []string{"ghapi in github.go"}},
		{name: "a urlguard.go module that returns the allowlist entry passes",
			dir: githubBlock("urlguard.go", "urlguard-allowlist.go"), status: "pass", detail: []string{"urlguard.go"}},
		{name: "a module that reads the GitHub token, and the owner through the kit's helper, with neither urlguard.go nor ghapi.Base fails",
			dir: githubBlock("github.go", "github-token-unguarded.go"), status: "fail", detail: []string{"ghapi.Base", "ghapi.Connector"}},
		{name: "a module that reads the GitHub instance with neither urlguard.go nor ghapi fails",
			dir: githubBlock("github.go", "github-instance-unguarded.go"), status: "fail", detail: []string{"ghapi.Base"}},
		{name: "a module that names the GitHub API host with neither urlguard.go nor ghapi fails",
			dir: githubBlock("github.go", "github-host-unguarded.go"), status: "fail", detail: []string{"ghapi.Base"}},
		{name: "a urlguard.go module that returns a base built from the request host fails",
			dir: githubBlock("urlguard.go", "urlguard-request-host.go"), status: "fail", detail: []string{"request host"}},
		{name: "a urlguard.go module with no allowedGitHubHosts fails",
			dir: githubBlock("urlguard.go", "urlguard-no-allowlist.go"), status: "fail", detail: []string{"allowedGitHubHosts"}},
		{name: "a module that concatenates the raw apiBase into a URL fails even when it adopts ghapi",
			dir: githubBlock("github.go", "github-raw-apibase-concatenated.go"), status: "fail", detail: []string{"apiBase"}},
		{name: "a whole-line comment that describes apiBase concatenation is not a violation",
			dir: githubBlock("github.go", "github-raw-apibase-in-a-comment.go"), status: "pass", detail: []string{"ghapi"}},
		{name: "an operator whose only GitHub read sits in an imported kit package with the right base passes, naming the kit package as the GitHub consumer",
			dir: fullBlock(importingKit("kit-dial-through-ghapi-base.go")), status: "pass",
			detail: []string{fixtureKitPackage + "/repository.go:9", "clusterrepo.Dial", "ghapi"}},
		{name: "the same operator with a kit package that takes the GitHub base from the request fails, naming the file and line of the read",
			dir: fullBlock(importingKit("kit-dial-base-from-the-request.go")), status: "fail",
			detail: []string{fixtureKitPackage + "/repository.go:6", "clusterrepo.Dial", "ghapi.Base"}},
		{name: "a kit package that concatenates the raw apiBase into a URL fails the operator even when it adopts ghapi",
			dir: fullBlock(importingKit("kit-dial-raw-apibase-concatenated.go")), status: "fail",
			detail: []string{fixtureKitPackage, "apiBase", "repository.go:13"}},
		{name: "an operator with no GitHub read in its own source or in any kit package it imports is not judged",
			dir: fullBlock(importingKit("kit-names-the-repository-only.go")), status: "pass",
			detail: []string{"manifest.yaml present"}, not: []string{"GitHub", fixtureKitPackage}},
		{name: "an operator whose imported packages cannot be listed fails as a tooling failure, naming the module",
			dir: fullBlock(importingMissingKit()), status: "fail", detail: []string{scanFailureMarker, fixtureKitModule}},
		{name: "a kit package whose wrong GitHub base sits only in a file another platform builds still fails the operator, naming that file and line",
			dir: fullBlock(importingKitFiles(map[string]string{
				"repository.go": "kit-names-the-repository-only.go", "dial_plan9.go": "kit-dial-base-from-the-request-on-plan9.go"})),
			status: "fail", detail: []string{fixtureKitPackage + "/dial_plan9.go:8", "clusterrepo.dialOnPlan9", "ghapi.Base"}},
		{name: "an operator inside a Go workspace that also holds the kit module still judges the kit package, naming the file and line",
			dir:    then(fullBlock(importingKit("kit-dial-base-from-the-request.go")), inAGoWorkspace),
			status: "fail", detail: []string{fixtureKitPackage + "/repository.go:6", "clusterrepo.Dial", "ghapi.Base"}},
	})
}

func TestTheKitsDockerHostHelperPassesTheRuleItsImportersAreHeldTo(t *testing.T) {
	detail, ok := checkGitHubBaseAllowlist("../../helpers/dockerhost")
	if !ok || !strings.Contains(detail, "ghapi") {
		t.Errorf("every block that imports the helper fails trust-plumbing: %q", detail)
	}
}

// handlerImportCases reads the shared set in ../internal/kitbinding/testdata/handler-import, whose comment opens with the verdict.
func handlerImportCases(t *testing.T) []suiteCase {
	t.Helper()
	paths, err := filepath.Glob("../internal/kitbinding/testdata/handler-import/*.txtar")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures under ../internal/kitbinding/testdata/handler-import (%v): the shared handler-import set is missing", err)
	}
	var cases []suiteCase
	for _, p := range paths {
		comment, files := readTxtar(t, p)
		var verdict, names string
		for _, line := range strings.Split(comment, "\n") {
			if v, ok := strings.CutPrefix(line, "verdict: "); ok && verdict == "" {
				verdict = v
			}
			if v, ok := strings.CutPrefix(line, "names: "); ok && names == "" {
				names = v
			}
		}
		opts := []option{without("main.go")}
		for rel, content := range files {
			opts = append(opts, with(filepath.FromSlash(rel), content))
		}
		c := suiteCase{name: "shared fixture " + strings.TrimSuffix(filepath.Base(p), ".txtar"), dir: kitV1Block(opts...), status: "fail"}
		switch verdict {
		case "pass":
			c.status, c.detail = "pass", []string{names}
		case "absent":
			c.detail, c.not = []string{kitHandlerImport}, []string{scanFailureMarker}
		case "tooling":
			c.detail = []string{scanFailureMarker, names}
		default:
			t.Fatalf("fixture %s: unknown verdict %q", p, verdict)
		}
		cases = append(cases, c)
	}
	return cases
}

func lockDir(name string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		locked := filepath.Join(dir, name)
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := os.ReadDir(locked); err == nil {
			t.Fatalf("setup: %s is still readable after chmod 0 (running as root?), so the fault never reaches the scan", locked)
		}
	}
}

func TestKitV1HandlerImport(t *testing.T) {
	cases := append(handlerImportCases(t),
		suiteCase{name: "no non-test file importing the kit handler fails, naming the import",
			dir: kitV1Block(withSource("main.go", "main-without-handler.go")), status: "fail", detail: []string{kitHandlerImport}},
		suiteCase{name: "a handler import that sits only in a test file fails, naming the import",
			dir:    kitV1Block(withSource("main.go", "main-without-handler.go"), withSource("handler_wiring_test.go", "handler-imported-only-in-a-test.go")),
			status: "fail", detail: []string{kitHandlerImport}},
		suiteCase{name: "a directory the scan cannot enter fails as a tooling failure beside a readable importing file",
			dir:    then(kitV1Block(with(filepath.Join("internal", "wire", "wire.go"), "package wire\n")), lockDir("internal")),
			status: "fail", detail: []string{scanFailureMarker}},
	)

	runSuites(t, []string{"trust-plumbing", "contract"}, cases)
}

func TestContractSuite(t *testing.T) {
	runSuites(t, []string{"contract"}, []suiteCase{
		{name: "a kit/v1 block passes, naming the kit/v1 rule", dir: kitV1Block(),
			status: "pass", detail: []string{"kit/v1"}},
		{name: "a block whose manifest declares another contract fails, naming it",
			dir: kitV1Block(with(manifestFile, replaced(t, fullManifest(t), "contract: kit/v1", "contract: kit/v2"))), status: "fail", detail: []string{"kit/v2"}},
	})
}

func TestSecretSafetySuite(t *testing.T) {
	const ownStart, leakTest = "main.go", "secrets_leak_test.go"
	servesLogs := func(t *testing.T, files map[string]string) {
		files[ownStart] = replaced(t, files[ownStart], `mux.Handle("/hook", h)`, "mux.Handle(\"/hook\", h)\n\tmux.Handle(\"/logs\", h)")
	}
	testsLogs := func(t *testing.T, files map[string]string) {
		files[leakTest] = replaced(t, files[leakTest], "func TestNoSecretLeak(", "func TestNoSecretLeak_LogsEndpoint(")
	}
	underAnotherName := func(t *testing.T, files map[string]string) {
		files[ownStart] = replaced(t, replaced(t, files[ownStart], "\t\"github.com/mitstack-eu/block-kit/helpers/operator", "\tstart \"github.com/mitstack-eu/block-kit/helpers/operator"), "operator.Main(", "start.Main(")
	}
	runSuites(t, []string{"secret-safety"}, []suiteCase{
		{name: "a block with a passing leak test passes", dir: fullBlock(), status: "pass"},
		{name: "a block with no TestNoSecretLeak fails, naming it", dir: fullBlock(without("secrets_leak_test.go")),
			status: "fail", detail: []string{"TestNoSecretLeak"}},
		{name: "a secret-leak test that builds kittest.FakeResource fails, naming its file",
			dir: fullBlock(withSource("secrets_fake_test.go", "leak-test-over-the-kit-fake.go")), status: "fail", detail: []string{"secrets_fake_test.go builds the kit's FakeResource"}},
		{name: "a secret-leak test that builds the fake through an aliased kittest import fails",
			dir: fullBlock(withSource("secrets_fake_test.go", "leak-test-over-an-aliased-kit-fake.go")), status: "fail", detail: []string{"secrets_fake_test.go builds the kit's FakeResource"}},
		{name: "a secret-leak test that names FakeResource only in a comment passes",
			dir: fullBlock(appendTo("secrets_leak_test.go", "\n// The leak test never builds kittest.FakeResource, so it judges this block.\n")), status: "pass", detail: []string{"TestNoSecretLeak"}},
		{name: "a test file that declares no mandatory test may build the fake",
			dir: fullBlock(withSource("fake_test.go", "kit-fake-outside-a-mandatory-test.go")), status: "pass", detail: []string{"TestNoSecretLeak"}},
		{name: "a block that calls operator.Main and has no log leak test fails, naming the missing test",
			dir: fullBlock(withSource(ownStart, "main-through-operator.go")), status: "fail", detail: []string{"operator.Main", "TestNoSecretLeak_LogsEndpoint"}},
		{name: "a block that calls operator.Main under another import name and has no log leak test fails, naming the missing test",
			dir: fullBlock(withSource(ownStart, "main-through-operator.go"), underAnotherName), status: "fail", detail: []string{"operator.Main", "TestNoSecretLeak_LogsEndpoint"}},
		{name: "a block that calls operator.Main and has the log leak test passes",
			dir: fullBlock(withSource(ownStart, "main-through-operator.go"), testsLogs), status: "pass"},
		{name: "a directory the scan for operator.Main cannot enter fails as a tooling failure",
			dir: then(fullBlock(with(filepath.Join("internal", "wire", "wire.go"), "package wire\n")), lockDir("internal")), status: "fail", detail: []string{scanFailureMarker, "helpers/operator"}},
		{name: "a block that keeps a Go file its build never compiles passes",
			dir: fullBlock(with(filepath.Join("_templates", "main.go"), "package {{ .Name }}\n")), status: "pass"},
		{name: "a block whose own main.go serves /logs passes with the log leak test", dir: fullBlock(servesLogs, testsLogs),
			status: "pass"},
		{name: "a block whose own main.go serves /logs fails without the log leak test, naming it", dir: fullBlock(servesLogs),
			status: "fail", detail: []string{"TestNoSecretLeak_LogsEndpoint"}},
	})
}

func TestTeardownSuite(t *testing.T) {
	landingManifest := replaced(t, fixtureFile(t, "kit-v1-block.txtar", manifestFile), "[aws.s3-bucket]", "[github.scaffold-contribution]")
	landing := func(test string) dirFunc {
		return kitV1Block(with(manifestFile, landingManifest), withSource("teardown_test.go", "teardown-deletes-test-empty.go"),
			with("resources_test.go", "package main\n\nimport \"testing\"\n\n"+test))
	}
	runSuites(t, []string{"teardown"}, []suiteCase{
		{name: "a block landing files whose TestDeclaredResources finds a landed file on main fails, naming the path",
			dir:    landing("func TestDeclaredResources(t *testing.T) {\n\tt.Error(`resource \"github.scaffold-contribution\": main of acme/weather still carries Dockerfile unchanged after unsubscribe`)\n}\n"),
			status: "fail", detail: []string{"Dockerfile"}},
		{name: "a block landing files with no TestDeclaredResources fails, naming it", dir: landing("var _ testing.TB\n"),
			status: "fail", detail: []string{"TestDeclaredResources"}},
		{name: "a github.commit block with no TestDeclaredResources fails, naming it",
			dir:    kitV1Block(with(manifestFile, replaced(t, landingManifest, "github.scaffold-contribution", "github.commit")), withSource("teardown_test.go", "teardown-deletes-test-empty.go")),
			status: "fail", detail: []string{"github.commit", "TestDeclaredResources"}},
		{name: "a block landing files whose TestDeclaredResources passes passes, naming main", dir: landing("func TestDeclaredResources(t *testing.T) {}\n"),
			status: "pass", detail: []string{"main"}},
		{name: "a block whose teardown test passes passes, naming the kit/v1 rule", dir: fullBlock(),
			status: "pass", detail: []string{"kit/v1", "TestUnsubscribeDeletes"}},
		{name: "a block with no teardown test fails, naming TestUnsubscribeDeletes", dir: fullBlock(without("teardown_test.go")),
			status: "fail", detail: []string{"TestUnsubscribeDeletes"}},
		{name: "a kit/v1 block need not ask its provider again, because the kit's handler does",
			dir: kitV1Block(withSource("teardown_test.go", "teardown-deletes-test-empty.go")), status: "pass", detail: []string{"kit/v1"}},
		{name: "a block whose manifest declares another contract fails, naming it",
			dir: fullBlock(with(manifestFile, replaced(t, fullManifest(t), "contract: kit/v1", "contract: kit/v2"))), status: "fail", detail: []string{"kit/v2"}},
		{name: "a teardown test that builds kittest.FakeResource fails, naming its file",
			dir: fullBlock(withSource("teardown_fake_test.go", "teardown-test-over-the-kit-fake.go")), status: "fail", detail: []string{"teardown_fake_test.go builds the kit's FakeResource"}},
		{name: "a kit/v1 block's teardown test is held to the kit-fake rule too",
			dir: kitV1Block(withSource("teardown_test.go", "teardown-test-over-the-kit-fake.go")), status: "fail", detail: []string{"teardown_test.go builds the kit's FakeResource"}},
	})
}

func TestDeliverableSuite(t *testing.T) {
	runSuites(t, []string{"deliverable"}, []suiteCase{
		{name: "a block with its own Dockerfile passes", dir: fullBlock(), status: "pass"},
		{name: "a block with no Dockerfile fails, naming it", dir: fullBlock(without("Dockerfile")),
			status: "fail", detail: []string{"Dockerfile"}},
	})
}

func resourcesBlock(manifestSource, misbehave, container string) dirFunc {
	return moduleBlock(
		withSource(manifestFile, manifestSource),
		withSource("block_test.go", "resources-block_test.go"),
		withTypeSnapshot,
		with("resources_test.go", "package main\n\nimport \"testing\"\n\nfunc TestDeclaredResources(t *testing.T) {\n\tassertBlock(t, misbehave{"+misbehave+"}, "+container+")\n}\n"),
	)
}

func withTypeSnapshot(t *testing.T, files map[string]string) {
	files["type-snapshot.json"] = readFile(t, filepath.Join(kitModuleDir(t), "contract", "testdata", "type-snapshot.json"))
}

func kitObservedBlock(ownObserver string) dirFunc {
	return fullBlock(withSource("kit_observed_block_test.go", "resources-kit-observed-block_test.go"), withSource(manifestFile, "resources-kit-observed-manifest.yaml"),
		withSource("type-snapshot.json", "resources-kit-observed-type-snapshot.json"), with("resources_test.go", "package main\n\nimport \"testing\"\n\nfunc TestDeclaredResources(t *testing.T) {\n\tassertKitObservedBlock(t, "+ownObserver+")\n}\n"))
}

func TestResourcesSuite(t *testing.T) {
	twoResources := withSource(manifestFile, "resources-two-resources-manifest.yaml")
	runSuites(t, []string{"resources"}, []suiteCase{
		{name: "a manifest in the old version fails, naming the version the kit knows", dir: manifestOnly(oldVersionManifest),
			status: "fail", detail: []string{`apiVersion "mitstack/v1alpha" is not a manifest version the kit knows; it must be mitstack/v1beta`}},
		{name: "a block that defines no TestDeclaredResources fails, naming it",
			dir:    moduleBlock(twoResources, with("resources_test.go", "package main\n\nimport \"testing\"\n\nfunc TestSomethingElse(t *testing.T) {}\n")),
			status: "fail", detail: []string{"TestDeclaredResources"}},
		{name: "a TestDeclaredResources that never calls kittest.AssertBlock fails, naming it",
			dir:    moduleBlock(twoResources, with("resources_test.go", "package main\n\nimport \"testing\"\n\nfunc TestDeclaredResources(t *testing.T) {}\n")),
			status: "fail", detail: []string{"kittest.AssertBlock"}},
		{name: "a block-level block that holds every guard passes, naming the replacement guard it ran",
			dir: resourcesBlock("resources-block-manifest.yaml", "", "false"), status: "pass", detail: []string{"replace"}},
		{name: "an observe that still reports a resource the provider lost fails, naming it",
			dir: resourcesBlock("resources-block-manifest.yaml", `staleObserve: "aws.ec2-instance"`, "false"), status: "fail", detail: []string{`resource "aws.ec2-instance"`}},
		{name: "a tagged resource the manifest does not declare fails, naming it and its type",
			dir: resourcesBlock("resources-block-manifest.yaml", `extraTagged: true`, "false"), status: "fail", detail: []string{`resource "state-bucket"`, "aws.s3-bucket"}},
		{name: "a declared resource left present after unsubscribe fails, naming it",
			dir: resourcesBlock("resources-block-manifest.yaml", `leaveOnDelete: "aws.ebs-volume"`, "false"), status: "fail", detail: []string{`resource "aws.ebs-volume"`}},
		{name: "a validate hiding the replacement of a stateful resource fails, naming it",
			dir: resourcesBlock("resources-block-manifest.yaml", `hideReplacement: true`, "false"), status: "fail", detail: []string{`resource "aws.ebs-volume"`, "stateful"}},
		{name: "a provided resource missing an output its type requires fails, naming the output",
			dir: resourcesBlock("resources-block-manifest.yaml", `dropOutput: "hostId"`, "false"), status: "fail", detail: []string{`resource "aws.ec2-instance"`, "hostId"}},
		{name: "a block run once per listed type passes without claiming the replacement guard, which did not run",
			dir: resourcesBlock("resources-list-manifest.yaml", "", "true"), status: "pass", not: []string{"replace"}},
		{name: "a listed type whose run fails is named beside the resource",
			dir: resourcesBlock("resources-list-manifest.yaml", `failOnHostType: "hetzner.server"`, "true"), status: "fail", detail: []string{`resource "app-container"`},
			check: func(t *testing.T, got SuiteResult) {
				if !strings.Contains(strings.ReplaceAll(got.Detail, "hetzner.server-container", ""), "hetzner.server") {
					t.Errorf("resources detail = %q, want it to name hetzner.server, the requirement type whose run failed", got.Detail)
				}
			}},
	})
}

func replacementBlock(mode string, opts ...option) dirFunc {
	return moduleBlock(append([]option{
		withSource(manifestFile, "replacement-manifest.yaml"),
		withSource("block_test.go", "replacement-block_test.go"),
		withTypeSnapshot,
		with("replacement_test.go", "package main\n\nimport \"testing\"\n\nfunc TestReplacementDrill(t *testing.T) {\n\tassertReplacement(t, \""+mode+"\")\n}\n"),
	}, opts...)...)
}

func TestReplacementSuite(t *testing.T) {
	stateful := withSource(manifestFile, "replacement-manifest.yaml")
	withoutState := "  continuity:\n    - name: gateway\n      kind: server\n      stateful: false\n      handover: none\n  lifecycle:\n"
	runSuites(t, []string{"replacement"}, []suiteCase{
		{name: "a stateless block with no spec.continuity is skipped, so it passes blockverify as before", dir: fullBlock(),
			status: "skipped", detail: []string{"spec.continuity"}},
		{name: "a block whose every state is handed over by none is skipped", dir: fullBlock(with(manifestFile, replaced(t, fullManifest(t), "  lifecycle:\n", withoutState))),
			status: "skipped", detail: []string{"snapshot"}},
		{name: "a manifest in the old version fails, naming the version the kit knows", dir: manifestOnly(oldVersionManifest),
			status: "fail", detail: []string{`apiVersion "mitstack/v1alpha" is not a manifest version the kit knows`}},
		{name: "a stateful block that defines no TestReplacementDrill fails, naming it",
			dir:    moduleBlock(stateful, with("state_test.go", "package main\n\nimport \"testing\"\n\nfunc TestSomethingElse(t *testing.T) {}\n")),
			status: "fail", detail: []string{"TestReplacementDrill"}},
		{name: "a TestReplacementDrill that never calls kittest.AssertReplacement fails, naming it",
			dir:    moduleBlock(stateful, with("state_test.go", "package main\n\nimport \"testing\"\n\nfunc TestReplacementDrill(t *testing.T) {}\n")),
			status: "fail", detail: []string{"kittest.AssertReplacement"}},
		{name: "a block whose restore drops a datum fails, naming the datum", dir: replacementBlock("drop"),
			status: "fail", detail: []string{"replacement lost datum", `"beta"`}},
		{name: "a block whose observe reads unhealthy after the restore fails, naming the resource", dir: replacementBlock("unhealthy"),
			status: "fail", detail: []string{`resource "aws.ebs-volume"`, "reads unhealthy after the restore"}},
		{name: "a TestReplacementDrill that skips before the drill fails, since no stage ran",
			dir: moduleBlock(stateful, withSource("block_test.go", "replacement-block_test.go"), withTypeSnapshot,
				with("replacement_test.go", "package main\n\nimport \"testing\"\n\nfunc TestReplacementDrill(t *testing.T) {\n\tt.Skip(\"not yet\")\n\tassertReplacement(t, \"keeps\")\n}\n")),
			status: "fail", detail: []string{"TestReplacementDrill", "ran no stage"}},
		{name: "a block built on the shared hooks passes, naming the drill and its unit", dir: replacementBlock("hooks"),
			status: "pass", detail: []string{"TestReplacementDrill", `"app-data"`}},
		{name: "a block that drills one of its two units handed over by snapshot fails, naming the other",
			dir: replacementBlock("keeps", with(manifestFile, replaced(t, source(t, "replacement-manifest.yaml"), "  lifecycle:\n",
				"    - name: vault\n      kind: openbao\n      stateful: true\n      handover: snapshot\n  lifecycle:\n"))),
			status: "fail", detail: []string{"TestReplacementDrill", `"vault"`}},
	})
}
