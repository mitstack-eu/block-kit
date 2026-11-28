package ghapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/crypto/nacl/box"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// maxPublicKeyBody bounds GitHub's answer for a repository's Actions public key, which holds a key id and 44 base64 characters.
const maxPublicKeyBody = 4 << 10

const publicKeyBytes = 32

// actionsKey is the public key GitHub's Actions-secret API requires each value sealed under, with the id a write names it by.
type actionsKey struct {
	id  string
	key [publicKeyBytes]byte
}

// safeSecretName refuses a name GitHub refuses for an Actions secret, including the reserved GITHUB_ prefix, so a set is judged whole before its first write.
func safeSecretName(name string) error {
	if !safeVariableNameRE.MatchString(name) || strings.HasPrefix(strings.ToUpper(name), "GITHUB_") {
		return fmt.Errorf("ghapi: invalid secret name %q", name)
	}
	return nil
}

// SetActionsSecrets seals each value under the repository's Actions public key and writes it, in name order, after checking every name; each write replaces the value, so running a failed set again finishes it.
func (c *Client) SetActionsSecrets(ctx context.Context, repoFullName string, secrets map[string]string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(secrets))
	for _, name := range names {
		if err := safeSecretName(name); err != nil {
			return err
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := contract.RefuseWrite(ctx, http.MethodPut); err != nil {
		return fmt.Errorf("ghapi: setting Actions secrets on %s: %w", repo, err)
	}

	key, err := c.actionsPublicKey(ctx, repo)
	if err != nil {
		return err
	}
	for i, name := range names {
		if err := c.putSecret(ctx, repo, name, secrets[name], key); err != nil {
			written := "none"
			if i > 0 {
				written = strings.Join(names[:i], ", ")
			}
			return fmt.Errorf("ghapi: writing secret %s to %s failed with %s written before it, so run the set again: %w", name, repo, written, err)
		}
	}
	return nil
}

func (c *Client) actionsPublicKey(ctx context.Context, repo string) (actionsKey, error) {
	path := "/repos/" + repo + "/actions/secrets/public-key"
	var answer struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"`
	}
	if err := c.getJSON(ctx, path, maxPublicKeyBody, &answer); err != nil {
		return actionsKey{}, err
	}
	if answer.KeyID == "" {
		return actionsKey{}, fmt.Errorf("ghapi: github GET %s answered no key_id", path)
	}
	raw, err := base64.StdEncoding.DecodeString(answer.Key)
	if err != nil || len(raw) != publicKeyBytes {
		return actionsKey{}, fmt.Errorf("ghapi: github GET %s answered a public key that is not %d base64-encoded bytes", path, publicKeyBytes)
	}
	k := actionsKey{id: answer.KeyID}
	copy(k.key[:], raw)
	return k, nil
}

// putSecret sends only the sealed value, so GitHub and every log line in between never see the plaintext.
func (c *Client) putSecret(ctx context.Context, repo, name, value string, key actionsKey) error {
	sealed, err := box.SealAnonymous(nil, []byte(value), &key.key, rand.Reader)
	if err != nil {
		return fmt.Errorf("ghapi: sealing secret %s: %w", name, err)
	}
	path := "/repos/" + repo + "/actions/secrets/" + name
	resp, err := c.doJSON(ctx, http.MethodPut, path, map[string]string{
		"encrypted_value": base64.StdEncoding.EncodeToString(sealed),
		"key_id":          key.id,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return AnswerError("PUT "+path, resp.StatusCode, resp.Header, []byte(safe.Scrub(string(raw), value)), c.Token)
	}
	return nil
}

// DeleteActionsSecrets removes each named secret after checking every name, counting a secret already gone as removed so a teardown can repeat.
func (c *Client) DeleteActionsSecrets(ctx context.Context, repoFullName string, names ...string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := safeSecretName(name); err != nil {
			return err
		}
	}
	if err := contract.RefuseWrite(ctx, http.MethodDelete); err != nil {
		return fmt.Errorf("ghapi: removing Actions secrets from %s: %w", repo, err)
	}

	for _, name := range names {
		if err := c.deleteSecret(ctx, repo, name); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) deleteSecret(ctx context.Context, repo, name string) error {
	path := "/repos/" + repo + "/actions/secrets/" + name
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.Base+path, nil)
	if err != nil {
		return fmt.Errorf("ghapi: build request: %w", err)
	}
	c.headers(req)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("ghapi: github unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return AnswerError("DELETE "+path, resp.StatusCode, resp.Header, raw, c.Token)
}
