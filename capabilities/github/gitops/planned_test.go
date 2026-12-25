package gitops_test

// CommitPlanned commits files only while the paths they were planned from stand as the plan read them, and MovedPath names the first path two revisions hold differently.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
)

func TestCommitPlanned(t *testing.T) {
	type files = map[string][]byte
	ctx := context.Background()
	v1, v2, v3 := files{alphaDeployment: image("v1"), alphaConfig: []byte("debug: false\n")}, files{alphaDeployment: image("v2")}, files{alphaDeployment: image("v3")}
	beta, debug, worker := files{betaPath: []byte("beta: b1\n")}, files{alphaConfig: []byte("debug: true\n")}, files{alphaWorker: []byte("worker: v1\n")}
	for _, tc := range []struct {
		name string
		// since are the commits that landed after the plan was made, and meanwhile one that lands at the moment of ours.
		since       []files
		meanwhile   files
		fromEmpty   bool
		files       files
		wantChanged bool
		wantErr     error
		wantFiles   []files
	}{
		{"files planned from the tip land on it", nil, nil, false, v2, true, nil, []files{v2}},
		{"files planned from an empty repository are its first commit", nil, nil, true, v2, true, nil, []files{v2}},
		{"another block's commit since the plan stays, and the files land on it", []files{beta}, nil, false, v2, true, nil, []files{v2, beta}},
		{"a file changed since the plan is not written over", []files{v3}, nil, false, v2, false, gitops.ErrPlanOutdated, []files{v3}},
		{"a file changed at the moment of our commit is not written over", nil, v3, false, v2, false, gitops.ErrPlanOutdated, []files{v3}},
		{"a file removed since the plan is not written again", []files{{alphaDeployment: nil}}, nil, false, v2, false, gitops.ErrPlanOutdated, []files{{alphaDeployment: nil}}},
		{"a file changed since the plan is not removed", []files{v3}, nil, false, files{alphaDeployment: nil}, false, gitops.ErrPlanOutdated, []files{v3}},
		{"a file the plan read and does not write outdates it once changed", []files{debug}, nil, false, v2, false, gitops.ErrPlanOutdated, []files{debug, {alphaDeployment: image("v1")}}},
		{"a file the plan read as absent outdates it once added", []files{worker}, nil, false, v2, false, gitops.ErrPlanOutdated, []files{v1, worker}},
		{"the first commit of the files outdates a plan made from the empty repository", []files{v1}, nil, true, v2, false, gitops.ErrPlanOutdated, []files{v1}},
		{"files another call left as planned need no commit", []files{v2}, nil, false, v2, false, nil, []files{v2}},
		{"a file changed and put back since leaves the plan as good as it was", []files{v3, {alphaDeployment: image("v1")}}, nil, false, v2, true, nil, []files{v2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &revertHistory{t: t, repo: gitopstest.NewRepository()}
			planned := ""
			if !tc.fromEmpty {
				planned = h.commit(v1)
			}
			for _, landed := range tc.since {
				h.commit(landed)
			}
			if tc.meanwhile != nil {
				h.repo.MoveTip(1, tc.meanwhile)
			}

			rev, changed, err := gitops.CommitPlanned(ctx, h.repo, gitops.PlannedCommit{
				From: planned, Read: []string{alphaConfig, alphaWorker}, Files: tc.files, Message: "deploy",
			})

			if changed != tc.wantChanged || !errMatches(err, tc.wantErr) {
				t.Fatalf("CommitPlanned = %q, %v, %v; want changed %v and error %v", rev, changed, err, tc.wantChanged, tc.wantErr)
			}
			commits := h.repo.Commits()
			tip := commits[len(commits)-1]
			if err == nil && rev != tip.Revision || changed && tip.Message != "deploy" {
				t.Errorf("CommitPlanned = %q, want the head %q, committed as %q under the message handed in", rev, tip.Revision, tip.Message)
			}
			for _, want := range tc.wantFiles {
				wantFilesAt(t, h.repo, tip.Revision, want)
			}
		})
	}
}

func TestCommitPlanned_AnOutdatedPlanNamesTheFileAndBothRevisions(t *testing.T) {
	h := &revertHistory{t: t, repo: gitopstest.NewRepository()}
	moved := h.commit(map[string][]byte{alphaDeployment: image("v3")})

	_, _, err := gitops.CommitPlanned(context.Background(), h.repo, gitops.PlannedCommit{Files: map[string][]byte{alphaDeployment: image("v2")}})

	if want := gitops.ErrPlanOutdated.Error() + ": " + alphaDeployment + " differs between the empty repository and " + moved; err == nil || err.Error() != want {
		t.Errorf("CommitPlanned error = %v, want %s", err, want)
	}
}

func TestCommitPlanned_ASecretOrARevisionItCannotReadCommitsNothing(t *testing.T) {
	for _, secrets := range [][]string{{dbPassword}, nil} {
		repo := gitopstest.NewRepository()
		plan := gitops.PlannedCommit{From: "no such revision", Files: map[string][]byte{alphaConfig: []byte("password: " + dbPassword + "\n")}, Secrets: secrets}

		_, changed, err := gitops.CommitPlanned(context.Background(), repo, plan)

		if changed || err == nil || errors.Is(err, gitops.ErrPlanOutdated) || errors.Is(err, gitops.ErrSecretInManifest) != (secrets != nil) || strings.Contains(err.Error(), dbPassword) || len(repo.Commits()) != 0 {
			t.Errorf("with secrets named %v, CommitPlanned = %v, %v with %d commits; want an error without the value, and none", secrets != nil, changed, err, len(repo.Commits()))
		}
	}
}

func TestMovedPath(t *testing.T) {
	const unreadable = "no such revision"
	h := &revertHistory{t: t, repo: gitopstest.NewRepository()}
	first := h.commit(map[string][]byte{alphaDeployment: image("v1"), alphaConfig: []byte("debug: false\n")})
	second := h.commit(map[string][]byte{alphaConfig: nil, alphaService: {}, betaPath: []byte("beta: b1\n")})
	for _, tc := range []struct {
		name, from, to string
		paths          []string
		want           string
		wantErr        error
	}{
		{"paths held alike", first, second, []string{alphaDeployment, alphaWorker}, "", nil},
		{"the first of two that differ is named", first, second, []string{alphaDeployment, alphaService, alphaConfig}, alphaService, nil},
		{"a file gone since", first, second, []string{alphaConfig}, alphaConfig, nil},
		{"the earlier revision cannot be read", unreadable, second, []string{alphaConfig}, "", errSaying(unreadable)},
		{"the later revision cannot be read", first, unreadable, []string{alphaConfig}, "", errSaying(unreadable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := gitops.MovedPath(context.Background(), h.repo, tc.from, tc.to, tc.paths)

			if got != tc.want || !errMatches(err, tc.wantErr) {
				t.Errorf("MovedPath(%q, %q, %v) = %q, %v; want %q, %v", tc.from, tc.to, tc.paths, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
