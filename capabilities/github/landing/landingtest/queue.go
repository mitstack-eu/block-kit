package landingtest

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// mergeQueue is main's merge queue, whose method is empty while main has none.
type mergeQueue struct {
	method string
	// unlisted is true of a queue the branch's protection requires, which GitHub's rules of the branch leave out.
	unlisted bool
	// squashDefault and mergeDefault are what the repository builds the message of a squash and of a merge commit from, COMMIT_MESSAGES and PR_TITLE when empty.
	squashDefault, mergeDefault string
	entries                     []int
	events                      map[int][]any
	refusal                     map[string]any
}

// RequireMergeQueue makes a ruleset merge main's pull requests through a queue alone, each by method, SQUASH, MERGE or REBASE.
func (f *Fake) RequireMergeQueue(method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue.method = method
}

// RequireMergeQueueByProtection makes main's protection require the queue, which the rules of the branch then do not list.
func (f *Fake) RequireMergeQueueByProtection(method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue.method, f.queue.unlisted = method, true
}

// DefaultMessages sets what the message of a squash commit defaults to, COMMIT_MESSAGES, PR_BODY or BLANK, and that of a merge commit, PR_TITLE, PR_BODY or BLANK.
func (f *Fake) DefaultMessages(squash, merge string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue.squashDefault, f.queue.mergeDefault = squash, merge
}

// RefuseQueueing answers every enqueue with a GraphQL error of kind, such as UNPROCESSABLE, saying message.
func (f *Fake) RefuseQueueing(kind, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue.refusal = refusedQueueing(kind, message)
}

// Queued lists the open pull requests in main's merge queue, first in line first.
func (f *Fake) Queued() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.queue.entries), func(n int) bool { return !f.pulls[n-1].Open })
}

// DropFromQueue takes pull request number out of the queue unmerged for reason, as GitHub does once the queue's checks fail on it.
func (f *Fake) DropFromQueue(number int, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dequeue(number, reason)
}

// RunQueue passes the queue's checks on every queued pull request and merges each in turn, dropping one that conflicts with main.
func (f *Fake) RunQueue() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range slices.Clone(f.queue.entries) {
		if p := f.pulls[n-1]; p.Open && !f.land(p, f.queueMessage(p)) {
			f.dequeue(n, "merge_conflict")
		}
	}
	f.queue.entries = nil
}

func (f *Fake) queueMessage(p *Pull) string {
	built := map[string]any{}
	from := cmp.Or(f.queue.squashDefault, "COMMIT_MESSAGES")
	if f.queue.method == "MERGE" {
		from = cmp.Or(f.queue.mergeDefault, "PR_TITLE")
		built["commit_title"] = fmt.Sprintf("Merge pull request #%d from %s", p.Number, p.Branch)
	}
	switch {
	case f.queue.method == "REBASE":
		return f.messages[f.refs["heads/"+p.Branch]]
	case from == "COMMIT_MESSAGES":
		return f.messages[f.refs["heads/"+p.Branch]] + coAuthors
	case from == "PR_TITLE":
		built["commit_message"] = p.Title
	case from == "BLANK":
		built["commit_message"] = ""
	case f.queue.method == "SQUASH":
		return squashMessage(p, built) + "\n\n---------" + coAuthors
	}
	if f.queue.method == "MERGE" {
		return squashMessage(p, built)
	}
	return squashMessage(p, built) + coAuthors
}

const coAuthors = "\n\nCo-authored-by: landing[bot] <1+landing[bot]@users.noreply.github.com>"

func (f *Fake) dequeue(number int, reason string) {
	f.queue.entries = slices.DeleteFunc(f.queue.entries, func(n int) bool { return n == number })
	f.happened(number, map[string]any{"__typename": "RemovedFromMergeQueueEvent", "reason": reason})
}

func (f *Fake) happened(number int, event map[string]any) {
	if f.queue.events == nil {
		f.queue.events = map[int][]any{}
	}
	f.queue.events[number] = append(f.queue.events[number], event)
}

// pushed records an update of branch as a force-push, which takes its open pull request out of the queue.
func (f *Fake) pushed(branch string) {
	for _, p := range f.pulls {
		if p.Branch != branch || !p.Open {
			continue
		}
		f.happened(p.Number, map[string]any{"__typename": "HeadRefForcePushedEvent"})
		if slices.Contains(f.queue.entries, p.Number) {
			f.dequeue(p.Number, "branch_updated")
		}
	}
}

func (f *Fake) graph(query bool, body map[string]any) map[string]any {
	variables, _ := body["variables"].(map[string]any)
	switch {
	case !query && strings.Contains(str(body["query"]), "updateRefs"):
		return f.updateRefs(variables)
	case !query:
		return f.enqueue(variables)
	}
	number, _ := variables["number"].(float64)
	n := int(number)
	if n < 1 || n > len(f.pulls) {
		return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}},
			"errors": []any{map[string]any{"type": "NOT_FOUND", "message": fmt.Sprintf("Could not resolve to a PullRequest with the number of %d.", n)}}}
	}
	events, p := f.queue.events[n], f.pulls[n-1]
	state := "CLOSED"
	switch {
	case p.Open:
		state = "OPEN"
	case p.Merged:
		state = "MERGED"
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{
		"squashMergeCommitMessage": cmp.Or(f.queue.squashDefault, "COMMIT_MESSAGES"),
		"mergeCommitMessage":       cmp.Or(f.queue.mergeDefault, "PR_TITLE"),
		"mergeQueue":               map[string]any{"configuration": map[string]any{"mergeMethod": f.queue.method}},
		"pullRequest": map[string]any{"id": pullID(n), "state": state, "headRefOid": f.refs["heads/"+p.Branch], "body": p.Body, "isInMergeQueue": slices.Contains(f.queue.entries, n), "isMergeQueueEnabled": f.queue.method != "",
			"timelineItems": map[string]any{"nodes": append([]any{}, events[max(0, len(events)-2):]...)}}}}}
}

func pullID(number int) string { return fmt.Sprintf("PR_%d", number) }

// enqueue refuses, as GitHub does, a pull request already queued, at another head than expected or lacking what main requires.
func (f *Fake) enqueue(variables map[string]any) map[string]any {
	if f.queue.refusal != nil {
		return f.queue.refusal
	}
	n := slices.IndexFunc(f.pulls, func(p *Pull) bool { return p.Open && pullID(p.Number) == str(variables["id"]) }) + 1
	if n == 0 {
		return refusedQueueing("NOT_FOUND", "Could not resolve to a node with the global id")
	}
	unmet := f.unmet(n)
	switch {
	case slices.Contains(f.queue.entries, n):
		unmet = "Pull request is already in the queue"
	case str(variables["head"]) != f.refs["heads/"+f.pulls[n-1].Branch]:
		unmet = "Expected head oid does not match"
	}
	if unmet != "" {
		return refusedQueueing("UNPROCESSABLE", unmet)
	}
	f.queue.entries = append(f.queue.entries, n)
	f.happened(n, map[string]any{"__typename": "AddedToMergeQueueEvent"})
	return map[string]any{"data": map[string]any{"enqueuePullRequest": map[string]any{"clientMutationId": nil}}}
}

func refusedQueueing(kind, message string) map[string]any {
	return refusedMutation("enqueuePullRequest", kind, message)
}

func refusedMutation(name, kind, message string) map[string]any {
	return map[string]any{"data": map[string]any{name: nil},
		"errors": []any{map[string]any{"type": kind, "path": []any{name}, "message": message}}}
}

// repositoryID is the node ID the repository answers, which updateRefs takes in place of its name.
const repositoryID = "R_landingtest"

// updateRefs moves the one branch the mutation's input variable names, or deletes it for an afterOid of zeros, refusing it, as GitHub does without a type or a reason, unless the branch points at beforeOid.
func (f *Fake) updateRefs(variables map[string]any) map[string]any {
	input, _ := variables["input"].(map[string]any)
	updates, _ := input["refUpdates"].([]any)
	if input["repositoryId"] != repositoryID || len(updates) != 1 {
		return refusedMutation("updateRefs", "NOT_FOUND", fmt.Sprintf("Could not resolve to a node with the global id of %q", input["repositoryId"]))
	}
	update, _ := updates[0].(map[string]any)
	ref, qualified := strings.CutPrefix(str(update["name"]), "refs/")
	if current, ok := f.refs[ref]; !qualified || !ok || str(update["beforeOid"]) != current {
		return refusedMutation("updateRefs", "", "Something went wrong while executing your query. Please include `0000:000000` when reporting this issue.")
	}
	if strings.Trim(str(update["afterOid"]), "0") == "" {
		f.deleteRef(ref)
	} else if status, answer := f.updateRef(ref, map[string]any{"sha": update["afterOid"], "force": update["force"]}); status != http.StatusOK {
		return refusedMutation("updateRefs", "UNPROCESSABLE", fmt.Sprint(answer))
	}
	return map[string]any{"data": map[string]any{"updateRefs": map[string]any{"clientMutationId": nil}}}
}
