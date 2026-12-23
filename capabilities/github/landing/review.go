package landing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// RequiredApprovals is the most approving reviews branch's full protection or an active ruleset requires, read whole since GitHub's review sub-resource answers 1 while reviews are off.
func RequiredApprovals(ctx context.Context, c *ghapi.Client, repo, branch string) (int, error) {
	return api{c: c, repo: repo}.requiredApprovals(ctx, branch)
}

// StandingReviews counts the approvals on a pull request and says whether an App or a person with write access requested changes, reading each reviewer's latest decision, since GitHub lets a later one or a dismissal take an earlier one back.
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

type reviewer struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (a api) standingReviews(ctx context.Context, number int) (approvals int, changesRequested bool, err error) {
	var reviews []struct {
		State string   `json:"state"`
		User  reviewer `json:"user"`
	}
	if err := a.repos(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d/reviews?per_page=100", number), nil, &reviews); err != nil {
		return 0, false, err
	}
	latest := map[reviewer]string{}
	for _, review := range reviews {
		if review.State != "COMMENTED" && review.State != "PENDING" {
			latest[review.User] = review.State
		}
	}
	for by, state := range latest {
		switch state {
		case "APPROVED":
			approvals++
		case "CHANGES_REQUESTED":
			blocks, err := a.blocksMerge(ctx, by)
			if err != nil {
				return 0, false, err
			}
			changesRequested = changesRequested || blocks
		}
	}
	return approvals, changesRequested, nil
}

// blocksMerge reports whether a request for changes by this reviewer counts, which for a person takes write access, since anyone may review a public repository; the review's own author_association cannot decide, as it hides a private membership from a token that may not read members.
func (a api) blocksMerge(ctx context.Context, by reviewer) (bool, error) {
	// GitHub answers the permission none for an App, whatever the App may do.
	if by.Type != "User" {
		return true, nil
	}
	var access struct {
		Permission string `json:"permission"`
	}
	if err := a.repos(ctx, http.MethodGet, "/collaborators/"+url.PathEscape(by.Login)+"/permission", nil, &access); err != nil {
		return false, err
	}
	return access.Permission == "admin" || access.Permission == "write", nil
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
