package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// oldestReusing is the first release whose signature counts on an image signed exactly once, since a release before oldestProven could sign an earlier run's image again, which keeps its earlier signature. Raise it to oldestProven once no repository's main image is signed by an older release any more.
var oldestReusing = release{0, 127, 1}

// signedOnce fails unless the packages of the repository's owner, which a pull request cannot choose as it can the registry, list exactly one signature of the image and cosign fetched exactly one, since cosign skips one it cannot fetch without a word.
func (p publishedBase) signedOnce(repository, digest, bundles string) error {
	owner, _, _ := strings.Cut(strings.ToLower(p.repository), "/")
	if packages := "ghcr.io/" + owner + "/"; !strings.HasPrefix(repository, packages) {
		return fmt.Errorf("the list of an image outside %s proves nothing", packages)
	}
	if fetched := strings.Count(strings.TrimSpace(bundles), "\n") + 1; fetched != 1 {
		return fmt.Errorf("cosign fetched %d", fetched)
	}
	listed, err := output(p.crane, "manifest", repository+":"+strings.Replace(digest, ":", "-", 1))
	if err != nil {
		return fmt.Errorf("the registry's list cannot be read: %w", err)
	}
	var list struct {
		Manifests []json.RawMessage `json:"manifests"`
	}
	if err := json.Unmarshal([]byte(listed), &list); err != nil {
		return fmt.Errorf("the registry's list cannot be read: %w", err)
	}
	if len(list.Manifests) != 1 {
		return fmt.Errorf("the registry lists %d", len(list.Manifests))
	}
	return nil
}
