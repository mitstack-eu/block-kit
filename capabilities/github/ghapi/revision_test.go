package ghapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	revRepo    = "acme/gitops"
	shaRev1    = "ef663767a3d60390831d0518763e341592dcbcb3"
	shaRev2    = "ec31b1e77e397c40f195af031457e9f5ac78ddb4"
	shaParent  = "edfab415e1ed0dd187f07d1ba43f677bdbbbc67e"
	shaUnknown = "4a88c839bf17a3e423b10408b6c056b2dd61d950"
	sha256Rev  = "f807e527f163f8bc44c4b002454a7f0236e520c97386e8c31a2924c81cc26d22"
)

type file struct {
	content []byte
	ok      bool
}

type commitInfo struct {
	parent string
	paths  []string
}

func TestHeadCommit_AndReadFileAt(t *testing.T) {
	const content = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app-alpha\n  annotations:\n    mitstack.dev/cluster: k3s-fsn1\n"
	head := func(c *ghapi.Client) (any, error) { return c.HeadCommit(context.Background(), revRepo) }
	read := func(path string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			b, ok, err := c.ReadFileAt(context.Background(), revRepo, shaRev1, path)
			return file{b, ok}, err
		}
	}
	mainRef := get(gitops + "/git/ref/heads/main")
	contents := func(escaped string) string { return get(gitops + "/contents/" + escaped + "?ref=" + shaRev1) }
	runAPICases(t, []apiCase{
		{name: "HeadCommit returns the commit main points at", routes: map[string][]reply{mainRef: {{body: `{"ref":"refs/heads/main","object":{"sha":"` + shaRev2 + `","type":"commit"}}`}}},
			call: head, want: shaRev2, requests: []string{mainRef}},
		{name: "HeadCommit is empty when the repository has no main yet", routes: map[string][]reply{mainRef: {notFound}},
			call: head, want: "", requests: []string{mainRef}},
		{name: "HeadCommit fails on any other status", routes: map[string][]reply{mainRef: {{http.StatusInternalServerError, `{"message":"failure for {auth}"}`}}},
			call: head, want: "", err: errAny, errHas: "returned 500", requests: []string{mainRef}},
		{name: "HeadCommit refuses a ref answer past its bound, naming the call and the bound",
			routes: map[string][]reply{mainRef: {{body: `{"object":{"sha":"` + shaRev2 + `"},"padding":"` + strings.Repeat("a", 8<<10) + `"}`}}},
			call:   head, want: "", err: errAny, errHas: "GET " + gitops + "/git/ref/heads/main: the answer is longer than 8192 bytes", requests: []string{mainRef}},
		{name: "HeadCommit reads a ref answer of exactly its bound", routes: map[string][]reply{mainRef: {{body: paddedTo(`"object":{"sha":"`+shaRev2+`"}`, 8<<10)}}},
			call: head, want: shaRev2, requests: []string{mainRef}},
		{name: "BranchHead returns the commit a named branch points at", routes: map[string][]reply{get(gitops + "/git/ref/heads/release/v2"): {{body: `{"object":{"sha":"` + shaRev2 + `"}}`}}},
			call: branchHead("release/v2"), want: shaRev2, requests: []string{get(gitops + "/git/ref/heads/release/v2")}},
		{name: "BranchHead escapes each segment of the branch", routes: map[string][]reply{get(gitops + "/git/ref/heads/feat/a%20b%23c"): {{body: `{"object":{"sha":"` + shaRev2 + `"}}`}}},
			call: branchHead("feat/a b#c"), want: shaRev2, requests: []string{get(gitops + "/git/ref/heads/feat/a%20b%23c")}},
		{name: "BranchHead is empty when the branch does not exist yet", routes: map[string][]reply{get(gitops + "/git/ref/heads/trunk"): {notFound}},
			call: branchHead("trunk"), want: "", requests: []string{get(gitops + "/git/ref/heads/trunk")}},
		{name: "BranchHead refuses an empty branch before any request", call: branchHead(""), want: "", err: errAny, errHas: "branch"},
		{name: "BranchHead refuses a branch that climbs out of the refs before any request", call: branchHead("a/../../orgs"), want: "", err: errAny, errHas: "branch"},
		{name: "ReadFileAt returns the decoded content at the revision",
			routes: map[string][]reply{contents("apps/app-alpha/namespace.yaml"): {{body: `{"type":"file","encoding":"base64","content":` + quote(wrappedBase64(content)) + `}`}}},
			call:   read("apps/app-alpha/namespace.yaml"), want: file{[]byte(content), true}, requests: []string{contents("apps/app-alpha/namespace.yaml")}},
		{name: "ReadFileAt reads a 404 as an absent path and no error", routes: map[string][]reply{},
			call: read("apps/app-alpha/gone.yaml"), want: file{}, requests: []string{contents("apps/app-alpha/gone.yaml")}},
		{name: "ReadFileAt fails on any other status", routes: map[string][]reply{contents("a.yaml"): {{http.StatusForbidden, `{"message":"failure for {auth}"}`}}},
			call: read("a.yaml"), want: file{}, err: errAny, errHas: "returned 403", requests: []string{contents("a.yaml")}},
		{name: "ReadFileAt escapes each path segment so none is cut off or turned into a query",
			routes: map[string][]reply{contents("apps/my%20app/a%23b%3Fc=d.yaml"): {{body: `{"type":"file","encoding":"base64","content":"eA=="}`}}},
			call:   read("apps/my app/a#b?c=d.yaml"), want: file{[]byte("x"), true}, requests: []string{contents("apps/my%20app/a%23b%3Fc=d.yaml")}},
	})
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, "\n", `\n`) + `"` }

func branchHead(branch string) func(c *ghapi.Client) (any, error) {
	return func(c *ghapi.Client) (any, error) { return c.BranchHead(context.Background(), revRepo, branch) }
}

func TestHeadCommit_CutsARefusalPastItsBoundToTheBound(t *testing.T) {
	ref := get(gitops + "/git/ref/heads/main")
	f := &fakeGitHub{routes: map[string][]reply{ref: {{http.StatusInternalServerError, `{"message":"` + strings.Repeat("a", 8<<10) + `TAIL"}`}}}}

	_, err := serve(t, f).HeadCommit(context.Background(), revRepo)

	if err == nil || !strings.Contains(err.Error(), "returned 500") || strings.Contains(err.Error(), "TAIL") {
		t.Errorf("HeadCommit on a 500 longer than its bound = %v, want the refusal with its text cut to the bound", err)
	}
}

func TestCommitChanges(t *testing.T) {
	parentCommit, listing, trees, commits := get(gitops+"/git/commits/"+shaParent), get(gitops+"/git/trees/"+shaParentTree+"?recursive=1"), post(gitops+"/git/trees"), post(gitops+"/git/commits")
	blobs, update, create := post(gitops+"/git/blobs"), patch(gitops+"/git/refs/heads/main"), post(gitops+"/git/refs")
	onParent := func(extra map[string][]reply) map[string][]reply {
		routes := map[string][]reply{parentCommit: {{body: `{"tree":{"sha":"` + shaParentTree + `"}}`}}, listing: {{body: listingOf(shaParentTree, map[string]string{"apps/app-alpha/old.yaml": "old\n"})}},
			trees: {{http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}}, commits: {{http.StatusCreated, `{"sha":"` + shaNewCommit + `"}`}}}
		for k, v := range extra {
			routes[k] = v
		}
		return routes
	}
	onto := func(parent string, changes map[string]*string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.CommitChanges(context.Background(), revRepo, parent, "app-alpha: update", changes)
		}
	}
	one := map[string]*string{"a.yaml": strp("a\n")}
	notFastForward := reply{http.StatusUnprocessableEntity, `{"message":"Update is not a fast forward","documentation_url":"https://docs.github.com/rest/git/refs#update-a-reference"}`}
	wantBodies := func(want map[string]string) func(t *testing.T, f *fakeGitHub) {
		return func(t *testing.T, f *fakeGitHub) {
			for key, raw := range want {
				if got := f.bodies(key); len(got) != 1 || !reflect.DeepEqual(got[0], jsonBody(t, raw)) {
					t.Errorf("%s bodies = %v, want once %s", key, got, raw)
				}
			}
		}
	}
	runAPICases(t, []apiCase{
		{name: "it lands one fast-forward commit on the parent, uploading the written path's blob and deleting a path with no upload", routes: onParent(map[string][]reply{update: {{}}}),
			call: onto(shaParent, map[string]*string{"apps/app-alpha/deploy.yaml": strp("image: v2\n"), "apps/app-alpha/old.yaml": nil}),
			want: shaNewCommit, requests: []string{parentCommit, listing, blobs, trees, commits, update},
			check: wantBodies(map[string]string{
				blobs: blobBody("image: v2\n"),
				trees: `{"base_tree":"` + shaParentTree + `","tree":[{"path":"apps/app-alpha/deploy.yaml","mode":"100644","type":"blob","sha":"` + blobSHA("image: v2\n") + `"},` +
					`{"path":"apps/app-alpha/old.yaml","mode":"100644","type":"blob","sha":null}]}`,
				commits: `{"message":"app-alpha: update","tree":"` + shaNewTree + `","parents":["` + shaParent + `"]}`,
				update:  `{"sha":"` + shaNewCommit + `"}`,
			})},
		{name: "an update rewriting one of the files main holds uploads that file alone and names only its blob SHA in the tree",
			routes: onParent(map[string][]reply{listing: {{body: listingOf(shaParentTree, map[string]string{"a.yaml": "a\n", "b.yaml": "b\n"})}}, update: {{}}}),
			call:   onto(shaParent, map[string]*string{"a.yaml": strp("a\n"), "b.yaml": strp("b2\n")}), want: shaNewCommit, requests: []string{parentCommit, listing, blobs, trees, commits, update},
			check: wantBodies(map[string]string{blobs: blobBody("b2\n"), trees: `{"base_tree":"` + shaParentTree + `","tree":[{"path":"b.yaml","mode":"100644","type":"blob","sha":"` + blobSHA("b2\n") + `"}]}`})},
		{name: "an update writing only what main already holds sends no blob, tree or commit and returns the parent",
			routes: onParent(map[string][]reply{listing: {{body: listingOf(shaParentTree, map[string]string{"a.yaml": "a\n"})}}}),
			call:   onto(shaParent, one), want: shaParent, requests: []string{parentCommit, listing}},
		{name: "an empty parent creates main from uploaded blobs", routes: onParent(map[string][]reply{create: {{status: http.StatusCreated}}}),
			call: onto("", one), want: shaNewCommit, requests: []string{blobs, trees, commits, create},
			check: wantBodies(map[string]string{
				blobs:   blobBody("a\n"),
				trees:   `{"tree":[{"path":"a.yaml","mode":"100644","type":"blob","sha":"` + blobSHA("a\n") + `"}]}`,
				commits: `{"message":"app-alpha: update","tree":"` + shaNewTree + `","parents":[]}`,
				create:  `{"ref":"refs/heads/main","sha":"` + shaNewCommit + `"}`,
			})},
		{name: "a create-tree answer over 8 KiB still sends the tree's SHA to the commit", routes: onParent(map[string][]reply{trees: {{http.StatusCreated, treeAnswer(shaNewTree, 48)}}, update: {{}}}),
			call: onto(shaParent, one), want: shaNewCommit, requests: []string{parentCommit, listing, blobs, trees, commits, update}, check: sentTree(commits, shaNewTree)},
		{name: "a first commit sends the tree's SHA from a create-tree answer over 8 KiB", routes: onParent(map[string][]reply{trees: {{http.StatusCreated, treeAnswer(shaNewTree, 48)}},
			create: {{status: http.StatusCreated}}}), call: onto("", one), want: shaNewCommit, requests: []string{blobs, trees, commits, create}, check: sentTree(commits, shaNewTree)},
		{name: "a create-tree answer past the bound is an error that names its route, and nothing is committed",
			routes: onParent(map[string][]reply{trees: {{http.StatusCreated, `{"sha":"` + shaNewTree + `","padding":"` + strings.Repeat("a", 32<<20) + `"}`}}}),
			call:   onto(shaParent, one), want: "", err: errAny, errHas: "POST " + gitops + "/git/trees", requests: []string{parentCommit, listing, blobs, trees}},
		{name: "a parent commit answer over 8 KiB still yields its tree", routes: onParent(map[string][]reply{parentCommit: {{body: longCommit(shaParent, shaParentTree)}}, update: {{}}}),
			call: onto(shaParent, one), want: shaNewCommit, requests: []string{parentCommit, listing, blobs, trees, commits, update}, check: sentTree(commits, shaNewTree)},
		{name: "a parent commit answer past the bound is an error naming the call and the bound, and nothing is built",
			routes: onParent(map[string][]reply{parentCommit: {{body: `{"tree":{"sha":"` + shaParentTree + `"},"padding":"` + strings.Repeat("a", 32<<20) + `"}`}}}),
			call:   onto(shaParent, one), want: "", err: errAny, errHas: "GET " + gitops + "/git/commits/" + shaParent + ": the answer is longer than 33554432 bytes", requests: []string{parentCommit}},
		{name: "a parent tree listing GitHub fails is an error, and nothing is uploaded or committed",
			routes: onParent(map[string][]reply{listing: {{http.StatusInternalServerError, `{"message":"failure for {auth}"}`}}}),
			call:   onto(shaParent, one), want: "", err: errAny, errHas: "returned 500", requests: []string{parentCommit, listing}},
		{name: "a tree GitHub answers with the parent's own tree makes no commit and returns the parent", routes: onParent(map[string][]reply{trees: {{http.StatusCreated, `{"sha":"` + shaParentTree + `"}`}}}),
			call: onto(shaParent, one), want: shaParent, requests: []string{parentCommit, listing, blobs, trees}},
		{name: "a parent that is no longer the tip wraps ErrNotFastForward and does not replay", routes: onParent(map[string][]reply{update: {notFastForward}}),
			call: onto(shaParent, one), want: shaNewCommit, err: ghapi.ErrNotFastForward, requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "a parent that stops being the tip at the same moment wraps ErrNotFastForward and does not replay", routes: onParent(map[string][]reply{update: {lostAtOnce}}),
			call: onto(shaParent, one), want: shaNewCommit, err: ghapi.ErrNotFastForward, requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "a refusal that only quotes a lost push is an error but not ErrNotFastForward", routes: onParent(map[string][]reply{update: {namesALostPush}}),
			call: onto(shaParent, one), want: shaNewCommit, err: errAny, notErr: ghapi.ErrNotFastForward, requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "an empty parent when main exists wraps ErrNotFastForward and never moves main",
			routes: onParent(map[string][]reply{create: {{http.StatusUnprocessableEntity, `{"message":"Reference already exists"}`}}}),
			call:   onto("", one), want: shaNewCommit, err: ghapi.ErrNotFastForward, requests: []string{blobs, trees, commits, create}},
		{name: "another refusal is an error but not ErrNotFastForward", routes: onParent(map[string][]reply{update: {{http.StatusUnprocessableEntity, `{"message":"Object does not exist"}`}}}),
			call: onto(shaParent, one), want: shaNewCommit, err: errAny, notErr: ghapi.ErrNotFastForward, requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "an unknown parent is an error and moves no ref", routes: onParent(nil),
			call: onto(shaUnknown, one), want: "", err: errAny, errHas: "returned 404", requests: []string{get(gitops + "/git/commits/" + shaUnknown)}},
		{name: "a fast forward refusal echoing the token never carries it", routes: onParent(map[string][]reply{update: {{http.StatusUnprocessableEntity, `{"message":"Update is not a fast forward","auth":"{auth}"}`}}}),
			call: onto(shaParent, one), want: shaNewCommit, err: ghapi.ErrNotFastForward, requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "a server error echoing the token never carries it", routes: onParent(map[string][]reply{update: {{http.StatusInternalServerError, `{"message":"boom {auth}"}`}}}),
			call: onto(shaParent, one), want: shaNewCommit, err: errAny, errHas: "returned 500", requests: []string{parentCommit, listing, blobs, trees, commits, update}},
		{name: "a tree refusal echoing the token never carries it", routes: onParent(map[string][]reply{trees: {{http.StatusUnprocessableEntity, `{"message":"failure for {auth}"}`}}}),
			call: onto(shaParent, one), want: "", err: errAny, refused: true, errHas: "returned 422", requests: []string{parentCommit, listing, blobs, trees}},
		{name: "a blob refusal echoing the token never carries it, and nothing is committed", routes: onParent(map[string][]reply{blobs: {{http.StatusUnprocessableEntity, `{"message":"failure for {auth}"}`}}}),
			call: onto(shaParent, one), want: "", err: errAny, errHas: "returned 422", requests: []string{parentCommit, listing, blobs}},
		{name: "a parent with an empty change set returns the parent and posts no tree, no commit and no ref move", routes: onParent(nil),
			call: onto(shaParent, map[string]*string{}), want: shaParent, requests: []string{parentCommit}},
		{name: "an empty parent with an empty change set fails naming the empty change set before any request", routes: onParent(nil),
			call: onto("", map[string]*string{}), want: "", err: errAny, errHas: "empty change set"},
	})
}

// listingOf is GitHub's recursive listing of tree holding each of files as a blob of mode 100644.
func listingOf(tree string, files map[string]string) string {
	var entries []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		entries = append(entries, fmt.Sprintf(`{"path":%q,"mode":"100644","type":"blob","sha":%q,"size":%d}`, path, blobSHA(files[path]), len(files[path])))
	}
	return `{"sha":"` + tree + `","truncated":false,"tree":[` + strings.Join(entries, ",") + `]}`
}

// blobBody is the create-blob request carrying content alone.
func blobBody(content string) string {
	return `{"content":"` + base64.StdEncoding.EncodeToString([]byte(content)) + `","encoding":"base64"}`
}

func TestBuildCommit(t *testing.T) {
	parentCommit, listing, trees, commits := get(gitops+"/git/commits/"+shaParent), get(gitops+"/git/trees/"+shaParentTree+"?recursive=1"), post(gitops+"/git/trees"), post(gitops+"/git/commits")
	blobs := post(gitops + "/git/blobs")
	routes := func(extra map[string][]reply) map[string][]reply {
		r := map[string][]reply{parentCommit: {{body: `{"tree":{"sha":"` + shaParentTree + `"}}`}}, listing: {{body: listingOf(shaParentTree, nil)}},
			trees: {{http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}}, commits: {{http.StatusCreated, `{"sha":"` + shaNewCommit + `"}`}},
			blobs: {{http.StatusCreated, `{"sha":"` + blobSHA("a\n") + `"}`}}}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	buildOf := func(parent string, changes map[string]*string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.BuildCommit(context.Background(), revRepo, parent, "app-alpha: update", changes)
		}
	}
	build := func(parent string) func(c *ghapi.Client) (any, error) {
		return buildOf(parent, map[string]*string{"a.yaml": strp("a\n")})
	}
	runAPICases(t, []apiCase{
		{name: "it builds the tree and commit on the parent and moves no ref", routes: routes(nil), call: build(shaParent),
			want: ghapi.BuiltCommit{SHA: shaNewCommit, Tree: shaNewTree}, requests: []string{parentCommit, listing, blobs, trees, commits},
			check: func(t *testing.T, f *fakeGitHub) {
				want := jsonBody(t, `{"message":"app-alpha: update","tree":"`+shaNewTree+`","parents":["`+shaParent+`"]}`)
				if got := f.bodies(commits); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
					t.Errorf("%s bodies = %v, want once %v", commits, got, want)
				}
			}},
		{name: "a tree GitHub answers with the parent's own tree makes no commit and returns the parent and its tree",
			routes: routes(map[string][]reply{trees: {{http.StatusCreated, `{"sha":"` + shaParentTree + `"}`}}}),
			call:   build(shaParent), want: ghapi.BuiltCommit{SHA: shaParent, Tree: shaParentTree, Unchanged: true}, requests: []string{parentCommit, listing, blobs, trees}},
		{name: "a change set the parent's tree already holds sends no blob, tree or commit and returns the parent and its tree",
			routes: routes(map[string][]reply{listing: {{body: listingOf(shaParentTree, map[string]string{"a.yaml": "a\n", "b.yaml": "b\n"})}}}),
			call:   build(shaParent), want: ghapi.BuiltCommit{SHA: shaParent, Tree: shaParentTree, Unchanged: true}, requests: []string{parentCommit, listing}},
		{name: "an empty parent builds a root commit and moves no ref", routes: routes(nil), call: build(""),
			want: ghapi.BuiltCommit{SHA: shaNewCommit, Tree: shaNewTree}, requests: []string{blobs, trees, commits}},
		{name: "a create-tree answer over 8 KiB still builds on the tree's SHA", routes: routes(map[string][]reply{trees: {{http.StatusCreated, treeAnswer(shaNewTree, 48)}}}),
			call: build(shaParent), want: ghapi.BuiltCommit{SHA: shaNewCommit, Tree: shaNewTree}, requests: []string{parentCommit, listing, blobs, trees, commits}, check: sentTree(commits, shaNewTree)},
		{name: "a parent commit answer over 8 KiB still builds on its tree", routes: routes(map[string][]reply{parentCommit: {{body: longCommit(shaParent, shaParentTree)}}}),
			call: build(shaParent), want: ghapi.BuiltCommit{SHA: shaNewCommit, Tree: shaNewTree}, requests: []string{parentCommit, listing, blobs, trees, commits}},
		{name: "a commit answer that is not a full SHA is an error naming the call", routes: routes(map[string][]reply{commits: {{http.StatusCreated, `{"sha":""}`}}}),
			call: build(shaParent), want: ghapi.BuiltCommit{}, err: errAny, errHas: "POST " + gitops + "/git/commits", requests: []string{parentCommit, listing, blobs, trees, commits}},
		{name: "a parent with an empty change set returns the parent and its tree unchanged and posts nothing", routes: routes(nil),
			call: buildOf(shaParent, map[string]*string{}), want: ghapi.BuiltCommit{SHA: shaParent, Tree: shaParentTree, Unchanged: true}, requests: []string{parentCommit}},
		{name: "a parent with a nil change set returns the parent and its tree unchanged and posts nothing", routes: routes(nil),
			call: buildOf(shaParent, nil), want: ghapi.BuiltCommit{SHA: shaParent, Tree: shaParentTree, Unchanged: true}, requests: []string{parentCommit}},
		{name: "an empty repository with an empty change set fails naming the empty change set before any request", routes: routes(nil),
			call: buildOf("", map[string]*string{}), want: ghapi.BuiltCommit{}, err: errAny, errHas: "empty change set"},
	})
}

func TestCommitParentAndPaths(t *testing.T) {
	commitOf := func(rev string) string { return get(gitops + "/commits/" + rev) }
	of := func(rev string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			parent, paths, err := c.CommitParentAndPaths(context.Background(), revRepo, rev)
			return commitInfo{parent, paths}, err
		}
	}
	runAPICases(t, []apiCase{
		{name: "it returns the first parent and the sorted paths", routes: map[string][]reply{commitOf(shaRev2): {{body: `{"parents":[{"sha":"` + shaRev1 + `"},{"sha":"` + shaParent + `"}],` +
			`"files":[{"filename":"b.yaml","status":"modified"},{"filename":"apps/app-alpha/z.yaml","status":"added"},{"filename":"a.yaml","status":"removed"}]}`}}},
			call: of(shaRev2), want: commitInfo{shaRev1, []string{"a.yaml", "apps/app-alpha/z.yaml", "b.yaml"}}, requests: []string{commitOf(shaRev2)}},
		{name: "the parent of a root commit is empty", routes: map[string][]reply{commitOf(shaRev1): {{body: `{"parents":[],"files":[{"filename":"a.yaml","status":"added"}]}`}}},
			call: of(shaRev1), want: commitInfo{"", []string{"a.yaml"}}, requests: []string{commitOf(shaRev1)}},
		{name: "a rename lists both its paths", routes: map[string][]reply{commitOf(shaRev2): {{body: `{"parents":[{"sha":"` + shaRev1 + `"}],` +
			`"files":[{"filename":"apps/app-alpha/new.yaml","status":"renamed","previous_filename":"apps/app-alpha/old.yaml"}]}`}}},
			call: of(shaRev2), want: commitInfo{shaRev1, []string{"apps/app-alpha/new.yaml", "apps/app-alpha/old.yaml"}}, requests: []string{commitOf(shaRev2)}},
		{name: "a revision the repository never held is an error on a 422", routes: map[string][]reply{commitOf(shaUnknown): {{http.StatusUnprocessableEntity, `{"message":"No commit found for SHA: no-such-sha"}`}}},
			call: of(shaUnknown), want: commitInfo{}, err: errAny, errHas: "returned 422", requests: []string{commitOf(shaUnknown)}},
		{name: "a revision the repository never held is an error on a 404", routes: map[string][]reply{commitOf(shaUnknown): {notFound}},
			call: of(shaUnknown), want: commitInfo{}, err: errAny, errHas: "returned 404", requests: []string{commitOf(shaUnknown)}},
		{name: "a server error echoing the token never carries it", routes: map[string][]reply{commitOf(shaRev2): {{http.StatusInternalServerError, `{"message":"failure for {auth}"}`}}},
			call: of(shaRev2), want: commitInfo{}, err: errAny, errHas: "returned 500", requests: []string{commitOf(shaRev2)}},
	})
}

func TestTreePaths(t *testing.T) {
	treeOf := get(gitops + "/git/trees/" + shaRev1 + "?recursive=1")
	of := func(c *ghapi.Client) (any, error) { return c.TreePaths(context.Background(), revRepo, shaRev1) }
	runAPICases(t, []apiCase{
		{name: "it returns every file's path sorted, and no directory or submodule", routes: map[string][]reply{treeOf: {{body: `{"truncated":false,"tree":[` +
			`{"path":"shop/compose.yaml","type":"blob"},{"path":"shop","type":"tree"},{"path":"README.md","type":"blob"},{"path":"vendor/lib","type":"commit"}]}`}}},
			call: of, want: []string{"README.md", "shop/compose.yaml"}, requests: []string{treeOf}},
		{name: "a listing GitHub truncated is an error", routes: map[string][]reply{treeOf: {{body: `{"truncated":true,"tree":[{"path":"a.yaml","type":"blob"}]}`}}},
			call: of, want: []string(nil), err: errAny, errHas: "truncated", requests: []string{treeOf}},
		{name: "a tree the repository never held is an error", routes: map[string][]reply{treeOf: {notFound}},
			call: of, want: []string(nil), err: errAny, errHas: "returned 404", requests: []string{treeOf}},
		{name: "a server error echoing the token never carries it", routes: map[string][]reply{treeOf: {{http.StatusInternalServerError, `{"message":"failure for {auth}"}`}}},
			call: of, want: []string(nil), err: errAny, errHas: "returned 500", requests: []string{treeOf}},
	})
}

func TestTreeEntries(t *testing.T) {
	treeOf := get(gitops + "/git/trees/" + shaRev1 + "?recursive=1")
	of := func(c *ghapi.Client) (any, error) { return c.TreeEntries(context.Background(), revRepo, shaRev1) }
	runAPICases(t, []apiCase{
		{name: "it returns every entry GitHub lists, in its order, each with its mode, type, SHA and size", routes: map[string][]reply{treeOf: {{body: `{"truncated":false,"tree":[` +
			`{"path":"shop","mode":"040000","type":"tree","sha":"` + shaBaseTree + `"},{"path":"shop/a.css","mode":"100644","type":"blob","sha":"` + shaBase + `","size":12},` +
			`{"path":"shop/link","mode":"120000","type":"blob","sha":"` + shaRev2 + `","size":5}]}`}}},
			call: of, want: []ghapi.TreeEntry{{Path: "shop", Mode: "040000", Type: "tree", SHA: shaBaseTree},
				{Path: "shop/a.css", Mode: "100644", Type: "blob", SHA: shaBase, Size: 12}, {Path: "shop/link", Mode: "120000", Type: "blob", SHA: shaRev2, Size: 5}},
			requests: []string{treeOf}},
		{name: "a listing GitHub truncated is an error", routes: map[string][]reply{treeOf: {{body: `{"truncated":true,"tree":[{"path":"a.yaml","type":"blob"}]}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: ghapi.ErrTreeTruncated, errHas: "truncated", requests: []string{treeOf}},
		{name: "a tree that holds nothing lists nothing", routes: map[string][]reply{treeOf: {{body: `{"truncated":false,"tree":[]}`}}},
			call: of, want: []ghapi.TreeEntry{}, requests: []string{treeOf}},
		{name: "an answer that does not say whether GitHub cut it is an error", routes: map[string][]reply{treeOf: {{body: `{"tree":[{"path":"a.yaml","type":"blob"}]}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: errAny, errHas: "truncated", requests: []string{treeOf}},
		{name: "an answer whose truncated is null is an error", routes: map[string][]reply{treeOf: {{body: `{"truncated":null,"tree":[{"path":"a.yaml","type":"blob"}]}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: errAny, errHas: "truncated", requests: []string{treeOf}},
		{name: "an entry with no path is an error", routes: map[string][]reply{treeOf: {{body: `{"truncated":false,"tree":[{"path":"a.yaml","type":"blob"},{"type":"blob"}]}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: errAny, errHas: "no path", requests: []string{treeOf}},
		{name: "an answer with no listing is an error, not a tree that holds nothing", routes: map[string][]reply{treeOf: {{body: `{"sha":"` + shaRev1 + `"}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: errAny, errHas: "no listing", requests: []string{treeOf}},
		{name: "a server error echoing the token never carries it", routes: map[string][]reply{treeOf: {{http.StatusInternalServerError, `{"message":"failure for {auth}"}`}}},
			call: of, want: []ghapi.TreeEntry(nil), err: errAny, errHas: "returned 500", requests: []string{treeOf}},
	})
}

func TestSHAReadingCalls_FailNamingTheRouteOnAnAnswerThatIsNotAFullSHA(t *testing.T) {
	ref, parentCommit, trees, commits := get(gitops+"/git/ref/heads/main"), get(gitops+"/git/commits/"+shaParent), post(gitops+"/git/trees"), post(gitops+"/git/commits")
	commitOf, listing, blobs := get(gitops+"/commits/"+shaRev2), get(gitops+"/git/trees/"+shaParentTree+"?recursive=1"), post(gitops+"/git/blobs")
	goodTree := reply{http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}
	parentRead := map[string][]reply{parentCommit: {{body: `{"tree":{"sha":"` + shaParentTree + `"}}`}}, listing: {{body: listingOf(shaParentTree, nil)}}}
	withBlob := func(routes map[string][]reply) map[string][]reply {
		out := map[string][]reply{blobs: {{http.StatusCreated, `{"sha":"` + blobSHA("a\n") + `"}`}}}
		for k, v := range routes {
			out[k] = v
		}
		return out
	}
	commitChanges := func(parent string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.CommitChanges(context.Background(), revRepo, parent, "m", map[string]*string{"a.yaml": strp("a\n")})
		}
	}
	commitFiles := func(c *ghapi.Client) (any, error) {
		return nil, c.CommitFiles(context.Background(), revRepo, "m", map[string]string{"a.yaml": "a\n"})
	}
	stages := []struct {
		name   string
		call   func(c *ghapi.Client) (any, error)
		want   any
		before map[string][]reply
		prior  []string
		route  string
		shape  string
	}{
		{name: "HeadCommit reading main's ref", call: func(c *ghapi.Client) (any, error) { return c.HeadCommit(context.Background(), revRepo) },
			want: "", route: ref, shape: `{"object":{"sha":%s}}`},
		{name: "CommitTree reading a commit's tree", call: func(c *ghapi.Client) (any, error) { return c.CommitTree(context.Background(), revRepo, shaParent) },
			want: "", route: parentCommit, shape: `{"tree":{"sha":%s}}`},
		{name: "CommitParentAndPaths reading the first parent", call: func(c *ghapi.Client) (any, error) {
			parent, paths, err := c.CommitParentAndPaths(context.Background(), revRepo, shaRev2)
			return commitInfo{parent, paths}, err
		}, want: commitInfo{}, route: commitOf, shape: `{"parents":[{"sha":%s}],"files":[]}`},
		{name: "CommitChanges reading its parent's tree", call: commitChanges(shaParent), want: "", route: parentCommit, shape: `{"tree":{"sha":%s}}`},
		{name: "CommitChanges reading an uploaded blob", call: commitChanges(shaParent), want: "",
			before: parentRead, prior: []string{parentCommit, listing}, route: blobs, shape: `{"sha":%s}`},
		{name: "CommitChanges reading the new tree", call: commitChanges(shaParent), want: "",
			before: withBlob(parentRead), prior: []string{parentCommit, listing, blobs}, route: trees, shape: `{"sha":%s}`},
		{name: "CommitChanges reading the new commit", call: commitChanges(shaParent), want: "",
			before: withBlob(map[string][]reply{parentCommit: parentRead[parentCommit], listing: parentRead[listing], trees: {goodTree}}), prior: []string{parentCommit, listing, blobs, trees}, route: commits, shape: `{"sha":%s}`},
		{name: "CommitChanges reading a first commit", call: commitChanges(""), want: "",
			before: withBlob(map[string][]reply{trees: {goodTree}}), prior: []string{blobs, trees}, route: commits, shape: `{"sha":%s}`},
		{name: "CommitFiles reading main's ref", call: commitFiles, route: ref, shape: `{"object":{"sha":%s}}`},
		{name: "CommitFiles reading an empty repository's first tree", call: commitFiles,
			before: map[string][]reply{ref: {notFound}}, prior: []string{ref}, route: trees, shape: `{"sha":%s}`},
		{name: "CommitFiles reading an empty repository's first commit", call: commitFiles,
			before: map[string][]reply{ref: {notFound}, trees: {goodTree}}, prior: []string{ref, trees}, route: commits, shape: `{"sha":%s}`},
	}
	answers := map[string]string{
		"an empty SHA": `""`, "a short SHA": `"abc"`, "a SHA with a non-hex letter": `"g` + shaRev1[1:] + `"`,
		"an uppercase SHA": `"` + strings.ToUpper(shaRev1) + `"`, "an answer that does not decode": `"` + shaRev1[:20],
	}
	var cases []apiCase
	for _, s := range stages {
		for label, value := range answers {
			routes := map[string][]reply{s.route: {{http.StatusOK, fmt.Sprintf(s.shape, value)}}}
			for k, v := range s.before {
				routes[k] = v
			}
			cases = append(cases, apiCase{name: s.name + " fails on " + label, routes: routes, call: s.call, want: s.want,
				err: errAny, errHas: s.route, requests: append(slices.Clone(s.prior), s.route)})
		}
	}
	runAPICases(t, cases)
}

// revisionCalls are the calls taking a repository and a revision, each called with them.
var revisionCalls = map[string]func(c *ghapi.Client, repo, rev string) error{
	"ReadFileAt": func(c *ghapi.Client, repo, rev string) error {
		_, _, err := c.ReadFileAt(context.Background(), repo, rev, "a.yaml")
		return err
	},
	"CommitTree": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.CommitTree(context.Background(), repo, rev)
		return err
	},
	"CommitParentAndPaths": func(c *ghapi.Client, repo, rev string) error {
		_, _, err := c.CommitParentAndPaths(context.Background(), repo, rev)
		return err
	},
	"ReadCommit": func(c *ghapi.Client, repo, rev string) error {
		_, err := ghapi.ReadCommit(context.Background(), c, repo, rev)
		return err
	},
	"LastCommitChanging": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.LastCommitChanging(context.Background(), repo, rev, "a.yaml")
		return err
	},
	"HoldsCommit": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.HoldsCommit(context.Background(), repo, rev, shaRev2)
		return err
	},
	"HoldsCommit of a commit": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.HoldsCommit(context.Background(), repo, shaRev2, rev)
		return err
	},
	"CommittedAt": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.CommittedAt(context.Background(), repo, rev)
		return err
	},
	"CommitChanges": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.CommitChanges(context.Background(), repo, rev, "m", map[string]*string{"a.yaml": strp("a\n")})
		return err
	},
	"BuildCommit": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.BuildCommit(context.Background(), repo, rev, "m", map[string]*string{"a.yaml": strp("a\n")})
		return err
	},
	"TreePaths": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.TreePaths(context.Background(), repo, rev)
		return err
	},
	"TreeEntries": func(c *ghapi.Client, repo, rev string) error {
		_, err := c.TreeEntries(context.Background(), repo, rev)
		return err
	},
	"HeadCommit": func(c *ghapi.Client, repo, _ string) error {
		_, err := c.HeadCommit(context.Background(), repo)
		return err
	},
}

// url.PathEscape leaves ".." as it is, so a call refuses anything but a safe repository and a full lowercase hex SHA before any request.
func TestRevisionCalls_RefuseAnUnsafeRepositoryOrRevisionBeforeAnyRequest(t *testing.T) {
	anything := &reply{body: `{"sha":"` + shaRev2 + `","tree":{"sha":"` + shaRev2 + `"},"object":{"sha":"` + shaRev2 + `"},"parents":[],"files":[],"type":"file","encoding":"base64","content":""}`}
	invalidRevisions := map[string]string{
		"dot-dot": "..", "dot": ".", "empty": "", "a branch name": "main", "a short hex prefix": "abc",
		"39 hex digits": shaRev1[:39], "41 hex digits": shaRev1 + "a", "an uppercase SHA": strings.ToUpper(shaRev1),
		"40 digits with a non-hex letter": "g" + shaRev1[1:], "a query injection": "rev-1&ref=evil",
		"a path climb": shaRev1 + "/../../orgs", "a climb with a query": "x/../../orgs?y",
	}
	type probe struct {
		name, repo, rev string
		refused         bool
	}
	var probes []probe
	for name := range revisionCalls {
		for _, repo := range []string{"acme", "acme/gitops/extra", "../gitops", "acme/..", "evil.com/x?y"} {
			if name != "CommitTree" {
				probes = append(probes, probe{name, repo, shaRev1, true})
			}
		}
		for label, rev := range invalidRevisions {
			if name != "HeadCommit" && (name != "CommitChanges" && name != "BuildCommit" || rev != "") {
				probes = append(probes, probe{name + "/" + label, revRepo, rev, true})
			}
		}
		for _, rev := range []string{shaRev1, sha256Rev} {
			if name != "HeadCommit" {
				probes = append(probes, probe{name + "/" + rev, revRepo, rev, false})
			}
		}
	}
	for _, p := range probes {
		t.Run(p.name+" "+p.repo, func(t *testing.T) {
			f := &fakeGitHub{fallback: anything}
			call := revisionCalls[strings.SplitN(p.name, "/", 2)[0]]
			if call == nil {
				call = revisionCalls[p.name]
			}

			err := call(serve(t, f), p.repo, p.rev)

			if n := len(f.keys()); p.refused && (err == nil || n != 0) {
				t.Errorf("%s(%q, %q) = %v after %d request(s), want refused before any request", p.name, p.repo, p.rev, err, n)
			} else if !p.refused && n == 0 {
				t.Errorf("%s(%q, %q) made no request, want a full SHA accepted", p.name, p.repo, p.rev)
			}
		})
	}
}

func TestLastCommitChanging_AsksForTheOneNewestCommitThatChangedAPath(t *testing.T) {
	list := get(gitops + "/commits?path=apps%2Fa+b.yaml&per_page=1&sha=" + shaRev1)
	last := func(path string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return c.LastCommitChanging(context.Background(), revRepo, shaRev1, path)
		}
	}
	answer := func(status int, body string) map[string][]reply { return map[string][]reply{list: {{status, body}}} }
	runAPICases(t, []apiCase{
		{name: "it returns the commit GitHub lists", routes: answer(200, `[{"sha":"`+shaParent+`"}]`), call: last("apps/a b.yaml"), want: shaParent, requests: []string{list}},
		{name: "it is empty when no commit changed the path", routes: answer(200, `[]`), call: last("apps/a b.yaml"), want: "", requests: []string{list}},
		{name: "it fails on a listed commit that is no full SHA", routes: answer(200, `[{"sha":"main"}]`), call: last("apps/a b.yaml"), want: "", err: errAny, errHas: "main", requests: []string{list}},
		{name: "it fails on an answer that is no list", routes: answer(200, `null`), call: last("apps/a b.yaml"), want: "", err: errAny, errHas: "no list", requests: []string{list}},
		{name: "it fails on an unknown revision", routes: answer(404, `{"message":"Not Found for {auth}"}`), call: last("apps/a b.yaml"), want: "", err: errAny, errHas: "404", requests: []string{list}},
		{name: "it refuses an empty path, which GitHub would answer with every commit", call: last(""), want: "", err: errAny, errHas: "invalid repository path"},
	})
}

func TestHoldsCommit_ReadsHowTheCommitStandsToTheRevision(t *testing.T) {
	compare := get(gitops + "/compare/" + shaRev2 + "..." + shaRev1 + "?page=2&per_page=1")
	commit := get(gitops + "/commits/" + shaRev2)
	holds := func(c *ghapi.Client) (any, error) {
		return c.HoldsCommit(context.Background(), revRepo, shaRev1, shaRev2)
	}
	var cases []apiCase
	for status, want := range map[string]bool{"identical": true, "ahead": true, "behind": false, "diverged": false} {
		cases = append(cases, apiCase{name: fmt.Sprintf("%s reads %v", status, want), routes: map[string][]reply{compare: {{body: `{"status":"` + status + `"}`}}}, call: holds, want: want, requests: []string{compare}})
	}
	runAPICases(t, append(cases,
		apiCase{name: "an answer with no status it knows is an error", routes: map[string][]reply{compare: {{body: `{}`}}}, call: holds, want: false, err: errAny, errHas: `status ""`, requests: []string{compare}},
		apiCase{name: "a server error is an error", routes: map[string][]reply{compare: {{500, `{"message":"failure for {auth}"}`}}}, call: holds, want: false, err: errAny, errHas: "500", requests: []string{compare}},
		apiCase{name: "a revision GitHub does not know beside a commit it does wraps ErrRevisionNotFound", routes: map[string][]reply{compare: {notFound}, commit: {{body: `{"sha":"` + shaRev2 + `","parents":[],"files":[]}`}}}, call: holds, want: false, err: ghapi.ErrRevisionNotFound, requests: []string{compare, commit}},
		apiCase{name: "a commit GitHub does not know either is another error", routes: map[string][]reply{compare: {notFound}, commit: {{422, `{"message":"No commit found"}`}}}, call: holds, want: false, err: errAny, notErr: ghapi.ErrRevisionNotFound, errHas: "422", requests: []string{compare, commit}},
	))
}

func TestReadCommit_KeepsEachFilesPatchWithinABound(t *testing.T) {
	commit := get(gitops + "/commits/" + shaRev2)
	file := func(path, patch string) string {
		return fmt.Sprintf(`{"filename":%q,"status":"modified","additions":1,"deletions":2,"patch":%q}`, path, patch)
	}
	long, many := strings.Repeat("+", ghapi.MaxPatch+1), []string{}
	for range ghapi.MaxCommitPatches/ghapi.MaxPatch + 1 {
		many = append(many, file("a.yaml", long[1:]))
	}
	answer := func(files ...string) map[string][]reply {
		return map[string][]reply{commit: {{body: `{"parents":[{"sha":"` + shaRev1 + `"}],"files":[` + strings.Join(files, ",") + `]}`}}}
	}
	read := func(c *ghapi.Client) (any, error) {
		return ghapi.ReadCommit(context.Background(), c, revRepo, shaRev2)
	}
	kept := func(c *ghapi.Client) (any, error) {
		got, err := ghapi.ReadCommit(context.Background(), c, revRepo, shaRev2)
		size := 0
		for _, f := range got.Files {
			size += len(f.Patch)
		}
		return size, err
	}
	modified := ghapi.CommitFile{Path: "a.yaml", Status: "modified", Additions: 1, Deletions: 2, Patch: "@@ -1 +1 @@"}
	runAPICases(t, []apiCase{
		{name: "it returns the parent and each file as GitHub lists it", routes: answer(file("a.yaml", modified.Patch), `{"filename":"b.yaml","previous_filename":"c.yaml","status":"renamed"}`), call: read,
			want: ghapi.Commit{Parent: shaRev1, Files: []ghapi.CommitFile{modified, {Path: "b.yaml", Previous: "c.yaml", Status: "renamed"}}}, requests: []string{commit}},
		{name: "an answer with no list of files is an error, not a commit that changed nothing", routes: map[string][]reply{commit: {{body: `{"parents":[{"sha":"` + shaRev1 + `"}]}`}}}, call: read,
			want: ghapi.Commit{}, err: errAny, errHas: "no list of files", requests: []string{commit}},
		{name: "an answer with no list of parents is an error, not a root commit", routes: map[string][]reply{commit: {{body: `{"files":[]}`}}}, call: read,
			want: ghapi.Commit{}, err: errAny, errHas: "no list of parents", requests: []string{commit}},
		{name: "an answer whose parents are null is an error", routes: map[string][]reply{commit: {{body: `{"parents":null,"files":[]}`}}}, call: read,
			want: ghapi.Commit{}, err: errAny, errHas: "no list of parents", requests: []string{commit}},
		{name: "a patch over the bound of one file is left out", routes: answer(file("a.yaml", long), file("b.yaml", "short")), call: kept, want: len("short"), requests: []string{commit}},
		{name: "patches over the bound of one commit are left out", routes: answer(many...), call: kept, want: ghapi.MaxCommitPatches, requests: []string{commit}},
	})
}

func TestCommittedAt_ReadsWhenTheCommitWasCommitted(t *testing.T) {
	commit := get(gitops + "/git/commits/" + shaParent)
	committedAt := func(c *ghapi.Client) (any, error) { return c.CommittedAt(context.Background(), revRepo, shaParent) }
	runAPICases(t, []apiCase{
		{name: "CommittedAt returns the committer's date", routes: map[string][]reply{commit: {{body: `{"tree":{"sha":"` + shaRev1 + `"},"committer":{"date":"2026-11-18T00:23:41Z"}}`}}},
			call: committedAt, want: time.Date(2026, 11, 18, 0, 23, 41, 0, time.UTC), requests: []string{commit}},
		{name: "CommittedAt fails on a commit answer with no committer date", routes: map[string][]reply{commit: {{body: `{"tree":{"sha":"` + shaRev1 + `"}}`}}},
			call: committedAt, want: time.Time{}, err: errAny, errHas: "committer date", requests: []string{commit}},
		{name: "CommittedAt fails on any other status", routes: map[string][]reply{commit: {notFound}},
			call: committedAt, want: time.Time{}, err: errAny, errHas: "returned 404", requests: []string{commit}},
	})
}

var paceStart = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// clusterFiles is a new cluster's first commit at a small scale: 103 manifests of 8 KiB and one of 64 KiB, as Kyverno's dwarfs the rest.
func clusterFiles() map[string]string {
	files := map[string]string{"components/kyverno/install.yaml": manifest("kyverno", 64<<10)}
	for i := range 103 {
		name := fmt.Sprintf("component-%03d", i)
		files["components/"+name+"/install.yaml"] = manifest(name, 8<<10)
	}
	return files
}

// manifest is a manifest of size bytes that no other manifest's content contains.
func manifest(name string, size int) string {
	head := "# " + name + "\nkind: ConfigMap\nmetadata:\n  name: " + name + "\ndata:\n  padding: "
	return head + strings.Repeat(name[:1], size-len(head)-1) + "\n"
}

func changesOf(files map[string]string) map[string]*string {
	changes := make(map[string]*string, len(files))
	for path, content := range files {
		changes[path] = strp(content)
	}
	return changes
}

// firstCommitRoutes answers the tree, commit and ref that land a first commit.
func firstCommitRoutes() map[string][]reply {
	return map[string][]reply{
		post(gitops + "/git/trees"):   {{http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}},
		post(gitops + "/git/commits"): {{http.StatusCreated, `{"sha":"` + shaNewCommit + `"}`}},
		post(gitops + "/git/refs"):    {{status: http.StatusCreated}},
	}
}

// slowLink carries a request's body at perByte for each byte and fails one it cannot carry within limit, as a client timeout does.
type slowLink struct{ perByte, limit time.Duration }

func (l slowLink) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	var raw []byte
	if r.Body != nil {
		var err error
		if raw, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		out.Body = io.NopCloser(bytes.NewReader(raw))
	}
	if took := time.Duration(len(raw)) * l.perByte; took > l.limit {
		return nil, fmt.Errorf("carrying %d bytes takes %v, past the %v limit: %w", len(raw), took, l.limit, context.DeadlineExceeded)
	}
	return http.DefaultTransport.RoundTrip(out)
}

func TestCommitChanges_LandsAFirstCommitOf104FilesOverALinkTooSlowToCarryThemInOneRequest(t *testing.T) {
	link := slowLink{perByte: 500 * time.Nanosecond, limit: 150 * time.Millisecond}
	files := clusterFiles()
	wholeSet, largest := 0, 0
	for _, content := range files {
		wholeSet += len(content)
		largest = max(largest, base64.StdEncoding.EncodedLen(len(content)))
	}
	if time.Duration(wholeSet)*link.perByte <= link.limit || time.Duration(largest)*link.perByte >= link.limit/2 {
		t.Fatalf("the slow link carries the whole set in %v and the largest file in %v; want the set over the %v limit and one file well under it",
			time.Duration(wholeSet)*link.perByte, time.Duration(largest)*link.perByte, link.limit)
	}
	f := &fakeGitHub{routes: firstCommitRoutes()}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := pacedOn(ghapi.NewClient(srv.URL, token, &http.Client{Transport: link}), &fakeClock{now: paceStart})

	sha, err := c.CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))

	if err != nil || sha != shaNewCommit {
		t.Fatalf("CommitChanges of %d files over a slow link = %q, %v; want %q and no error", len(files), sha, err, shaNewCommit)
	}
	if got := len(f.callsTo(post(gitops + "/git/blobs"))); got != len(files) {
		t.Errorf("blob uploads = %d; want one for each of the %d files", got, len(files))
	}
	assertNoBodyCarriesTwoFiles(t, f, files)
}

// assertNoBodyCarriesTwoFiles fails for each request whose body holds more than one of files' contents, raw or base64-encoded.
func assertNoBodyCarriesTwoFiles(t *testing.T, f *fakeGitHub, files map[string]string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		raw := fmt.Sprint(c.body)
		var carried []string
		for path, content := range files {
			if strings.Contains(raw, content) || strings.Contains(raw, base64.StdEncoding.EncodeToString([]byte(content))) {
				carried = append(carried, path)
			}
		}
		if len(carried) > 1 {
			t.Errorf("%s carried the content of %d files %q; want at most one", c.key, len(carried), carried)
		}
	}
}

func TestCommitChanges_UploadsA104FileCommitAtNoMoreThan80BlobsInAnyMinute(t *testing.T) {
	clock := &fakeClock{now: paceStart}
	f := &fakeGitHub{now: clock.Now, routes: firstCommitRoutes()}
	c := pacedOn(serve(t, f), clock)
	files := clusterFiles()

	_, err := c.CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))

	if err != nil {
		t.Fatalf("CommitChanges of %d files = %v; want no error", len(files), err)
	}
	sent := f.callsTo(post(gitops + "/git/blobs"))
	if len(sent) != len(files) {
		t.Fatalf("blob uploads = %d; want one for each of the %d files", len(sent), len(files))
	}
	const perMinute = 80
	for i := 0; i+perMinute < len(sent); i++ {
		if gap := sent[i+perMinute].at.Sub(sent[i].at); gap < time.Minute {
			t.Errorf("blob uploads %d and %d went out %v apart; want at most %d in any minute", i+1, i+perMinute+1, gap, perMinute)
		}
	}
}

func TestCommitChanges_ARateLimitRefusalPartWayThroughTheUploadsReturnsErrRateLimitedAndMovesNoBranch(t *testing.T) {
	parentCommit, listing, blobs := get(gitops+"/git/commits/"+shaParent), get(gitops+"/git/trees/"+shaParentTree+"?recursive=1"), post(gitops+"/git/blobs")
	f := &fakeGitHub{routes: map[string][]reply{
		parentCommit: {{body: `{"tree":{"sha":"` + shaParentTree + `"}}`}}, listing: {{body: listingOf(shaParentTree, nil)}},
		blobs: {{http.StatusCreated, `{"sha":"` + shaRev1 + `"}`}, {http.StatusCreated, `{"sha":"` + shaRev2 + `"}`},
			{http.StatusForbidden, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`}},
	}}
	clock := &fakeClock{now: paceStart}
	c := pacedOn(heldClient(t, f, token, clock.Now), clock)

	_, err := c.CommitChanges(context.Background(), revRepo, shaParent, "cluster: update", changesOf(clusterFiles()))

	if !errors.Is(err, ghapi.ErrRateLimited) {
		t.Errorf("CommitChanges refused part way through its uploads = %v; want it to match ghapi.ErrRateLimited", err)
	}
	if want := []string{parentCommit, listing, blobs, blobs, blobs}; !slices.Equal(f.keys(), want) {
		t.Errorf("requests = %q\nwant       %q, with no tree, commit or ref move after the refusal", f.keys(), want)
	}
}

func TestCommitChanges_ACommitWhoseBlobUploadFailedPartWayLandsOnceWhenRunAgain(t *testing.T) {
	f := landingtest.New(t, revRepo)
	f.Seed(map[string]string{"cluster/README.md": "# cluster\n"})
	head := f.Head()
	uploads := 0
	f.BeforeWrite(func(method, path string) error {
		if method == http.MethodPost && strings.HasSuffix(path, "/git/blobs") {
			if uploads++; uploads == 2 {
				f.AnswerNext(method, path, http.StatusBadGateway)
			}
		}
		return nil
	})
	c := pacedOn(ghapi.NewClient(f.URL, token, f.Client()), &fakeClock{now: paceStart})
	files := map[string]string{"components/argocd/install.yaml": manifest("argocd", 512), "components/kyverno/install.yaml": manifest("kyverno", 2048),
		"components/kyverno/policies.yaml": manifest("policies", 256)}

	_, failed := c.CommitChanges(context.Background(), revRepo, head, "cluster: update", changesOf(files))
	headAfterFailure := f.Head()
	landed, err := c.CommitChanges(context.Background(), revRepo, head, "cluster: update", changesOf(files))

	if failed == nil || headAfterFailure != head {
		t.Errorf("a commit whose second upload failed = %v with main at %s; want an error and main still at %s", failed, headAfterFailure, head)
	}
	if err != nil || f.Head() != landed {
		t.Fatalf("the commit run again = %q, %v with main at %s; want it landed on main and no error", landed, err, f.Head())
	}
	want := map[string]string{"cluster/README.md": "# cluster\n"}
	maps.Copy(want, files)
	if got := f.Main(); !maps.Equal(got, want) {
		t.Errorf("main holds %d files; want the %d seeded and committed", len(got), len(want))
	}
	moves := 0
	for _, r := range f.Writes() {
		if r.Method == http.MethodPatch && r.Path == gitops+"/git/refs/heads/main" {
			moves++
		}
	}
	if moves != 1 {
		t.Errorf("main moved %d times; want once", moves)
	}
}

func TestCommitChanges_ACommitWhoseCallRanOutWaitingOnThePaceSendsNoBlobTwiceWhenRunAgain(t *testing.T) {
	f := &fakeGitHub{routes: firstCommitRoutes()}
	c := serve(t, f)
	clock := &fakeClock{now: paceStart}
	c.Pace = ghapi.NewContentPace(clock.Now, func(context.Context, time.Duration) error { return context.DeadlineExceeded })
	files := clusterFiles()

	_, ranOut := c.CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))
	sentFirst := len(f.callsTo(post(gitops + "/git/blobs")))
	sha, err := pacedOn(c, &fakeClock{now: paceStart}).CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))

	if !errors.Is(ranOut, context.DeadlineExceeded) || sentFirst != 80 {
		t.Fatalf("a commit whose call ran out waiting on the pace = %v after %d uploads; want context.DeadlineExceeded after 80", ranOut, sentFirst)
	}
	if err != nil || sha != shaNewCommit {
		t.Fatalf("the commit run again = %q, %v; want %q and no error", sha, err, shaNewCommit)
	}
	if again := len(f.callsTo(post(gitops+"/git/blobs"))) - sentFirst; again != len(files)-sentFirst {
		t.Errorf("the run again uploaded %d blobs; want only the %d its first run never sent", again, len(files)-sentFirst)
	}
}

func TestCommitChanges_ARerunSendsEveryBlobAgainWhereARefusedTreeMayNameOneGitHubNoLongerHolds(t *testing.T) {
	refused, created := reply{http.StatusUnprocessableEntity, `{"message":"GitRPC::BadObjectState"}`}, reply{http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}
	for name, trees := range map[string][]reply{
		"a tree GitHub refused leaves no blob remembered for the run again":       {refused, created},
		"a tree refused on remembered blobs uploads them again and lands at once": {{http.StatusBadGateway, `{"message":"Server Error"}`}, refused, created},
	} {
		t.Run(name, func(t *testing.T) {
			routes := firstCommitRoutes()
			routes[post(gitops+"/git/trees")] = trees
			f := &fakeGitHub{routes: routes}
			c := pacedOn(serve(t, f), &fakeClock{now: paceStart})
			files := map[string]string{"a.yaml": manifest("a", 64), "b.yaml": manifest("b", 64)}

			_, failed := c.CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))
			sha, err := c.CommitChanges(context.Background(), revRepo, "", "cluster: first commit", changesOf(files))

			if failed == nil || err != nil || sha != shaNewCommit {
				t.Fatalf("a commit whose tree failed, then run again = %v, then %q, %v; want an error, then %q and no error", failed, sha, err, shaNewCommit)
			}
			if got := len(f.callsTo(post(gitops + "/git/blobs"))); got != 2*len(files) {
				t.Errorf("blob uploads = %d; want each of the %d files sent again, since a refused tree may name a blob GitHub no longer keeps", got, len(files))
			}
		})
	}
}

func TestCommitChanges_ACommitWhoseNextSlotFallsPastItsDeadlineWaitsUntilThatSlotAtOnceAndGivesTheSlotBack(t *testing.T) {
	f := &fakeGitHub{routes: firstCommitRoutes()}
	start := time.Now()
	clock := &fakeClock{now: start}
	c := pacedOn(serve(t, f), clock)
	deadline, cancel := context.WithDeadline(context.Background(), start.Add(30*time.Second))
	defer cancel()

	_, first := c.CommitChanges(context.Background(), revRepo, "", "first", changesOf(manifestsOf(78)))
	_, late := c.CommitChanges(deadline, revRepo, "", "second", changesOf(manifestsOf(1)))
	waitedForSecond := clock.Now().Sub(start)
	_, third := c.CommitChanges(context.Background(), revRepo, "", "third", changesOf(manifestsOf(78)))

	if first != nil {
		t.Fatalf("a first commit of 78 files, which sends 80 content-creating requests = %v; want no error", first)
	}
	var wait *handler.Waiting
	if !errors.As(late, &wait) || !wait.Redrive || !wait.LookAgainAt.Equal(start.Add(time.Minute)) || !errors.Is(late, context.DeadlineExceeded) || waitedForSecond != 0 {
		t.Errorf("a commit whose slot falls a minute out under a 30s deadline = %v after waiting %v; want at once a handler.Waiting that redrives at that slot and matches context.DeadlineExceeded", late, waitedForSecond)
	}
	if third != nil || clock.Now().Sub(start) != time.Minute {
		t.Errorf("a third commit of 80 requests = %v, ending %v after the first; want no error and a minute, so no slot stays booked for the request that never went out", third, clock.Now().Sub(start))
	}
}

func TestCommitChanges_A159FileCommitWhoseCommitRequestFallsPastTheCallsDeadlineLandsOnTheNextRunUploadingNothingAgain(t *testing.T) {
	f := &fakeGitHub{routes: firstCommitRoutes()}
	clock := &fakeClock{now: time.Now()}
	c := pacedOn(serve(t, f), clock)
	files := manifestsOf(159)

	_, ranOut := commitWithinACall(c, clock, files)
	sha, err := commitWithinACall(c, clock, files)

	if ranOut == nil || err != nil || sha != shaNewCommit {
		t.Fatalf("a 159-file commit under a 105s deadline, run twice = %v, then %q, %v; want the first run out of time, then %q and no error", ranOut, sha, err, shaNewCommit)
	}
	if got := len(f.callsTo(post(gitops + "/git/blobs"))); got != len(files) {
		t.Errorf("blob uploads over both runs = %d; want each of the %d files once, since the first run's tree was created", got, len(files))
	}
}

func TestCommitChanges_ATreeGitHubRefusesForGoodIsReportedRefusedOnceItsBlobsWereSentAgain(t *testing.T) {
	twins := manifestsOf(159)
	twins["components/twin-a.yaml"], twins["components/twin-b.yaml"] = manifest("twin", 256), manifest("twin", 256)
	for name, files := range map[string]map[string]string{"2 files": manifestsOf(2), "200 files": manifestsOf(200), "159 files and two holding the same content": twins} {
		for _, refusal := range []string{"tree.path contains a malformed path component", "tree.sha " + blobSHA(files[slices.Max(slices.Collect(maps.Keys(files)))]) + " is not a valid blob"} {
			t.Run(name+" "+refusal, func(t *testing.T) {
				f := &fakeGitHub{routes: firstCommitRoutes()}
				f.routes[post(gitops+"/git/trees")] = []reply{{http.StatusUnprocessableEntity, `{"message":"` + refusal + `"}`}}
				clock := &fakeClock{now: time.Now()}
				c := pacedOn(serve(t, f), clock)

				_, err := commitWithinACall(c, clock, files)
				for run, wait := 1, new(handler.Waiting); run < 8 && errors.As(err, &wait); run++ {
					_, err = commitWithinACall(c, clock, files)
				}

				if refused, uploads := new(handler.Refused), len(f.callsTo(post(gitops+"/git/blobs"))); !errors.As(err, &refused) || uploads > 2*len(files) {
					t.Errorf("a commit whose every tree GitHub refuses, run again while it waits, 8 times at most = %v after %d uploads of %d files; want GitHub's refusal, each file sent twice at most", err, uploads, len(files))
				}
			})
		}
	}
}

func TestCommitChanges_ATreeRefusedTwiceForABlobAnEarlierCallUploadedWaitsThenLandsUploadingNothingAgain(t *testing.T) {
	files := manifestsOf(200)
	refused := reply{http.StatusUnprocessableEntity, `{"message":"tree.sha ` + blobSHA(files["components/c-000.yaml"]) + ` is not a valid blob"}`}
	f := &fakeGitHub{routes: firstCommitRoutes()}
	f.routes[post(gitops+"/git/trees")] = []reply{refused, refused, {http.StatusCreated, `{"sha":"` + shaNewTree + `"}`}}
	clock := &fakeClock{now: time.Now()}
	c := pacedOn(serve(t, f), clock)

	sha, err := commitWithinACall(c, clock, files)
	for run, wait := 1, new(handler.Waiting); run < 8 && errors.As(err, &wait); run++ {
		sha, err = commitWithinACall(c, clock, files)
	}

	if uploads := len(f.callsTo(post(gitops + "/git/blobs"))); err != nil || sha != shaNewCommit || uploads != len(files) {
		t.Errorf("a 200-file commit whose uploads span two calls, run again while it waits = %q, %v after %d uploads; want %q after one upload of each file", sha, err, uploads, shaNewCommit)
	}
}

func TestCommitChanges_NewContentOnEveryRunWaitsTwiceIsThenReportedRefusedAndMayWaitAgain(t *testing.T) {
	f := &fakeGitHub{routes: firstCommitRoutes()}
	c := pacedOn(serve(t, f), &fakeClock{now: paceStart})
	for _, request := range []string{"backup-1", "backup-2", "backup-3", "backup-4"} {
		f.routes[post(gitops+"/git/trees")] = []reply{{http.StatusUnprocessableEntity, `{"message":"tree.sha ` + blobSHA(request) + ` is not a valid blob"}`}}
		_, err := c.CommitChanges(context.Background(), revRepo, "", "ask", changesOf(map[string]string{"request": request}))
		if refused := new(handler.Refused); errors.As(err, &refused) != (request == "backup-3") {
			t.Errorf("the commit of %s, its tree refused as each one is = %v; want GitHub's refusal of backup-3 alone and a wait for the others", request, err)
		}
	}
}

// manifestsOf is a first commit of n distinct manifests.
func manifestsOf(n int) map[string]string {
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("components/c-%03d.yaml", i)] = manifest(fmt.Sprintf("c-%03d", i), 256)
	}
	return files
}

// commitWithinACall commits files as a first commit under a lifecycle call's 105 seconds on clock.
func commitWithinACall(c *ghapi.Client, clock *fakeClock, files map[string]string) (string, error) {
	ctx, cancel := context.WithDeadline(context.Background(), clock.Now().Add(105*time.Second))
	defer cancel()
	return c.CommitChanges(ctx, revRepo, "", "cluster: first commit", changesOf(files))
}

func TestSleepFor_WaitsOutItsDelayAndEndsWithTheContextsCause(t *testing.T) {
	start := time.Now()
	err := ghapi.SleepFor(context.Background(), 5*time.Millisecond)
	if took := time.Since(start); err != nil || took < 5*time.Millisecond {
		t.Errorf("SleepFor of 5ms = %v after %v; want no error after at least 5ms", err, took)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cause := errors.New("the call ended")
	cancel(cause)
	if err := ghapi.SleepFor(ctx, time.Hour); !errors.Is(err, cause) {
		t.Errorf("SleepFor of an hour on an ended context = %v; want its cause at once", err)
	}
}

func TestContentPace_KeepsNoCountForATokenQuietForAWholeMinute(t *testing.T) {
	f := &fakeGitHub{routes: firstCommitRoutes()}
	clock := &fakeClock{now: paceStart}
	pace := ghapi.NewContentPace(clock.Now, clock.Sleep)
	quiet, active := serve(t, f), serve(t, f)
	quiet.Pace, active.Pace, active.Token = pace, pace, "ghs_another"
	changes := map[string]*string{"a.yaml": strp("a\n")}

	_, err := quiet.CommitChanges(context.Background(), revRepo, "", "first", changes)
	_ = clock.Sleep(context.Background(), time.Minute)
	_, err2 := active.CommitChanges(context.Background(), revRepo, "", "second", changes)

	if err != nil || err2 != nil || pace.PacedKeys() != 1 {
		t.Errorf("two tokens a minute apart = %v, %v, with counts kept for %d tokens; want no errors and only the active token counted", err, err2, pace.PacedKeys())
	}
}
