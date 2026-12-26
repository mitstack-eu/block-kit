package ghapi_test

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
)

func TestMoveBranch(t *testing.T) {
	const branch = "generated/site"
	refs, ref, graph := post(gitops+"/git/refs"), get(gitops+"/git/ref/heads/"+branch), post("/graphql")
	repository := reply{body: `{"node_id":"R_kgDOgitops","full_name":"acme/gitops","default_branch":"main"}`}
	stands := func(sha string) reply { return reply{body: `{"object":{"sha":"` + sha + `"}}`} }
	taken := reply{http.StatusUnprocessableEntity, `{"message":"Reference already exists"}`}
	stale := reply{body: `{"data":{"updateRefs":null},"errors":[{"type":"UNPROCESSABLE","message":"stale for {auth}"}]}`}
	move := func(m ghapi.BranchMove) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return nil, ghapi.MoveBranch(context.Background(), c, revRepo, m) }
	}
	create := move(ghapi.BranchMove{Branch: branch, To: shaNewCommit})
	advance := move(ghapi.BranchMove{Branch: branch, From: shaBase, To: shaNewCommit})
	sent := func(key, want string) func(t *testing.T, f *fakeGitHub) {
		return func(t *testing.T, f *fakeGitHub) {
			if got := f.bodies(key); len(got) != 1 || !reflect.DeepEqual(got[0], jsonBody(t, want)) {
				t.Errorf("%s bodies = %v, want once %s", key, got, want)
			}
		}
	}
	moving := func(answer reply, after ...reply) map[string][]reply {
		routes := map[string][]reply{get(gitops): {repository}, graph: {answer}}
		if len(after) > 0 {
			routes[ref] = after
		}
		return routes
	}
	compared, readAgain := []string{get(gitops), graph}, []string{get(gitops), graph, ref}

	runAPICases(t, []apiCase{
		{name: "a branch that is not there is created", routes: map[string][]reply{refs: {{http.StatusCreated, `{}`}}},
			call: create, requests: []string{refs}, check: sent(refs, `{"ref":"refs/heads/generated/site","sha":"`+shaNewCommit+`"}`)},
		{name: "a branch another call created first is left alone", routes: map[string][]reply{refs: {taken}, ref: {stands(shaBase)}},
			call: create, err: ghapi.ErrBranchMoved, retryable: true, requests: []string{refs, ref}},
		{name: "a branch another call created first and a late read misses is no final refusal", routes: map[string][]reply{refs: {taken}, ref: {notFound}},
			call: create, err: ghapi.ErrBranchMoved, retryable: true, requests: []string{refs, ref}},
		{name: "a create sent again after its answer was lost is done", routes: map[string][]reply{refs: {taken}, ref: {stands(shaNewCommit)}},
			call: create, requests: []string{refs, ref}},
		{name: "a create a rule forbids keeps GitHub's refusal", routes: map[string][]reply{refs: {{http.StatusUnprocessableEntity, `{"message":"Repository rule violations found"}`}}, ref: {notFound}},
			call: create, err: errAny, notErr: ghapi.ErrBranchMoved, retryable: true, errHas: "Repository rule violations found", requests: []string{refs, ref}},
		{name: "a branch still where it was read moves, whatever history the new commit has", routes: moving(reply{body: `{"data":{"updateRefs":{"clientMutationId":null}}}`}),
			call: advance, requests: compared, check: sent(graph, `{"query":"mutation($input: UpdateRefsInput!) { updateRefs(input: $input) { clientMutationId } }","variables":{"input":{"repositoryId":"R_kgDOgitops",`+
				`"refUpdates":[{"name":"refs/heads/generated/site","beforeOid":"`+shaBase+`","afterOid":"`+shaNewCommit+`","force":true}]}}}`)},
		{name: "a branch another call moved is left alone", routes: moving(stale, stands(shaRev2)),
			call: advance, err: ghapi.ErrBranchMoved, retryable: true, requests: readAgain},
		{name: "a branch another call deleted stays deleted", routes: moving(stale, notFound),
			call: advance, err: ghapi.ErrBranchMoved, retryable: true, requests: readAgain},
		{name: "a move sent again after its answer was lost is done", routes: moving(stale, stands(shaNewCommit)),
			call: advance, requests: readAgain},
		{name: "a refusal that leaves the branch where it was keeps GitHub's words", routes: moving(stale, stands(shaBase)),
			call: advance, err: errAny, notErr: ghapi.ErrBranchMoved, retryable: true, errHas: "stale for", requests: readAgain},
		{name: "an answer that names neither a move nor a refusal is no move", routes: moving(reply{body: `{"data":{"updateRefs":null}}`}, stands(shaBase)),
			call: advance, err: errAny, notErr: ghapi.ErrBranchMoved, retryable: true, errHas: "/graphql", requests: readAgain},
		{name: "a failed call is an error GitHub's status names", routes: moving(reply{http.StatusBadGateway, `{"message":"for {auth}"}`}),
			call: advance, err: errAny, retryable: true, errHas: "returned 502", requests: compared},
		{name: "a call GitHub forbids keeps GitHub's words", routes: moving(reply{http.StatusForbidden, `{"message":"Resource not accessible by integration for {auth}"}`}),
			call: advance, err: errAny, notErr: ghapi.ErrBranchMoved, retryable: true, errHas: "returned 403: Resource not accessible by integration", requests: compared},
		{name: "a repository without a node ID is not moved", routes: map[string][]reply{get(gitops): {{body: `{"full_name":"acme/gitops","default_branch":"main"}`}}},
			call: advance, err: errAny, retryable: true, errHas: "node ID", requests: compared[:1]},
		{name: "a short commit ID is refused before any request", call: move(ghapi.BranchMove{Branch: branch, From: "0b95b71", To: shaNewCommit}), err: errAny, errHas: "0b95b71"},
		{name: "a branch that climbs out of the refs is refused before any request", call: move(ghapi.BranchMove{Branch: "a/../main", To: shaNewCommit}), err: errAny, errHas: "branch"},
		{name: "a read-only context writes nothing", err: contract.ErrReadOnly, call: func(c *ghapi.Client) (any, error) {
			return nil, ghapi.MoveBranch(contract.WithReadOnly(context.Background()), c, revRepo, ghapi.BranchMove{Branch: branch, To: shaNewCommit})
		}},
	})
}
