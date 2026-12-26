package ghapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// ErrBranchMoved is wrapped by MoveBranch when the branch no longer stands where the move starts, so its caller reads the branch again before it writes.
var ErrBranchMoved = errors.New("ghapi: the branch no longer stands where the move starts")

// BranchMove points Branch at commit To, From being the commit its caller read there, or "" for a branch it found missing.
type BranchMove struct {
	Branch, From, To string
}

// updateRefsMutation moves a ref only from its beforeOid, which no REST route compares.
const updateRefsMutation = `mutation($input: UpdateRefsInput!) { updateRefs(input: $input) { clientMutationId } }`

// MoveBranch moves the branch only while it stands at m.From, whatever history m.To has, answering nil for one already at m.To and wrapping ErrBranchMoved for one another caller changed.
func MoveBranch(ctx context.Context, c *Client, repoFullName string, m BranchMove) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	if err := m.check(); err != nil {
		return err
	}
	write := m.advance
	if m.From == "" {
		write = m.create
	}
	refused, err := write(ctx, c, repo)
	if err != nil || refused == "" {
		return err
	}
	return m.explain(ctx, c, repo, refused)
}

func (m BranchMove) check() error {
	if err := checkBranch(m.Branch); err != nil {
		return err
	}
	if m.From != "" {
		if err := CheckRevision(m.From); err != nil {
			return err
		}
	}
	return CheckRevision(m.To)
}

func (m BranchMove) ref() string { return "refs/heads/" + m.Branch }

// create returns GitHub's words when it refuses the new ref, which it does for one that exists.
func (m BranchMove) create(ctx context.Context, c *Client, repo string) (refused string, err error) {
	path := "/repos/" + repo + "/git/refs"
	status, _, raw, err := c.sendJSON(ctx, http.MethodPost, path, map[string]any{"ref": m.ref(), "sha": m.To})
	if err != nil || status < http.StatusMultipleChoices {
		return "", err
	}
	text := refusalText("POST "+path, status, []byte(raw), c.Token)
	if status != http.StatusUnprocessableEntity {
		return "", errors.New("ghapi: " + text)
	}
	return text, nil
}

// refusalText is GitHub's words for a call to route it refused with status.
func refusalText(route string, status int, raw []byte, token string) string {
	return fmt.Sprintf("github %s returned %d: %s", route, status, safe.LogSafe(answerMessage(raw), token))
}

// advance returns GitHub's words when it refuses the move, which it answers under a 200.
func (m BranchMove) advance(ctx context.Context, c *Client, repo string) (refused string, err error) {
	var repository struct {
		NodeID string `json:"node_id"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo, maxRepoBody, &repository); err != nil {
		return "", err
	}
	if repository.NodeID == "" {
		return "", fmt.Errorf("ghapi: GET /repos/%s answered no node ID", repo)
	}
	update := map[string]any{"name": m.ref(), "beforeOid": m.From, "afterOid": m.To, "force": true}
	input := map[string]any{"repositoryId": repository.NodeID, "refUpdates": []any{update}}
	const route = "POST /graphql"
	resp, err := c.doJSON(ctx, http.MethodPost, "/graphql", map[string]any{"query": updateRefsMutation, "variables": map[string]any{"input": input}})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusMultipleChoices {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", errors.New("ghapi: " + refusalText(route, resp.StatusCode, raw, c.Token))
	}
	var answer struct {
		Data struct {
			UpdateRefs *struct{} `json:"updateRefs"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := decodeAnswer(resp, route, maxRepoBody, &answer); err != nil {
		return "", err
	}
	if len(answer.Errors) == 0 && answer.Data.UpdateRefs != nil {
		return "", nil
	}
	words := make([]string, 0, len(answer.Errors))
	for _, e := range answer.Errors {
		words = append(words, strings.TrimSpace(e.Type+" "+e.Message))
	}
	if len(words) == 0 {
		words = append(words, "neither a move nor a reason")
	}
	return "github " + route + " answered: " + safe.LogSafe(strings.Join(words, "; "), c.Token), nil
}

// explain reads where the branch stands after a refusal, since GitHub answers a lost race, a move it already made and a rule that forbids the write alike.
func (m BranchMove) explain(ctx context.Context, c *Client, repo, refused string) error {
	head, err := c.BranchHead(ctx, repo, m.Branch)
	if err != nil {
		return fmt.Errorf("ghapi: %s; reading %s of %s after it: %w", refused, m.Branch, repo, err)
	}
	// A read can trail another caller's write, and GitHub's words name that for a create alone.
	taken := m.From == "" && strings.Contains(strings.ToLower(refused), "already exists")
	switch {
	case head == m.To:
		return nil
	case head != m.From || taken:
		return fmt.Errorf("%w: %s of %s: %s", ErrBranchMoved, m.Branch, repo, refused)
	}
	return fmt.Errorf("ghapi: %s of %s was not moved: %s", m.Branch, repo, refused)
}
