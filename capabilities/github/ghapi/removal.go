package ghapi

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mitstack-eu/block-kit/contract"
)

// DeleteVariables removes each named Actions variable of the repository, counting a 404 as removed once a read finds the repository, so a teardown can repeat, and wrapping ErrRepoNotFound when that read answers 404 too.
func DeleteVariables(ctx context.Context, c *Client, repoFullName string, names ...string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := SafeVariableName(name); err != nil {
			return err
		}
	}
	route := "/repos/" + repo + "/actions/variables"
	findRepo := func() error { return c.ReadJSON(ctx, route+"?per_page=1", maxRepoBody, &struct{}{}) }
	return removal{kind: "variable", repo: repo, route: route + "/", findRepo: findRepo}.each(ctx, c, names)
}

type removal struct {
	kind, repo, route string
	// findRepo must fail unless the token can reach the entries, since a repository it can only read would make a hidden entry look gone.
	findRepo func() error
}

func (r removal) each(ctx context.Context, c *Client, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if err := contract.RefuseWrite(ctx, http.MethodDelete); err != nil {
		return fmt.Errorf("ghapi: removing Actions %ss from %s: %w", r.kind, r.repo, err)
	}
	repoFound := false
	for i, name := range names {
		gone, err := r.one(ctx, c, name)
		if err == nil && gone && !repoFound {
			err = r.findRepo()
			repoFound = err == nil
		}
		if err != nil {
			return fmt.Errorf("ghapi: removing %s %s from %s failed; %ss removed before it: %s: %w", r.kind, name, r.repo, r.kind, listOrNone(names[:i]), err)
		}
	}
	return nil
}

// one reports gone when GitHub answers 404, which it sends alike for a missing entry and for a missing repository.
func (r removal) one(ctx context.Context, c *Client, name string) (gone bool, err error) {
	path := r.route + name
	status, header, raw, err := c.sendDelete(ctx, path)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return true, nil
	// A 200 is no removal, since the HTTP client follows a 301 or 302 to a DELETE with a GET.
	case status == http.StatusNoContent:
		return false, nil
	}
	return false, AnswerError("DELETE "+path, status, header, raw, c.Token)
}
