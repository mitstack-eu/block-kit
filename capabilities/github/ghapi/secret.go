package ghapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/crypto/nacl/box"

	"github.com/mitstack-eu/block-kit/contract"
)

// ErrRepoNotFound is returned by DeleteActionsSecrets when the repository answers 404 too, so a caller that deleted the repository itself may count its secrets as gone.
var ErrRepoNotFound = errors.New("ghapi: the repository answers 404, so it is gone or the token cannot see it")

// maxPublicKeyBody bounds GitHub's answer for a repository's Actions public key, which holds a key id and 44 base64 characters.
const maxPublicKeyBody = 4 << 10

const publicKeyBytes = 32

// maxSecretValueBytes is GitHub's limit on an Actions secret's value.
const maxSecretValueBytes = 48 << 10

// actionsKey is the public key GitHub's Actions-secret API requires each value sealed under, with the id a write names it by.
type actionsKey struct {
	id  string
	key [publicKeyBytes]byte
}

// safeSecretName refuses a name GitHub refuses for an Actions secret, including the reserved GITHUB_ prefix.
func safeSecretName(name string) error {
	if !safeVariableNameRE.MatchString(name) || strings.HasPrefix(strings.ToUpper(name), "GITHUB_") {
		return fmt.Errorf("ghapi: invalid secret name %q", name)
	}
	return nil
}

// checkSecretSet refuses every set GitHub would refuse part way, so a refusal comes before the first write.
func checkSecretSet(secrets map[string]string) ([]string, error) {
	names := slices.Sorted(maps.Keys(secrets))
	byUpper := make(map[string]string, len(names))
	for _, name := range names {
		if err := safeSecretName(name); err != nil {
			return nil, err
		}
		upper := strings.ToUpper(name)
		if other, ok := byUpper[upper]; ok {
			return nil, fmt.Errorf("ghapi: secret names %q and %q differ only in case, and GitHub stores them as one secret", other, name)
		}
		byUpper[upper] = name
		if len(secrets[name]) > maxSecretValueBytes {
			return nil, fmt.Errorf("ghapi: the value of secret %s is over GitHub's limit of %d bytes", name, maxSecretValueBytes)
		}
	}
	return names, nil
}

// SetActionsSecrets seals each value under the repository's Actions public key and writes it in name order, sending nothing for an empty set; each write replaces the value, so running a failed set again finishes it.
func (c *Client) SetActionsSecrets(ctx context.Context, repoFullName string, secrets map[string]string) error {
	repo, err := SafeRepo(repoFullName)
	if err != nil {
		return err
	}
	names, err := checkSecretSet(secrets)
	if err != nil || len(names) == 0 {
		return err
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
			return fmt.Errorf("ghapi: writing secret %s to %s failed, so run the set again, with secrets written before it: %s: %w", name, repo, listOrNone(names[:i]), err)
		}
	}
	return nil
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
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

// putSecret puts only the sealed value on the wire, so no log line or error can carry the plaintext.
func (c *Client) putSecret(ctx context.Context, repo, name, value string, key actionsKey) error {
	sealed, err := box.SealAnonymous(nil, []byte(value), &key.key, rand.Reader)
	if err != nil {
		return fmt.Errorf("ghapi: sealing secret %s: %w", name, err)
	}
	path := "/repos/" + repo + "/actions/secrets/" + name
	status, header, raw, err := c.sendJSON(ctx, http.MethodPut, path, map[string]string{
		"encrypted_value": base64.StdEncoding.EncodeToString(sealed),
		"key_id":          key.id,
	})
	if err != nil {
		return err
	}
	if status >= 300 {
		return AnswerError("PUT "+path, status, header, []byte(raw), c.Token)
	}
	return nil
}

// DeleteActionsSecrets removes each named secret, counting a 404 as removed once a read finds the repository, so a teardown can repeat.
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
	if len(names) == 0 {
		return nil
	}
	if err := contract.RefuseWrite(ctx, http.MethodDelete); err != nil {
		return fmt.Errorf("ghapi: removing Actions secrets from %s: %w", repo, err)
	}

	repoFound := false
	for i, name := range names {
		gone, err := c.deleteSecret(ctx, repo, name)
		if err == nil && gone && !repoFound {
			err = c.findSecretsRepo(ctx, repo)
			repoFound = err == nil
		}
		if err != nil {
			return fmt.Errorf("ghapi: removing secret %s from %s failed, with secrets removed before it: %s: %w", name, repo, listOrNone(names[:i]), err)
		}
	}
	return nil
}

// deleteSecret reports gone when GitHub answers 404, which it sends alike for a secret and for a repository that is missing.
func (c *Client) deleteSecret(ctx context.Context, repo, name string) (gone bool, err error) {
	path := "/repos/" + repo + "/actions/secrets/" + name
	status, header, raw, err := c.sendDelete(ctx, path)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return true, nil
	case status == http.StatusNoContent || status == http.StatusOK:
		return false, nil
	}
	return false, AnswerError("DELETE "+path, status, header, raw, c.Token)
}

// findSecretsRepo reads the repository's Actions public key, which answers 200 whenever the token can reach the repository's secrets.
func (c *Client) findSecretsRepo(ctx context.Context, repo string) error {
	path := "/repos/" + repo + "/actions/secrets/public-key"
	status, raw, header, err := c.get(ctx, path, maxPublicKeyBody)
	switch {
	case err != nil:
		return err
	case status == http.StatusOK:
		return nil
	case status == http.StatusNotFound:
		return fmt.Errorf("github GET %s answered 404: %w", path, ErrRepoNotFound)
	}
	return AnswerError("GET "+path, status, header, raw, c.Token)
}
