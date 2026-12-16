package scripts_test

// The Go template sets up the Go the newest go.mod of the built tree names, wherever its modules sit, and builds each frontend its Go code embeds before the Go build reads it.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const npmStub = `#!/usr/bin/env bash
printf '%s %s\n' "${PWD#"$REPO"/}" "$*" >> "$STUB_LOG/npm.calls"
case "$1" in
  ci | install) mkdir -p node_modules ;;
  run)
    script=$(jq -r --arg name "$2" '.scripts[$name] // empty' package.json)
    [ -n "$script" ] || { echo "npm error Missing script: \"$2\"" >&2; exit 1; }
    sh -c "$script"
    ;;
esac
`

const builtFrontend = `{"scripts":{"build":"mkdir -p dist && echo '<html></html>' > dist/index.html"}}`

const rootModule = "module example.com/app\n\ngo 1.26\n"

func embeddingPackage(path, patterns string) change {
	return writes(path, "package m\n\nimport \"embed\"\n\n//go:embed "+patterns+"\nvar UI embed.FS\n")
}

type frontendRun struct {
	t              *testing.T
	repo, log, out string
	env            []string
}

func newFrontendRun(t *testing.T, changes ...change) *frontendRun {
	t.Helper()
	repo, _ := gitRepo(t, changes...)
	f := &frontendRun{t: t, repo: repo, log: t.TempDir(), out: filepath.Join(t.TempDir(), "github-output")}
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "npm"), npmStub)
	writeFile(t, f.out, "")
	f.env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "STUB_LOG=" + f.log, "REPO=" + repo, "GITHUB_OUTPUT=" + f.out}
	return f
}

func (f *frontendRun) run(args ...string) (string, int) {
	f.t.Helper()
	return runBash(f.t, f.env, append([]string{"embedded-frontends.sh"}, args...)...)
}

func (f *frontendRun) output(name string) string {
	f.t.Helper()
	for _, line := range strings.Split(readLog(f.t, f.out), "\n") {
		if value, ok := strings.CutPrefix(line, name+"="); ok {
			return value
		}
	}
	return "<unset>"
}

// listed keeps the frontend folders list prints, one per line, leaving out the reasons it logs as sentences.
func listed(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line != "" && !strings.Contains(line, " ") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func TestEmbeddedFrontends_ListsEachFrontendWhoseBuiltFolderAGoPackageEmbedsAndTheCommitLacks(t *testing.T) {
	cases := []struct {
		name    string
		changes []change
		want    string
	}{
		{"a root module embedding ui/dist, which ui/package.json builds, lists ui",
			[]change{writes("go.mod", rootModule), embeddingPackage("ui.go", "all:ui/dist"), writes("ui/package.json", builtFrontend)}, "ui"},
		{"a module in a subfolder of a tree with no root go.mod lists its frontend by its path from the root",
			[]change{writes("api/go.mod", "module example.com/api\n\ngo 1.26\n"), embeddingPackage("api/ui.go", "all:ui/dist"), writes("api/ui/package.json", builtFrontend)}, "api/ui"},
		{"a package in a subfolder embedding a folder the module root's package.json builds lists the module root",
			[]change{writes("go.mod", rootModule), embeddingPackage("web/ui.go", "dist"), writes("package.json", builtFrontend)}, "."},
		{"a quoted pattern and a glob below the missing folder list its frontend once",
			[]change{writes("go.mod", rootModule), embeddingPackage("ui.go", `"web/build/*.html" web/build/assets assets.txt`), writes("assets.txt", "kept\n"), writes("web/package.json", builtFrontend)}, "web"},
		{"a folder the commit holds needs no build",
			[]change{writes("go.mod", rootModule), embeddingPackage("ui.go", "all:ui/dist"), writes("ui/package.json", builtFrontend), writes("ui/dist/index.html", "<html></html>\n")}, ""},
		{"a package.json outside the embedding module is never built",
			[]change{writes("svc/go.mod", "module example.com/svc\n\ngo 1.26\n"), embeddingPackage("svc/ui.go", "dist"), writes("package.json", builtFrontend)}, ""},
		{"a Go file under testdata or vendor is left out",
			[]change{writes("go.mod", rootModule), writes("m.go", "package m\n"), embeddingPackage("testdata/fixture/ui.go", "dist"), writes("testdata/fixture/package.json", builtFrontend), embeddingPackage("vendor/example.com/v/ui.go", "dist"), writes("vendor/example.com/v/package.json", builtFrontend)}, ""},
		{"a folder the commit holds only as a placeholder dotfile, which go:embed leaves out, lists its frontend",
			[]change{writes("go.mod", rootModule), embeddingPackage("ui.go", "ui/dist"), writes("ui/package.json", builtFrontend), writes("ui/dist/.gitkeep", "")}, "ui"},
		{"a module under a folder whose name holds a quote lists its frontend",
			[]change{writes("o'brien/go.mod", "module example.com/obrien\n\ngo 1.26\n"), embeddingPackage("o'brien/ui.go", "all:ui/dist"), writes("o'brien/ui/package.json", builtFrontend)}, "o'brien/ui"},
		{"a module under a folder whose name is not ASCII lists its frontend",
			[]change{writes("café/go.mod", "module example.com/cafe\n\ngo 1.26\n"), embeddingPackage("café/ui.go", "all:ui/dist"), writes("café/ui/package.json", builtFrontend)}, "café/ui"},
		{"a tree embedding nothing lists nothing",
			goModule("", "example.com/m"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFrontendRun(t, c.changes...)

			text, exit := f.run("list", f.repo)

			if got := listed(text); exit != 0 || got != c.want {
				t.Errorf("embedded-frontends.sh list = %q, exit %d; want %q, exit 0\n%s", got, exit, c.want, text)
			}
			if want := map[bool]string{true: "true", false: "false"}[c.want != ""]; f.output("found") != want {
				t.Errorf("found output = %q; want %q", f.output("found"), want)
			}
		})
	}
}

func TestEmbeddedFrontends_NamesTheNodeVersionTheFirstFrontendDeclaresOrTheKitsDefault(t *testing.T) {
	app := []change{writes("go.mod", rootModule), embeddingPackage("ui.go", "all:ui/dist")}
	cases := []struct {
		name          string
		extra         []change
		file, version string
	}{
		{"an .nvmrc beside the frontend's package.json", []change{writes("ui/package.json", builtFrontend), writes("ui/.nvmrc", "22\n")}, "ui/.nvmrc", ""},
		{"a .node-version at the root", []change{writes("ui/package.json", builtFrontend), writes(".node-version", "22\n")}, ".node-version", ""},
		{"an engines.node in the frontend's package.json", []change{writes("ui/package.json", `{"engines":{"node":">=22"},"scripts":{"build":"true"}}`)}, "ui/package.json", ""},
		{"no version declared anywhere takes the kit's default major", []change{writes("ui/package.json", builtFrontend)}, "", "24"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFrontendRun(t, append(app, c.extra...)...)

			text, exit := f.run("list", f.repo)

			if exit != 0 || f.output("node-version-file") != c.file || f.output("node-version") != c.version {
				t.Errorf("node-version-file = %q, node-version = %q, exit %d; want %q, %q, exit 0\n%s", f.output("node-version-file"), f.output("node-version"), exit, c.file, c.version, text)
			}
		})
	}
}

// The proof the template needs: the Go build and tests of a module embedding a frontend fail before the frontend is built and pass once it is.
func TestEmbeddedFrontends_BuildsEachFrontendSoTheTemplatesBuildAndTestPassesItsEmbed(t *testing.T) {
	t.Parallel()
	f := newFrontendRun(t, append(goModule("", "example.com/m"), embeddingPackage("ui.go", "all:ui/dist"), writes("ui/package.json", builtFrontend), writes("ui/package-lock.json", "{}\n"))...)
	g := newGateRun(t, f.repo, []string{"golangci-lint"})
	g.answer("golangci-lint", "", "0")
	before, beforeExit := g.run(nil, "build-go.sh", f.repo, "0", t.TempDir())
	wantNaming(t, "build-go.sh before the frontend is built", before, beforeExit, 1, "pattern all:ui/dist")

	built, builtExit := f.run("build", f.repo)
	after, afterExit := g.run(nil, "build-go.sh", f.repo, "0", t.TempDir())

	wantNaming(t, "embedded-frontends.sh build", built, builtExit, 0, "ui")
	wantNaming(t, "build-go.sh after the frontend is built", after, afterExit, 0, "example.com/m")
	if calls := readLog(t, filepath.Join(f.log, "npm.calls")); calls != "ui ci\nui run build\n" {
		t.Errorf("npm calls = %q; want a clean install from the lockfile, then the build script, in ui", calls)
	}
}

func TestEmbeddedFrontends_BuildsEveryFrontendWhenAnEarlierBuildReadsItsInput(t *testing.T) {
	readsInput := `{"scripts":{"build":"cat >/dev/null; mkdir -p dist && echo '<html></html>' > dist/index.html"}}`
	f := newFrontendRun(t, writes("go.mod", rootModule), embeddingPackage("admin.go", "all:admin/dist"), embeddingPackage("ui/ui.go", "all:dist"), writes("admin/package.json", readsInput), writes("ui/package.json", builtFrontend))

	text, exit := f.run("build", f.repo)

	wantNaming(t, "embedded-frontends.sh build", text, exit, 0, "admin", "ui")
	if calls := readLog(t, filepath.Join(f.log, "npm.calls")); calls != "admin install\nadmin run build\nui install\nui run build\n" {
		t.Errorf("npm calls = %q; want both frontends installed and built", calls)
	}
}

func TestEmbeddedFrontends_InstallsWithoutALockfileAndFailsAFrontendThatDoesNotBuildTheEmbeddedFolder(t *testing.T) {
	app := []change{writes("go.mod", rootModule), embeddingPackage("ui.go", "all:ui/dist")}
	cases := []struct {
		name, packageJSON string
		exit              int
		naming            []string
		calls             string
	}{
		{"a frontend with no lockfile installs, then builds", builtFrontend, 0, nil, "ui install\nui run build\n"},
		{"a package.json with no build script fails, naming it and the folder the Go code embeds", `{"scripts":{"test":"true"}}`, 1, []string{"ui/package.json", "build script", "ui/dist"}, ""},
		{"a failing build fails, naming the frontend", `{"scripts":{"build":"echo vite failed >&2; exit 1"}}`, 1, []string{"vite failed", "ui"}, "ui install\nui run build\n"},
		{"a build that writes another folder fails, naming the folder still missing and the Go file embedding it", `{"scripts":{"build":"mkdir -p out"}}`, 1, []string{"ui/dist", "ui.go"}, "ui install\nui run build\n"},
		{"a build that writes only a dotfile into the folder fails, since go:embed leaves the dotfile out", `{"scripts":{"build":"mkdir -p dist && touch dist/.keep"}}`, 1, []string{"ui/dist", "ui.go"}, "ui install\nui run build\n"},
		{"a package.json that is not JSON fails, naming it as unreadable rather than as lacking a build script", `{"scripts":{"build":"vite build",}}`, 1, []string{"ui/package.json", "not valid JSON"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFrontendRun(t, append(app, writes("ui/package.json", c.packageJSON))...)

			text, exit := f.run("build", f.repo)

			wantNaming(t, "embedded-frontends.sh build", text, exit, c.exit, c.naming...)
			if calls := readLog(t, filepath.Join(f.log, "npm.calls")); calls != c.calls {
				t.Errorf("npm calls = %q; want %q", calls, c.calls)
			}
		})
	}
}

func TestEmbeddedFrontends_ListFailsAFrontendWhosePackageJSONIsNotJSON(t *testing.T) {
	f := newFrontendRun(t, writes("go.mod", rootModule), embeddingPackage("ui.go", "all:ui/dist"), writes("ui/package.json", `{"engines":{"node":">=22"},}`))

	text, exit := f.run("list", f.repo)

	wantNaming(t, "embedded-frontends.sh list", text, exit, 1, "ui/package.json", "not valid JSON")
}

func TestEmbeddedFrontends_LogsAPatternWithNoLiteralFolderAsMatchingNoFrontend(t *testing.T) {
	f := newFrontendRun(t, writes("go.mod", rootModule), embeddingPackage("ui.go", "*.html"), writes("package.json", builtFrontend))

	text, exit := f.run("list", f.repo)

	wantNaming(t, "embedded-frontends.sh list", text, exit, 0, "ui.go", "*.html")
	if f.output("found") != "false" {
		t.Errorf("found output = %q; want false", f.output("found"))
	}
}

func TestEmbeddedFrontends_RefusesAnUnknownModeAndATreeGitCannotList(t *testing.T) {
	f := newFrontendRun(t, goModule("", "example.com/m")...)

	unknown, unknownExit := f.run("deploy", f.repo)
	unlisted, unlistedExit := f.run("list", t.TempDir())

	wantNaming(t, "embedded-frontends.sh deploy", unknown, unknownExit, 2, "Usage")
	wantNaming(t, "embedded-frontends.sh list on a folder git cannot list", unlisted, unlistedExit, 2, "git")
}

func TestGoVersionFile_NamesTheGoModNamingTheNewestGoWhereverTheModulesSit(t *testing.T) {
	cases := []struct {
		name    string
		changes []change
		want    string
	}{
		{"a root module alone", []change{writes("go.mod", rootModule)}, "go.mod"},
		{"modules only in subfolders name the one with the newest go line", []change{writes("api/go.mod", "module example.com/api\n\ngo 1.27.5\n"), writes("worker/go.mod", "module example.com/worker\n\ngo 1.26.1\n")}, "api/go.mod"},
		{"a toolchain line counts over the go line, as setup-go reads it", []change{writes("go.mod", "module example.com/app\n\ngo 1.26\n\ntoolchain go1.27.5\n"), writes("nested/go.mod", "module example.com/nested\n\ngo 1.27.1\n")}, "go.mod"},
		{"a module under a folder whose name is not ASCII counts", []change{writes("go.mod", rootModule), writes("café/go.mod", "module example.com/cafe\n\ngo 1.27.5\n")}, "café/go.mod"},
		{"a newer module under testdata or vendor is left out", []change{writes("go.mod", rootModule), writes("testdata/x/go.mod", "module x\n\ngo 1.99\n"), writes("vendor/y/go.mod", "module y\n\ngo 1.99\n")}, "go.mod"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFrontendRun(t, c.changes...)

			text, exit := runBash(t, f.env, "go-version-file.sh", f.repo)

			if exit != 0 || f.output("file") != c.want {
				t.Errorf("go-version-file.sh file output = %q, exit %d; want %q, exit 0\n%s", f.output("file"), exit, c.want, text)
			}
		})
	}
}

func TestGoVersionFile_FailsAGoModTheCommitTracksButTheTreeLacks(t *testing.T) {
	f := newFrontendRun(t, writes("go.mod", rootModule), writes("api/go.mod", "module example.com/api\n\ngo 1.27.5\n"))
	if err := os.Remove(filepath.Join(f.repo, "api", "go.mod")); err != nil {
		t.Fatal(err)
	}

	text, exit := runBash(t, f.env, "go-version-file.sh", f.repo)

	wantNaming(t, "go-version-file.sh", text, exit, 1, "api/go.mod")
	if f.output("file") != "<unset>" {
		t.Errorf("file output = %q; want none written", f.output("file"))
	}
}

func TestGoVersionFile_FailsATreeHoldingNoGoModule(t *testing.T) {
	f := newFrontendRun(t, writes("README.md", "# app\n"))

	text, exit := runBash(t, f.env, "go-version-file.sh", f.repo)

	wantNaming(t, "go-version-file.sh", text, exit, 1, "no go.mod")
	if f.output("file") != "<unset>" {
		t.Errorf("file output = %q; want none written", f.output("file"))
	}
}
