package landing

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// Proposal is a file set a subscription keeps on a repository's main through its own pull request, named so one subscription may keep several.
type Proposal struct {
	Subscription string
	Repository   string
	// Name is the proposal's branch segment under the subscription's prefix, and the purpose every wait names its pull request by.
	Name  string
	Title string
	// Files maps each path to the content main carries once the pull request merges, and may be empty only while Removes is not.
	Files map[string]string
	// Removes names each path main no longer holds once the pull request merges, deleted by the commit that writes Files.
	Removes []string
	// Replaces is what main held at each path when the block chose Files, empty for a path main lacked or held empty, and a proposal writes nothing while main holds any other content there; with none, it writes whatever main holds.
	Replaces map[string]string
}

// proposalName is the lowercase branch segment a proposal may use; checkProposal also refuses "remove" and "withdrawal", the branches of the subscription's removal and withdrawal.
var proposalName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ProposalState is what a Propose would find with no write: Carried while main's head already holds the proposal and no pull request of it is open, and WaitsOn naming the check, review, merge queue or first push of main that holds it unwritten, with CheckFailed saying that check failed rather than has yet to report.
type ProposalState struct {
	Carried     bool
	WaitsOn     string
	CheckFailed bool
}

// Changes reports whether a Propose would write, opening, rebuilding, merging or closing the proposal's pull request.
func (s ProposalState) Changes() bool { return !s.Carried && s.WaitsOn == "" }

// ReadProposal reads what a Propose of p would find through the judgement Propose acts on, making no write and failing on each read as Propose does.
func ReadProposal(ctx context.Context, c *ghapi.Client, p Proposal) (ProposalState, error) {
	if err := checkProposal(p); err != nil {
		return ProposalState{}, err
	}
	a := api{c: c, repo: p.Repository, purpose: p.Name}
	s, err := a.readStanding(ctx, p)
	switch {
	case err != nil:
		return ProposalState{}, err
	case s.head == "":
		wait, err := p.noMain(ctx, c)
		return ProposalState{WaitsOn: wait}, err
	case s.carried:
		return ProposalState{Carried: true}, nil
	}
	return a.standingState(ctx, s)
}

// ProposalOpen reports whether a pull request of p is open, in one read, whatever main holds.
func ProposalOpen(ctx context.Context, c *ghapi.Client, p Proposal) (bool, error) {
	if err := checkProposal(p); err != nil {
		return false, err
	}
	_, open, err := api{c: c, repo: p.Repository}.openPullRequest(ctx, BranchPrefix(p.Subscription)+p.Name)
	return open, p.unreadable(err)
}

// standingState is what a proposal Propose has yet to finish waits on, with no write.
func (a api) standingState(ctx context.Context, s standing) (ProposalState, error) {
	if s.built == "" || s.queued != "" {
		return ProposalState{WaitsOn: s.queued}, nil
	}
	pr, open, err := a.openPullRequest(ctx, s.branch)
	if err != nil || !open {
		return ProposalState{}, err
	}
	pr.head = s.built
	state, queue, err := a.proposalWait(ctx, pr)
	if err != nil || state.WaitsOn != "" {
		return state, err
	}
	pr.queue = queue
	state.WaitsOn, err = a.readQueueWait(ctx, pr)
	return state, err
}

// Propose keeps p's files on main through one pull request from the proposal's branch, merged under the subscription's trailer, by main's merge queue where it has one, once main's required checks pass and its required reviews stand, returning a handler.Waiting while a check, a review, the queue or a read holds it.
func Propose(ctx context.Context, c *ghapi.Client, p Proposal) error {
	if err := checkProposal(p); err != nil {
		return err
	}
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return fmt.Errorf("landing: propose %s on %s: %w", p.Name, p.Repository, err)
	}
	a := api{c: c, repo: p.Repository, purpose: p.Name}
	s, err := a.readStanding(ctx, p)
	switch {
	case err != nil:
		return err
	case s.head == "":
		wait, err := p.noMain(ctx, c)
		if err != nil {
			return err
		}
		return handler.Wait("%s", wait)
	case s.carried:
		return nil
	case s.leftOpen:
		return a.closePullRequest(ctx, s.branch)
	}
	return a.propose(ctx, s, p, p.Title+"\n\n"+observe.GitHubSubscriptionTrailer(p.Subscription), proposalBody(p.Files, s.removed))
}

// propose finds or opens the pull request only once the branch is written, so a run overlapping this one finds the pull request it opened instead of opening a second.
func (a api) propose(ctx context.Context, s standing, p Proposal, message, body string) error {
	if s.queued != "" {
		return a.waitOnQueue(s.queued)
	}
	commit, err := a.proposalCommit(ctx, s, message, p)
	if err != nil {
		return err
	}
	pr, found, err := a.pullRequest(ctx, draft{branch: s.branch, commit: commit, onto: s.head, body: body, Proposal: p})
	if err != nil {
		return err
	}
	// A pull request open before the rebuild still describes the commit it replaced.
	if found && s.built == "" {
		if err := a.repos(ctx, http.MethodPatch, fmt.Sprintf("/pulls/%d", pr.number), map[string]any{"body": body}, nil); err != nil {
			return err
		}
	}
	pr.head = commit
	state, queue, err := a.proposalWait(ctx, pr)
	switch {
	case err != nil:
		return err
	case state.WaitsOn != "":
		return handler.Wait("%s", state.WaitsOn)
	}
	pr.queue = queue
	return a.merge(ctx, pr, p.Title, observe.GitHubSubscriptionTrailer(p.Subscription))
}

// standing is what main and the proposal's branch hold, the one judgement Propose acts on and ReadProposal reports.
type standing struct {
	head, branch string
	carried      bool
	// leftOpen is true while main holds the proposal and an earlier one's pull request is open, which a merge queue would still merge over it.
	leftOpen       bool
	removed        []string
	current, built string
	// queued is what the pull request waits on while a queue main's rulesets require holds built behind main's head, empty otherwise.
	queued string
}

// readStanding reads what p's proposal stands on with no write, a read of main failing as a handler.Waiting.
func (a api) readStanding(ctx context.Context, p Proposal) (standing, error) {
	head, err := a.c.HeadCommit(ctx, p.Repository)
	if err != nil {
		return standing{}, p.unreadable(err)
	}
	s := standing{head: head, branch: BranchPrefix(p.Subscription) + p.Name}
	if head == "" {
		return s, nil
	}
	carried, err := a.carries(ctx, head, p)
	if err != nil {
		return s, p.unreadable(err)
	}
	if carried {
		_, s.leftOpen, err = a.openPullRequest(ctx, s.branch)
		s.carried = err == nil && !s.leftOpen
		return s, p.unreadable(err)
	}
	if err := a.stillReplaces(ctx, head, p); err != nil {
		return standing{}, err
	}
	if s.removed, err = a.heldPaths(ctx, head, p.Removes); err != nil {
		return standing{}, p.unreadable(err)
	}
	if s.current, err = a.branchCommit(ctx, s.branch); err != nil || s.current == "" {
		return s, err
	}
	return a.readBuilt(ctx, s, p)
}

// stillReplaces asks to be sent again once head holds anything but what p replaces, since p's files were chosen without it.
func (a api) stillReplaces(ctx context.Context, head string, p Proposal) error {
	for _, path := range slices.Sorted(maps.Keys(p.Replaces)) {
		content, _, err := Landing{Repository: a.repo}.provenAt(ctx, a.c, head, path)
		if err != nil {
			return p.unreadable(err)
		}
		if string(content) != p.Replaces[path] {
			return a.overtaken("main", fmt.Errorf("%s no longer holds what the proposal %s replaces", path, p.Name))
		}
	}
	return nil
}

func (p Proposal) unreadable(err error) error {
	if err == nil {
		return nil
	}
	return ghapi.WaitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
}

// readBuilt sets the branch's commit as built while it carries p, changes nothing else, and sits on main's head or in a queue main's rulesets require.
func (a api) readBuilt(ctx context.Context, s standing, p Proposal) (standing, error) {
	onHead, err := a.parentIs(ctx, s.current, s.head)
	if err != nil {
		return s, err
	}
	queued := ""
	if !onHead {
		if queued, err = a.queuedFrom(ctx, s.branch); err != nil || queued == "" {
			return s, err
		}
	}
	carried, err := a.carries(ctx, s.current, p)
	if err != nil || !carried {
		return s, err
	}
	within, err := a.changesOnly(ctx, s.current, p)
	if err != nil || !within {
		return s, err
	}
	s.built, s.queued = s.current, queued
	return s, nil
}

// changesOnly reports whether p writes or removes every path commit changes, and false for a commit so large that GitHub may leave some of its paths out.
func (a api) changesOnly(ctx context.Context, commit string, p Proposal) (bool, error) {
	_, changed, err := a.c.CommitParentAndPaths(ctx, a.repo, commit)
	if err != nil || len(changed) >= ghapi.MaxCommitFiles {
		return false, err
	}
	for _, path := range changed {
		if _, written := p.Files[path]; !written && !slices.Contains(p.Removes, path) {
			return false, nil
		}
	}
	return true, nil
}

// proposalWait is what pr waits on under the checks and then the reviews main requires, waiting on nothing once both stand, beside the merge queue openPull holds, and a handler.Waiting while they cannot be read.
func (a api) proposalWait(ctx context.Context, pr openPull) (state ProposalState, queue string, err error) {
	wait, err := a.requiredCheckWait(ctx, pr)
	if err != nil {
		return ProposalState{}, "", ghapi.WaitOn(err, "%s waits until its checks can be read or it is merged or closed", a.named(pr))
	}
	if wait.waitsOn != "" {
		return ProposalState{WaitsOn: wait.waitsOn, CheckFailed: wait.failed}, wait.queue, nil
	}
	review, err := a.reviewWait(ctx, pr)
	if err != nil {
		return ProposalState{}, "", ghapi.WaitOn(err, "%s waits until the reviews main requires can be read or it is merged or closed", a.named(pr))
	}
	return ProposalState{WaitsOn: review}, wait.queue, nil
}

// noMain tells a repository with no main branch yet, which a later push fixes and whose wait it returns, from one gone or hidden from the token, which no re-drive brings back.
func (p Proposal) noMain(ctx context.Context, c *ghapi.Client) (string, error) {
	if _, err := c.ReadRepository(ctx, p.Repository); err != nil {
		if errors.Is(err, ghapi.ErrRepoNotFound) {
			return "", fmt.Errorf("landing: propose %s on %s: %w", p.Name, p.Repository, err)
		}
		return "", p.unreadable(err)
	}
	return fmt.Sprintf("%s has no main branch yet, so its %s pull request is not proposed yet", p.Repository, p.Name), nil
}

func checkProposal(p Proposal) error {
	if !subscriptionID.MatchString(p.Subscription) {
		return fmt.Errorf("landing: subscription %q is not a subscription id", p.Subscription)
	}
	if _, err := ghapi.SafeRepo(p.Repository); err != nil {
		return err
	}
	if !proposalName.MatchString(p.Name) || p.Name == "remove" || p.Name == withdrawalName {
		return fmt.Errorf("landing: proposal name %q is not a lowercase branch segment other than remove and %s", p.Name, withdrawalName)
	}
	if len(p.Files) == 0 && len(p.Removes) == 0 {
		return fmt.Errorf("landing: proposal %s holds no file to write and none to remove", p.Name)
	}
	for _, path := range p.Removes {
		if _, written := p.Files[path]; written || path == "" {
			return fmt.Errorf("landing: proposal %s removes %q, which is empty or a path it writes", p.Name, path)
		}
	}
	return nil
}

// carries reports whether commit holds every file of p at its content and none of the paths p removes.
func (a api) carries(ctx context.Context, commit string, p Proposal) (bool, error) {
	for _, path := range slices.Sorted(maps.Keys(p.Files)) {
		content, found, err := a.c.ReadFileAt(ctx, a.repo, commit, path)
		if err != nil || !found || string(content) != p.Files[path] {
			return false, err
		}
	}
	held, err := a.heldPaths(ctx, commit, p.Removes)
	return err == nil && len(held) == 0, err
}

// heldPaths returns which of paths commit holds, so the proposal commit deletes only a path its parent has.
func (a api) heldPaths(ctx context.Context, commit string, paths []string) ([]string, error) {
	var held []string
	for _, path := range paths {
		_, found, err := contentAt(ctx, a.c, a.repo, commit, path)
		if err != nil {
			return nil, err
		}
		if found {
			held = append(held, path)
		}
	}
	return held, nil
}

// proposalCommit returns the branch's commit when s found it carrying p onto main's head, and otherwise builds one writing p's files and deleting the paths s found to remove, and points the branch at it.
func (a api) proposalCommit(ctx context.Context, s standing, message string, p Proposal) (string, error) {
	if s.built != "" {
		return s.built, nil
	}
	changes := make(map[string]*string, len(p.Files)+len(s.removed))
	for path, content := range p.Files {
		changes[path] = &content
	}
	for _, path := range s.removed {
		changes[path] = nil
	}
	built, err := a.c.BuildCommit(ctx, a.repo, s.head, message, changes)
	if err != nil {
		return "", err
	}
	return built.SHA, a.moveBranch(ctx, ghapi.BranchMove{Branch: s.branch, From: s.current, To: built.SHA})
}

func proposalBody(files map[string]string, removed []string) string {
	removes := "\nIt removes these files from main:\n\n"
	var b strings.Builder
	if len(files) == 0 {
		removes = "This pull request removes these files, which a mitstack subscription no longer keeps, from main:\n\n"
	} else {
		b.WriteString("This pull request brings these files, which a mitstack subscription keeps, onto main:\n\n")
		listPaths(&b, maps.Keys(files))
	}
	if len(removed) > 0 {
		b.WriteString(removes)
		listPaths(&b, slices.Values(removed))
	}
	return b.String()
}

func listPaths(b *strings.Builder, paths iter.Seq[string]) {
	for _, path := range slices.Sorted(paths) {
		fmt.Fprintf(b, "- `%s`\n", path)
	}
}
