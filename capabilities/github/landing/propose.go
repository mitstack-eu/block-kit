package landing

import (
	"context"
	"errors"
	"fmt"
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
	// Files maps each path to the content main carries once the pull request merges.
	Files map[string]string
}

// proposalName is the lowercase branch segment a proposal may use; checkProposal also refuses "remove", the subscription's removal branch.
var proposalName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Propose keeps p's files on main through one pull request from the proposal's branch, merged under the subscription's trailer once main's required checks pass, returning a handler.Waiting while a check or a read holds it.
func Propose(ctx context.Context, c *ghapi.Client, p Proposal) error {
	if err := checkProposal(p); err != nil {
		return err
	}
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return fmt.Errorf("landing: propose %s on %s: %w", p.Name, p.Repository, err)
	}
	a := api{c: c, repo: p.Repository, purpose: p.Name}
	head, err := c.HeadCommit(ctx, p.Repository)
	switch {
	case err != nil:
		return waitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	case head == "":
		return p.noMain(ctx, c)
	}
	carried, err := a.carries(ctx, head, p.Files)
	if err != nil {
		return waitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	}
	if carried {
		return nil
	}
	branch := BranchPrefix(p.Subscription) + p.Name
	trailer := observe.GitHubSubscriptionTrailer(p.Subscription)
	commit, err := a.proposalCommit(ctx, branch, head, p.Title+"\n\n"+trailer, p.Files)
	if err != nil {
		return err
	}
	pr, err := a.pullRequest(ctx, branch, p.Title, proposalBody(p.Files))
	if err != nil {
		return err
	}
	pr.head = commit
	wait, err := a.requiredCheckWait(ctx, pr)
	switch {
	case err != nil:
		return waitOn(err, "%s waits until its checks can be read or it is merged or closed", a.named(pr))
	case wait.waitsOn != "":
		return handler.Wait("%s", wait.waitsOn)
	}
	return a.merge(ctx, pr, p.Title, trailer)
}

// noMain tells a repository with no main branch yet, which a later push fixes, from one gone or hidden from the token, which no re-drive brings back.
func (p Proposal) noMain(ctx context.Context, c *ghapi.Client) error {
	if _, err := c.ReadRepository(ctx, p.Repository); err != nil {
		if errors.Is(err, ghapi.ErrRepoNotFound) {
			return fmt.Errorf("landing: propose %s on %s: %w", p.Name, p.Repository, err)
		}
		return waitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	}
	return handler.Wait("%s has no main branch yet, so its %s pull request is not proposed yet", p.Repository, p.Name)
}

// waitOn answers a failed read with a wait naming what it holds, keeping a wait the error already carries, such as a rate-limit hold's reset.
func waitOn(err error, format string, args ...any) error {
	if w := new(handler.Waiting); errors.As(err, &w) {
		return fmt.Errorf(format+": %w", append(args, err)...)
	}
	return handler.Wait(format+": %v", append(args, err)...)
}

func checkProposal(p Proposal) error {
	if !subscriptionID.MatchString(p.Subscription) {
		return fmt.Errorf("landing: subscription %q is not a subscription id", p.Subscription)
	}
	if _, err := ghapi.SafeRepo(p.Repository); err != nil {
		return err
	}
	if !proposalName.MatchString(p.Name) || p.Name == "remove" {
		return fmt.Errorf("landing: proposal name %q is not a lowercase branch segment other than remove", p.Name)
	}
	if len(p.Files) == 0 {
		return fmt.Errorf("landing: proposal %s holds no file", p.Name)
	}
	return nil
}

// carries reports whether commit holds every file at its content.
func (a api) carries(ctx context.Context, commit string, files map[string]string) (bool, error) {
	for _, path := range slices.Sorted(maps.Keys(files)) {
		content, found, err := a.c.ReadFileAt(ctx, a.repo, commit, path)
		if err != nil || !found || string(content) != files[path] {
			return false, err
		}
	}
	return true, nil
}

// proposalCommit returns the branch's commit when it already carries the files onto main's head, and otherwise builds one and points the branch at it.
func (a api) proposalCommit(ctx context.Context, branch, head, message string, files map[string]string) (string, error) {
	current, err := a.branchCommit(ctx, branch)
	if err != nil {
		return "", err
	}
	if current != "" {
		onHead, err := a.parentIs(ctx, current, head)
		if err != nil {
			return "", err
		}
		if onHead {
			carried, err := a.carries(ctx, current, files)
			if err != nil || carried {
				return current, err
			}
		}
	}
	changes := make(map[string]*string, len(files))
	for path, content := range files {
		changes[path] = &content
	}
	built, err := a.c.BuildCommit(ctx, a.repo, head, message, changes)
	if err != nil {
		return "", err
	}
	if current == "" {
		return built.SHA, a.repos(ctx, http.MethodPost, "/git/refs", map[string]any{"ref": "refs/heads/" + branch, "sha": built.SHA}, nil)
	}
	return built.SHA, a.repos(ctx, http.MethodPatch, "/git/refs/heads/"+branch, map[string]any{"sha": built.SHA, "force": true}, nil)
}

func proposalBody(files map[string]string) string {
	var b strings.Builder
	b.WriteString("This pull request brings these files, which a mitstack subscription keeps, onto main:\n\n")
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&b, "- `%s`\n", path)
	}
	return b.String()
}
