package gitops_test

// fakeGitHub serves one repository through just enough of GitHub's REST API for GitHubRepository, keeping real trees and refusing a ref update that is no fast forward.

import (
	"cmp"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
)

const fakeRepo = "acme/gitops"

type fakeCommit struct {
	parent, tree, message string
}

type fakeGitHub struct {
	t *testing.T

	mu      sync.Mutex
	tip     string
	commits map[string]fakeCommit
	trees   map[string]map[string]string
	blobs   map[string]string
	seq     int

	fastForwardRefusals int
	// beforeRefUpdate runs once, lock held, just before the first ref update is judged, so a test can land another writer's commit in between.
	beforeRefUpdate func(f *fakeGitHub)
	// failStatus answers every request with that status and a body echoing the Authorization header.
	failStatus int
	// failOn answers 500 to each request whose path and "?" below the repository start with it.
	failOn string
	// truncated marks every tree listing as one GitHub cut.
	truncated bool
	// listedAs gives a path another entry in every listing, such as a link, a submodule or a SHA of another object format.
	listedAs map[string]map[string]string
	// answerTree changes each answered listing before it is sent, nil for none.
	answerTree func(answer map[string]any)
	// stranger is the token of a caller GitHub shows no such repository.
	stranger string
	requests int
	// asked is the kind of thing each request asked for, in order.
	asked []string
}

func gitBlob(content string) string { return ghapi.BlobSHA([]byte(content)) }

// linkTo is how the fake's trees hold a link to target.
func linkTo(target string) string { return "-> " + target }

// follow answers what files hold at path as GitHub's contents do, through the links on the way.
func follow(files map[string]string, path string) (content string, held bool) {
	for at, content := range files {
		target, link := strings.CutPrefix(content, linkTo(""))
		if rest, within := strings.CutPrefix(path+"/", at+"/"); link && within {
			return follow(files, strings.TrimSuffix(target+"/"+rest, "/"))
		}
	}
	content, held = files[path]
	return content, held
}

func hashOf(parts ...string) string {
	h := sha1.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (f *fakeGitHub) storeTreeLocked(files map[string]string) string {
	parts := []string{"tree"}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		parts = append(parts, p, files[p])
	}
	sha := hashOf(parts...)
	f.trees[sha] = files
	return sha
}

func (f *fakeGitHub) storeCommitLocked(parent, tree, message string) string {
	f.seq++
	sha := hashOf("commit", parent, tree, message, fmt.Sprint(f.seq))
	f.commits[sha] = fakeCommit{parent: parent, tree: tree, message: message}
	return sha
}

func (f *fakeGitHub) landLocked(changes map[string]string, message string) string {
	files := maps.Clone(f.trees[f.commits[f.tip].tree])
	maps.Copy(files, changes)
	f.tip = f.storeCommitLocked(f.tip, f.storeTreeLocked(files), message)
	return f.tip
}

func (f *fakeGitHub) filesAt(commit string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.trees[f.commits[commit].tree])
}

func (f *fakeGitHub) parentOf(commit string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commits[commit].parent
}

func (f *fakeGitHub) head() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tip
}

func (f *fakeGitHub) received() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// askedSince is the kinds asked for since the first n requests, sorted.
func (f *fakeGitHub) askedSince(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(f.asked[n:]))
}

func (f *fakeGitHub) refusals() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fastForwardRefusals
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func message(text string) map[string]string { return map[string]string{"message": text} }

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requests++
	if f.failStatus != 0 {
		reply(w, f.failStatus, message("upstream failure for "+r.Header.Get("Authorization")))
		return
	}
	if got := r.Header.Get("Authorization"); f.stranger != "" && got == "Bearer "+f.stranger {
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	} else if got != "Bearer "+githubToken {
		f.t.Errorf("%s %s carried Authorization %q, want the client's bearer token", r.Method, r.URL.Path, got)
		reply(w, http.StatusUnauthorized, message("Bad credentials"))
		return
	}
	prefix := "/repos/" + fakeRepo + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	kind, _, _ := strings.Cut(strings.TrimPrefix(rest, "git/"), "/")
	f.asked = append(f.asked, kind)
	if f.failOn != "" && strings.HasPrefix(rest+"?", f.failOn) {
		reply(w, http.StatusInternalServerError, message("Server Error for "+r.Header.Get("Authorization")))
		return
	}

	switch {
	case r.Method == http.MethodGet && (rest == "git/ref/heads/main" || rest == "git/refs/heads/main"):
		if f.tip == "" {
			reply(w, http.StatusNotFound, message("Not Found"))
			return
		}
		reply(w, http.StatusOK, map[string]any{"ref": "refs/heads/main", "object": map[string]string{"sha": f.tip, "type": "commit"}})

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "git/commits/"):
		f.getGitCommit(w, strings.TrimPrefix(rest, "git/commits/"))

	case r.Method == http.MethodPost && rest == "git/blobs":
		f.postBlob(w, r)

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "git/trees/") && r.URL.Query().Get("recursive") == "1":
		f.listTree(w, strings.TrimPrefix(rest, "git/trees/"))

	case r.Method == http.MethodPost && rest == "git/trees":
		f.postTree(w, r)

	case r.Method == http.MethodPost && rest == "git/commits":
		f.postCommit(w, r)

	case r.Method == http.MethodPost && rest == "git/refs":
		f.postRef(w, r)

	case r.Method == http.MethodPatch && rest == "git/refs/heads/main":
		f.patchMain(w, r)

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "contents/"):
		f.getContents(w, strings.TrimPrefix(rest, "contents/"), r.URL.Query().Get("ref"))

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "commits/"):
		f.getCommit(w, strings.TrimPrefix(rest, "commits/"))

	case r.Method == http.MethodGet && rest == "commits":
		f.asked[len(f.asked)-1] = "last"
		f.newestChanging(w, r.URL.Query().Get("sha"), r.URL.Query().Get("path"))

	case r.Method == http.MethodGet && strings.HasPrefix(rest, "compare/"):
		base, head, _ := strings.Cut(strings.TrimPrefix(rest, "compare/"), "...")
		f.compare(w, base, head)

	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		reply(w, http.StatusNotFound, message("Not Found"))
	}
}

func (f *fakeGitHub) getGitCommit(w http.ResponseWriter, sha string) {
	c, ok := f.commits[sha]
	if !ok {
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	}
	reply(w, http.StatusOK, map[string]any{"sha": sha, "message": c.message, "tree": map[string]string{"sha": c.tree}, "parents": parentsOf(c)})
}

func parentsOf(c fakeCommit) []map[string]string {
	if c.parent == "" {
		return []map[string]string{}
	}
	return []map[string]string{{"sha": c.parent}}
}

// postTree takes each entry as a blob SHA or a null deletion, and refuses inline content, which GitHub takes but the client never sends.
func (f *fakeGitHub) postTree(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BaseTree *string `json:"base_tree"`
		Tree     []struct {
			Path, Mode, Type string
			SHA              json.RawMessage
		} `json:"tree"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("tree POST: %v", err)
		reply(w, http.StatusBadRequest, message("Problems parsing JSON"))
		return
	}
	files := map[string]string{}
	if body.BaseTree != nil && *body.BaseTree != "" {
		base, ok := f.trees[*body.BaseTree]
		if !ok {
			reply(w, http.StatusUnprocessableEntity, message("base_tree is not a valid tree oid"))
			return
		}
		maps.Copy(files, base)
	}
	for _, e := range body.Tree {
		var named *string
		if e.Path == "" || e.Mode != "100644" || e.Type != "blob" || json.Unmarshal(e.SHA, &named) != nil {
			f.t.Errorf("tree entry for %q with mode %q, type %q and sha %s; want a path, mode 100644, type blob and a blob sha or null", e.Path, e.Mode, e.Type, cmp.Or(string(e.SHA), "absent"))
			reply(w, http.StatusUnprocessableEntity, message("Invalid tree info"))
			return
		}
		if named == nil {
			delete(files, e.Path)
			continue
		}
		blob, ok := f.blobs[*named]
		if !ok {
			reply(w, http.StatusUnprocessableEntity, message("GitRPC::BadObjectState"))
			return
		}
		files[e.Path] = blob
	}
	reply(w, http.StatusCreated, map[string]string{"sha": f.storeTreeLocked(files)})
}

func (f *fakeGitHub) postBlob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content  []byte `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Encoding != "base64" {
		f.t.Errorf("blob POST: %v, encoding %q; want base64 content", err, body.Encoding)
		reply(w, http.StatusUnprocessableEntity, message("Invalid blob"))
		return
	}
	sha := gitBlob(string(body.Content))
	f.blobs[sha] = string(body.Content)
	reply(w, http.StatusCreated, map[string]string{"sha": sha})
}

func (f *fakeGitHub) listTree(w http.ResponseWriter, sha string) {
	tree := sha
	if c, ok := f.commits[sha]; ok {
		tree = c.tree
	}
	files, ok := f.trees[tree]
	if !ok {
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	}
	entries := []map[string]string{}
	for p, content := range files {
		mode := "100644"
		if target, link := strings.CutPrefix(content, linkTo("")); link {
			mode, content = "120000", target
		}
		if f.listedAs[p] == nil {
			entries = append(entries, map[string]string{"path": p, "mode": mode, "type": "blob", "sha": gitBlob(content)})
		}
	}
	for _, entry := range f.listedAs {
		entries = append(entries, entry)
	}
	answer := map[string]any{"sha": sha, "truncated": f.truncated, "tree": entries}
	if f.answerTree != nil {
		f.answerTree(answer)
	}
	reply(w, http.StatusOK, answer)
}

func (f *fakeGitHub) postCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Message string   `json:"message"`
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("commit POST: %v", err)
		reply(w, http.StatusBadRequest, message("Problems parsing JSON"))
		return
	}
	if _, ok := f.trees[body.Tree]; !ok || body.Tree == "" {
		reply(w, http.StatusUnprocessableEntity, message("Tree SHA does not exist"))
		return
	}
	if len(body.Parents) > 1 {
		f.t.Errorf("commit POST with parents %v, want at most one", body.Parents)
	}
	parent := ""
	if len(body.Parents) == 1 {
		parent = body.Parents[0]
		if _, ok := f.commits[parent]; !ok {
			reply(w, http.StatusUnprocessableEntity, message("Parent SHA does not exist or is not a commit object"))
			return
		}
	}
	reply(w, http.StatusCreated, map[string]string{"sha": f.storeCommitLocked(parent, body.Tree, body.Message)})
}

func (f *fakeGitHub) postRef(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Ref != "refs/heads/main" {
		f.t.Errorf("ref POST for %q, want refs/heads/main", body.Ref)
	}
	if f.tip != "" {
		reply(w, http.StatusUnprocessableEntity, message("Reference already exists"))
		return
	}
	if _, ok := f.commits[body.SHA]; !ok {
		reply(w, http.StatusUnprocessableEntity, message("Object does not exist"))
		return
	}
	f.tip = body.SHA
	reply(w, http.StatusCreated, map[string]any{"ref": "refs/heads/main", "object": map[string]string{"sha": f.tip}})
}

func (f *fakeGitHub) patchMain(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SHA   string `json:"sha"`
		Force bool   `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Force {
		f.t.Error("ref PATCH with force, want a fast forward only")
	}
	refusal := "Update is not a fast forward"
	if hook := f.beforeRefUpdate; hook != nil {
		refusal = "Reference cannot be updated"
		f.beforeRefUpdate = nil
		hook(f)
	}
	if f.tip == "" {
		reply(w, http.StatusUnprocessableEntity, message("Reference does not exist"))
		return
	}
	if _, ok := f.commits[body.SHA]; !ok {
		reply(w, http.StatusUnprocessableEntity, message("Object does not exist"))
		return
	}
	for c := body.SHA; c != ""; c = f.commits[c].parent {
		if c == f.tip {
			f.tip = body.SHA
			reply(w, http.StatusOK, map[string]any{"ref": "refs/heads/main", "object": map[string]string{"sha": f.tip}})
			return
		}
	}
	f.fastForwardRefusals++
	reply(w, http.StatusUnprocessableEntity, map[string]string{"message": refusal, "documentation_url": "https://docs.github.com/rest/git/refs#update-a-reference"})
}

func wrapBase64(content string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(content))
	var b strings.Builder
	for len(enc) > 60 {
		b.WriteString(enc[:60] + "\n")
		enc = enc[60:]
	}
	b.WriteString(enc + "\n")
	return b.String()
}

func (f *fakeGitHub) getContents(w http.ResponseWriter, path, ref string) {
	c, ok := f.commits[ref]
	if !ok {
		reply(w, http.StatusNotFound, message("No commit found for the ref "+ref))
		return
	}
	content, ok := follow(f.trees[c.tree], path)
	if !ok {
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	}
	reply(w, http.StatusOK, map[string]string{"type": "file", "encoding": "base64", "path": path, "content": wrapBase64(content)})
}

func (f *fakeGitHub) getCommit(w http.ResponseWriter, sha string) {
	c, ok := f.commits[sha]
	if !ok {
		reply(w, http.StatusUnprocessableEntity, message("No commit found for SHA: "+sha))
		return
	}
	before := map[string]string{}
	if c.parent != "" {
		before = f.trees[f.commits[c.parent].tree]
	}
	after := f.trees[c.tree]
	held := func(files map[string]string, path string) []byte {
		if content, ok := files[path]; ok {
			return []byte(strings.TrimPrefix(content, linkTo("")))
		}
		return nil
	}
	either := maps.Clone(before)
	maps.Copy(either, after)
	files := []map[string]any{}
	for p := range either {
		was, is := held(before, p), held(after, p)
		if (was == nil) != (is == nil) || string(was) != string(is) {
			files = append(files, gitopstest.CommitFile(p, was, is))
		}
	}
	reply(w, http.StatusOK, map[string]any{"sha": sha, "parents": parentsOf(c), "files": files})
}

// landSiblings lands n commits of another block's file and returns the last.
func (f *fakeGitHub) landSiblings(n int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range n {
		f.landLocked(map[string]string{apiPath: fmt.Sprintf("replicas: %d\n", i)}, "sibling")
	}
	return f.tip
}

// fork stores a commit of another block's file on parent and leaves main where it is.
func (f *fakeGitHub) fork(parent string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.storeCommitLocked(parent, f.storeTreeLocked(map[string]string{apiPath: "forked"}), "fork")
}

// newestChanging lists the newest commit from sha back that changed path, as a page of one does.
func (f *fakeGitHub) newestChanging(w http.ResponseWriter, sha, path string) {
	if _, ok := f.commits[sha]; !ok || path == "" {
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	}
	for ; sha != ""; sha = f.commits[sha].parent {
		now, held := f.trees[f.commits[sha].tree][path]
		before, had := f.trees[f.commits[f.commits[sha].parent].tree][path]
		if now != before || held != had {
			reply(w, http.StatusOK, []map[string]string{{"sha": sha}})
			return
		}
	}
	reply(w, http.StatusOK, []map[string]string{})
}

func (f *fakeGitHub) compare(w http.ResponseWriter, base, head string) {
	_, knowsBase := f.commits[base]
	_, knowsHead := f.commits[head]
	status := "diverged"
	switch {
	case !knowsBase || !knowsHead:
		reply(w, http.StatusNotFound, message("Not Found"))
		return
	case base == head:
		status = "identical"
	case f.reaches(head, base):
		status = "ahead"
	case f.reaches(base, head):
		status = "behind"
	}
	reply(w, http.StatusOK, map[string]string{"status": status})
}

func (f *fakeGitHub) reaches(from, ancestor string) bool {
	for from != "" && from != ancestor {
		from = f.commits[from].parent
	}
	return from == ancestor
}
