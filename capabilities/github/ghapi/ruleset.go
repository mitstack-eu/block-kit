package ghapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/callhold"
)

// ErrNoAppID is returned by EnsureRepo given no GitHub App id, before it sends any request.
var ErrNoAppID = errors.New("ghapi: no GitHub App id was given, so the ruleset on main cannot name mitstack's GitHub App as its one bypass actor; pass the request's App id, which AppID reads")

// rulesetName is how EnsureRepo finds its ruleset, so a renamed one is left behind beside a new one.
const rulesetName = "mitstack: main takes pushes from mitstack's GitHub App alone"

const (
	maxRulesetBody  = 256 << 10
	maxRulesetsBody = 1 << 20
)

type ruleset struct {
	ID           int64         `json:"id,omitempty"`
	Name         string        `json:"name"`
	Target       string        `json:"target"`
	Enforcement  string        `json:"enforcement"`
	Conditions   conditions    `json:"conditions"`
	Rules        []rule        `json:"rules"`
	BypassActors []bypassActor `json:"bypass_actors"`
}

type conditions struct {
	RefName struct {
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	} `json:"ref_name"`
}

type rule struct {
	Type       string          `json:"type"`
	Parameters *ruleParameters `json:"parameters,omitempty"`
}

type ruleParameters struct {
	UpdateAllowsFetchAndMerge bool `json:"update_allows_fetch_and_merge"`
}

type bypassActor struct {
	ActorID    int64  `json:"actor_id"`
	ActorType  string `json:"actor_type"`
	BypassMode string `json:"bypass_mode"`
}

// parseAppID refuses anything but a positive whole number, since GitHub names an App bypass actor by its numeric id.
func parseAppID(appID string) (int64, error) {
	if appID == "" {
		return 0, ErrNoAppID
	}
	id, err := strconv.ParseInt(appID, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("ghapi: GitHub App id %q is not a positive whole number, so the ruleset on main cannot name the App", appID)
	}
	return id, nil
}

// mainRuleset refuses updates, force-pushes and deletion of the default branch to all but the App, which bypasses it on every push.
func mainRuleset(appID int64) ruleset {
	r := ruleset{
		Name:        rulesetName,
		Target:      "branch",
		Enforcement: "active",
		Rules: []rule{
			{Type: "update", Parameters: &ruleParameters{}},
			{Type: "non_fast_forward"},
			{Type: "deletion"},
		},
		BypassActors: []bypassActor{{ActorID: appID, ActorType: "Integration", BypassMode: "always"}},
	}
	r.Conditions.RefName.Include = []string{"~DEFAULT_BRANCH"}
	r.Conditions.RefName.Exclude = []string{}
	return r
}

// matches ignores the order GitHub lists rules in, and reads an update rule with no parameters as refusing fetch and merge.
func (r ruleset) matches(want ruleset) bool {
	return r.Target == want.Target && r.Enforcement == want.Enforcement &&
		slices.Equal(r.Conditions.RefName.Include, want.Conditions.RefName.Include) &&
		len(r.Conditions.RefName.Exclude) == 0 &&
		slices.Equal(r.BypassActors, want.BypassActors) &&
		slices.Equal(ruleTypes(r.Rules), ruleTypes(want.Rules))
}

// ruleTypes marks an update rule allowing fetch and merge apart, so it never equals the plain update rule.
func ruleTypes(rules []rule) []string {
	types := make([]string, 0, len(rules))
	for _, r := range rules {
		t := r.Type
		if r.Parameters != nil && r.Parameters.UpdateAllowsFetchAndMerge {
			t += "+fetch-and-merge"
		}
		types = append(types, t)
	}
	slices.Sort(types)
	return types
}

// listAgainWaits is how many waits the listings after a failed create have between them, few because a create GitHub refuses for good waits through them all before its message is reported.
const listAgainWaits = 3

// ensureRuleset creates the main ruleset when repo has none of its name, replaces one that differs, writes nothing when it matches, and takes a failed create for another call's success once a listing shows the ruleset.
func (c *Client) ensureRuleset(ctx context.Context, repo string, appID int64) error {
	want := mainRuleset(appID)
	path := "/repos/" + repo + "/rulesets"
	id, err := c.mainRulesetID(ctx, path)
	if err != nil {
		return err
	}
	if id == 0 {
		status, failed := c.sendRuleset(ctx, http.MethodPost, path, want, http.StatusCreated)
		if failed == nil || limitsRate(status, failed) || errors.Is(failed, contract.ErrReadOnly) {
			return failed
		}
		if id, err = c.rulesetAfterFailedCreate(ctx, path); err != nil {
			return fmt.Errorf("%w; looked again because the ruleset's create failed: %v", err, failed)
		}
		if id == 0 {
			return failed
		}
	}
	path += "/" + strconv.FormatInt(id, 10)
	var held ruleset
	if err := c.getJSON(ctx, path, maxRulesetBody, &held); err != nil {
		return err
	}
	if held.matches(want) {
		return nil
	}
	_, err = c.sendRuleset(ctx, http.MethodPut, path, want, http.StatusOK)
	return err
}

// limitsRate reads a create GitHub turned away for its rate limit, after which more requests would only spend more of it.
func limitsRate(status int, err error) bool {
	return status == http.StatusTooManyRequests || status == http.StatusForbidden && !errors.As(err, new(*handler.Refused))
}

// rulesetAfterFailedCreate lists until the main ruleset shows, and is 0 when no listing shows it or the next wait would pass ctx's deadline.
func (c *Client) rulesetAfterFailedCreate(ctx context.Context, path string) (int64, error) {
	pace := c.pace()
	for n := range listAgainWaits {
		if id, err := c.mainRulesetID(ctx, path); err != nil || id != 0 {
			return id, err
		}
		wait := callhold.Grow(time.Second, 4*time.Second, n)
		if deadline, ok := ctx.Deadline(); ok && deadline.Before(pace.now().Add(wait)) {
			return 0, nil
		}
		if err := pace.sleep(ctx, wait); err != nil {
			return 0, fmt.Errorf("ghapi: waiting %v to list the rulesets again: %w", wait, err)
		}
	}
	return c.mainRulesetID(ctx, path)
}

// mainRulesetID is the id of the ruleset EnsureRepo keeps, and 0 when the repository has none.
func (c *Client) mainRulesetID(ctx context.Context, path string) (int64, error) {
	var listed []ruleset
	if err := c.getJSON(ctx, path+"?includes_parents=false&per_page=100", maxRulesetsBody, &listed); err != nil {
		return 0, err
	}
	i := slices.IndexFunc(listed, func(r ruleset) bool { return r.Name == rulesetName })
	if i < 0 {
		return 0, nil
	}
	return listed[i].ID, nil
}

// sendRuleset returns the status GitHub answered, and 0 when it answered none.
func (c *Client) sendRuleset(ctx context.Context, method, path string, r ruleset, want int) (int, error) {
	resp, err := c.doJSON(ctx, method, path, r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return resp.StatusCode, AnswerError(method+" "+path, resp.StatusCode, resp.Header, raw, c.Token)
	}
	return resp.StatusCode, nil
}

// getJSON decodes a 200 answer into v, failing on any other status, and get refuses one longer than limit.
func (c *Client) getJSON(ctx context.Context, path string, limit int64, v any) error {
	route := "GET " + path
	status, raw, header, err := c.get(ctx, path, limit)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return AnswerError(route, status, header, raw[:min(len(raw), 4<<10)], c.Token)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("ghapi: decode the answer to %s: %w", route, err)
	}
	return nil
}
