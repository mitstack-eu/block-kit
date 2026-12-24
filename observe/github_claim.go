package observe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/contract"
)

const GitHubHolderTrailerKey = "Mitstack-Holder"

const GitHubHolderTopicPrefix = "mitstack-holder-"

var anySubscriptionTopicPrefix = GitHubSubscriptionTopic("sub_")

// GitHubHolderTopic carries a hash of the id, since a GitHub topic holds at most 50 characters and no underscore.
func GitHubHolderTopic(holderID string) string {
	sum := sha256.Sum256([]byte(holderID))
	return GitHubHolderTopicPrefix + hex.EncodeToString(sum[:12])
}

func GitHubHolderTrailer(holderID string) string {
	return GitHubHolderTrailerKey + ": " + holderID
}

// GitHubClaim is who asks for a repository, or whom a commit on it names; an empty HolderID names no holder and matches none.
type GitHubClaim struct {
	SubscriptionID, HolderID string
}

func GitHubClaimOf(d contract.Desired) GitHubClaim {
	c := GitHubClaim{SubscriptionID: d.SubscriptionID}
	if d.Holder != nil {
		c.HolderID = d.Holder.ID
	}
	return c
}

func (c GitHubClaim) Topics() []string {
	topics := []string{GitHubSubscriptionTopic(c.SubscriptionID)}
	if c.HolderID != "" {
		topics = append(topics, GitHubHolderTopic(c.HolderID))
	}
	return topics
}

// Trailers is the closing paragraph of a commit message that marks its repository as the claim's, and an error when the claim names no subscription or an id holds a space or control character, which could forge a line.
func (c GitHubClaim) Trailers() (string, error) {
	if c.SubscriptionID == "" {
		return "", fmt.Errorf("observe: a commit's trailers need a subscription id")
	}
	if strings.ContainsFunc(c.SubscriptionID+c.HolderID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", fmt.Errorf("observe: the subscription's or the holder's id holds a space or control character, which no commit trailer carries")
	}
	trailers := GitHubSubscriptionTrailer(c.SubscriptionID)
	if c.HolderID != "" {
		trailers = GitHubHolderTrailer(c.HolderID) + "\n" + trailers
	}
	return trailers, nil
}

func GitHubTrailers(message string) GitHubClaim {
	var named GitHubClaim
	for _, line := range closingParagraph(message) {
		if id, ok := strings.CutPrefix(line, GitHubSubscriptionTrailer("")); ok {
			named.SubscriptionID = id
		} else if id, ok := strings.CutPrefix(line, GitHubHolderTrailer("")); ok {
			named.HolderID = id
		}
	}
	return named
}

type GitHubOwnership int

const (
	// GitHubOthers is another holder's or subscription's repository, and the zero value, so an answer nobody decided deletes nothing.
	GitHubOthers GitHubOwnership = iota
	// GitHubUnmarked is a repository that no mark shows to be anyone's, one of the claim's own topics alone included, since a person can add a topic by mistake.
	GitHubUnmarked
	// GitHubShared names no other holder and carries the topics of the claim's subscription and another, so the first to commit a holder takes it and neither may delete it.
	GitHubShared
	// GitHubTopicOnly names no other holder and carries the claim's subscription topic and no other's, though its commit names another subscription, so the claim may update it and only a person knows whether it may go.
	GitHubTopicOnly
	// GitHubContradictory carries another holder's topic while its commit names the claim or a topic the claim's holder, so nothing may be written or deleted until a person removes the wrong topic.
	GitHubContradictory
	GitHubUntold
	GitHubOwn
)

// Ownership says whose a repository is from its topics and from message, the newest commit the block made on it or empty for none; a claim with no holder takes the one its own subscription's commit names.
func (c GitHubClaim) Ownership(topics []string, message string) GitHubOwnership {
	commit := GitHubTrailers(message)
	committed := commit.SubscriptionID != "" && commit.SubscriptionID == c.SubscriptionID
	if c.HolderID == "" && committed {
		c.HolderID = commit.HolderID
	}
	if commit.HolderID != "" && commit.HolderID != c.HolderID {
		return GitHubOthers
	}
	t, hasHolder := c.read(topics), c.HolderID != ""
	otherSubscription := t.otherSubscription || commit.SubscriptionID != "" && !committed
	switch {
	case hasHolder && t.otherHolder && (commit.HolderID != "" || committed || t.ownHolder):
		return GitHubContradictory
	case commit.HolderID != "":
		return GitHubOwn
	case t.otherHolder && (hasHolder || !committed || otherSubscription):
		return GitHubOthers
	case t.ownSubscription && t.otherSubscription:
		return GitHubShared
	case t.ownSubscription && otherSubscription:
		return GitHubTopicOnly
	case otherSubscription:
		return GitHubOthers
	case committed, t.ownSubscription && t.ownHolder:
		return GitHubOwn
	}
	return GitHubUnmarked
}

// OwnershipByTopics is Ownership for a repository whose commit is out of reach, which leaves a claim with no holder, or topics that name nobody, untold.
func (c GitHubClaim) OwnershipByTopics(topics []string) GitHubOwnership {
	if c.HolderID == "" || c.read(topics) == (topicMarks{}) {
		return GitHubUntold
	}
	return c.Ownership(topics, "")
}

type topicMarks struct {
	ownSubscription, otherSubscription, ownHolder, otherHolder bool
}

func (c GitHubClaim) read(topics []string) topicMarks {
	var t topicMarks
	for _, topic := range topics {
		switch own := slices.Contains(c.Topics(), topic); {
		case strings.HasPrefix(topic, GitHubHolderTopicPrefix):
			t.ownHolder, t.otherHolder = t.ownHolder || own, t.otherHolder || !own
		case own && c.SubscriptionID != "":
			t.ownSubscription = true
		case strings.HasPrefix(topic, anySubscriptionTopicPrefix):
			t.otherSubscription = true
		}
	}
	return t
}
