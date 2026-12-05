// Package upstream finds the newest commit of a public open-source project whose own checks all passed, for a block whose app follows that project.
package upstream

import (
	"context"
	"fmt"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// Follow names the project, the branch examined, Since the commit followed now (empty before the first, and nothing at or older than it examined), and Limit the newest commits examined, at most 100.
type Follow struct {
	Project string
	Branch  string
	Since   string
	Limit   int
}

// NewestPassing returns the newest of the branch's Limit newest commits, newer than Since, that has at least one check run and whose every run completed as success, neutral or skipped, and "" when none has.
func NewestPassing(ctx context.Context, c *ghapi.Client, f Follow) (string, error) {
	if _, err := ghapi.SafeRepo(f.Project); err != nil {
		return "", err
	}
	if f.Since != "" {
		if err := ghapi.CheckRevision(f.Since); err != nil {
			return "", fmt.Errorf("upstream: the followed commit: %w", err)
		}
	}
	commits, err := c.RecentCommits(ctx, f.Project, f.Branch, f.Limit)
	if err != nil {
		return "", err
	}
	for _, commit := range commits {
		if commit == f.Since {
			return "", nil
		}
		runs, err := checkRuns(ctx, c, f.Project, commit)
		if err != nil {
			return "", err
		}
		if passed(runs) {
			return commit, nil
		}
	}
	return "", nil
}

// passed holds a commit with no run unproven, since a project that runs no check says nothing of its commits.
func passed(runs []checkRun) bool {
	for _, run := range runs {
		if run.Status != "completed" {
			return false
		}
		switch run.Conclusion {
		case "success", "neutral", "skipped":
		default:
			return false
		}
	}
	return len(runs) > 0
}
