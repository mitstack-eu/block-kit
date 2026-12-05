package upstream

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// This file holds the kit's one read of an external open-source project's check runs, which no block writes and no platform record holds.

// runsPerPage is the most check runs GitHub lists on one page.
const runsPerPage = 100

// maxRunPages bounds the pages read for one commit, since a project reporting more than 1,000 checks on a commit is no project a block follows.
const maxRunPages = 10

// maxRunsBody bounds one page, whose runs each carry an output summary of up to 64 KB.
const maxRunsBody = 16 << 20

type checkRun struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// checkRuns lists the latest run of each check GitHub holds for commit, refusing an answer that lists fewer or more runs than it counts, and wrapping ghapi.ErrRepoNotFound when the project or commit answers 404.
func checkRuns(ctx context.Context, c *ghapi.Client, project, commit string) ([]checkRun, error) {
	var runs []checkRun
	for page := 1; page <= maxRunPages; page++ {
		query := url.Values{"per_page": {strconv.Itoa(runsPerPage)}, "page": {strconv.Itoa(page)}}
		var answer struct {
			TotalCount int        `json:"total_count"`
			CheckRuns  []checkRun `json:"check_runs"`
		}
		if err := c.ReadJSON(ctx, "/repos/"+project+"/commits/"+commit+"/check-runs?"+query.Encode(), maxRunsBody, &answer); err != nil {
			return nil, err
		}
		runs = append(runs, answer.CheckRuns...)
		if len(answer.CheckRuns) == runsPerPage && len(runs) < answer.TotalCount {
			continue
		}
		if len(runs) != answer.TotalCount {
			return nil, fmt.Errorf("upstream: GitHub counts %d check runs on commit %s of %s but listed %d", answer.TotalCount, commit, project, len(runs))
		}
		return runs, nil
	}
	return nil, fmt.Errorf("upstream: commit %s of %s reports more than %d check runs", commit, project, maxRunPages*runsPerPage)
}
