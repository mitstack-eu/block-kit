package landing

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/observe"
)

// markTrailerKey names the trailer of a landing's commit message that tells the resource it is for and each file it created.
const markTrailerKey = "Mitstack-Landing"

// maxHistoryBody bounds one page of a file's commits, whose entries each carry a whole commit message.
const maxHistoryBody = 8 << 20

const historyCommits = 100

type mark struct {
	Resource string `json:"resource"`
	// Created holds the blob hash of each file the landing created, by path.
	Created map[string]string `json:"created"`
}

// checkMark refuses a landing that names only one of its subscription and resource, a subscription that could forge a trailer line, or a message whose trailers name another subscription, which would then own the commit too.
func (l Landing) checkMark() error {
	if l.Subscription == "" && l.Resource == "" {
		return nil
	}
	if !subscriptionID.MatchString(l.Subscription) || l.Resource == "" {
		return fmt.Errorf("landing: a marked landing names a subscription id and a resource, and this one names %q and %q", l.Subscription, l.Resource)
	}
	if named := observe.GitHubTrailers(l.Message).SubscriptionID; named != "" && named != l.Subscription {
		return fmt.Errorf("landing: the message of a landing marked for subscription %q names subscription %q", l.Subscription, named)
	}
	return nil
}

// message is l.Message, closed for a marked landing by the trailers a later landing with no Prior reads back.
func (l Landing) message(rec Record) (string, error) {
	if l.Resource == "" {
		return l.Message, nil
	}
	m := mark{Resource: l.Resource, Created: map[string]string{}}
	for _, f := range rec.Files {
		if f.Created {
			m.Created[f.Path] = f.Blob
		}
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("landing: encode the mark of %s: %w", l.Resource, err)
	}
	return observe.AddGitHubTrailers(l.Message, observe.GitHubSubscriptionTrailer(l.Subscription), markTrailerKey+": "+string(encoded)), nil
}

// ReadBack is the record of each of paths that l's subscription created, as its newest commit on branch left it, for a block that commits its files itself under the subscription's trailer and has no record; it uses l's Repository, Subscription and Resource, refuses a Message that names another subscription, and counts a commit with no mark for whichever resource asks.
func ReadBack(ctx context.Context, c *ghapi.Client, l Landing, branch string, paths ...string) (Record, error) {
	if l.Resource == "" || branch == "" {
		return Record{}, fmt.Errorf("landing: a read-back names a resource and a branch, and this one names %q and %q", l.Resource, branch)
	}
	if err := l.checkMark(); err != nil {
		return Record{}, err
	}
	repo, err := ghapi.SafeRepo(l.Repository)
	if err != nil {
		return Record{}, fmt.Errorf("landing: read back: %w", err)
	}
	rec := Record{Repository: repo}
	for _, path := range paths {
		f, err := l.createdOn(ctx, c, branch, path)
		if err != nil {
			return Record{}, err
		}
		if f.Created {
			rec.Files = append(rec.Files, f)
		}
	}
	return rec, nil
}

// createdOn is path as l's newest commit on branch left it, and the zero File when no commit of l's created it.
func (l Landing) createdOn(ctx context.Context, c *ghapi.Client, branch, path string) (File, error) {
	commits, err := l.ownCommits(ctx, c, branch, path)
	if err != nil {
		return File{}, err
	}
	var newest File
	for _, commit := range commits {
		f, marked, err := l.markedFile(commit, path)
		if commit.mark() == "" {
			f, err = l.unmarkedFile(ctx, c, commit, path)
		}
		if err != nil {
			return File{}, err
		}
		if commit.mark() != "" && !marked {
			continue
		}
		newest = cmp.Or(newest, f)
		if f.Created {
			newest.Created = true
			return newest, nil
		}
		// With no blob the commit deleted the path, or its mark, which carries earlier landings too, does not list it as created.
		if f.Blob == "" {
			return File{}, nil
		}
	}
	return File{}, nil
}

// unmarkedFile is path as commit left it, created when the commit before did not hold it, and with no blob when commit deleted it.
func (l Landing) unmarkedFile(ctx context.Context, c *ghapi.Client, commit pathCommit, path string) (File, error) {
	if commit.Parents == nil {
		return File{}, fmt.Errorf("landing: GitHub lists commit %s, which changed %s of %s, without its parents", commit.SHA, path, l.Repository)
	}
	content, held, err := l.provenAt(ctx, c, commit.SHA, path)
	if err != nil || !held {
		return File{}, err
	}
	before := ""
	if len(commit.Parents) > 0 {
		before = commit.Parents[0].SHA
	}
	_, heldBefore, err := l.provenAt(ctx, c, before, path)
	return File{Path: path, Blob: BlobHash(content), Created: !heldBefore}, err
}

// provenAt is contentAt that reads the commit too before it takes a 404 as a missing path, since GitHub answers 404 for a commit it cannot show as well.
func (l Landing) provenAt(ctx context.Context, c *ghapi.Client, commit, path string) (content []byte, held bool, err error) {
	content, held, err = contentAt(ctx, c, l.Repository, commit, path)
	if err != nil || held || commit == "" {
		return content, held, err
	}
	if _, err := c.CommitTree(ctx, l.Repository, commit); err != nil {
		return nil, false, fmt.Errorf("landing: read commit %s, at which %s of %s answered 404: %w", commit, path, l.Repository, err)
	}
	return nil, false, nil
}

// landedBefore is path as l's own subscription and resource last created it, and not found when no commit ownCommits returns is such a landing.
func (l Landing) landedBefore(ctx context.Context, c *ghapi.Client, head, path string) (File, bool, error) {
	commits, err := l.ownCommits(ctx, c, head, path)
	if err != nil {
		return File{}, false, err
	}
	for _, commit := range commits {
		if f, marked, err := l.markedFile(commit, path); marked || err != nil {
			return f, f.Created, err
		}
	}
	return File{}, false, nil
}

// pathCommit is one commit GitHub lists as having changed a path.
type pathCommit struct {
	SHA     string `json:"sha"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
	Commit struct {
		Message string `json:"message"`
	} `json:"commit"`
}

func (p pathCommit) mark() string { return observe.GitHubTrailer(p.Commit.Message, markTrailerKey) }

// ownCommits are those of the newest historyCommits commits that changed path, up to revision, that carry its subscription's trailer or removal title, since a person can merge the removal without the trailer, newest first.
func (l Landing) ownCommits(ctx context.Context, c *ghapi.Client, revision, path string) ([]pathCommit, error) {
	query := url.Values{"sha": {revision}, "path": {path}, "per_page": {strconv.Itoa(historyCommits)}}
	var commits []pathCommit
	if err := c.ReadJSON(ctx, "/repos/"+l.Repository+"/commits?"+query.Encode(), maxHistoryBody, &commits); err != nil {
		return nil, fmt.Errorf("landing: read which commits changed %s of %s: %w", path, l.Repository, err)
	}
	if len(commits) == 0 {
		return nil, fmt.Errorf("landing: GitHub lists no commit that changed %s of %s", path, l.Repository)
	}
	return slices.DeleteFunc(commits, func(p pathCommit) bool {
		removal := strings.Contains(p.Commit.Message, removalTitle(l.Subscription))
		return !removal && observe.GitHubTrailers(p.Commit.Message).SubscriptionID != l.Subscription
	}), nil
}

// markedFile is path as commit's mark records it, and not marked when the commit carries no mark for l's resource.
func (l Landing) markedFile(commit pathCommit, path string) (f File, marked bool, err error) {
	encoded := commit.mark()
	if encoded == "" {
		return File{}, false, nil
	}
	var m mark
	if err := json.Unmarshal([]byte(encoded), &m); err != nil {
		return File{}, false, fmt.Errorf("landing: a commit that changed %s of %s carries a mark that is no JSON: %w", path, l.Repository, err)
	}
	if m.Resource != l.Resource {
		return File{}, false, nil
	}
	blob, created := m.Created[path]
	if created && !blobHash.MatchString(blob) {
		return File{}, false, fmt.Errorf("landing: a commit that changed %s of %s marks it with blob %q, want a 40-character blob hash", path, l.Repository, blob)
	}
	return File{Path: path, Blob: blob, Created: created}, true, nil
}
