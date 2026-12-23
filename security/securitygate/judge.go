package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Finding is one scanner result under the standard's stop rule for that scanner, naming the artifact and layer it sits in and whether the base commit held it there.
type Finding struct {
	Tool     string `json:"tool"`
	Rule     string `json:"rule"`
	Object   string `json:"object"`
	Severity string `json:"severity"`
	Stops    bool   `json:"stops"`
	Excepted bool   `json:"excepted"`
	Fixed    string `json:"fixed,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Carried  bool   `json:"carried,omitempty"`
	Layer    string `json:"layer,omitempty"`
	module   string
	image    string
}

// state puts excepted before carried before stopping, so an accepted or carried finding never counts as stopping the run.
func (f Finding) state() string {
	switch {
	case f.Excepted:
		return "excepted"
	case f.Carried:
		return "carried"
	case f.Stops:
		return "stopping"
	}
	return "recorded"
}

// Result is what judge read from one report; Counted says the scanner reports how many files it read.
type Result struct {
	Findings []Finding
	Scanned  int
	Counted  bool
}

// findingsFile is what judge writes for the report command to join; Image is the image scanned, where the scan read one.
type findingsFile struct {
	Tool       string      `json:"tool"`
	Image      string      `json:"image,omitempty"`
	Scanned    *int        `json:"scanned"`
	Findings   []Finding   `json:"findings"`
	Exceptions []Exception `json:"exceptions"`
}

var judges = map[string]func([]byte) (Result, error){
	"gitleaks":     judgeGitleaks,
	"osv-scanner":  judgeOSV,
	"govulncheck":  judgeGovulncheck,
	"trivy-image":  judgeTrivyImage,
	"trivy-sbom":   judgeTrivyImage,
	"trivy-config": judgeTrivyConfig,
	"semgrep":      judgeSemgrep,
	"zizmor":       judgeZizmor,
}

func judge(tool string, report []byte) (Result, error) {
	j, ok := judges[tool]
	if !ok {
		return Result{}, fmt.Errorf("no stop rule is defined for the scanner %q", tool)
	}
	if len(bytes.TrimSpace(report)) == 0 {
		return Result{}, errors.New("the report is empty")
	}
	res, err := j(report)
	if err != nil {
		return Result{}, fmt.Errorf("reading the %s report: %w", tool, err)
	}
	for i := range res.Findings {
		res.Findings[i].Tool = tool
	}
	return res, nil
}

// strictJSON decodes one JSON value and refuses trailing data, so a truncated or concatenated report is not half read.
func strictJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the report")
	}
	return nil
}

func judgeGitleaks(raw []byte) (Result, error) {
	var leaks []struct {
		RuleID string
		File   string
	}
	if err := strictJSON(raw, &leaks); err != nil {
		return Result{}, err
	}
	var res Result
	for _, l := range leaks {
		res.Findings = append(res.Findings, Finding{Rule: "gitleaks:" + l.RuleID, Object: l.File, Severity: "secret", Stops: true})
	}
	return res, nil
}

func judgeOSV(raw []byte) (Result, error) {
	var rep struct {
		Results *[]struct {
			Packages []struct {
				Package struct {
					Name, Version string
				}
				Vulnerabilities []struct {
					ID       string
					Affected []osvAffected
				}
				Groups []struct {
					IDs         []string
					MaxSeverity string `json:"max_severity"`
				}
			}
		}
	}
	if err := strictJSON(raw, &rep); err != nil {
		return Result{}, err
	}
	if rep.Results == nil {
		return Result{}, errors.New("no results list")
	}
	var res Result
	for _, r := range *rep.Results {
		for _, p := range r.Packages {
			for _, v := range p.Vulnerabilities {
				severity := "unknown"
				for _, g := range p.Groups {
					for _, id := range g.IDs {
						if id == v.ID {
							severity = cvssSeverity(g.MaxSeverity)
						}
					}
				}
				res.Findings = append(res.Findings, Finding{Rule: "osv:" + v.ID, Object: p.Package.Name + "@" + p.Package.Version, Severity: severity, Stops: true,
					Fixed: osvFixed(v.Affected, p.Package.Name)})
			}
		}
	}
	return res, nil
}

type osvAffected struct {
	Package struct {
		Name string
	}
	Ranges []struct {
		Type   string
		Events []struct {
			Fixed string
		}
	}
}

// osvFixed lists every released version the advisory names as fixing the package, since each release line may have its own.
func osvFixed(affected []osvAffected, pkg string) string {
	var fixed []string
	for _, a := range affected {
		if a.Package.Name != pkg {
			continue
		}
		for _, r := range a.Ranges {
			// A GIT range's fix is a commit, which no caller can upgrade to.
			if r.Type == "GIT" {
				continue
			}
			for _, e := range r.Events {
				if e.Fixed != "" && !slices.Contains(fixed, e.Fixed) {
					fixed = append(fixed, e.Fixed)
				}
			}
		}
	}
	return strings.Join(fixed, ", ")
}

func cvssSeverity(score string) string {
	s, err := strconv.ParseFloat(score, 64)
	switch {
	case err != nil || s <= 0:
		return "unknown"
	case s >= 9:
		return "critical"
	case s >= 7:
		return "high"
	case s >= 4:
		return "medium"
	}
	return "low"
}

// judgeGovulncheck stops only on a vulnerable function the code calls; a vulnerable package merely imported or required is reported.
func judgeGovulncheck(raw []byte) (Result, error) {
	type frame struct {
		Module, Version, Package, Function string
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var (
		res     Result
		sawHead bool
		index   = map[string]int{}
	)
	for {
		var msg struct {
			Config *struct {
				ScannerName string `json:"scanner_name"`
			}
			Finding *struct {
				OSV          string
				FixedVersion string `json:"fixed_version"`
				Trace        []frame
			}
		}
		err := dec.Decode(&msg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Result{}, err
		}
		if msg.Config != nil && msg.Config.ScannerName == "govulncheck" {
			sawHead = true
		}
		if msg.Finding == nil || len(msg.Finding.Trace) == 0 {
			continue
		}
		sawHead = true
		top := msg.Finding.Trace[0]
		reach := "required"
		if top.Package != "" {
			reach = "imported"
		}
		if top.Function != "" {
			reach = "called"
		}
		key := msg.Finding.OSV + " " + top.Module
		i, seen := index[key]
		if !seen {
			i = len(res.Findings)
			index[key] = i
			res.Findings = append(res.Findings, Finding{Rule: "govulncheck:" + msg.Finding.OSV, Object: top.Module + "@" + top.Version})
		}
		if msg.Finding.FixedVersion != "" {
			res.Findings[i].Fixed = msg.Finding.FixedVersion
		}
		if reachOrder(reach) > reachOrder(res.Findings[i].Severity) {
			res.Findings[i].Severity = reach
			res.Findings[i].Stops = reach == "called"
		}
	}
	if !sawHead {
		return Result{}, errors.New("neither a govulncheck config message nor a finding, so this is no govulncheck stream")
	}
	return res, nil
}

func reachOrder(reach string) int {
	return map[string]int{"required": 1, "imported": 2, "called": 3}[reach]
}

type trivyReport struct {
	Results []struct {
		Target, Class   string
		Type            string
		Packages        []struct{ Name, Relationship string }
		Vulnerabilities []struct {
			VulnerabilityID, PkgName, InstalledVersion, FixedVersion, Severity string
			Layer                                                              struct{ DiffID string }
		}
		Licenses []struct {
			Severity, Category, PkgName, Name string
		}
		Secrets []struct {
			RuleID, Severity string
		}
		Misconfigurations []struct {
			ID, Status, Severity string
		}
	}
}

func judgeTrivyImage(raw []byte) (Result, error) {
	var rep trivyReport
	if err := strictJSON(raw, &rep); err != nil {
		return Result{}, err
	}
	var res Result
	for _, r := range rep.Results {
		// The operating system's release changes its target's name, while it stays the one artifact a raise replaces.
		artifact, module := r.Target, ""
		if r.Class == "os-pkgs" {
			artifact = osPackages
		}
		// Only a go.mod lists the repository's own modules, so another language's root never reads as another project's.
		for _, p := range r.Packages {
			if p.Relationship == "root" && (r.Type == "gobinary" || r.Type == "gomod") {
				module = p.Name
			}
		}
		for _, v := range r.Vulnerabilities {
			res.Findings = append(res.Findings, Finding{Rule: "trivy:" + v.VulnerabilityID, Object: v.PkgName + "@" + v.InstalledVersion,
				Severity: strings.ToLower(v.Severity), Stops: v.FixedVersion != "", Fixed: v.FixedVersion, Artifact: artifact, Layer: v.Layer.DiffID, module: module})
		}
		for _, l := range r.Licenses {
			res.Findings = append(res.Findings, Finding{Rule: "trivy:license:" + l.Name, Object: l.PkgName,
				Severity: strings.ToLower(l.Severity), Stops: l.Category == "forbidden"})
		}
		for _, s := range r.Secrets {
			res.Findings = append(res.Findings, Finding{Rule: "trivy:" + s.RuleID, Object: r.Target, Severity: strings.ToLower(s.Severity), Stops: true})
		}
	}
	return res, nil
}

func judgeTrivyConfig(raw []byte) (Result, error) {
	var rep trivyReport
	if err := strictJSON(raw, &rep); err != nil {
		return Result{}, err
	}
	res := Result{Counted: true, Scanned: len(rep.Results)}
	for _, r := range rep.Results {
		for _, m := range r.Misconfigurations {
			if m.Status != "FAIL" {
				continue
			}
			severity := strings.ToLower(m.Severity)
			res.Findings = append(res.Findings, Finding{Rule: "trivy:" + m.ID, Object: r.Target, Severity: severity,
				Stops: severity == "high" || severity == "critical", Artifact: r.Target})
		}
	}
	return res, nil
}

func judgeSemgrep(raw []byte) (Result, error) {
	var rep struct {
		Results []struct {
			CheckID string `json:"check_id"`
			Path    string
			Extra   struct {
				Severity string
			}
		}
		Paths *struct {
			Scanned []string
		}
		Errors []json.RawMessage
	}
	if err := strictJSON(raw, &rep); err != nil {
		return Result{}, err
	}
	if rep.Paths == nil {
		return Result{}, errors.New("no paths list, so how many files were scanned is unknown")
	}
	if len(rep.Errors) > 0 {
		return Result{}, fmt.Errorf("semgrep reported %d error(s), the first %s", len(rep.Errors), rep.Errors[0])
	}
	res := Result{Counted: true, Scanned: len(rep.Paths.Scanned)}
	for _, r := range rep.Results {
		severity := strings.ToLower(r.Extra.Severity)
		res.Findings = append(res.Findings, Finding{Rule: "semgrep:" + r.CheckID, Object: r.Path, Severity: severity, Stops: severity == "error"})
	}
	return res, nil
}

// judgeZizmor stops on a medium or higher finding, an ignored one included, since a workflow comment may not silence it.
func judgeZizmor(raw []byte) (Result, error) {
	var rep []struct {
		Ident          string
		Determinations struct {
			Severity string
		}
		Locations []struct {
			Symbolic struct {
				Key struct {
					Local *struct {
						Path string `json:"verbatim_path"`
					}
				}
			}
		}
	}
	if err := strictJSON(raw, &rep); err != nil {
		return Result{}, err
	}
	var res Result
	for _, f := range rep {
		object := ""
		if len(f.Locations) > 0 && f.Locations[0].Symbolic.Key.Local != nil && f.Locations[0].Symbolic.Key.Local.Path != "" {
			object = path.Clean(f.Locations[0].Symbolic.Key.Local.Path)
		}
		severity := strings.ToLower(f.Determinations.Severity)
		res.Findings = append(res.Findings, Finding{Rule: "zizmor:" + f.Ident, Object: object, Severity: severity,
			Stops: severity != "informational" && severity != "low"})
	}
	return res, nil
}

func matchesAny(findings []Finding, e Exception) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Rule == e.Rule && f.Object == e.Object })
}

func expiresPastAYear(e Exception, today time.Time) bool {
	expires, err := time.Parse(time.DateOnly, e.Expires)
	return err == nil && expires.After(today.AddDate(1, 0, 0))
}

// An exception matches on rule and object together, never on a rule alone.
func applyExceptions(findings []Finding, entries []Exception) ([]Finding, []Exception) {
	out := append([]Finding(nil), findings...)
	var applied []Exception
	for _, e := range entries {
		matched := false
		for i := range out {
			if out[i].Rule == e.Rule && out[i].Object == e.Object {
				out[i].Excepted, matched = true, true
			}
		}
		if matched {
			applied = append(applied, e)
		}
	}
	return out, applied
}

func runJudge(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("judge", stderr)
	tool := fs.String("tool", "", "the scanner whose report is judged")
	reportPath := fs.String("report", "", "the scanner's report")
	out := fs.String("out", "", "where the findings file is written")
	image := fs.String("image", "", "the image the scanner read, which the report then lists with its findings")
	exceptionsPath := fs.String("exceptions", "", "security/exceptions.yaml, when the repository holds one")
	expectFiles := fs.Int("expect-files", -1, "how many files the scanner should have read, failing a scan that read none")
	todayFlag := fs.String("today", "", "the date expiries are judged against, by default today in UTC")
	refuseFixable := fs.Bool("refuse-fixable-exceptions", false, "refuse an exception for a vulnerability while a fixed version exists")
	baselinePath := fs.String("baseline", "", "the findings file of the same scan of the base commit, whose artifacts' findings are recorded without stopping")
	thirdParty := fs.String("third-party", "", "a file listing, one per line, the settings files the repository takes from another project, the only ones -baseline may carry")
	var in baselineInputs
	fs.Func("third-party-layer", "an image layer, by its sha256 diff ID, of a base image another project publishes, whose findings -baseline may carry; repeatable", func(l string) error {
		if !thirdPartyLayer.MatchString(l) {
			return fmt.Errorf("%q is no sha256 diff ID", l)
		}
		in.layers = append(in.layers, l)
		return nil
	})
	fs.Func("own-module", "a Go module the repository builds, whose binaries -baseline never carries; repeatable", func(m string) error {
		if m == "" {
			return errors.New("an empty module path names no binary, so it would keep none strict")
		}
		in.ownModules = append(in.ownModules, m)
		return nil
	})
	fs.StringVar(&in.owner, "owner", "", "the repository's owner, whose Go modules -baseline never carries")
	fs.Func("downloaded-file", "a file in the image, as Trivy names its target, that the build downloaded at a pinned checksum at both commits, whose findings -baseline may carry; repeatable", func(p string) error {
		if p == "" {
			return errors.New("an empty path names no downloaded file")
		}
		in.downloads = append(in.downloads, p)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *tool == "" || *reportPath == "" || *out == "" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	today, err := parseToday(*todayFlag)
	if err != nil {
		fmt.Fprintf(stderr, "securitygate judge: -today: %v\n", err)
		return 2
	}
	var base *baseline
	if *baselinePath != "" {
		in.thirdPartyPath = *thirdParty
		if base, err = loadBaseline(*tool, *baselinePath, in); err != nil {
			fmt.Fprintf(stderr, "ERROR: %s: %v\n", *tool, err)
			return 2
		}
	} else if *thirdParty != "" || in.owner != "" || len(in.ownModules) > 0 || len(in.layers) > 0 || len(in.downloads) > 0 {
		fmt.Fprintf(stderr, "ERROR: %s: -third-party, -third-party-layer, -downloaded-file, -own-module and -owner only narrow -baseline, which is not given\n", *tool)
		return 2
	}
	raw, err := os.ReadFile(*reportPath)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %s: cannot read the report: %v\n", *tool, err)
		return 2
	}
	res, err := judge(*tool, raw)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %s: %v\n", *tool, err)
		return 2
	}
	if res.Counted && res.Scanned == 0 && *expectFiles > 0 {
		fmt.Fprintf(stderr, "ERROR: %s scanned zero files where %d exist, so its pass would prove nothing\n", *tool, *expectFiles)
		return 2
	}
	var entries []Exception
	var invalid []error
	if *exceptionsPath != "" {
		entries, invalid, err = loadExceptions(*exceptionsPath, today)
		if err != nil {
			fmt.Fprintf(stderr, "ERROR: %v\n", err)
			return 2
		}
	}
	var valid []Exception
	var refused []string
	for _, e := range entries {
		if validateException(e, today) != nil {
			continue
		}
		if *tool == "trivy-config" && matchesAny(res.Findings, e) && expiresPastAYear(e, today) {
			refused = append(refused, fmt.Sprintf("FAIL: %s: the exception for %s on %s expires %s, more than one year ahead, and a settings exception is renewed each year",
				*tool, e.Rule, e.Object, e.Expires))
			continue
		}
		valid = append(valid, e)
	}
	findings, applied := applyExceptions(res.Findings, valid)
	var refusedFindings []int
	if *refuseFixable {
		for i, f := range findings {
			if f.Stops && f.Excepted && f.Fixed != "" {
				findings[i].Excepted = false
				refusedFindings = append(refusedFindings, i)
				refused = append(refused, fmt.Sprintf("FAIL: %s %s on %s: its exception is refused, since the fixed version %s exists", *tool, f.Rule, f.Object, f.Fixed))
			}
		}
		applied = slices.DeleteFunc(applied, func(e Exception) bool {
			return !slices.ContainsFunc(findings, func(f Finding) bool { return f.Excepted && f.Rule == e.Rule && f.Object == e.Object })
		})
	}
	carried := 0
	if base != nil {
		carried = base.carry(findings, refusedFindings, stdout)
	}
	file := findingsFile{Tool: *tool, Image: *image, Findings: findings, Exceptions: applied}
	if res.Counted {
		file.Scanned = &res.Scanned
	}
	if err := writeJSON(*out, file); err != nil {
		fmt.Fprintf(stderr, "ERROR: %s: writing %s: %v\n", *tool, *out, err)
		return 2
	}
	code := 0
	for _, line := range refused {
		fmt.Fprintln(stdout, line)
		code = 1
	}
	for _, e := range invalid {
		fmt.Fprintf(stdout, "FAIL: %s: an invalid exception: %v\n", *tool, e)
		code = 1
	}
	for i, f := range findings {
		if f.Stops && !f.Excepted && !f.Carried && !slices.Contains(refusedFindings, i) {
			fmt.Fprintf(stdout, "FAIL: %s %s on %s (%s)\n", *tool, f.Rule, f.Object, f.Severity)
			code = 1
		}
	}
	switch {
	case code == 0 && carried > 0:
		fmt.Fprintf(stdout, "ok: %s: %d finding(s), %d carried from the base commit and recorded, none stopping the run\n", *tool, len(findings), carried)
	case code == 0:
		fmt.Fprintf(stdout, "ok: %s: %d finding(s), none stopping the run\n", *tool, len(findings))
	case carried > 0:
		fmt.Fprintf(stdout, "%s: %d more finding(s) carried from the base commit are recorded and do not stop the run\n", *tool, carried)
	}
	return code
}
