package landing

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

// withdrawalName is the branch segment under the subscription's prefix, and the purpose a wait names the pull request by, of the one withdrawal a subscription has open in a repository.
const withdrawalName = "withdrawal"

// Withdraw takes every file l.Prior created and l.Files lacks off main while main still carries it at its recorded blob, through one pull request merged once main's required checks pass, and returns each one the app changed as kept.
// Call it before the Land or Offer of the same l, whose record keeps such a file until main lacks it; while a check or a read holds it, it returns a handler.Waiting that is no removal wait.
func Withdraw(ctx context.Context, c *ghapi.Client, subscription string, l Landing) (Result, error) {
	if err := checkWithdrawal(subscription, l); err != nil {
		return Result{}, err
	}
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return Result{}, fmt.Errorf("landing: withdraw from %s: %w", l.Repository, err)
	}
	a := api{c: c, repo: l.Repository, purpose: withdrawalName}
	w, err := a.readWithdrawal(ctx, subscription, l)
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

// ReadWithdrawal reads what a Withdraw of the same l would find, making no write and, while l drops no file, no request.
func ReadWithdrawal(ctx context.Context, c *ghapi.Client, subscription string, l Landing) (ProposalState, error) {
	if err := checkWithdrawal(subscription, l); err != nil || len(l.dropped()) == 0 {
		return ProposalState{Carried: err == nil}, err
	}
	a := api{c: c, repo: l.Repository, purpose: withdrawalName}
	w, err := a.readWithdrawal(ctx, subscription, l)
	switch {
	case err != nil:
		return ProposalState{}, err
	case len(w.Removes) == 0:
		return ProposalState{Carried: true}, nil
	}
	return a.standingState(ctx, w.standing)
}

func checkWithdrawal(subscription string, l Landing) error {
	if !subscriptionID.MatchString(subscription) {
		return fmt.Errorf("landing: subscription %q is not a subscription id", subscription)
	}
	if _, err := ghapi.SafeRepo(l.Repository); err != nil {
		return fmt.Errorf("landing: withdraw from %q: %w", l.Repository, err)
	}
	return nil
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
func (a api) readWithdrawal(ctx context.Context, subscription string, l Landing) (withdrawal, error) {
	w := withdrawal{
		Proposal: Proposal{Subscription: subscription, Repository: l.Repository, Name: withdrawalName, Title: fmt.Sprintf("mitstack: remove the files subscription %s no longer lands", subscription)},
		standing: standing{branch: BranchPrefix(subscription) + withdrawalName},
	}
	if dropped := l.dropped(); len(dropped) > 0 {
		st, err := readMain(ctx, a.c, Record{Repository: l.Repository, Files: dropped})
		if err != nil {
			return withdrawal{}, w.unreadable(err)
		}
		if st.deleted {
			return w, nil
		}
		w.head, w.Removes, w.removed, w.kept = st.head, st.unchanged, st.unchanged, st.kept(l.Repository)
	}
	var err error
	if w.current, err = a.branchCommit(ctx, w.branch); err != nil || w.current == "" || len(w.Removes) == 0 {
		return w, err
	}
	message, onHead, err := a.commitOn(ctx, w.current, w.head)
	if onHead && message == w.message() {
		w.built = w.current
	}
	return w, err
}
