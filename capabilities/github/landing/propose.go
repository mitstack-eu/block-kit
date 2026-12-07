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
	// Removes names each path main no longer holds once the pull request merges, deleted by the commit that writes Files.
	Removes []string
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
		return ghapi.WaitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	case head == "":
		return p.noMain(ctx, c)
	}
	carried, err := a.carries(ctx, head, p)
	if err != nil {
		return ghapi.WaitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	}
	if carried {
		return nil
	}
	removed, err := a.heldPaths(ctx, head, p.Removes)
	if err != nil {
		return ghapi.WaitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	}
	branch := BranchPrefix(p.Subscription) + p.Name
	trailer := observe.GitHubSubscriptionTrailer(p.Subscription)
	commit, err := a.proposalCommit(ctx, branch, head, p.Title+"\n\n"+trailer, p, removed)
	if err != nil {
		return err
	}
	pr, err := a.pullRequest(ctx, branch, p.Title, proposalBody(p.Files, removed))
	if err != nil {
		return err
	}
	pr.head = commit
	wait, err := a.requiredCheckWait(ctx, pr)
	switch {
	case err != nil:
		return ghapi.WaitOn(err, "%s waits until its checks can be read or it is merged or closed", a.named(pr))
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
		return ghapi.WaitOn(err, "%s cannot be read, so its %s pull request is not proposed yet", p.Repository, p.Name)
	}
	return handler.Wait("%s has no main branch yet, so its %s pull request is not proposed yet", p.Repository, p.Name)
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
		found, err := heldAt(ctx, a.c, a.repo, commit, path)
		if err != nil {
			return nil, err
		}
		if found {
			held = append(held, path)
		}
	}
	return held, nil
}

// proposalCommit returns the branch's commit when it already carries p onto main's head, and otherwise builds one writing p's files and deleting removed, and points the branch at it.
func (a api) proposalCommit(ctx context.Context, branch, head, message string, p Proposal, removed []string) (string, error) {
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
			carried, err := a.carries(ctx, current, p)
			if err != nil || carried {
				return current, err
			}
		}
	}
	changes := make(map[string]*string, len(p.Files)+len(removed))
	for path, content := range p.Files {
		changes[path] = &content
	}
	for _, path := range removed {
		changes[path] = nil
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

func proposalBody(files map[string]string, removed []string) string {
	var b strings.Builder
	b.WriteString("This pull request brings these files, which a mitstack subscription keeps, onto main:\n\n")
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&b, "- `%s`\n", path)
	}
	if len(removed) > 0 {
		b.WriteString("\nIt removes these files from main:\n\n")
		for _, path := range slices.Sorted(slices.Values(removed)) {
			fmt.Fprintf(&b, "- `%s`\n", path)
		}
	}
	return b.String()
}
