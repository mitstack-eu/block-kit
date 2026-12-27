package ghapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Repository is what GitHub answers about a repository: its name now, which a rename changes, whether it is private, its default branch and its description.
type Repository struct {
	FullName      string
	Private       bool
	DefaultBranch string
	Description   string
}

// ErrRepoRenamed says that GitHub answers a name with a repository that goes by another name now, so a create under the first name could make a second one beside it.
var ErrRepoRenamed = errors.New("ghapi: the repository was renamed or moved")

// maxCommitsPage is the most commits GitHub lists on one page.
const maxCommitsPage = 100

// maxCommitListBody bounds a commit listing, whose entries each carry a commit's message, author and parents.
const maxCommitListBody = 8 << 20

// maxCommitsSearched bounds how far back one search looks for a commit, at maxCommitsPage commits a call against the token's rate limit.
const maxCommitsSearched = 1000

// ErrCommitOutOfReach says a search stopped before it saw the history end, so the commit may still be there.
var ErrCommitOutOfReach = fmt.Errorf("none of the newest %d commits opens with the subject searched for", maxCommitsSearched)

var branchNameRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// ReadRepository returns GitHub's answer about repoFullName, wrapping ErrRepoNotFound when it answers 404, since a deleted repository and one the token cannot see answer alike.
func (c *Client) ReadRepository(ctx context.Context, repoFullName string) (Repository, error) {
	about, _, err := c.readRepository(ctx, repoFullName)
	return about, err
}

// readRepository is ReadRepository with the repository's topics, nil when the answer leaves them out.
func (c *Client) readRepository(ctx context.Context, repoFullName string) (about Repository, topics []string, err error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return Repository{}, nil, err
	}
	var answer struct {
		FullName      string   `json:"full_name"`
		Private       bool     `json:"private"`
		DefaultBranch string   `json:"default_branch"`
		Description   string   `json:"description"`
		Topics        []string `json:"topics"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo, maxRepoBody, &answer); err != nil {
		return Repository{}, nil, err
	}
	if answer.FullName == "" || answer.DefaultBranch == "" {
		return Repository{}, nil, fmt.Errorf("ghapi: GET /repos/%s answered no full name or default branch", repo)
	}
	return Repository{FullName: answer.FullName, Private: answer.Private, DefaultBranch: answer.DefaultBranch, Description: answer.Description}, answer.Topics, nil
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
	if err := checkBranch(branch); err != nil {
		return nil, err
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

func checkBranch(branch string) error {
	if !branchNameRE.MatchString(branch) || strings.Contains(branch, "..") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return fmt.Errorf("ghapi: invalid branch %q", branch)
	}
	return nil
}

// CommitMessages yields the message of each commit on branch, or on the default branch when branch is empty, newest first and none for a repository with no commit, reading a further page only as its caller gets there, so the caller bounds the listing by when it stops; an error ends it, wrapping ErrRepoNotFound when the repository or the branch answers 404.
func (c *Client) CommitMessages(ctx context.Context, repoFullName, branch string) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		for page := 1; ; page++ {
			messages, err := c.commitMessagePage(ctx, repoFullName, branch, page)
			if err != nil {
				yield("", err)
				return
			}
			for _, message := range messages {
				if !yield(message, nil) {
					return
				}
			}
			if len(messages) < maxCommitsPage {
				return
			}
		}
	}
}

// NewestCommitMessage returns the message of the newest commit that opens with subject on main, or on the default branch when GitHub answers 404 for main, and "" when that history ends without one; it wraps ErrRepoNotFound when both answer 404, and ErrCommitOutOfReach, which never means that there is no such commit, when the newest 1,000 hold none.
func (c *Client) NewestCommitMessage(ctx context.Context, repoFullName, subject string) (string, error) {
	if subject == "" {
		return "", errors.New("ghapi: the newest commit was asked for with an empty subject, which every commit opens with")
	}
	message, err := c.newestOn(ctx, repoFullName, "main", subject)
	if errors.Is(err, ErrRepoNotFound) {
		// When main was the default branch, a person who renamed it left its history on the default branch.
		return c.newestOn(ctx, repoFullName, "", subject)
	}
	return message, err
}

func (c *Client) newestOn(ctx context.Context, repoFullName, branch, subject string) (string, error) {
	read := 0
	for message, err := range c.CommitMessages(ctx, repoFullName, branch) {
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(message, subject) {
			return message, nil
		}
		if read++; read == maxCommitsSearched {
			return "", fmt.Errorf("ghapi: %s: %w", repoFullName, ErrCommitOutOfReach)
		}
	}
	return "", nil
}

func (c *Client) commitMessagePage(ctx context.Context, repoFullName, branch string, page int) ([]string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	query := url.Values{"per_page": {strconv.Itoa(maxCommitsPage)}, "page": {strconv.Itoa(page)}}
	if branch != "" {
		if err := checkBranch(branch); err != nil {
			return nil, err
		}
		query.Set("sha", branch)
	}
	path := "/repos/" + repo + "/commits?" + query.Encode()
	status, raw, header, err := c.getAccepting(ctx, path, "", maxCommitListBody)
	if err != nil {
		return nil, err
	}
	// GitHub answers 409 for a repository that holds no commit yet.
	if status == http.StatusConflict {
		return nil, nil
	}
	if raw, err = c.okBody(path, status, raw, header, ErrRepoNotFound); err != nil {
		return nil, err
	}
	var answer []struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, fmt.Errorf("ghapi: decode the answer to GET %s: %w", path, err)
	}
	messages := make([]string, 0, len(answer))
	for _, commit := range answer {
		messages = append(messages, commit.Commit.Message)
	}
	return messages, nil
}

// ReadJSON decodes the 200 answer to a GET of path, read up to limit bytes, into v, wrapping ErrRepoNotFound for a 404 and refusing any other answer with its token-scrubbed body.
func (c *Client) ReadJSON(ctx context.Context, path string, limit int64, v any) error {
	raw, err := c.readOK(ctx, path, "", limit, ErrRepoNotFound)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("ghapi: decode the answer to GET %s: %w", path, err)
	}
	return nil
}

// readOK returns the body of a 200 answer to GET path, wrapping notFound on a 404 and passing any other answer through AnswerError.
func (c *Client) readOK(ctx context.Context, path, accept string, limit int64, notFound error) ([]byte, error) {
	status, raw, header, err := c.getAccepting(ctx, path, accept, limit)
	if err != nil {
		return nil, err
	}
	return c.okBody(path, status, raw, header, notFound)
}

// okBody returns raw for a 200 answer to GET path and the error of any other, wrapping notFound for a 404.
func (c *Client) okBody(path string, status int, raw []byte, header http.Header, notFound error) ([]byte, error) {
	switch status {
	case http.StatusNotFound:
		return nil, fmt.Errorf("github GET %s answered 404: %w", path, notFound)
	case http.StatusOK:
		return raw, nil
	}
	return nil, AnswerError("GET "+path, status, header, raw[:min(len(raw), 4<<10)], c.Token)
}
