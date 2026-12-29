package gitops

import (
	"context"
	"fmt"
	"iter"
	"runtime"
	"slices"
	"sync"
)

// filesAtOnce bounds how many of a block's files the kit reads, or asks a History about, at once, since GitHub refuses a token that sends too many requests together.
const filesAtOnce = 4

// History is what a Repository may also answer, so finding the block's own commit and what changed since costs reads bounded by the number of the block's files, whatever the distance.
type History interface {
	// LastChange returns the newest commit at or before revision that changed path, "" when none did, and must be safe for several LastChange calls at once, all of which end before the same call to the kit asks Holds.
	LastChange(ctx context.Context, revision, path string) (string, error)

	// Holds reads whether revision is commit or a later one, false when the repository does not know revision.
	Holds(ctx context.Context, revision, commit string) (bool, error)
}

// lineage is the block's own commit and how another revision stands to it.
type lineage struct {
	own      string
	standing func(ctx context.Context, revision string) (standing, error)
}

// standing is whether a revision is a commit or a later one, and a commit since then that changed one of the block's files, path, "" when none did.
type standing struct {
	after       bool
	moved, path string
}

// unheld says why a revision does not hold the block's files as own does, "" when it does.
func (s standing) unheld(own string) string {
	switch {
	case !s.after:
		return fmt.Sprintf("which does not hold the block's commit %s", own)
	case s.moved != "":
		return fmt.Sprintf("but commit %s after the block's own %s changed %s", s.moved, own, s.path)
	}
	return ""
}

// lineageOf finds the block's own commit at or before revision through d's repository's History, or by a bounded walk back from head when it has none.
func lineageOf(ctx context.Context, d Deployment, revision string) (lineage, error) {
	repo, paths := d.Repository, d.Paths
	if history, ok := repo.(History); ok {
		own, err := lookUpOwn(ctx, repo, history, revision, paths)
		return lineage{own: own, standing: func(ctx context.Context, revision string) (standing, error) {
			return lookUpStanding(ctx, history, own, revision, func(ctx context.Context) []string {
				if !d.Desired.ReadOnly {
					return paths
				}
				return notListedAlike(ctx, repo, own, revision, paths)
			})
		}}, err
	}
	head, err := repo.Head(ctx)
	if err != nil {
		return lineage{}, fmt.Errorf("gitops: reading head: %w", err)
	}
	w, err := walkLineage(ctx, repo, head, revision, paths)
	if err != nil {
		return lineage{}, err
	}
	own := w.ownRevision(revision)
	return lineage{own: own, standing: func(_ context.Context, revision string) (standing, error) {
		if revision == own {
			return standing{after: true}, nil
		}
		return w.standing(revision), nil
	}}, nil
}

// lookUpOwn returns the newest commit at or before revision that changed one of paths, or revision itself when none did or it met two last changes of which neither holds the other.
func lookUpOwn(ctx context.Context, repo Repository, history History, revision string, paths []string) (string, error) {
	if revision == "" {
		return "", nil
	}
	_, changed, err := repo.Changed(ctx, revision)
	if err != nil {
		return "", fmt.Errorf("gitops: reading what %s changed: %w", revision, err)
	}
	if slices.ContainsFunc(changed, func(path string) bool { return slices.Contains(paths, path) }) {
		return revision, nil
	}
	own := ""
	lasts := sideBySide(paths, func(path string) (string, error) {
		return lastChange(ctx, history, revision, path)
	})
	for last, err := range lasts {
		if err != nil {
			return "", err
		}
		if last == "" || last == own {
			continue
		}
		if own, err = newer(ctx, history, own, last); err != nil {
			return "", err
		}
		if own == "" {
			return revision, nil
		}
	}
	if own == "" {
		return revision, nil
	}
	return own, nil
}

// newer returns which of two commits holds the other, "" when neither does, and b when a is "".
func newer(ctx context.Context, history History, a, b string) (string, error) {
	if a == "" {
		return b, nil
	}
	if held, err := holds(ctx, history, b, a); err != nil || held {
		return b, err
	}
	if held, err := holds(ctx, history, a, b); err != nil || held {
		return a, err
	}
	return "", nil
}

// lookUpStanding asks which commits since commit changed the paths that inDoubt leaves, all of them for a verdict on a verb, since comparing the files alone would miss a change a later commit took back.
func lookUpStanding(ctx context.Context, history History, commit, revision string, inDoubt func(ctx context.Context) []string) (standing, error) {
	if revision == commit {
		return standing{after: true}, nil
	}
	after, err := holds(ctx, history, revision, commit)
	if err != nil || !after {
		return standing{}, err
	}
	moves := sideBySide(inDoubt(ctx), func(path string) (standing, error) {
		return movedSince(ctx, history, commit, revision, path)
	})
	for s, err := range moves {
		if err != nil {
			return standing{}, err
		}
		if s.moved != "" {
			return s, nil
		}
	}
	return standing{after: true}, nil
}

// movedSince is how revision, a commit after commit, stands to it by path alone.
func movedSince(ctx context.Context, history History, commit, revision, path string) (standing, error) {
	last, err := lastChange(ctx, history, revision, path)
	if err != nil || last == commit {
		return standing{after: true}, err
	}
	before, err := lastChange(ctx, history, commit, path)
	if err != nil || last == before {
		return standing{after: true}, err
	}
	// A merge can drop a path by keeping a parent that never held it, and no commit is then listed for it, so revision itself is named.
	if last == "" {
		last = revision
	}
	return standing{after: true, moved: last, path: path}, nil
}

// neverHeld reads whether no commit in the repository's whole history changed one of paths, false when repo has no History and its commits run past the walk's bound.
func neverHeld(ctx context.Context, repo Repository, paths []string) (bool, error) {
	head, err := repo.Head(ctx)
	if err != nil {
		return false, fmt.Errorf("gitops: reading head: %w", err)
	}
	history, ok := repo.(History)
	if !ok {
		w, err := walkLineage(ctx, repo, head, head, paths)
		return err == nil && w.untouched, err
	}
	if head == "" {
		return true, nil
	}
	for _, path := range paths {
		last, err := lastChange(ctx, history, head, path)
		if err != nil || last != "" {
			return false, err
		}
	}
	return true, nil
}

// LastChanged returns the block's own commit, the newest at or before revision that changed one of paths, falling back to revision itself when repo's History names no single one, or to the oldest commit read when a repo with no History shows none within the walk's bound.
func LastChanged(ctx context.Context, repo Repository, revision string, paths []string) (string, error) {
	if history, ok := repo.(History); ok {
		return lookUpOwn(ctx, repo, history, revision, paths)
	}
	w, err := walkLineage(ctx, repo, revision, revision, paths)
	if err != nil {
		return "", err
	}
	return w.ownRevision(revision), nil
}

// sideBySide reads filesAtOnce paths at a time and yields their answers in the order of paths once all of them ended, so no read is open while its caller judges.
func sideBySide[T any](paths []string, read func(path string) (T, error)) iter.Seq2[T, error] {
	type answer struct {
		got      T
		err      error
		returned bool
		panicked any
	}
	return func(yield func(T, error) bool) {
		for together := range slices.Chunk(paths, filesAtOnce) {
			answers := make([]answer, len(together))
			var reads sync.WaitGroup
			for i, path := range together {
				a := &answers[i]
				reads.Go(func() {
					defer func() { a.panicked = recover() }()
					a.got, a.err = read(path)
					a.returned = true
				})
			}
			reads.Wait()
			for _, a := range answers {
				// Only the caller's goroutine has the recover that answers a block's panic without its secrets.
				if a.panicked != nil {
					panic(a.panicked)
				}
				if !a.returned {
					runtime.Goexit()
				}
			}
			for _, a := range answers {
				if !yield(a.got, a.err) {
					return
				}
			}
		}
	}
}

func lastChange(ctx context.Context, history History, revision, path string) (string, error) {
	last, err := history.LastChange(ctx, revision, path)
	if err != nil {
		return "", fmt.Errorf("gitops: reading the last change of %s at %s: %w", path, revision, err)
	}
	return last, nil
}

func holds(ctx context.Context, history History, revision, commit string) (bool, error) {
	held, err := history.Holds(ctx, revision, commit)
	if err != nil {
		return false, fmt.Errorf("gitops: reading whether %s holds commit %s: %w", revision, commit, err)
	}
	return held, nil
}
