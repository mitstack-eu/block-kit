package ghapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/box"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
)

const (
	secrets   = widget + "/actions/secrets/"
	publicKey = secrets + "public-key"
	accessKey = "STORE_ACCESS_KEY"
	secretKey = "STORE_SECRET_KEY"
	keyID     = "1234567890123456789"
)

// repoKey is a repository's Actions key pair, whose public half the fake serves as GitHub does.
type repoKey struct{ pub, priv *[32]byte }

func newRepoKey(t *testing.T) repoKey {
	t.Helper()
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating the repository's key pair: %v", err)
	}
	return repoKey{pub, priv}
}

func (k repoKey) answer() reply {
	return reply{body: `{"key_id":"` + keyID + `","key":"` + base64.StdEncoding.EncodeToString(k.pub[:]) + `"}`}
}

func (k repoKey) holds(want map[string]string) func(t *testing.T, f *fakeGitHub) {
	return func(t *testing.T, f *fakeGitHub) {
		t.Helper()
		for name, value := range want {
			bodies := f.bodies(put(secrets + name))
			if len(bodies) == 0 {
				t.Errorf("secret %s was never written, want it to hold %q", name, value)
				continue
			}
			last := bodies[len(bodies)-1]
			sealed, err := base64.StdEncoding.DecodeString(fmt.Sprint(last["encrypted_value"]))
			opened, ok := box.OpenAnonymous(nil, sealed, k.pub, k.priv)
			if err != nil || !ok || string(opened) != value || last["key_id"] != keyID {
				t.Errorf("secret %s holds %q under key %v (opened %t), want %q under key %s", name, opened, last["key_id"], ok, value, keyID)
			}
		}
	}
}

func TestSetActionsSecrets(t *testing.T) {
	key := newRepoKey(t)
	current := map[string]string{accessKey: "AKREAD00000000000001", secretKey: "read-secret-current"}
	set := func(values map[string]string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return nil, c.SetActionsSecrets(context.Background(), "acme/widget", values)
		}
	}
	writes := []string{get(publicKey), put(secrets + accessKey), put(secrets + secretKey)}
	cases := []apiCase{
		{name: "two secrets are sealed under the repository's key after one read of it",
			routes: map[string][]reply{get(publicKey): {key.answer()}, put(secrets + accessKey): {{status: http.StatusCreated}}, put(secrets + secretKey): {{status: http.StatusCreated}}},
			call:   set(current), requests: writes, check: key.holds(current)},
		{name: "a write that fails after the first secret is written is put right by running it again with the current values",
			routes: map[string][]reply{get(publicKey): {key.answer()}, put(secrets + accessKey): {{status: http.StatusCreated}, {status: http.StatusNoContent}},
				put(secrets + secretKey): {{http.StatusInternalServerError, `{"message":"Server Error"}`}, {status: http.StatusCreated}}},
			call: func(c *ghapi.Client) (any, error) {
				stale := map[string]string{accessKey: "AKREAD00000000000000", secretKey: "read-secret-stale"}
				err := c.SetActionsSecrets(context.Background(), "acme/widget", stale)
				if err == nil || !strings.Contains(err.Error(), secretKey) || !strings.Contains(err.Error(), accessKey) {
					return nil, fmt.Errorf("first run error = %v, want one naming %s as failed and %s as written", err, secretKey, accessKey)
				}
				return nil, c.SetActionsSecrets(context.Background(), "acme/widget", current)
			},
			requests: append(writes, writes...), check: key.holds(current)},
		{name: "a refused write echoing the token fails naming the secret without carrying the token",
			routes: map[string][]reply{get(publicKey): {key.answer()}, put(secrets + accessKey): {{http.StatusUnprocessableEntity, `{"message":"bad key {auth}"}`}}},
			call:   set(current), err: errAny, refused: true, errHas: accessKey, requests: writes[:2]},
		{name: "a public key that is not 32 bytes is refused before any secret is written",
			routes: map[string][]reply{get(publicKey): {{body: `{"key_id":"` + keyID + `","key":"` + base64.StdEncoding.EncodeToString([]byte("short")) + `"}`}}},
			call:   set(current), err: errAny, errHas: "public key", requests: writes[:1]},
		{name: "a public key answer with no key id is refused before any secret is written",
			routes: map[string][]reply{get(publicKey): {{body: `{"key":"` + base64.StdEncoding.EncodeToString(key.pub[:]) + `"}`}}},
			call:   set(current), err: errAny, errHas: "key_id", requests: writes[:1]},
		{name: "an unreadable public key fails as retryable before any secret is written",
			routes: map[string][]reply{get(publicKey): {{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}},
			call:   set(current), err: errAny, retryable: true, errHas: "returned 502", requests: writes[:1]},
		{name: "a read-only request reads no key and writes nothing",
			call: func(c *ghapi.Client) (any, error) {
				return nil, c.SetActionsSecrets(contract.WithReadOnly(context.Background()), "acme/widget", current)
			},
			err: contract.ErrReadOnly},
	}
	refusedBeforeAnyRequest := map[string]struct {
		values map[string]string
		errHas string
	}{
		"a pair of names GitHub reads as one secret":     {map[string]string{accessKey: "new", strings.ToLower(accessKey): "old"}, "differ only in case"},
		"a value over GitHub's limit beside a valid one": {map[string]string{accessKey: "v", secretKey: strings.Repeat("a", 48<<10+1)}, "49152 bytes"},
	}
	for name, tc := range refusedBeforeAnyRequest {
		cases = append(cases, apiCase{name: name + " is refused before any request", call: set(tc.values), err: errAny, errHas: tc.errHas})
	}
	for _, name := range []string{"a/b", "1ABC", "GITHUB_TOKEN", "github_pat", ""} {
		cases = append(cases, apiCase{name: fmt.Sprintf("the malformed name %q beside a valid one is refused before any request", name),
			call: set(map[string]string{accessKey: "v", name: "v"}), err: errAny, errHas: "invalid secret name"})
	}
	runAPICases(t, cases)
}

func TestSetActionsSecrets_NoLogLineOrErrorCarriesASecretValue(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	key := newRepoKey(t)
	f := &fakeGitHub{routes: map[string][]reply{get(publicKey): {key.answer()}, put(secrets + accessKey): {{status: http.StatusCreated}},
		put(secrets + secretKey): {{http.StatusUnprocessableEntity, `{"message":"rejected"}`}}}}
	values := map[string]string{accessKey: "AKREAD00000000000001", secretKey: "read-secret-current"}

	err := serve(t, f).SetActionsSecrets(context.Background(), "acme/widget", values)

	if err == nil {
		t.Fatalf("SetActionsSecrets with a refused write returned no error")
	}
	for _, value := range values {
		if strings.Contains(err.Error(), value) || strings.Contains(logged.String(), value) {
			t.Errorf("value %q reached the error %q or the log %q, want it in neither", value, err, logged.String())
		}
	}
	if !strings.Contains(logged.String(), "/actions/secrets/") {
		t.Errorf("log = %q, want a line per call naming the secrets route", logged.String())
	}
}

func TestDeleteActionsSecrets(t *testing.T) {
	remove := func(names ...string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			return nil, c.DeleteActionsSecrets(context.Background(), "acme/widget", names...)
		}
	}
	both := []string{del(secrets + accessKey), del(secrets + secretKey)}
	runAPICases(t, []apiCase{
		{name: "two held secrets are each removed",
			routes: map[string][]reply{del(secrets + accessKey): {{status: http.StatusNoContent}}, del(secrets + secretKey): {{status: http.StatusNoContent}}},
			call:   remove(accessKey, secretKey), requests: both},
		{name: "secrets already gone are no error once one read finds the repository, so a teardown can repeat",
			routes: map[string][]reply{get(publicKey): {newRepoKey(t).answer()}},
			call:   remove(accessKey, secretKey), requests: []string{both[0], get(publicKey), both[1]}},
		{name: "a repository that answers 404 fails as not found, never read as removed",
			call: remove(accessKey, secretKey), err: ghapi.ErrRepoNotFound, requests: []string{both[0], get(publicKey)}},
		{name: "a refused remove is surfaced naming the secret, never read as removed",
			routes: map[string][]reply{del(secrets + accessKey): {{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`}}},
			call:   remove(accessKey, secretKey), err: errAny, refused: true, errHas: accessKey, requests: both[:1]},
		{name: "a remove that fails part way names the secrets removed before it",
			routes: map[string][]reply{del(secrets + accessKey): {{status: http.StatusNoContent}}, del(secrets + secretKey): {{http.StatusBadGateway, `{"message":"Bad Gateway"}`}}},
			call:   remove(accessKey, secretKey), err: errAny, retryable: true, errHas: "removed before it: " + accessKey, requests: both},
		{name: "a read-only request removes nothing",
			call: func(c *ghapi.Client) (any, error) {
				return nil, c.DeleteActionsSecrets(contract.WithReadOnly(context.Background()), "acme/widget", accessKey)
			},
			err: contract.ErrReadOnly},
		{name: "a malformed name beside a valid one is refused before any request",
			call: remove(accessKey, "../x"), err: errAny, errHas: "invalid secret name"},
	})
}
