package gitops

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"iter"
	"log"
	"path"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const (
	// listedFrom is how many paths of a revision are worth one listing of it before any is read.
	listedFrom = 3
	// maxListed bounds how many entries of a listing a request keeps, about 3 MB of paths and SHAs.
	maxListed = 20_000
)

// listing is what one tree listing says of a revision's files, and the zero listing says nothing of any path.
type listing struct {
	whole bool
	blobs map[string]string
	// opaque are the links, the submodules and the files of another object format, whose content or children only a read tells.
	opaque map[string]bool
	dirs   map[string]bool
}

// blob returns the SHA of the regular file at p, "" for a path the revision does not hold, and known only when the listing settles which it is.
func (l listing) blob(p string) (sha string, known bool) {
	if !l.whole || !fs.ValidPath(p) || p == "." || l.dirs[p] {
		return "", false
	}
	for up := p; up != "."; up = path.Dir(up) {
		if l.opaque[up] {
			return "", false
		}
	}
	return l.blobs[p], true
}

func newListing(entries []ghapi.TreeEntry) listing {
	l := listing{whole: true, blobs: map[string]string{}, opaque: map[string]bool{}, dirs: map[string]bool{}}
	for _, e := range entries {
		switch {
		case e.Type == "tree":
			l.dirs[e.Path] = true
		case e.Type == "blob" && (e.Mode == "100644" || e.Mode == "100755") && len(e.SHA) == len(ghapi.BlobSHA(nil)):
			l.blobs[e.Path] = e.SHA
		default:
			l.opaque[e.Path] = true
		}
	}
	return l
}

// lister is a Repository that names a revision's files by their blob SHAs, as a type that embeds GitHubRepository does too, whose own ReadFile is then not asked about a file the listing settles.
type lister interface {
	// list lists revision once per request, for too few paths only when the request did already.
	list(ctx context.Context, revision string, paths int) (listing, error)
	// keepBlob remembers content the caller holds for the rest of the request, under the SHA a listing named.
	keepBlob(ctx context.Context, sha string, content []byte)
}

type revisionListing struct{ base, repo, revision string }

func (r *GitHubRepository) list(ctx context.Context, revision string, paths int) (listing, error) {
	key := revisionListing{r.Client.Base, r.Repo, revision}
	if paths < listedFrom {
		l, _ := reqcache.Kept[listing](ctx, key)
		return l, nil
	}
	return reqcache.Immutable(ctx, key, func() (listing, error) {
		entries, err := r.Client.TreeEntries(ctx, r.Repo, revision)
		if errors.Is(err, ghapi.ErrTreeTruncated) || len(entries) > maxListed {
			return listing{}, nil
		}
		if err != nil {
			log.Printf("gitops: listing %s at %s failed, so each file is read by itself: %s", r.Repo, revision, safe.LogSafe(err.Error(), r.Client.Token))
			return listing{}, err
		}
		return newListing(entries), nil
	})
}

type blobContent struct{ base, repo, sha string }

func (r *GitHubRepository) keepBlob(ctx context.Context, sha string, content []byte) {
	_, _ = reqcache.Immutable(ctx, blobContent{r.Client.Base, r.Repo, sha}, func() (fileRead, error) {
		return fileRead{bytes.Clone(content), true}, nil
	})
}

func listAhead(ctx context.Context, repo Repository, revision string, paths int) (context.Context, listing) {
	if revision == "" {
		return ctx, listing{whole: true}
	}
	r, ok := repo.(lister)
	if !ok {
		return ctx, listing{}
	}
	ctx = reqcache.With(ctx)
	// A failed listing says nothing of any path, so each is read and reports its own failure.
	l, _ := r.list(ctx, revision, paths)
	return ctx, l
}

// Compared is how a revision holds one path beside the content compared with it, where Same is also true for a path neither holds.
type Compared struct {
	Path       string
	Held, Same bool
}

// CompareFiles compares files, nil for one that should not exist, with what revision holds, and yields them in the order of their paths, a failed one with its Path and ReadFile's own error; on GitHub one listing settles three files or more, and only what it cannot tell, such as a link, is read.
func CompareFiles(ctx context.Context, repo Repository, revision string, files map[string][]byte) iter.Seq2[Compared, error] {
	return func(yield func(Compared, error) bool) {
		ctx, listed := listAhead(ctx, repo, revision, len(files))
		for got, err := range sideBySide(sortedPaths(files), func(path string) (Compared, error) {
			return compareFile(ctx, repo, listedFile{revision, path, listed}, files[path])
		}) {
			if !yield(got, err) {
				return
			}
		}
	}
}

type listedFile struct {
	revision, path string
	listed         listing
}

func compareFile(ctx context.Context, repo Repository, f listedFile, want []byte) (Compared, error) {
	got := Compared{Path: f.path}
	sha, known := f.listed.blob(f.path)
	if !known {
		content, held, err := repo.ReadFile(ctx, f.revision, f.path)
		if err != nil {
			return got, err
		}
		got.Held, got.Same = held, held == (want != nil) && bytes.Equal(content, want)
		return got, nil
	}
	got.Held = sha != ""
	got.Same = got.Held == (want != nil) && (!got.Held || sha == ghapi.BlobSHA(want))
	if r, ok := repo.(lister); ok && got.Held && got.Same {
		r.keepBlob(ctx, sha, want)
	}
	return got, nil
}

// notListedAlike returns the paths that the listings of two revisions do not settle as the same file, every path when one listing says nothing.
func notListedAlike(ctx context.Context, repo Repository, from, to string, paths []string) []string {
	ctx, was := listAhead(ctx, repo, from, len(paths))
	if !was.whole {
		return paths
	}
	_, is := listAhead(ctx, repo, to, len(paths))
	return slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
		before, known := was.blob(path)
		after, knownToo := is.blob(path)
		return known && knownToo && before == after
	})
}

type undoer interface {
	undo(ctx context.Context, revision string, after File) (before File, known bool, err error)
}

func (r *GitHubRepository) undo(ctx context.Context, revision string, after File) (File, bool, error) {
	commit, err := r.commit(ctx, revision)
	if err != nil {
		return File{}, false, err
	}
	i := slices.IndexFunc(commit.Files, func(f ghapi.CommitFile) bool { return f.Path == after.Path })
	// A linked directory the commit removed held after under a path the commit does not name.
	if i < 0 || slices.ContainsFunc(commit.Files, func(f ghapi.CommitFile) bool { return strings.HasPrefix(after.Path, f.Path+"/") }) {
		return File{}, false, nil
	}
	content, held, ok := commit.Files[i].Before(after.Content)
	return File{Path: after.Path, Content: content, Held: held}, ok && !(held && mayBeLink(content)), nil
}

// mayBeLink reports whether content could be the target of a link, whose patch GitHub shows without saying it is one.
func mayBeLink(content []byte) bool {
	declared, err := Objects(content)
	return !bytes.Contains(content, []byte("\n")) && (err != nil || len(declared) == 0)
}
