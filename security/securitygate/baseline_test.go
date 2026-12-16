package main

// A finding a third-party artifact already carried at the base commit is recorded and does not stop, while a new finding ID, an added artifact's fixable finding and every finding in the repository's own code still stop.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// imageReport is a Trivy report holding the given results.
func imageReport(results ...string) string {
	return `{"Results":[` + strings.Join(results, ",") + `]}`
}

// goBinary is a Trivy result for a Go binary at target built from root, with each vulnerability "ID:fixed version".
func goBinary(target, root, version string, vulns ...string) string {
	var v []string
	for _, vuln := range vulns {
		id, fixed, _ := strings.Cut(vuln, ":")
		v = append(v, `{"VulnerabilityID":"`+id+`","PkgName":"stdlib","InstalledVersion":"`+version+`","FixedVersion":"`+fixed+`","Severity":"HIGH"}`)
	}
	return `{"Target":"` + target + `","Class":"lang-pkgs","Type":"gobinary","Packages":[{"Name":"` + root + `","Relationship":"root"},{"Name":"stdlib"}],"Vulnerabilities":[` + strings.Join(v, ",") + `]}`
}

// judgedFinding is a finding as the findings file holds it.
type judgedFinding struct {
	Rule                     string
	Stops, Excepted, Carried bool
}

// judgeAgainst judges base as the base commit's scan, then head against it with extra flags, and returns head's verdict and findings.
func judgeAgainst(t *testing.T, tool, base, head string, extra ...string) (int, string, []judgedFinding) {
	t.Helper()
	dir := t.TempDir()
	baseFindings := filepath.Join(dir, "base.findings.json")
	if code, out := run(t, "judge", "-tool", tool, "-report", writeTemp(t, dir, "base.json", base), "-today", "2026-12-07", "-out", baseFindings); code == 2 {
		t.Fatalf("judge of the base scan: %s", out)
	}
	headFindings := filepath.Join(dir, "head.findings.json")
	code, out := run(t, append([]string{"judge", "-tool", tool, "-report", writeTemp(t, dir, "head.json", head), "-today", "2026-12-07",
		"-out", headFindings, "-baseline", baseFindings}, extra...)...)
	var file struct{ Findings []judgedFinding }
	if code != 2 {
		raw, err := os.ReadFile(headFindings)
		if err != nil {
			t.Fatalf("judge wrote no findings file (exit %d): %s", code, out)
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
	}
	return code, out, file.Findings
}

func TestRun_JudgeStopsOnlyAThirdPartyImageFindingItsBaseArtifactDidNotCarry(t *testing.T) {
	kubectl := func(version string, vulns ...string) string {
		return goBinary("usr/local/bin/kubectl", "k8s.io/kubernetes", version, vulns...)
	}
	own := goBinary("usr/local/bin/app", "example.com/app", "v1.26.0", "CVE-2026-20:1.26.1")
	sibling := goBinary("usr/local/bin/tool", "github.com/acme/tool", "v1.0.0", "CVE-2026-70:1.0.1")
	osPackages := func(release string, packages ...string) string {
		var v []string
		for _, p := range append([]string{"busybox"}, packages...) {
			v = append(v, `{"VulnerabilityID":"CVE-2026-30","PkgName":"`+p+`","InstalledVersion":"1.37.0-r1","FixedVersion":"1.37.0-r2","Severity":"HIGH"}`)
		}
		return `{"Target":"block-kit-ci/app:x (alpine ` + release + `)","Class":"os-pkgs","Type":"alpine","Vulnerabilities":[` + strings.Join(v, ",") + `]}`
	}
	unrooted := strings.Replace(goBinary("usr/local/bin/tool", "example.com/tool", "v1.26.0", "CVE-2026-50:1.26.1"), `{"Name":"example.com/tool","Relationship":"root"},`, "", 1)
	licence := `{"Target":"OS Packages","Class":"license","Licenses":[{"Severity":"HIGH","Category":"forbidden","PkgName":"ghostscript","Name":"AGPL-3.0"}]}`
	crate := `{"Target":"usr/local/bin/app","Class":"lang-pkgs","Type":"rustbinary","Packages":[{"Name":"app","Relationship":"root"}],` +
		`"Vulnerabilities":[{"VulnerabilityID":"CVE-2026-60","PkgName":"time","InstalledVersion":"0.1.0","FixedVersion":"0.2.0","Severity":"HIGH"}]}`
	cases := []struct {
		name, base, head string
		code             int
		stops, carried   []string
	}{
		{name: "a raised binary carrying a finding ID its predecessor did not stops on that ID alone",
			base: imageReport(kubectl("v1.35.0", "CVE-2026-10:1.35.1")), head: imageReport(kubectl("v1.35.2", "CVE-2026-10:1.35.3", "CVE-2026-11:1.35.3")),
			code: 1, stops: []string{"trivy:CVE-2026-11"}, carried: []string{"trivy:CVE-2026-10"}},
		{name: "the same raise with no new finding ID passes",
			base: imageReport(kubectl("v1.35.0", "CVE-2026-10:1.35.1")), head: imageReport(kubectl("v1.35.2", "CVE-2026-10:1.35.3")),
			carried: []string{"trivy:CVE-2026-10"}},
		{name: "an unchanged image with findings passes",
			base: imageReport(kubectl("v1.35.0", "CVE-2026-10:1.35.1"), osPackages("3.22.1")), head: imageReport(kubectl("v1.35.0", "CVE-2026-10:1.35.1"), osPackages("3.22.1")),
			carried: []string{"trivy:CVE-2026-10", "trivy:CVE-2026-30"}},
		{name: "an operating system moved to a new release is the same artifact",
			base: imageReport(osPackages("3.22.1")), head: imageReport(osPackages("3.22.2")), carried: []string{"trivy:CVE-2026-30"}},
		{name: "a binary built from the repository's own module stops on a finding its base carried too",
			base: imageReport(own), head: imageReport(own), code: 1, stops: []string{"trivy:CVE-2026-20"}},
		{name: "a binary of another module of the repository's owner stops on a finding its base carried too",
			base: imageReport(sibling), head: imageReport(sibling), code: 1, stops: []string{"trivy:CVE-2026-70"}},
		{name: "an added binary stops on a fixable finding and records the rest",
			base: imageReport(kubectl("v1.35.0")), head: imageReport(kubectl("v1.35.0"), goBinary("usr/local/bin/helm", "helm.sh/helm/v3", "v1.25.0", "CVE-2026-40:1.25.1", "CVE-2026-41:")),
			code: 1, stops: []string{"trivy:CVE-2026-40"}},
		{name: "a binary the base held with no finding stops on its first",
			base: imageReport(kubectl("v1.35.0")), head: imageReport(kubectl("v1.35.2", "CVE-2026-12:1.35.3")), code: 1, stops: []string{"trivy:CVE-2026-12"}},
		{name: "a binary whose report names no module it was built from stops on a finding its base carried too",
			base: imageReport(unrooted), head: imageReport(unrooted), code: 1, stops: []string{"trivy:CVE-2026-50"}},
		{name: "a package added beside one holding the same finding ID stops on it",
			base: imageReport(osPackages("3.22.1")), head: imageReport(osPackages("3.22.1", "ssl_client")), code: 1,
			stops: []string{"trivy:CVE-2026-30"}, carried: []string{"trivy:CVE-2026-30"}},
		{name: "a binary of another language, whose own modules no go.mod lists, stops on a finding its base carried too",
			base: imageReport(crate), head: imageReport(crate), code: 1, stops: []string{"trivy:CVE-2026-60"}},
		{name: "a forbidden licence is never carried",
			base: imageReport(licence), head: imageReport(licence), code: 1, stops: []string{"trivy:license:AGPL-3.0"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, findings := judgeAgainst(t, "trivy-image", c.base, c.head, "-own-module", "example.com/app", "-owner", "Acme")

			if code != c.code {
				t.Errorf("judge = %d; want %d\n%s", code, c.code, out)
			}
			var stops, carried []string
			for _, f := range findings {
				switch {
				case f.Carried:
					carried = append(carried, f.Rule)
				case f.Stops && !f.Excepted:
					stops = append(stops, f.Rule)
					if !strings.Contains(out, "FAIL: trivy-image "+f.Rule) {
						t.Errorf("judge output does not name the stopping %s:\n%s", f.Rule, out)
					}
				}
			}
			if strings.Join(stops, " ") != strings.Join(c.stops, " ") || strings.Join(carried, " ") != strings.Join(c.carried, " ") {
				t.Errorf("stopping %q and carried %q; want stopping %q and carried %q", stops, carried, c.stops, c.carried)
			}
		})
	}
}

func TestRun_JudgeCarriesASettingsFindingOnlyInAFileTheRepositoryTakesFromAnotherProject(t *testing.T) {
	config := func(file string, ids ...string) string {
		var m []string
		for _, id := range ids {
			m = append(m, `{"ID":"`+id+`","Status":"FAIL","Severity":"HIGH"}`)
		}
		return `{"Target":"` + file + `","Class":"config","Misconfigurations":[` + strings.Join(m, ",") + `]}`
	}
	cases := []struct {
		name, base, head string
		code             int
		naming           string
	}{
		{name: "a vendored chart carrying the settings finding its base carried passes",
			base: imageReport(config("charts/app.yaml", "KSV-0041")), head: imageReport(config("charts/app.yaml", "KSV-0041"))},
		{name: "a file the repository writes stops on a finding its base carried too",
			base: imageReport(config("deploy/pod.yaml", "KSV-0017")), head: imageReport(config("deploy/pod.yaml", "KSV-0017")), code: 1, naming: "KSV-0017 on deploy/pod.yaml"},
		{name: "a vendored chart gaining a finding ID stops on it",
			base: imageReport(config("charts/app.yaml", "KSV-0041")), head: imageReport(config("charts/app.yaml", "KSV-0041", "KSV-0056")), code: 1, naming: "KSV-0056 on charts/app.yaml"},
		{name: "an added vendored chart stops at the gate's severity",
			base: imageReport(), head: imageReport(config("charts/app.yaml", "KSV-0041")), code: 1, naming: "KSV-0041 on charts/app.yaml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			list := writeTemp(t, t.TempDir(), "third-party", "charts/app.yaml\n")

			code, out, _ := judgeAgainst(t, "trivy-config", c.base, c.head, "-third-party", list)

			if code != c.code || !strings.Contains(out, c.naming) {
				t.Errorf("judge = %d; want %d naming %q\n%s", code, c.code, c.naming, out)
			}
		})
	}
}

func TestRun_JudgeRefusesAThirdPartyListItCannotReadToTheEnd(t *testing.T) {
	report := imageReport(`{"Target":"charts/app.yaml","Class":"config","Misconfigurations":[{"ID":"KSV-0041","Status":"FAIL","Severity":"HIGH"}]}`)
	list := writeTemp(t, t.TempDir(), "third-party", strings.Repeat("x", 70_000)+"\ncharts/app.yaml\n")

	code, out, _ := judgeAgainst(t, "trivy-config", report, report, "-third-party", list)

	if code != 2 || !strings.Contains(out, "-third-party") {
		t.Errorf("judge = %d; want 2 naming -third-party rather than judging with the files before an unreadable line\n%s", code, out)
	}
}

func TestRun_JudgeRefusesABaselineForAScannerWithNoArtifactToMatch(t *testing.T) {
	dir := t.TempDir()
	report := writeTemp(t, dir, "report.json", `[]`)

	code, out := run(t, "judge", "-tool", "gitleaks", "-report", report, "-out", filepath.Join(dir, "f.json"), "-baseline", report)

	if code != 2 || !strings.Contains(out, "baseline") {
		t.Errorf("judge = %d, %q; want 2 naming the baseline", code, out)
	}
}

func TestRun_JudgeCarriesAFindingInAnotherProjectsBaseImageLayersWhateverItsLanguage(t *testing.T) {
	const upstream, own = "sha256:" + "a1", "sha256:" + "b2"
	npm := func(layer string, ids ...string) string {
		var v []string
		for _, id := range ids {
			v = append(v, `{"VulnerabilityID":"`+id+`","PkgName":"cross-spawn","InstalledVersion":"7.0.3","FixedVersion":"7.0.5","Severity":"HIGH","Layer":{"DiffID":"`+layer+`"}}`)
		}
		return `{"Target":"Node.js","Class":"lang-pkgs","Type":"node-pkg","Vulnerabilities":[` + strings.Join(v, ",") + `]}`
	}
	ownBinary := strings.Replace(goBinary("usr/local/bin/app", "example.com/app", "v1.26.0", "CVE-2026-20:1.26.1"), `"Severity":"HIGH"`, `"Severity":"HIGH","Layer":{"DiffID":"`+upstream+`"}`, 1)
	cases := []struct {
		name, base, head string
		code             int
		stops, carried   []string
	}{
		{name: "a package in the base image's layers carrying the ID its base carried passes",
			base: imageReport(npm(upstream, "CVE-2026-70")), head: imageReport(npm(upstream, "CVE-2026-70")), carried: []string{"trivy:CVE-2026-70"}},
		{name: "a package in the base image's layers stops on a finding ID its base did not carry",
			base: imageReport(npm(upstream, "CVE-2026-70")), head: imageReport(npm(upstream, "CVE-2026-70", "CVE-2026-71")), code: 1,
			stops: []string{"trivy:CVE-2026-71"}, carried: []string{"trivy:CVE-2026-70"}},
		{name: "the same package in a layer the repository's Dockerfile adds stops on the ID its base carried",
			base: imageReport(npm(own, "CVE-2026-70")), head: imageReport(npm(own, "CVE-2026-70")), code: 1, stops: []string{"trivy:CVE-2026-70"}},
		{name: "a binary of the repository's own module stays strict in the base image's layers",
			base: imageReport(ownBinary), head: imageReport(ownBinary), code: 1, stops: []string{"trivy:CVE-2026-20"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, findings := judgeAgainst(t, "trivy-image", c.base, c.head, "-own-module", "example.com/app", "-third-party-layer", upstream)

			if code != c.code {
				t.Errorf("judge = %d; want %d\n%s", code, c.code, out)
			}
			var stops, carried []string
			for _, f := range findings {
				switch {
				case f.Carried:
					carried = append(carried, f.Rule)
				case f.Stops && !f.Excepted:
					stops = append(stops, f.Rule)
				}
			}
			if strings.Join(stops, " ") != strings.Join(c.stops, " ") || strings.Join(carried, " ") != strings.Join(c.carried, " ") {
				t.Errorf("stopping %q and carried %q; want stopping %q and carried %q", stops, carried, c.stops, c.carried)
			}
		})
	}
}

func TestRun_JudgeRefusesALayerListOutsideAnImageBaseline(t *testing.T) {
	report := imageReport()

	code, out, _ := judgeAgainst(t, "trivy-config", report, report, "-third-party-layer", "sha256:a1")

	if code != 2 || !strings.Contains(out, "-third-party-layer names image layers") {
		t.Errorf("judge = %d; want 2 saying -third-party-layer names image layers\n%s", code, out)
	}
}

func TestRun_JudgeRefusesABaselineForTheSBOMScanNoGateJudgesAgainstABaseCommit(t *testing.T) {
	code, out, _ := judgeAgainst(t, "trivy-sbom", imageReport(), imageReport(), "-own-module", "example.com/app")

	if code != 2 || !strings.Contains(out, "-baseline") {
		t.Errorf("judge = %d; want 2 naming -baseline\n%s", code, out)
	}
}

func TestRun_JudgeRefusesAnImageBaselineNamingNoModuleTheRepositoryBuilds(t *testing.T) {
	kubectl := imageReport(goBinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "v1.35.0", "CVE-2026-10:1.35.1"))

	code, out, _ := judgeAgainst(t, "trivy-image", kubectl, kubectl)

	if code != 2 || !strings.Contains(out, "-own-module") {
		t.Errorf("judge = %d; want 2 naming -own-module, since with none every Go binary would read as another project's\n%s", code, out)
	}
}

func TestRun_JudgeCarriesAFindingInAFileDownloadedAtAPinnedChecksumAtBothCommits(t *testing.T) {
	rust := func(target string, ids ...string) string {
		var v []string
		for _, id := range ids {
			v = append(v, `{"VulnerabilityID":"`+id+`","PkgName":"openssl","InstalledVersion":"0.10.60","FixedVersion":"0.10.72","Severity":"HIGH"}`)
		}
		return `{"Target":"` + target + `","Class":"lang-pkgs","Type":"rust-binary","Vulnerabilities":[` + strings.Join(v, ",") + `]}`
	}
	ownBinary := goBinary("usr/local/bin/app", "example.com/app", "v1.26.0", "CVE-2026-20:1.26.1")
	cases := []struct {
		name, base, head string
		code             int
		stops, carried   []string
	}{
		{name: "a downloaded binary in another language carrying the ID its base carried passes",
			base: imageReport(rust("usr/local/bin/tool", "CVE-2026-80")), head: imageReport(rust("usr/local/bin/tool", "CVE-2026-80")), carried: []string{"trivy:CVE-2026-80"}},
		{name: "a downloaded binary raised to a version with a new finding ID stops on that ID alone",
			base: imageReport(rust("usr/local/bin/tool", "CVE-2026-80")), head: imageReport(rust("usr/local/bin/tool", "CVE-2026-80", "CVE-2026-81")), code: 1,
			stops: []string{"trivy:CVE-2026-81"}, carried: []string{"trivy:CVE-2026-80"}},
		{name: "a binary no download names stops on the ID its base carried",
			base: imageReport(rust("usr/local/bin/other", "CVE-2026-80")), head: imageReport(rust("usr/local/bin/other", "CVE-2026-80")), code: 1, stops: []string{"trivy:CVE-2026-80"}},
		{name: "a binary of the repository's own module stays strict when a download names it",
			base: imageReport(ownBinary), head: imageReport(ownBinary), code: 1, stops: []string{"trivy:CVE-2026-20"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, findings := judgeAgainst(t, "trivy-image", c.base, c.head, "-own-module", "example.com/app",
				"-downloaded-file", "usr/local/bin/tool", "-downloaded-file", "usr/local/bin/app")

			if code != c.code {
				t.Errorf("judge = %d; want %d\n%s", code, c.code, out)
			}
			var stops, carried []string
			for _, f := range findings {
				switch {
				case f.Carried:
					carried = append(carried, f.Rule)
				case f.Stops && !f.Excepted:
					stops = append(stops, f.Rule)
				}
			}
			if strings.Join(stops, " ") != strings.Join(c.stops, " ") || strings.Join(carried, " ") != strings.Join(c.carried, " ") {
				t.Errorf("stopping %q and carried %q; want stopping %q and carried %q", stops, carried, c.stops, c.carried)
			}
		})
	}
}

func TestRun_JudgeRefusesADownloadedFileOutsideAnImageBaselineOrNamingNoPath(t *testing.T) {
	report := imageReport()
	cases := []struct {
		name, tool, file, naming string
	}{
		{name: "a settings scan reads no downloaded file", tool: "trivy-config", file: "usr/local/bin/tool", naming: "-downloaded-file names files in an image, which only trivy-image reads"},
		{name: "an empty path names no file", tool: "trivy-image", file: "", naming: "an empty path names no downloaded file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			extra := []string{"-downloaded-file", c.file}
			if c.tool == "trivy-image" {
				extra = append(extra, "-own-module", "example.com/app")
			}

			code, out, _ := judgeAgainst(t, c.tool, report, report, extra...)

			if code != 2 || !strings.Contains(out, c.naming) {
				t.Errorf("judge -tool %s -downloaded-file %q = %d; want 2 saying %q\n%s", c.tool, c.file, code, c.naming, out)
			}
		})
	}
}

func TestRun_JudgeRefusesAnEmptyOwnModule(t *testing.T) {
	kubectl := imageReport(goBinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "v1.35.0", "CVE-2026-10:1.35.1"))

	code, out, _ := judgeAgainst(t, "trivy-image", kubectl, kubectl, "-own-module", "")

	if code != 2 || !strings.Contains(out, "-own-module") {
		t.Errorf("judge -own-module \"\" = %d; want 2 naming -own-module, since an empty name matches no binary\n%s", code, out)
	}
}

func TestRun_JudgeCarriesNoFindingWhoseExceptionItRefuses(t *testing.T) {
	kubectl := imageReport(goBinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "v1.35.0", "CVE-2026-10:1.35.1"))
	exceptions := writeTemp(t, t.TempDir(), "exceptions.yaml", "exceptions:\n  - rule: trivy:CVE-2026-10\n    object: stdlib@v1.35.0\n    reason: r\n    proof: https://example.com/issue\n    expires: 2026-12-31\n")

	code, out, findings := judgeAgainst(t, "trivy-image", kubectl, kubectl, "-exceptions", exceptions, "-refuse-fixable-exceptions", "-own-module", "example.com/app")

	if code != 1 || len(findings) != 1 || findings[0].Carried || !strings.Contains(out, "is refused") {
		t.Errorf("judge = %d, %+v; want 1 with the refused finding not carried\n%s", code, findings, out)
	}
}

func TestRun_ReportCountsACarriedFindingWithoutStoppingTheRun(t *testing.T) {
	kubectl := imageReport(goBinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "v1.35.0", "CVE-2026-10:1.35.1"))
	findings := t.TempDir()
	base := filepath.Join(t.TempDir(), "base.findings.json")
	if code, out := run(t, "judge", "-tool", "trivy-image", "-report", writeTemp(t, t.TempDir(), "r.json", kubectl), "-out", base); code == 2 {
		t.Fatal(out)
	}
	run(t, "judge", "-tool", "trivy-image", "-report", writeTemp(t, t.TempDir(), "r.json", kubectl), "-baseline", base, "-own-module", "example.com/app",
		"-out", filepath.Join(findings, "trivy-image", "trivy-image.findings.json"))

	code, text, _ := report(t, findings, `{"image":"success"}`, `[]`, "trivy-image")

	if code != 0 || !strings.Contains(text, "1 carried") {
		t.Errorf("report = %d; want a pass counting the carried finding\n%s", code, text)
	}
}
