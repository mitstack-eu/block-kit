package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type reportTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Pin     string `json:"pin"`
}

type reportFindings struct {
	Tool     string `json:"tool"`
	Severity string `json:"severity"`
	Count    int    `json:"count"`
	Excepted int    `json:"excepted"`
	Carried  int    `json:"carried"`
	Stopping bool   `json:"stopping"`
}

type reportImage struct {
	Name   string  `json:"name"`
	Digest *string `json:"digest"`
	SBOM   string  `json:"sbom"`
}

// scannedImage is one image a scan read, a clean one included.
type scannedImage struct {
	Image    string    `json:"image"`
	Findings []Finding `json:"findings"`
}

type securityReport struct {
	Schema        string            `json:"schema"`
	Repository    string            `json:"repository"`
	Commit        string            `json:"commit"`
	Run           string            `json:"run"`
	Tools         []reportTool      `json:"tools"`
	Findings      []reportFindings  `json:"findings"`
	Exceptions    []Exception       `json:"exceptions"`
	Gates         map[string]string `json:"gates"`
	Images        []reportImage     `json:"images"`
	ScannedImages []scannedImage    `json:"scanned_images,omitempty"`
	Failures      []string          `json:"failures"`
	Verdict       string            `json:"verdict"`
}

func readPins(path string) ([]reportTool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tools []reportTool
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if len(f) != 6 {
			return nil, fmt.Errorf("%s: %q holds %d fields, not name version kind url member sha256", path, sc.Text(), len(f))
		}
		tools = append(tools, reportTool{Name: f[0], Version: f[1], Pin: f[5]})
	}
	return tools, sc.Err()
}

// readFindings joins every findings file under dir by scanner, so each image's own image scan counts, and lists each image a file names.
func readFindings(dir string) (map[string]findingsFile, []scannedImage, error) {
	files := map[string]findingsFile{}
	var images []scannedImage
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".findings.json") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var f findingsFile
		if err := strictJSON(raw, &f); err != nil || f.Tool == "" {
			return fmt.Errorf("%s is no findings file: %v", path, err)
		}
		if f.Image != "" {
			for i := range f.Findings {
				f.Findings[i].image = f.Image
			}
			images = append(images, scannedImage{Image: f.Image, Findings: append([]Finding{}, f.Findings...)})
		}
		if prev, ok := files[f.Tool]; ok {
			prev.Findings = append(prev.Findings, f.Findings...)
			prev.Exceptions = append(prev.Exceptions, f.Exceptions...)
			f = prev
		}
		files[f.Tool] = f
		return nil
	})
	return files, images, err
}

func runReport(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("report", stderr)
	findingsDir := fs.String("findings", "", "the directory holding every judged scan's findings file")
	pins := fs.String("tools", "", "security/tools.pin")
	gatesJSON := fs.String("gates", "{}", "each gate job's result, as a JSON object")
	imagesJSON := fs.String("images", "[]", "each image's name, pushed digest and SBOM file, as a JSON list")
	expect := fs.String("expect", "", "the comma-separated scanners whose findings must be present")
	rep := securityReport{Schema: "1"}
	fs.StringVar(&rep.Repository, "repository", "", "owner/name of the repository scanned")
	fs.StringVar(&rep.Commit, "commit", "", "the commit scanned")
	fs.StringVar(&rep.Run, "run", "", "the URL of the run")
	out := fs.String("out", "security-report.json", "where the report is written")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var err error
	if rep.Tools, err = readPins(*pins); err != nil {
		fmt.Fprintf(stderr, "ERROR: reading the pinned tools: %v\n", err)
		return 2
	}
	if err := json.Unmarshal([]byte(*gatesJSON), &rep.Gates); err != nil {
		fmt.Fprintf(stderr, "ERROR: -gates is no JSON object: %v\n", err)
		return 2
	}
	var images []struct{ Name, Digest, SBOM string }
	if err := json.Unmarshal([]byte(*imagesJSON), &images); err != nil {
		fmt.Fprintf(stderr, "ERROR: -images is no JSON list: %v\n", err)
		return 2
	}
	files, scanned, err := readFindings(*findingsDir)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: reading the findings: %v\n", err)
		return 2
	}
	rep.ScannedImages = scanned

	for _, img := range images {
		entry := reportImage{Name: img.Name, SBOM: img.SBOM}
		if img.Digest != "" {
			digest := img.Digest
			entry.Digest = &digest
		}
		rep.Images = append(rep.Images, entry)
	}
	gates := make([]string, 0, len(rep.Gates))
	for g := range rep.Gates {
		gates = append(gates, g)
	}
	sort.Strings(gates)
	for _, g := range gates {
		if r := rep.Gates[g]; r != "success" && r != "skipped" {
			rep.Failures = append(rep.Failures, fmt.Sprintf("the %s gate ended %s", g, r))
		}
	}
	for _, tool := range strings.Split(*expect, ",") {
		if tool = strings.TrimSpace(tool); tool == "" {
			continue
		}
		if _, ok := files[tool]; !ok {
			rep.Failures = append(rep.Failures, fmt.Sprintf("the %s scan left no findings, so it did not run to the end", tool))
		}
	}
	tools := make([]string, 0, len(files))
	for t := range files {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	for _, t := range tools {
		f := files[t]
		bySeverity := map[string]*reportFindings{}
		var order []string
		for _, finding := range f.Findings {
			s, ok := bySeverity[finding.Severity]
			if !ok {
				s = &reportFindings{Tool: t, Severity: finding.Severity}
				bySeverity[finding.Severity] = s
				order = append(order, finding.Severity)
			}
			s.Count++
			switch finding.state() {
			case "excepted":
				s.Excepted++
			case "carried":
				s.Carried++
			case "stopping":
				s.Stopping = true
				object := finding.Object
				if finding.image != "" {
					object += " in " + finding.image
				}
				rep.Failures = append(rep.Failures, fmt.Sprintf("%s: %s on %s (%s) stops the run", t, finding.Rule, object, finding.Severity))
			}
		}
		for _, sev := range order {
			rep.Findings = append(rep.Findings, *bySeverity[sev])
		}
		rep.Exceptions = append(rep.Exceptions, f.Exceptions...)
	}
	rep.Verdict = "pass"
	if len(rep.Failures) > 0 {
		rep.Verdict = "fail"
	}
	if err := writeJSON(*out, rep); err != nil {
		fmt.Fprintf(stderr, "ERROR: writing %s: %v\n", *out, err)
		return 2
	}

	fmt.Fprintf(stdout, "security report for %s at %s: %s\n", rep.Repository, rep.Commit, rep.Verdict)
	for _, t := range rep.Tools {
		fmt.Fprintf(stdout, "  tool %s %s\n", t.Name, t.Version)
	}
	for _, f := range rep.Findings {
		fmt.Fprintf(stdout, "  %s: %d %s finding(s), %d excepted, %d carried from the base commit, stopping %v\n", f.Tool, f.Count, f.Severity, f.Excepted, f.Carried, f.Stopping)
	}
	for _, i := range rep.ScannedImages {
		states := map[string]int{}
		for _, f := range i.Findings {
			states[f.state()]++
		}
		fmt.Fprintf(stdout, "  image %s: %d finding(s), %d excepted, %d carried, %d stopping\n", i.Image, len(i.Findings), states["excepted"], states["carried"], states["stopping"])
	}
	for _, e := range rep.Exceptions {
		fmt.Fprintf(stdout, "  exception %s on %s until %s: %s\n", e.Rule, e.Object, e.Expires, e.Proof)
	}
	for _, f := range rep.Failures {
		fmt.Fprintf(stdout, "FAIL: %s\n", f)
	}
	if rep.Verdict == "fail" {
		return 1
	}
	return 0
}
