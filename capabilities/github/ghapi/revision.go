package ghapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// ErrNotFastForward is wrapped by CommitChanges when GitHub refuses to move main because the parent is no longer the tip or main already exists for a parent of "".
var ErrNotFastForward = errors.New("ghapi: the parent is no longer the tip of main")

var fullSHA = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// CheckRevision refuses anything but a full commit SHA, 40 lowercase hex or 64 for SHA-256, so no branch name, short prefix, "." or ".." reaches a request path or query.
func CheckRevision(revision string) error {
	if !fullSHA.MatchString(revision) {
		return fmt.Errorf("ghapi: revision %q is not a full lowercase hex commit SHA", revision)
	}
	return nil
}

// A contents read carries a file of up to 1 MB base64-encoded, a commits read carries each file's patch, a
// recursive tree read or a create-tree answer lists up to 100,000 entries, a repository answer is about 7 KB, and a ref answer under 1 KB.
const (
	maxContentsBody = 4 << 20
	maxCommitBody   = 32 << 20
	maxTreeBody     = 32 << 20
	maxRepoBody     = 1 << 20
	maxRefBody      = 8 << 10
)

// MaxCommitFiles is how many files of a commit GitHub lists at most, 300 per page, without saying that it left any out.
const (
	MaxCommitFiles     = 3000
	maxCommitFilePages = MaxCommitFiles / 300
)

// HeadCommit returns the commit refs/heads/main points at, or "" when the repository has no main yet.
func (c *Client) HeadCommit(ctx context.Context, repoFullName string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	sha, _, err := c.branchRef(ctx, repo, "main")
	return sha, err
}

// BranchHead returns the commit refs/heads/{branch} points at, or "" when the branch does not exist yet, and refuses an empty branch or a "." or ".." segment before any request.
func (c *Client) BranchHead(ctx context.Context, repoFullName, branch string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	escaped, err := escapeRepoPath(branch)
	if err != nil {
		return "", fmt.Errorf("ghapi: invalid branch %q", branch)
	}
	sha, _, err := c.branchRef(ctx, repo, escaped)
	return sha, err
}

// CommitTree returns the tree of commit revision and errors on an unknown revision or one that is not a full lowercase hex SHA, refused before any request.
func (c *Client) CommitTree(ctx context.Context, repoFullName, revision string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	if err := CheckRevision(revision); err != nil {
		return "", err
	}
	return c.commitTree(ctx, repo, revision)
}

// CommittedAt returns when commit revision was committed, refusing before any request a revision that is not a full lowercase hex SHA.
func (c *Client) CommittedAt(ctx context.Context, repoFullName, revision string) (time.Time, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return time.Time{}, err
	}
	if err := CheckRevision(revision); err != nil {
		return time.Time{}, err
	}
	commit, err := c.gitCommit(ctx, repo, revision)
	if err != nil {
		return time.Time{}, err
	}
	if commit.Committer.Date.IsZero() {
		return time.Time{}, fmt.Errorf("ghapi: GET git/commits/%s carries no committer date", revision)
	}
	return commit.Committer.Date.UTC(), nil
}

// ReadFileAt reports a missing path as absent with no error, and since GitHub also answers 404 for an unknown revision a caller that must tell them apart checks CommitTree.
func (c *Client) ReadFileAt(ctx context.Context, repoFullName, revision, path string) ([]byte, bool, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, false, err
	}
	if err := CheckRevision(revision); err != nil {
		return nil, false, err
	}
	escaped, err := escapeRepoPath(path)
	if err != nil {
		return nil, false, err
	}
	status, raw, _, err := c.get(ctx, "/repos/"+repo+"/contents/"+escaped+"?ref="+url.QueryEscape(revision), maxContentsBody)
	if err != nil {
		return nil, false, err
	}
	if status == http.StatusNotFound {
		return nil, false, nil
	}
	if status != http.StatusOK {
		return nil, false, fmt.Errorf("ghapi: github GET contents of %s returned %d: %s", repo, status, safe.LogSafe(string(raw), c.Token))
	}
	var file struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, false, fmt.Errorf("ghapi: decode contents of %s: %w", path, err)
	}
	if file.Type != "file" || file.Encoding != "base64" {
		return nil, false, fmt.Errorf("ghapi: contents of %s is type %q in encoding %q, want a base64-encoded file", path, file.Type, file.Encoding)
	}
	content, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(file.Content))
	if err != nil {
		return nil, false, fmt.Errorf("ghapi: decode contents of %s: %w", path, err)
	}
	return content, true, nil
}

// CommitChanges lands one commit on parent, where a nil content deletes its path, a parent of "" creates main, an unchanged tree makes no commit, and a ref update lost to another push wraps ErrNotFastForward without replaying.
func (c *Client) CommitChanges(ctx context.Context, repoFullName, parent, message string, changes map[string]*string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	if parent != "" {
		if err := CheckRevision(parent); err != nil {
			return "", err
		}
	}
	built, err := c.buildCommit(ctx, repo, parent, message, changes)
	if err != nil || built.Unchanged {
		return built.SHA, err
	}
	if parent == "" {
		return built.SHA, c.createMainRef(ctx, repo, built.SHA)
	}
	return built.SHA, c.fastForwardMain(ctx, repo, built.SHA)
}

// BuiltCommit is the commit BuildCommit made and its tree, or the parent and its tree when Unchanged reports the changes left the tree as it was.
type BuiltCommit struct {
	SHA       string
	Tree      string
	Unchanged bool
}

// BuildCommit builds one commit of changes on parent, a root commit for a parent of "", and moves no ref, so the caller lands it on a ref of its choosing; with a parent, an empty change set or one that leaves the tree as it was comes back Unchanged.
func (c *Client) BuildCommit(ctx context.Context, repoFullName, parent, message string, changes map[string]*string) (BuiltCommit, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return BuiltCommit{}, err
	}
	if parent != "" {
		if err := CheckRevision(parent); err != nil {
			return BuiltCommit{}, err
		}
	}
	return c.buildCommit(ctx, repo, parent, message, changes)
}

// buildCommit sends each changed file as a blob of its own and a tree naming only blob SHAs, so no request carries more than one file's content.
func (c *Client) buildCommit(ctx context.Context, repo, parent, message string, changes map[string]*string) (BuiltCommit, error) {
	if len(changes) == 0 {
		return c.unchangedParent(ctx, repo, parent)
	}
	tree := map[string]any{}
	parents := []string{}
	var baseTree string
	held := map[string]string{}
	if parent != "" {
		var err error
		if baseTree, err = c.commitTree(ctx, repo, parent); err != nil {
			return BuiltCommit{}, err
		}
		if held, err = c.heldBlobs(ctx, repo, baseTree); err != nil {
			return BuiltCommit{}, err
		}
		tree["base_tree"] = baseTree
		parents = []string{parent}
	}
	entries, remembered, err := c.changeEntries(ctx, repo, changes, held)
	if err != nil {
		return BuiltCommit{}, err
	}
	if parent != "" && len(entries) == 0 {
		return BuiltCommit{SHA: parent, Tree: baseTree, Unchanged: true}, nil
	}
	tree["tree"] = entries
	treeSHA, err := c.postTree(ctx, repo, tree, changes, held, remembered)
	if err != nil {
		return BuiltCommit{}, err
	}
	commit := c.blobCommit(repo, changes)
	if parent != "" && treeSHA == baseTree {
		uploadedBlobs.forget(commit)
		return BuiltCommit{SHA: parent, Tree: baseTree, Unchanged: true}, nil
	}
	commitSHA, err := c.postContent(ctx, "/repos/"+repo+"/git/commits", map[string]any{"message": message, "tree": treeSHA, "parents": parents})
	if err != nil {
		return BuiltCommit{}, err
	}
	uploadedBlobs.forget(commit)
	return BuiltCommit{SHA: commitSHA, Tree: treeSHA}, nil
}

// changeEntries skips the upload of a file the parent already holds or GitHub was already sent, so neither spends any of GitHub's content-creating request limit.
func (c *Client) changeEntries(ctx context.Context, repo string, changes map[string]*string, held map[string]string) ([]map[string]any, bool, error) {
	paths := make([]string, 0, len(changes))
	for p := range changes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	at := blobRepo{c.Base, repo}
	entries := make([]map[string]any, 0, len(paths))
	remembered := false
	for _, p := range paths {
		entry := map[string]any{"path": p, "mode": "100644", "type": "blob", "sha": nil}
		if content := changes[p]; content != nil {
			sha := BlobSHA([]byte(*content))
			if held[p] == sha {
				continue
			}
			if uploadedBlobs.has(at, sha) {
				remembered = true
			} else {
				sent, err := c.postContent(ctx, "/repos/"+repo+"/git/blobs", map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(*content)), "encoding": "base64"})
				if err != nil {
					return nil, false, fmt.Errorf("ghapi: upload %s to %s: %w", p, repo, err)
				}
				uploadedBlobs.add(at, sent)
				sha = sent
			}
			entry["sha"] = sha
		}
		entries = append(entries, entry)
	}
	return entries, remembered, nil
}

// postTree uploads remembered blobs again when a tree naming them is refused and no wait answers it, once until uploadedBlobs next forgets the repository, since GitHub may no longer hold one, as when the repository was deleted and created again.
func (c *Client) postTree(ctx context.Context, repo string, tree map[string]any, changes map[string]*string, held map[string]string, remembered bool) (string, error) {
	commit := c.blobCommit(repo, changes)
	sha, err := c.postEntries(ctx, tree, commit)
	refused := new(handler.Refused)
	if remembered && errors.As(err, &refused) && uploadedBlobs.sendAgain(commit.blobRepo) {
		if tree["tree"], _, err = c.changeEntries(ctx, repo, changes, held); err != nil {
			return "", err
		}
		sha, err = c.postEntries(ctx, tree, commit)
	}
	if errors.As(err, &refused) {
		uploadedBlobs.forget(commit)
	}
	return sha, err
}

// postEntries answers a tree refused over a blob with a wait while commit has one left, since a tree names only blobs GitHub accepted and it can refuse one moments later.
func (c *Client) postEntries(ctx context.Context, tree map[string]any, commit blobCommit) (string, error) {
	sha, err := c.postContent(ctx, "/repos/"+commit.repo+"/git/trees", tree)
	refused := new(handler.Refused)
	if errors.As(err, &refused) && strings.Contains(refused.Detail, " is not a valid blob") && uploadedBlobs.mayWait(commit) {
		return "", &handler.Waiting{
			Detail:  "GitHub refused a blob it had accepted, so the commit runs again in a minute: " + refused.Detail,
			Redrive: true,
			// A whole window on, the pace no longer counts any request this run sent.
			LookAgainAt: c.pace().now().Add(contentWindow),
		}
	}
	return sha, err
}

// heldBlobs maps each mode-100644 file in tree to its blob SHA; a listing GitHub truncated only leaves the unlisted files to be uploaded again.
func (c *Client) heldBlobs(ctx context.Context, repo, tree string) (map[string]string, error) {
	listed, _, err := c.listTree(ctx, repo, tree)
	if err != nil {
		return nil, err
	}
	held := make(map[string]string, len(listed))
	for _, e := range listed {
		if e.Type == "blob" && e.Mode == "100644" {
			held[e.Path] = e.SHA
		}
	}
	return held, nil
}

// TreeEntry is one file, directory or submodule of a tree as GitHub lists it, whose Type is blob, tree or commit and whose Size only a blob has.
type TreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// listTree reads every entry of tree and its subtrees in one request, with whether GitHub truncated the listing, nil when its answer does not say.
func (c *Client) listTree(ctx context.Context, repo, tree string) ([]TreeEntry, *bool, error) {
	status, raw, _, err := c.get(ctx, "/repos/"+repo+"/git/trees/"+url.PathEscape(tree)+"?recursive=1", maxTreeBody)
	if err != nil {
		return nil, nil, err
	}
	if status != http.StatusOK {
		return nil, nil, fmt.Errorf("ghapi: github GET tree %s of %s returned %d: %s", tree, repo, status, safe.LogSafe(string(raw), c.Token))
	}
	var listed struct {
		Truncated *bool       `json:"truncated"`
		Tree      []TreeEntry `json:"tree"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, nil, fmt.Errorf("ghapi: decode tree %s: %w", tree, err)
	}
	return listed.Tree, listed.Truncated, nil
}

func (c *Client) postContent(ctx context.Context, path string, payload any) (string, error) {
	if err := c.pace().wait(ctx, c.Base, c.Token); err != nil {
		return "", fmt.Errorf("ghapi: POST %s: %w", path, err)
	}
	return c.postForSHA(ctx, path, payload)
}

// unchangedParent answers an empty change set with parent and its tree, since GitHub refuses a tree with no entries, and fails for a repository with no commit, which has no tree to keep.
func (c *Client) unchangedParent(ctx context.Context, repo, parent string) (BuiltCommit, error) {
	if parent == "" {
		return BuiltCommit{}, fmt.Errorf("ghapi: an empty change set has no tree to build on %s, which has no commit", repo)
	}
	baseTree, err := c.commitTree(ctx, repo, parent)
	if err != nil {
		return BuiltCommit{}, err
	}
	return BuiltCommit{SHA: parent, Tree: baseTree, Unchanged: true}, nil
}

// ErrRevisionNotFound is wrapped by HoldsCommit when GitHub knows the commit but answers 404 to its comparison with the revision, as it does for a revision it does not know.
var ErrRevisionNotFound = errors.New("ghapi: GitHub finds no such revision beside the commit")

// LastCommitChanging returns the newest commit at or before revision that changed path, "" when none did, and errors on an unknown revision.
func (c *Client) LastCommitChanging(ctx context.Context, repoFullName, revision, path string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	if err := CheckRevision(revision); err != nil {
		return "", err
	}
	if _, err := escapeRepoPath(path); err != nil {
		return "", err
	}
	query := url.Values{"sha": {revision}, "path": {path}, "per_page": {"1"}}
	list := "/repos/" + repo + "/commits?" + query.Encode()
	var commits []struct {
		SHA string `json:"sha"`
	}
	if err := c.ReadJSON(ctx, list, maxCommitListBody, &commits); err != nil {
		return "", err
	}
	if commits == nil {
		return "", fmt.Errorf("ghapi: GET %s answered no list of commits", list)
	}
	if len(commits) == 0 {
		return "", nil
	}
	return c.answeredSHA("GET "+list, commits[0].SHA)
}

// HoldsCommit reads whether revision is commit or a later one, wrapping ErrRevisionNotFound when GitHub knows only the commit.
func (c *Client) HoldsCommit(ctx context.Context, repoFullName, revision, commit string) (bool, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return false, err
	}
	for _, sha := range []string{revision, commit} {
		if err := CheckRevision(sha); err != nil {
			return false, err
		}
	}
	// GitHub lists the changed files, up to 300 with their patches, on the first page alone, so the second keeps the answer small.
	compare := "/repos/" + repo + "/compare/" + commit + "..." + revision + "?page=2&per_page=1"
	var answer struct {
		Status string `json:"status"`
	}
	err = c.ReadJSON(ctx, compare, maxCommitBody, &answer)
	if errors.Is(err, ErrRepoNotFound) {
		return false, c.revisionNotFound(ctx, repo, revision, commit)
	}
	if err != nil {
		return false, err
	}
	switch answer.Status {
	case "identical", "ahead":
		return true, nil
	case "behind", "diverged":
		return false, nil
	}
	return false, fmt.Errorf("ghapi: GET %s answered status %q, want identical, ahead, behind or diverged", compare, safe.LogSafe(answer.Status, c.Token))
}

// revisionNotFound wraps ErrRevisionNotFound only once GitHub confirms commit, since a comparison answers 404 alike for an unknown commit and an unseen repository.
func (c *Client) revisionNotFound(ctx context.Context, repo, revision, commit string) error {
	if _, _, err := c.CommitParentAndPaths(ctx, repo, commit); err != nil {
		return fmt.Errorf("ghapi: confirming commit %s: %w", commit, err)
	}
	return fmt.Errorf("%w: revision %s, commit %s", ErrRevisionNotFound, revision, commit)
}

// CommitParentAndPaths returns revision's first parent, "" for a root commit, and the sorted paths it touched, with a rename naming both.
func (c *Client) CommitParentAndPaths(ctx context.Context, repoFullName, revision string) (string, []string, error) {
	commit, err := ReadCommit(ctx, c, repoFullName, revision)
	if err != nil {
		return "", nil, err
	}
	return commit.Parent, commit.Paths(), nil
}

// Commit is a commit's first parent, "" for a root commit, and the files it changed, at most MaxCommitFiles of them.
type Commit struct {
	Parent string
	Files  []CommitFile
}

// Paths returns the sorted paths c touched, with a rename naming both.
func (c Commit) Paths() []string {
	paths := make([]string, 0, len(c.Files))
	for _, f := range c.Files {
		for _, p := range []string{f.Path, f.Previous} {
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// ReadCommit keeps patches of at most MaxPatch bytes each and MaxCommitPatches together, so a request holds little of a large commit.
const (
	MaxPatch         = 64 << 10
	MaxCommitPatches = 1 << 20
)

// ReadCommit reads what revision changed, in one request for each 300 files, leaving out a patch past the bounds above.
func ReadCommit(ctx context.Context, c *Client, repoFullName, revision string) (Commit, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return Commit{}, err
	}
	if err := CheckRevision(revision); err != nil {
		return Commit{}, err
	}
	base := "/repos/" + repo + "/commits/" + url.PathEscape(revision)
	var read Commit
	patches := 0
	for page := 1; ; page++ {
		if page > maxCommitFilePages {
			return Commit{}, fmt.Errorf("ghapi: commit %s of %s lists files on more than %d pages", revision, repo, maxCommitFilePages)
		}
		path := base
		if page > 1 {
			path += "?page=" + strconv.Itoa(page)
		}
		status, raw, header, err := c.get(ctx, path, maxCommitBody)
		if err != nil {
			return Commit{}, err
		}
		if status != http.StatusOK {
			return Commit{}, fmt.Errorf("ghapi: github GET commit %s of %s returned %d: %s", revision, repo, status, safe.LogSafe(string(raw), c.Token))
		}
		var commit struct {
			Parents []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
			Files []CommitFile `json:"files"`
		}
		if err := json.Unmarshal(raw, &commit); err != nil {
			return Commit{}, fmt.Errorf("ghapi: decode commit from GET %s: %w", path, err)
		}
		if commit.Files == nil {
			return Commit{}, fmt.Errorf("ghapi: GET %s answered no list of files", path)
		}
		if page == 1 && commit.Parents == nil {
			return Commit{}, fmt.Errorf("ghapi: GET %s answered no list of parents, which a root commit answers empty", path)
		}
		if page == 1 && len(commit.Parents) > 0 {
			if read.Parent, err = c.answeredSHA("GET "+path, commit.Parents[0].SHA); err != nil {
				return Commit{}, err
			}
		}
		for _, f := range commit.Files {
			if len(f.Patch) > MaxPatch || patches+len(f.Patch) > MaxCommitPatches {
				f.Patch = ""
			}
			patches += len(f.Patch)
			read.Files = append(read.Files, f)
		}
		if !hasNextPage(header.Get("Link")) {
			return read, nil
		}
	}
}

// ErrTreeTruncated is wrapped by TreeEntries for a listing GitHub cut, so a path it lacks may still exist.
var ErrTreeTruncated = errors.New("ghapi: github truncated the listing")

// TreeEntries returns every entry of tree, or of a commit's tree when given the commit, and its subtrees in GitHub's order, refusing a listing GitHub truncated with ErrTreeTruncated.
func (c *Client) TreeEntries(ctx context.Context, repoFullName, tree string) ([]TreeEntry, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	if err := CheckRevision(tree); err != nil {
		return nil, err
	}
	listed, truncated, err := c.listTree(ctx, repo, tree)
	if err != nil {
		return nil, err
	}
	switch {
	case listed == nil:
		return nil, fmt.Errorf("ghapi: github GET tree %s of %s answered no listing", tree, repo)
	case truncated == nil:
		return nil, fmt.Errorf("ghapi: github GET tree %s of %s did not say whether it truncated the listing", tree, repo)
	case *truncated:
		return nil, fmt.Errorf("%w of tree %s of %s, so its files cannot all be named", ErrTreeTruncated, tree, repo)
	case slices.ContainsFunc(listed, func(e TreeEntry) bool { return e.Path == "" }):
		return nil, fmt.Errorf("ghapi: github GET tree %s of %s listed an entry with no path", tree, repo)
	}
	return listed, nil
}

// TreePaths returns the sorted path of every file in tree and its subtrees, refusing a listing GitHub truncated.
func (c *Client) TreePaths(ctx context.Context, repoFullName, tree string) ([]string, error) {
	listed, err := c.TreeEntries(ctx, repoFullName, tree)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range listed {
		if e.Type == "blob" {
			paths = append(paths, e.Path)
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (c *Client) fastForwardMain(ctx context.Context, repo, commitSHA string) error {
	path := "/repos/" + repo + "/git/refs/heads/main"
	status, _, raw, err := c.sendJSON(ctx, http.MethodPatch, path, map[string]any{"sha": commitSHA})
	if err != nil {
		return err
	}
	if status < 300 {
		return nil
	}
	if lostPush(status, raw) {
		return fmt.Errorf("%w: github PATCH %s refused the update: %s", ErrNotFastForward, path, safe.LogSafe(raw, c.Token))
	}
	return fmt.Errorf("ghapi: github PATCH %s returned %d: %s", path, status, safe.LogSafe(raw, c.Token))
}

func (c *Client) createMainRef(ctx context.Context, repo, commitSHA string) error {
	path := "/repos/" + repo + "/git/refs"
	resp, err := c.doJSON(ctx, http.MethodPost, path, map[string]any{"ref": "refs/heads/main", "sha": commitSHA})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(string(raw)), "reference already exists") {
		return fmt.Errorf("%w: github POST %s found main already created: %s", ErrNotFastForward, path, safe.LogSafe(string(raw), c.Token))
	}
	return fmt.Errorf("ghapi: github POST %s returned %d: %s", path, resp.StatusCode, safe.LogSafe(string(raw), c.Token))
}

// branchRef reads refs/heads/{escapedBranch}, whose segments the caller has already escaped.
func (c *Client) branchRef(ctx context.Context, repo, escapedBranch string) (sha string, haveBranch bool, err error) {
	path := "/repos/" + repo + "/git/ref/heads/" + escapedBranch
	status, raw, _, err := c.get(ctx, path, maxRefBody)
	if err != nil {
		return "", false, err
	}
	if status == http.StatusNotFound {
		return "", false, nil
	}
	if status != http.StatusOK {
		return "", false, fmt.Errorf("ghapi: github GET git/ref/heads/%s returned %d: %s", escapedBranch, status, safe.LogSafe(string(raw), c.Token))
	}
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return "", false, fmt.Errorf("ghapi: decode ref from GET %s: %w", path, err)
	}
	sha, err = c.answeredSHA("GET "+path, ref.Object.SHA)
	if err != nil {
		return "", false, err
	}
	return sha, true, nil
}

type gitCommit struct {
	Tree struct {
		SHA string `json:"sha"`
	} `json:"tree"`
	Committer struct {
		Date time.Time `json:"date"`
	} `json:"committer"`
}

func (c *Client) commitTree(ctx context.Context, repo, sha string) (string, error) {
	commit, err := c.gitCommit(ctx, repo, sha)
	if err != nil {
		return "", err
	}
	return c.answeredSHA("GET /repos/"+repo+"/git/commits/"+url.PathEscape(sha), commit.Tree.SHA)
}

func (c *Client) gitCommit(ctx context.Context, repo, sha string) (gitCommit, error) {
	path := "/repos/" + repo + "/git/commits/" + url.PathEscape(sha)
	status, raw, _, err := c.get(ctx, path, maxCommitBody)
	if err != nil {
		return gitCommit{}, err
	}
	if status != http.StatusOK {
		return gitCommit{}, fmt.Errorf("ghapi: github GET git/commits returned %d: %s", status, safe.LogSafe(string(raw), c.Token))
	}
	var commit gitCommit
	if err := json.Unmarshal(raw, &commit); err != nil {
		return gitCommit{}, fmt.Errorf("ghapi: decode commit from GET %s: %w", path, err)
	}
	return commit, nil
}

// get refuses a 2xx answer longer than limit, cuts a refusal's text to limit, and returns the body unscrubbed for the caller to pass through safe.LogSafe.
func (c *Client) get(ctx context.Context, path string, limit int64) (int, []byte, http.Header, error) {
	return c.getAccepting(ctx, path, "", limit)
}

// getAccepting is get asking for the media type accept in place of the client's own, when accept is set, and leaves out the text of a refusal from a host GitHub redirected to.
func (c *Client) getAccepting(ctx context.Context, path, accept string, limit int64) (int, []byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return 0, nil, nil, SendError(http.MethodGet, path, err)
	}
	defer resp.Body.Close()
	raw, err := bounded.Read(resp, "GET "+path, limit)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("ghapi: %w", withoutAddress(err))
	}
	if host := redirectedHost(resp); resp.StatusCode != http.StatusOK && host != "" {
		raw = []byte("the text " + host + " answered is left out, since it can repeat the signed address of the download")
	}
	return resp.StatusCode, raw, resp.Header, nil
}

// redirectedHost is the host resp came from when a redirect led there from another host, else empty, and it compares the hosts that answered because a transport may rewrite the one the client named or name no request at all.
func redirectedHost(resp *http.Response) string {
	first := resp.Request
	for first != nil && first.Response != nil {
		first = first.Response.Request
	}
	if first == nil || first.URL.Host == resp.Request.URL.Host {
		return ""
	}
	return resp.Request.URL.Host
}

// escapeRepoPath refuses an empty, "." or ".." segment so none can climb out of the contents API.
func escapeRepoPath(path string) (string, error) {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		if s == "" || s == "." || s == ".." {
			return "", fmt.Errorf("ghapi: invalid repository path %q", path)
		}
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/"), nil
}

func hasNextPage(link string) bool {
	for _, part := range strings.Split(link, ",") {
		if strings.Contains(part, `rel="next"`) {
			return true
		}
	}
	return false
}
