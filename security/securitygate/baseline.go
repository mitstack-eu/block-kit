package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// osPackages is the artifact every operating-system package finding names, since a release changes the target's name.
const osPackages = "os-pkgs"

// thirdPartyLayer is the form of a layer's diff ID, as Trivy and docker name it.
var thirdPartyLayer = regexp.MustCompile(`^sha256:[0-9a-f]+$`)

// baselineTools are the scanners a gate judges against a base commit's scan.
var baselineTools = []string{"trivy-image", "trivy-config"}

// baseline is what a scan of the base commit found, and which of the head's artifacts the repository writes itself.
// heldInLayers holds the base commit's findings that sat in a layer of another project's base image.
type baseline struct {
	held         map[[3]string]bool
	heldInLayers map[[3]string]bool
	ownModules   []string
	thirdParty   map[string]bool
	layers       map[string]bool
	configScans  bool
}

func loadBaseline(tool, path, thirdPartyPath string, ownModules, layers []string) (*baseline, error) {
	if !slices.Contains(baselineTools, tool) {
		return nil, fmt.Errorf("-baseline: %s findings name no artifact a base commit's could be matched against", tool)
	}
	if thirdPartyPath != "" && tool != "trivy-config" {
		return nil, fmt.Errorf("-third-party lists settings files, which only trivy-config reads")
	}
	if len(layers) > 0 && tool != "trivy-image" {
		return nil, fmt.Errorf("-third-party-layer names image layers, which only trivy-image reads")
	}
	if len(ownModules) > 0 && tool == "trivy-config" {
		return nil, fmt.Errorf("-own-module names Go modules, which trivy-config reads none of")
	}
	if len(ownModules) == 0 && tool == "trivy-image" {
		return nil, fmt.Errorf("-baseline for trivy-image needs each -own-module the repository builds, or every Go binary would read as another project's")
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
	b := &baseline{held: map[[3]string]bool{}, heldInLayers: map[[3]string]bool{}, ownModules: ownModules,
		layers: map[string]bool{}, configScans: tool == "trivy-config"}
	for _, l := range layers {
		b.layers[l] = true
	}
	for _, f := range base.Findings {
		if f.Artifact != "" {
			b.held[b.key(f)] = true
			if b.layers[f.Layer] {
				b.heldInLayers[b.key(f)] = true
			}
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

// key names a finding by its artifact, its rule and, in an image, the package it sits in without the package's version.
func (b *baseline) key(f Finding) [3]string {
	if b.configScans {
		return [3]string{f.Artifact, f.Rule, ""}
	}
	pkg := f.Object
	if at := strings.LastIndex(pkg, "@"); at > 0 {
		pkg = pkg[:at]
	}
	return [3]string{f.Artifact, f.Rule, pkg}
}

// carries reports whether the base commit held f in an artifact another project wrote: a listed settings file, the
// operating system, a binary whose root module is known and is none of the repository's own, or a package that sat
// in a layer of another project's base image at both commits.
func (b *baseline) carries(f Finding) bool {
	k := b.key(f)
	switch {
	case b.configScans:
		return b.thirdParty[f.Artifact] && b.held[k]
	case f.Artifact == osPackages:
		return b.held[k]
	case f.module != "":
		return !slices.Contains(b.ownModules, f.module) && b.held[k]
	default:
		return b.layers[f.Layer] && b.heldInLayers[k]
	}
}

// carry marks each stopping finding its artifact already held at the base commit, unless the repository writes that
// artifact itself or its exception is refused, and prints each one it marks.
func (b *baseline) carry(findings []Finding, refused []int, stdout io.Writer) int {
	carried := 0
	for i, f := range findings {
		if !f.Stops || f.Excepted || f.Artifact == "" || slices.Contains(refused, i) || !b.carries(f) {
			continue
		}
		findings[i].Carried = true
		carried++
		_, _ = fmt.Fprintf(stdout, "carried: %s on %s in %s, held there at the base commit\n", f.Rule, f.Object, f.Artifact)
	}
	return carried
}
