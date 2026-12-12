package ghapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/mitstack-eu/block-kit/helpers/bounded"
)

// maxReleasesBody bounds one page of releases, whose notes GitHub sends whole.
const maxReleasesBody = 4 << 20

// Release is one release of a repository and the files attached to it.
type Release struct {
	TagName    string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []ReleaseAsset `json:"assets"`
}

// ReleaseAsset is one file attached to a release, which ReadReleaseAsset downloads by its ID.
type ReleaseAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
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

// ReadReleaseAsset downloads the release file id of repoFullName, refusing one longer than limit bytes.
func (c *Client) ReadReleaseAsset(ctx context.Context, repoFullName string, id, limit int64) ([]byte, error) {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return nil, err
	}
	path := "/repos/" + repo + "/releases/assets/" + strconv.FormatInt(id, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	// GitHub answers this Accept with a redirect to the file, and the redirect drops the token on the other host.
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return nil, SendError(http.MethodGet, path, err)
	}
	defer resp.Body.Close()
	raw, err := bounded.Read(resp, "GET "+path, limit)
	switch {
	case err != nil:
		return nil, fmt.Errorf("ghapi: %w", err)
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("github GET %s answered 404: %w", path, ErrRepoNotFound)
	case resp.StatusCode != http.StatusOK:
		return nil, AnswerError("GET "+path, resp.StatusCode, resp.Header, raw[:min(len(raw), 4<<10)], c.Token)
	}
	return raw, nil
}

// actionsAccessLevels are the levels GitHub takes for which repositories outside one may call its workflows and actions.
var actionsAccessLevels = map[string]bool{"none": true, "user": true, "organization": true, "enterprise": true}

// ActionsAccess reads which repositories outside repoFullName may call its workflows and actions, as GitHub names the level.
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
	return access.Level, nil
}

// SetActionsAccess sets which repositories outside repoFullName may call its workflows and actions, refusing a level GitHub does not take before any request.
func (c *Client) SetActionsAccess(ctx context.Context, repoFullName, level string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	if !actionsAccessLevels[level] {
		return fmt.Errorf("ghapi: actions access level %q is none of none, user, organization or enterprise", level)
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
