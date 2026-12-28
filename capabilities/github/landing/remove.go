package landing

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// Removal is what one subscription's unsubscribe removes: every file its records created that main still carries unchanged.
type Removal struct {
	Subscription string
	Records      []Record
}

// Kept is a file a removal or a withdrawal left on main because the app changed it, the type a delete's outcome answers it in.
type Kept = contract.Kept

type Result struct {
	Kept []Kept
}

const keptChanged = "changed"

var subscriptionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// BranchPrefix is the prefix of every branch a subscription's landings use, each deleted once its removal is done, and the one the platform reads to know a teardown's pull request.
func BranchPrefix(subscription string) string {
	return "mitstack/" + subscription + "/"
}

// removalTitle names the subscription's removal pull request and the commit its merge makes on main.
func removalTitle(subscription string) string {
	return fmt.Sprintf("mitstack: remove the files subscription %s landed", subscription)
}

// removalBranch is the branch the subscription's removal pull request opens from.
func removalBranch(subscription string) string {
	return BranchPrefix(subscription) + "remove"
}

// Remove opens one pull request per repository deleting every file r's records created that main still carries at its recorded blob and no earlier removal of the subscription took off main, merges it, or adds it to main's merge queue, under the subscription's trailer once main's required checks pass on it, and deletes every branch under the subscription's prefix.
// Under contract.AppDeleting it only closes the subscription's open removal pull request and deletes its branches, since the app's source repository outlives the app.
// While a pull request waits on a check or in a merge queue, or a repository cannot be read, it returns a handler.Waiting, so the unsubscribe stays unsettled and is re-driven.
func Remove(ctx context.Context, c *ghapi.Client, r Removal) (Result, error) {
	if !subscriptionID.MatchString(r.Subscription) {
		return Result{}, fmt.Errorf("landing: subscription %q is not a subscription id", r.Subscription)
	}
	var result Result
	var waits []string
	var joined handler.Waiting
	for _, rec := range byRepository(r.Records) {
		kept, err := removeFrom(ctx, c, rec, r.Subscription)
		var w *handler.Waiting
		if errors.As(err, &w) {
			waits = append(waits, w.Detail)
			joined.Removal = joined.Removal || w.Removal
			joined.Redrive = joined.Redrive || w.Redrive
			continue
		}
		if err != nil {
			return Result{}, err
		}
		result.Kept = append(result.Kept, kept...)
	}
	if len(waits) > 0 {
		joined.Detail = strings.Join(waits, "; ")
		return Result{}, &joined
	}
	return result, nil
}

// byRepository joins records of one repository; when two record one path, the first record's blob and created flag decide it.
func byRepository(records []Record) []Record {
	var out []Record
	index := map[string]int{}
	seen := map[string]bool{}
	for _, rec := range records {
		i, ok := index[rec.Repository]
		if !ok {
			i = len(out)
			index[rec.Repository] = i
			out = append(out, Record{Repository: rec.Repository})
		}
		for _, f := range rec.Files {
			if !seen[rec.Repository+"\x00"+f.Path] {
				seen[rec.Repository+"\x00"+f.Path] = true
				out[i].Files = append(out[i].Files, f)
			}
		}
	}
	return out
}

func removeFrom(ctx context.Context, c *ghapi.Client, rec Record, subscription string) ([]Kept, error) {
	if _, err := ghapi.SafeRepo(rec.Repository); err != nil {
		return nil, fmt.Errorf("landing: remove from %q: %w", rec.Repository, err)
	}
	a := api{c: c, repo: rec.Repository}
	if contract.AppDeleting(ctx) {
		return nil, a.leaveInPlace(ctx, subscription)
	}
	st, err := readMain(ctx, c, rec)
	if err != nil {
		return nil, handler.Wait("%s cannot be read, so nothing is removed from it yet: %v", rec.Repository, err)
	}
	if st.deleted {
		return nil, nil
	}
	if st.unchanged, err = a.notRemovedBefore(ctx, st, subscription); err != nil {
		return nil, handler.Wait("%s cannot be read, so nothing is removed from it yet: %v", rec.Repository, err)
	}
	kept := st.kept(rec.Repository)
	if len(st.unchanged) > 0 {
		if err := a.removeThroughPullRequest(ctx, st, subscription, kept); err != nil {
			return nil, err
		}
	}
	if err := a.deleteBranches(ctx, subscription); err != nil {
		return nil, err
	}
	return kept, nil
}

// notRemovedBefore is each path of st.unchanged but those the subscription's newest commit on them removed, since another holder of the repository added the file main carries there now.
func (a api) notRemovedBefore(ctx context.Context, st mainState, subscription string) ([]string, error) {
	var ours []string
	for _, path := range st.unchanged {
		commits, err := Landing{Repository: a.repo, Subscription: subscription}.ownCommits(ctx, a.c, st.head, path)
		if err != nil {
			return nil, err
		}
		// GitHub may put a number after the title, or a headline of its own above it.
		if len(commits) > 0 && strings.Contains(commits[0].Commit.Message, removalTitle(subscription)) {
			continue
		}
		ours = append(ours, path)
	}
	return ours, nil
}

// leaveInPlace closes the subscription's open removal pull request and deletes its branches, and writes nothing to main, since the app's delete keeps the whole repository.
func (a api) leaveInPlace(ctx context.Context, subscription string) error {
	deleted, err := repositoryDeleted(ctx, a)
	switch {
	case err != nil:
		return handler.Wait("%s cannot be read, so its removal pull request is not closed yet: %v", a.repo, err)
	case deleted:
		return nil
	}
	if err := a.closePullRequest(ctx, removalBranch(subscription)); err != nil {
		return err
	}
	return a.deleteBranches(ctx, subscription)
}

const closedByAnother = "This issue was closed by another request. Reload it and try again."

// closePullRequest closes the open pull request from branch unmerged, when there is one, and takes a close another request overtook for done only once GitHub shows the pull request closed.
func (a api) closePullRequest(ctx context.Context, branch string) error {
	pr, found, err := a.openPullRequest(ctx, branch)
	if err != nil || !found {
		return err
	}
	path := fmt.Sprintf("/pulls/%d", pr.number)
	refused := a.repos(ctx, http.MethodPatch, path, map[string]any{"state": "closed"}, nil)
	if statusOf(refused) != http.StatusUnprocessableEntity || !refusedWith(refused, closedByAnother) {
		return refused
	}
	var now struct {
		State string `json:"state"`
	}
	if err := a.repos(ctx, http.MethodGet, path, nil, &now); err != nil {
		return fmt.Errorf("%w; reading %s after it: %w", refused, a.named(pr), err)
	}
	if now.State != "closed" {
		return refused
	}
	return nil
}

func (a api) removeThroughPullRequest(ctx context.Context, st mainState, subscription string, kept []Kept) error {
	branch := removalBranch(subscription)
	title := removalTitle(subscription)
	trailer := observe.GitHubSubscriptionTrailer(subscription)
	commit, err := a.removalCommit(ctx, st, branch, title+"\n\n"+trailer)
	if err != nil {
		return err
	}
	pr, _, err := a.pullRequest(ctx, draft{branch: branch, commit: commit, onto: st.head, body: removalBody(st.unchanged, kept), Proposal: Proposal{Title: title, Removes: st.unchanged}})
	if err != nil {
		return err
	}
	pr.head = commit
	wait, err := a.requiredCheckWait(ctx, pr)
	if wait.queue != "" {
		// The queue would still merge a proposal of the subscription while its removal waits.
		if err := a.deleteBranches(ctx, subscription, branch); err != nil {
			return err
		}
	}
	switch {
	case err != nil:
		return handler.Wait("%s waits until its checks can be read or it is merged or closed, since %v", a.named(pr), err)
	case wait.waitsOn != "":
		return handler.WaitOnRemoval("%s", wait.waitsOn)
	}
	pr.queue = wait.queue
	return a.merge(ctx, pr, title, trailer)
}

// removalCommit returns the branch's commit when it already deletes from main's head, waits on one held by a queue main's rulesets require, and otherwise builds one onto the head and points the branch at it.
func (a api) removalCommit(ctx context.Context, st mainState, branch, message string) (string, error) {
	current, err := a.branchCommit(ctx, branch)
	if err != nil {
		return "", err
	}
	if current != "" {
		onHead, err := a.parentIs(ctx, current, st.head)
		if err != nil || onHead {
			return current, err
		}
		queued, err := a.queuedFrom(ctx, branch)
		if err != nil {
			return "", err
		}
		if queued != "" {
			return "", a.waitOnQueue(queued)
		}
	}
	commit, err := a.commitDeletions(ctx, st, message)
	if err != nil {
		return "", err
	}
	return commit, a.moveBranch(ctx, ghapi.BranchMove{Branch: branch, From: current, To: commit})
}

func (a api) moveBranch(ctx context.Context, m ghapi.BranchMove) error {
	err := ghapi.MoveBranch(ctx, a.c, a.repo, m)
	if errors.Is(err, ghapi.ErrBranchMoved) {
		return a.overtaken("the branch "+m.Branch, err)
	}
	return err
}

// overtaken ends a call when what it read of the repository changed under it, asking to be sent again, since going on could undo what another call finished.
func (a api) overtaken(what string, found error) error {
	return handler.WaitForSignal("%s of %s changed while this call worked on it, so the next call reads it again: %v", what, a.repo, found)
}

func (a api) parentIs(ctx context.Context, commit, parent string) (bool, error) {
	_, onParent, err := a.commitOn(ctx, commit, parent)
	return onParent, err
}

// commitOn returns commit's message and whether parent is its one parent.
func (a api) commitOn(ctx context.Context, commit, parent string) (message string, onParent bool, err error) {
	var c struct {
		Message string `json:"message"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := a.repos(ctx, http.MethodGet, "/git/commits/"+commit, nil, &c); err != nil {
		return "", false, err
	}
	return c.Message, len(c.Parents) == 1 && c.Parents[0].SHA == parent, nil
}

// commitDeletions builds a commit on main's head that deletes every path main still carries unchanged.
func (a api) commitDeletions(ctx context.Context, st mainState, message string) (string, error) {
	baseTree, err := a.c.CommitTree(ctx, a.repo, st.head)
	if err != nil {
		return "", err
	}
	entries := make([]map[string]any, 0, len(st.unchanged))
	for _, path := range st.unchanged {
		entries = append(entries, map[string]any{"path": path, "mode": "100644", "type": "blob", "sha": nil})
	}
	var tree, commit struct {
		SHA string `json:"sha"`
	}
	if err := a.repos(ctx, http.MethodPost, "/git/trees", map[string]any{"base_tree": baseTree, "tree": entries}, &tree); err != nil {
		return "", err
	}
	err = a.repos(ctx, http.MethodPost, "/git/commits", map[string]any{"message": message, "tree": tree.SHA, "parents": []string{st.head}}, &commit)
	return commit.SHA, err
}

// branchCommit returns "" for a branch that does not exist.
func (a api) branchCommit(ctx context.Context, branch string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err := a.repos(ctx, http.MethodGet, "/git/ref/heads/"+branch, nil, &ref)
	if statusOf(err) == http.StatusNotFound {
		return "", nil
	}
	return ref.Object.SHA, err
}

type openPull struct {
	number int
	head   string
	// address is the html_url GitHub answered, so a wait names the page on whichever host serves the repository.
	address string
	// queue is how the merge queue main's rulesets require merges, SQUASH, MERGE or REBASE, and empty when they require none.
	queue string
}

// pullAnswer is what the landings read of a pull request GitHub answers.
type pullAnswer struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		SHA string `json:"sha"`
	} `json:"base"`
}

func (p pullAnswer) open() openPull {
	return openPull{number: p.Number, head: p.Head.SHA, address: p.HTMLURL}
}

// named is the one name every wait gives pr, so the unsubscribe and the observer name it alike.
func (a api) named(pr openPull) string {
	return fmt.Sprintf("%s pull request #%d of %s (%s)", cmp.Or(a.purpose, "removal"), pr.number, a.repo, pr.address)
}

// waitEndsOnce ends a wait's text with what ends the wait, beside the pull request merging or closing.
func waitEndsOnce(ending string) string {
	return "The wait ends once " + ending + ", or once the pull request is merged or closed"
}

func (a api) openPullRequest(ctx context.Context, branch string) (openPull, bool, error) {
	owner, _, _ := strings.Cut(a.repo, "/")
	query := url.Values{"head": {owner + ":" + branch}, "state": {"open"}}.Encode()
	var open []pullAnswer
	if err := a.repos(ctx, http.MethodGet, "/pulls?"+query, nil, &open); err != nil || len(open) == 0 {
		return openPull{}, false, err
	}
	return open[0].open(), true, nil
}

// draft is the pull request a landing opens from branch, whose commit sits on main's commit onto.
type draft struct {
	branch, commit, onto, body string
	Proposal
}

// pullRequest returns the pull request open from d's branch and whether it was found open, opening one when none is and main still stands at d.onto.
func (a api) pullRequest(ctx context.Context, d draft) (pr openPull, found bool, err error) {
	pr, found, err = a.openPullRequest(ctx, d.branch)
	if err != nil || found {
		return pr, found, err
	}
	// Main moves when another call merges this branch's pull request, and a new one would then hold no change.
	if err := a.standsOn(ctx, d); err != nil {
		return openPull{}, false, err
	}
	var opened pullAnswer
	err = a.repos(ctx, http.MethodPost, "/pulls", map[string]any{"title": d.Title, "head": d.branch, "base": "main", "body": d.body}, &opened)
	switch {
	case statusOf(err) == http.StatusUnprocessableEntity:
		return openPull{}, false, a.unopened(ctx, d, err)
	case err != nil:
		return openPull{}, false, err
	case opened.Base.SHA != "" && opened.Base.SHA != d.onto:
		return openPull{}, false, a.outdated(ctx, d, opened.Base.SHA)
	}
	return opened.open(), false, nil
}

// standsOn errs once main has left d.onto.
func (a api) standsOn(ctx context.Context, d draft) error {
	head, err := a.c.HeadCommit(ctx, a.repo)
	if err != nil || head == d.onto {
		return err
	}
	return a.outdated(ctx, d, head)
}

func (a api) outdated(ctx context.Context, d draft, head string) error {
	moved := fmt.Errorf("it moved from %s to %s", d.onto, head)
	if err := a.clearLanded(ctx, d, head); err != nil {
		moved = fmt.Errorf("%w; clearing %s after it: %w", moved, d.branch, err)
	}
	return a.overtaken("main", moved)
}

const moveThatDeletes = "0000000000000000000000000000000000000000"

// clearLanded deletes d's branch, so GitHub closes the pull request open from it, since nobody may read this call's answer and send its order again; it keeps a branch that another call moved, or may still land d's change from.
func (a api) clearLanded(ctx context.Context, d draft, head string) error {
	// GitHub answers 404 alike for a path that is gone and for a commit it cannot show yet, so the commit is read before any path.
	if _, err := a.c.CommitTree(ctx, a.repo, head); err != nil {
		return err
	}
	if landed, err := a.carries(ctx, head, d.Proposal); err != nil || !landed {
		return err
	}
	err := ghapi.MoveBranch(ctx, a.c, a.repo, ghapi.BranchMove{Branch: d.branch, From: d.commit, To: moveThatDeletes})
	if errors.Is(err, ghapi.ErrBranchMoved) {
		return nil
	}
	return err
}

// unopened tells a pull request another call opened, merged or took the branch from under, from one GitHub refuses for a reason that stands.
func (a api) unopened(ctx context.Context, d draft, refused error) error {
	commit, err := a.branchCommit(ctx, d.branch)
	if err != nil {
		return fmt.Errorf("%w; reading %s after it: %w", refused, d.branch, err)
	}
	if commit != d.commit || strings.Contains(refused.Error(), "already exists") {
		return a.overtaken("the branch "+d.branch, refused)
	}
	return cmp.Or(a.standsOn(ctx, d), refused)
}

func removalBody(removed []string, kept []Kept) string {
	var b strings.Builder
	b.WriteString("This pull request removes the files a mitstack subscription landed in this repository that the app has not changed since:\n\n")
	for _, path := range removed {
		fmt.Fprintf(&b, "- `%s`\n", path)
	}
	if len(kept) > 0 {
		b.WriteString("\nThe app changed these files, so they stay:\n\n")
		for _, k := range kept {
			fmt.Fprintf(&b, "- `%s`\n", k.Path)
		}
	}
	return b.String()
}

// merge joins main's merge queue where it has one, and otherwise squashes pr at its head under title and trailer, which a repository's squash default would otherwise replace, a 409 meaning that another call moved that head.
func (a api) merge(ctx context.Context, pr openPull, title, trailer string) error {
	if pr.queue != "" {
		place, err := a.queuePlace(ctx, pr)
		if err != nil {
			return err
		}
		return a.joinQueue(ctx, pr, place, trailer)
	}
	refused := a.repos(ctx, http.MethodPut, fmt.Sprintf("/pulls/%d/merge", pr.number), map[string]any{"merge_method": "squash", "sha": pr.head, "commit_title": title, "commit_message": trailer}, nil)
	switch statusOf(refused) {
	case http.StatusMethodNotAllowed:
		return a.unmerged(ctx, pr, trailer, refused)
	case http.StatusConflict:
		return handler.WaitForSignal(notMerged, a.named(pr), refused)
	}
	return refused
}

const notMerged = "GitHub has not merged %s yet, and the wait ends once it is merged or closed: %v"

// unmerged reads why GitHub refused to merge pr, since it answers 405 alike for one another call merged or closed, one main merges through its queue and one main does not take yet.
func (a api) unmerged(ctx context.Context, pr openPull, trailer string, refused error) error {
	place, err := a.queuePlace(ctx, pr)
	if err != nil {
		return handler.Wait(notMerged, a.named(pr), fmt.Errorf("%w; reading it after that: %w", refused, err))
	}
	if err := a.unchanged(pr, place); err != nil {
		return err
	}
	// A queue that the branch's protection requires is in no rule GitHub lists, and shows only here.
	if place.enabled {
		return a.joinQueue(ctx, pr, place, trailer)
	}
	return handler.Wait(notMerged, a.named(pr), refused)
}

// deleteBranches deletes every branch under the subscription's prefix but those in keep, and GitHub closes the pull request open from each.
func (a api) deleteBranches(ctx context.Context, subscription string, keep ...string) error {
	names, err := a.branches(ctx, subscription)
	if err != nil {
		return err
	}
	for _, name := range names {
		if slices.Contains(keep, name) {
			continue
		}
		if err := a.deleteBranch(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// deleteBranch deletes the branch name and takes one already gone for deleted, trusting a 404 only when its message says the branch is gone, since GitHub also answers 404 for a repository the token cannot see.
func (a api) deleteBranch(ctx context.Context, name string) error {
	err := a.repos(ctx, http.MethodDelete, "/git/refs/heads/"+name, nil, nil)
	switch status := statusOf(err); {
	case status == http.StatusUnprocessableEntity, status == http.StatusNotFound && strings.Contains(err.Error(), "Reference does not exist"):
		return nil
	}
	return err
}

// branches names every branch under the subscription's prefix.
func (a api) branches(ctx context.Context, subscription string) ([]string, error) {
	prefix := BranchPrefix(subscription)
	var refs []struct {
		Ref string `json:"ref"`
	}
	if err := a.repos(ctx, http.MethodGet, "/git/matching-refs/heads/"+strings.TrimSuffix(prefix, "/"), nil, &refs); err != nil {
		return nil, err
	}
	var names []string
	for _, r := range refs {
		if name, ok := strings.CutPrefix(r.Ref, "refs/heads/"); ok && strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	return names, nil
}
