package landing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// RequiredApprovals is the most approving reviews branch's full protection or an active ruleset requires, read whole since GitHub's review sub-resource answers 1 while reviews are off.
func RequiredApprovals(ctx context.Context, c *ghapi.Client, repo, branch string) (int, error) {
	return api{c: c, repo: repo}.requiredApprovals(ctx, branch)
}

// StandingReviews counts the approvals on a pull request and says whether an owner, member or collaborator requested changes, reading each reviewer's latest decision, since GitHub lets a later one or a dismissal take an earlier one back.
func StandingReviews(ctx context.Context, c *ghapi.Client, repo string, number int) (approvals int, changesRequested bool, err error) {
	return api{c: c, repo: repo}.standingReviews(ctx, number)
}

func (a api) requiredApprovals(ctx context.Context, branch string) (int, error) {
	name := url.PathEscape(branch)
	var protection struct {
		Reviews *struct {
			Count int `json:"required_approving_review_count"`
		} `json:"required_pull_request_reviews"`
	}
	if err := a.repos(ctx, http.MethodGet, "/branches/"+name+"/protection", nil, &protection); err != nil {
		if err := a.unprotected(ctx, name, err); err != nil {
			return 0, err
		}
	}
	required := 0
	if protection.Reviews != nil {
		required = protection.Reviews.Count
	}
	var rules []struct {
		Type       string `json:"type"`
		Parameters struct {
			Count int `json:"required_approving_review_count"`
		} `json:"parameters"`
	}
	if err := a.repos(ctx, http.MethodGet, "/rules/branches/"+name, nil, &rules); err != nil {
		return 0, err
	}
	for _, rule := range rules {
		if rule.Type == "pull_request" {
			required = max(required, rule.Parameters.Count)
		}
	}
	return required, nil
}

// unprotected returns nil once GitHub says the branch has no protection of its own, and otherwise the error that leaves it unknown, since GitHub answers a token that may not read a protection 403 or a plain 404.
func (a api) unprotected(ctx context.Context, name string, unread error) error {
	var s *statusError
	if !errors.As(unread, &s) || s.status != http.StatusForbidden && s.status != http.StatusNotFound {
		return unread
	}
	if strings.Contains(s.body, "Branch not protected") {
		return nil
	}
	// The branch's own protected field is also true under a ruleset alone, so it cannot decide.
	var branch struct {
		Protection struct {
			Enabled *bool `json:"enabled"`
		} `json:"protection"`
	}
	if err := a.repos(ctx, http.MethodGet, "/branches/"+name, nil, &branch); err != nil {
		return err
	}
	if enabled := branch.Protection.Enabled; enabled == nil || *enabled {
		return unread
	}
	return nil
}

// insiders are the author associations whose request for changes counts, since anyone may review a public repository and GitHub lets only write access block a merge.
var insiders = []string{"OWNER", "MEMBER", "COLLABORATOR"}

func (a api) standingReviews(ctx context.Context, number int) (approvals int, changesRequested bool, err error) {
	var reviews []struct {
		State       string `json:"state"`
		Association string `json:"author_association"`
		User        struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := a.repos(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d/reviews?per_page=100", number), nil, &reviews); err != nil {
		return 0, false, err
	}
	latest := map[string]string{}
	for _, review := range reviews {
		switch {
		case review.State == "COMMENTED" || review.State == "PENDING":
		case review.State == "CHANGES_REQUESTED" && !slices.Contains(insiders, review.Association):
			latest[review.User.Login] = ""
		default:
			latest[review.User.Login] = review.State
		}
	}
	for _, state := range latest {
		switch state {
		case "APPROVED":
			approvals++
		case "CHANGES_REQUESTED":
			changesRequested = true
		}
	}
	return approvals, changesRequested, nil
}

// reviewWait is what an open pull request waits on while main requires approving reviews and it holds too few or a reviewer requested changes, and empty otherwise.
func (a api) reviewWait(ctx context.Context, pr openPull) (string, error) {
	required, err := a.requiredApprovals(ctx, "main")
	if err != nil || required == 0 {
		return "", err
	}
	approvals, changesRequested, err := a.standingReviews(ctx, pr.number)
	if err != nil || approvals >= required && !changesRequested {
		return "", err
	}
	waitsOn := a.named(pr) + ", which waits on an approving review"
	ending := "an approving review is given"
	if changesRequested {
		waitsOn += ", and a reviewer requested changes"
		ending = "an approving review leaves no reviewer requesting changes"
	}
	return waitsOn + ". " + waitEndsOnce(ending), nil
}
