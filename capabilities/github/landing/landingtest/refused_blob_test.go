package landingtest_test

// Each kit call that commits files answers a wait when GitHub refuses the tree over a blob it accepted moments before.

import (
	"context"
	"errors"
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
