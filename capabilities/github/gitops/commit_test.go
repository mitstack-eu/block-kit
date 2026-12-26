package gitops_test

// CommitManifests commits on head what differs, retrying a moved tip, returns the block's own last commit when nothing differs, and refuses a secret before any write; LastChanged finds that commit from any revision; Revert restores the block's files to the last revision Argo CD judged healthy.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
	"github.com/mitstack-eu/block-kit/contract"
)

const (
	nsPath     = "apps/app-alpha/namespace.yaml"
	saPath     = "apps/app-alpha/serviceaccount.yaml"
	betaPath   = "apps/app-beta/namespace.yaml"
	dbPassword = "s3cr3t-db-password-value"
)

func alphaFiles() map[string][]byte {
	return map[string][]byte{
		nsPath: []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app-alpha\n"),
		saPath: []byte("apiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: app-alpha-runtime\n  namespace: app-alpha\n"),
	}
}

func with(files map[string][]byte, path string, content []byte) map[string][]byte {
	files[path] = content
	return files
}

// wantFilesAt checks every file stands at revision with exactly its content, a nil content meaning absent.
func wantFilesAt(t *testing.T, repo gitops.Repository, revision string, files map[string][]byte) {
	t.Helper()
	for path, want := range files {
		got, ok, err := repo.ReadFile(context.Background(), revision, path)
		switch {
		case err != nil:
			t.Errorf("ReadFile(%s, %s): %v", revision, path, err)
		case want == nil && ok:
			t.Errorf("%s stands at %s with %q, want it absent", path, revision, got)
		case want != nil && (!ok || string(got) != string(want)):
			t.Errorf("%s at %s = %q (present %v), want %q", path, revision, got, ok, want)
		}
	}
}

func TestCommitManifests(t *testing.T) {
	ctx := context.Background()
	foreign := map[string][]byte{betaPath: []byte("beta\n")}
	cases := []struct {
		name        string
		seed        func(t *testing.T, repo *gitopstest.Repository) string
		files       map[string][]byte
		secrets     []string
		wantChanged bool
		wantErr     error
		check       func(t *testing.T, repo *gitopstest.Repository, seeded, rev string, err error)
	}{
		{"on an empty repository it commits the files under the message and returns the new head", nil, alphaFiles(), nil, true, nil,
			func(t *testing.T, repo *gitopstest.Repository, _, rev string, _ error) {
				head, _ := repo.Head(ctx)
				commits := repo.Commits()
				if rev == "" || rev != head || len(commits) != 1 || commits[0].Parent != "" || commits[0].Message != "app-alpha" {
					t.Errorf("revision %q, head %q, commits %+v; want one parentless commit with the message handed in at head", rev, head, commits)
				}
				wantFilesAt(t, repo, rev, alphaFiles())
			}},
		{"files already at head commit nothing and return head", func(t *testing.T, repo *gitopstest.Repository) string {
			return mustCommit(t, repo, alphaFiles())
		}, alphaFiles(), nil, false, nil,
			func(t *testing.T, repo *gitopstest.Repository, seeded, rev string, _ error) {
				if rev != seeded || len(repo.Commits()) != 1 {
					t.Errorf("revision %q with %d commits, want head %q and no new commit", rev, len(repo.Commits()), seeded)
				}
			}},
		{"files already at head, where head is a sibling's commit, return the block's own last commit and not head", func(t *testing.T, repo *gitopstest.Repository) string {
			own := mustCommit(t, repo, alphaFiles())
			landOn(t, repo, own, foreign)
			return own
		}, alphaFiles(), nil, false, nil,
			func(t *testing.T, repo *gitopstest.Repository, seeded, rev string, _ error) {
				head, _ := repo.Head(ctx)
				if rev != seeded || len(repo.Commits()) != 2 {
					t.Errorf("revision %q with %d commits, want the block's own commit %q, not the sibling's head %q, and no new commit", rev, len(repo.Commits()), seeded, head)
				}
			}},
		{"a removal of files no commit ever held returns the oldest commit read, from which head holds them as they are", func(t *testing.T, repo *gitopstest.Repository) string {
			first := landOn(t, repo, "", foreign)
			landOn(t, repo, first, map[string][]byte{betaPath: []byte("beta 2\n")})
			return first
		}, map[string][]byte{nsPath: nil}, nil, false, nil,
			func(t *testing.T, repo *gitopstest.Repository, seeded, rev string, _ error) {
				if rev != seeded || len(repo.Commits()) != 2 {
					t.Errorf("revision %q with %d commits, want the oldest commit %q and no new commit", rev, len(repo.Commits()), seeded)
				}
			}},
		{"one changed file commits on top of head and keeps every other path", func(t *testing.T, repo *gitopstest.Repository) string {
			landOn(t, repo, "", foreign)
			return mustCommit(t, repo, alphaFiles())
		}, with(alphaFiles(), saPath, []byte("kind: ServiceAccount\nlabels: {tier: web}\n")), nil, true, nil,
			func(t *testing.T, repo *gitopstest.Repository, seeded, rev string, _ error) {
				commits := repo.Commits()
				if last := commits[len(commits)-1]; rev == seeded || last.Parent != seeded {
					t.Errorf("revision %q on parent %q, want a new revision on head %q", rev, last.Parent, seeded)
				}
				wantFilesAt(t, repo, rev, with(alphaFiles(), saPath, []byte("kind: ServiceAccount\nlabels: {tier: web}\n")))
				wantFilesAt(t, repo, rev, foreign)
			}},
		{"a tip another writer moves twice is re-read and the commit lands on its latest commit", func(t *testing.T, repo *gitopstest.Repository) string {
			repo.MoveTip(2, foreign)
			return ""
		}, alphaFiles(), nil, true, nil,
			func(t *testing.T, repo *gitopstest.Repository, _, rev string, _ error) {
				commits := repo.Commits()
				if len(commits) != 3 || commits[2].Revision != rev || commits[2].Parent != commits[1].Revision {
					t.Fatalf("commits %+v, want two foreign commits, then ours %q on the second", commits, rev)
				}
				wantFilesAt(t, repo, rev, alphaFiles())
				wantFilesAt(t, repo, rev, foreign)
			}},
		{"a tip that keeps moving ends in ErrStaleBase after a bounded number of tries", func(t *testing.T, repo *gitopstest.Repository) string {
			repo.MoveTip(1000, foreign)
			return ""
		}, alphaFiles(), nil, false, gitops.ErrStaleBase,
			func(t *testing.T, repo *gitopstest.Repository, _, _ string, _ error) {
				// Each try lands one foreign commit and none of ours.
				if tries := len(repo.Commits()); tries < 2 || tries >= 1000 {
					t.Errorf("CommitManifests tried %d times, want a retry and a bound well below 1000", tries)
				}
				head, _ := repo.Head(ctx)
				wantFilesAt(t, repo, head, map[string][]byte{nsPath: nil})
			}},
		{"a file holding a secret verbatim is refused before any write", nil,
			with(alphaFiles(), "apps/app-alpha/configmap.yaml", []byte("kind: ConfigMap\ndata:\n  DATABASE_URL: postgres://app:"+dbPassword+"@db/app\n")),
			[]string{"unrelated-value", dbPassword}, false, gitops.ErrSecretInManifest, refusedNaming("apps/app-alpha/configmap.yaml")},
		{"a file holding a secret as its standard base64 is refused before any write", nil,
			with(alphaFiles(), "apps/app-alpha/secret.yaml", []byte("kind: Secret\ndata:\n  password: "+base64.StdEncoding.EncodeToString([]byte(dbPassword))+"\n")),
			[]string{dbPassword}, false, gitops.ErrSecretInManifest, refusedNaming("apps/app-alpha/secret.yaml")},
		{"an empty secret value refuses nothing", nil, alphaFiles(), []string{"", "never-in-a-file"}, true, nil,
			func(t *testing.T, repo *gitopstest.Repository, _, _ string, _ error) {
				if got := len(repo.Commits()); got != 1 {
					t.Errorf("Commits = %d, want 1", got)
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitopstest.NewRepository()
			seeded := ""
			if tc.seed != nil {
				seeded = tc.seed(t, repo)
			}

			rev, changed, err := gitops.CommitManifests(ctx, repo, tc.files, "app-alpha", tc.secrets)

			if changed != tc.wantChanged || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("CommitManifests = %q, %v, %v; want changed %v and error %v", rev, changed, err, tc.wantChanged, tc.wantErr)
			}
			if err != nil {
				for _, secret := range tc.secrets {
					if secret != "" && (strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte(secret)))) {
						t.Errorf("error %q carries a secret value, verbatim or base64", err)
					}
				}
			}
			tc.check(t, repo, seeded, rev, err)
		})
	}
}

func mustCommit(t *testing.T, repo *gitopstest.Repository, files map[string][]byte) string {
	t.Helper()
	rev, _, err := gitops.CommitManifests(context.Background(), repo, files, "seed", nil)
	if err != nil {
		t.Fatalf("seeding CommitManifests: %v", err)
	}
	return rev
}

// refusedNaming checks a refused manifest set names its offending path and writes nothing, not even its clean files.
func refusedNaming(path string) func(t *testing.T, repo *gitopstest.Repository, _, _ string, err error) {
	return func(t *testing.T, repo *gitopstest.Repository, _, _ string, err error) {
		t.Helper()
		if got := len(repo.Commits()); got != 0 {
			t.Errorf("Commits = %d, want 0", got)
		}
		if !strings.Contains(err.Error(), path) {
			t.Errorf("refusal %q does not name the offending path %s", err, path)
		}
	}
}

const (
	revertApp       = "app-alpha"
	alphaDeployment = "apps/app-alpha/deployment.yaml"
	alphaService    = "apps/app-alpha/service.yaml"
	alphaConfig     = "apps/app-alpha/config.yaml"
	alphaWorker     = "apps/app-alpha/worker.yaml"
)

// errSaying stands for an error whose text holds the fragment, in a case with no sentinel to match.
type errSaying string

func (e errSaying) Error() string { return string(e) }

func errMatches(err, want error) bool {
	var fragment errSaying
	switch {
	case want == nil:
		return err == nil
	case errors.As(want, &fragment):
		return err != nil && strings.Contains(err.Error(), string(fragment))
	default:
		return errors.Is(err, want)
	}
}

type revertHistory struct {
	t       *testing.T
	repo    *gitopstest.Repository
	notes   *gitopstest.Notifications
	healthy string
}

func (h *revertHistory) commit(changes map[string][]byte) string {
	h.t.Helper()
	head, _ := h.repo.Head(context.Background())
	return landOn(h.t, h.repo, head, changes)
}

func (h *revertHistory) judgedHealthy(rev string) string {
	h.notes.Set(gitops.Notification{App: revertApp, Revision: rev, Phase: "Succeeded", Health: "Healthy"})
	h.healthy = rev
	return rev
}

func (h *revertHistory) judgedDegradedSince(rev string) string {
	h.notes.Set(gitops.Notification{App: revertApp, Revision: rev, Phase: "Succeeded", Health: "Degraded"})
	return rev
}

func (h *revertHistory) judgedFailed(rev string) string {
	h.notes.Set(gitops.Notification{App: revertApp, Revision: rev, Phase: "Failed", Health: "Degraded"})
	return rev
}

func ownsAlpha(gitops.Repository) gitops.Owned {
	return func(context.Context, string) ([]string, error) {
		return []string{alphaDeployment, alphaService, alphaConfig, alphaWorker}, nil
	}
}

func ownsWorkerWhileHeld(repo gitops.Repository) gitops.Owned {
	return func(ctx context.Context, revision string) ([]string, error) {
		if _, held, err := repo.ReadFile(ctx, revision, alphaWorker); err != nil || held {
			return []string{alphaDeployment, alphaWorker}, err
		}
		return []string{alphaDeployment}, nil
	}
}

func image(tag string) []byte { return []byte("image: " + tag + "\n") }

func TestRevert(t *testing.T) {
	ctx := context.Background()
	beta := []byte("beta: b1\n")
	cases := []struct {
		name string
		// history lands commits and verdicts, and returns the revision Argo CD failed.
		history     func(h *revertHistory) string
		owned       func(gitops.Repository) gitops.Owned
		wantErr     error
		wantFiles   map[string][]byte
		wantCommits int
	}{
		{"a head two commits past the last healthy revision gets every owned file back as it stood there in one commit", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaService: []byte("port: 80\n")}))
			h.commit(map[string][]byte{alphaDeployment: image("v2")})
			return h.judgedFailed(h.commit(map[string][]byte{alphaService: []byte("port: 81\n"), alphaConfig: []byte("debug: true\n")}))
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: image("v1"), alphaService: []byte("port: 80\n"), alphaConfig: nil}, 4},
		{"a file the block owned at the healthy revision and dropped since comes back", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaWorker: []byte("worker: v1\n")}))
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2"), alphaWorker: nil}))
		}, ownsWorkerWhileHeld, nil, map[string][]byte{alphaDeployment: image("v1"), alphaWorker: []byte("worker: v1\n")}, 3},
		{"another block's file committed after the healthy revision stays as its commit left it", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			h.commit(map[string][]byte{betaPath: beta})
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: image("v1"), betaPath: beta}, 4},
		{"a later commit changing only another block's file lets the revert land on top of it", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
			h.commit(map[string][]byte{betaPath: beta})
			return failed
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: image("v1"), betaPath: beta}, 4},
		{"a first deploy Argo CD never judged healthy has every file its commit added removed", func(h *revertHistory) string {
			h.commit(map[string][]byte{betaPath: beta})
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaService: []byte("port: 80\n")}))
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: nil, alphaService: nil, betaPath: beta}, 3},
		{"a first deploy into an empty repository Argo CD never judged healthy has every file removed", func(h *revertHistory) string {
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaService: []byte("port: 80\n")}))
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: nil, alphaService: nil}, 2},
		{"a first commit whose sync succeeded and whose newest notification reads degraded keeps its files, since it may have run healthy before", func(h *revertHistory) string {
			h.judgedDegradedSince(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
		}, ownsAlpha, errSaying("may have run healthy"), map[string][]byte{alphaDeployment: image("v2")}, 2},
		{"a first commit whose newest notification is a failed sync keeps its files, since a later sync may have failed after a healthy one", func(h *revertHistory) string {
			h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
		}, ownsAlpha, errSaying("may have run healthy"), map[string][]byte{alphaDeployment: image("v2")}, 2},
		{"a first commit Argo CD's record no longer holds, with no healthy revision since, reverts nothing", func(h *revertHistory) string {
			h.commit(map[string][]byte{alphaDeployment: image("v1")})
			return h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
		}, ownsAlpha, errSaying("may have run healthy"), map[string][]byte{alphaDeployment: image("v2")}, 2},
		{"a head moved past the failed revision by a commit changing the block's files gets no revert", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
			h.commit(map[string][]byte{alphaDeployment: image("v3")})
			return failed
		}, ownsAlpha, gitops.ErrHeadMoved, map[string][]byte{alphaDeployment: image("v3")}, 3},
		{"a head moved past the failed revision by a commit deleting a file the block owned there gets no revert", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaWorker: []byte("worker: v1\n")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2"), alphaWorker: []byte("worker: v2\n")}))
			h.commit(map[string][]byte{alphaWorker: nil})
			return failed
		}, ownsWorkerWhileHeld, gitops.ErrHeadMoved, map[string][]byte{alphaDeployment: image("v2"), alphaWorker: nil}, 3},
		{"a failed head whose owned files stand as at the healthy revision commits nothing and answers head", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			return h.judgedFailed(h.commit(map[string][]byte{betaPath: beta}))
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: image("v1"), betaPath: beta}, 2},
		{"a failed revision the repository never held fails and commits nothing", func(h *revertHistory) string {
			h.commit(map[string][]byte{alphaDeployment: image("v1")})
			return "no-such-revision"
		}, ownsAlpha, errSaying("no-such-revision is not an ancestor of head"), nil, 1},
		{"a thousand failed deploys with none judged healthy fail the revert, which reads only a bounded stretch of history", func(h *revertHistory) string {
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v0")}))
			for i := 1; i < 1000; i++ {
				failed = h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image(strconv.Itoa(i))}))
			}
			return failed
		}, ownsAlpha, errSaying("judged none of the 50 commits before"), map[string][]byte{alphaDeployment: image("999")}, 1000},
		{"a notification the platform cannot answer fails the revert and commits nothing", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
			h.notes.FailWith(errors.New("platform unreachable"))
			return failed
		}, ownsAlpha, errSaying("platform unreachable"), map[string][]byte{alphaDeployment: image("v2")}, 2},
		{"a commit of the block's files landing while the revert runs leaves the revert unlanded", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
			h.repo.MoveTip(1, map[string][]byte{alphaDeployment: image("v3")})
			return failed
		}, ownsAlpha, gitops.ErrHeadMoved, map[string][]byte{alphaDeployment: image("v3")}, 3},
		{"another block's commit landing while the revert runs is read again and the revert lands on it", func(h *revertHistory) string {
			h.judgedHealthy(h.commit(map[string][]byte{alphaDeployment: image("v1")}))
			failed := h.judgedFailed(h.commit(map[string][]byte{alphaDeployment: image("v2")}))
			h.repo.MoveTip(1, map[string][]byte{betaPath: beta})
			return failed
		}, ownsAlpha, nil, map[string][]byte{alphaDeployment: image("v1"), betaPath: beta}, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &revertHistory{t: t, repo: gitopstest.NewRepository(), notes: gitopstest.NewNotifications()}
			failed := tc.history(h)
			seeded := len(h.repo.Commits())

			got, err := gitops.Revert(ctx, h.repo, h.notes, gitops.BlockRevert{App: revertApp, Failed: failed, Owned: tc.owned(h.repo), Message: "revert"})

			commits := h.repo.Commits()
			head, _ := h.repo.Head(ctx)
			if !errMatches(err, tc.wantErr) || len(commits) != tc.wantCommits {
				t.Fatalf("Revert(%s) = %+v, %v with %d commits; want error %v and %d commits", failed, got, err, len(commits), tc.wantErr, tc.wantCommits)
			}
			wantFilesAt(t, h.repo, head, tc.wantFiles)
			if err != nil {
				return
			}
			if got.Revision != head || got.Healthy != h.healthy {
				t.Errorf("Revert = %+v; want the head %q and the healthy revision %q", got, head, h.healthy)
			}
			if last := commits[len(commits)-1]; len(commits) > seeded && last.Message != "revert" {
				t.Errorf("the commit at head is %+v; want the revert, carrying the message handed in", last)
			}
		})
	}
}

func TestSecretValues_CollectsEveryValueInSecretInputsAppSecretsAndSecrets(t *testing.T) {
	d := contract.Desired{
		Params:       map[string]string{"region": "fsn1"},
		SecretInputs: map[string]string{"dbPassword": "secret-input-1"},
		AppSecrets:   map[string]string{"STRIPE_KEY": "app-secret-1"},
		Secrets: map[string]map[string]string{
			"github":  {"token": "ghs_platformMintedToken"},
			"hetzner": {"apiToken": "hz-token", "sshKey": "ssh-key-material"},
		},
	}

	got := gitops.SecretValues(d)

	sort.Strings(got)
	if want := []string{"app-secret-1", "ghs_platformMintedToken", "hz-token", "secret-input-1", "ssh-key-material"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SecretValues = %q, want %q and never a param value", got, want)
	}
}

const (
	sliceProjectPath = "cluster/app-shop-c1-app-project.json"
	sliceGithubToken = "ghs_a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8"
	sliceClusterCred = "k3s-credential-Zm9vYmFyYmF6cXV4"
	slicePAT         = "github_pat_fake0123456789"
)

func sliceRequest() contract.Desired {
	return contract.Desired{
		Params: map[string]string{"appName": "shop-c1", "repoUrl": "https://github.com/mitstack-eu/shop", "quotaCpu": "1", "quotaMemory": "1Gi"},
		Secrets: map[string]map[string]string{
			"github":  {"token": sliceGithubToken, "owner": "mitstack-eu"},
			"cluster": {"clusterCredential": sliceClusterCred},
		},
	}
}

func TestCommitManifests_TheSliceRequestsSecrets(t *testing.T) {
	project, err := os.ReadFile("testdata/slice-app-project/app-shop-c1-app-project.json")
	if err != nil {
		t.Fatalf("reading the rendered AppProject: %v", err)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	cases := []struct {
		name  string
		files map[string][]byte
		want  error
	}{
		{"the rendered AppProject of a github org repo commits, since the owner is no credential", map[string][]byte{sliceProjectPath: project}, nil},
		{"the github token verbatim is refused", map[string][]byte{"cluster/leak.json": []byte(`{"value":"` + sliceGithubToken + `"}`)}, gitops.ErrSecretInManifest},
		{"the github token as standard base64 is refused", map[string][]byte{"cluster/leak.json": []byte(`{"value":"` + b64(sliceGithubToken) + `"}`)}, gitops.ErrSecretInManifest},
		{"the cluster credential verbatim is refused", map[string][]byte{"cluster/leak.json": []byte(`{"value":"` + sliceClusterCred + `"}`)}, gitops.ErrSecretInManifest},
		{"the cluster credential as standard base64 is refused", map[string][]byte{"cluster/leak.json": []byte(`{"value":"` + b64(sliceClusterCred) + `"}`)}, gitops.ErrSecretInManifest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := gitops.CommitManifests(context.Background(), gitopstest.NewRepository(), tc.files, "app-shop-c1", gitops.SecretValues(sliceRequest()))

			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Errorf("CommitManifests = %v, want %v", err, tc.want)
			}
			for _, v := range gitops.SecretValues(sliceRequest()) {
				if _, _, single := gitops.CommitManifests(context.Background(), gitopstest.NewRepository(), tc.files, "probe", []string{v}); tc.want == nil && err != nil && single != nil {
					t.Errorf("the secret value %q alone refuses the AppProject: %v", v, single)
				}
			}
		})
	}
}

func TestSecretValues_CollectsTheCredentialsAndNeverTheGithubOwner(t *testing.T) {
	d := sliceRequest()
	d.Secrets["github"]["pat"] = slicePAT

	got := gitops.SecretValues(d)

	for _, want := range []string{sliceGithubToken, sliceClusterCred, slicePAT} {
		if !slices.Contains(got, want) {
			t.Errorf("SecretValues = %q, want it to contain the credential %q", got, want)
		}
	}
	if slices.Contains(got, "mitstack-eu") {
		t.Errorf("SecretValues = %q, want the github owner omitted", got)
	}
}

func TestCommitManifests_AnAppSecretShorterThanTheScrubsFloorCommitsAndOneAtItOrLongerIsRefused(t *testing.T) {
	const deploymentPath = "apps/shop/deployment.yaml"
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	cases := []struct {
		name, secret, manifest string
		want                   error
	}{
		{"an app secret WORKERS=1 lets a manifest holding apiVersion: apps/v1 commit", "1", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: shop\n", nil},
		{"an app secret of four characters in a manifest is refused naming the file", "zq7W", "env:\n- name: PIN\n  value: zq7W\n", gitops.ErrSecretInManifest},
		{"an app secret of 12 characters in a manifest is refused naming the file", "Xq7vLm2pRt9w", "env:\n- name: SESSION_KEY\n  value: Xq7vLm2pRt9w\n", gitops.ErrSecretInManifest},
		{"the same 12 characters as their standard base64 are refused naming the file", "Xq7vLm2pRt9w", "kind: Secret\ndata:\n  SESSION_KEY: " + b64("Xq7vLm2pRt9w") + "\n", gitops.ErrSecretInManifest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitopstest.NewRepository()
			d := contract.Desired{AppSecrets: map[string]string{"APP_SECRET": tc.secret}}

			_, changed, err := gitops.CommitManifests(context.Background(), repo, map[string][]byte{deploymentPath: []byte(tc.manifest)}, "app-shop", gitops.SecretValues(d))

			if !errors.Is(err, tc.want) || (tc.want == nil && (err != nil || !changed)) {
				t.Fatalf("CommitManifests with the app secret %q = changed %v, error %v; want error %v", tc.secret, changed, err, tc.want)
			}
			if err != nil {
				refusedNaming(deploymentPath)(t, repo, "", "", err)
			}
		})
	}
}

type failingChanged struct{ *gitopstest.Repository }

func (failingChanged) Changed(context.Context, string) (string, []string, error) {
	return "", nil, errors.New("history unreadable")
}

// droppedHistory answers no commit for a path at merge, as when a merge keeps a parent that never held it.
type droppedHistory struct {
	*gitops.GitHubRepository
	merge string
}

func (d droppedHistory) LastChange(ctx context.Context, revision, path string) (string, error) {
	if revision == d.merge {
		return "", nil
	}
	return d.GitHubRepository.LastChange(ctx, revision, path)
}

// lastChange is what the test sends the open read of paths[of]: an answer, or end for the read to run instead.
type lastChange struct {
	of   int
	last string
	err  error
	end  func()
}

// gatedHistory answers a last change only once the test sends it, over commits c1 to c9 in order, which hold no commit x of another branch.
type gatedHistory struct {
	gitops.Repository
	mu                  sync.Mutex
	gates               map[string]chan lastChange
	asked, most, beside int
}

func (h *gatedHistory) Head(context.Context) (string, error) { return "c9", nil }

func (h *gatedHistory) Changed(context.Context, string) (string, []string, error) {
	return "c8", nil, nil
}

func (h *gatedHistory) Holds(_ context.Context, revision, commit string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.beside = max(h.beside, len(h.gates))
	return revision >= commit && commit[0] == 'c', nil
}

func (h *gatedHistory) LastChange(ctx context.Context, _, path string) (string, error) {
	gate := make(chan lastChange)
	h.mu.Lock()
	h.gates[path] = gate
	h.asked, h.most = h.asked+1, max(h.most, len(h.gates))
	h.mu.Unlock()
	a := lastChange{}
	select {
	case a = <-gate:
	case <-ctx.Done():
		a.err = ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.gates, path)
	if a.end != nil {
		a.end()
	}
	return a.last, a.err
}

func TestTheLastChangesOfABlocksFilesAreReadFourAtATimeAndJudgedInOrder(t *testing.T) {
	paths := strings.Fields("f0 f1 f2 f3 f4 f5 f6")
	own := func(ctx context.Context, h *gatedHistory) (string, error) {
		return gitops.LastChanged(ctx, h, "c9", paths)
	}
	owned := func(context.Context, string) ([]string, error) { return paths, nil }
	moved := func(ctx context.Context, h *gatedHistory) (string, error) {
		_, err := gitops.Revert(ctx, h, nil, gitops.BlockRevert{App: "app-alpha", Failed: "c5", Owned: owned})
		return "", err
	}
	for _, tc := range []struct {
		name    string
		ask     func(context.Context, *gatedHistory) (string, error)
		answers []lastChange
		asked   int
		want    string
	}{
		{"the newest of the last changes is the block's own commit", own, []lastChange{{of: 3, last: "c2"}, {of: 0, last: "c1"}, {of: 1, last: "c7"}, {of: 2}, {of: 6, last: "c3"}, {of: 5}, {of: 4}}, 7, "c7 <nil>"},
		{"of two failed reads the earlier file's fails the call", own, []lastChange{{of: 2, err: errors.New("later")}, {of: 1, err: errors.New("earlier")}, {of: 0}, {of: 3}}, 4, " gitops: reading the last change of f1 at c9: earlier"},
		{"two commits of branches a merge joined leave the revision itself, whatever a later file's read says", own, []lastChange{{of: 2, err: errors.New("unjudged")}, {of: 1, last: "x2"}, {of: 0, last: "x1"}, {of: 3}}, 4, "c9 <nil>"},
		{"the first file moved is named, though a later one answered first", moved, []lastChange{{of: 2, last: "c8"}, {of: 2}, {of: 1, last: "c7"}, {of: 1}, {of: 0, last: "c5"}, {of: 3, last: "c5"}}, 6, " " + gitops.ErrHeadMoved.Error() + ": c7 changed f1 after c5"},
		{"a cancelled search for the block's own commit asks for no further file", own, nil, 4, " gitops: reading the last change of f0 at c9: context canceled"},
		{"a cancelled search for a moved file asks for no further file", moved, nil, 4, " gitops: reading the last change of f0 at c9: context canceled"},
		{"a read that panics does so where the caller can recover it", own, []lastChange{{of: 1, end: func() { panic("the read's own value") }}, {of: 0}, {of: 2}, {of: 3}}, 4, "no answer the read's own value"},
		{"a read that ends its goroutine ends the caller's too", own, []lastChange{{of: 1, end: runtime.Goexit}, {of: 0}, {of: 2}, {of: 3}}, 4, "no answer"},
		{"a panic reaches the caller though an earlier file's read failed", own, []lastChange{{of: 1, end: func() { panic("the read's own value") }}, {of: 0, err: errors.New("earlier")}, {of: 2}, {of: 3}}, 4, "no answer the read's own value"},
		{"an ended goroutine ends the caller's though an earlier file moved", moved, []lastChange{{of: 1, end: runtime.Goexit}, {of: 0, last: "c7"}, {of: 0}, {of: 2}, {of: 2}, {of: 3}, {of: 3}}, 7, "no answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &gatedHistory{gates: map[string]chan lastChange{}}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan string, 1)
				go func() {
					said := "no answer"
					defer func() { done <- strings.TrimSuffix(fmt.Sprint(said, " ", recover()), " <nil>") }()
					got, err := tc.ask(ctx, h)
					said = fmt.Sprint(got, " ", err)
				}()
				for _, a := range tc.answers {
					synctest.Wait()
					gate, waits := h.gates[paths[a.of]]
					if !waits {
						t.Fatalf("no read of %s waits for its answer, only %d other", paths[a.of], len(h.gates))
					}
					gate <- a
				}
				synctest.Wait()
				cancel()
				if got := <-done; got != tc.want || h.asked != tc.asked || h.most != 4 || h.beside != 0 {
					t.Errorf("answer %q after %d reads, at most %d at once and %d beside Holds; want %q after %d, at most 4 and 0", got, h.asked, h.most, h.beside, tc.want, tc.asked)
				}
			})
		})
	}
}

// gatedFiles notes each read and holds it until the gate opens, holds no file f1 and fails to read f4.
type gatedFiles struct {
	gitops.Repository
	asked chan string
	gate  chan struct{}
}

func (r gatedFiles) ReadFile(_ context.Context, revision, path string) ([]byte, bool, error) {
	r.asked <- path
	<-r.gate
	if path == "f4" {
		return nil, false, errors.New("GitHub answered 502")
	}
	return []byte(path + " at " + revision), path != "f1", nil
}

func TestReadFiles_ReadsFourAtOnceAndYieldsEachFileInOrderWithItsOwnErrorAskingAnEmptyRepositoryNothing(t *testing.T) {
	for revision, want := range map[string]string{"c1": "f0 at c1 true <nil>, f1 at c1 false <nil>, f2 at c1 true <nil>, f3 at c1 true <nil>, f4  false GitHub answered 502, ", "": "f0  false <nil>, f1  false <nil>, f2  false <nil>, f3  false <nil>, f4  false <nil>, "} {
		synctest.Test(t, func(t *testing.T) {
			repo, got := gatedFiles{asked: make(chan string, 5), gate: make(chan struct{})}, ""
			go func() {
				for file, err := range gitops.ReadFiles(t.Context(), repo, revision, strings.Fields("f0 f1 f2 f3 f4")) {
					got += fmt.Sprintf("%s %s %t %v, ", file.Path, strings.TrimPrefix(string(file.Content), file.Path+" "), file.Held, err)
				}
			}()
			synctest.Wait()
			together := len(repo.asked)
			close(repo.gate)
			synctest.Wait()
			if got != want || together != 4*min(1, len(revision)) {
				t.Errorf("ReadFiles at revision %q opened %d reads at once and yielded %q; want 4, or none at the empty revision, and %q", revision, together, got, want)
			}
		})
	}
}

func TestLastChanged(t *testing.T) {
	ctx := context.Background()
	foreign := map[string][]byte{betaPath: []byte("beta\n")}
	paths := []string{nsPath, saPath}
	t.Run("a sibling's commit at head leads back to the block's own commit", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		own := mustCommit(t, repo, alphaFiles())
		head := landOn(t, repo, own, foreign)
		if got, err := gitops.LastChanged(ctx, repo, head, paths); err != nil || got != own {
			t.Errorf("LastChanged(%s) = %q, %v; want the block's own commit %q", head, got, err, own)
		}
	})
	t.Run("the block's own commit at head is head", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		landOn(t, repo, "", foreign)
		own := mustCommit(t, repo, alphaFiles())
		if got, err := gitops.LastChanged(ctx, repo, own, paths); err != nil || got != own {
			t.Errorf("LastChanged(%s) = %q, %v; want head", own, got, err)
		}
	})
	t.Run("an unreadable history fails rather than naming a commit", func(t *testing.T) {
		repo := gitopstest.NewRepository()
		own := mustCommit(t, repo, alphaFiles())
		if got, err := gitops.LastChanged(ctx, failingChanged{repo}, own, paths); err == nil {
			t.Errorf("LastChanged on an unreadable history = %q, nil; want an error", got)
		}
	})
	t.Run("a block's files changed in different commits lead back over a long GitHub history to the newest of them", func(t *testing.T) {
		github, f := newGitHubRepo(t)
		landOn(t, github, f.landSiblings(1), map[string][]byte{nsPath: []byte("ns"), saPath: []byte("sa")})
		own := landOn(t, github, f.landSiblings(100), map[string][]byte{saPath: []byte("sa2")})
		head := f.landSiblings(200)
		for _, order := range [][]string{{nsPath, saPath}, {saPath, nsPath}} {
			if got, err := gitops.LastChanged(ctx, github, head, order); err != nil || got != own {
				t.Errorf("LastChanged(%s, %q) = %q, %v; want the block's newest commit %q", head, order, got, err, own)
			}
		}
	})
}
