package main

// The report joins every gate's result, every scanner's findings, the pinned tools and the pushed images into one security-report.json, passing only when every gate passed and no finding stops the run; the coverage gate compares merged profiles with the floor.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := Run(args, &out, &out)
	return code, out.String()
}

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const pins = `# name version kind url member sha256
gitleaks 8.30.1 tar https://example.com/gitleaks.tar.gz gitleaks 88f91962aa2f93ac6ab281d553b9e125f5197bbbce38f9f2437f7299c32e5509
semgrep 1.188.0 image docker.io/semgrep/semgrep:1.188.0 - 6b9720fe4840fd9469f9189ce61a8cfa5ff6200c786e7ef5a822c3ec58f880c8
`

func judgedInto(t *testing.T, dir, tool, report string, flags ...string) {
	t.Helper()
	in := writeTemp(t, t.TempDir(), "report.json", report)
	args := []string{"judge", "-tool", tool, "-report", in, "-today", "2026-12-07", "-out", filepath.Join(dir, tool, tool+".findings.json")}
	if code, out := run(t, append(args, flags...)...); code == 2 {
		t.Fatalf("judge %s: %s", tool, out)
	}
}

type reportFile struct {
	Schema     string `json:"schema"`
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Run        string `json:"run"`
	Tools      []struct {
		Name, Version, Pin string
	} `json:"tools"`
	Findings []struct {
		Tool, Severity string
		Count          int
		Stopping       bool
	} `json:"findings"`
	Gates  map[string]string `json:"gates"`
	Images []struct {
		Name   string
		Digest *string
		SBOM   string
	} `json:"images"`
	ScannedImages []struct {
		Image    string
		Findings []Finding
	} `json:"scanned_images"`
	Failures []string `json:"failures"`
	Verdict  string   `json:"verdict"`
}

func report(t *testing.T, findings, gates, images string, expect string) (int, string, reportFile) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "security-report.json")
	code, text := run(t, "report", "-findings", findings, "-tools", writeTemp(t, dir, "tools.pin", pins),
		"-gates", gates, "-images", images, "-expect", expect,
		"-repository", "mitstack-eu/example", "-commit", "0123456789abcdef0123456789abcdef01234567", "-run", "https://github.com/mitstack-eu/example/actions/runs/1",
		"-out", out)
	var rep reportFile
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("report wrote no security-report.json (exit %d): %s", code, text)
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("security-report.json is no JSON: %v\n%s", err, raw)
	}
	return code, text, rep
}

func TestRun_ReportPassesWhenEveryGatePassedAndNoFindingStops(t *testing.T) {
	findings := t.TempDir()
	judgedInto(t, findings, "gitleaks", `[]`)
	judgedInto(t, findings, "zizmor", `[{"ident":"template-injection","determinations":{"severity":"Low"},"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":"a.yml"}}}}]}]`)

	code, text, rep := report(t, findings, `{"build":"success","security":"success","push":"skipped"}`,
		`[{"name":"app","digest":"sha256:abc","sbom":"app.cdx.json"}]`, "gitleaks,zizmor")

	if code != 0 || rep.Verdict != "pass" {
		t.Errorf("report = %d, verdict %q; want 0 and pass\n%s", code, rep.Verdict, text)
	}
	if rep.Schema != "1" || rep.Repository != "mitstack-eu/example" || rep.Commit != "0123456789abcdef0123456789abcdef01234567" || !strings.HasSuffix(rep.Run, "/runs/1") {
		t.Errorf("report header = %q %q %q %q; want schema 1 and the repository, commit and run passed in", rep.Schema, rep.Repository, rep.Commit, rep.Run)
	}
	if len(rep.Tools) != 2 || rep.Tools[0].Name != "gitleaks" || rep.Tools[0].Version != "8.30.1" || !strings.HasPrefix(rep.Tools[0].Pin, "88f91962") {
		t.Errorf("report tools = %+v; want each pinned tool with its version and digest", rep.Tools)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Tool != "zizmor" || rep.Findings[0].Severity != "low" || rep.Findings[0].Count != 1 || rep.Findings[0].Stopping {
		t.Errorf("report findings = %+v; want one low zizmor finding that does not stop", rep.Findings)
	}
	if len(rep.Images) != 1 || rep.Images[0].Digest == nil || *rep.Images[0].Digest != "sha256:abc" || rep.Images[0].SBOM != "app.cdx.json" {
		t.Errorf("report images = %+v; want app with its digest and SBOM", rep.Images)
	}
	for _, want := range []string{"pass", "gitleaks 8.30.1", "zizmor"} {
		if !strings.Contains(text, want) {
			t.Errorf("report summary does not name %q:\n%s", want, text)
		}
	}
}

func TestRun_ReportFailsOnAFailedGateAStoppingFindingOrAMissingScan(t *testing.T) {
	cases := []struct {
		name, gates, expect string
		secret              bool
		naming              string
	}{
		{name: "a failed gate", gates: `{"build":"failure","security":"success"}`, expect: "gitleaks", naming: "build"},
		{name: "a cancelled gate", gates: `{"build":"success","security":"cancelled"}`, expect: "gitleaks", naming: "security"},
		{name: "a stopping finding", gates: `{"build":"success"}`, expect: "gitleaks", secret: true, naming: "gitleaks"},
		{name: "a scan whose findings never arrived", gates: `{"build":"success"}`, expect: "gitleaks,semgrep", naming: "semgrep"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			findings := t.TempDir()
			leak := `[]`
			if c.secret {
				leak = `[{"RuleID":"aws-access-token","File":"config.env"}]`
			}
			judgedInto(t, findings, "gitleaks", leak)

			code, text, rep := report(t, findings, c.gates, `[{"name":"app","digest":"","sbom":"app.cdx.json"}]`, c.expect)

			if code != 1 || rep.Verdict != "fail" || !strings.Contains(text, c.naming) {
				t.Errorf("report = %d, verdict %q; want 1 and fail naming %q\n%s", code, rep.Verdict, c.naming, text)
			}
			if len(rep.Images) != 1 || rep.Images[0].Digest != nil {
				t.Errorf("report images = %+v; want app with no digest, since nothing was pushed", rep.Images)
			}
		})
	}
}

func TestRun_ReportListsEachScannedImageWithItsFindingsAndNamesTheImageAFindingStops(t *testing.T) {
	const clean, stopped = "registry.example.com/clean:1.0.0", "registry.example.com/app:1.2.3"
	findings := t.TempDir()
	judgedInto(t, findings, "gitleaks", `[]`)
	judgedInto(t, filepath.Join(findings, "1"), "trivy-image", `{"Results":[]}`, "-image", clean)
	judgedInto(t, filepath.Join(findings, "2"), "trivy-image", `{"Results":[{"Target":"usr/bin/app","Vulnerabilities":[
	  {"VulnerabilityID":"CVE-2026-1","PkgName":"stdlib","InstalledVersion":"v1.26.0","FixedVersion":"1.26.1","Severity":"HIGH"},
	  {"VulnerabilityID":"CVE-2026-2","PkgName":"stdlib","InstalledVersion":"v1.26.0","Severity":"LOW"}]}]}`, "-image", stopped)

	code, text, rep := report(t, findings, `{}`, `[]`, "gitleaks,trivy-image")

	if code != 1 || len(rep.ScannedImages) != 2 || rep.ScannedImages[0].Image != clean || rep.ScannedImages[1].Image != stopped {
		t.Fatalf("report = %d, scanned images %+v; want 1 and both images, and none for a scan of no image\n%s", code, rep.ScannedImages, text)
	}
	if none := rep.ScannedImages[0].Findings; none == nil || len(none) != 0 {
		t.Errorf("the clean image's findings = %#v; want an empty list", none)
	}
	if got := rep.ScannedImages[1].Findings; len(got) != 2 || got[0].Rule != "trivy:CVE-2026-1" || !got[0].Stops || got[1].Rule != "trivy:CVE-2026-2" || got[1].Stops {
		t.Errorf("the other image's findings = %+v; want CVE-2026-1, which stops, and CVE-2026-2, which does not", got)
	}
	if want := "trivy-image: trivy:CVE-2026-1 on stdlib@v1.26.0 in " + stopped + " (high) stops the run"; len(rep.Failures) != 1 || rep.Failures[0] != want {
		t.Errorf("failures = %q; want %q alone", rep.Failures, want)
	}
	for _, want := range []string{"image " + clean + ": 0 finding(s)", "image " + stopped + ": 2 finding(s), 0 excepted, 0 carried, 1 stopping"} {
		if !strings.Contains(text, want) {
			t.Errorf("report summary does not name %q:\n%s", want, text)
		}
	}
}

func TestRun_CoverageComparesTheMergedProfilesWithTheFloor(t *testing.T) {
	dir := t.TempDir()
	a := writeTemp(t, dir, "a.out", "mode: set\nexample.com/a/a.go:3.10,5.2 3 1\nexample.com/a/a.go:7.10,9.2 1 0\n")
	b := writeTemp(t, dir, "b.out", "mode: set\nexample.com/b/b.go:3.10,5.2 4 0\n")
	cases := []struct {
		floor  string
		code   int
		naming string
	}{
		{"37.5", 0, "37.5%"},
		{"40", 1, "below the floor of 40%"},
		{"0", 0, "37.5%"},
	}
	for _, c := range cases {
		code, out := run(t, "coverage", "-floor", c.floor, a, b)

		if code != c.code || !strings.Contains(out, c.naming) {
			t.Errorf("coverage -floor %s = %d, %q; want %d naming %q", c.floor, code, out, c.code, c.naming)
		}
	}
	if code, out := run(t, "coverage", "-floor", "10"); code != 2 {
		t.Errorf("coverage with no profile = %d, %q; want 2, since a missing report fails the gate", code, out)
	}
	if code, out := run(t, "coverage", "-floor", "10", filepath.Join(dir, "absent.out")); code != 2 {
		t.Errorf("coverage of a missing profile = %d, %q; want 2", code, out)
	}
}

func TestRun_CoverageWritesTheMeasuredFigureAsAnOutputWhetherOrNotItMeetsTheFloor(t *testing.T) {
	dir := t.TempDir()
	profile := writeTemp(t, dir, "a.out", "mode: set\nexample.com/a/a.go:3.10,5.2 3 1\nexample.com/a/a.go:7.10,9.2 5 0\n")
	for _, c := range []struct {
		floor string
		code  int
	}{{"37.5", 0}, {"37.6", 1}} {
		output := writeTemp(t, t.TempDir(), "github-output", "earlier=kept\n")

		code, out := run(t, "coverage", "-floor", c.floor, "-output", output, profile)

		got, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if code != c.code || string(got) != "earlier=kept\ncoverage=37.5\n" {
			t.Errorf("coverage -floor %s -output = %d, %q, file %q; want %d and coverage=37.5 appended", c.floor, code, out, got, c.code)
		}
	}
}
