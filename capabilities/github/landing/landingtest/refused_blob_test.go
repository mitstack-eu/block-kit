package landingtest_test

// Each kit call that commits files answers a wait when GitHub refuses the tree over a blob it accepted moments before.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/handler"
)

func TestCommits_ATreeRefusedForABlobGitHubTookWaitsAMinuteAndTheNextRunCommitsUploadingNothingAgain(t *testing.T) {
	const path, content = "a.yaml", "kind: Namespace\n"
	files := map[string]string{path: content}
	for name, commit := range map[string]func(ctx context.Context, c *ghapi.Client, head string) error{
		"gitops.GitHubRepository.Commit": func(ctx context.Context, c *ghapi.Client, head string) error {
			_, err := (&gitops.GitHubRepository{Client: c, Repo: repo}).Commit(ctx, head, map[string][]byte{path: []byte(content)}, "update")
			return err
		},
		"landing.Land": func(ctx context.Context, c *ghapi.Client, _ string) error {
			_, err := landing.Land(ctx, c, landing.Landing{Repository: repo, Message: "land", Files: files})
			return err
		},
		"landing.Propose": func(ctx context.Context, c *ghapi.Client, _ string) error {
			return landing.Propose(ctx, c, landing.Proposal{Subscription: "sub_1", Repository: repo, Name: "component", Title: "propose", Files: files})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, sent := landingtest.New(t, repo), map[string]int{}
			f.Seed(map[string]string{"README.md": "host\n"})
			const git = "/repos/" + repo + "/git/"
			f.BeforeWrite(func(_, route string) error {
				sent[route]++
				if route == git+"trees" && sent[route] == 1 {
					return errors.New("tree.sha " + ghapi.BlobSHA([]byte(content)) + " is not a valid blob")
				}
				return nil
			})
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			c := client(f)
			c.Pace = ghapi.NewContentPace(func() time.Time { return now }, func(context.Context, time.Duration) error { return nil })

			refused := commit(t.Context(), c, f.Head())
			again := commit(t.Context(), c, f.Head())

			var wait *handler.Waiting
			if !errors.As(refused, &wait) || !wait.Redrive || !wait.LookAgainAt.Equal(now.Add(time.Minute)) {
				t.Errorf("a commit whose tree GitHub refused for the blob it just took = %v; want a handler.Waiting that redrives in a minute", refused)
			}
			if again != nil || sent[git+"blobs"] != 1 || sent[git+"commits"] != 1 {
				t.Errorf("the commit run again = %v, both runs sending %v; want one commit on the one upload", again, sent)
			}
		})
	}
}

// host is a fake repository whose trees are refused over the content of refused, when set.
type host struct {
	*landingtest.Fake
	client  *ghapi.Client
	refused string
}

func newHost(t *testing.T) *host {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "host\n"})
	h := &host{Fake: f, client: client(f)}
	f.BeforeWrite(func(_, route string) error {
		if h.refused == "" || route != "/repos/"+repo+"/git/trees" {
			return nil
		}
		return errors.New("tree.sha " + ghapi.BlobSHA([]byte(h.refused)) + " is not a valid blob")
	})
	return h
}

func (h *host) commit(t *testing.T, path, content string) error {
	_, err := (&gitops.GitHubRepository{Client: h.client, Repo: repo}).Commit(t.Context(), h.Head(), map[string][]byte{path: []byte(content)}, "update")
	return err
}

func TestCommits_ACommitRefusedOnEveryRunIsReportedRefusedAfterTwoWaitsThoughOthersLandBetween(t *testing.T) {
	h := newHost(t)
	var waits int
	var err error
	for wait := new(handler.Waiting); waits < 6; waits++ {
		h.refused = "mine\n"
		if err = h.commit(t, "mine.yaml", h.refused); !errors.As(err, &wait) {
			break
		}
		h.refused = ""
		if other := h.commit(t, "other.yaml", strings.Repeat("other\n", waits+1)); other != nil {
			t.Fatalf("the other commit = %v; want it to land", other)
		}
	}
	if refused := new(handler.Refused); !errors.As(err, &refused) || waits != 2 {
		t.Errorf("a commit GitHub refuses on every run = %v after %d waits; want GitHub's refusal after 2", err, waits)
	}
}

func TestCommits_ATreeRefusedAfterAnotherCommitLandedSinceItsUploadStillWaits(t *testing.T) {
	h, landed := newHost(t), false
	h.BeforeWrite(func(_, route string) error {
		if landed || route != "/repos/"+repo+"/git/trees" {
			return nil
		}
		landed = true
		if err := h.commit(t, "other.yaml", "other\n"); err != nil {
			t.Errorf("the other commit = %v; want it to land", err)
		}
		return errors.New("tree.sha " + ghapi.BlobSHA([]byte("mine\n")) + " is not a valid blob")
	})

	err := h.commit(t, "mine.yaml", "mine\n")

	if wait := new(handler.Waiting); !errors.As(err, &wait) {
		t.Errorf("a commit whose tree GitHub refused once another commit landed = %v; want a handler.Waiting", err)
	}
}

func TestCommits_ACommitWaitsThoughAnotherSpentItsWaitsAndNeverRanAgain(t *testing.T) {
	h := newHost(t)
	wait := new(handler.Waiting)
	for range 2 {
		h.refused = "abandoned\n"
		if err := h.commit(t, "abandoned.yaml", h.refused); !errors.As(err, &wait) {
			t.Fatalf("the abandoned commit = %v; want a handler.Waiting", err)
		}
	}
	h.refused = "later\n"

	err := h.commit(t, "later.yaml", h.refused)

	if !errors.As(err, &wait) {
		t.Errorf("the first run of a commit after another left its two waits spent = %v; want a handler.Waiting", err)
	}
}
