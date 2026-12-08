package scripts_test

// The Go template's gate scripts run each pinned tool with flags no caller file can loosen, fail closed when a tool cannot run or reports nothing, and push or sign only what every gate passed.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubTool logs its arguments, answers with the canned report the test left for it, and exits with the code the test chose.
const stubTool = `#!/usr/bin/env bash
name=$(basename "$0")
[ "$name" != docker ] || name=docker-$1
printf '%s\n' "$@" > "$STUB_LOG/$name.args"
printf '%s\n' "$*" >> "$STUB_LOG/calls"
out="" prev=""
for a; do
  case "$prev" in --report-path|--output-file|--output|-o) out=$a ;; esac
  prev=$a
done
report="$STUB_LOG/$name.report"
[ "$name" != trivy ] || [ "$1" != convert ] || report="$STUB_LOG/trivy.sbom"
if [ -f "$report" ]; then
  if [ -n "$out" ]; then cp "$report" "$out"; else cat "$report"; fi
elif [ "$name" = docker-save ] && [ -n "$out" ]; then
  echo image > "$out"
fi
exit "$(cat "$STUB_LOG/$name.exit" 2>/dev/null || echo 0)"
`

// pinnedTool returns the version, kind and digest security/tools.pin gives name.
func pinnedTool(t *testing.T, name string) (version, kind, sum string) {
	t.Helper()
	f, err := os.Open("../security/tools.pin")
	if err != nil {
		t.Fatalf("reading security/tools.pin: %v", err)
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 6 && fields[0] == name {
			return fields[1], fields[2], fields[5]
		}
	}
	t.Fatalf("security/tools.pin pins no %s", name)
	return "", "", ""
}

type gateRun struct {
	t                     *testing.T
	cache, bin, log, repo string
	env                   []string
}

// newGateRun puts a stub of each named tool where the pinned-tool cache or PATH holds it, with a sha256sum that accepts the stubs.
func newGateRun(t *testing.T, repo string, pinned []string, onPath ...string) *gateRun {
	t.Helper()
	g := &gateRun{t: t, cache: t.TempDir(), bin: t.TempDir(), log: t.TempDir(), repo: repo}
	for _, name := range pinned {
		version, kind, sum := pinnedTool(t, name)
		path := filepath.Join(g.cache, "block-kit", name+"-"+version, name)
		writeFile(t, path, strings.Replace(stubTool, "$(basename \"$0\")", name, 1))
		if kind == "gomod" {
			writeFile(t, path+".sum", sum+"\n")
		}
	}
	for _, name := range onPath {
		writeFile(t, filepath.Join(g.bin, name), stubTool)
	}
	writeFile(t, filepath.Join(g.bin, "sha256sum"), "#!/usr/bin/env bash\ncat >/dev/null\n")
	g.env = []string{"PATH=" + g.bin + ":" + os.Getenv("PATH"), "XDG_CACHE_HOME=" + g.cache, "STUB_LOG=" + g.log}
	return g
}

func (g *gateRun) answer(name, report string, exit string) {
	g.t.Helper()
	writeFile(g.t, filepath.Join(g.log, name+".report"), report)
	writeFile(g.t, filepath.Join(g.log, name+".exit"), exit)
}

func (g *gateRun) args(name string) []string {
	return strings.Split(strings.TrimSpace(readLog(g.t, filepath.Join(g.log, name+".args"))), "\n")
}

func (g *gateRun) calls() string { return readLog(g.t, filepath.Join(g.log, "calls")) }

func (g *gateRun) run(env []string, args ...string) (string, int) {
	g.t.Helper()
	return runBash(g.t, append(slices.Clone(g.env), env...), args...)
}

func valueAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func wantNaming(t *testing.T, script, out string, exit, wantExit int, naming ...string) {
	t.Helper()
	if exit != wantExit {
		t.Errorf("%s exit = %d; want %d\n%s", script, exit, wantExit, out)
	}
	for _, want := range naming {
		if !strings.Contains(out, want) {
			t.Errorf("%s output does not name %q:\n%s", script, want, out)
		}
	}
}

func TestPinnedToolFrom_FetchesEachKindByItsPinAndRefusesAnyOther(t *testing.T) {
	const good = "#!/bin/sh\necho fake 1.0.0\n"
	sum := sha256.Sum256([]byte(good))
	src, dir := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "fake-1.0.0/fake"), good)
	writeFile(t, filepath.Join(dir, "plain"), good)
	release := filepath.Join(dir, "fake.tar.gz")
	if out, err := exec.Command("tar", "-czf", release, "-C", src, "fake-1.0.0/fake").CombinedOutput(); err != nil {
		t.Fatalf("building the archive: %v\n%s", err, out)
	}
	pin := func(line string) string { return writePin(t, line) }
	good256 := hex.EncodeToString(sum[:])
	other256 := strings.Repeat("0", 63) + "1"
	cases := []struct {
		name, pins, tool string
		exit             int
		naming           string
	}{
		{"a tar member matching its pin is fetched", "fake 1.0.0 tar file://" + release + " fake-1.0.0/fake " + good256, "fake", 0, "block-kit/fake-1.0.0/fake"},
		{"a plain binary matching its pin is fetched", "fake 1.0.0 bin file://" + dir + "/plain - " + good256, "fake", 0, "block-kit/fake-1.0.0/fake"},
		{"a binary whose digest differs from its pin by one character is refused", "fake 1.0.0 bin file://" + dir + "/plain - " + other256, "fake", 1, "does not match sha256"},
		{"a tool that cannot download is refused", "fake 1.0.0 bin file://" + dir + "/absent - " + good256, "fake", 1, "could not fetch"},
		{"a tool the pin file does not list is refused", "fake 1.0.0 bin file://" + dir + "/plain - " + good256, "other", 1, "pins no other"},
		{"an image is named by its pinned digest", "scanner 1.0.0 image docker.io/example/scanner:1.0.0 - " + good256, "scanner", 0, "docker.io/example/scanner:1.0.0@sha256:" + good256},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, exit := runBash(t, []string{"XDG_CACHE_HOME=" + t.TempDir()},
				"-c", `. ./pinned-tool.sh && pinned_tool_from "$1" "$2"`, "pinned-tool", pin(c.pins), c.tool)

			wantNaming(t, "pinned_tool_from", out, exit, c.exit, c.naming)
		})
	}
}

func writePin(t *testing.T, line string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tools.pin")
	writeFile(t, path, "# name version kind url member sha256\n"+line+"\n")
	return path
}

func TestRefuseSilencers_FailsAFileThatWouldSilenceAScanAndAnInvalidException(t *testing.T) {
	cases := []struct {
		name   string
		repo   []change
		exit   int
		naming []string
	}{
		{name: "a clean repository passes", repo: []change{writes("main.go", "package main\n")}},
		{name: "a committed .gitleaksignore fails, naming it", repo: []change{writes(".gitleaksignore", "abc:config.env:aws:1\n")}, exit: 1, naming: []string{".gitleaksignore"}},
		{name: "a nested .trivyignore fails", repo: []change{writes("deploy/.trivyignore", "CVE-2026-1\n")}, exit: 1, naming: []string{"deploy/.trivyignore"}},
		{name: "each other silencing file fails", repo: []change{writes(".semgrepignore", "*\n"), writes("osv-scanner.toml", "[[IgnoredVulns]]\n"),
			writes("trivy.yaml", "severity: CRITICAL\n"), writes(".gitleaks.toml", "title = 'x'\n"), writes(".github/zizmor.yml", "rules: {}\n")},
			exit: 1, naming: []string{".semgrepignore", "osv-scanner.toml", "trivy.yaml", ".gitleaks.toml", ".github/zizmor.yml"}},
		{name: "a trivy secret config fails, since trivy reads it to allow a secret", repo: []change{writes("trivy-secret.yaml", "allow-rules: []\n")}, exit: 1,
			naming: []string{"trivy-secret.yaml"}},
		{name: "an inline trivy ignore in a Kubernetes file fails", repo: []change{writes("deploy/pod.yaml", "#trivy:ignore:KSV-0017\nkind: Pod\n")}, exit: 1,
			naming: []string{"deploy/pod.yaml", "trivy:ignore"}},
		{name: "an inline tfsec ignore in a Terraform file fails, since trivy honours it too", repo: []change{writes("infra/main.tf", "#tfsec:ignore:AVD-AWS-0086\nresource \"x\" \"y\" {}\n")}, exit: 1,
			naming: []string{"infra/main.tf", "tfsec:ignore"}},
		{name: "an expired exception fails, naming it", repo: []change{writes("security/exceptions.yaml",
			"exceptions:\n  - rule: trivy:CVE-2026-1\n    object: stdlib@v1.26.0\n    reason: r\n    proof: https://example.com/1\n    expires: 2026-01-01\n")},
			exit: 1, naming: []string{"trivy:CVE-2026-1", "expired"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, c.repo...)

			out, exit := runBash(t, nil, "refuse-silencers.sh", repo)

			wantNaming(t, "refuse-silencers.sh", out, exit, c.exit, c.naming...)
		})
	}
}

func TestScanSource_RunsGitleaksWithTheKitsConfigOverTheRangeAndRefusesALeak(t *testing.T) {
	repo, shas := gitRepo(t, writes("README.md", "# app\n"), writes("main.go", "package main\n"))
	out := t.TempDir()
	cases := []struct {
		name, report, exit string
		wantExit           int
		naming             []string
	}{
		{"a clean range passes", `[]`, "0", 0, nil},
		{"a leak fails, naming the rule and file", `[{"RuleID":"aws-access-token","File":"config.env","StartLine":1}]`, "0", 1, []string{"gitleaks:aws-access-token", "config.env"}},
		{"gitleaks failing with no report fails the gate", "", "2", 2, []string{"report"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, repo, []string{"gitleaks"})
			if c.report != "" {
				g.answer("gitleaks", c.report, c.exit)
			} else {
				writeFile(t, filepath.Join(g.log, "gitleaks.exit"), c.exit)
			}

			text, exit := g.run([]string{"SCAN_RANGE=" + shas[0] + ".." + shas[1]}, "scan-source.sh", "gitleaks", repo, out)

			wantNaming(t, "scan-source.sh gitleaks", text, exit, c.wantExit, c.naming...)
			args := g.args("gitleaks")
			if config := valueAfter(args, "--config"); !strings.HasSuffix(config, "/security/gitleaks.toml") || strings.HasPrefix(config, repo) {
				t.Errorf("gitleaks --config = %q; want the kit's security/gitleaks.toml, outside the scanned repository", config)
			}
			if ignore := valueAfter(args, "--gitleaks-ignore-path"); ignore == "" || strings.HasPrefix(ignore, repo) {
				t.Errorf("gitleaks --gitleaks-ignore-path = %q; want a path outside the scanned repository", ignore)
			}
			for _, want := range []string{"git", "--ignore-gitleaks-allow", "--log-opts=" + shas[0] + ".." + shas[1]} {
				if !slices.Contains(args, want) {
					t.Errorf("gitleaks args %q lack %q", args, want)
				}
			}
		})
	}
}

func TestScanSource_GitleaksScansOnlyCommitsAndNeverTheWholeTree(t *testing.T) {
	const gone = "ffffffffffffffffffffffffffffffffffffffff"
	repo, shas := gitRepo(t, writes("README.md", "# app\n"), writes("main.go", "package main\n"), writes("go.mod", "module example.com/app\n"))
	single, root := gitRepo(t, writes("main.go", "package main\n"))
	cases := []struct {
		name, repo, defaultAt, scanRange, want string
	}{
		{"a force-push whose old head is gone scans from where the branch left the default branch", repo, shas[0], gone + ".." + shas[2], shas[0] + ".." + shas[2]},
		{"a run with no range on a branch scans from where it left the default branch", repo, shas[0], "", shas[0] + ".." + shas[2]},
		{"a run on the default branch scans its head commit", repo, shas[2], "", shas[1] + ".." + shas[2]},
		{"a run with no default branch to compare scans its head commit", repo, "", "", shas[1] + ".." + shas[2]},
		{"a repository's only commit is scanned alone", single, "", "", root[0]},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := []string{"SCAN_RANGE=" + c.scanRange, "SCAN_DEFAULT_REF="}
			if c.defaultAt != "" {
				git(t, c.repo, "update-ref", "refs/remotes/origin/main", c.defaultAt)
				env[1] = "SCAN_DEFAULT_REF=origin/main"
			}
			g := newGateRun(t, c.repo, []string{"gitleaks"})
			g.answer("gitleaks", `[]`, "0")

			text, exit := g.run(env, "scan-source.sh", "gitleaks", c.repo, t.TempDir())

			wantNaming(t, "scan-source.sh gitleaks", text, exit, 0, c.want)
			if args := g.args("gitleaks"); args[0] != "git" || !slices.Contains(args, "--log-opts="+c.want) || !slices.Contains(args, "--ignore-gitleaks-allow") {
				t.Errorf("gitleaks args = %q; want a git scan of %s that ignores gitleaks:allow", args, c.want)
			}
		})
	}
}

func TestScanSource_GitleaksFailsADefaultBranchItCannotFind(t *testing.T) {
	repo, _ := gitRepo(t, writes("README.md", "# app\n"), writes("main.go", "package main\n"))
	g := newGateRun(t, repo, []string{"gitleaks"})
	g.answer("gitleaks", `[]`, "0")

	text, exit := g.run([]string{"SCAN_DEFAULT_REF=origin/absent"}, "scan-source.sh", "gitleaks", repo, t.TempDir())

	wantNaming(t, "scan-source.sh gitleaks", text, exit, 2, "origin/absent")
	if strings.Contains(g.calls(), "--log-opts") || strings.Contains(g.calls(), "dir ") {
		t.Errorf("gitleaks ran though the commits to scan are unknown:\n%s", g.calls())
	}
}

func TestScanSource_RunsEachSourceScannerWithFlagsNoCallerFileLoosens(t *testing.T) {
	repo, _ := gitRepo(t, writes("main.go", "package main\n"), writes("go.mod", "module example.com/app\n\ngo 1.26\n"),
		writes("Dockerfile", "FROM scratch\n"), writes(".github/workflows/ci.yml", "on: push\n"), writes("run.sh", "#!/bin/sh\necho hi\n"))
	cases := []struct {
		tool, stub, report string
		want               []string
	}{
		{"osv-scanner", "osv-scanner", `{"results":[{"source":{"path":"go.mod"},"packages":[]}]}`, []string{"--recursive", "--format", "json", "--all-packages", "--no-ignore"}},
		{"zizmor", "zizmor", `[]`, []string{"--no-config", "--no-ignores", "--offline", "--format", "json", "--no-exit-codes"}},
		{"trivy-config", "trivy", `{"Results":[{"Target":"Dockerfile","Class":"config","Misconfigurations":[]}]}`, []string{"config", "--include-non-failures", "--format", "json"}},
		{"semgrep", "docker", `{"results":[],"paths":{"scanned":["main.go","run.sh"]},"errors":[]}`, []string{"--disable-nosem", "--metrics=off", "--json"}},
	}
	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			var g *gateRun
			if c.stub == "docker" {
				g = newGateRun(t, repo, nil, "docker")
				g.answer("docker-run", c.report, "0")
			} else {
				g = newGateRun(t, repo, []string{c.stub})
				g.answer(c.stub, c.report, "0")
			}

			text, exit := g.run(nil, "scan-source.sh", c.tool, repo, t.TempDir())

			wantNaming(t, "scan-source.sh "+c.tool, text, exit, 0)
			args := g.args(map[bool]string{true: "docker-run", false: c.stub}[c.stub == "docker"])
			for _, want := range c.want {
				if !slices.Contains(args, want) {
					t.Errorf("%s args %q lack %q", c.tool, args, want)
				}
			}
			if c.tool == "osv-scanner" {
				if config := valueAfter(args, "--config"); !strings.HasSuffix(config, "/security/osv-scanner-config.toml") {
					t.Errorf("osv-scanner --config = %q; want the kit's own, so no osv-scanner.toml in the repository applies", config)
				}
			}
			if c.tool == "trivy-config" {
				for _, flag := range []string{"--config", "--ignorefile"} {
					if !emptyFlag(args, flag) {
						t.Errorf("trivy config args %q; want %s \"\", so no file where it runs is read", args, flag)
					}
				}
			}
			if c.tool == "semgrep" {
				for _, rules := range []string{"/kit/security/semgrep/go", "/kit/security/semgrep/shell"} {
					if valueAfter(args, "--config") != rules && !slices.Contains(args, rules) {
						t.Errorf("semgrep args %q do not load the kit's rules %s", args, rules)
					}
				}
			}
		})
	}
}

func TestScanSource_FailsAScanThatReadNothingWhereFilesExist(t *testing.T) {
	repo, _ := gitRepo(t, writes("main.go", "package main\n"))
	g := newGateRun(t, repo, nil, "docker")
	g.answer("docker-run", `{"results":[],"paths":{"scanned":[]},"errors":[]}`, "0")

	text, exit := g.run(nil, "scan-source.sh", "semgrep", repo, t.TempDir())

	wantNaming(t, "scan-source.sh semgrep", text, exit, 2, "zero")
}

// emptyFlag reports whether flag is passed with an empty value, which turns off a file Trivy would otherwise read from where it runs.
func emptyFlag(args []string, flag string) bool {
	i := slices.Index(args, flag)
	return i >= 0 && i+1 < len(args) && args[i+1] == ""
}

func TestScanSource_FailsAScannerThatExitedWithAnErrorThoughItsReportReadsClean(t *testing.T) {
	repo, _ := gitRepo(t, writes("main.go", "package main\n"), writes("go.mod", "module example.com/app\n\ngo 1.26\n"), writes("Dockerfile", "FROM scratch\n"))
	const vulnerable = `{"results":[{"source":{"path":"go.mod"},"packages":[{"package":{"name":"golang.org/x/text","version":"0.2.0"},"vulnerabilities":[{"id":"GO-2026-7"}],"groups":[]}]}]}`
	cases := []struct {
		name, tool, stub, report, exit string
		wantExit                       int
		naming                         []string
	}{
		{"gitleaks exiting 2", "gitleaks", "gitleaks", `[]`, "2", 2, []string{"gitleaks", "exited 2"}},
		{"osv-scanner exiting 127", "osv-scanner", "osv-scanner", `{"results":[]}`, "127", 2, []string{"osv-scanner", "exited 127"}},
		{"zizmor exiting 1", "zizmor", "zizmor", `[]`, "1", 2, []string{"zizmor", "exited 1"}},
		{"trivy config exiting 1", "trivy-config", "trivy", `{"Results":[{"Target":"Dockerfile","Class":"config","Misconfigurations":[]}]}`, "1", 2, []string{"trivy-config", "exited 1"}},
		{"semgrep exiting 2", "semgrep", "docker", `{"results":[],"paths":{"scanned":["main.go"]},"errors":[]}`, "2", 2, []string{"semgrep", "exited 2"}},
		{"osv-scanner exiting 1 for the vulnerability it reports is judged by its report", "osv-scanner", "osv-scanner", vulnerable, "1", 1, []string{"osv:GO-2026-7"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var g *gateRun
			if c.stub == "docker" {
				g = newGateRun(t, repo, nil, "docker")
				g.answer("docker-run", c.report, c.exit)
			} else {
				g = newGateRun(t, repo, []string{c.stub})
				g.answer(c.stub, c.report, c.exit)
			}

			text, exit := g.run(nil, "scan-source.sh", c.tool, repo, t.TempDir())

			wantNaming(t, "scan-source.sh "+c.tool, text, exit, c.wantExit, c.naming...)
		})
	}
}

func TestScanSource_FailsARepositoryGitCannotList(t *testing.T) {
	notRepo := t.TempDir()
	writeFile(t, filepath.Join(notRepo, "main.go"), "package main\n")
	g := newGateRun(t, notRepo, nil, "docker")
	g.answer("docker-run", `{"results":[],"paths":{"scanned":[]},"errors":[]}`, "0")

	text, exit := g.run(nil, "scan-source.sh", "semgrep", notRepo, t.TempDir())

	wantNaming(t, "scan-source.sh semgrep", text, exit, 2, "cannot list")
}

func TestRefuseSilencers_FailsARepositoryGitCannotList(t *testing.T) {
	notRepo := t.TempDir()
	writeFile(t, filepath.Join(notRepo, ".trivyignore"), "CVE-2026-1\n")

	out, exit := runBash(t, nil, "refuse-silencers.sh", notRepo)

	wantNaming(t, "refuse-silencers.sh", out, exit, 2, "cannot list")
}

func TestScanSource_RefusesAnUnknownScanner(t *testing.T) {
	repo, _ := gitRepo(t, writes("main.go", "package main\n"))

	text, exit := runBash(t, nil, "scan-source.sh", "codeql", repo, t.TempDir())

	wantNaming(t, "scan-source.sh codeql", text, exit, 2, "codeql")
}

// goModule is a module whose one test covers half of its statements.
func goModule(dir, module string) []change {
	return []change{
		writes(dir+"go.mod", "module "+module+"\n\ngo 1.26\n"),
		writes(dir+"m.go", "package m\n\nfunc Half(b bool) int {\n\tif b {\n\t\treturn 1\n\t}\n\treturn 0\n}\n"),
		writes(dir+"m_test.go", "package m\n\nimport \"testing\"\n\nfunc TestHalf(t *testing.T) {\n\tif Half(true) != 1 {\n\t\tt.Fatal(\"Half(true) != 1\")\n\t}\n}\n"),
	}
}

func TestBuildGo_BuildsVetsLintsAndTestsEveryModuleAgainstTheFloor(t *testing.T) {
	failing := writes("nested/m_test.go", "package m\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken on purpose\") }\n")
	cases := []struct {
		name, floor, lintExit string
		extra                 []change
		exit                  int
		naming                []string
	}{
		{name: "two modules under a floor they meet pass, the testdata module left out", floor: "50", lintExit: "0", exit: 0,
			naming: []string{"example.com/m", "example.com/nested", "coverage"}},
		{name: "a coverage drop below the floor fails", floor: "90", lintExit: "0", exit: 1, naming: []string{"below the floor of 90%"}},
		{name: "a failing test fails", floor: "0", lintExit: "0", extra: []change{failing}, exit: 1, naming: []string{"TestBroken"}},
		{name: "golangci-lint that cannot start fails the lint", floor: "0", lintExit: "3", exit: 1, naming: []string{"golangci-lint"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			changes := append(goModule("", "example.com/m"), goModule("nested/", "example.com/nested")...)
			changes = append(changes, writes("testdata/broken/go.mod", "module broken\n\ngo 1.26\n"), writes("testdata/broken/b.go", "package broken\n\nfunc x() { y }\n"))
			repo, _ := gitRepo(t, append(changes, c.extra...)...)
			g := newGateRun(t, repo, []string{"golangci-lint"})
			g.answer("golangci-lint", "", c.lintExit)

			text, exit := g.run(nil, "build-go.sh", repo, c.floor, t.TempDir())

			wantNaming(t, "build-go.sh", text, exit, c.exit, c.naming...)
			if config := valueAfter(g.args("golangci-lint"), "--config"); c.lintExit == "0" && !strings.HasSuffix(config, "/security/golangci.yml") {
				t.Errorf("golangci-lint --config = %q; want the kit's security/golangci.yml", config)
			}
			if strings.Contains(text, "testdata/broken") {
				t.Errorf("build-go.sh built the testdata module:\n%s", text)
			}
		})
	}
}

func TestScanGovulncheck_FailsAModuleCallingAVulnerableFunction(t *testing.T) {
	const called = `{"finding":{"osv":"GO-2026-7","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/language","function":"Parse"}]}}`
	cases := []struct {
		name, report string
		exit         int
		naming       []string
	}{
		{"a module calling nothing vulnerable passes", `{"config":{"scanner_name":"govulncheck"}}`, 0, nil},
		{"a module calling a vulnerable function fails, naming the advisory", called, 1, []string{"GO-2026-7", "golang.org/x/text@v0.2.0"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, goModule("", "example.com/m")...)
			g := newGateRun(t, repo, []string{"govulncheck"})
			g.answer("govulncheck", c.report, "0")

			text, exit := g.run([]string{"GOVULNCHECK_DB=file:///nowhere"}, "scan-govulncheck.sh", repo, t.TempDir())

			wantNaming(t, "scan-govulncheck.sh", text, exit, c.exit, c.naming...)
			args := g.args("govulncheck")
			if !slices.Contains(args, "-json") || valueAfter(args, "-db") != "file:///nowhere" {
				t.Errorf("govulncheck args = %q; want -json and the daily database", args)
			}
		})
	}
}

func TestScanGovulncheck_FailsAModuleWhoseScanExitedWithAnError(t *testing.T) {
	repo, _ := gitRepo(t, goModule("", "example.com/m")...)
	g := newGateRun(t, repo, []string{"govulncheck"})
	g.answer("govulncheck", `{"config":{"scanner_name":"govulncheck"}}`, "1")

	text, exit := g.run(nil, "scan-govulncheck.sh", repo, t.TempDir())

	wantNaming(t, "scan-govulncheck.sh", text, exit, 2, "exited 1")
}

func TestImageGates_FailsAnImageWhoseScanExitedWithAnErrorAndReadsNoTrivyFileWhereItRuns(t *testing.T) {
	for _, c := range []struct {
		name, exit string
		wantExit   int
		naming     []string
	}{{"a scan that ends cleanly passes", "0", 0, nil}, {"a scan exiting 1 with a clean report fails", "1", 1, []string{"trivy-image", "exited 1"}}} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, writes("Dockerfile", "FROM scratch\n"))
			g := newGateRun(t, repo, []string{"trivy"}, "docker")
			g.answer("trivy", `{"Results":[]}`, c.exit)
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			out := t.TempDir()

			text, exit := g.run(nil, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, out)

			wantNaming(t, "image-gates.sh", text, exit, c.wantExit, c.naming...)
			if _, err := os.Stat(filepath.Join(out, "app.tar")); (err == nil) != (c.wantExit == 0) {
				t.Errorf("image tarball saved = %v; want it saved only when the scan ended cleanly", err == nil)
			}
			for _, line := range strings.Split(g.calls(), "\n") {
				if !strings.HasPrefix(line, "image ") {
					continue
				}
				for _, flag := range []string{"--config", "--ignorefile", "--secret-config"} {
					if !strings.Contains(line, flag+"  ") {
						t.Errorf("trivy image call %q; want %s \"\", so no file where it runs is read", line, flag)
					}
				}
			}
		})
	}
}

func TestSignImages_FailsADigestListHoldingAnImageNotNamedByDigest(t *testing.T) {
	digests, _ := json.Marshal(map[string]string{"app": "ghcr.io/example/app@sha256:aaaa", "worker": "ghcr.io/example/worker:latest"})
	g := newGateRun(t, "", []string{"cosign"})
	writeFile(t, filepath.Join(g.cache, "block-kit", "cosign-"+mustVersion(t, "cosign"), "cosign"),
		"#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n")

	text, exit := g.run(nil, "sign-images.sh", string(digests), "https://github.com/example/app/.github/workflows/ci.yml@refs/heads/main")

	wantNaming(t, "sign-images.sh", text, exit, 1, "worker", "ghcr.io/example/worker:latest")
}

const fixableImage = `{"Results":[{"Target":"app","Class":"lang-pkgs","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"}]}]}`

func TestImageGates_BuildsLocallyScansOncePassesTheExtraCheckAndSavesOnlyAPassingImage(t *testing.T) {
	cases := []struct {
		name, report, sbom, check string
		exit                      int
		naming                    []string
		saved                     bool
	}{
		{name: "a clean image with a passing extra check is saved with its SBOM", report: `{"Results":[]}`, sbom: `{"bomFormat":"CycloneDX","components":[]}`,
			check: "#!/bin/sh\necho checked \"$1\"\n", exit: 0, naming: []string{"checked block-kit-ci/app:"}, saved: true},
		{name: "a fixable vulnerability fails the image gate", report: fixableImage, sbom: `{"bomFormat":"CycloneDX"}`, exit: 1, naming: []string{"CVE-2026-1"}},
		{name: "an extra check exiting non-zero fails the gate", report: `{"Results":[]}`, sbom: `{"bomFormat":"CycloneDX"}`,
			check: "#!/bin/sh\necho pods refuse it\nexit 4\n", exit: 1, naming: []string{"extra check", "pods refuse it"}},
		{name: "an empty SBOM fails the gate", report: `{"Results":[]}`, sbom: "", exit: 1, naming: []string{"SBOM"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := []change{writes("Dockerfile", "FROM scratch\n")}
			if c.check != "" {
				files = append(files, writes("ci/check.sh", c.check))
			}
			repo, _ := gitRepo(t, files...)
			g := newGateRun(t, repo, []string{"trivy"}, "docker")
			g.answer("trivy", c.report, "0")
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), c.sbom)
			out := t.TempDir()
			env := []string{}
			if c.check != "" {
				env = append(env, "EXTRA_CHECK=ci/check.sh")
			}

			text, exit := g.run(env, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, out)

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			build := g.args("docker-build")
			if !slices.Contains(build, "--load") || slices.Contains(build, "--push") {
				t.Errorf("docker build args = %q; want --load and no --push", build)
			}
			if trivyCalls := strings.Count(g.calls(), "image "); trivyCalls != 1 {
				t.Errorf("trivy image ran %d times; want one pass\n%s", trivyCalls, g.calls())
			}
			if scanners := valueAfter(g.args("trivy"), "--scanners"); c.report != "" && !strings.Contains(g.calls(), "--scanners vuln,license,secret") {
				t.Errorf("trivy --scanners = %q; want vuln,license,secret in one pass", scanners)
			}
			_, err := os.Stat(filepath.Join(out, "app.tar"))
			if saved := err == nil; saved != c.saved {
				t.Errorf("image tarball saved = %v; want %v", saved, c.saved)
			}
		})
	}
}

func TestPushImages_PushesByCommitTagAndRefusesAMovedTagOrAnUnlistedLogin(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const identity = "https://github.com/example/app/.github/workflows/ci-go.yml@refs/heads/main"
	cases := []struct {
		name, login, existing, verifyExit string
		exit                              int
		naming                            []string
		pushed, verified                  bool
	}{
		{name: "a new tag is pushed and its digest reported", login: "github-packages", existing: "", verifyExit: "1", exit: 0, naming: []string{`"app"`, "sha256:aaaa"}, pushed: true},
		{name: "a tag already naming the same digest pushes nothing and reports it", login: "github-packages", existing: "sha256:aaaa", verifyExit: "1", exit: 0, naming: []string{"sha256:aaaa"}},
		{name: "a re-run reuses the digest its tag names when the template signed it, and pushes nothing", login: "github-packages", existing: "sha256:bbbb", verifyExit: "0", exit: 0,
			naming: []string{`"app":"ghcr.io/example/app@sha256:bbbb"`, "reused"}, verified: true},
		{name: "a tag naming another digest the template did not sign is refused and nothing is pushed", login: "github-packages", existing: "sha256:bbbb", verifyExit: "1", exit: 1,
			naming: []string{"sha256:bbbb", "refused"}, verified: true},
		{name: "an unlisted login method is refused before any push", login: "docker-hub-password", verifyExit: "0", exit: 2, naming: []string{"docker-hub-password", "github-packages", "ecr"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			images := t.TempDir()
			writeFile(t, filepath.Join(images, "app.tar"), "image")
			g := newGateRun(t, "", []string{"crane", "cosign"})
			writeFile(t, filepath.Join(g.cache, "block-kit", "cosign-"+mustVersion(t, "cosign"), "cosign"),
				"#!/usr/bin/env bash\nprintf 'cosign %s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != verify ] || exit "+c.verifyExit+"\n")
			writeFile(t, filepath.Join(g.cache, "block-kit", "crane-"+mustVersion(t, "crane"), "crane"), `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
case "$1" in
  auth) cat >/dev/null ;;
  digest) if [ "$2" = --tarball ]; then echo sha256:aaaa; elif [ -n "$EXISTING" ]; then echo "$EXISTING"; else echo "MANIFEST_UNKNOWN" >&2; exit 1; fi ;;
  push) echo "$3@sha256:aaaa" ;;
esac
`)

			text, exit := g.run([]string{"EXISTING=" + c.existing, "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot"},
				"push-images.sh", images, "ghcr.io/example", c.login, commit, identity)

			wantNaming(t, "push-images.sh", text, exit, c.exit, c.naming...)
			if pushed := strings.Contains(g.calls(), "push "); pushed != c.pushed {
				t.Errorf("crane push ran = %v; want %v\n%s", pushed, c.pushed, g.calls())
			}
			verify := "cosign verify --certificate-identity " + identity + " --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/example/app@sha256:bbbb"
			if verified := strings.Contains(g.calls(), verify); verified != c.verified {
				t.Errorf("the existing digest's signature was checked = %v; want %v\n%s", verified, c.verified, g.calls())
			}
			if c.pushed && !strings.Contains(g.calls(), "ghcr.io/example/app:"+commit) {
				t.Errorf("crane calls do not push ghcr.io/example/app tagged with the full commit:\n%s", g.calls())
			}
		})
	}
}

func mustVersion(t *testing.T, name string) string {
	t.Helper()
	v, _, _ := pinnedTool(t, name)
	return v
}

func TestSignImages_SignsEachDigestAndFailsOnASignatureThatDoesNotVerify(t *testing.T) {
	const identity = "https://github.com/mitstack-eu/block-kit/.github/workflows/ci-go.yml@refs/heads/main"
	digests, _ := json.Marshal(map[string]string{"app": "ghcr.io/example/app@sha256:aaaa"})
	for _, c := range []struct {
		name, verifyExit string
		exit             int
	}{{"a signature that verifies passes", "0", 0}, {"a signature that does not verify fails", "1", 1}} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"cosign"})
			writeFile(t, filepath.Join(g.cache, "block-kit", "cosign-"+mustVersion(t, "cosign"), "cosign"),
				"#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != verify ] || exit "+c.verifyExit+"\n")

			text, exit := g.run(nil, "sign-images.sh", string(digests), identity)

			wantNaming(t, "sign-images.sh", text, exit, c.exit)
			calls := g.calls()
			if !strings.Contains(calls, "sign --yes ghcr.io/example/app@sha256:aaaa") {
				t.Errorf("cosign calls do not sign the digest:\n%s", calls)
			}
			if !strings.Contains(calls, "--certificate-identity "+identity) || !strings.Contains(calls, "--certificate-oidc-issuer https://token.actions.githubusercontent.com") {
				t.Errorf("cosign calls do not verify the identity and issuer:\n%s", calls)
			}
		})
	}
}

func TestTagImage_TagsAPushedDigestOnlyOnceItsSignatureVerifiesAsTheTemplates(t *testing.T) {
	const identity = "https://github.com/mitstack-eu/block-kit/.github/workflows/ci-go.yml@refs/heads/main"
	digests, _ := json.Marshal(map[string]string{"block-kit-tools": "ghcr.io/example/block-kit-tools@sha256:aaaa"})
	cases := []struct {
		name, image, verifyExit, login string
		exit                           int
		naming                         []string
		tagged                         bool
	}{
		{name: "a verified digest is tagged and its reference handed on", image: "block-kit-tools", verifyExit: "0", login: "github-packages", exit: 0,
			naming: []string{"ghcr.io/example/block-kit-tools:v1.2.3@sha256:aaaa"}, tagged: true},
		{name: "a digest whose signature does not verify is never tagged", image: "block-kit-tools", verifyExit: "1", login: "github-packages", exit: 1,
			naming: []string{"ghcr.io/example/block-kit-tools@sha256:aaaa"}},
		{name: "an image the template did not push is refused", image: "other", verifyExit: "0", login: "github-packages", exit: 1, naming: []string{"other"}},
		{name: "an unlisted login method is refused", image: "block-kit-tools", verifyExit: "0", login: "password", exit: 2, naming: []string{"password"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"cosign", "crane"})
			writeFile(t, filepath.Join(g.cache, "block-kit", "cosign-"+mustVersion(t, "cosign"), "cosign"),
				"#!/usr/bin/env bash\nprintf 'cosign %s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != verify ] || exit "+c.verifyExit+"\n")
			writeFile(t, filepath.Join(g.cache, "block-kit", "crane-"+mustVersion(t, "crane"), "crane"),
				"#!/usr/bin/env bash\nprintf 'crane %s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != auth ] || cat >/dev/null\n")
			output := filepath.Join(t.TempDir(), "output")
			writeFile(t, output, "")

			text, exit := g.run([]string{"GITHUB_OUTPUT=" + output, "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot"},
				"tag-image.sh", string(digests), c.image, "v1.2.3", identity, c.login)

			wantNaming(t, "tag-image.sh", text, exit, c.exit, c.naming...)
			calls := g.calls()
			if tagged := strings.Contains(calls, "crane tag ghcr.io/example/block-kit-tools@sha256:aaaa v1.2.3"); tagged != c.tagged {
				t.Errorf("crane tag ran = %v; want %v\n%s", tagged, c.tagged, calls)
			}
			if c.tagged {
				login, verify, tag := strings.Index(calls, "crane auth login"), strings.Index(calls, "cosign verify"), strings.Index(calls, "crane tag")
				if verify < 0 || verify > tag {
					t.Errorf("the signature was not verified before the tag:\n%s", calls)
				}
				if login < 0 || login > verify {
					t.Errorf("the registry login did not come before the signature check, which reads the registry:\n%s", calls)
				}
				if out := readLog(t, output); !strings.Contains(out, "ref=ghcr.io/example/block-kit-tools:v1.2.3@sha256:aaaa\n") {
					t.Errorf("GITHUB_OUTPUT = %q; want ref= the tagged reference named by digest", out)
				}
			}
		})
	}
}
