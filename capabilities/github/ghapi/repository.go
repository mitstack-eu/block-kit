package ghapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Repository is what GitHub answers about a repository: its name now, which a rename changes, whether it is private, and its default branch.
type Repository struct {
	FullName      string
	Private       bool
	DefaultBranch string
}

// maxCommitsPage is the most commits GitHub lists on one page.
const maxCommitsPage = 100

// maxCommitListBody bounds a commit listing, whose entries each carry a commit's message, author and parents.
const maxCommitListBody = 8 << 20

var branchNameRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// ReadRepository returns GitHub's answer about repoFullName, wrapping ErrRepoNotFound when it answers 404, since a deleted repository and one the token cannot see answer alike.
func (c *Client) ReadRepository(ctx context.Context, repoFullName string) (Repository, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return Repository{}, err
	}
	var answer struct {
		FullName      string `json:"full_name"`
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo, maxRepoBody, &answer); err != nil {
		return Repository{}, err
	}
	if answer.FullName == "" || answer.DefaultBranch == "" {
		return Repository{}, fmt.Errorf("ghapi: GET /repos/%s answered no full name or default branch", repo)
	}
	return Repository{FullName: answer.FullName, Private: answer.Private, DefaultBranch: answer.DefaultBranch}, nil
}

// RecentCommits returns the n newest commits on branch, newest first, wrapping ErrRepoNotFound when the repository answers 404.
func (c *Client) RecentCommits(ctx context.Context, repoFullName, branch string, n int) ([]string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > maxCommitsPage {
		return nil, fmt.Errorf("ghapi: %d commits is outside the 1 to %d one page holds", n, maxCommitsPage)
	}
	if !branchNameRE.MatchString(branch) || strings.Contains(branch, "..") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return nil, fmt.Errorf("ghapi: invalid branch %q", branch)
	}
	query := url.Values{"sha": {branch}, "per_page": {strconv.Itoa(n)}}
	path := "/repos/" + repo + "/commits?" + query.Encode()
	var answer []struct {
		SHA string `json:"sha"`
	}
	if err := c.ReadJSON(ctx, path, maxCommitListBody, &answer); err != nil {
		return nil, err
	}
	if len(answer) == 0 {
		return nil, fmt.Errorf("ghapi: GET %s listed no commit, though a branch always holds one", path)
	}
	shas := make([]string, 0, len(answer))
	for _, commit := range answer {
		sha, err := c.answeredSHA("GET "+path, commit.SHA)
		if err != nil {
			return nil, err
		}
		shas = append(shas, sha)
	}
	return shas, nil
}

// ReadJSON decodes the 200 answer to a GET of path, read up to limit bytes, into v, wrapping ErrRepoNotFound for a 404 and refusing any other answer with its token-scrubbed body.
func (c *Client) ReadJSON(ctx context.Context, path string, limit int64, v any) error {
	status, raw, header, err := c.get(ctx, path, limit)
	switch {
	case err != nil:
		return err
	case status == http.StatusNotFound:
		return fmt.Errorf("github GET %s answered 404: %w", path, ErrRepoNotFound)
	case status != http.StatusOK:
		return AnswerError("GET "+path, status, header, raw[:min(len(raw), 4<<10)], c.Token)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("ghapi: decode the answer to GET %s: %w", path, err)
	}
	return nil
}
