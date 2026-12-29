package gitops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

type GitHubRepository struct {
	Client *ghapi.Client
	Repo   string
}

// No error NewGitHubRepository returns carries the token.
func NewGitHubRepository(d contract.Desired, repoFullName string) (*GitHubRepository, error) {
	repo, err := ghapi.SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	instance, ok := d.Instances["github"]
	if !ok || instance.Endpoint == "" {
		return nil, errors.New("gitops: the request carries no github instance endpoint")
	}
	base, err := ghapi.BaseFromEnv(instance.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("gitops: resolving the github endpoint: %w", err)
	}
	token := d.Secrets["github"]["token"]
	if token == "" {
		return nil, errors.New("gitops: the request carries no github token")
	}
	return &GitHubRepository{Client: ghapi.NewClient(base.String(), token, nil), Repo: repo}, nil
}

type branchTip struct{ base, repo string }

// Head returns the commit main points at, or "" before main exists, read once per reqcache.Snapshot only in a request that can write nothing, since a commit retried on a stale base or read back must see the moved tip.
func (r *GitHubRepository) Head(ctx context.Context) (string, error) {
	read := func() (string, error) { return r.Client.HeadCommit(ctx, r.Repo) }
	if contract.RefuseWrite(ctx, http.MethodPost) == nil {
		return read()
	}
	return reqcache.Viewed(ctx, branchTip{base: r.Client.Base, repo: r.Repo}, read)
}

// commitData keys what a commit holds, or that GitHub knows it, which never changes.
type commitData struct {
	base, repo, revision, path string
	changed, known             bool
}

// fileRead is what ReadFile answers for one path.
type fileRead struct {
	content []byte
	ok      bool
}

// Revision "" holds nothing, and any other must be a full lowercase hex SHA, which ghapi enforces before any request, so a request reads each file of a revision once, and none that a listing it already made says is absent or holds the same as one read since.
func (r *GitHubRepository) ReadFile(ctx context.Context, revision, path string) ([]byte, bool, error) {
	if revision == "" {
		return nil, false, nil
	}
	read := func() (fileRead, error) {
		return reqcache.Immutable(ctx, commitData{base: r.Client.Base, repo: r.Repo, revision: revision, path: path}, func() (fileRead, error) {
			content, ok, err := r.readFile(ctx, revision, path)
			return fileRead{content, ok}, err
		})
	}
	listed, _ := r.list(ctx, revision, 1)
	sha, known := listed.blob(path)
	if known && sha == "" {
		return nil, false, nil
	}
	if known {
		inRevision := read
		read = func() (fileRead, error) {
			return reqcache.Immutable(ctx, blobContent{r.Client.Base, r.Repo, sha}, func() (fileRead, error) {
				got, err := inRevision()
				if err == nil && !got.ok {
					err = fmt.Errorf("gitops: GitHub lists %s at %s but answers that no such file exists", path, revision)
				}
				return got, err
			})
		}
	}
	got, err := read()
	return slices.Clone(got.content), got.ok, err
}

func (r *GitHubRepository) readFile(ctx context.Context, revision, path string) ([]byte, bool, error) {
	content, ok, err := r.Client.ReadFileAt(ctx, r.Repo, revision, path)
	if err != nil || ok {
		return content, ok, err
	}
	_, err = reqcache.Immutable(ctx, commitData{base: r.Client.Base, repo: r.Repo, revision: revision, known: true}, func() (string, error) {
		return r.Client.CommitTree(ctx, r.Repo, revision)
	})
	if err != nil {
		return nil, false, fmt.Errorf("gitops: confirming revision %s: %w", revision, err)
	}
	return nil, false, nil
}

// A parent no longer the tip yields an error wrapping ErrStaleBase, and a call whose context is marked read-only lands nothing and yields one wrapping contract.ErrReadOnly.
func (r *GitHubRepository) Commit(ctx context.Context, parent string, changes map[string][]byte, message string) (string, error) {
	entries := make(map[string]*string, len(changes))
	for path, content := range changes {
		if content == nil {
			entries[path] = nil
			continue
		}
		if !utf8.Valid(content) {
			return "", fmt.Errorf("gitops: %s is not UTF-8 text", path)
		}
		s := string(content)
		entries[path] = &s
	}
	rev, err := r.Client.CommitChanges(ctx, r.Repo, parent, message, entries)
	if errors.Is(err, ghapi.ErrNotFastForward) {
		return "", fmt.Errorf("%w: %w", ErrStaleBase, err)
	}
	return rev, err
}

// Revision must be a full lowercase hex SHA, and Changed reads each revision once in a request.
func (r *GitHubRepository) Changed(ctx context.Context, revision string) (string, []string, error) {
	got, err := r.commit(ctx, revision)
	if err != nil {
		return "", nil, err
	}
	return got.Parent, got.Paths(), nil
}

func (r *GitHubRepository) commit(ctx context.Context, revision string) (ghapi.Commit, error) {
	return reqcache.Immutable(ctx, commitData{base: r.Client.Base, repo: r.Repo, revision: revision, changed: true}, func() (ghapi.Commit, error) {
		return ghapi.ReadCommit(ctx, r.Client, r.Repo, revision)
	})
}

// historyRead keys what a revision's history answers of a path or a commit, which never changes.
type historyRead struct{ base, repo, revision, path, commit string }

// Revision must be a full lowercase hex SHA, and a request asks for each path at a revision once.
func (r *GitHubRepository) LastChange(ctx context.Context, revision, path string) (string, error) {
	return reqcache.Immutable(ctx, historyRead{base: r.Client.Base, repo: r.Repo, revision: revision, path: path}, func() (string, error) {
		return r.Client.LastCommitChanging(ctx, r.Repo, revision, path)
	})
}

// A revision that is no commit SHA, as a chart's version, holds no commit, and one GitHub does not know is asked for again, since it may be a commit still on its way.
func (r *GitHubRepository) Holds(ctx context.Context, revision, commit string) (bool, error) {
	if ghapi.CheckRevision(revision) != nil {
		return false, nil
	}
	held, err := reqcache.Immutable(ctx, historyRead{base: r.Client.Base, repo: r.Repo, revision: revision, commit: commit}, func() (bool, error) {
		return r.Client.HoldsCommit(ctx, r.Repo, revision, commit)
	})
	if errors.Is(err, ghapi.ErrRevisionNotFound) {
		return false, nil
	}
	return held, err
}
