package ghapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/safe"
	"github.com/mitstack-eu/block-kit/observe"
)

// firstCommit and githubEmail are the message and the committer of the commit GitHub writes, and signs, as it creates a repository with auto_init.
const (
	firstCommit = "Initial commit"
	githubEmail = "noreply@github.com"
)

// signatureUnchecked are the reasons GitHub gives when its own check of a signature did not answer, which say nothing about the commit.
var signatureUnchecked = []string{"gpgverify_error", "gpgverify_unavailable"}

// Creator creates repositories for one subscription, and recognises one it created before it was stopped.
type Creator struct {
	Client         *Client
	SubscriptionID string
}

// CreationDescription is the description a Creator gives a repository, which GitHub stores in the same request that creates it.
func CreationDescription(subscriptionID string) string {
	return "Created by mitstack for subscription " + subscriptionID
}

func (c Creator) check() error {
	if c.SubscriptionID == "" || strings.ContainsFunc(c.SubscriptionID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("ghapi: the subscription id %q cannot name who created a repository", c.SubscriptionID)
	}
	return nil
}

// CreateRepo creates a private repository that names the subscription from its first moment, and answers one that stands already with a wait, after which the next subscribe reads whose it is.
func (c Creator) CreateRepo(ctx context.Context, org, name string) error {
	_, err := c.create(ctx, org, name)
	return err
}

// create is CreateRepo, returning the owner/name GitHub gave the repository.
func (c Creator) create(ctx context.Context, org, name string) (fullName string, err error) {
	if err := c.check(); err != nil {
		return "", err
	}
	repo, err := SafeRepo(org + "/" + name)
	if err != nil {
		return "", err
	}
	fullName, err = newRepo{c.Client, org, name}.create(ctx, CreationDescription(c.SubscriptionID))
	if errors.Is(err, errRepoStands) {
		return "", &handler.Waiting{Detail: fmt.Sprintf("GitHub refused to create %s, and %v; the next try reads whose it is", repo, err), Redrive: true}
	}
	return fullName, err
}

// AsCreated is whether a repository still has the description CreateRepo gave it, no other subscription's topic, no second branch and no commit on its branch but GitHub's first; its error wraps ErrRepoNotFound when the name answers 404, and ErrRepoRenamed when it leads to a repository of another name.
func (c Creator) AsCreated(ctx context.Context, repoFullName string) (bool, error) {
	if err := c.check(); err != nil {
		return false, err
	}
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return false, err
	}
	about, err := c.Client.ReadRepository(ctx, repo)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(about.FullName, repo) {
		return false, fmt.Errorf("GitHub answers %s with %q: %w", repo, about.FullName, ErrRepoRenamed)
	}
	if about.Description != CreationDescription(c.SubscriptionID) {
		return false, nil
	}
	topics, err := c.Client.Topics(ctx, repo)
	if err != nil || len(observe.GitHubClaim{SubscriptionID: c.SubscriptionID}.OtherSubscriptionTopics(topics)) > 0 {
		return false, err
	}
	return c.holdsOnlyFirstCommit(ctx, repo)
}

type listedCommit struct {
	Commit struct {
		Message   string `json:"message"`
		Committer struct {
			Email string `json:"email"`
		} `json:"committer"`
		Verification struct {
			Verified bool   `json:"verified"`
			Reason   string `json:"reason"`
		} `json:"verification"`
	} `json:"commit"`
}

// holdsOnlyFirstCommit is also true for a repository with no branch, which holds no commit yet.
func (c Creator) holdsOnlyFirstCommit(ctx context.Context, repo string) (bool, error) {
	var branches []struct{}
	if err := c.Client.ReadJSON(ctx, "/repos/"+repo+"/branches?per_page=2", maxRepoBody, &branches); err != nil || len(branches) != 1 {
		return err == nil && len(branches) == 0, err
	}
	var commits []listedCommit
	if err := c.Client.ReadJSON(ctx, "/repos/"+repo+"/commits?per_page=2", maxCommitListBody, &commits); err != nil {
		return false, err
	}
	if len(commits) == 0 {
		return false, fmt.Errorf("ghapi: GitHub lists a branch of %s but no commit on it", repo)
	}
	first := commits[0].Commit
	if len(commits) > 1 || first.Message != firstCommit || first.Committer.Email != githubEmail {
		return false, nil
	}
	if slices.Contains(signatureUnchecked, first.Verification.Reason) {
		return false, fmt.Errorf("ghapi: GitHub could not check the signature of %s's first commit for now: %s", repo, first.Verification.Reason)
	}
	return first.Verification.Verified, nil
}

// errRepoStands is GitHub's refusal of a create whose repository reads as there right after, since another call may have created it first.
var errRepoStands = errors.New("the repository stands already")

// errNoOrganisation is GitHub's 404 for a create, which it answers for a personal account too.
var errNoOrganisation = errors.New("GitHub knows no such organisation")

// newRepo is a repository to create.
type newRepo struct {
	client    *Client
	org, name string
}

func (n newRepo) route() string { return "POST /orgs/" + n.org + "/repos" }

func (n newRepo) create(ctx context.Context, description string) (fullName string, err error) {
	wanted := map[string]any{"name": n.name, "private": true, "auto_init": true}
	if description != "" {
		wanted["description"] = description
	}
	resp, err := n.client.doJSON(ctx, http.MethodPost, "/orgs/"+url.PathEscape(n.org)+"/repos", wanted)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", n.refused(ctx, resp)
	}
	var out struct {
		FullName string `json:"full_name"`
	}
	if err := decodeAnswer(resp, n.route(), maxRepoBody, &out); err != nil {
		return "", err
	}
	if out.FullName == "" {
		return "", fmt.Errorf("ghapi: github %s answered no full_name", n.route())
	}
	return out.FullName, nil
}

// refused wraps errRepoStands with GitHub's words for a 422 whose repository then reads as there under that very name, and keeps a taken name whose repository reads missing retryable rather than refused.
func (n newRepo) refused(ctx context.Context, resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil {
		return fmt.Errorf("ghapi: github %s returned %d, and its answer broke off: %w", n.route(), resp.StatusCode, err)
	}
	switch resp.StatusCode {
	case http.StatusUnprocessableEntity:
	case http.StatusNotFound:
		return fmt.Errorf("%w: %w", errNoOrganisation, AnswerError(n.route(), resp.StatusCode, resp.Header, raw, n.client.Token))
	default:
		return AnswerError(n.route(), resp.StatusCode, resp.Header, raw, n.client.Token)
	}
	repo, text := n.org+"/"+n.name, safe.LogSafe(answerMessage(raw), n.client.Token)
	standing, err := n.client.ReadRepository(ctx, repo)
	missing := errors.Is(err, ErrRepoNotFound)
	if err != nil && !missing {
		return fmt.Errorf("ghapi: github %s returned %d: %s; reading %s after it: %w", n.route(), resp.StatusCode, text, repo, err)
	}
	if strings.EqualFold(standing.FullName, repo) {
		return fmt.Errorf("%w: %s", errRepoStands, text)
	}
	if missing && strings.Contains(strings.ToLower(text), "already exists") {
		return fmt.Errorf("ghapi: github %s returned %d and %s reads missing: %s", n.route(), resp.StatusCode, repo, text)
	}
	return AnswerError(n.route(), resp.StatusCode, resp.Header, raw, n.client.Token)
}
