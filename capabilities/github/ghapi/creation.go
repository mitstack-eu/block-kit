package ghapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// firstCommit is the message of the commit GitHub writes as it creates a repository with auto_init.
const firstCommit = "Initial commit"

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
		return &handler.Waiting{Detail: fmt.Sprintf("GitHub did not create the repository %s, because it exists; the next try reads whose it is", repo), Redrive: true}
	}
	return err
}

// AsCreatedFor is whether nobody has written to a repository, or marked it for another subscription, since CreateRepoFor made it for subscriptionID; its error wraps ErrRepoNotFound when the repository answers 404.
func (c *Client) AsCreatedFor(ctx context.Context, repoFullName, subscriptionID string) (bool, error) {
	if err := checkSubscriptionID(subscriptionID); err != nil {
		return false, err
	}
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return false, err
	}
	var about struct {
		Description string `json:"description"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo, maxRepoBody, &about); err != nil || about.Description != CreationDescription(subscriptionID) {
		return false, err
	}
	topics, err := c.Topics(ctx, repo)
	if err != nil || len(observe.GitHubClaim{SubscriptionID: subscriptionID}.OtherSubscriptionTopics(topics)) > 0 {
		return false, err
	}
	return c.neverWrittenTo(ctx, repo)
}

func (c *Client) neverWrittenTo(ctx context.Context, repo string) (bool, error) {
	var branches []struct{}
	if err := c.ReadJSON(ctx, "/repos/"+repo+"/branches?per_page=2", maxRepoBody, &branches); err != nil || len(branches) > 1 {
		return false, err
	}
	commits := 0
	for message, err := range c.CommitMessages(ctx, repo, "") {
		if err != nil {
			return false, err
		}
		if commits++; commits > 1 || message != firstCommit {
			return false, nil
		}
	}
	return true, nil
}
