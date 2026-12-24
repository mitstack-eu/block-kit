package observe_test

// A claim says whose a GitHub repository is from its topics and from the trailers of a commit on it.

import (
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	firstSubTopic     = "mitstack-sub-first"
	secondSubTopic    = "mitstack-sub-second"
	firstHolderTopic  = "mitstack-holder-d29a86b9ee239aa353377a46"
	secondHolderTopic = "mitstack-holder-b65f13c38dfa82bef3025def"
)

var (
	firstClaim = observe.GitHubClaim{SubscriptionID: "sub_first", HolderID: "app_one"}
	noHolder   = observe.GitHubClaim{SubscriptionID: "sub_first"}
)

func TestGitHubClaim_OwnershipFollowsTheCommitAboveTheTopics(t *testing.T) {
	const (
		byFirst         = "seed\n\nMitstack-Holder: app_one\nMitstack-Subscription: sub_first"
		bySecond        = "seed\n\nMitstack-Holder: app_two\nMitstack-Subscription: sub_second"
		byFirstsOther   = "seed\n\nMitstack-Holder: app_one\nMitstack-Subscription: sub_second"
		byFirstUnnamed  = "seed\n\nMitstack-Subscription: sub_first"
		bySecondUnnamed = "seed\n\nMitstack-Subscription: sub_second"
	)
	for _, c := range []struct {
		name    string
		claim   observe.GitHubClaim
		topics  []string
		message string
		want    observe.GitHubOwnership
	}{
		{"nothing marks it", firstClaim, nil, "", observe.GitHubUnmarked},
		{"topics and a commit that are no mark", firstClaim, []string{"go", "mitstack"}, "by hand", observe.GitHubUnmarked},
		{"the commit names this holder and no topic does", firstClaim, nil, byFirst, observe.GitHubOwn},
		{"the commit names this holder through its other subscription", firstClaim, []string{firstSubTopic}, byFirstsOther, observe.GitHubOwn},
		{"the commit names this holder and a topic its other subscription", firstClaim, []string{secondSubTopic}, byFirstsOther, observe.GitHubShared},
		{"this holder took over a repository another subscription still marks", firstClaim, []string{firstSubTopic, firstHolderTopic, secondSubTopic}, byFirst, observe.GitHubShared},
		{"the commit names another holder", firstClaim, nil, bySecond, observe.GitHubOthers},
		{"the commit names another holder and the topics this one", firstClaim, []string{firstSubTopic, firstHolderTopic}, bySecond, observe.GitHubOthers},
		{"the commit names this subscription and a topic another holder", firstClaim, []string{secondHolderTopic}, byFirstUnnamed, observe.GitHubContradictory},
		{"the commit names this holder through its other subscription and a topic another", firstClaim, []string{secondHolderTopic}, byFirstsOther, observe.GitHubContradictory},
		{"the topics name this holder and another", firstClaim, []string{firstHolderTopic, secondHolderTopic}, "", observe.GitHubContradictory},
		{"a topic names another holder", firstClaim, []string{secondHolderTopic}, "", observe.GitHubOthers},
		{"the commit names this subscription and no holder", firstClaim, []string{firstSubTopic}, byFirstUnnamed, observe.GitHubOwn},
		{"the commit names another subscription and no holder", firstClaim, nil, bySecondUnnamed, observe.GitHubOthers},
		{"a topic names another subscription", firstClaim, []string{secondSubTopic}, "", observe.GitHubOthers},
		{"two subscriptions' topics and the other's commit", firstClaim, []string{firstSubTopic, secondSubTopic}, bySecondUnnamed, observe.GitHubShared},
		{"two subscriptions' topics and this one's commit", firstClaim, []string{firstSubTopic, secondSubTopic}, byFirstUnnamed, observe.GitHubShared},
		{"this subscription's topic alone and the other's commit", firstClaim, []string{firstSubTopic}, bySecondUnnamed, observe.GitHubTopicOnly},
		{"both of this claim's topics and no commit", firstClaim, []string{firstSubTopic, firstHolderTopic}, "", observe.GitHubOwn},
		{"this subscription's topic and no commit", firstClaim, []string{firstSubTopic}, "", observe.GitHubUnmarked},
		{"this holder's topic and no commit", firstClaim, []string{firstHolderTopic}, "", observe.GitHubUnmarked},
		{"no holder asks and the commit names its subscription", noHolder, []string{firstHolderTopic}, byFirst, observe.GitHubOwn},
		{"no holder asks, and its commit names one and a topic another", noHolder, []string{firstHolderTopic, secondHolderTopic}, byFirst, observe.GitHubContradictory},
		{"no holder asks, and its commit names none and a topic one", noHolder, []string{firstSubTopic, secondHolderTopic}, byFirstUnnamed, observe.GitHubContradictory},
		{"no holder asks and the commit names another's", noHolder, []string{firstSubTopic}, bySecond, observe.GitHubOthers},
		{"no holder asks and nothing marks it", noHolder, nil, "", observe.GitHubUnmarked},
		{"no holder asks and a topic names one", noHolder, []string{firstHolderTopic}, "", observe.GitHubOthers},
		{"nobody asks and the commit names a subscription", observe.GitHubClaim{}, []string{"mitstack-"}, byFirstUnnamed, observe.GitHubOthers},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.claim.Ownership(c.topics, c.message); got != c.want {
				t.Errorf("%+v.Ownership(%q, %q) = %v; want %v", c.claim, c.topics, c.message, got, c.want)
			}
		})
	}
}

func TestGitHubClaim_OwnershipByTopicsLeavesOpenWhatOnlyTheCommitCouldTell(t *testing.T) {
	for _, c := range []struct {
		name   string
		claim  observe.GitHubClaim
		topics []string
		want   observe.GitHubOwnership
	}{
		{"no topic names anyone", firstClaim, []string{"go"}, observe.GitHubUntold},
		{"both of this claim's topics", firstClaim, []string{firstSubTopic, firstHolderTopic}, observe.GitHubOwn},
		{"one of this claim's topics", firstClaim, []string{firstSubTopic}, observe.GitHubUnmarked},
		{"another holder's topic", firstClaim, []string{secondHolderTopic}, observe.GitHubOthers},
		{"no holder asks", noHolder, []string{firstSubTopic}, observe.GitHubUntold},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.claim.OwnershipByTopics(c.topics); got != c.want {
				t.Errorf("%+v.OwnershipByTopics(%q) = %v; want %v", c.claim, c.topics, got, c.want)
			}
		})
	}
}

func TestGitHubOwnership_ReadsAnUndecidedAnswerAsAnothers(t *testing.T) {
	var undecided observe.GitHubOwnership
	if undecided != observe.GitHubOthers {
		t.Errorf("the zero GitHubOwnership = %v; want GitHubOthers, so an answer nobody decided deletes nothing", undecided)
	}
}

func TestGitHubClaimOf_TakesTheRequestsSubscriptionAndHolder(t *testing.T) {
	for _, c := range []struct {
		name string
		d    contract.Desired
		want observe.GitHubClaim
	}{
		{"a holder", contract.Desired{Identity: contract.Identity{SubscriptionID: "sub_first"}, Holder: &contract.Holder{ID: "app_one", Name: "shop", Purpose: "app"}}, firstClaim},
		{"no holder", contract.Desired{Identity: contract.Identity{SubscriptionID: "sub_first"}}, noHolder},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := observe.GitHubClaimOf(c.d); got != c.want {
				t.Errorf("GitHubClaimOf(%+v) = %+v; want %+v", c.d, got, c.want)
			}
		})
	}
}

func TestGitHubClaim_KeepingHolderTakesOnlyTheHolderItsOwnSubscriptionsCommitNames(t *testing.T) {
	for message, want := range map[string]observe.GitHubClaim{"seed\n\nMitstack-Holder: app_one\nMitstack-Subscription: sub_first": firstClaim, "seed\n\nMitstack-Holder: app_two\nMitstack-Subscription: sub_second": noHolder} {
		if got := noHolder.KeepingHolder(message); got != want {
			t.Errorf("%+v.KeepingHolder(%q) = %+v; want %+v", noHolder, message, got, want)
		}
	}
}

func TestGitHubClaim_TopicsNameTheSubscriptionAndTheHolderWhenThereIsOne(t *testing.T) {
	for _, c := range []struct {
		name  string
		claim observe.GitHubClaim
		want  []string
	}{
		{"a holder", firstClaim, []string{firstSubTopic, firstHolderTopic}},
		{"no holder", noHolder, []string{firstSubTopic}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.claim.Topics(); !slices.Equal(got, c.want) {
				t.Errorf("%+v.Topics() = %q; want %q", c.claim, got, c.want)
			}
		})
	}
}

func TestGitHubClaim_OtherSubscriptionTopicsLeaveOutItsOwnAndEveryHolders(t *testing.T) {
	if got := firstClaim.OtherSubscriptionTopics([]string{"go", "mitstack", firstHolderTopic, secondSubTopic, firstSubTopic, secondHolderTopic, "mitstack-sub-third"}); !slices.Equal(got, []string{secondSubTopic, "mitstack-sub-third"}) {
		t.Errorf("%+v.OtherSubscriptionTopics = %q; want the second and third subscription's topics alone", firstClaim, got)
	}
}

func TestGitHubClaim_TrailersAreTheParagraphGitHubTrailersReadsBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		claim observe.GitHubClaim
		want  string
	}{
		{"a holder", firstClaim, "Mitstack-Holder: app_one\nMitstack-Subscription: sub_first"},
		{"no holder", noHolder, "Mitstack-Subscription: sub_first"},
	} {
		t.Run(c.name, func(t *testing.T) {
			trailers, err := c.claim.Trailers()
			if err != nil || trailers != c.want {
				t.Fatalf("%+v.Trailers() = %q, %v; want %q", c.claim, trailers, err, c.want)
			}
			coAuthors := "\n\nCo-authored-by: app[bot] <1+app[bot]@users.noreply.github.com>\nCo-authored-by: Ada <ada@example.com>\n"
			for _, after := range []string{"\n", coAuthors, "\n\n---------" + coAuthors} {
				if got := observe.GitHubTrailers("seed\n\n" + trailers + after); got != c.claim {
					t.Errorf("GitHubTrailers of a message closing with %q = %+v; want %+v", trailers+after, got, c.claim)
				}
			}
		})
	}
}

func TestGitHubClaim_TrailersRefuseAnIDNoTrailerLineCanCarry(t *testing.T) {
	for _, c := range []struct {
		name  string
		claim observe.GitHubClaim
	}{
		{"a line break in the holder", observe.GitHubClaim{SubscriptionID: "sub_first", HolderID: "app_one\nMitstack-Holder: app_two"}},
		{"a space in the subscription", observe.GitHubClaim{SubscriptionID: "sub first", HolderID: "app_one"}},
		{"a control character", observe.GitHubClaim{SubscriptionID: "sub_first", HolderID: "app\x00one"}},
		{"no subscription", observe.GitHubClaim{HolderID: "app_one"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, err := c.claim.Trailers(); err == nil || got != "" {
				t.Errorf("%+v.Trailers() = %q, %v; want no text and an error", c.claim, got, err)
			}
		})
	}
}

func TestAddGitHubTrailers_PutsEachTrailerAMessageLacksWhereGitHubTrailersReadsIt(t *testing.T) {
	const (
		first, note = "Mitstack-Subscription: sub_first", "Kept-Files: 2"
		holder      = "Mitstack-Holder: app_one"
		coAuthor    = "\n\nCo-authored-by: Ada <ada@example.com>"
	)
	for message, want := range map[string]string{
		"seed":                           "seed\n\n" + first + "\n" + note,
		"seed\n\nwritten by hand":        "seed\n\nwritten by hand\n\n" + first + "\n" + note,
		"seed\n\n" + holder:              "seed\n\n" + holder + "\n" + first + "\n" + note,
		"seed\n\nSigned-off-by: Ada":     "seed\n\nSigned-off-by: Ada\n" + first + "\n" + note,
		"seed\n\nwritten by\n" + first:   "seed\n\nwritten by\n" + first + "\n" + note,
		"seed" + coAuthor:                "seed\n\n" + first + "\n" + note + coAuthor,
		"seed\n\n" + first + coAuthor:    "seed\n\n" + first + "\n" + note + coAuthor,
		"seed\n\n" + first + "\n" + note: "seed\n\n" + first + "\n" + note,
	} {
		if got := observe.AddGitHubTrailers(message, first, note); got != want {
			t.Errorf("AddGitHubTrailers(%q) = %q; want %q", message, got, want)
		}
	}
}

func TestGitHubTrailers_ReadsOnlyAClosingParagraphAfterTheSubject(t *testing.T) {
	for _, c := range []struct{ name, message string }{
		{"the subject alone", "Mitstack-Holder: app_one"},
		{"a paragraph with text after it", "seed\n\nMitstack-Holder: app_one\n\nwritten by hand"},
		{"a paragraph with a co-author and text after it", "seed\n\nMitstack-Holder: app_one\n\nCo-authored-by: Ada <ada@example.com>\nwritten by hand"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := observe.GitHubTrailers(c.message); got != (observe.GitHubClaim{}) {
				t.Errorf("GitHubTrailers(%q) = %+v; want nobody named", c.message, got)
			}
		})
	}
}
