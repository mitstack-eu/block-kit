package ghapi

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

// MaxFile is the longest file, in bytes, that GitHub's contents API answers with its content, which ReadFileAt and a landing.Proposal read a file through.
const MaxFile = 1 << 20

// Folder is what one commit on a repository's main holds under a path, and every path but BlockedBy that it takes or returns starts below that one.
type Folder struct {
	// Head is that commit, and "" in a repository with commits and no main, or one the token cannot see.
	Head string
	// BlockedBy is the file, link or submodule that lies where the folder or one of its parents would, by its path in the repository.
	BlockedBy string

	c          *Client
	repo, path string
	entries    map[string]TreeEntry
}

type commitListing struct{ base, repo, commit string }

// ReadFolder reads what main holds under path, listing a commit once per reqcache request, and refuses a listing GitHub truncated.
func (c *Client) ReadFolder(ctx context.Context, repoFullName, path string) (Folder, error) {
	if _, err := escapeRepoPath(path); err != nil {
		return Folder{}, err
	}
	head, err := c.HeadCommit(ctx, repoFullName)
	if err != nil {
		return Folder{}, err
	}
	f := Folder{Head: head, c: c, repo: repoFullName, path: path, entries: map[string]TreeEntry{}}
	if head == "" {
		return f, nil
	}
	listed, err := reqcache.Immutable(ctx, commitListing{c.Base, repoFullName, head}, func() ([]TreeEntry, error) {
		tree, err := c.CommitTree(ctx, repoFullName, head)
		if err != nil {
			return nil, err
		}
		return c.TreeEntries(ctx, repoFullName, tree)
	})
	if err != nil {
		return Folder{}, err
	}
	for _, entry := range listed {
		if entry.Type == "tree" {
			continue
		}
		if inside, under := strings.CutPrefix(entry.Path, path+"/"); under {
			f.entries[inside] = entry
		} else if strings.HasPrefix(path+"/", entry.Path+"/") {
			f.BlockedBy = entry.Path
		}
	}
	return f, nil
}

func (f Folder) Paths() []string { return slices.Sorted(maps.Keys(f.entries)) }

func (f Folder) Holds(path string) bool {
	_, held := f.entries[path]
	return held
}

// Replaceable reports whether path is a file GitHub answers whole, which a submodule, a file over MaxFile and a link are not, since GitHub answers a link to a file with that file.
func (f Folder) Replaceable(path string) bool {
	entry := f.entries[path]
	return entry.Type == "blob" && entry.Mode != "120000" && entry.Size <= MaxFile
}

func (f Folder) Carries(path, content string) bool {
	return f.Replaceable(path) && f.entries[path].SHA == BlobSHA([]byte(content))
}

func (f Folder) Differing(files map[string]string) map[string]string {
	differing := maps.Clone(files)
	maps.DeleteFunc(differing, f.Carries)
	return differing
}

func (f Folder) Beside(files map[string]string) []string {
	return slices.DeleteFunc(f.Paths(), func(path string) bool {
		_, named := files[path]
		return named
	})
}

// InTheWay returns each path the folder holds where a wanted file needs a directory, or below a path where one goes itself, since git holds no two such paths together.
func (f Folder) InTheWay(files map[string]string) []string {
	return slices.DeleteFunc(f.Paths(), func(held string) bool {
		for path := range files {
			if strings.HasPrefix(path, held+"/") || strings.HasPrefix(held, path+"/") {
				return false
			}
		}
		return true
	})
}

// Read returns the text of the file at path as Head holds it, and "" for a path the folder lacks or that is not Replaceable.
func (f Folder) Read(ctx context.Context, path string) (string, error) {
	if !f.Replaceable(path) {
		return "", nil
	}
	full := f.path + "/" + path
	content, found, err := f.c.ReadFileAt(ctx, f.repo, f.Head, full)
	if err != nil {
		return "", fmt.Errorf("reading %s of %s: %w", full, f.repo, err)
	}
	if !found {
		return "", fmt.Errorf("ghapi: %s of %s answers 404 at %s, whose listing names it", full, f.repo, f.Head)
	}
	return string(content), nil
}
