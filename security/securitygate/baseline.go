package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
)

// baselineTools are the scanners whose findings name an artifact a base commit's scan can be matched against.
var baselineTools = []string{"trivy-image", "trivy-sbom", "trivy-config"}

// baseline is what a scan of the base commit found, and which of the head's artifacts the repository writes itself.
type baseline struct {
	held        map[[2]string]bool
	ownModules  []string
	thirdParty  map[string]bool
	configScans bool
}

func loadBaseline(tool, path, thirdPartyPath string, ownModules []string) (*baseline, error) {
	if !slices.Contains(baselineTools, tool) {
		return nil, fmt.Errorf("-baseline: %s findings name no artifact a base commit's could be matched against", tool)
	}
	if thirdPartyPath != "" && tool != "trivy-config" {
		return nil, fmt.Errorf("-third-party lists settings files, which only trivy-config reads")
	}
	if len(ownModules) > 0 && tool == "trivy-config" {
		return nil, fmt.Errorf("-own-module names Go modules, which trivy-config reads none of")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("-baseline: %w", err)
	}
	var base findingsFile
	if err := strictJSON(raw, &base); err != nil {
		return nil, fmt.Errorf("-baseline %s: %w", path, err)
	}
	if base.Tool != tool {
		return nil, fmt.Errorf("-baseline %s holds %q findings, not %s ones", path, base.Tool, tool)
	}
	b := &baseline{held: map[[2]string]bool{}, ownModules: ownModules, configScans: tool == "trivy-config"}
	for _, f := range base.Findings {
		if f.Artifact != "" {
			b.held[[2]string{f.Artifact, f.Rule}] = true
		}
	}
	if b.configScans {
		b.thirdParty = map[string]bool{}
		if thirdPartyPath != "" {
			list, err := os.ReadFile(thirdPartyPath)
			if err != nil {
				return nil, fmt.Errorf("-third-party: %w", err)
			}
			lines := bufio.NewScanner(bytes.NewReader(list))
			for lines.Scan() {
				if name := strings.TrimSpace(lines.Text()); name != "" {
					b.thirdParty[name] = true
				}
			}
		}
	}
	return b, nil
}

// carry marks each stopping finding its artifact already held at the base commit, unless the repository writes that artifact itself.
func (b *baseline) carry(findings []Finding) int {
	carried := 0
	for i, f := range findings {
		if !f.Stops || f.Excepted || f.Artifact == "" || !b.held[[2]string{f.Artifact, f.Rule}] {
			continue
		}
		if b.configScans && !b.thirdParty[f.Artifact] || !b.configScans && f.module != "" && slices.Contains(b.ownModules, f.module) {
			continue
		}
		findings[i].Carried = true
		carried++
	}
	return carried
}
