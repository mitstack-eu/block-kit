package ghapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// Client is a GitHub REST API client whose Base is already resolved, so it carries no host-trust logic and a test can supply an httptest URL.
type Client struct {
	HTTP  *http.Client
	Base  string
	Token string
	// Holds, when set, answers every call on a token GitHub rate-limited with a RateLimited error, unsent, until the hold ends; nil sends every call.
	Holds *Holds
	// Pace, when set, gives c its clock and paces the git objects c creates in place of the pace every other client in the process shares.
	Pace *ContentPace
}

// NewClient builds a Client from a resolved base URL, a token and an *http.Client where nil uses http.DefaultClient.
func NewClient(baseURL, token string, httpClient *http.Client) *Client {
	return &Client{HTTP: httpClient, Base: baseURL, Token: token}
}

// routeSegments names the fixed segments of the routes this client and landing call, since an owner, repository or branch name reads as a word; any other segment logs as {id}.
var routeSegments = calllog.FixedSegments("access", "actions", "assets", "blobs", "branches", "check-runs", "commits", "contents", "git", "graphql", "heads", "installation", "matching-refs", "merge", "orgs", "permissions", "protection", "public-key", "pulls", "ref", "refs", "releases", "repos", "repositories", "reviews", "rules", "rulesets", "secrets", "status", "topics", "trees", "variables")

var defaultClient = calllog.Client(http.DefaultClient, routeSegments)

// HTTPClient is the client every call on c goes through, writing the call log and, when c has Holds, holding a rate-limited token.
func (c *Client) HTTPClient() *http.Client {
	logged := defaultClient
	if c.HTTP != nil {
		logged = calllog.Client(c.HTTP, routeSegments)
	}
	if c.Holds == nil {
		return logged
	}
	held := *logged
	held.Transport = c.Holds.transport(logged.Transport)
	return &held
}

// quotation matches one string as %q writes it, which is how net/http and its parsers show a Location header or a line of an answer they cannot read.
var quotation = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// unquoted is a cause whose text leaves out every string it quotes.
type unquoted struct{ cause error }

func (e unquoted) Error() string {
	return quotation.ReplaceAllString(e.cause.Error(), `"..."`)
}

func (e unquoted) Unwrap() error {
	return e.cause
}

// withoutAddress returns the cause beneath net/http's error, whose text names the address a redirect ended on, and leaves out what that cause quotes, since GitHub signs a download's address and anyone holding it can read the file.
func withoutAddress(err error) error {
	for named := new(url.Error); errors.As(err, &named); {
		err = named.Err
	}
	return unquoted{err}
}

// SendError wraps the cause of a call on method and path that got no answer, naming a rate-limit hold as one rather than as GitHub unreachable, and never the path or query of the address a redirect ended on.
func SendError(method, path string, err error) error {
	err = withoutAddress(err)
	if errors.Is(err, ErrRateLimited) {
		return fmt.Errorf("ghapi: %s %s: %w", method, path, err)
	}
	return fmt.Errorf("ghapi: github %s %s unreachable: %w", method, path, err)
}

func (c *Client) headers(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
}

// EnsureRepo idempotently creates a private repo and keeps a ruleset on its default branch that refuses every update, force-push and deletion but those of the GitHub App appID names.
func (c *Client) EnsureRepo(ctx context.Context, org, name, appID string) (string, error) {
	app, err := parseAppID(appID)
	if err != nil {
		return "", err
	}
	fullName := org + "/" + name
	repo, err := SafeRepo(fullName)
	if err != nil {
		return "", err
	}

	exists, err := c.repoExists(ctx, repo)
	if err != nil {
		return "", err
	}
	if !exists {
		created, err := c.createRepo(ctx, org, name, "")
		if err != nil && !errors.Is(err, errRepoStands) {
			return "", err
		}
		fullName = cmp.Or(created, fullName)
	}
	if err := c.ensureRuleset(ctx, repo, app); err != nil {
		return "", err
	}
	return fullName, nil
}

func (c *Client) repoExists(ctx context.Context, repo string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/repos/"+repo, nil)
	if err != nil {
		return false, fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return false, SendError(http.MethodGet, "/repos/"+repo, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return false, fmt.Errorf("ghapi: github GET /repos/%s returned %d", repo, resp.StatusCode)
	}
	return resp.StatusCode == http.StatusOK, nil
}

// errRepoStands is GitHub's refusal of a create whose repository reads as there right after, since another call may have created it first.
var errRepoStands = errors.New("the repository stands already")

func (c *Client) createRepo(ctx context.Context, org, name, description string) (string, error) {
	wanted := map[string]any{"name": name, "private": true, "auto_init": true}
	if description != "" {
		wanted["description"] = description
	}
	cresp, err := c.doJSON(ctx, http.MethodPost, "/orgs/"+url.PathEscape(org)+"/repos", wanted)
	if err != nil {
		return "", err
	}
	defer cresp.Body.Close()
	route := "POST /orgs/" + org + "/repos"
	if cresp.StatusCode >= 300 {
		return "", c.createRefused(ctx, route, org+"/"+name, cresp)
	}
	var out struct {
		FullName string `json:"full_name"`
	}
	if err := decodeAnswer(cresp, route, maxRepoBody, &out); err != nil {
		return "", err
	}
	if out.FullName == "" {
		return "", fmt.Errorf("ghapi: github %s answered no full_name", route)
	}
	return out.FullName, nil
}

// createRefused wraps errRepoStands with GitHub's words for a 422 whose repository then reads as there under that very name, and keeps a taken name whose repository reads missing retryable rather than refused.
func (c *Client) createRefused(ctx context.Context, route, repo string, resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil {
		return fmt.Errorf("ghapi: github %s returned %d, and its answer broke off: %w", route, resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity {
		return AnswerError(route, resp.StatusCode, resp.Header, raw, c.Token)
	}
	text := safe.LogSafe(answerMessage(raw), c.Token)
	standing, err := c.ReadRepository(ctx, repo)
	missing := errors.Is(err, ErrRepoNotFound)
	if err != nil && !missing {
		return fmt.Errorf("ghapi: github %s returned %d: %s; reading %s after it: %w", route, resp.StatusCode, text, repo, err)
	}
	if strings.EqualFold(standing.FullName, repo) {
		return fmt.Errorf("%w: %s", errRepoStands, text)
	}
	if missing && strings.Contains(strings.ToLower(text), "already exists") {
		return fmt.Errorf("ghapi: github %s returned %d and %s reads missing: %s", route, resp.StatusCode, repo, text)
	}
	return AnswerError(route, resp.StatusCode, resp.Header, raw, c.Token)
}

// DeleteRepo treats a 404 as success so a teardown can repeat safely.
func (c *Client) DeleteRepo(ctx context.Context, org, name string) error {
	repo, err := SafeRepo(org + "/" + name)
	if err != nil {
		return err
	}

	status, _, raw, err := c.sendDelete(ctx, "/repos/"+repo)
	if err != nil {
		return fmt.Errorf("ghapi: deleting %s: %w", repo, err)
	}
	if status == http.StatusNotFound || status == http.StatusNoContent || status == http.StatusOK {
		return nil
	}
	return fmt.Errorf("ghapi: github DELETE /repos/%s returned %d: %s", repo, status, safe.LogSafe(string(raw), c.Token))
}

// sendDelete returns the body unscrubbed, so a caller must pass it through safe.LogSafe or AnswerError.
func (c *Client) sendDelete(ctx context.Context, path string) (int, http.Header, []byte, error) {
	if err := contract.RefuseWrite(ctx, http.MethodDelete); err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.Base+path, nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return 0, nil, nil, SendError(http.MethodDelete, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, resp.Header, raw, nil
}

const maxFastForwardAttempts = 3

var errStaleBase = errors.New("ghapi: main moved before the ref update")

// CommitFiles makes no commit when the tree is unchanged and replays a lost fast-forward race by rebuilding the tree and commit rather than retrying the PATCH alone.
func (c *Client) CommitFiles(ctx context.Context, repoFullName, message string, files map[string]string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}

	baseSHA, baseTreeSHA, haveBase, err := c.baseCommit(ctx, repo)
	if err != nil {
		return err
	}

	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	entries := make([]map[string]string, 0, len(paths))
	for _, p := range paths {
		entries = append(entries, map[string]string{"path": p, "mode": "100644", "type": "blob", "content": files[p]})
	}

	if !haveBase {
		return c.createMain(ctx, repo, message, entries)
	}
	for attempt := 1; ; attempt++ {
		err = c.commitOnto(ctx, repo, message, entries, baseSHA, baseTreeSHA)
		if !errors.Is(err, errStaleBase) || attempt == maxFastForwardAttempts {
			return err
		}
		baseSHA, baseTreeSHA, haveBase, err = c.baseCommit(ctx, repo)
		if err != nil {
			return err
		}
		if !haveBase {
			return fmt.Errorf("ghapi: main of %s disappeared while replaying a lost fast forward race", repo)
		}
	}
}

func (c *Client) createMain(ctx context.Context, repo, message string, entries []map[string]string) error {
	treeSHA, err := c.postForSHA(ctx, "/repos/"+repo+"/git/trees", map[string]any{"tree": entries})
	if err != nil {
		return err
	}
	commitSHA, err := c.postForSHA(ctx, "/repos/"+repo+"/git/commits", map[string]any{"message": message, "tree": treeSHA})
	if err != nil {
		return err
	}
	return c.createMainRef(ctx, repo, commitSHA)
}

// commitOnto wraps errStaleBase only when GitHub refuses the PATCH as not a fast forward.
func (c *Client) commitOnto(ctx context.Context, repo, message string, entries []map[string]string, baseSHA, baseTreeSHA string) error {
	treeSHA, err := c.postForSHA(ctx, "/repos/"+repo+"/git/trees", map[string]any{"tree": entries, "base_tree": baseTreeSHA})
	if err != nil {
		return err
	}
	if treeSHA == baseTreeSHA {
		return nil
	}
	commitSHA, err := c.postForSHA(ctx, "/repos/"+repo+"/git/commits", map[string]any{"message": message, "tree": treeSHA, "parents": []string{baseSHA}})
	if err != nil {
		return err
	}
	path := "/repos/" + repo + "/git/refs/heads/main"
	status, header, raw, err := c.sendJSON(ctx, http.MethodPatch, path, map[string]any{"sha": commitSHA})
	if err != nil {
		return err
	}
	if status < 300 {
		return nil
	}
	if status == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(raw), "fast forward") {
		return fmt.Errorf("%w: github PATCH %s lost the fast forward race: %s", errStaleBase, path, safe.LogSafe(raw, c.Token))
	}
	return AnswerError("PATCH "+path, status, header, []byte(raw), c.Token)
}

// baseCommit reports haveBase false for an empty repo with no heads/main ref yet.
func (c *Client) baseCommit(ctx context.Context, repo string) (commitSHA, treeSHA string, haveBase bool, err error) {
	commitSHA, haveBase, err = c.branchRef(ctx, repo, "main")
	if err != nil || !haveBase {
		return "", "", false, err
	}
	treeSHA, err = c.commitTree(ctx, repo, commitSHA)
	if err != nil {
		return "", "", false, err
	}
	return commitSHA, treeSHA, true, nil
}

// postForSHA reads the whole answer, since a create-tree answer lists every root entry of the new tree.
func (c *Client) postForSHA(ctx context.Context, path string, payload any) (string, error) {
	route := "POST " + path
	resp, err := c.doJSON(ctx, http.MethodPost, path, payload)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", AnswerError(route, resp.StatusCode, resp.Header, raw, c.Token)
	}
	var out struct {
		SHA string `json:"sha"`
	}
	if err := decodeAnswer(resp, route, maxTreeBody, &out); err != nil {
		return "", err
	}
	return c.answeredSHA(route, out.SHA)
}

// answeredSHA refuses a SHA from GitHub's answer to route that is not a full lowercase hex SHA, so an empty or cut-off one never reaches the next call.
func (c *Client) answeredSHA(route, sha string) (string, error) {
	if !fullSHA.MatchString(sha) {
		quoted := safe.LogSafe(sha, c.Token)
		if len(quoted) > maxQuotedSHA {
			quoted = quoted[:maxQuotedSHA] + "..."
		}
		return "", fmt.Errorf("ghapi: github %s answered SHA %q, want a full lowercase hex SHA", route, quoted)
	}
	return sha, nil
}

// maxQuotedSHA keeps an error short when an answer's sha field holds far more than a SHA.
const maxQuotedSHA = 80

// decodeAnswer decodes a whole answer into v and refuses one longer than limit rather than decode a cut-off copy.
func decodeAnswer(resp *http.Response, route string, limit int64, v any) error {
	raw, err := bounded.Read(resp, route, limit)
	if err != nil {
		return fmt.Errorf("ghapi: %w", err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("ghapi: decode the answer to %s: %w", route, err)
	}
	return nil
}

func (c *Client) patch(ctx context.Context, path string, payload any) error {
	status, header, raw, err := c.sendJSON(ctx, http.MethodPatch, path, payload)
	if err != nil {
		return err
	}
	if status >= 300 {
		return AnswerError("PATCH "+path, status, header, []byte(raw), c.Token)
	}
	return nil
}

// sendJSON returns the body unscrubbed, so a caller must pass it through safe.LogSafe or AnswerError.
func (c *Client) sendJSON(ctx context.Context, method, path string, payload any) (int, http.Header, string, error) {
	resp, err := c.doJSON(ctx, method, path, payload)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, resp.Header, string(raw), nil
}

// SetVariable validates name before any HTTP call, falls back to PATCH on a 409, and on an ambiguous 422 patches only when the message says "already exists".
func (c *Client) SetVariable(ctx context.Context, repoFullName, name, value string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	name, err = SafeVariableName(name)
	if err != nil {
		return err
	}

	resp, err := c.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/actions/variables", map[string]any{
		"name":  name,
		"value": value,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		return nil
	}
	route := "POST /repos/" + repo + "/actions/variables"
	if resp.StatusCode != http.StatusConflict && resp.StatusCode != http.StatusUnprocessableEntity {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return AnswerError(route, resp.StatusCode, resp.Header, raw, c.Token)
	}
	if resp.StatusCode == http.StatusUnprocessableEntity {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		var body struct {
			Message string `json:"message"`
		}
		if jsonErr := json.Unmarshal(raw, &body); jsonErr != nil || !strings.Contains(strings.ToLower(body.Message), "already exists") {
			return AnswerError(route, resp.StatusCode, resp.Header, raw, c.Token)
		}
	}

	return c.patch(ctx, "/repos/"+repo+"/actions/variables/"+name, map[string]any{
		"name":  name,
		"value": value,
	})
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	if err := contract.RefuseWrite(ctx, method); err != nil {
		return nil, fmt.Errorf("ghapi: %s %s: %w", method, path, err)
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("ghapi: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return nil, SendError(method, path, err)
	}
	return resp, nil
}
