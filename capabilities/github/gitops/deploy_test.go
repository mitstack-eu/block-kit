package gitops_test

// Deploy commits a block's whole desired state once and waits for the verdict on its own commit, the last one when nothing changed, as Argo CD shows its objects at that commit or a later revision holding its files.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
)

// failingNotes answers a failed sync for any revision, since gitopstest seeds a notification by a revision a test cannot know before Deploy commits.
type failingNotes struct{}

func (failingNotes) Latest(_ context.Context, app, revision string) (gitops.Notification, bool, error) {
	return gitops.Notification{App: app, Revision: revision, Phase: "Failed", Health: "Degraded", Message: "one or more objects failed to apply"}, true, nil
}

func alphaDeploy() gitops.BlockDeploy {
	return gitops.BlockDeploy{Files: renderApp("app-alpha", "k3s-fsn1").Files, Message: "deploy app-alpha", Secrets: seededSecrets, Poll: time.Millisecond}
}

// appliesHead stands in for the cluster's node reports, showing app-alpha at repo's head with each object Synced and Healthy but those set.
func appliesHead(repo *gitopstest.Repository, set ...gitopstest.Object) *gitopstest.NodeReports {
	reports := gitopstest.NewNodeReports()
	reports.AppliesHead(alphaCluster, "app-alpha", repo, set...)
	return reports
}

func TestDeploy(t *testing.T) {
	cases := []struct {
		name      string
		notes     func(repo *gitopstest.Repository) gitops.Notifications
		set       []gitopstest.Object
		deploys   int
		in        func() gitops.BlockDeploy
		wantErr   error
		wantVerd  gitops.Verdict
		wantCount int
		check     func(t *testing.T, repo *gitopstest.Repository, first, last gitops.Deployed)
	}{
		{"it commits every file once under the message and answers the verdict on that revision", succeeding, nil, 1, alphaDeploy, nil, gitops.VerdictSucceeded, 1,
			func(t *testing.T, repo *gitopstest.Repository, _, got gitops.Deployed) {
				c := repo.Commits()[0]
				if !got.Changed || got.Revision != c.Revision || got.Outcome.Notification.Revision != got.Revision || got.Outcome.Judged != got.Revision {
					t.Errorf("Deployed = %+v, want changed on revision %q with its notification", got, c.Revision)
				}
				if !reflect.DeepEqual(c.Changes, alphaDeploy().Files) || c.Message != "deploy app-alpha" {
					t.Errorf("commit = %+v, want every file under the message %q", c, "deploy app-alpha")
				}
			}},
		{"an unchanged desired state lands nothing and waits on its own commit", succeeding, nil, 2, alphaDeploy, nil, gitops.VerdictSucceeded, 1,
			func(t *testing.T, _ *gitopstest.Repository, first, again gitops.Deployed) {
				if again.Changed || again.Revision != first.Revision {
					t.Errorf("second Deployed changed, revision = %v, %q; want false and its own commit %q", again.Changed, again.Revision, first.Revision)
				}
			}},
		{"a failed sync with an object of the block OutOfSync comes back as the outcome", func(*gitopstest.Repository) gitops.Notifications { return failingNotes{} },
			[]gitopstest.Object{{Object: alphaAccount, Sync: "OutOfSync", Health: "Missing"}}, 1, alphaDeploy, nil, gitops.VerdictFailed, 1,
			func(t *testing.T, _ *gitopstest.Repository, _, got gitops.Deployed) {
				if got.Outcome.Notification.Phase != "Failed" || !strings.Contains(got.Outcome.Detail, "ServiceAccount app-alpha/app-alpha-runtime reads sync OutOfSync") {
					t.Errorf("outcome = %+v, want the failed sync Argo CD reported and the ServiceAccount it left OutOfSync", got.Outcome)
				}
			}},
		{"a failed sync on no object of the block leaves the objects to decide", func(*gitopstest.Repository) gitops.Notifications { return failingNotes{} }, nil, 1, alphaDeploy, nil, gitops.VerdictSucceeded, 1, nil},
		{"a file carrying a secret is refused and nothing is committed", succeeding, nil, 1, func() gitops.BlockDeploy {
			in := alphaDeploy()
			in.Files["apps/app-alpha/leak.yaml"] = []byte("token: " + githubToken + "\n")
			return in
		}, gitops.ErrSecretInManifest, "", 0, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitopstest.NewRepository()
			d := deployOfAlpha(repo, tc.notes(repo), appliesHead(repo, tc.set...))
			var first, last gitops.Deployed
			var err error

			for i := range tc.deploys {
				last, err = gitops.Deploy(context.Background(), d, tc.in())
				if i == 0 {
					first = last
				}
			}

			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) || last.Outcome.Verdict != tc.wantVerd || len(repo.Commits()) != tc.wantCount {
				t.Fatalf("Deploy = %+v, %v with %d commits; want verdict %q, error %v, %d commits", last, err, len(repo.Commits()), tc.wantVerd, tc.wantErr, tc.wantCount)
			}
			if tc.check != nil {
				tc.check(t, repo, first, last)
			}
		})
	}
}

func TestDeploy_ARemovalThatCommitsNothing(t *testing.T) {
	removal := map[string][]byte{}
	for path := range alphaDeploy().Files {
		removal[path] = nil
	}
	long := make([]map[string][]byte, 60)
	for i := range long {
		long[i] = map[string][]byte{betaPath: fmt.Appendf(nil, "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app-beta-%d\n", i)}
	}
	cases := []struct {
		name    string
		history []map[string][]byte
		want    gitops.Verdict
		detail  string
		err     error
	}{
		{"in an empty repository it succeeds at once", nil, gitops.VerdictSucceeded, "holds none of the block's files", nil},
		{"in a repository whose history never held the block's files it succeeds at once", []map[string][]byte{betaFiles()}, gitops.VerdictSucceeded, "holds none of the block's files", nil},
		{"after a commit that removed the block's files it waits for the verdict on that removal", []map[string][]byte{alphaDeploy().Files, removal}, gitops.VerdictSucceeded, "it removed is applied", nil},
		{"in a history longer than the 50 commits the walk reads it stays pending until the context ends, since the walk cannot show that no commit held the files", long,
			gitops.VerdictPending, "declare no Kubernetes object, and the commit removed none", context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitopstest.NewRepository()
			for _, files := range tc.history {
				mustCommit(t, repo, files)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()

			got, err := gitops.Deploy(ctx, deployOfAlpha(repo, gitopstest.NewNotifications(), appliesHead(repo)), gitops.BlockDeploy{Files: removal, Message: "remove app-alpha", Poll: time.Millisecond})

			if !errors.Is(err, tc.err) || got.Changed || got.Outcome.Verdict != tc.want || !strings.Contains(got.Outcome.Detail, tc.detail) || len(repo.Commits()) != len(tc.history) {
				t.Errorf("Deploy = %+v, %v with %d commits; want %s unchanged with error %v, detail naming %q, and no commit beyond the %d seeded", got, err, len(repo.Commits()), tc.want, tc.err, tc.detail, len(tc.history))
			}
		})
	}
}

func TestDeploy_ARemovalSucceedsAtOnceWhenNoCommitOnGitHubEverHeldTheFiles(t *testing.T) {
	for _, commits := range []int{0, 200} {
		repo, f := newGitHubRepo(t)
		head := f.landSiblings(commits)
		d := deployOfAlpha(gitopstest.NewRepository(), gitopstest.NewNotifications(), gitopstest.NewNodeReports())
		d.Repository = repo
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)

		got, err := gitops.Deploy(ctx, d, gitops.BlockDeploy{Files: map[string][]byte{nsPath: nil, saPath: nil}, Message: "remove app-alpha", Poll: time.Millisecond})

		cancel()
		if err != nil || got.Changed || got.Revision != head || got.Outcome.Verdict != gitops.VerdictSucceeded {
			t.Errorf("Deploy after %d commits = %+v, %v; want %s at head %q with nothing committed", commits, got, err, gitops.VerdictSucceeded, head)
		}
	}
}

// argoAtHead stands in for Argo CD, which reports only the newest revision it synced, here a healthy head, and lands a sibling block's commit on its first read when one is armed.
type argoAtHead struct {
	repo    *gitopstest.Repository
	sibling map[string][]byte
}

func (a *argoAtHead) Latest(ctx context.Context, app, revision string) (gitops.Notification, bool, error) {
	if a.sibling != nil {
		head, err := a.repo.Head(ctx)
		if err != nil {
			return gitops.Notification{}, false, err
		}
		if _, err := a.repo.Commit(ctx, head, a.sibling, "app-beta: deploy"); err != nil {
			return gitops.Notification{}, false, err
		}
		a.sibling = nil
	}
	head, err := a.repo.Head(ctx)
	if err != nil || (revision != "" && revision != head) {
		return gitops.Notification{}, false, err
	}
	return gitops.Notification{App: app, Revision: head, Phase: "Succeeded", Health: "Healthy"}, true, nil
}

func betaFiles() map[string][]byte {
	return map[string][]byte{betaPath: []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app-beta\n")}
}

func betaDeploy() gitops.BlockDeploy {
	return gitops.BlockDeploy{Files: betaFiles(), Message: "deploy app-beta", Poll: time.Millisecond}
}

// deployBriefly bounds a Deploy, so one held on a revision Argo CD never reports ends in DeadlineExceeded.
func deployBriefly(t *testing.T, repo *gitopstest.Repository, notes gitops.Notifications, b gitops.BlockDeploy) gitops.Deployed {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	got, err := gitops.Deploy(ctx, deployOfAlpha(repo, notes, appliesHead(repo)), b)
	if err != nil || got.Outcome.Verdict != gitops.VerdictSucceeded {
		t.Fatalf("Deploy(%s) = %+v, %v; want it settled on Argo CD's newest revision among %v", b.Message, got, err, revisionsOf(repo))
	}
	return got
}

func revisionsOf(repo *gitopstest.Repository) []string {
	var revisions []string
	for _, c := range repo.Commits() {
		revisions = append(revisions, c.Revision+" "+c.Message)
	}
	return revisions
}

func TestDeploy_SharedRepository(t *testing.T) {
	t.Run("a sibling's commit landing after the block's own leaves it waiting on its own, and it settles on Argo CD's newer revision", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		argo := &argoAtHead{repo: repo, sibling: betaFiles()}

		got := deployBriefly(t, repo, argo, alphaDeploy())

		commits := repo.Commits()
		if len(commits) != 2 || got.Revision != commits[0].Revision || got.Outcome.Notification.Revision != commits[1].Revision || got.Outcome.Judged != commits[1].Revision {
			t.Errorf("Deployed on %q settled at %q, commits %v; want its own commit first and the sibling's after it as the settled revision", got.Revision, got.Outcome.Notification.Revision, revisionsOf(repo))
		}
	})
	t.Run("files already at head, where head is a sibling's commit, record the block's own last commit and settle", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		argo := &argoAtHead{repo: repo}
		first := deployBriefly(t, repo, argo, alphaDeploy())
		sibling, err := repo.Commit(context.Background(), first.Revision, betaFiles(), "deploy app-beta")
		if err != nil {
			t.Fatal(err)
		}

		again := deployBriefly(t, repo, argo, alphaDeploy())

		if again.Changed || again.Revision != first.Revision || again.Outcome.Notification.Revision != sibling {
			t.Errorf("second Deployed = %+v; want unchanged on its own commit %q, settled at the sibling's head %q", again, first.Revision, sibling)
		}
	})
	t.Run("two blocks committing at one moment each record their own commit, and neither is held on the other's", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		argo := &argoAtHead{repo: repo}
		repo.MoveTip(1, betaFiles())

		alpha := deployBriefly(t, repo, argo, alphaDeploy())
		beta := deployBriefly(t, repo, argo, betaDeploy())

		commits := repo.Commits()
		if len(commits) != 2 || beta.Revision != commits[0].Revision || alpha.Revision != commits[1].Revision {
			t.Errorf("alpha on %q, beta on %q, commits %v; want beta's commit first and alpha's landed on it, each recorded by its own block", alpha.Revision, beta.Revision, revisionsOf(repo))
		}
	})
}

func succeeding(repo *gitopstest.Repository) gitops.Notifications {
	notes := gitopstest.NewNotifications()
	notes.SucceedCommits("app-alpha", repo)
	return notes
}
