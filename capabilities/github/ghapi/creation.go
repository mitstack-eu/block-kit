package ghapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// RepoState is what a repository's name leads to for one subscription.
type RepoState int

const (
	// RepoForeign is not the subscription's, and the zero value, so an answer nobody decided changes nothing.
	RepoForeign RepoState = iota
	RepoMissing
	// RepoUnfinished is one CreateRepoFor made for the subscription that nobody marked or wrote to since.
	RepoUnfinished
	RepoMarked
)

// RepoMark is whose a repository is, with the topics read to decide it.
type RepoMark struct {
	State  RepoState
	Topics []string
}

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

// CreateRepoFor creates a private repository that names subscriptionID from its first moment, and answers a taken name with a wait, after which the next subscribe reads whose the repository is.
func (c *Client) CreateRepoFor(ctx context.Context, org, name, subscriptionID string) error {
	if err := checkSubscriptionID(subscriptionID); err != nil {
		return err
	}
	repo, err := SafeRepo(org + "/" + name)
	if err != nil {
		return err
	}
	path := "/orgs/" + url.PathEscape(org) + "/repos"
	status, header, raw, err := c.sendJSON(ctx, http.MethodPost, path, map[string]any{
		"name":        name,
		"private":     true,
		"auto_init":   true,
		"description": CreationDescription(subscriptionID),
	})
	if err != nil {
		return err
	}
	if status == http.StatusCreated {
		return nil
	}
	if text := safe.LogSafe(answerMessage([]byte(raw)), c.Token); status == http.StatusUnprocessableEntity && saysNameTaken(text) {
		return &handler.Waiting{Detail: fmt.Sprintf("the repository %s appeared while this call was creating it: %s", repo, text), Redrive: true}
	}
	return AnswerError("POST "+path, status, header, []byte(raw), c.Token)
}

func saysNameTaken(message string) bool {
	return strings.Contains(strings.ToLower(message), "already exists")
}

// ReadRepoMark says whose a repository is for subscriptionID, where every topic of mark together marks it. A repository without them is unfinished only while its description names the subscription and it holds no commit past its first, so one whose mark a person took off stays foreign.
func (c *Client) ReadRepoMark(ctx context.Context, repoFullName, subscriptionID string, mark ...string) (RepoMark, error) {
	if err := checkSubscriptionID(subscriptionID); err != nil {
		return RepoMark{}, err
	}
	if len(mark) == 0 {
		return RepoMark{}, fmt.Errorf("ghapi: reading whose %s is needs a mark of at least one topic, since every repository carries an empty one", repoFullName)
	}
	read, err := c.readRepoMark(ctx, repoFullName, subscriptionID, mark)
	if errors.Is(err, ErrRepoNotFound) {
		return RepoMark{State: RepoMissing}, nil
	}
	return read, err
}

func (c *Client) readRepoMark(ctx context.Context, repoFullName, subscriptionID string, mark []string) (RepoMark, error) {
	description, err := c.description(ctx, repoFullName)
	if err != nil {
		return RepoMark{}, err
	}
	read, err := c.markByTopics(ctx, repoFullName, mark)
	if err != nil || read.State == RepoMarked || description != CreationDescription(subscriptionID) {
		return read, err
	}
	untouched, err := c.untouched(ctx, repoFullName)
	if err != nil {
		return RepoMark{}, err
	}
	if untouched {
		return RepoMark{State: RepoUnfinished, Topics: read.Topics}, nil
	}
	// Another instance may have marked and written to it since the topics were read, and it marks before it writes.
	return c.markByTopics(ctx, repoFullName, mark)
}

func (c *Client) markByTopics(ctx context.Context, repoFullName string, mark []string) (RepoMark, error) {
	topics, err := c.Topics(ctx, repoFullName)
	if err != nil {
		return RepoMark{}, err
	}
	for _, topic := range mark {
		if !slices.Contains(topics, topic) {
			return RepoMark{State: RepoForeign, Topics: topics}, nil
		}
	}
	return RepoMark{State: RepoMarked, Topics: topics}, nil
}

func (c *Client) description(ctx context.Context, repoFullName string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	var answer struct {
		Description string `json:"description"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo, maxRepoBody, &answer); err != nil {
		return "", err
	}
	return answer.Description, nil
}

// untouched is whether a repository holds at most the one commit GitHub writes as it creates it.
func (c *Client) untouched(ctx context.Context, repoFullName string) (bool, error) {
	commits := 0
	for _, err := range c.CommitMessages(ctx, repoFullName, "") {
		if err != nil {
			return false, err
		}
		if commits++; commits > 1 {
			return false, nil
		}
	}
	return true, nil
}
