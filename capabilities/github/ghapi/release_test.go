package ghapi_test

// The client lists a repository's newest releases, downloads one of a release's files, and reads and sets who may call the repository's workflows.

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

const releasedRepo = "acme/widget"

func TestTagVersion_ReadsTheThreeNumbersOfAReleaseTagAndNothingElse(t *testing.T) {
	for tag, want := range map[string][]int{
		"v0.8.0": {0, 8, 0}, "v1.20.3": {1, 20, 3}, "v999999999.0.0": {999999999, 0, 0},
		"": nil, "1.2.3": nil, "v1.2": nil, "v1.2.3.4": nil, "v01.2.3": nil, "v1.2.3-rc.1": nil, "v1.2.3+build": nil, "v1.2.-3": nil,
		"v1000000000.0.0": nil, "helpers/v1.2.3": nil, "v1.2.3\n": nil,
	} {
		if got := ghapi.TagVersion(tag); !slices.Equal(got, want) {
			t.Errorf("TagVersion(%q) = %v; want %v", tag, got, want)
		}
	}
	if slices.Compare(ghapi.TagVersion("v0.10.0"), ghapi.TagVersion("v0.9.9")) <= 0 {
		t.Error("v0.10.0 does not compare above v0.9.9; want the numbers compared, not their digits")
	}
}

func TestReleases(t *testing.T) {
	list := get(widget + "/releases?per_page=30")
	releases := func(n int) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return c.Releases(context.Background(), releasedRepo, n) }
	}
	runAPICases(t, []apiCase{
		{name: "Releases returns the newest releases with each one's files, as GitHub lists them",
			routes: map[string][]reply{list: {{body: `[{"tag_name":"v0.8.0","draft":false,"prerelease":false,"assets":[{"id":7,"name":"widget-0.8.0.tgz","size":2048,"url":"ignored"}]},` +
				`{"tag_name":"v0.8.0-rc.1","draft":false,"prerelease":true,"assets":[]},{"tag_name":"v0.9.0","draft":true,"prerelease":false,"assets":[]}]`}}},
			call: releases(30),
			want: []ghapi.Release{
				{TagName: "v0.8.0", Assets: []ghapi.ReleaseAsset{{ID: 7, Name: "widget-0.8.0.tgz", Size: 2048}}},
				{TagName: "v0.8.0-rc.1", Prerelease: true, Assets: []ghapi.ReleaseAsset{}},
				{TagName: "v0.9.0", Draft: true, Assets: []ghapi.ReleaseAsset{}},
			},
			requests: []string{list}},
		{name: "Releases is empty for a repository with no release", routes: map[string][]reply{list: {{body: `[]`}}},
			call: releases(30), want: []ghapi.Release{}, requests: []string{list}},
		{name: "Releases names a repository GitHub does not show as not found",
			call: releases(30), want: []ghapi.Release(nil), err: ghapi.ErrRepoNotFound, requests: []string{list}},
		{name: "Releases leaves a server error retryable", routes: map[string][]reply{list: {{http.StatusBadGateway, `{"message":"bad gateway"}`}}},
			call: releases(30), want: []ghapi.Release(nil), err: errAny, errHas: "returned 502", retryable: true, requests: []string{list}},
		{name: "Releases refuses a count GitHub would not list in one page, before any request",
			call: releases(101), want: []ghapi.Release(nil), err: errAny, errHas: "between 1 and 100"},
		{name: "Releases refuses a repository name that is not owner/name, before any request",
			call: func(c *ghapi.Client) (any, error) { return c.Releases(context.Background(), "acme/../orgs", 30) }, want: []ghapi.Release(nil), err: errAny, errHas: "acme/../orgs"},
	})
}

func TestReleaseByTag(t *testing.T) {
	at := get(widget + "/releases/tags/v0.8.0")
	read := func(tag string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) { return c.ReleaseByTag(context.Background(), releasedRepo, tag) }
	}
	runAPICases(t, []apiCase{
		{name: "it returns the release of that tag with its files", routes: map[string][]reply{at: {{body: `{"tag_name":"v0.8.0","assets":[{"id":7,"name":"widget-0.8.0.tgz","size":2048}]}`}}},
			call: read("v0.8.0"), want: ghapi.Release{TagName: "v0.8.0", Assets: []ghapi.ReleaseAsset{{ID: 7, Name: "widget-0.8.0.tgz", Size: 2048}}}, requests: []string{at}},
		{name: "a tag with no release is a missing release, which a missing repository is not",
			call: read("v0.8.0"), want: ghapi.Release{}, err: ghapi.ErrReleaseNotFound, notErr: ghapi.ErrRepoNotFound, requests: []string{at}},
		{name: "a tag is sent as one path segment", call: read("ui/v1?x"), want: ghapi.Release{}, err: ghapi.ErrReleaseNotFound,
			requests: []string{get(widget + "/releases/tags/ui%2Fv1%3Fx")}},
		{name: "a server error stays retryable", routes: map[string][]reply{at: {{http.StatusBadGateway, `{"message":"failure for {auth}"}`}}},
			call: read("v0.8.0"), want: ghapi.Release{}, err: errAny, errHas: "returned 502", retryable: true, requests: []string{at}},
		{name: "an empty tag is refused before any request", call: read(""), want: ghapi.Release{}, err: errAny, errHas: "names no tag"},
	})
}

func TestReadReleaseAsset(t *testing.T) {
	asset := get(widget + "/releases/assets/7")
	download := get("/downloads/widget-0.8.0.tgz")
	read := func(limit int64) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			b, err := c.ReadReleaseAsset(context.Background(), releasedRepo, 7, limit)
			return string(b), err
		}
	}
	redirect := map[string]http.Header{asset: {"Location": {"/downloads/widget-0.8.0.tgz"}}}
	runAPICases(t, []apiCase{
		{name: "ReadReleaseAsset follows GitHub's redirect to the file and returns its bytes",
			routes: map[string][]reply{asset: {{status: http.StatusFound}}, download: {{body: "packed bytes"}}}, headers: redirect,
			call: read(1 << 20), want: "packed bytes", requests: []string{asset, download},
			check: func(t *testing.T, f *fakeGitHub) {
				if got := f.accepts(asset); got != "application/octet-stream" {
					t.Errorf("the asset request asked for %q, want application/octet-stream, so GitHub sends the file rather than its description", got)
				}
			}},
		{name: "ReadReleaseAsset refuses a file longer than its bound, naming the bound",
			routes: map[string][]reply{asset: {{body: strings.Repeat("x", 65)}}},
			call:   read(64), want: "", err: errAny, errHas: "longer than 64 bytes", requests: []string{asset}},
		{name: "ReadReleaseAsset names an asset GitHub does not show as a missing asset, which a missing repository is not",
			call: read(1 << 20), want: "", err: ghapi.ErrAssetNotFound, requests: []string{asset}},
		{name: "ReadReleaseAsset keeps GitHub's message after a redirect on its own host, as a renamed repository's is", headers: redirect, routes: map[string][]reply{asset: {{status: http.StatusMovedPermanently}}, download: {{http.StatusForbidden, `{"message":"no access"}`}}},
			call: read(1 << 20), want: "", err: errAny, errHas: "returned 403: no access", refused: true, requests: []string{asset, download}},
		{name: "ReadReleaseAsset leaves a server error retryable", routes: map[string][]reply{asset: {{http.StatusServiceUnavailable, `{"message":"unavailable for {auth}"}`}}},
			call: read(1 << 20), want: "", err: errAny, errHas: "returned 503", retryable: true, requests: []string{asset}},
	})
}

func TestActionsAccess(t *testing.T) {
	access := widget + "/actions/permissions/access"
	read := func(c *ghapi.Client) (any, error) { return c.ActionsAccess(context.Background(), releasedRepo) }
	set := func(level string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return nil, c.SetActionsAccess(context.Background(), releasedRepo, level)
		}
	}
	runAPICases(t, []apiCase{
		{name: "ActionsAccess reads who outside the repository may call its workflows",
			routes: map[string][]reply{get(access): {{body: `{"access_level":"none"}`}}},
			call:   read, want: "none", requests: []string{get(access)}},
		{name: "ActionsAccess fails on an answer naming no level GitHub takes, rather than reading it as a level",
			routes: map[string][]reply{get(access): {{body: `{}`}}},
			call:   read, want: "", err: errAny, errHas: `access level ""`, requests: []string{get(access)}},
		{name: "ActionsAccess fails on a refused read", routes: map[string][]reply{get(access): {{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`}}},
			call: read, want: "", err: errAny, errHas: "returned 403", requests: []string{get(access)}},
		{name: "SetActionsAccess sends the level GitHub answers with no content",
			routes: map[string][]reply{put(access): {{status: http.StatusNoContent}}},
			call:   set("organization"), want: nil, requests: []string{put(access)},
			check: func(t *testing.T, f *fakeGitHub) {
				if got := f.bodies(put(access)); len(got) != 1 || got[0]["access_level"] != "organization" {
					t.Errorf("the PUT sent %v, want access_level organization", got)
				}
			}},
		{name: "SetActionsAccess leaves a server error retryable", routes: map[string][]reply{put(access): {{http.StatusInternalServerError, `{"message":"oops"}`}}},
			call: set("organization"), want: nil, err: errAny, errHas: "returned 500", retryable: true, requests: []string{put(access)}},
		{name: "SetActionsAccess refuses a level GitHub does not know, before any request",
			call: set("everyone"), want: nil, err: errAny, errHas: `"everyone"`},
		{name: "SetActionsAccess refuses enterprise, which GitHub's reference does not list, before any request",
			call: set("enterprise"), want: nil, err: errAny, errHas: `"enterprise"`},
	})
}

func TestReadReleaseAsset_NoErrorNamesTheSignedAddressGitHubRedirectsTo(t *testing.T) {
	asset := widget + "/releases/assets/7"
	refusing := serve(t, &fakeGitHub{fallback: &reply{http.StatusForbidden, "no match for /signed-files?sig=made-up"}})
	for host, want := range map[string]string{
		"http://127.0.0.1:0":            "github GET " + asset + " unreachable: dial tcp",
		"https://downloads.example/%zz": "github GET " + asset + " unreachable: failed to parse Location header",
		refusing.Base:                   "refused:github-refused: github GET " + asset + " returned 403",
	} {
		c := serve(t, &fakeGitHub{routes: map[string][]reply{get(asset): {{status: http.StatusFound}}}, headers: map[string]http.Header{get(asset): {"Location": {host + "/signed-files?sig=made-up"}}}})
		if _, err := c.ReadReleaseAsset(context.Background(), releasedRepo, 7, 1<<20); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "signed-files") || strings.Contains(err.Error(), "made-up") {
			t.Errorf("a download redirected to %s = %v; want %q, and neither the path nor the query of that address", host, err, want)
		}
	}
}

// wire answers every request with the raw text answer, naming sent as the request it carried.
type wire struct {
	answer string
	sent   *http.Request
}

func (w wire) RoundTrip(*http.Request) (*http.Response, error) {
	return http.ReadResponse(bufio.NewReader(strings.NewReader(w.answer)), w.sent)
}

func TestReadReleaseAsset_KeepsAnAnswersMessageAndNoTextGoQuotesFromAMalformedOne(t *testing.T) {
	const refusal = "HTTP/1.1 403 Forbidden\r\n\r\n" + `{"message":"no access"}`
	for answered, want := range map[wire]string{
		{refusal, nil}: "returned 403: no access",
		{refusal, &http.Request{URL: &url.URL{Host: "rewritten.example"}}}:                       "returned 403: no access",
		{"HTTP/1.1 200 OK\r\n/signed-files\r\n\r\n", nil}:                                        `unreachable: malformed MIME header: missing colon: "..."`,
		{"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n/signed-files\r\n\r\n", nil}: `reading the answer: malformed MIME header: missing colon: "..."`,
	} {
		if _, err := ghapi.NewClient("https://github.example", token, &http.Client{Transport: answered}).ReadReleaseAsset(context.Background(), releasedRepo, 7, 1<<20); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("the answer %q = %v; want an error ending on %s", answered.answer, err, want)
		}
	}
}

func TestSendError_KeepsTheCauseACallerMatchesWithoutTheAddress(t *testing.T) {
	for _, cause := range []error{&ghapi.RateLimited{}, context.DeadlineExceeded, context.Canceled, &net.OpError{Op: "dial", Err: errors.New("connection refused")}} {
		if err := ghapi.SendError(http.MethodGet, widget, &url.Error{Op: "Get", URL: "https://downloads.example/signed-files?sig=made-up", Err: cause}); !errors.Is(err, cause) || !strings.HasSuffix(err.Error(), ": "+cause.Error()) || strings.Contains(err.Error(), "downloads.example") {
			t.Errorf("SendError = %v; want it to wrap and end on %q, without the address", err, cause)
		}
	}
}

func TestReadReleaseAsset_AMissingAssetIsNoMissingRepository(t *testing.T) {
	_, err := serve(t, &fakeGitHub{}).ReadReleaseAsset(context.Background(), releasedRepo, 7, 1<<20)
	if !errors.Is(err, ghapi.ErrAssetNotFound) || errors.Is(err, ghapi.ErrRepoNotFound) {
		t.Errorf("ReadReleaseAsset on a 404 = %v; want ErrAssetNotFound alone, so a caller never gives up on a repository that still exists", err)
	}
}
