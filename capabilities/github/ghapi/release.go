package ghapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
)

// maxReleasesBody bounds one page of 100 releases, whose notes GitHub sends whole at up to 125,000 characters each.
const maxReleasesBody = 16 << 20

type Release struct {
	TagName    string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []ReleaseAsset `json:"assets"`
}

type ReleaseAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// TagVersion returns the three numbers of a release tag such as v1.2.3, for slices.Compare to order, and nil for any other tag, such as a prerelease's or one with a number past nine digits, which may not fit an int.
func TagVersion(tag string) []int {
	parts := releaseTag.FindStringSubmatch(tag)
	if parts == nil {
		return nil
	}
	version := make([]int, 0, len(parts)-1)
	for _, digits := range parts[1:] {
		number, _ := strconv.Atoi(digits)
		version = append(version, number)
	}
	return version
}

// Releases returns repoFullName's newest n releases, drafts and prereleases among them, in GitHub's order, newest created first.
func (c *Client) Releases(ctx context.Context, repoFullName string, n int) ([]Release, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > 100 {
		return nil, fmt.Errorf("ghapi: list %d releases of %s: GitHub lists between 1 and 100 in one page", n, repo)
	}
	var releases []Release
	if err := c.ReadJSON(ctx, "/repos/"+repo+"/releases?per_page="+strconv.Itoa(n), maxReleasesBody, &releases); err != nil {
		return nil, err
	}
	return releases, nil
}

// ErrReleaseNotFound is returned by ReleaseByTag when GitHub answers 404, as it does for a tag with no release and for a repository the token cannot see.
var ErrReleaseNotFound = errors.New("ghapi: no published release answers at the tag, so it is gone or the token cannot see its repository")

// ReleaseByTag returns the published release at tag.
func (c *Client) ReleaseByTag(ctx context.Context, repoFullName, tag string) (Release, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return Release{}, err
	}
	if tag == "" {
		return Release{}, fmt.Errorf("ghapi: reading a release of %s names no tag", repo)
	}
	path := "/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	raw, err := c.readOK(ctx, path, "", maxReleasesBody, ErrReleaseNotFound)
	if err != nil {
		return Release{}, err
	}
	var release Release
	if err := json.Unmarshal(raw, &release); err != nil {
		return Release{}, fmt.Errorf("ghapi: decode the answer to GET %s: %w", path, err)
	}
	return release, nil
}

// ErrAssetNotFound is returned by ReadReleaseAsset when GitHub answers 404 for the file, as it does once its release is deleted or re-created.
var ErrAssetNotFound = errors.New("ghapi: the release file answers 404, so it is gone or the token cannot see it")

// ReadReleaseAsset downloads the release file id of repoFullName, refusing one longer than limit bytes.
func (c *Client) ReadReleaseAsset(ctx context.Context, repoFullName string, id, limit int64) ([]byte, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	// This Accept makes GitHub redirect to the file's bytes, and Go's client drops the token when that redirect leaves GitHub's host.
	return c.readOK(ctx, "/repos/"+repo+"/releases/assets/"+strconv.FormatInt(id, 10), "application/octet-stream", limit, ErrAssetNotFound)
}

var actionsAccessLevels = map[string]bool{"none": true, "user": true, "organization": true}

func (c *Client) ActionsAccess(ctx context.Context, repoFullName string) (string, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return "", err
	}
	var access struct {
		Level string `json:"access_level"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+repo+"/actions/permissions/access", maxRepoBody, &access); err != nil {
		return "", err
	}
	if !actionsAccessLevels[access.Level] {
		return "", fmt.Errorf("ghapi: GitHub answered actions access level %q for %s, none of none, user or organization", access.Level, repo)
	}
	return access.Level, nil
}

// SetActionsAccess sets which repositories outside repoFullName may call its workflows and actions, refusing a level GitHub does not take before any request.
func (c *Client) SetActionsAccess(ctx context.Context, repoFullName, level string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	if !actionsAccessLevels[level] {
		return fmt.Errorf("ghapi: actions access level %q is none of none, user or organization", level)
	}
	path := "/repos/" + repo + "/actions/permissions/access"
	status, header, raw, err := c.sendJSON(ctx, http.MethodPut, path, map[string]string{"access_level": level})
	if err != nil {
		return err
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return AnswerError("PUT "+path, status, header, []byte(raw), c.Token)
	}
	return nil
}
