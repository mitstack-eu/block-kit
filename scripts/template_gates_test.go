package scripts_test

// The Go template's gate scripts run each pinned tool with flags no caller file can loosen, fail closed when a tool cannot run or reports nothing, and push or sign only what every gate passed.

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// stubTool logs its arguments and answers with the test's canned report and exit code, except that as docker it answers for an image's id unlogged: the one in $STUB_LOG/image.id, which docker tag moves, or sha256:built.
const stubTool = `#!/usr/bin/env bash
name=$(basename "$0")
[ "$name" != docker ] || name=docker-$1
if [ "$name $2 $3" = "docker-image inspect --format" ]; then cat "$STUB_LOG/image.id" 2>/dev/null || echo sha256:built; exit 0; fi
[ "$name" != docker-tag ] || echo sha256:moved > "$STUB_LOG/image.id"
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

// newGateRun puts a stub of each named tool where the pinned-tool cache or PATH holds it, with a sha256sum that passes every --check and otherwise hashes for real.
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
	writeFile(t, filepath.Join(g.bin, "sha256sum"), hashingSha256sum(t))
	g.env = []string{"PATH=" + g.bin + ":" + os.Getenv("PATH"), "XDG_CACHE_HOME=" + g.cache, "STUB_LOG=" + g.log}
	return g
}

func (g *gateRun) answer(name, report string, exit string) {
	g.t.Helper()
	writeFile(g.t, filepath.Join(g.log, name+".report"), report)
	writeFile(g.t, filepath.Join(g.log, name+".exit"), exit)
}

// scannerStub stands in for one source scanner, which runs through docker or as a pinned binary, and returns its log's name.
func scannerStub(t *testing.T, repo, stub, report, exit string) (g *gateRun, log string) {
	t.Helper()
	if stub == "docker" {
		g, log = newGateRun(t, repo, nil, stub), "docker-run"
	} else {
		g, log = newGateRun(t, repo, []string{stub}), stub
	}
	g.answer(log, report, exit)
	return g, log
}

func (g *gateRun) stub(name, script string) {
	g.t.Helper()
	writeFile(g.t, filepath.Join(g.cache, "block-kit", name+"-"+mustVersion(g.t, name), name), script)
}

func (g *gateRun) args(name string) []string {
	return strings.Split(strings.TrimSpace(readLog(g.t, filepath.Join(g.log, name+".args"))), "\n")
}

func (g *gateRun) calls() string { return readLog(g.t, filepath.Join(g.log, "calls")) }

func (g *gateRun) run(env []string, args ...string) (string, int) {
	g.t.Helper()
	return runBash(g.t, append(slices.Clone(g.env), env...), args...)
}

func digestOf(content string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(content)))
}

// storedDigests holds, per image name, the digest of each stored file, keyed image and sbom.
type storedDigests map[string]map[string]string

func (d storedDigests) json() string {
	raw, _ := json.Marshal(d)
	return string(raw)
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

// watchJudge gives the run a temporary folder holding a file that is not the run's to delete, and returns a check that only this file is left and securitygate was built wantBuilds times.
func (g *gateRun) watchJudge() (check func(wantBuilds int)) {
	g.t.Helper()
	real, err := exec.LookPath("go")
	if err != nil {
		g.t.Fatal(err)
	}
	writeFile(g.t, filepath.Join(g.bin, "go"), "#!/usr/bin/env bash\ncase \"$*\" in *' build '*/securitygate) echo build >> \"$STUB_LOG/builds\" ;; esac\nexec "+real+" \"$@\"\n")
	temp := g.t.TempDir()
	kept := filepath.Join(temp, "another-run")
	writeFile(g.t, kept, "")
	g.env = append(g.env, "TMPDIR="+temp)
	return func(wantBuilds int) {
		g.t.Helper()
		if builds := strings.Count(readLog(g.t, filepath.Join(g.log, "builds")), "build"); builds != wantBuilds {
			g.t.Errorf("the run built securitygate %d times; want %d", builds, wantBuilds)
		}
		if left, err := filepath.Glob(filepath.Join(temp, "*")); err != nil || !slices.Equal(left, []string{kept}) {
			g.t.Errorf("the run's temporary folder holds %q (%v); want %q alone", left, err, kept)
		}
	}
}

func TestSecuritygate_IsBuiltOnceAndLeavesNoFolderHoweverTheScriptEnds(t *testing.T) {
	const call, answer = "securitygate exceptions -file exceptions.yaml\n", "ok: exceptions.yaml holds 0 valid exception(s)\n"
	const cleanup = "trap 'echo the caller cleaned up' EXIT\n"
	for _, c := range []struct {
		name, script string
		exit, builds int
		want         string
	}{
		{"a script that succeeds after a call", call, 0, 1, answer},
		{"a script that fails after a call keeps its exit code", call + "exit 1", 1, 1, answer},
		{"a script that calls it twice, then in a command substitution", call + call + "echo \"$(" + call + ")\"", 0, 1, answer + answer + answer},
		{"a caller that set its own exit cleanup before the call", cleanup + call, 0, 1, answer + "the caller cleaned up\n"},
		{"a caller that sets its own exit cleanup after the call", call + cleanup, 0, 1, answer + "the caller cleaned up\n"},
		{"a script that never calls it builds and deletes nothing", "echo done", 0, 0, "done\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", nil)
			check := g.watchJudge()
			writeFile(t, filepath.Join(g.log, "exceptions.yaml"), "exceptions:\n")

			text, exit := g.run(nil, "-c", ". ./template-lib.sh && cd \"$STUB_LOG\"\n"+c.script)

			if exit != c.exit || text != c.want {
				t.Errorf("the script exited %d printing %q; want %d printing %q", exit, text, c.exit, c.want)
			}
			check(c.builds)
		})
	}
}

func TestSecuritygate_ThatDoesNotBuildExitsTwoAndDeletesOnlyItsOwnFolder(t *testing.T) {
	kit, here := t.TempDir(), t.TempDir()
	for _, script := range []string{"template-lib.sh", "pinned-tool.sh"} {
		writeFile(t, filepath.Join(kit, "scripts", script), readFile(t, script))
	}
	writeFile(t, filepath.Join(kit, "go.mod"), "module example.com/kit\n\ngo 1.26\n")
	writeFile(t, filepath.Join(kit, "security/securitygate/main.go"), "package main\n\nfunc main() { undefinedJudge() }\n")
	writeFile(t, filepath.Join(here, "kept"), "")
	g := newGateRun(t, "", nil)
	check := g.watchJudge()

	text, exit := g.run(nil, "-c", `cd "$1" && . "$2/scripts/template-lib.sh" && securitygate exceptions`, "script", here, kit)

	wantNaming(t, "securitygate", text, exit, 2, "undefined: undefinedJudge", "securitygate could not be built from "+kit)
	check(1)
	for _, path := range []string{filepath.Join(here, "kept"), filepath.Join(kit, "scripts/template-lib.sh"), filepath.Join(kit, "security/securitygate/main.go")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the failed build deleted a file outside the temporary folder: %v", err)
		}
	}
}

// The directive is split so the kit's own source holds none for its silencer check to refuse.
const nolint = "/" + "/nolint"

func TestRefuseSilencers_FailsAFileThatWouldSilenceAScanAndAnInvalidException(t *testing.T) {
	judgeRepos(t, "refuse-silencers.sh", []repoCase{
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
		{name: "a nolint directive in Go code fails, naming the file, since golangci-lint drops the finding it marks", repo: []change{
			writes("handler/run.go", "package handler\n\nfunc run() { close() } "+nolint+":errcheck\n"), writes("cmd/main.go", "package main\n\n// "+nolint[2:]+"\nfunc main() {}\n")},
			exit: 1, naming: []string{"handler/run.go", "cmd/main.go", "nolint"}},
		{name: "the word nolint in prose passes", repo: []change{writes("main.go", "package main\n\n// The template refuses each nolint directive.\nfunc main() {}\n"),
			writes("README.md", "Never write "+nolint+".\n")}},
		{name: "an expired exception fails, naming it", repo: []change{writes("security/exceptions.yaml",
			"exceptions:\n  - rule: trivy:CVE-2026-1\n    object: stdlib@v1.26.0\n    reason: r\n    proof: https://example.com/1\n    expires: 2026-01-01\n")},
			exit: 1, naming: []string{"trivy:CVE-2026-1", "expired"}},
	})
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
		{"osv-scanner", "osv-scanner", `{"results":[{"source":{"path":"go.mod"},"packages":[]}]}`, []string{"--recursive", "--format", "json", "--all-packages", "--no-ignore", "--no-call-analysis=go"}},
		{"zizmor", "zizmor", `[]`, []string{"--no-ignores", "--strict-collection", "--offline", "--format", "json", "--no-exit-codes"}},
		{"trivy-config", "trivy", `{"Results":[{"Target":"Dockerfile","Class":"config","Misconfigurations":[]}]}`, []string{"config", "--include-non-failures", "--format", "json", "--skip-dirs", "**/testdata", "**/tests"}},
		{"semgrep", "docker", `{"results":[],"paths":{"scanned":["main.go","run.sh"]},"errors":[]}`, []string{"--disable-nosem", "--metrics=off", "--json", "/kit/security/semgrep/go", "/kit/security/semgrep/shell"}},
	}
	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			g, log := scannerStub(t, repo, c.stub, c.report, "0")
			check := g.watchJudge()

			text, exit := g.run(nil, "scan-source.sh", c.tool, repo, t.TempDir())

			wantNaming(t, "scan-source.sh "+c.tool, text, exit, 0)
			check(1)
			args := g.args(log)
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
			if calls := g.calls(); c.tool == "zizmor" && (!strings.Contains(calls, "/security/zizmor-config.yml ") || strings.Contains(calls, "--no-config")) {
				t.Errorf("zizmor calls:\n%s\nwant the kit's security/zizmor-config.yml, so no zizmor.yml in the repository applies", calls)
			}
			if c.tool == "trivy-config" {
				for _, flag := range []string{"--config", "--ignorefile"} {
					if !emptyFlag(args, flag) {
						t.Errorf("trivy config args %q; want %s \"\", so no file where it runs is read", args, flag)
					}
				}
			}
		})
	}
}

// The real zizmor runs here, since only it decides which files it reads.
func TestScanSource_ZizmorJudgesEachFileItReadsAndPassesARepositoryHoldingNone(t *testing.T) {
	const clean = "name: ci\non: push\npermissions: {}\njobs:\n  a:\n    name: a\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n"
	const action = "name: a\ndescription: a\nruns:\n  using: composite\n  steps:\n    - uses: actions/setup-go@v5\n"
	unpinned := strings.Replace(clean, "run: echo", "uses: actions/setup-go@v5", 1)
	calling := func(ref string) change {
		return writes(".github/workflows/call.yml", "name: call\non: push\npermissions: {}\njobs:\n  a:\n    uses: "+ref+"\n")
	}
	const publish = "mitstack-eu/block-kit/.github/workflows/publish-block.yml@"
	excepting := func(object string) string {
		return "exceptions:\n  - rule: zizmor:unpinned-uses\n    object: " + object +
			"\n    reason: a test exception\n    proof: https://example.com/proof\n    expires: 2099-01-01\n"
	}
	for _, c := range []repoCase{
		{"only Go code", []change{writes("main.go", "package main\n")}, 0, []string{"0 finding(s)"}},
		{"a workflow template in a folder", []change{writes("new/.github/workflows/ci.yml", unpinned)}, 0, []string{"0 finding(s)"}},
		{"a nested action", []change{writes("setup/action.yml", action)}, 1, []string{"unpinned-uses", "setup/action.yml"}},
		{"a workflow .gitignore hides beside a clean one", []change{writes(".github/workflows/ci.yml", clean), writes(".github/workflows/hidden.yml", unpinned),
			writes(".gitignore", "hidden.yml\n")}, 1, []string{"unpinned-uses", "hidden.yml"}},
		{"a workflow it cannot read beside a clean one", []change{writes(".github/workflows/ci.yml", clean), writes(".github/workflows/odd.yml", "on: push\njobs: {a: {extra: 1}}\n")},
			2, []string{"odd.yml", "'extra' was unexpected"}},
		{"a call to block-kit at a release tag passes", []change{calling(publish + "v0.101.0")}, 0, []string{"0 finding(s)"}},
		{"a call to block-kit at a commit passes", []change{calling(publish + "ba3203ddab5873043bc05b8dd4cd9bf5ed869780")}, 0, []string{"0 finding(s)"}},
		{"a call to block-kit at a branch is refused", []change{calling(publish + "main")}, 1, []string{"unpinned-uses", "call.yml"}},
		{"a call to block-kit at a tag-shaped ref with a suffix is refused", []change{calling(publish + "v0.101.0-next")}, 1, []string{"unpinned-uses", "call.yml"}},
		{"a call to another mitstack-eu repository at a tag is refused", []change{calling("mitstack-eu/plain-delivery/.github/workflows/ci.yml@v0.2.2")}, 1, []string{"unpinned-uses", "call.yml"}},
		{"another owner's action at a tag beside a block-kit tag is refused with its other findings", []change{calling(publish + "v0.101.0"),
			writes(".github/workflows/ci.yml", strings.Replace(clean, "run: echo", "uses: actions/checkout@v4", 1))}, 1, []string{"unpinned-uses", "artipacked", "ci.yml"}},
		{"a caller's own zizmor config turning the rule off is not read", []change{writes(".github/workflows/ci.yml", unpinned),
			writes(".github/zizmor.yml", "rules:\n  unpinned-uses:\n    disable: true\n")}, 1, []string{"unpinned-uses", "ci.yml"}},
		{"a finding the repository excepts on its own path passes", []change{writes(".github/workflows/ci.yml", unpinned),
			writes("security/exceptions.yaml", excepting(".github/workflows/ci.yml"))}, 0, []string{"1 finding(s), none stopping the run"}},
		{"an exception on another path leaves the finding stopping the run", []change{writes(".github/workflows/ci.yml", unpinned),
			writes("security/exceptions.yaml", excepting(".github/workflows/other.yml"))}, 1, []string{"unpinned-uses on .github/workflows/ci.yml"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, c.repo...)

			text, exit := runBash(t, nil, "scan-source.sh", "zizmor", repo, t.TempDir())

			wantNaming(t, "scan-source.sh zizmor", text, exit, c.exit, c.naming...)
		})
	}
}

func TestScanSource_StopsWhenZizmorCollectedNothingThoughAFileItReadsIsTracked(t *testing.T) {
	for _, path := range []string{".github/workflows/é.yaml", "setup/action.yaml", ".github/dependabot.yml", ".pre-commit-config.yaml", ".pre-commit-hooks.yaml"} {
		repo, _ := gitRepo(t, writes(path, "on: push\n"))
		g, _ := scannerStub(t, repo, "zizmor", "", "3")

		text, exit := g.run(nil, "scan-source.sh", "zizmor", repo, t.TempDir())

		wantNaming(t, "scan-source.sh zizmor over "+path, text, exit, 2, "exit 3")
	}
}

func TestScanSource_StopsWhenZizmorsSecondRunCollectedNothingOrAReportHoldsTwoDocuments(t *testing.T) {
	for _, c := range []struct{ name, first, second string }{
		{"the second run collected nothing", "printf '[{\"ident\":\"unpinned-uses\"}]'", "exit 3"},
		{"the first report holds two documents", "printf '[] []'", "printf '[]'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, writes("main.go", "package main\n"))
			g := newGateRun(t, repo, []string{"zizmor"})
			g.stub("zizmor", "#!/usr/bin/env bash\ncase \"$*\" in *zizmor-kit-refs.yml*) "+c.second+" ;; *) "+c.first+" ;; esac\n")

			text, exit := g.run(nil, "scan-source.sh", "zizmor", repo, t.TempDir())

			wantNaming(t, "scan-source.sh zizmor", text, exit, 2, "zizmor")
		})
	}
}

// emptyFlag reports whether flag is passed with an empty value, which turns off a file Trivy would otherwise read from where it runs.
func emptyFlag(args []string, flag string) bool {
	i := slices.Index(args, flag)
	return i >= 0 && i+1 < len(args) && args[i+1] == ""
}

func TestScanSource_JudgesAScannerByItsExitItsReportAndWhatItRead(t *testing.T) {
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
		{"semgrep reading nothing where files exist", "semgrep", "docker", `{"results":[],"paths":{"scanned":[]},"errors":[]}`, "0", 2, []string{"zero"}},
		{"osv-scanner exiting 1 is judged by its report, naming the advisory and module", "osv-scanner", "osv-scanner", vulnerable, "1", 1, []string{"osv:GO-2026-7 on golang.org/x/text@0.2.0"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, _ := scannerStub(t, repo, c.stub, c.report, c.exit)

			text, exit := g.run(nil, "scan-source.sh", c.tool, repo, t.TempDir())

			wantNaming(t, "scan-source.sh "+c.tool, text, exit, c.wantExit, c.naming...)
		})
	}
}

func TestScanSource_FailsARepositoryGitCannotList(t *testing.T) {
	notRepo := t.TempDir()
	writeFile(t, filepath.Join(notRepo, "main.go"), "package main\n")
	g := newGateRun(t, notRepo, []string{"zizmor"}, "docker")
	g.answer("docker-run", `{"results":[],"paths":{"scanned":[]},"errors":[]}`, "0")
	g.answer("zizmor", "", "3")

	for _, tool := range []string{"semgrep", "zizmor"} {
		text, exit := g.run(nil, "scan-source.sh", tool, notRepo, t.TempDir())

		wantNaming(t, "scan-source.sh "+tool, text, exit, 2, "cannot list")
	}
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

func newBuildRun(t *testing.T, extra ...change) *gateRun {
	t.Helper()
	repo, _ := gitRepo(t, append(goModule("", "example.com/m"), extra...)...)
	g := newGateRun(t, repo, []string{"golangci-lint"})
	g.answer("golangci-lint", "", "0")
	return g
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
			if findings := readLog(t, filepath.Join(out, "app.trivy-image.findings.json")); strings.Contains(findings, `"image": "app"`) != (c.wantExit == 0) {
				t.Errorf("findings file =\n%s\nwant one naming the image app only when the scan ended cleanly", findings)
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
	g.stub("cosign", "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n")

	text, exit := g.run(nil, "sign-images.sh", string(digests), "https://github.com/example/app/.github/workflows/ci.yml@refs/heads/main")

	wantNaming(t, "sign-images.sh", text, exit, 1, "worker", "ghcr.io/example/worker:latest")
}

// savedImage is what stubTool and dockerStub write as a saved image's tarball.
const savedImage = "image\n"

const fixableImage = `{"Results":[{"Target":"app","Class":"lang-pkgs","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"}]}]}`

func TestImageGates_BuildsOrTakesTheImageScansOncePassesTheExtraCheckAndSavesOnlyAPassingImageToPush(t *testing.T) {
	const app, prebuilt, clean, sbom = `{"name":"app","dockerfile":"Dockerfile","context":"."}`, `{"name":"app","image":"app:c0ffee"}`, `{"Results":[]}`, `{"bomFormat":"CycloneDX","components":[]}`
	cases := []struct {
		name, spec, report, sbom, check, scanned string
		exit                                     int
		naming                                   []string
		saved, noID                              bool
	}{
		{name: "a clean image with a passing extra check is saved with its SBOM", spec: app, report: clean, sbom: sbom,
			check: "#!/bin/sh\necho checked \"$1\"\n", naming: []string{"checked block-kit-ci/app:", digestOf(savedImage)}, saved: true, scanned: "block-kit-ci/app:"},
		{name: "an extra check that points the image's name at another image fails the gate, and nothing is saved", spec: app, report: clean, sbom: sbom,
			check: "#!/bin/sh\ndocker tag other:latest \"$1\"\n", exit: 1, naming: []string{"sha256:built", "sha256:moved", "FAIL: app failed the image gates"}, scanned: "block-kit-ci/app:"},
		{name: "an image whose id cannot be read fails the gate, and nothing is saved", spec: app, report: clean, sbom: sbom, noID: true, exit: 1,
			naming: []string{"FAIL: app failed the image gates"}, scanned: "block-kit-ci/app:"},
		{name: "an extra check that changes the SBOM and leaves a read-only record leaves the digest of the one the scan wrote", spec: app, report: clean, sbom: sbom,
			check: "#!/bin/sh\necho changed > \"$OUT/app.cdx.json\"\necho '{}' > \"$OUT/app.stored-digests.json\"\nchmod 444 \"$OUT/app.stored-digests.json\"\n", saved: true, scanned: "block-kit-ci/app:"},
		{name: "a fixable vulnerability fails the image gate, naming the image", spec: app, report: fixableImage, sbom: `{"bomFormat":"CycloneDX"}`, exit: 1,
			naming: []string{"CVE-2026-1", "FAIL: app failed the image gates"}, scanned: "block-kit-ci/app:"},
		{name: "an extra check exiting non-zero fails the gate", spec: app, report: clean, sbom: `{"bomFormat":"CycloneDX"}`,
			check: "#!/bin/sh\necho pods refuse it\nexit 4\n", exit: 1, naming: []string{"extra check", "pods refuse it", "FAIL: app failed the image gates"}, scanned: "block-kit-ci/app:"},
		{name: "an empty SBOM fails the gate", spec: app, report: clean, exit: 1, naming: []string{"SBOM", "FAIL: app failed the image gates"}, scanned: "block-kit-ci/app:"},
		{name: "a prebuilt clean image is scanned where it stands and saved", spec: prebuilt, report: clean, sbom: sbom, naming: []string{"ok: app passed every image gate"}, saved: true, scanned: "app:c0ffee"},
		{name: "a clean image marked push false passes its gates, is not saved and records its SBOM's digest alone", spec: strings.Replace(app, "}", `,"push":false}`, 1), report: clean, sbom: sbom,
			naming: []string{"ok: app passed every image gate"}, scanned: "block-kit-ci/app:"},
		{name: "a push key that is no boolean is refused before any build", spec: `{"name":"app","image":"app:c0ffee","push":"no"}`, exit: 2, naming: []string{"push"}},
		{name: "a prebuilt image reference starting with a dash is refused before any scan", spec: `{"name":"app","image":"-v"}`, exit: 2, naming: []string{"-v"}},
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
			env := []string{"OUT=" + out}
			if c.noID {
				writeFile(t, filepath.Join(g.log, "image.id"), "")
			}
			if c.check != "" {
				env = append(env, "EXTRA_CHECK=ci/check.sh")
			}

			text, exit := g.run(env, "image-gates.sh", repo, c.spec, out)

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			build := g.args("docker-build")
			if wantBuild := strings.HasPrefix(c.scanned, "block-kit-ci/"); slices.Contains(build, "--load") != wantBuild || slices.Contains(build, "--push") {
				t.Errorf("docker build args = %q; want --load and no --push where the description names a Dockerfile, and no build otherwise", build)
			}
			scans := slices.DeleteFunc(strings.Split(g.calls(), "\n"), func(l string) bool { return !strings.HasPrefix(l, "image --config") })
			if strings.Count(g.calls(), "image ") != len(scans) || c.scanned == "" && len(scans) != 0 || c.scanned != "" && (len(scans) != 1 || !strings.HasPrefix(scans[0][strings.LastIndex(scans[0], " ")+1:], c.scanned)) {
				t.Errorf("trivy image calls = %q; want one pass over %q, or none for a refused description", scans, c.scanned)
			}
			if c.report != "" && !strings.Contains(g.calls(), "--scanners vuln,license,secret") {
				t.Errorf("trivy calls:\n%s\nwant --scanners vuln,license,secret in one pass", g.calls())
			}
			if _, err := os.Stat(filepath.Join(out, "app.tar")); (err == nil) != c.saved {
				t.Errorf("image tarball saved = %v; want %v", err == nil, c.saved)
			}
			want := map[bool]string{true: storedDigests{"app": {"sbom": digestOf(c.sbom)}}.json()}[c.scanned != ""]
			if c.saved {
				want = storedDigests{"app": {"image": digestOf(savedImage), "sbom": digestOf(c.sbom)}}.json()
			}
			if got := strings.TrimSpace(readLog(t, filepath.Join(out, "app.stored-digests.json"))); got != want {
				t.Errorf("app.stored-digests.json = %q; want %q, the digest of each file the gate stored", got, want)
			}
		})
	}
}

// craneStub is a registry whose tag names EXISTING or is refused with UNREAD, and which refuses an anonymous reader with BEFORE ahead of a push and AFTER once it is done.
const craneStub = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/calls"
case "$1" in
  auth) cat >/dev/null ;;
  digest) if [ "$2" = --tarball ]; then echo sha256:aaaa; elif [ -n "$EXISTING" ]; then echo "$EXISTING"; else echo "${UNREAD:-MANIFEST_UNKNOWN}" >&2; exit 1; fi ;;
  push) echo "$3@sha256:aaaa" ;;
  ls|manifest)
    if [ -z "${DOCKER_CONFIG:-}" ] || [ -n "$(ls -A "$DOCKER_CONFIG" 2>/dev/null)" ]; then echo "read with credentials" >&2; exit 3; fi
    refusal=$BEFORE; [ "$1" = ls ] || refusal=$AFTER
    [ -z "$refusal" ] || { echo "$refusal" >&2; exit 1; } ;;
esac
`

// certificateStub verifies an image signed by a run of the repository and commit SIGNER names, and as cosign does compares each only when a flag asks for it.
const certificateStub = `#!/usr/bin/env bash
printf 'cosign %s\n' "$*" >> "$STUB_LOG/calls"
[ -n "$SIGNER" ] || exit 1
while [ $# -gt 0 ]; do
  case "$1" in
    --certificate-github-workflow-repository) [ "$2" = "${SIGNER% *}" ] || exit 1 ;;
    --certificate-github-workflow-sha) [ "$2" = "${SIGNER#* }" ] || exit 1 ;;
  esac
  shift
done
`

func TestPushImages_PushesByCommitTagAndReusesATagOnlyThisCommitsOwnRunSigned(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const identity = "https://github.com/example/app/.github/workflows/ci-go.yml@refs/heads/main"
	const ours, otherRepository, otherCommit = "example/app " + commit, "example/other " + commit, "example/app fedcba9876543210fedcba9876543210fedcba98"
	cases := []struct {
		name, login, existing, unread, signer, runAt string
		exit                                         int
		naming                                       []string
		pushed, verified                             bool
	}{
		{name: "an image of a commit the run did not start at is replaced, since its certificate names no built commit", login: "github-packages", existing: "sha256:bbbb", signer: otherCommit, runAt: "fedcba9876543210fedcba9876543210fedcba98", naming: []string{`"app":"ghcr.io/example/app@sha256:aaaa"`, "sha256:bbbb"}, pushed: true},
		{name: "a new tag is pushed and its digest reported", login: "github-packages", unread: "MANIFEST_UNKNOWN", naming: []string{`"app"`, "sha256:aaaa"}, pushed: true},
		{name: "a repository the registry answers NOT_FOUND for is pushed to", login: "github-packages", unread: "NOT_FOUND: repository example/app not found", naming: []string{"sha256:aaaa"}, pushed: true},
		{name: "a tag whose read fails on an address holding 404 pushes nothing", login: "github-packages", unread: "dial tcp 192.0.2.1:4040: timeout", exit: 1, naming: []string{"cannot be read", "timeout"}},
		{name: "a tag already naming the same digest pushes nothing and reports it", login: "github-packages", existing: "sha256:aaaa", naming: []string{"sha256:aaaa"}},
		{name: "a re-run reuses the digest this commit's own run signed, and pushes nothing", login: "github-packages", existing: "sha256:bbbb", signer: ours, naming: []string{`"app":"ghcr.io/example/app@sha256:bbbb"`, "reused"}, verified: true},
		{name: "a re-run on ECR reuses it too", login: "ecr", existing: "sha256:bbbb", signer: ours, naming: []string{`"app":"ghcr.io/example/app@sha256:bbbb"`, "reused"}, verified: true},
		{name: "an image another repository signed is replaced", login: "github-packages", existing: "sha256:bbbb", signer: otherRepository, naming: []string{`"app":"ghcr.io/example/app@sha256:aaaa"`, "sha256:bbbb"}, pushed: true, verified: true},
		{name: "an image another commit signed is replaced", login: "github-packages", existing: "sha256:bbbb", signer: otherCommit, naming: []string{`"app":"ghcr.io/example/app@sha256:aaaa"`, "sha256:bbbb"}, pushed: true, verified: true},
		{name: "an unsigned image is replaced", login: "github-packages", existing: "sha256:bbbb", naming: []string{`"app":"ghcr.io/example/app@sha256:aaaa"`, "sha256:bbbb"}, pushed: true, verified: true},
		{name: "an image another repository signed stops the run on ECR", login: "ecr", existing: "sha256:bbbb", signer: otherRepository, exit: 1, naming: []string{"sha256:bbbb", "cannot be replaced"}, verified: true},
		{name: "an image another commit signed stops the run on ECR", login: "ecr", existing: "sha256:bbbb", signer: otherCommit, exit: 1, naming: []string{"sha256:bbbb", "cannot be replaced"}, verified: true},
		{name: "an unlisted login method is refused before any push", login: "docker-hub-password", exit: 2, naming: []string{"docker-hub-password", "github-packages", "ecr"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			images := t.TempDir()
			writeFile(t, filepath.Join(images, "app.tar"), "image")
			g := newGateRun(t, "", []string{"crane", "cosign"}, "aws")
			g.answer("aws", "password", "0")
			g.stub("cosign", certificateStub)
			g.stub("crane", craneStub)

			text, exit := g.run([]string{"EXISTING=" + c.existing, "UNREAD=" + c.unread, "SIGNER=" + c.signer, "GITHUB_REPOSITORY=example/app", "GITHUB_SHA=" + cmp.Or(c.runAt, commit), "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot", "STORED_DIGESTS=" + storedDigests{"app": {"image": digestOf("image")}}.json()},
				"push-images.sh", images, "ghcr.io/example", c.login, commit, identity)

			wantNaming(t, "push-images.sh", text, exit, c.exit, c.naming...)
			if pushed := strings.Contains(g.calls(), "push "); pushed != c.pushed {
				t.Errorf("crane push ran = %v; want %v\n%s", pushed, c.pushed, g.calls())
			}
			verify := "cosign verify --certificate-identity " + identity + " --certificate-oidc-issuer https://token.actions.githubusercontent.com --certificate-github-workflow-repository example/app --certificate-github-workflow-sha " + commit + " ghcr.io/example/app@sha256:bbbb"
			if verified := strings.Contains(g.calls(), verify); verified != c.verified {
				t.Errorf("the existing digest's signature was checked = %v; want %v\n%s", verified, c.verified, g.calls())
			}
			if c.pushed && !strings.Contains(g.calls(), "ghcr.io/example/app:"+commit) {
				t.Errorf("crane calls do not push ghcr.io/example/app tagged with the full commit:\n%s", g.calls())
			}
		})
	}
}

func TestPushImages_PushesNothingUnlessEveryTarballHasTheDigestTheImageJobReported(t *testing.T) {
	const app, worker = "the app image", "the worker image"
	appImage, workerImage := map[string]string{"image": digestOf(app)}, map[string]string{"image": digestOf(worker)}
	cases := []struct {
		name, reported string
		exit, pushes   int
		naming         []string
	}{
		{"two images stored as the image job reported are both pushed", storedDigests{"app": appImage, "worker": workerImage}.json(), 0, 2, []string{digestOf(app), digestOf(worker)}},
		{"an image marked push false reports its SBOM's digest alone, and the others are pushed", storedDigests{"app": appImage, "worker": workerImage, "tool": {"sbom": digestOf("sbom")}}.json(), 0, 2, nil},
		{"one of two stored tarballs changed after the image job, so neither is pushed",
			storedDigests{"app": appImage, "worker": {"image": digestOf("the scanned image")}}.json(), 1, 0, []string{"FAIL: worker", digestOf(worker), digestOf("the scanned image")}},
		{"a stored tarball with no reported digest pushes nothing", storedDigests{"app": appImage}.json(), 1, 0, []string{"FAIL: worker", digestOf(worker)}},
		{"a reported digest with no stored tarball pushes nothing", storedDigests{"app": appImage, "worker": workerImage, "gone": {"image": digestOf("gone")}}.json(), 1, 0, []string{"FAIL: gone", digestOf("gone")}},
		{"an empty output pushes nothing", "", 1, 0, []string{"FAIL: app", "FAIL: worker"}},
		{"an output that is no JSON object pushes nothing", `"app"`, 1, 0, []string{"FAIL: app", "FAIL: worker"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			images := t.TempDir()
			writeFile(t, filepath.Join(images, "app.tar"), app)
			writeFile(t, filepath.Join(images, "worker.tar"), worker)
			g := newGateRun(t, "", []string{"crane", "cosign"})
			g.stub("crane", craneStub)

			text, exit := g.run([]string{"STORED_DIGESTS=" + c.reported, "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot"},
				"push-images.sh", images, "ghcr.io/example", "github-packages", "c0ffee", "https://github.com/example/app/.github/workflows/ci-go.yml@refs/heads/main")

			wantNaming(t, "push-images.sh", text, exit, c.exit, c.naming...)
			if pushes := strings.Count("\n"+g.calls(), "\npush "); pushes != c.pushes {
				t.Errorf("crane pushed %d image(s); want %d\n%s", pushes, c.pushes, g.calls())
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
			g.stub("cosign", "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != verify ] || exit "+c.verifyExit+"\n")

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
		name, image, verifyExit, login, existing, unread string
		exit                                             int
		naming                                           []string
		tagged                                           bool
	}{
		{name: "a version already naming this digest passes", image: "block-kit-tools", verifyExit: "0", login: "github-packages", existing: "sha256:aaaa", naming: []string{"v1.2.3@sha256:aaaa"}, tagged: true},
		{name: "a version naming another digest is never moved on ghcr.io", image: "block-kit-tools", verifyExit: "0", login: "github-packages", existing: "sha256:bbbb", exit: 1,
			naming: []string{"ghcr.io/example/block-kit-tools:v1.2.3 already names sha256:bbbb"}},
		{name: "a version whose read fails is not tagged", image: "block-kit-tools", verifyExit: "0", login: "github-packages", unread: "status code 503", exit: 1, naming: []string{"cannot be read", "503"}},
		{name: "a version on ECR is tagged with no read, since the registry itself refuses to move it", image: "block-kit-tools", verifyExit: "0", login: "ecr", existing: "sha256:bbbb", tagged: true},
		{name: "a verified digest is tagged and its reference handed on", image: "block-kit-tools", verifyExit: "0", login: "github-packages", exit: 0,
			naming: []string{"ghcr.io/example/block-kit-tools:v1.2.3@sha256:aaaa"}, tagged: true},
		{name: "a digest whose signature does not verify is never tagged", image: "block-kit-tools", verifyExit: "1", login: "github-packages", exit: 1,
			naming: []string{"ghcr.io/example/block-kit-tools@sha256:aaaa"}},
		{name: "an image the template did not push is refused", image: "other", verifyExit: "0", login: "github-packages", exit: 1, naming: []string{"other"}},
		{name: "an unlisted login method is refused", image: "block-kit-tools", verifyExit: "0", login: "password", exit: 2, naming: []string{"password"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", []string{"cosign", "crane"}, "aws")
			g.answer("aws", "password", "0")
			g.stub("cosign", "#!/usr/bin/env bash\nprintf 'cosign %s\\n' \"$*\" >> \"$STUB_LOG/calls\"\n[ \"$1\" != verify ] || exit "+c.verifyExit+"\n")
			g.stub("crane", strings.Replace(craneStub, "'%s\\n'", "'crane %s\\n'", 1))
			output := filepath.Join(t.TempDir(), "output")
			writeFile(t, output, "")

			text, exit := g.run([]string{"GITHUB_OUTPUT=" + output, "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot", "EXISTING=" + c.existing, "UNREAD=" + c.unread},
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

// exchangeStub stands in for curl: it answers the run's identity request with an OIDC token and the checkout-token route with EXCHANGE_ANSWER, logging every call and header.
const exchangeStub = `#!/usr/bin/env bash
prev=""
for a; do
  case "$prev" in
    -H|--header) case "$a" in @*) cat "${a#@}" >> "$STUB_LOG/curl.headers" ;; *) printf '%s\n' "$a" >> "$STUB_LOG/curl.headers" ;; esac ;;
  esac
  prev=$a
done
printf '%s\n' "$*" >> "$STUB_LOG/curl.calls"
case "$*" in *id-token-request*) echo '{"value":"oidc-token"}'; exit 0 ;; esac
printf '%s' "$EXCHANGE_ANSWER"
exit "${EXCHANGE_EXIT:-0}"
`

// gitSpy logs the configuration git is handed through the environment, and the arguments of any env command, then runs the real git.
func gitSpy(t *testing.T, bin string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bin, "git"), "#!/usr/bin/env bash\nenv | grep '^GIT_CONFIG_\\(KEY\\|VALUE\\)' >> \"$STUB_LOG/git.env\" || true\nexec "+real+" \"$@\"\n")
	writeFile(t, filepath.Join(bin, "env"), "#!/bin/bash\nprintf '%s\\n' \"$*\" >> \"$STUB_LOG/env.args\"\nexec /usr/bin/env \"$@\"\n")
}

func TestFetchSource_ExchangesTheRunsIdentityForAReadOnlyTokenAndChecksOutTheNamedCommitWithNoStoredCredential(t *testing.T) {
	repo, shas := gitRepo(t, writes("main.go", "package main\n"), writes("README.md", "later\n"))
	server := t.TempDir()
	if err := os.MkdirAll(filepath.Join(server, "owner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repo, filepath.Join(server, "owner", "app")); err != nil {
		t.Fatal(err)
	}
	base := []string{
		"GITHUB_SERVER_URL=file://" + server,
		"ACTIONS_ID_TOKEN_REQUEST_URL=https://id.invalid/id-token-request?api-version=2.0",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN=request-token",
		"CHECKOUT_TOKEN_AUDIENCE=https://platform.invalid",
	}
	const route = "https://platform.invalid/checkout-token"
	cases := []struct {
		name, ref, url, answer, curlExit string
		exit                             int
		naming                           []string
	}{
		{"a named repository is checked out at the named commit with the exchanged token", shas[0], route, `{"token":"ghs-read-one"}`, "0", 0, nil},
		{"no checkout-token-url fails, naming the missing input", shas[0], "", `{"token":"ghs-read-one"}`, "0", 2, []string{"checkout-token-url"}},
		{"an exchange answering no token fails, naming the route", shas[0], route, `{"error":"denied"}`, "0", 1, []string{route}},
		{"an exchange the route refuses fails, naming the route and its reason", shas[0], route, `{"message":"repository not allowed"}`, "22", 1, []string{route, "repository not allowed"}},
		{"a checkout-token-url that is not https is refused before any identity is minted", shas[0], "http://platform.invalid/checkout-token", `{"token":"ghs-read-one"}`, "0", 2, []string{"http://platform.invalid/checkout-token", "https"}},
		{"a ref git would read as an option is refused before any token is asked for", "--upload-pack=touch owned", route, `{"token":"ghs-read-one"}`, "0", 2, []string{"--upload-pack=touch owned"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRun(t, "", nil)
			writeFile(t, filepath.Join(g.bin, "curl"), exchangeStub)
			gitSpy(t, g.bin)
			out, output := t.TempDir(), filepath.Join(t.TempDir(), "github-output")
			writeFile(t, output, "")
			env := append(slices.Clone(base), "CHECKOUT_TOKEN_URL="+c.url, "EXCHANGE_ANSWER="+c.answer, "EXCHANGE_EXIT="+c.curlExit, "GITHUB_OUTPUT="+output)

			text, exit := g.run(env, "fetch-source.sh", "owner/app", c.ref, out)

			wantNaming(t, "fetch-source.sh", text, exit, c.exit, c.naming...)
			calls := readLog(t, filepath.Join(g.log, "curl.calls"))
			if c.exit == 2 && calls != "" {
				t.Errorf("fetch-source.sh asked for a token though its arguments are refused:\n%s", calls)
			}
			if c.exit != 0 {
				if _, err := os.Stat(filepath.Join(out, "source.tar")); err == nil {
					t.Error("fetch-source.sh wrote source.tar though it fetched nothing")
				}
				return
			}
			tree := t.TempDir()
			if raw, err := exec.Command("tar", "-xf", filepath.Join(out, "source.tar"), "-C", tree).CombinedOutput(); err != nil {
				t.Fatalf("unpacking source.tar: %v\n%s", err, raw)
			}
			config := strings.ToLower(readFile(t, filepath.Join(tree, ".git", "config")))
			checkFields(t, "fetch-source.sh", "", []struct{ name, got, want string }{
				{"the identity is asked for the audience", fmt.Sprint(strings.Contains(calls, "id-token-request?api-version=2.0&audience=https%3A%2F%2Fplatform.invalid")), "true"},
				{"the exchange posts the repository and purpose to the route once", fmt.Sprint(strings.Contains(calls, `{"repo":"owner/app","purpose":"checkout"}`), strings.Contains(calls, c.url), strings.Count(calls, "-X POST")), "true true 1"},
				{"the exchange carries the OIDC token as its bearer", fmt.Sprint(strings.Contains(readLog(t, filepath.Join(g.log, "curl.headers")), "Bearer oidc-token")), "true"},
				{"git is handed the token as a header through its environment, and no env command's arguments carry it", fmt.Sprint(strings.Contains(readLog(t, filepath.Join(g.log, "git.env")), "basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs-read-one"))), strings.Contains(readLog(t, filepath.Join(g.log, "env.args")), "basic")), "true false"},
				{"the tree is at the named commit", git(t, tree, "rev-parse", "HEAD"), shas[0]},
				{"origin/HEAD is the default branch head the scans read", git(t, tree, "rev-parse", "origin/HEAD"), shas[1]},
				{"the tree stores no credential", fmt.Sprint(strings.Contains(config, "ghs-read-one"), strings.Contains(config, "extraheader")), "false false"},
				{"GITHUB_OUTPUT names the commit", fmt.Sprint(strings.Contains(readLog(t, output), "commit="+shas[0]+"\n")), "true"},
			})
		})
	}
}

// toolsModule is a module that pins a tool through the tool directive and holds no package of its own.
var toolsModule = writes("tools/go.mod", "module example.com/tools\n\ngo 1.26\n\ntool golang.org/x/text/cmd/gotext\n\nrequire golang.org/x/text v0.3.7 // indirect\n")

func TestBuildGo_PassesAModuleHoldingNoPackageAndLogsThatItHoldsNone(t *testing.T) {
	g := newBuildRun(t, toolsModule)

	text, exit := g.run(nil, "build-go.sh", g.repo, "50", t.TempDir())

	wantNaming(t, "build-go.sh", text, exit, 0, "example.com/tools holds no package")
}

func TestBuildGo_RunsTheTestsUnderTheRaceDetectorOnlyWhenAsked(t *testing.T) {
	raceOnly := writes("race_test.go", "//go:build race\n\npackage m\n\nimport \"testing\"\n\nfunc TestUnderTheRaceDetector(t *testing.T) { t.Fatal(\"built with the race detector\") }\n")
	for race, naming := range map[string][]string{"true": {"built with the race detector"}, "false": nil} {
		g := newBuildRun(t, raceOnly)

		text, exit := g.run([]string{"RACE=" + race}, "build-go.sh", g.repo, "0", t.TempDir())

		wantNaming(t, "build-go.sh with race "+race, text, exit, min(len(naming), 1), naming...)
	}
}

var coverageOutput = regexp.MustCompile(`(?m)^coverage=\d+\.\d$`)

func TestBuildGo_WritesTheJoinedCoverageAsAnOutputWhetherOrNotItMeetsTheFloor(t *testing.T) {
	var figures [2]string
	for i, floor := range []string{"0", "99"} {
		g := newBuildRun(t)
		output := filepath.Join(t.TempDir(), "github-output")
		writeFile(t, output, "")

		text, exit := g.run([]string{"GITHUB_OUTPUT=" + output}, "build-go.sh", g.repo, floor, t.TempDir())

		wantNaming(t, "build-go.sh -floor "+floor, text, exit, i)
		figures[i] = coverageOutput.FindString(readLog(t, output))
	}
	if figures[0] == "" || figures[0] != figures[1] {
		t.Errorf("the coverage output under the floors 0 and 99 = %q; want the same coverage=<percent> whether or not it meets the floor", figures)
	}
}

// namedFailures replaces the module's tests with three that each fail naming themselves, so the output names every test a run ran.
var namedFailures = writes("m_test.go", "package m\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { t.Fatal(\"ran TestA\") }\n\nfunc TestB(t *testing.T) { t.Fatal(\"ran TestB\") }\n\nfunc TestC(t *testing.T) { t.Fatal(\"ran TestC\") }\n")

// splitTests replaces the module's tests with two that each cover one branch, so only their joined coverage reaches 100%.
var splitTests = writes("m_test.go", "package m\n\nimport \"testing\"\n\nfunc TestFalse(t *testing.T) {\n\tif Half(false) != 0 {\n\t\tt.Fatal(\"Half(false) != 0\")\n\t}\n}\n\nfunc TestTrue(t *testing.T) {\n\tif Half(true) != 1 {\n\t\tt.Fatal(\"Half(true) != 1\")\n\t}\n}\n")

func TestBuildGo_RunsOnlyItsShareOfEachModulesSortedTests(t *testing.T) {
	for shard, share := range map[string]string{"1": "AC", "2": "B"} {
		g := newBuildRun(t, namedFailures)

		text, exit := g.run([]string{"SHARDS=2", "SHARD=" + shard}, "build-go.sh", g.repo, "0", t.TempDir())

		wantNaming(t, "build-go.sh shard "+shard+" of 2", text, exit, 1)
		for _, test := range "ABC" {
			if ran, want := strings.Contains(text, "ran Test"+string(test)), strings.ContainsRune(share, test); ran != want {
				t.Errorf("shard %s of 2 ran Test%c: %v; want %v\n%s", shard, test, ran, want, text)
			}
		}
	}
}

// unreachable holds code go vet refuses and go test's own vet pass allows, so only a run of go vet fails on it.
var unreachable = writes("u.go", "package m\n\nfunc Unreachable() int {\n\treturn 1\n\tpanic(\"never\")\n}\n")

func TestBuildGo_BuildsVetsAndLintsOnTheFirstShardAlone(t *testing.T) {
	for shard, first := range map[string]bool{"1": true, "2": false} {
		g := newBuildRun(t, unreachable)

		text, exit := g.run([]string{"SHARDS=2", "SHARD=" + shard}, "build-go.sh", g.repo, "0", t.TempDir())

		wantNaming(t, "build-go.sh shard "+shard+" of 2", text, exit, map[bool]int{true: 1}[first])
		if vets := strings.Contains(text, "go vet failed"); vets != first {
			t.Errorf("shard %s of 2 failed go vet: %v; want %v\n%s", shard, vets, first, text)
		}
		if lints := readLog(t, filepath.Join(g.log, "golangci-lint.args")) != ""; lints != first {
			t.Errorf("shard %s of 2 ran golangci-lint: %v; want %v", shard, lints, first)
		}
	}
}

func TestBuildGo_WritesAProfileOfEveryStatementAndLeavesTheFloorToTheJoinWhenTheTestsAreSplit(t *testing.T) {
	for _, shard := range []string{"1", "2"} {
		g, out := newBuildRun(t), t.TempDir()

		text, exit := g.run([]string{"SHARDS=2", "SHARD=" + shard}, "build-go.sh", g.repo, "100", out)

		wantNaming(t, "build-go.sh shard "+shard+" of 2 under a floor of 100 its one test misses", text, exit, 0)
		if profile := readLog(t, filepath.Join(out, "coverage-1.out")); strings.Count(profile, "/m.go:") != 3 {
			t.Errorf("shard %s of 2 wrote the profile %q; want every statement of m.go, whether or not the shard ran a test", shard, profile)
		}
	}
}

func TestBuildGo_RefusesAShardOutsideTheShardCount(t *testing.T) {
	g := newBuildRun(t)
	for _, env := range [][]string{{"SHARDS=2", "SHARD=0"}, {"SHARDS=2", "SHARD=3"}, {"SHARDS=2", "SHARD=x"}, {"SHARDS=0", "SHARD=1"}, {"SHARDS=2"}} {
		text, exit := g.run(env, "build-go.sh", g.repo, "0", t.TempDir())

		wantNaming(t, "build-go.sh with "+strings.Join(env, " "), text, exit, 2, "SHARD")
	}
}

func TestJoinCoverage_JudgesTheFloorOnEveryShardsProfilesJoined(t *testing.T) {
	g, shards := newBuildRun(t, splitTests), t.TempDir()
	for _, shard := range []string{"1", "2"} {
		text, exit := g.run([]string{"SHARDS=2", "SHARD=" + shard}, "build-go.sh", g.repo, "100", filepath.Join(shards, "ci-go-coverage-"+shard))
		wantNaming(t, "build-go.sh shard "+shard+" of 2", text, exit, 0)
	}
	output := filepath.Join(t.TempDir(), "github-output")
	writeFile(t, output, "")

	text, exit := g.run([]string{"GITHUB_OUTPUT=" + output}, "join-coverage.sh", "100", shards)

	wantNaming(t, "join-coverage.sh over both shards", text, exit, 0)
	if got := coverageOutput.FindString(readLog(t, output)); got != "coverage=100.0" {
		t.Errorf("join-coverage.sh wrote %q; want coverage=100.0, since each shard covers the branch the other leaves", got)
	}
	text, exit = g.run(nil, "join-coverage.sh", "100", filepath.Join(shards, "ci-go-coverage-1"))
	wantNaming(t, "join-coverage.sh over one shard", text, exit, 1, "below the floor of 100%")
	text, exit = g.run(nil, "join-coverage.sh", "0", t.TempDir())
	wantNaming(t, "join-coverage.sh over no profile", text, exit, 1, "no coverage profile")
}

// reachingPackage is a package whose tests run under the kit's egress recorder: its manifest lists entries, each test calls the host it is mapped to, and more is Go code added as it stands.
func reachingPackage(dir string, entries []string, calls map[string]string, more string) change {
	var tests strings.Builder
	for name, host := range calls {
		fmt.Fprintf(&tests, "func %s(t *testing.T) { call(%q) }\n\n", name, host)
	}
	return writes(dir+"m_test.go", `package m

import (
	"net/http"
	"os"
	"os/exec"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const manifest = `+"`"+`{apiVersion: mitstack/v1beta, type: block, metadata: {id: example, name: Example}, spec: {
  version: 1.0.0, resources: [example.thing], reaches: [`+strings.Join(entries, ", ")+`],
  lifecycle: {endpoint: "https://example.com/hook", operations: [subscribe, unsubscribe], contract: kit/v1}}}`+"`"+`

var again = exec.Command(os.Args[0], "-test.run=TestB")

func TestMain(m *testing.M) { os.Exit(kittest.RunRecordingEgress(m, []byte(manifest), nil)) }

func call(host string) { _, _ = (&http.Client{Transport: kittest.EgressTransport()}).Get("https://" + host) }

`+tests.String()+more)
}

// requiringKit makes the module at dir require the kit found at kit, with the requirements the example block keeps in step with it.
func requiringKit(t *testing.T, dir, module, kit string) []change {
	t.Helper()
	const example = "../examples/hetzner-firewall/"
	requirements := strings.NewReplacer("module github.com/mitstack-eu/block-kit/examples/hetzner-firewall\n", "module "+module+"\n", "=> ../..\n", "=> "+kit+"\n").Replace(readFile(t, example+"go.mod"))
	return []change{writes(dir+"go.mod", requirements), writes(dir+"go.sum", readFile(t, example+"go.sum"))}
}

var thisKit, _ = filepath.Abs("..")

// runShards runs build-go.sh once per shard, each into the folder its artifact is downloaded to, and returns that folder's parent and what every shard printed.
func (g *gateRun) runShards(wantExits []int, env ...string) (shards, text string) {
	g.t.Helper()
	shards = g.t.TempDir()
	for i, want := range wantExits {
		shard := strconv.Itoa(i + 1)
		split := append([]string{"SHARDS=" + strconv.Itoa(len(wantExits)), "SHARD=" + shard}, env...)
		out, exit := g.run(split, "build-go.sh", g.repo, "0", filepath.Join(shards, "ci-go-coverage-"+shard))
		wantNaming(g.t, "build-go.sh shard "+shard, out, exit, want)
		text += out
	}
	return shards, text
}

func unreachedLine(entry string) string {
	return fmt.Sprintf("FAIL: spec.reaches check: spec.reaches lists %q, which no test called; remove it, or test the call that needs it\n", entry)
}

func TestJoinReaches_FailsOnEachEntryNoShardsTestsReached(t *testing.T) {
	const a, b, stale = "a.example.com", "b.example.com", "stale.example.com"
	oneEach := map[string]string{"TestA": a, "TestB": b}
	cases := []struct {
		name, lost, stayingOff, shardNames string
		packages                           []change
		env, naming                        []string
		shards                             []int
		exit                               int
	}{
		{name: "entries each reached by another shard pass, a shard holding no test included",
			packages: []change{reachingPackage("", []string{a, b}, oneEach, "")}, shards: []int{0, 0, 0}, exit: 0, naming: []string{"example.com/m"}},
		{name: "an entry no shard reached fails with the line one runner prints, and a reached one is not named",
			packages: []change{reachingPackage("", []string{a, b, stale}, oneEach, "")}, shards: []int{0, 0}, exit: 1, naming: []string{"example.com/m", unreachedLine(stale)}, stayingOff: a},
		{name: "a package's entry stays unreached when only another package calls the host",
			packages: []change{reachingPackage("", []string{a}, map[string]string{"TestA": a}, ""), reachingPackage("sub/", []string{a, b}, map[string]string{"TestB": b}, "")}, shards: []int{0, 0}, exit: 1, naming: []string{"example.com/m/sub", unreachedLine(a)}, stayingOff: unreachedLine(b)},
		{name: "a module's entry stays unreached when only another module of the same path calls the host",
			packages: append(append(goModule("nested/", "example.com/m"), requiringKit(t, "nested/", "example.com/m", thisKit)...), reachingPackage("", []string{a}, map[string]string{"TestA": a}, ""), reachingPackage("nested/", []string{a, b}, map[string]string{"TestB": b}, "")), shards: []int{0, 0}, exit: 1, naming: []string{unreachedLine(a)}},
		{name: "a host no entry lists fails the shard that called it",
			packages: []change{reachingPackage("", []string{a}, map[string]string{"TestA": a, "TestB": b}, "")}, shards: []int{0, 1}, shardNames: "the tests called " + b + ":443, which no spec.reaches entry admits", exit: 0},
		{name: "a shard whose test failed leaves the entries unjudged, as one runner does, and is named",
			packages: []change{reachingPackage("", []string{a, stale}, map[string]string{"TestA": a}, "func TestB(t *testing.T) { t.Fatal(\"broken on purpose\") }\n")}, shards: []int{0, 1}, exit: 0, naming: []string{"not judged", "shard 2", "a test failed"}},
		{name: "a -short run leaves the entries unjudged, as one runner does, and says so",
			packages: []change{reachingPackage("", []string{a, b, stale}, oneEach, "")}, env: []string{"GOFLAGS=-short"}, shards: []int{0, 0}, exit: 0, naming: []string{"not judged", "-short"}},
		{name: "a -skip run leaves the entries unjudged, as one runner does, and says so",
			packages: []change{reachingPackage("", []string{a, b}, oneEach, "")}, env: []string{"GOFLAGS=-skip=TestB"}, shards: []int{0, 0}, exit: 0, naming: []string{"not judged", "-skip"}},
		{name: "a test that starts its own binary again, and fails there, leaves its package judged",
			packages: []change{reachingPackage("", []string{a, stale}, map[string]string{"TestA": a}, `func TestB(t *testing.T) {
	again.Env = append(os.Environ(), "STARTED_AGAIN=1")
	if os.Getenv("STARTED_AGAIN") != "" || again.Run() == nil {
		t.Fatal("the binary started again fails, and the one that started it wants that")
	}
}
`)}, shards: []int{0, 0}, exit: 1, naming: []string{unreachedLine(stale)}},
		{name: "a shard that handed over nothing fails and is named, though the other reached every entry",
			packages: []change{reachingPackage("", []string{a}, map[string]string{"TestA": a}, "")}, shards: []int{0, 0}, lost: "2", exit: 1, naming: []string{"example.com/m", "shard 2"}},
		{name: "a module that never calls RunRecordingEgress passes, a shard that handed over nothing included",
			shards: []int{0, 0}, lost: "2", exit: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := newBuildRun(t, append(requiringKit(t, "", "example.com/m", thisKit), c.packages...)...)
			shards, printed := g.runShards(c.shards, c.env...)
			if !strings.Contains(printed, c.shardNames) {
				t.Errorf("no shard's output names %q:\n%s", c.shardNames, printed)
			}
			if err := os.RemoveAll(filepath.Join(shards, "ci-go-coverage-"+c.lost)); err != nil {
				t.Fatal(err)
			}

			text, exit := g.run([]string{"SHARDS=" + strconv.Itoa(len(c.shards))}, "join-reaches.sh", shards)

			wantNaming(t, "join-reaches.sh", text, exit, c.exit, c.naming...)
			if c.stayingOff != "" && strings.Contains(text, c.stayingOff) {
				t.Errorf("join-reaches.sh names %q, which a test reached:\n%s", c.stayingOff, text)
			}
		})
	}
}

func TestJoinReaches_FailsOnAReportHoweverItsLinesReadAndOnOneItCannotRead(t *testing.T) {
	cases := []struct {
		name, shards, report string
		exit                 int
		naming               string
	}{
		{"a folder no shard handed anything over to", "2", "", 1, "holds no shard's"},
		{"an unreached entry another kit release words its own way", "1", `{"shard":1,"reports":[{"module":"1","package":"example.com/m","unreached":["reworded"]}]}`, 1, "reworded"},
		{"a report cut short", "2", `{"shard":1,"reports":[`, 1, "cannot be read"},
		{"a file holding no list of reports", "2", `{"shard":1}`, 1, "cannot be read"},
		{"no shard count", "", "", 2, "SHARDS"},
		{"a shard count that is no whole number", "x", "", 2, "SHARDS"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, folder := newGateRun(t, "", nil), t.TempDir()
			if c.report != "" {
				writeFile(t, filepath.Join(folder, "reaches-1.json"), c.report)
			}

			text, exit := g.run([]string{"SHARDS=" + c.shards}, "join-reaches.sh", folder)

			wantNaming(t, "join-reaches.sh", text, exit, c.exit, c.naming)
		})
	}
}

func TestBuildGo_JudgesEachUnreachedEntryItselfOnOneRunner(t *testing.T) {
	g := newBuildRun(t, append(requiringKit(t, "", "example.com/m", thisKit), reachingPackage("", []string{"a.example.com", "stale.example.com"}, map[string]string{"TestA": "a.example.com"}, ""))...)

	text, exit := g.run(nil, "build-go.sh", g.repo, "0", t.TempDir())

	wantNaming(t, "build-go.sh", text, exit, 1, unreachedLine("stale.example.com"))
}

// kitWithoutReports is a kit whose RunRecordingEgress runs the tests and writes no report.
const kitWithoutReports = `package kittest

import (
	"net/http"
	"testing"
)

func EgressTransport() *http.Transport { return &http.Transport{} }

func RunRecordingEgress(m *testing.M, _ []byte, _ func(string) (string, error)) int { return m.Run() }
`

func TestBuildGo_FailsAShardOnlyWhenItsKitCannotReportItsCalls(t *testing.T) {
	const imports = "package m\n\nimport (\n\t\"testing\"\n\n\t%s \"github.com/mitstack-eu/block-kit/verify/kittest\"\n)\n\n"
	calling := reachingPackage("", []string{"stale.example.com"}, nil, "")
	callingByDotImport := writes("m_test.go", fmt.Sprintf(imports, ".")+"func TestMain(m *testing.M) { RunRecordingEgress(m, nil, nil) }\n")
	helperNoTestRuns := writes("helper.go", fmt.Sprintf(imports, "kittest")+"func Run(m *testing.M) int { return kittest.RunRecordingEgress(m, nil, nil) }\n")
	naming := []string{"example.com/m", "RunRecordingEgress", "go.mod"}
	oldKit := []change{writes("testdata/kit/go.mod", "module github.com/mitstack-eu/block-kit\n\ngo 1.26.0\n"), writes("testdata/kit/verify/kittest/kittest.go", kitWithoutReports)}
	for _, c := range []struct {
		name, shards, kit string
		code              change
		naming            []string
	}{
		{"one runner passes on a kit that cannot report", "1", "./testdata/kit", calling, nil},
		{"a shard fails on a kit that cannot report", "2", "./testdata/kit", calling, naming},
		{"a shard fails on a kit that cannot report, called through a dot import", "2", "./testdata/kit", callingByDotImport, naming},
		{"a shard passes on a current kit whose only caller is a helper no test runs", "2", thisKit, helperNoTestRuns, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newBuildRun(t, append(append(requiringKit(t, "", "example.com/m", c.kit), c.code), oldKit...)...)
			text, exit := g.run([]string{"SHARDS=" + c.shards, "SHARD=1"}, "build-go.sh", g.repo, "0", t.TempDir())
			wantNaming(t, "build-go.sh", text, exit, min(len(c.naming), 1), c.naming...)
		})
	}
}

// govulncheckStub answers like govulncheck: a directory holding no Go file matches no package, which it reports as an error.
const govulncheckStub = `#!/usr/bin/env bash
printf '%s\n' "$PWD" >> "$STUB_LOG/govulncheck.dirs"
if [ -z "$(find . -name '*.go' -print -quit)" ]; then
  echo "govulncheck: no packages matched the provided patterns" >&2
  exit 2
fi
echo '{"config":{"scanner_name":"govulncheck"}}'
`

func TestScanGovulncheck_PassesAModuleHoldingNoPackageAndLogsThatItHoldsNone(t *testing.T) {
	repo, _ := gitRepo(t, append(goModule("", "example.com/m"), toolsModule)...)
	g := newGateRun(t, repo, []string{"govulncheck"})
	g.stub("govulncheck", govulncheckStub)

	text, exit := g.run(nil, "scan-govulncheck.sh", repo, t.TempDir())

	wantNaming(t, "scan-govulncheck.sh", text, exit, 0, "tools holds no package")
}

func TestScanGovulncheck_RefusesAnExceptionForACalledVulnerabilityWithAFixedVersionWhenStrict(t *testing.T) {
	const called = `{"finding":{"osv":"GO-2026-7","fixed_version":"v0.3.0","trace":[{"module":"golang.org/x/text","version":"v0.2.0","package":"golang.org/x/text/language","function":"Parse"}]}}`
	const exception = "exceptions:\n  - rule: govulncheck:GO-2026-7\n    object: golang.org/x/text@v0.2.0\n    reason: r\n    proof: https://example.com/issue\n    expires: 9999-12-31\n"
	for strict, naming := range map[string][]string{"true": {"GO-2026-7", "v0.3.0"}, "false": nil} {
		repo, _ := gitRepo(t, append(goModule("", "example.com/m"), writes("security/exceptions.yaml", exception))...)
		g := newGateRun(t, repo, []string{"govulncheck"})
		g.answer("govulncheck", called, "0")

		text, exit := g.run([]string{"REFUSE_FIXABLE_EXCEPTIONS=" + strict}, "scan-govulncheck.sh", repo, t.TempDir())

		wantNaming(t, "scan-govulncheck.sh with strict "+strict, text, exit, min(len(naming), 1), naming...)
	}
}

func TestScanSource_TrivyConfigMustReadEverySettingsFileOutsideATestdataOrTestsFolder(t *testing.T) {
	for _, c := range []struct{ path, refusal string }{{"tests/y.tf", ""}, {"latests/Dockerfile", "zero files where 1 exist"}} {
		repo, _ := gitRepo(t, writes("testdata/Dockerfile", "FROM scratch\n"), writes("policies/tests/case/Dockerfile", "FROM scratch\n"),
			writes("a/testdata/x/main.tf", "resource \"x\" \"y\" {}\n"), writes(c.path, "FROM scratch\n"))
		g := newGateRun(t, repo, []string{"trivy"})
		g.answer("trivy", `{"Results":[]}`, "0")

		text, exit := g.run(nil, "scan-source.sh", "trivy-config", repo, t.TempDir())

		wantNaming(t, "scan-source.sh trivy-config with "+c.path, text, exit, 2*min(len(c.refusal), 1), c.refusal)
	}
}

func TestImageGates_BuildsWithEachBuildArgAndProvesTheImagesUserCanWriteEveryWritablePath(t *testing.T) {
	const app = `{"name":"app","dockerfile":"Dockerfile","context":"."`
	const spec = app + `,"platform":"linux/arm64","build-args":{"WRITABLE_PATHS":"/data var/cache"},"writable-paths":["/data","var/cache"]}`
	cases := []struct {
		name, spec, runExit string
		exit                int
		naming              []string
	}{
		{name: "an image whose user can write every path passes and is saved", spec: spec, runExit: "0", exit: 0},
		{name: "a path the image's user cannot write, or an image the runner cannot start, fails the gate, naming the path and the platform", spec: spec, runExit: "1", exit: 1,
			naming: []string{"/data", "cannot write", "linux/arm64"}},
		{name: "a writable path that climbs out through .. is refused", spec: app + `,"writable-paths":["data/../etc"]}`, runExit: "0", exit: 2, naming: []string{"data/../etc"}},
		{name: "a build argument whose name is no variable name is refused", spec: app + `,"build-args":{"BAD KEY":"x"}}`, runExit: "0", exit: 2, naming: []string{"BAD KEY"}},
		{name: "a context outside the repository is refused", spec: `{"name":"app","dockerfile":"Dockerfile","context":"web/../.."}`, runExit: "0", exit: 2, naming: []string{"web/../.."}},
		{name: "a Dockerfile outside the repository is refused", spec: `{"name":"app","dockerfile":"../Dockerfile","context":"."}`, runExit: "0", exit: 2, naming: []string{"../Dockerfile"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, writes("Dockerfile", "FROM scratch\n"))
			g := newGateRun(t, repo, []string{"trivy"}, "docker")
			g.answer("trivy", `{"Results":[]}`, "0")
			g.answer("docker-run", "", c.runExit)
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			out := t.TempDir()

			text, exit := g.run([]string{"GITHUB_SHA=c0ffee"}, "image-gates.sh", repo, c.spec, out)

			wantNaming(t, "image-gates.sh", text, exit, c.exit, c.naming...)
			if _, err := os.Stat(filepath.Join(out, "app.tar")); (err == nil) != (c.exit == 0) {
				t.Errorf("image tarball saved = %v; want %v", err == nil, c.exit == 0)
			}
			if c.spec != spec {
				return
			}
			if arg := valueAfter(g.args("docker-build"), "--build-arg"); arg != "WRITABLE_PATHS=/data var/cache" {
				t.Errorf("docker build --build-arg = %q; want WRITABLE_PATHS=/data var/cache", arg)
			}
			if c.runExit != "0" {
				return
			}
			for _, path := range []string{"/data", "var/cache"} {
				if probe := "run --rm --pull never --platform linux/arm64 --network none --entrypoint test block-kit-ci/app:c0ffee -d " + path + " -a -w " + path + "\n"; !strings.Contains(g.calls(), probe) {
					t.Errorf("no offline docker run, started for the image's own platform, tests that its user can write %s:\n%s", path, g.calls())
				}
			}
		})
	}
}

func TestImageGates_BuildsTheCommitsOwnFilesWithoutTheGitFolderAndStopsWhenItHasNone(t *testing.T) {
	for context, want := range map[string]string{".": "./.gitattributes\n./Dockerfile\n./web/run.sh\nFROM scratch\n", "web": "./run.sh\nFROM scratch\n"} {
		repo, _ := gitRepo(t, writes("Dockerfile", "FROM scratch\n"), writes("web/run.sh", "echo\n"), writes(".gitattributes", "run.sh export-ignore filter=lfs\n"))
		writeFile(t, filepath.Join(repo, "Dockerfile"), "FROM uncommitted\n")
		writeFile(t, filepath.Join(repo, "web/uncommitted"), "")
		g := newGateRun(t, repo, []string{"trivy"})
		writeFile(t, filepath.Join(g.bin, "docker"), `#!/usr/bin/env bash
[ "$1" != build ] || { cd "${@: -1}" && find . -name .git -prune -print -o -type f -print | LC_ALL=C sort && cat "$4"; } > "$STUB_LOG/build"
`)
		spec := `{"name":"app","dockerfile":"Dockerfile","context":"` + context + `"}`
		lfsWithoutDownload := []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=filter.lfs.required", "GIT_CONFIG_VALUE_0=true",
			"GIT_CONFIG_KEY_1=filter.lfs.smudge", `GIT_CONFIG_VALUE_1=test "$GIT_LFS_SKIP_SMUDGE" = 1 && cat`}

		g.run(lfsWithoutDownload, "image-gates.sh", repo, spec, t.TempDir())
		built := readLog(t, filepath.Join(g.log, "build"))
		text, exit := g.run(nil, "image-gates.sh", t.TempDir(), spec, t.TempDir())

		if built != want {
			t.Errorf("docker built the context %s from the files and the Dockerfile\n%s\nwant\n%s", context, built, want)
		}
		wantNaming(t, "image-gates.sh over a folder git tracks nothing in", text, exit, 1, "the commit's files cannot be read")
	}
}

// dockerStub is a docker that writes the build metadata the test left in $STUB_LOG/metadata.json where docker build is told to, saves an image, answers for an image's id, and answers the rest by cases.
func dockerStub(cases string) string {
	return `#!/usr/bin/env bash
if [ "$1 $2 $3" = "image inspect --format" ]; then echo sha256:built; exit 0; fi
printf '%s\n' "$*" >> "$STUB_LOG/calls"
prev=""
case "$1" in
  build)
    for a; do
      if [ "$prev" = --metadata-file ] && [ -f "$STUB_LOG/metadata.json" ]; then cp "$STUB_LOG/metadata.json" "$a"; fi
      prev=$a
    done ;;
  save) for a; do [ "$prev" != -o ] || echo image > "$a"; prev=$a; done ;;
` + cases + `
esac
exit 0
`
}

func TestImageGates_RecordsTheBaseImagesTheBuildPulledByDigestAndNeverFailsOnTheRecord(t *testing.T) {
	golang := "sha256:" + strings.Repeat("a", 64)
	metadata := `{"buildx.build.provenance":{"materials":[` +
		`{"uri":"pkg:docker/docker/dockerfile@1?platform=linux%2Famd64","digest":{"sha256":"` + strings.Repeat("f", 64) + `"}},` +
		`{"uri":"pkg:docker/golang@1.27?platform=linux%2Famd64","digest":{"sha256":"` + strings.Repeat("a", 64) + `"}}],` +
		`"invocation":{"parameters":{"frontend":"gateway.v0","args":{"source":"docker/dockerfile:1"}}}}}`
	for _, c := range []struct{ name, metadata, want string }{
		{"each base the build pulled is listed with its digest, the Dockerfile frontend left out", metadata, `{"app":[{"reference":"golang:1.27","digest":"` + golang + `"}]}`},
		{"a build that wrote no metadata records an empty list and still passes", "", `{"app":[]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := gitRepo(t, writes("Dockerfile", "FROM golang:1.27\n"))
			g := newGateRun(t, repo, []string{"trivy"})
			writeFile(t, filepath.Join(g.bin, "docker"), dockerStub(`image) [ -f "$STUB_LOG/inspect.json" ] && cat "$STUB_LOG/inspect.json" || exit 1 ;;`))
			g.answer("trivy", `{"Results":[]}`, "0")
			writeFile(t, filepath.Join(g.log, "trivy.sbom"), `{"bomFormat":"CycloneDX","components":[]}`)
			if c.metadata != "" {
				writeFile(t, filepath.Join(g.log, "metadata.json"), c.metadata)
			}
			writeFile(t, filepath.Join(g.log, "inspect.json"), `[{"RepoDigests":["golang@`+golang+`"],"RootFS":{"Layers":["sha256:1"]}}]`)
			out := t.TempDir()

			text, exit := g.run(nil, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, out)

			wantNaming(t, "image-gates.sh", text, exit, 0)
			if got := strings.TrimSpace(readLog(t, filepath.Join(out, "app.base-images.json"))); got != c.want {
				t.Errorf("app.base-images.json = %s; want %s\n%s", got, c.want, text)
			}
		})
	}
}

func TestPushImages_KeepsAPrivatePushFromAnAnonymousReaderBeforeAndAfterIt(t *testing.T) {
	const commit, denied, offline = "0123456789abcdef0123456789abcdef01234567", "UNAUTHORIZED: authentication required", `Get "https://ghcr.io/v2/example/app-404/tags/list": dial tcp: connection refused`
	cases := []struct {
		// before and after are the registry's refusals to an anonymous reader around the push; an empty one serves the read.
		name, private, before, after string
		exit                         int
		naming                       []string
		pushed                       bool
	}{
		{"a package that does not exist yet is pushed, and passes when an anonymous reader is refused the image", "true", "NAME_UNKNOWN", denied, 0, nil, true},
		{"an image an anonymous reader can read fails, naming it", "true", denied, "", 1, []string{"ghcr.io/example/app-404@", "public"}, true},
		{"an anonymous read that fails for another reason fails closed", "true", denied, offline, 1, []string{"ghcr.io/example/app-404@", offline}, true},
		{"a pushed image an anonymous reader is told is missing fails closed", "true", "NAME_UNKNOWN", "MANIFEST_UNKNOWN", 1, []string{"ghcr.io/example/app-404@", "MANIFEST_UNKNOWN"}, true},
		{"a package already public is sent nothing", "true", "", denied, 1, []string{"ghcr.io/example/app-404 ", "public"}, false},
		{"a package whose visibility cannot be read is sent nothing", "true", offline, denied, 1, []string{"ghcr.io/example/app-404 ", offline}, false},
		{"without private-images no anonymous read runs", "false", "", "", 0, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			images := t.TempDir()
			writeFile(t, filepath.Join(images, "app-404.tar"), "image")
			g := newGateRun(t, "", []string{"crane", "cosign"})
			g.stub("cosign", "#!/usr/bin/env bash\nexit 1\n")
			g.stub("crane", craneStub)

			text, exit := g.run([]string{"PRIVATE_IMAGES=" + c.private, "BEFORE=" + c.before, "AFTER=" + c.after, "REGISTRY_TOKEN=token", "GITHUB_ACTOR=bot", "STORED_DIGESTS=" + storedDigests{"app-404": {"image": digestOf("image")}}.json()},
				"push-images.sh", images, "ghcr.io/example", "github-packages", commit, "https://github.com/example/app/.github/workflows/ci-go.yml@refs/heads/main")

			wantNaming(t, "push-images.sh", text, exit, c.exit, c.naming...)
			calls := strings.Split(g.calls(), "\n")
			if pushed := slices.ContainsFunc(calls, func(call string) bool { return strings.HasPrefix(call, "push ") }); pushed != c.pushed {
				t.Errorf("the image was pushed = %v; want %v\n%q", pushed, c.pushed, calls)
			}
			if read := slices.Contains(calls, "manifest ghcr.io/example/app-404@sha256:aaaa"); read != (c.pushed && c.private == "true") {
				t.Errorf("an anonymous read of the pushed digest ran = %v\n%q", read, calls)
			}
		})
	}
}

func TestRegistryLogin_ECRWithNoRoleLogsInWithTheCredentialsTheRunnerHolds(t *testing.T) {
	g := newGateRun(t, "", []string{"crane"}, "aws")
	g.answer("aws", "password", "0")
	g.stub("crane", "#!/usr/bin/env bash\nprintf 'crane %s\\n' \"$*\" >> \"$STUB_LOG/calls\"\ncat >/dev/null\n")

	text, exit := g.run([]string{"AWS_REGION=eu-central-1"}, "registry-login.sh", "123456789012.dkr.ecr.eu-central-1.amazonaws.com/apps", "ecr")

	wantNaming(t, "registry-login.sh", text, exit, 0)
	if args := g.args("aws"); strings.Join(args, " ") != "ecr get-login-password --region eu-central-1" {
		t.Errorf("aws args = %q; want ecr get-login-password --region eu-central-1 with the runner's own credentials", args)
	}
	if !strings.Contains(g.calls(), "crane auth login 123456789012.dkr.ecr.eu-central-1.amazonaws.com -u AWS --password-stdin") {
		t.Errorf("crane was not logged in to the registry host:\n%s", g.calls())
	}
}

func TestCheckKitImage_ChecksEachKitImageByItsNameAndRefusesAnUnknownOne(t *testing.T) {
	cases := []struct {
		name, ref, wantCall string
		wantExit            int
	}{
		{"the tools image runs the tools image's checks", "block-kit-ci/block-kit-tools:abc123", "test -tags toolsimage", 0},
		{"the egress guard's image runs the guard image's checks", "block-kit-ci/egress-guard:abc123", "-C cmd/egress-guard test -tags guardimage", 0},
		{"an image the kit does not build is refused", "block-kit-ci/unknown:abc123", "", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateRun(t, ".", nil, "go")

			out, exit := g.run(nil, "check-kit-image.sh", tc.ref)

			calls := g.calls()
			if exit != tc.wantExit || (tc.wantCall == "" && calls != "") || !strings.Contains(calls, tc.wantCall) {
				t.Fatalf("check-kit-image.sh %s exited %d running %q:\n%s\nwant exit %d running %q", tc.ref, exit, calls, out, tc.wantExit, tc.wantCall)
			}
		})
	}
}
