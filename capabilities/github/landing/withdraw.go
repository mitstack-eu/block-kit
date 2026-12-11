package landing

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
)

// withdrawalName is the branch segment under the subscription's prefix, and the purpose a wait names the pull request by, of the one withdrawal a subscription has open in a repository.
const withdrawalName = "withdrawal"

// Withdraw takes every file l.Prior created and l.Files lacks off main while main still carries it at its recorded blob, through one pull request merged once main's required checks pass, and returns each one the app changed as kept.
// Call it before the Land or Offer of the same l, whose record keeps such a file until main lacks it; while a check or a read holds it, it returns a handler.Waiting that is no removal wait.
func Withdraw(ctx context.Context, c *ghapi.Client, subscription string, l Landing) (Result, error) {
	if !subscriptionID.MatchString(subscription) {
		return Result{}, fmt.Errorf("landing: subscription %q is not a subscription id", subscription)
	}
	if _, err := ghapi.SafeRepo(l.Repository); err != nil {
		return Result{}, fmt.Errorf("landing: withdraw from %q: %w", l.Repository, err)
	}
	dropped := l.dropped()
	if len(dropped) == 0 {
		return Result{}, nil
	}
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return Result{}, fmt.Errorf("landing: withdraw from %s: %w", l.Repository, err)
	}
	p := Proposal{Subscription: subscription, Repository: l.Repository, Name: withdrawalName, Title: fmt.Sprintf("mitstack: remove the files subscription %s no longer lands", subscription)}
	st, err := readMain(ctx, c, Record{Repository: l.Repository, Files: dropped})
	if err != nil {
		return Result{}, p.unreadable(err)
	}
	if st.deleted {
		return Result{}, nil
	}
	a := api{c: c, repo: l.Repository, purpose: withdrawalName}
	kept := st.kept(l.Repository)
	p.Removes = st.unchanged
	if err := a.withdraw(ctx, st.head, p, kept); err != nil {
		return Result{}, err
	}
	return Result{Kept: kept}, nil
}

// withdraw commits onto the head p.Removes was judged unchanged at, so GitHub refuses the merge rather than lose an edit made since.
func (a api) withdraw(ctx context.Context, head string, p Proposal, kept []Kept) error {
	s := standing{head: head, branch: BranchPrefix(p.Subscription) + p.Name, removed: p.Removes}
	var err error
	if s.current, s.built, err = a.builtOnHead(ctx, s.branch, head, p); err != nil {
		return err
	}
	switch {
	case len(p.Removes) > 0:
		err = a.propose(ctx, s, p, removalBody(p.Removes, kept))
	case s.current == "":
		return nil
	default:
		err = a.closePullRequest(ctx, s.branch)
	}
	if err != nil {
		return err
	}
	return a.deleteBranch(ctx, s.branch)
}
