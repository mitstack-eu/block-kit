package gitops

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
)

// ErrPlanOutdated is wrapped by CommitPlanned when head holds a file the plan rests on otherwise than the plan read it, so the caller plans again from the new head or leaves the files to that commit.
var ErrPlanOutdated = errors.New("gitops: the files changed after they were planned")

// PlannedCommit is Files as planned from what the revision From holds, "" being the empty repository, with Read the paths whose content there the plan rests on besides those of Files, and refusing any of Secrets.
type PlannedCommit struct {
	From    string
	Read    []string
	Files   map[string][]byte
	Message string
	Secrets []string
}

// CommitPlanned commits as CommitManifests does, but writes nothing and wraps ErrPlanOutdated when head holds a path of the plan otherwise than From does, unless head already holds Files.
func CommitPlanned(ctx context.Context, repo Repository, c PlannedCommit) (string, bool, error) {
	if err := refuseSecrets(c.Files, c.Secrets); err != nil {
		return "", false, err
	}
	paths := slices.Concat(sortedPaths(c.Files), c.Read)
	return commitFiles(ctx, repo, c.Files, c.Message, func(ctx context.Context, head string) error {
		moved, err := MovedPath(ctx, repo, c.From, head, paths)
		if err == nil && moved != "" {
			err = fmt.Errorf("%w: %s differs between %s and %s", ErrPlanOutdated, moved, orEmptyRepository(c.From), orEmptyRepository(head))
		}
		return err
	})
}

func orEmptyRepository(revision string) string {
	return cmp.Or(revision, "the empty repository")
}

// MovedPath returns the first of paths that the revisions from and to hold differently, or "" when they hold all alike.
func MovedPath(ctx context.Context, repo Repository, from, to string, paths []string) (string, error) {
	if from == to {
		return "", nil
	}
	ctx, then := listAhead(ctx, repo, from, len(paths))
	ctx, now := listAhead(ctx, repo, to, len(paths))
	for _, path := range paths {
		was, wasKnown := then.blob(path)
		is, isKnown := now.blob(path)
		if wasKnown && isKnown {
			if was != is {
				return path, nil
			}
			continue
		}
		before, had, err := readAt(ctx, repo, from, path)
		if err != nil {
			return "", err
		}
		after, has, err := readAt(ctx, repo, to, path)
		if err != nil {
			return "", err
		}
		if had != has || !bytes.Equal(before, after) {
			return path, nil
		}
	}
	return "", nil
}
