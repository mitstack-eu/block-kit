package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
)

// This is the kit's one read of an external project's check runs, which no block writes and no platform record holds; a block's own outcome is read from the record its producer wrote, never from GitHub.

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

// checkRuns lists the latest run of each check GitHub holds for commit, wrapping ghapi.ErrRepoNotFound when the project or commit answers 404.
func checkRuns(ctx context.Context, c *ghapi.Client, project, commit string) ([]checkRun, error) {
	var runs []checkRun
	for page := 1; page <= maxRunPages; page++ {
		query := url.Values{"per_page": {strconv.Itoa(runsPerPage)}, "page": {strconv.Itoa(page)}}
		path := "/repos/" + project + "/commits/" + commit + "/check-runs?" + query.Encode()
		var answer struct {
			TotalCount int        `json:"total_count"`
			CheckRuns  []checkRun `json:"check_runs"`
		}
		if err := read(ctx, c, path, &answer); err != nil {
			return nil, err
		}
		runs = append(runs, answer.CheckRuns...)
		if len(answer.CheckRuns) < runsPerPage || len(runs) >= answer.TotalCount {
			return runs, nil
		}
	}
	return nil, fmt.Errorf("upstream: commit %s of %s reports more than %d check runs", commit, project, maxRunPages*runsPerPage)
}

func read(ctx context.Context, c *ghapi.Client, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return fmt.Errorf("upstream: build GET %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return ghapi.SendError(http.MethodGet, path, err)
	}
	defer resp.Body.Close()
	raw, err := bounded.Read(resp, "GET "+path, maxRunsBody)
	if err != nil {
		return fmt.Errorf("upstream: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return fmt.Errorf("github GET %s answered 404: %w", path, ghapi.ErrRepoNotFound)
	default:
		return ghapi.AnswerError("GET "+path, resp.StatusCode, resp.Header, raw[:min(len(raw), 4<<10)], c.Token)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("upstream: decode the answer to GET %s: %w", path, err)
	}
	return nil
}
