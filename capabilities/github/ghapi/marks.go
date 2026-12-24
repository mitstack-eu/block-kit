package ghapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/mitstack-eu/block-kit/observe"
)

// MarksAPI is what ReadMarks and AddTopics ask of GitHub, which Client answers.
type MarksAPI interface {
	Topics(ctx context.Context, repoFullName string) ([]string, error)
	ReplaceTopics(ctx context.Context, repoFullName string, topics []string) error
	NewestCommitMessage(ctx context.Context, repoFullName, subject string) (string, error)
}

// Marks is whose a repository is, by its Topics and by Message, empty for none, for Claim, which is the one to write and remove topics with, since it keeps the holder its own subscription's commit names.
type Marks struct {
	Claim     observe.GitHubClaim
	Ownership observe.GitHubOwnership
	Topics    []string
	Message   string
	// OutOfReach says the search stopped before the history ended, so the topics alone decided Ownership and a commit may still name another holder.
	OutOfReach bool
}

// ReadMarks reads a repository's topics and its newest commit that opens with subject, and says whose the repository is for claim.
func ReadMarks(ctx context.Context, api MarksAPI, repoFullName string, claim observe.GitHubClaim, subject string) (Marks, error) {
	topics, err := api.Topics(ctx, repoFullName)
	if err != nil {
		return Marks{}, fmt.Errorf("reading the topics that say whose %s is: %w", repoFullName, err)
	}
	message, err := api.NewestCommitMessage(ctx, repoFullName, subject)
	if errors.Is(err, ErrCommitOutOfReach) {
		return Marks{Claim: claim, Ownership: claim.OwnershipByTopics(topics), Topics: topics, OutOfReach: true}, nil
	}
	if err != nil {
		return Marks{}, fmt.Errorf("reading the commit that says whose %s is: %w", repoFullName, err)
	}
	return Marks{Claim: claim.KeepingHolder(message), Ownership: claim.Ownership(topics, message), Topics: topics, Message: message}, nil
}

// AddTopics adds the wanted topics missing from carried, the repository's topics as just read, and returns the whole list; it sends nothing when none is missing.
func AddTopics(ctx context.Context, api MarksAPI, repoFullName string, carried []string, wanted ...string) ([]string, error) {
	topics := slices.Clone(carried)
	for _, topic := range wanted {
		if !slices.Contains(topics, topic) {
			topics = append(topics, topic)
		}
	}
	if len(topics) == len(carried) {
		return topics, nil
	}
	if err := api.ReplaceTopics(ctx, repoFullName, topics); err != nil {
		return nil, fmt.Errorf("adding topics to %s: %w", repoFullName, err)
	}
	return topics, nil
}

// Topics lists a repository's topics, and errors on an answer with no list, since GitHub sends an empty one for none.
func (c *Client) Topics(ctx context.Context, repoFullName string) ([]string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	path := "/repos/" + repo + "/topics"
	var answer struct {
		Names []string `json:"names"`
	}
	if err := c.ReadJSON(ctx, path, maxRepoBody, &answer); err != nil {
		return nil, err
	}
	if answer.Names == nil {
		return nil, fmt.Errorf("ghapi: GET %s answered no list of topics", path)
	}
	return answer.Names, nil
}

func (c *Client) ReplaceTopics(ctx context.Context, repoFullName string, topics []string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	path := "/repos/" + repo + "/topics"
	status, header, raw, err := c.sendJSON(ctx, http.MethodPut, path, map[string]any{"names": append([]string{}, topics...)})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return AnswerError("PUT "+path, status, header, []byte(raw), c.Token)
	}
	return nil
}
