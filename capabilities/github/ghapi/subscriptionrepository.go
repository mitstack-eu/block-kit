package ghapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	classNameTaken      = "repository-name-taken"
	classUnmarked       = "repository-not-marked"
	classNoOrganisation = "github-organisation-missing"
)

// SubscriptionRepository is the one private repository a subscription creates, marks as its own and deletes, and it takes or deletes no other.
type SubscriptionRepository struct {
	Client *Client
	Claim  observe.GitHubClaim
	// Name is the owner/name to create under, and Recorded the one an earlier subscribe reported, "" when none did.
	Name, Recorded string
}

// SubscriptionRepositoryOf names d's repository after its subscription and its block, in the account the org's GitHub connection is installed on.
func SubscriptionRepositoryOf(c *Client, d contract.Desired, recorded string) (SubscriptionRepository, error) {
	owner := Owner(d)
	if owner == "" {
		return SubscriptionRepository{}, handler.Refuse(classMissingAccess, "the request names no GitHub account; reconnect GitHub and retry")
	}
	name := strings.ReplaceAll(d.SubscriptionID, "_", "-") + "-" + path.Base(d.BlockID)
	return SubscriptionRepository{Client: c, Claim: observe.GitHubClaimOf(d), Name: owner + "/" + name, Recorded: recorded}, nil
}

// Ensure creates the repository or finds the one an earlier subscribe made, adds the subscription's topic, and returns the name it has now, also beside an error once it exists.
func (r SubscriptionRepository) Ensure(ctx context.Context) (string, error) {
	found, err := r.find(ctx)
	// GitHub answers a name with the repository renamed away from it until another takes that name, so a stranger's leaves it free.
	renamedAway := err == nil && !found.claimed && !strings.EqualFold(found.name, r.Name)
	switch {
	case renamedAway, errors.Is(err, ErrRepoNotFound):
		if found.name, err = r.create(ctx); err != nil {
			return "", err
		}
		found.topics = nil
	case err != nil:
		return "", err
	case !found.claimed:
		return "", handler.Refuse(classNameTaken, "%s already exists and is not the repository of subscription %s; rename or delete it, then subscribe again", found.name, r.Claim.SubscriptionID)
	case !found.own:
		return "", handler.Refuse(classUnmarked, "%s; or delete it, then subscribe again", r.howToMark(found.name))
	}
	_, err = AddTopics(ctx, r.Client, found.name, found.topics, r.topic())
	return found.name, err
}

// Observe reports the repository present under the name it has now, absent on a 404, which GitHub also answers for one the token cannot see, and unknown while a person has to say whose it is.
func (r SubscriptionRepository) Observe(ctx context.Context) (contract.Observation, error) {
	found, err := r.find(ctx)
	switch {
	case errors.Is(err, ErrRepoNotFound), err == nil && !found.claimed:
		return contract.Observation{State: contract.Absent}, nil
	case err != nil:
		return contract.Observation{}, err
	case !found.own:
		return contract.Observation{
			State:           contract.Unknown,
			StatusDetail:    fmt.Sprintf("%s is not marked as the repository of subscription %s alone", found.name, r.Claim.SubscriptionID),
			WaitingOnPerson: &contract.WaitingOnPerson{Action: r.howToMark(found.name)},
		}, nil
	}
	return contract.Observation{
		State:    contract.Present,
		Identity: map[string]string{"repo": found.name},
		Outputs:  map[string]string{"repo": found.name},
	}, nil
}

// Delete deletes the repository, succeeds when there is none, and refuses one that lost its mark.
func (r SubscriptionRepository) Delete(ctx context.Context) error {
	found, err := r.find(ctx)
	switch {
	case errors.Is(err, ErrRepoNotFound), err == nil && !found.claimed:
		return nil
	case err != nil:
		return err
	case !found.own:
		return handler.Refuse(classUnmarked, "%s, and it is deleted; or take it out of the GitHub App's access, and it stays", r.howToMark(found.name))
	}
	// The name GitHub answered, since Go's client follows the redirect from an old name with a GET, which deletes nothing.
	owner, name, _ := strings.Cut(found.name, "/")
	return r.Client.DeleteRepo(ctx, owner, name)
}

// foundRepository is claimed when the block's record or its description says the subscription made it, and own when, beside that, its topic says so or nobody touched it since the create, and no topic names anyone else.
type foundRepository struct {
	name         string
	topics       []string
	claimed, own bool
}

func (r SubscriptionRepository) find(ctx context.Context) (foundRepository, error) {
	if err := r.creator().check(); err != nil {
		return foundRepository{}, err
	}
	about, topics, err := r.Client.readRepository(ctx, cmp.Or(r.Recorded, r.Name))
	if errors.Is(err, ErrRepoNotFound) && r.Recorded != "" && !strings.EqualFold(r.Recorded, r.Name) {
		// An Ensure cut off as it replaced the recorded repository left the new one under Name.
		r.Recorded = ""
		return r.find(ctx)
	}
	if err != nil {
		return foundRepository{}, err
	}
	found, err := r.judge(ctx, about, topics)
	if errors.Is(err, ErrRepoNotFound) {
		// The repository itself answered, so a 404 for what it holds does not show it gone.
		err = fmt.Errorf("ghapi: GitHub answers %s and not what it holds: %v", about.FullName, err)
	}
	return found, err
}

// judge reads the topics when they are nil, and the commits only when nothing else settles whose the repository is.
func (r SubscriptionRepository) judge(ctx context.Context, about Repository, topics []string) (found foundRepository, err error) {
	if topics == nil {
		if topics, err = r.Client.Topics(ctx, about.FullName); err != nil {
			return foundRepository{}, err
		}
	}
	described := about.Description == CreationDescription(r.Claim.SubscriptionID)
	found = foundRepository{name: about.FullName, topics: topics, claimed: r.Recorded != "" || described}
	marks := r.Claim.Ownership(topics, "")
	switch {
	case !found.claimed, marks != observe.GitHubUnmarked && marks != observe.GitHubOwn:
	case slices.Contains(topics, r.topic()):
		found.own = true
	case described:
		found.own, err = r.creator().holdsOnlyFirstCommit(ctx, found.name)
	}
	return found, err
}

func (r SubscriptionRepository) create(ctx context.Context) (string, error) {
	org, name, _ := strings.Cut(r.Name, "/")
	made, err := r.creator().create(ctx, org, name)
	if errors.As(err, new(noOrganisation)) {
		return "", handler.Refuse(classNoOrganisation, "GitHub knows no organisation %s to create a repository in; connect a GitHub organisation, not a personal account, then subscribe again", org)
	}
	return made, err
}

func (r SubscriptionRepository) creator() Creator {
	return Creator{Client: r.Client, SubscriptionID: r.Claim.SubscriptionID}
}

func (r SubscriptionRepository) topic() string {
	return observe.GitHubSubscriptionTopic(r.Claim.SubscriptionID)
}

func (r SubscriptionRepository) howToMark(name string) string {
	return fmt.Sprintf("if %s is the repository of subscription %s, give it the topic %s on GitHub and take off every other topic that starts with mitstack-", name, r.Claim.SubscriptionID, r.topic())
}
