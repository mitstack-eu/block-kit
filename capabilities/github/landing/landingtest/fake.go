// Package landingtest is an in-memory fake of the GitHub REST and GraphQL routes the landing, ghapi and upstream packages call, holding one repository's main, branches, pull requests, checks and releases.
package landingtest

import (
	"cmp"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Request is one call the fake received, with the Authorization header it carried.
type Request struct {
	Method, Path, Authorization string
	// Query is true of a GraphQL call that changes nothing, which GitHub takes as a POST too.
	Query bool
}

// Pull is a pull request as the fake holds it.
type Pull struct {
	Number              int
	Branch, Title, Body string
	Open, Merged        bool
	MergedRevision      string
}

type review struct {
	user, state string
	outside     bool
}

type commit struct {
	tree   map[string]string
	treeID string
	parent string
	at     time.Time
}

// Fake serves one repository, whose owner the installation covers whole unless CoverSelectedRepositories says otherwise.
type Fake struct {
	*httptest.Server
	Repo string

	mu       sync.Mutex
	commits  map[string]commit
	messages map[string]string
	trees    map[string]map[string]string
	// blobs holds each blob's content by its SHA, whether uploaded or held in a stored tree.
	blobs map[string]string
	// blobIDs holds the blob ID of each content the fake was asked about, so it hashes a content once.
	blobIDs   map[string]string
	refs      map[string]string
	pulls     []*Pull
	required  []string
	ruled     []string
	approvals int
	// ruledApprovals is the approving reviews a ruleset requires, which the branch's protection does not list.
	ruledApprovals int
	reviews        map[int][]review
	checks         map[string]string
	running        map[string]string
	// runs numbers each check's latest run, so a report on a check starts a new run with its own URL.
	runs    map[string]int
	lastRun int
	// pages is what every html_url the fake answers starts with.
	pages     string
	statuses  []any
	selection string
	deleted   bool
	answers   map[string]int
	noStatus  bool
	requests  []Request
	before    func(method, path string) error
	// arrived is what held read when the request now answered arrived, before BeforeWrite's hook or another request could change it.
	arrived string
	// private and renamed are what the repository answer reports, as MakePrivate and RenameTo set them.
	private bool
	renamed string
	// limitedUntil is when the rate limit LimitRateUntil set ends.
	limitedUntil time.Time
	// onCommit holds the runs ReportCheckOn and RunCheckOn reported on one commit alone, by commit and check.
	onCommit map[string]map[string]commitRun
	// releases holds the published releases newest first, and assets each release file by its ID, which lastAsset numbers so a removed file's ID is never reused.
	releases      []publishedRelease
	assets        map[int64][]byte
	lastAsset     int64
	actionsAccess string
	// once holds the statuses AnswerNext set, each spent by the one request it answers.
	once  map[string]int
	queue mergeQueue
	// secondPulls is true once AcceptSecondPulls allows two open pull requests from one branch.
	secondPulls bool
	// secondRefs is true once AcceptSecondRefs lets the second create of a branch move it.
	secondRefs bool
}

// Release is a release as Publish publishes it, with each file attached to it by name.
type Release struct {
	Tag               string
	Draft, Prerelease bool
	Assets            map[string][]byte
}

type publishedRelease struct {
	Release
	ids map[string]int64
}

type commitRun struct {
	status, conclusion string
	run                int
}

func New(t testing.TB, repo string) *Fake {
	f := &Fake{
		Repo:      repo,
		commits:   map[string]commit{},
		messages:  map[string]string{},
		trees:     map[string]map[string]string{},
		blobs:     map[string]string{},
		blobIDs:   map[string]string{},
		refs:      map[string]string{},
		checks:    map[string]string{},
		running:   map[string]string{},
		runs:      map[string]int{},
		pages:     "https://github.com",
		selection: "all",
		answers:   map[string]int{},
		once:      map[string]int{},
		onCommit:  map[string]map[string]commitRun{},
		assets:    map[int64][]byte{},
		// GitHub lets no other repository call a private repository's workflows until its owner allows it.
		actionsAccess: "none",
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

// Seed commits files straight onto main, as the app or an earlier landing did.
func (f *Fake) Seed(files map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tree := maps.Clone(f.commits[f.refs["heads/main"]].tree)
	if tree == nil {
		tree = map[string]string{}
	}
	maps.Copy(tree, files)
	f.refs["heads/main"] = f.commit(f.storeTree(tree), f.refs["heads/main"])
}

// Remove commits main without paths, as another writer deleting them does.
func (f *Fake) Remove(paths ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tree := maps.Clone(f.commits[f.refs["heads/main"]].tree)
	for _, p := range paths {
		delete(tree, p)
	}
	f.refs["heads/main"] = f.commit(f.storeTree(tree), f.refs["heads/main"])
}

// Head returns the commit main points at, "" before the first Seed.
func (f *Fake) Head() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refs["heads/main"]
}

// CommittedAt is when the fake made commit sha, which its commit answer gives as the committer's date.
func (f *Fake) CommittedAt(sha string) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commits[sha].at
}

// BeforeWrite runs hook ahead of each request but a GET or a GraphQL query, outside the fake's lock so it may change
// main, and answers 422 to a request it returns an error for.
func (f *Fake) BeforeWrite(hook func(method, path string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before = hook
}

// Edit changes one file on main, as the app does after a landing.
func (f *Fake) Edit(path, content string) { f.Seed(map[string]string{path: content}) }

// Branch creates a branch at main's head.
func (f *Fake) Branch(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs["heads/"+name] = f.refs["heads/main"]
}

// Main returns every file main carries.
func (f *Fake) Main() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.commits[f.refs["heads/main"]].tree)
}

// Message returns the message of the commit branch points at.
func (f *Fake) Message(branch string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.messages[f.refs["heads/"+branch]]
}

// Branches lists every branch but main.
func (f *Fake) Branches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for ref := range f.refs {
		if name, ok := strings.CutPrefix(ref, "heads/"); ok && name != "main" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// ClosePull closes pull request number unmerged, as a person on GitHub can.
func (f *Fake) ClosePull(number int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pulls[number-1].Open = false
}

// AcceptSecondPulls opens a second pull request from a branch that has one open, as GitHub may for two callers at the same moment.
func (f *Fake) AcceptSecondPulls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secondPulls = true
}

// AcceptSecondRefs answers the second create of any branch but main as a success that moves it, as GitHub may for two callers at the same moment.
func (f *Fake) AcceptSecondRefs() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secondRefs = true
}

func (f *Fake) Pulls() []Pull {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Pull, 0, len(f.pulls))
	for _, p := range f.pulls {
		out = append(out, *p)
	}
	return out
}

// RequireCheck protects main: no ref update moves it, and a pull request merges only once the check reports success.
func (f *Fake) RequireCheck(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.required = append(f.required, name)
}

// RequireReviews makes main's protection require n approving reviews, which holds back the merge of a pull request until they stand.
func (f *Fake) RequireReviews(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approvals = n
}

// RequireReviewsByRuleset makes a ruleset require n approving reviews on main, which the branch's protection does not list.
func (f *Fake) RequireReviewsByRuleset(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ruledApprovals = n
}

// Review records the review of pull request number by user, a person with write access or an App whose name ends in [bot], in state, such as APPROVED, CHANGES_REQUESTED or COMMENTED.
func (f *Fake) Review(number int, user, state string) {
	f.review(number, review{user: user, state: state})
}

// ReviewFromOutside records the review of a user without write access, which GitHub shows and which neither allows nor blocks a merge.
func (f *Fake) ReviewFromOutside(number int, user, state string) {
	f.review(number, review{user: user, state: state, outside: true})
}

func (f *Fake) review(number int, r review) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reviews == nil {
		f.reviews = map[int][]review{}
	}
	f.reviews[number] = append(f.reviews[number], r)
}

// RequireCheckByRuleset makes a ruleset require the check on main, which the branch's protection does not list.
func (f *Fake) RequireCheckByRuleset(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ruled = append(f.ruled, name)
}

// ReportCheck reports the check with conclusion on every commit, in a new run.
func (f *Fake) ReportCheck(name, conclusion string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks[name] = conclusion
	delete(f.running, name)
	f.lastRun++
	f.runs[name] = f.lastRun
}

// RunCheck reports the check on every commit as status, queued or in_progress, with no conclusion yet, in a new run.
func (f *Fake) RunCheck(name, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[name] = status
	delete(f.checks, name)
	f.lastRun++
	f.runs[name] = f.lastRun
}

// ReportCheckOn reports the check with conclusion on commit alone, in a new run, as a project's own CI does.
func (f *Fake) ReportCheckOn(commit, name, conclusion string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runOn(commit, name, commitRun{status: "completed", conclusion: conclusion})
}

// RunCheckOn reports the check on commit alone as status, queued or in_progress, with no conclusion yet, in a new run.
func (f *Fake) RunCheckOn(commit, name, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runOn(commit, name, commitRun{status: status})
}

func (f *Fake) runOn(commit, name string, run commitRun) {
	if f.onCommit[commit] == nil {
		f.onCommit[commit] = map[string]commitRun{}
	}
	f.lastRun++
	run.run = f.lastRun
	f.onCommit[commit][name] = run
}

// Publish publishes rel as the newest release, tagging the commit main points at with rel.Tag.
func (f *Fake) Publish(rel Release) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs["tags/"+rel.Tag] = f.refs["heads/main"]
	rel.Assets = maps.Clone(rel.Assets)
	published := publishedRelease{Release: rel, ids: map[string]int64{}}
	for _, name := range slices.Sorted(maps.Keys(rel.Assets)) {
		f.lastAsset++
		f.assets[f.lastAsset] = rel.Assets[name]
		published.ids[name] = f.lastAsset
	}
	f.releases = slices.Insert(f.releases, 0, published)
}

// Unpublish deletes the release of tag and its files and leaves the tag, as deleting a release on GitHub does.
func (f *Fake) Unpublish(tag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = slices.DeleteFunc(f.releases, func(rel publishedRelease) bool {
		if rel.Tag != tag {
			return false
		}
		for _, id := range rel.ids {
			delete(f.assets, id)
		}
		return true
	})
}

// AllowActionsFrom sets which repositories outside this one may call its workflows and actions, as its owner does in the repository's settings.
func (f *Fake) AllowActionsFrom(level string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actionsAccess = level
}

// ActionsAccess is the level AllowActionsFrom or a block's PUT last set.
func (f *Fake) ActionsAccess() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actionsAccess
}

// MakePrivate makes the repository answer that it is private.
func (f *Fake) MakePrivate() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.private = true
}

// RenameTo makes the repository answer fullName as its name, as GitHub does for a repository renamed or moved while its old name redirects.
func (f *Fake) RenameTo(fullName string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renamed = fullName
}

// LimitRateUntil answers every call 403 with no requests left and until as the reset, as GitHub does for a spent rate limit, until that time passes.
func (f *Fake) LimitRateUntil(until time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limitedUntil = until
}

// RunURL is the html_url of the check's latest run, the page a reader opens to see its result.
func (f *Fake) RunURL(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runURL(name)
}

func (f *Fake) runURL(name string) string {
	return fmt.Sprintf("%s/%s/runs/%d", f.pages, f.Repo, f.runs[name])
}

// PullURL is the html_url of pull request number, the page a reader opens to see it.
func (f *Fake) PullURL(number int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pullURL(number)
}

func (f *Fake) pullURL(number int) string {
	return fmt.Sprintf("%s/%s/pull/%d", f.pages, f.Repo, number)
}

// ServePagesUnder makes every html_url the fake answers start with base, as a GitHub served on a host of its own does.
func (f *Fake) ServePagesUnder(base string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = base
}

// DeleteRepository makes every route under the repository answer 404, as GitHub does for a deleted repository.
func (f *Fake) DeleteRepository() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = true
}

// Deleted reports whether DeleteRepository was called, as a block deleting the repository whole does.
func (f *Fake) Deleted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleted
}

// CoverSelectedRepositories makes the installation listing answer repository_selection "selected", as a token minted for chosen repositories does.
func (f *Fake) CoverSelectedRepositories() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.selection = "selected"
}

// ReportStatus reports a commit status for context on every commit, in state with targetURL, as a CI that posts statuses rather than check runs does.
func (f *Fake) ReportStatus(context, state, targetURL string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, map[string]any{"context": context, "state": state, "target_url": targetURL})
}

// RefuseCommitStatus makes every commit-status read answer 403 naming the statuses=read permission, as an installation without that permission is answered.
func (f *Fake) RefuseCommitStatus() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noStatus = true
}

// Answer makes every method request to path, its query left out, answer status with no body.
func (f *Fake) Answer(method, path string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[method+" "+path] = status
}

// AnswerNext makes the next method request to path, its query left out, answer status with no body, and later ones as before, as a repository GitHub loses for one read does.
func (f *Fake) AnswerNext(method, path string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.once[method+" "+path] = status
}

func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// Writes lists every request but a GET, a HEAD or a GraphQL query.
func (f *Fake) Writes() []Request {
	var out []Request
	for _, r := range f.Requests() {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !r.Query {
			out = append(out, r)
		}
	}
	return out
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	query := r.URL.Path == "/graphql" && !strings.HasPrefix(str(body["query"]), "mutation")
	f.mu.Lock()
	before, arrived := f.before, f.held(r.URL.Path)
	f.mu.Unlock()
	if before != nil && r.Method != http.MethodGet && !query {
		if err := before(r.Method, r.URL.Path); err != nil {
			reply(w, http.StatusUnprocessableEntity, map[string]any{"message": err.Error()})
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, Request{Method: r.Method, Path: r.URL.RequestURI(), Authorization: r.Header.Get("Authorization"), Query: query})
	if time.Now().Before(f.limitedUntil) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(f.limitedUntil.Unix(), 10))
		reply(w, http.StatusForbidden, map[string]any{"message": "API rate limit exceeded for installation."})
		return
	}
	if status, ok := f.once[r.Method+" "+r.URL.Path]; ok {
		delete(f.once, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
		return
	}
	if status, ok := f.answers[r.Method+" "+r.URL.Path]; ok {
		w.WriteHeader(status)
		return
	}
	if f.noStatus && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/status") {
		w.Header().Set("X-Accepted-GitHub-Permissions", "statuses=read")
		reply(w, http.StatusForbidden, map[string]any{"message": "Resource not accessible by integration"})
		return
	}
	if r.URL.Path == "/installation/repositories" {
		owner, _, _ := strings.Cut(f.Repo, "/")
		reply(w, http.StatusOK, map[string]any{"repository_selection": f.selection, "repositories": []any{map[string]any{"owner": map[string]any{"login": owner}}}})
		return
	}
	if r.URL.Path == "/graphql" {
		reply(w, http.StatusOK, f.graph(query, body))
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/repos/"+f.Repo)
	if !ok || f.deleted {
		reply(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		return
	}
	f.arrived = arrived
	status, out := f.route(r.Method, rest, r, body)
	reply(w, status, out)
}

// held is the commit the ref of path points at, or "open" for an open pull request, and empty for any other path.
func (f *Fake) held(path string) string {
	rest := strings.TrimPrefix(path, "/repos/"+f.Repo)
	if ref, ok := strings.CutPrefix(rest, "/git/refs/"); ok {
		return f.refs[ref]
	}
	if p := f.pull(strings.TrimPrefix(rest, "/pulls/")); p != nil && p.Open {
		return "open"
	}
	return ""
}

// pull is the pull request of number, nil when there is none.
func (f *Fake) pull(number string) *Pull {
	n, _ := strconv.Atoi(number)
	if n < 1 || n > len(f.pulls) {
		return nil
	}
	return f.pulls[n-1]
}

func (f *Fake) route(method, rest string, r *http.Request, body map[string]any) (int, any) {
	switch {
	case method == http.MethodGet && rest == "":
		return http.StatusOK, map[string]any{"node_id": repositoryID, "full_name": cmp.Or(f.renamed, f.Repo), "private": f.private, "default_branch": "main"}
	case method == http.MethodGet && rest == "/commits":
		return f.listCommits(r.URL.Query().Get("sha"), r.URL.Query().Get("per_page"), r.URL.Query().Get("path"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/git/ref/"):
		return f.readRef(strings.TrimPrefix(rest, "/git/ref/"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/git/matching-refs/"):
		return f.matchingRefs(strings.TrimPrefix(rest, "/git/matching-refs/"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/git/commits/"):
		return f.readCommit(strings.TrimPrefix(rest, "/git/commits/"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/git/trees/"):
		return f.listTree(strings.TrimPrefix(rest, "/git/trees/"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/contents/"):
		return f.readContents(strings.TrimPrefix(rest, "/contents/"), r.URL.Query().Get("ref"))
	case method == http.MethodPost && rest == "/git/blobs":
		return f.createBlob(body)
	case method == http.MethodPost && rest == "/git/trees":
		return f.createTree(body)
	case method == http.MethodPost && rest == "/git/commits":
		return f.createCommit(body)
	case method == http.MethodPost && rest == "/git/refs":
		return f.createRef(body)
	case method == http.MethodPatch && strings.HasPrefix(rest, "/git/refs/"):
		return f.updateRef(strings.TrimPrefix(rest, "/git/refs/"), body)
	case method == http.MethodDelete && strings.HasPrefix(rest, "/git/refs/"):
		return f.deleteRef(strings.TrimPrefix(rest, "/git/refs/"))
	case method == http.MethodGet && rest == "/pulls":
		return f.listPulls(r.URL.Query().Get("head"), r.URL.Query().Get("state"))
	case method == http.MethodPost && rest == "/pulls":
		return f.openPull(body)
	case method == http.MethodPut && strings.HasPrefix(rest, "/pulls/") && strings.HasSuffix(rest, "/merge"):
		return f.mergePull(strings.TrimSuffix(strings.TrimPrefix(rest, "/pulls/"), "/merge"), body)
	case method == http.MethodPatch && strings.HasPrefix(rest, "/pulls/"):
		return f.updatePull(strings.TrimPrefix(rest, "/pulls/"), body)
	case method == http.MethodGet && strings.HasPrefix(rest, "/pulls/") && !strings.Contains(strings.TrimPrefix(rest, "/pulls/"), "/"):
		return f.readPull(strings.TrimPrefix(rest, "/pulls/"))
	case method == http.MethodGet && rest == "/branches/main":
		return f.readBranch()
	case method == http.MethodGet && rest == "/branches/main/protection":
		return f.readProtection()
	case method == http.MethodGet && strings.HasPrefix(rest, "/pulls/") && strings.HasSuffix(rest, "/reviews"):
		return f.readReviews(strings.TrimSuffix(strings.TrimPrefix(rest, "/pulls/"), "/reviews"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/collaborators/") && strings.HasSuffix(rest, "/permission"):
		return f.readPermission(strings.TrimSuffix(strings.TrimPrefix(rest, "/collaborators/"), "/permission"))
	case method == http.MethodGet && rest == "/rules/branches/main":
		return f.readRules()
	case method == http.MethodGet && strings.HasPrefix(rest, "/commits/") && strings.HasSuffix(rest, "/check-runs"):
		return f.checkRuns(strings.TrimSuffix(strings.TrimPrefix(rest, "/commits/"), "/check-runs"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/commits/") && strings.HasSuffix(rest, "/status"):
		return http.StatusOK, map[string]any{"state": "pending", "statuses": append([]any{}, f.statuses...)}
	case method == http.MethodGet && strings.HasPrefix(rest, "/commits/") && !strings.Contains(strings.TrimPrefix(rest, "/commits/"), "/"):
		return f.resolveCommit(strings.TrimPrefix(rest, "/commits/"))
	case method == http.MethodGet && rest == "/releases":
		return f.listReleases(r.URL.Query().Get("per_page"))
	case method == http.MethodGet && strings.HasPrefix(rest, "/releases/assets/"):
		return f.readAsset(strings.TrimPrefix(rest, "/releases/assets/"), r.Header.Get("Accept"))
	case method == http.MethodGet && rest == "/actions/permissions/access":
		return http.StatusOK, map[string]any{"access_level": f.actionsAccess}
	case method == http.MethodPut && rest == "/actions/permissions/access":
		f.actionsAccess = str(body["access_level"])
		return http.StatusNoContent, nil
	}
	return http.StatusTeapot, map[string]any{"message": "landingtest serves no " + method + " " + rest}
}

// resolveCommit answers the commit a tag, a branch or a commit ID names, with its parent and the first 3000 files it touched, and 422 for a ref naming none, as GitHub does.
func (f *Fake) resolveCommit(ref string) (int, any) {
	sha := cmp.Or(f.refs["tags/"+ref], f.refs["heads/"+ref])
	if _, known := f.commits[ref]; sha == "" && known {
		sha = ref
	}
	if sha == "" {
		return http.StatusUnprocessableEntity, map[string]any{"message": "No commit found for SHA: " + ref}
	}
	c := f.commits[sha]
	before := f.commits[c.parent].tree
	parents, files := []any{}, []any{}
	if c.parent != "" {
		parents = append(parents, map[string]any{"sha": c.parent})
	}
	for _, path := range slices.Sorted(maps.Keys(c.tree)) {
		if was, ok := before[path]; !ok || was != c.tree[path] {
			files = append(files, map[string]any{"filename": path})
		}
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if _, ok := c.tree[path]; !ok {
			files = append(files, map[string]any{"filename": path})
		}
	}
	return http.StatusOK, map[string]any{"sha": sha, "parents": parents, "files": files[:min(3000, len(files))]}
}

// listReleases lists per_page releases newest first, 30 when the query names no number and at most 100, as GitHub does.
func (f *Fake) listReleases(perPage string) (int, any) {
	n, err := strconv.Atoi(perPage)
	if err != nil || n < 1 {
		n = 30
	}
	n = min(n, 100)
	out := []any{}
	for _, rel := range f.releases[:min(n, len(f.releases))] {
		files := []any{}
		for _, name := range slices.Sorted(maps.Keys(rel.Assets)) {
			files = append(files, map[string]any{"id": rel.ids[name], "name": name, "size": len(rel.Assets[name])})
		}
		out = append(out, map[string]any{"tag_name": rel.Tag, "draft": rel.Draft, "prerelease": rel.Prerelease, "assets": files})
	}
	return http.StatusOK, out
}

// readAsset answers a release file's bytes to an Accept of application/octet-stream and its description to any other, as GitHub does.
func (f *Fake) readAsset(id, accept string) (int, any) {
	n, _ := strconv.ParseInt(id, 10, 64)
	data, ok := f.assets[n]
	switch {
	case !ok:
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	case accept == "application/octet-stream":
		return http.StatusOK, data
	}
	return http.StatusOK, map[string]any{"id": n, "size": len(data)}
}

func (f *Fake) readRef(ref string) (int, any) {
	sha, ok := f.refs[ref]
	if !ok {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	return http.StatusOK, refBody(ref, sha)
}

func (f *Fake) matchingRefs(prefix string) (int, any) {
	out := []any{}
	for _, ref := range slices.Sorted(maps.Keys(f.refs)) {
		if strings.HasPrefix(ref, prefix) {
			out = append(out, refBody(ref, f.refs[ref]))
		}
	}
	return http.StatusOK, out
}

func (f *Fake) readCommit(sha string) (int, any) {
	c, ok := f.commits[sha]
	if !ok {
		return http.StatusNotFound, map[string]any{"message": "No commit found for SHA: " + sha}
	}
	parents := []any{}
	if c.parent != "" {
		parents = append(parents, map[string]any{"sha": c.parent})
	}
	return http.StatusOK, map[string]any{"sha": sha, "tree": map[string]any{"sha": c.treeID}, "parents": parents,
		"message": f.messages[sha], "committer": map[string]any{"date": c.at.Format(time.RFC3339)}}
}

// listTree lists a tree's every file, as GitHub's recursive listing does, holding no directory entry.
func (f *Fake) listTree(id string) (int, any) {
	tree, ok := f.trees[id]
	if !ok {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	entries := []any{}
	for _, path := range slices.Sorted(maps.Keys(tree)) {
		entries = append(entries, map[string]any{"path": path, "mode": "100644", "type": "blob", "sha": f.blobID(tree[path])})
	}
	return http.StatusOK, map[string]any{"sha": id, "truncated": false, "tree": entries}
}

func (f *Fake) readContents(path, ref string) (int, any) {
	content, ok := f.commits[ref].tree[path]
	if !ok {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	return http.StatusOK, map[string]any{"type": "file", "encoding": "base64", "path": path, "sha": f.blobID(content), "content": base64.StdEncoding.EncodeToString([]byte(content))}
}

func (f *Fake) createTree(body map[string]any) (int, any) {
	tree := maps.Clone(f.trees[str(body["base_tree"])])
	if tree == nil {
		tree = map[string]string{}
	}
	entries, _ := body["tree"].([]any)
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		content, has := entry["content"].(string)
		sha, named := entry["sha"].(string)
		stored, known := f.blobs[sha]
		switch {
		case has:
			tree[str(entry["path"])] = content
		case !named:
			delete(tree, str(entry["path"]))
		case !known:
			return http.StatusUnprocessableEntity, map[string]any{"message": "GitRPC::BadObjectState", "status": "422"}
		default:
			tree[str(entry["path"])] = stored
		}
	}
	return http.StatusCreated, map[string]any{"sha": f.storeTree(tree)}
}

// createBlob stores a blob's content, sent base64-encoded or as UTF-8 text, and answers its SHA, as GitHub does.
func (f *Fake) createBlob(body map[string]any) (int, any) {
	content := str(body["content"])
	if str(body["encoding"]) == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			return http.StatusUnprocessableEntity, map[string]any{"message": "Invalid Base64 content", "status": "422"}
		}
		content = string(decoded)
	}
	sha := f.blobID(content)
	f.blobs[sha] = content
	return http.StatusCreated, map[string]any{"sha": sha, "url": "https://api.github.com/repos/" + f.Repo + "/git/blobs/" + sha}
}

func (f *Fake) createCommit(body map[string]any) (int, any) {
	parents, _ := body["parents"].([]any)
	parent := ""
	if len(parents) > 0 {
		parent = str(parents[0])
	}
	sha := f.commit(str(body["tree"]), parent)
	f.messages[sha] = str(body["message"])
	return http.StatusCreated, map[string]any{"sha": sha}
}

func (f *Fake) createRef(body map[string]any) (int, any) {
	ref := strings.TrimPrefix(str(body["ref"]), "refs/")
	if _, ok := f.refs[ref]; ok && f.secondRefs && ref != "heads/main" {
		_, moved := f.updateRef(ref, map[string]any{"sha": body["sha"], "force": true})
		return http.StatusCreated, moved
	} else if ok {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Reference already exists"}
	}
	if ref == "heads/main" && f.protected() {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Protected branch update failed"}
	}
	f.refs[ref] = str(body["sha"])
	return http.StatusCreated, refBody(ref, f.refs[ref])
}

// updateRef gives a push that loses to another the message GitHub gives, which differs when the ref moved while this request was under way.
func (f *Fake) updateRef(ref string, body map[string]any) (int, any) {
	current, ok := f.refs[ref]
	if !ok {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Reference does not exist"}
	}
	if ref == "heads/main" && f.protected() {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Protected branch update failed for refs/heads/main."}
	}
	next := str(body["sha"])
	if force, _ := body["force"].(bool); !force && f.commits[next].parent != current {
		if f.arrived != current {
			return http.StatusUnprocessableEntity, map[string]any{"message": "Reference cannot be updated", "documentation_url": "https://docs.github.com/rest/git/refs#update-a-reference", "status": "422"}
		}
		return http.StatusUnprocessableEntity, map[string]any{"message": "Update is not a fast forward"}
	}
	f.refs[ref] = next
	f.pushed(strings.TrimPrefix(ref, "heads/"))
	return http.StatusOK, refBody(ref, next)
}

func (f *Fake) deleteRef(ref string) (int, any) {
	if _, ok := f.refs[ref]; !ok {
		return http.StatusNotFound, map[string]any{"message": "Reference does not exist", "documentation_url": "https://docs.github.com/rest/git/refs#delete-a-reference", "status": "404"}
	}
	if ref == "heads/main" {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Reference does not exist"}
	}
	delete(f.refs, ref)
	for _, p := range f.pulls {
		if "heads/"+p.Branch == ref {
			p.Open = false
		}
	}
	return http.StatusNoContent, nil
}

func (f *Fake) listPulls(head, state string) (int, any) {
	_, branch, _ := strings.Cut(head, ":")
	out := []any{}
	for _, p := range f.pulls {
		if p.Branch == branch && (state != "open" || p.Open) {
			out = append(out, f.pullBody(p))
		}
	}
	return http.StatusOK, out
}

func (f *Fake) openPull(body map[string]any) (int, any) {
	branch := str(body["head"])
	if _, ok := f.refs["heads/"+branch]; !ok || str(body["base"]) != "main" {
		return http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed"}
	}
	if !f.secondPulls && slices.ContainsFunc(f.pulls, func(p *Pull) bool { return p.Open && p.Branch == branch }) {
		owner, _, _ := strings.Cut(f.Repo, "/")
		return http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed",
			"errors": []any{map[string]any{"resource": "PullRequest", "code": "custom", "message": "A pull request already exists for " + owner + ":" + branch + "."}}}
	}
	p := &Pull{Number: len(f.pulls) + 1, Branch: branch, Title: str(body["title"]), Body: str(body["body"]), Open: true}
	f.pulls = append(f.pulls, p)
	return http.StatusCreated, f.pullBody(p)
}

// squashMessage is the commit_title and commit_message a merge sends, each defaulting to the pull request's title and body, as GitHub does for a repository that squashes with the pull request's title and description.
func squashMessage(p *Pull, body map[string]any) string {
	title, message := str(body["commit_title"]), p.Body
	if title == "" {
		title = fmt.Sprintf("%s (#%d)", p.Title, p.Number)
	}
	if m, ok := body["commit_message"]; ok {
		message = str(m)
	}
	if message == "" {
		return title
	}
	return title + "\n\n" + message
}

func (f *Fake) mergePull(number string, body map[string]any) (int, any) {
	n, _ := strconv.Atoi(number)
	if n < 1 || n > len(f.pulls) {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	p := f.pulls[n-1]
	if !p.Open {
		return http.StatusMethodNotAllowed, map[string]any{"message": "Pull Request is not mergeable"}
	}
	head := f.refs["heads/"+p.Branch]
	if sha := str(body["sha"]); sha != "" && sha != head {
		return http.StatusConflict, map[string]any{"message": "Head branch was modified. Review and try the merge again."}
	}
	unmet := f.unmet(n)
	if unmet == "" && f.queue.method != "" {
		unmet = "Changes must be made through the merge queue"
	}
	if unmet == "" && !f.land(p, squashMessage(p, body)) {
		unmet = "Pull Request is not mergeable"
	}
	if unmet != "" {
		return http.StatusMethodNotAllowed, map[string]any{"message": unmet}
	}
	return http.StatusOK, map[string]any{"sha": p.MergedRevision, "merged": true, "message": "Pull Request successfully merged"}
}

// unmet is the check or review main requires that pull request n lacks, empty when it has them all.
func (f *Fake) unmet(n int) string {
	for _, check := range append(slices.Clone(f.required), f.ruled...) {
		if !passing(f.checks[check]) {
			return fmt.Sprintf("Required status check %q is expected.", check)
		}
	}
	if !f.reviewed(n) {
		return fmt.Sprintf("At least %d approving review is required by reviewers with write access.", f.approvals)
	}
	return ""
}

// land squashes p onto main under message, answering false for one that conflicts with main.
func (f *Fake) land(p *Pull, message string) bool {
	tree, ok := f.squash(f.refs["heads/"+p.Branch])
	if !ok {
		return false
	}
	merged := f.commit(f.storeTree(tree), f.refs["heads/main"])
	f.messages[merged] = message
	f.refs["heads/main"] = merged
	p.Open, p.Merged, p.MergedRevision = false, true, merged
	return true
}

func (f *Fake) readPull(number string) (int, any) {
	p := f.pull(number)
	if p == nil {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	return http.StatusOK, f.pullBody(p)
}

// updatePull mirrors GitHub's update route, which closes a pull request unmerged or replaces its description, and refuses a close that another request finishes first.
func (f *Fake) updatePull(number string, body map[string]any) (int, any) {
	p := f.pull(number)
	if p == nil {
		return http.StatusNotFound, map[string]any{"message": "Not Found"}
	}
	if str(body["state"]) == "closed" && !p.Merged {
		if f.arrived == "open" && !p.Open {
			return http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed", "documentation_url": "https://docs.github.com/rest/pulls/pulls#update-a-pull-request", "status": "422",
				"errors": []any{map[string]any{"resource": "PullRequest", "code": "custom", "message": "This issue was closed by another request. Reload it and try again."}}}
		}
		p.Open = false
	}
	if description, ok := body["body"].(string); ok {
		p.Body = description
	}
	return http.StatusOK, f.pullBody(p)
}

// squash applies onto main what head changed since it left main, refusing a path both changed differently, though GitHub also merges two edits of one file that do not touch.
func (f *Fake) squash(head string) (map[string]string, bool) {
	main := f.refs["heads/main"]
	base, theirs := f.commits[f.mergeBase(head, main)].tree, f.commits[head].tree
	ours := f.commits[main].tree
	tree := maps.Clone(ours)
	paths := maps.Clone(base)
	maps.Copy(paths, theirs)
	for path := range paths {
		was, held := base[path]
		content, kept := theirs[path]
		onMain, stands := ours[path]
		switch {
		case kept == held && content == was, kept == stands && content == onMain:
		case stands != held || onMain != was:
			return nil, false
		case kept:
			tree[path] = content
		default:
			delete(tree, path)
		}
	}
	return tree, true
}

// mergeBase is the newest commit both a and b descend from, or are, and "" for two without one.
func (f *Fake) mergeBase(a, b string) string {
	reached := map[string]bool{}
	for sha := b; sha != ""; sha = f.commits[sha].parent {
		reached[sha] = true
	}
	for a != "" && !reached[a] {
		a = f.commits[a].parent
	}
	return a
}

func (f *Fake) readBranch() (int, any) {
	checks := []any{}
	for _, c := range f.required {
		checks = append(checks, map[string]any{"context": c, "app_id": nil})
	}
	enabled := len(f.required) > 0 || f.approvals > 0
	protection := map[string]any{"enabled": enabled, "required_status_checks": map[string]any{"enforcement_level": "everyone", "contexts": slices.Clone(f.required), "checks": checks}}
	return http.StatusOK, map[string]any{"name": "main", "protected": enabled || len(f.ruled) > 0 || f.ruledApprovals > 0, "protection": protection}
}

func (f *Fake) readProtection() (int, any) {
	if f.approvals == 0 {
		return http.StatusNotFound, map[string]any{"message": "Branch not protected"}
	}
	return http.StatusOK, map[string]any{"required_pull_request_reviews": map[string]any{"required_approving_review_count": f.approvals}}
}

func (f *Fake) readReviews(number string) (int, any) {
	n, _ := strconv.Atoi(number)
	out := []any{}
	for _, r := range f.reviews[n] {
		kind := "User"
		if isApp(r.user) {
			kind = "Bot"
		}
		out = append(out, map[string]any{"state": r.state, "user": map[string]any{"login": r.user, "type": kind}})
	}
	return http.StatusOK, out
}

func isApp(user string) bool { return strings.HasSuffix(user, "[bot]") }

// readPermission answers admin for the repository's owner and write for any other reviewer, unless the review came from outside or from an App, for which GitHub answers none.
func (f *Fake) readPermission(user string) (int, any) {
	if owner, _, _ := strings.Cut(f.Repo, "/"); user == owner {
		return http.StatusOK, map[string]any{"permission": "admin"}
	}
	for _, reviews := range f.reviews {
		for _, r := range reviews {
			if r.user == user && !r.outside && !isApp(user) {
				return http.StatusOK, map[string]any{"permission": "write"}
			}
		}
	}
	return http.StatusOK, map[string]any{"permission": "none"}
}

// reviewed reports whether pull request n holds the approvals main requires and no latest review by a person with write access or an App asks for changes.
func (f *Fake) reviewed(n int) bool {
	latest := map[string]string{}
	for _, r := range f.reviews[n] {
		if r.state != "COMMENTED" && !r.outside {
			latest[r.user] = r.state
		}
	}
	approved := 0
	for _, state := range latest {
		if state == "CHANGES_REQUESTED" {
			return false
		}
		if state == "APPROVED" {
			approved++
		}
	}
	return approved >= max(f.approvals, f.ruledApprovals)
}

func (f *Fake) readRules() (int, any) {
	rules := []any{}
	for _, c := range f.ruled {
		rules = append(rules, map[string]any{"type": "required_status_checks", "ruleset_id": 1, "parameters": map[string]any{"required_status_checks": []any{map[string]any{"context": c}}}})
	}
	if f.ruledApprovals > 0 {
		rules = append(rules, map[string]any{"type": "pull_request", "ruleset_id": 2, "parameters": map[string]any{"required_approving_review_count": f.ruledApprovals}})
	}
	if f.queue.method != "" && !f.queue.unlisted {
		rules = append(rules, map[string]any{"type": "merge_queue", "ruleset_id": 3, "parameters": map[string]any{"merge_method": f.queue.method}})
	}
	return http.StatusOK, rules
}

func (f *Fake) protected() bool { return len(f.required)+len(f.ruled) > 0 || f.queue.method != "" }

// checkRuns lists the runs reported on every commit, then those reported on ref alone.
func (f *Fake) checkRuns(ref string) (int, any) {
	runs := []any{}
	for _, name := range slices.Sorted(maps.Keys(f.checks)) {
		runs = append(runs, map[string]any{"name": name, "status": "completed", "conclusion": f.checks[name], "html_url": f.runURL(name)})
	}
	for _, name := range slices.Sorted(maps.Keys(f.running)) {
		runs = append(runs, map[string]any{"name": name, "status": f.running[name], "conclusion": nil, "html_url": f.runURL(name)})
	}
	on := f.onCommit[ref]
	for _, name := range slices.Sorted(maps.Keys(on)) {
		run := on[name]
		var conclusion any
		if run.conclusion != "" {
			conclusion = run.conclusion
		}
		runs = append(runs, map[string]any{"name": name, "status": run.status, "conclusion": conclusion,
			"html_url": fmt.Sprintf("%s/%s/runs/%d", f.pages, f.Repo, run.run)})
	}
	return http.StatusOK, map[string]any{"total_count": len(runs), "check_runs": runs}
}

// listCommits lists up to perPage commits from the branch or commit start, newest first, following each commit's parent, and with a path only those that changed it.
func (f *Fake) listCommits(start, perPage, path string) (int, any) {
	n, err := strconv.Atoi(perPage)
	if err != nil || n < 1 {
		n = 30
	}
	sha, ok := f.refs["heads/"+cmp.Or(start, "main")]
	if !ok {
		sha = start
	}
	if _, ok := f.commits[sha]; !ok {
		return http.StatusNotFound, map[string]any{"message": "No commit found for SHA: " + start}
	}
	out := []any{}
	for ; sha != "" && len(out) < n; sha = f.commits[sha].parent {
		if path == "" || f.changed(sha, path) {
			parents := []any{}
			if parent := f.commits[sha].parent; parent != "" {
				parents = append(parents, map[string]any{"sha": parent})
			}
			out = append(out, map[string]any{"sha": sha, "parents": parents, "commit": map[string]any{"message": f.messages[sha]}})
		}
	}
	return http.StatusOK, out
}

func (f *Fake) changed(sha, path string) bool {
	was, held := f.commits[f.commits[sha].parent].tree[path]
	is, holds := f.commits[sha].tree[path]
	return held != holds || was != is
}

func (f *Fake) pullBody(p *Pull) map[string]any {
	return map[string]any{"number": p.Number, "state": map[bool]string{true: "open", false: "closed"}[p.Open], "html_url": f.pullURL(p.Number), "head": map[string]any{"ref": p.Branch, "sha": f.refs["heads/"+p.Branch]}, "base": map[string]any{"ref": "main", "sha": f.refs["heads/main"]}}
}

func (f *Fake) storeTree(tree map[string]string) string {
	id := f.treeID(tree)
	f.trees[id] = maps.Clone(tree)
	for _, content := range tree {
		f.blobs[f.blobID(content)] = content
	}
	return id
}

func (f *Fake) treeID(tree map[string]string) string {
	h := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(tree)) {
		fmt.Fprintf(h, "%s\x00%s\x00", path, f.blobID(tree[path]))
	}
	return objectID(h.Sum(nil))
}

func (f *Fake) commit(treeID, parent string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s %s %d", treeID, parent, len(f.commits))))
	sha := objectID(sum[:])
	tree := maps.Clone(f.trees[treeID])
	// A commit may name a tree the fake holds none of, and it then answers the empty tree's ID.
	f.commits[sha] = commit{tree: tree, treeID: f.treeID(tree), parent: parent, at: time.Now().UTC().Truncate(time.Second)}
	return sha
}

func refBody(ref, sha string) map[string]any {
	return map[string]any{"ref": "refs/" + ref, "object": map[string]any{"type": "commit", "sha": sha}}
}

func passing(conclusion string) bool {
	return conclusion == "success" || conclusion == "neutral" || conclusion == "skipped"
}

// objectID cuts a digest to the 40 hex characters of a git object id, which is all a tree or commit id needs.
func objectID(sum []byte) string {
	return hex.EncodeToString(sum[:20])
}

// blobID answers a content's git blob ID; every caller holds f.mu.
func (f *Fake) blobID(content string) string {
	id, known := f.blobIDs[content]
	if !known {
		sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content)))
		id = hex.EncodeToString(sum[:])
		f.blobIDs[content] = id
	}
	return id
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func reply(w http.ResponseWriter, status int, body any) {
	if raw, ok := body.([]byte); ok {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}
