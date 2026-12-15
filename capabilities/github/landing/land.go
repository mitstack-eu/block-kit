package landing

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// Landing is one commit of files onto a repository's main.
type Landing struct {
	Repository string
	Message    string
	Files      map[string]string
	// Prior is the record an earlier landing of the same resource returned, so a path it created stays recorded created, and one Files drops stays recorded while main holds it unchanged.
	Prior Record
}

// Land commits l.Files onto main in one commit and records each one, a path main already held recorded not created unless l.Prior created it; an empty l.Files commits nothing onto a main that has a head, and fails on a repository with no commit.
func Land(ctx context.Context, c *ghapi.Client, l Landing) (Record, error) {
	head, rec, err := record(ctx, c, l)
	if err != nil {
		return Record{}, err
	}
	changes := make(map[string]*string, len(l.Files))
	for path, content := range l.Files {
		changes[path] = &content
	}
	if _, err := c.CommitChanges(ctx, l.Repository, head, l.Message, changes); err != nil {
		return Record{}, fmt.Errorf("landing: commit %d files onto main of %s: %w", len(changes), l.Repository, err)
	}
	return rec, nil
}

// Offer records l.Files as Land would and commits nothing, for a contribution whose files another block commits.
func Offer(ctx context.Context, c *ghapi.Client, l Landing) (Record, error) {
	_, rec, err := record(ctx, c, l)
	return rec, err
}

func record(ctx context.Context, c *ghapi.Client, l Landing) (string, Record, error) {
	head, err := c.HeadCommit(ctx, l.Repository)
	if err != nil {
		return "", Record{}, fmt.Errorf("landing: read main of %s: %w", l.Repository, err)
	}
	rec := Record{Repository: l.Repository}
	for _, path := range slices.Sorted(maps.Keys(l.Files)) {
		_, held, err := contentAt(ctx, c, l.Repository, head, path)
		if err != nil {
			return "", Record{}, err
		}
		rec.Files = append(rec.Files, File{Path: path, Blob: BlobHash([]byte(l.Files[path])), Created: !held || l.Prior.created(l.Repository, path)})
	}
	for _, f := range l.dropped() {
		content, held, err := contentAt(ctx, c, l.Repository, head, f.Path)
		if err != nil {
			return "", Record{}, err
		}
		if held && BlobHash(content) == f.Blob {
			rec.Files = append(rec.Files, f)
		}
	}
	slices.SortFunc(rec.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return head, rec, nil
}

// dropped is every file l.Prior created in l.Repository that l.Files lacks.
func (l Landing) dropped() []File {
	if l.Prior.Repository != l.Repository {
		return nil
	}
	var files []File
	for _, f := range l.Prior.Files {
		if _, landed := l.Files[f.Path]; !landed && f.Created {
			files = append(files, f)
		}
	}
	return files
}

func contentAt(ctx context.Context, c *ghapi.Client, repo, head, path string) (content []byte, held bool, err error) {
	if head == "" {
		return nil, false, nil
	}
	content, held, err = c.ReadFileAt(ctx, repo, head, path)
	if err != nil {
		return nil, false, fmt.Errorf("landing: read %s on main of %s: %w", path, repo, err)
	}
	return content, held, nil
}
