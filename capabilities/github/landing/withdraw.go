package landing

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

// withdrawalName is the branch segment under the subscription's prefix, and the purpose a wait names the pull request by, of the one withdrawal a subscription has open in a repository.
const withdrawalName = "withdrawal"

// Withdraw takes every file a landing's Prior created and no landing's Files lists off main while main still carries it at its recorded blob, through one pull request merged, by main's merge queue where it has one, once main's required checks pass and its required reviews are given, and returns each one the app changed as kept.
// Pass every landing the subscription has in the repository in one call, since one branch there carries them all. While a check, a review, the queue or a read holds it, it returns a handler.Waiting that no one reads as an unsubscribe.
func Withdraw(ctx context.Context, c *ghapi.Client, subscription string, landings ...Landing) (Result, error) {
	rec, err := droppedBy(subscription, landings)
	if err != nil {
		return Result{}, err
	}
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return Result{}, fmt.Errorf("landing: withdraw from %s: %w", rec.Repository, err)
	}
	a := api{c: c, repo: rec.Repository, purpose: withdrawalName}
	w, err := a.readWithdrawal(ctx, subscription, rec)
	if err != nil {
		return Result{}, err
	}
	switch {
	case len(w.Removes) > 0:
		err = a.propose(ctx, w.standing, w.Proposal, w.message(), removalBody(w.Removes, w.kept))
	case w.current == "":
		return Result{Kept: w.kept}, nil
	default:
		err = a.closePullRequest(ctx, w.branch)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Kept: w.kept}, a.deleteBranch(ctx, w.branch)
}

// ReadWithdrawal reads what a Withdraw of the same landings would still change or wait on, a pull request or branch left to clear included, with no write and, while they drop no file, one request.
func ReadWithdrawal(ctx context.Context, c *ghapi.Client, subscription string, landings ...Landing) (ProposalState, error) {
	rec, err := droppedBy(subscription, landings)
	if err != nil {
		return ProposalState{}, err
	}
	a := api{c: c, repo: rec.Repository, purpose: withdrawalName}
	w, err := a.readWithdrawal(ctx, subscription, rec)
	if err != nil || len(w.Removes) == 0 {
		return ProposalState{Carried: err == nil && w.current == ""}, err
	}
	return a.standingState(ctx, w.standing)
}

// droppedBy is the record of every file one of landings created and none of them lists, refusing landings that are not all of one repository.
func droppedBy(subscription string, landings []Landing) (Record, error) {
	if !subscriptionID.MatchString(subscription) {
		return Record{}, fmt.Errorf("landing: subscription %q is not a subscription id", subscription)
	}
	listed := func(f File) bool {
		return slices.ContainsFunc(landings, func(l Landing) bool { _, lists := l.Files[f.Path]; return lists })
	}
	records := make([]Record, 0, len(landings))
	for _, l := range landings {
		records = append(records, Record{Repository: l.Repository, Files: slices.DeleteFunc(l.dropped(), listed)})
	}
	joined := byRepository(records)
	if len(joined) != 1 {
		return Record{}, fmt.Errorf("landing: a withdrawal takes the landings of one repository, and %d were given", len(joined))
	}
	if _, err := ghapi.SafeRepo(joined[0].Repository); err != nil {
		return Record{}, fmt.Errorf("landing: withdraw from %q: %w", joined[0].Repository, err)
	}
	return joined[0], nil
}

// withdrawal is the proposal that removes the dropped files main carries unchanged, what it stands on, and the ones the app changed.
type withdrawal struct {
	Proposal
	standing
	kept []Kept
}

// message names every path the commit deletes, which is how a later read tells a standing commit that deletes another set.
func (w withdrawal) message() string {
	return w.Title + "\n\n" + strings.Join(w.Removes, "\n") + "\n\n" + observe.GitHubSubscriptionTrailer(w.Subscription)
}

// readWithdrawal judges the dropped files at the head it returns, so a commit built there cannot merge over an edit made since.
func (a api) readWithdrawal(ctx context.Context, subscription string, dropped Record) (withdrawal, error) {
	w := withdrawal{
		Proposal: Proposal{Subscription: subscription, Repository: a.repo, Name: withdrawalName, Title: fmt.Sprintf("mitstack: remove the files subscription %s no longer lands", subscription)},
		standing: standing{branch: BranchPrefix(subscription) + withdrawalName},
	}
	if len(dropped.Files) > 0 {
		st, err := readMain(ctx, a.c, dropped)
		if err != nil {
			return withdrawal{}, w.unreadable(err)
		}
		if st.deleted {
			return w, nil
		}
		w.head, w.Removes, w.removed, w.kept = st.head, st.unchanged, st.unchanged, st.kept(a.repo)
	}
	var err error
	if w.current, err = a.branchCommit(ctx, w.branch); err != nil || w.current == "" || len(w.Removes) == 0 {
		return w, w.unreadable(err)
	}
	message, onHead, err := a.commitOn(ctx, w.current, w.head)
	if err != nil || message != w.message() {
		return w, w.unreadable(err)
	}
	if !onHead {
		if w.queued, err = a.queuedFrom(ctx, w.branch); err != nil || w.queued == "" {
			return w, err
		}
	}
	w.built = w.current
	return w, nil
}
