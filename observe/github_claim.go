package observe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/mitstack-eu/block-kit/contract"
)

const gitHubHolderTrailerKey = "Mitstack-Holder"

const GitHubHolderTopicPrefix = "mitstack-holder-"

var anySubscriptionTopicPrefix = GitHubSubscriptionTopic("sub_")

// GitHubHolderTopic carries a hash of the id, since a GitHub topic holds at most 50 characters and no underscore.
func GitHubHolderTopic(holderID string) string {
	sum := sha256.Sum256([]byte(holderID))
	return GitHubHolderTopicPrefix + hex.EncodeToString(sum[:12])
}

func gitHubHolderTrailer(holderID string) string {
	return gitHubHolderTrailerKey + ": " + holderID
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
		trailers = gitHubHolderTrailer(c.HolderID) + "\n" + trailers
	}
	return trailers, nil
}

func GitHubTrailers(message string) GitHubClaim {
	return GitHubClaim{SubscriptionID: GitHubTrailer(message, GitHubSubscriptionTrailerKey), HolderID: GitHubTrailer(message, gitHubHolderTrailerKey)}
}

// GitHubTrailer is the value of the last trailer named key in the paragraph GitHubTrailers reads, and empty when it holds none.
func GitHubTrailer(message, key string) string {
	lines, _ := closingParagraph(message)
	value := ""
	for _, line := range lines {
		if v, ok := strings.CutPrefix(line, key+": "); ok {
			value = v
		}
	}
	return value
}

var trailerLine = regexp.MustCompile(`^[A-Za-z0-9-]+: `)

// AddGitHubTrailers is message with each of trailers it lacks added to the paragraph GitHubTrailers reads, since a paragraph of their own would hide the trailers already there.
func AddGitHubTrailers(message string, trailers ...string) string {
	lines, end := closingParagraph(message)
	isText := func(line string) bool { return !trailerLine.MatchString(line) }
	separator := "\n\n"
	if len(lines) > 0 && (GitHubTrailers(message) != GitHubClaim{} || !slices.ContainsFunc(lines, isText)) {
		separator = "\n"
	}
	added := ""
	for _, trailer := range trailers {
		if !slices.Contains(lines, trailer) {
			added += separator + trailer
			separator = "\n"
		}
	}
	return message[:end] + added + message[end:]
}

type GitHubOwnership int

const (
	// GitHubOthers is another holder's or subscription's repository, and the zero value, so an answer nobody decided deletes nothing.
	GitHubOthers GitHubOwnership = iota
	// GitHubUnmarked is a repository that no mark shows to be anyone's, one of the claim's own topics alone included, since a person can add a topic by mistake.
	GitHubUnmarked
	// GitHubShared is a repository the claim may update and may not delete, since a topic names another subscription, also once a commit names the claim's holder.
	GitHubShared
	// GitHubTopicOnly names no holder but the claim's and carries its subscription's topic and no other's, though its commit names another subscription, so the claim may update it and only a person knows whether it may go.
	GitHubTopicOnly
	GitHubContradictory
	GitHubUntold
	GitHubOwn
)

// KeepingHolder is the claim to write with, where one with no holder takes the one its own subscription's commit names, so that its next commit does not drop it.
func (c GitHubClaim) KeepingHolder(message string) GitHubClaim {
	if commit := GitHubTrailers(message); c.HolderID == "" && c.SubscriptionID != "" && c.SubscriptionID == commit.SubscriptionID {
		c.HolderID = commit.HolderID
	}
	return c
}

// Ownership says whose a repository is from its topics and from message, the newest commit the block made on it or empty for none, judging the claim as KeepingHolder returns it.
func (c GitHubClaim) Ownership(topics []string, message string) GitHubOwnership {
	c = c.KeepingHolder(message)
	commit := GitHubTrailers(message)
	committed := commit.SubscriptionID != "" && commit.SubscriptionID == c.SubscriptionID
	if commit.HolderID != "" && commit.HolderID != c.HolderID {
		return GitHubOthers
	}
	t, holderCommitted := c.read(topics), commit.HolderID != ""
	otherCommitted := commit.SubscriptionID != "" && !committed
	switch {
	case t.otherHolder && (holderCommitted || committed || t.ownHolder):
		return GitHubContradictory
	case t.otherHolder:
		return GitHubOthers
	case t.otherSubscription && (holderCommitted || t.ownSubscription):
		return GitHubShared
	case holderCommitted:
		return GitHubOwn
	case otherCommitted && t.ownSubscription:
		return GitHubTopicOnly
	case otherCommitted, t.otherSubscription:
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
	t := topicMarks{otherSubscription: len(c.OtherSubscriptionTopics(topics)) > 0}
	for _, topic := range topics {
		switch own := slices.Contains(c.Topics(), topic); {
		case strings.HasPrefix(topic, GitHubHolderTopicPrefix):
			t.ownHolder, t.otherHolder = t.ownHolder || own, t.otherHolder || !own
		case own && c.SubscriptionID != "":
			t.ownSubscription = true
		}
	}
	return t
}

// OtherSubscriptionTopics returns those of topics that name a subscription other than the claim's, which leaves out the claim's own, every holder's and any that names no subscription.
func (c GitHubClaim) OtherSubscriptionTopics(topics []string) []string {
	own := GitHubSubscriptionTopic(c.SubscriptionID)
	return slices.DeleteFunc(slices.Clone(topics), func(topic string) bool {
		return topic == own || !strings.HasPrefix(topic, anySubscriptionTopicPrefix)
	})
}
