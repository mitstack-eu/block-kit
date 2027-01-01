package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
)

const typeSnapshotFile = "type-snapshot.json"

// manifestSuite fails a manifest the kit's parser refuses, one the platform's checks refuse against the block's type snapshot, a snapshot that differs from the one apiURL serves, a changed spec.version without a release class and note, a new version whose note is too long or names an earlier one, and a kept spec.version on a pull request changing a file the image is built from.
func manifestSuite(target, baseManifest, changedFiles, apiURL string) SuiteResult {
	const name = "manifest"

	path := filepath.Join(target, manifestFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return SuiteResult{name, "skipped", fmt.Sprintf(
			"%s has no %s (trust-plumbing reports that), so there is no manifest to check", target, manifestFile)}
	}
	m, err := readManifest(path)
	if err != nil {
		return SuiteResult{name, "fail", err.Error()}
	}

	var problems []string
	compared, err := checkAgainstSnapshot(m, target, apiURL)
	if err != nil {
		problems = append(problems, err.Error())
	}
	note, problem, err := compareVersion(m, baseManifest, changedFiles)
	switch {
	case err != nil:
		problems = append(problems, err.Error())
	case problem != "":
		problems = append(problems, problem)
	}
	if len(problems) > 0 {
		return SuiteResult{name, "fail", path + ": " + strings.Join(problems, "; ")}
	}
	return SuiteResult{name, "pass", "the " + m.APIVersion + " manifest parses and passes the platform's checks against " + typeSnapshotFile + "; " + compared + "; " + note}
}

// checkAgainstSnapshot runs the checks the platform runs when the block is applied, judging its types by the snapshot the block commits, then compares that copy with the snapshot apiURL serves.
func checkAgainstSnapshot(m contract.Manifest, target, apiURL string) (note string, err error) {
	raw, err := os.ReadFile(filepath.Join(target, typeSnapshotFile))
	if err != nil {
		return "", fmt.Errorf("%s could not be read, so the types the manifest names cannot be checked: %v", typeSnapshotFile, err)
	}
	snap, err := contract.ParseTypeSnapshot(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %v", typeSnapshotFile, err)
	}
	if err := contract.CheckManifest(m.Block, snap, contract.CheckOptions{}); err != nil {
		return "", err
	}
	if apiURL == "" {
		return "no --api-url given, so " + typeSnapshotFile + " was not compared with the snapshot the platform serves", nil
	}
	route := strings.TrimSuffix(apiURL, "/") + servedSnapshotRoute
	served, err := servedSnapshot(route)
	if err != nil {
		return "", err
	}
	if diffs := snapshotDiffs(m.Block.Spec, snap, served); len(diffs) > 0 {
		return "", fmt.Errorf("%s differs from the snapshot version %d that %s serves: %s; refresh it with curl -fsS %s -o %s",
			typeSnapshotFile, served.Version, route, strings.Join(diffs, "; "), route, typeSnapshotFile)
	}
	return fmt.Sprintf("%s matches the snapshot version %d that %s serves in each type the manifest names", typeSnapshotFile, served.Version, route), nil
}

func readManifest(path string) (contract.Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return contract.Manifest{}, fmt.Errorf("%s is present but could not be read, so what it declares is unknown: %v", path, err)
	}
	m, err := contract.ParseManifest(raw)
	if err != nil {
		return contract.Manifest{}, fmt.Errorf("%s: %v", path, err)
	}
	return m, nil
}

// compareVersion treats an unreadable base as an error, never an absence, and an unparsable base as an unknown version so a pull request fixing it is not held back.
func compareVersion(m contract.Manifest, base, changedFiles string) (note, problem string, err error) {
	if base == "" {
		return "no --base-manifest given, so spec.version was not compared", "", nil
	}
	if _, statErr := os.Lstat(base); errors.Is(statErr, fs.ErrNotExist) {
		if problem := releaseNoteProblem(m, ""); problem != "" {
			return "", problem, nil
		}
		return fmt.Sprintf("base manifest %s does not exist, so the block is new and spec.version was not compared", base), "", nil
	}
	raw, err := os.ReadFile(base)
	if err != nil {
		return "", "", fmt.Errorf("base manifest %s is present but could not be read, so spec.version was not compared: %v", base, err)
	}
	version := m.Version()
	missing := missingRelease(m)
	parsed, parseErr := contract.ParseManifest(raw)
	if parseErr != nil {
		unknown := fmt.Sprintf("base manifest %s could not be parsed (%v), so its spec.version is unknown", base, parseErr)
		if len(missing) > 0 {
			return "", fmt.Sprintf("%s and spec.version %q needs %s", unknown, version, strings.Join(missing, " and ")), nil
		}
		return unknown + "; spec.version " + version + " carries a release class and note, whose length and named versions were not judged", "", nil
	}
	baseVersion := parsed.Version()
	if baseVersion == version {
		return keptVersion(version, changedFiles)
	}
	if len(missing) > 0 {
		return "", fmt.Sprintf("spec.version changed from %q in the base manifest to %q, which needs %s",
			baseVersion, version, strings.Join(missing, " and ")), nil
	}
	if problem := releaseNoteProblem(m, baseVersion); problem != "" {
		return "", problem, nil
	}
	return fmt.Sprintf("spec.version changed from %s to %s with a release class and note", baseVersion, version), "", nil
}

func keptVersion(version, changedFiles string) (note, problem string, err error) {
	unchanged := fmt.Sprintf("spec.version %s is unchanged from the base manifest", version)
	if changedFiles == "" {
		return unchanged + "; no --changed-files given, so the changed files were not judged", "", nil
	}
	files, err := imageFilesChanged(changedFiles)
	if err != nil {
		return "", "", err
	}
	if len(files) == 0 {
		return unchanged + ", and the pull request changes no file the image is built from", "", nil
	}
	return "", fmt.Sprintf("the pull request changes %s, which the image is built from, but spec.version %s equals the base branch's, "+
		"so the change needs a version bump, with spec.releaseClass and spec.releaseNote, before it publishes", namedFiles(files), version), nil
}

func missingRelease(m contract.Manifest) []string {
	var missing []string
	if m.ReleaseClass() == "" {
		missing = append(missing, "spec.releaseClass")
	}
	if m.ReleaseNote() == "" {
		missing = append(missing, "spec.releaseNote")
	}
	return missing
}
