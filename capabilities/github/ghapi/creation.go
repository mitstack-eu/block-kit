package ghapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// firstCommit and githubEmail are the message and the committer of the commit GitHub writes, and signs, as it creates a repository with auto_init.
const (
	firstCommit = "Initial commit"
	githubEmail = "noreply@github.com"
)

// signatureUnchecked are the reasons GitHub gives when its own check of a signature did not answer, which say nothing about the commit.
var signatureUnchecked = []string{"gpgverify_error", "gpgverify_unavailable"}

// CreationDescription is the description CreateRepoFor gives a repository, which GitHub stores in the same request that creates it.
func CreationDescription(subscriptionID string) string {
	return "Created by mitstack for subscription " + subscriptionID
}

func checkSubscriptionID(id string) error {
	if id == "" || strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("ghapi: the subscription id %q cannot name who created a repository", id)
	}
	return nil
}

// CreateRepoFor creates a private repository that names subscriptionID from its first moment, and answers one that stands already with a wait, after which the next subscribe reads whose it is.
func (c *Client) CreateRepoFor(ctx context.Context, org, name, subscriptionID string) error {
	if err := checkSubscriptionID(subscriptionID); err != nil {
		return err
	}
	repo, err := SafeRepo(org + "/" + name)
	if err != nil {
		return err
	}
	_, err = c.createRepo(ctx, org, name, CreationDescription(subscriptionID))
	if errors.Is(err, errRepoStands) {
		return &handler.Waiting{Detail: fmt.Sprintf("GitHub refused to create %s, and %v; the next try reads whose it is", repo, err), Redrive: true}
	}
	return err
}

// AsCreatedFor is whether a repository still has CreateRepoFor's description for subscriptionID, no other subscription's topic, no second branch and no commit on its branch but GitHub's first; its error wraps ErrRepoNotFound when the name answers 404, and ErrRepoRenamed when it leads to a repository of another name.
func (c *Client) AsCreatedFor(ctx context.Context, repoFullName, subscriptionID string) (bool, error) {
	if err := checkSubscriptionID(subscriptionID); err != nil {
		return false, err
	}
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return false, err
	}
	about, err := c.ReadRepository(ctx, repo)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(about.FullName, repo) {
		return false, fmt.Errorf("GitHub answers %s with %q: %w", repo, about.FullName, ErrRepoRenamed)
	}
	if about.Description != CreationDescription(subscriptionID) {
		return false, nil
	}
	topics, err := c.Topics(ctx, repo)
	if err != nil || len(observe.GitHubClaim{SubscriptionID: subscriptionID}.OtherSubscriptionTopics(topics)) > 0 {
		return false, err
	}
	return c.holdsOnlyFirstCommit(ctx, repo)
}

// holdsOnlyFirstCommit is also true for a repository with no branch, which holds no commit yet.
func (c *Client) holdsOnlyFirstCommit(ctx context.Context, repo string) (bool, error) {
	var branches []struct{}
	if err := c.ReadJSON(ctx, "/repos/"+repo+"/branches?per_page=2", maxRepoBody, &branches); err != nil || len(branches) != 1 {
		return err == nil && len(branches) == 0, err
	}
	var commits []struct {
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
	if err := c.ReadJSON(ctx, "/repos/"+repo+"/commits?per_page=2", maxCommitListBody, &commits); err != nil {
		return false, err
	}
	if len(commits) == 0 {
		return false, fmt.Errorf("ghapi: GitHub lists a branch of %s but no commit on it", repo)
	}
	first := commits[0].Commit
	if slices.Contains(signatureUnchecked, first.Verification.Reason) {
		return false, fmt.Errorf("ghapi: GitHub could not check the signature of %s's newest commit for now: %s", repo, first.Verification.Reason)
	}
	return len(commits) == 1 && first.Message == firstCommit && first.Committer.Email == githubEmail && first.Verification.Verified, nil
}
