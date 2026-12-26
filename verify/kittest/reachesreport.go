package kittest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
)

// reachesReportSetting names the folder scripts/build-go.sh collects reports from when it splits the tests into shards.
const reachesReportSetting = "KITTEST_REACHES_REPORT_DIR"

// reachesReport is what one shard's run of one package hands scripts/join-reaches.sh.
type reachesReport struct {
	Package string `json:"package"`
	// Unreached holds the line that fails the build for each entry, should every other shard leave it unreached too.
	Unreached []string `json:"unreached"`
	// Unjudged says why this run cannot tell an entry no test needs from one whose test did not get to its call.
	Unjudged string `json:"unjudged,omitempty"`
}

// takeReachesReportFolder clears the setting, so a test that starts its own test binary again gets no second report.
func takeReachesReportFolder() (string, error) {
	folder := os.Getenv(reachesReportSetting)
	if err := os.Unsetenv(reachesReportSetting); err != nil {
		return "", fmt.Errorf("clearing %s: %w", reachesReportSetting, err)
	}
	return folder, nil
}

func writeReachesReport(folder string, check ReachesCheck, exitCode int) error {
	build, ok := debug.ReadBuildInfo()
	if !ok || build.Path == "" {
		return errors.New("the test binary does not name its package, so its shards cannot be joined")
	}
	report := reachesReport{Package: strings.TrimSuffix(build.Path, ".test"), Unreached: []string{}}
	for _, problem := range unreachedProblems(check) {
		report.Unreached = append(report.Unreached, reachesFailure(problem))
	}
	switch {
	case exitCode != 0:
		report.Unjudged = "a test failed"
	case !everyTestAskedForRan():
		report.Unjudged = "-skip or -short left tests out"
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encoding the report of unreached entries: %w", err)
	}
	return writeNewFile(folder, raw)
}

func writeNewFile(folder string, raw []byte) error {
	file, err := os.CreateTemp(folder, "*.json")
	if err != nil {
		return fmt.Errorf("creating the report of unreached entries: %w", err)
	}
	_, err = file.Write(raw)
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("writing the report of unreached entries: %w", err)
	}
	return nil
}
