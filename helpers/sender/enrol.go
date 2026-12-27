package sender

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// storedKey is what the key file holds: the copy's private key, the enrolment it proves, and the hash of the code or the block and version that made it, so a new code or release enrols the copy again.
type storedKey struct {
	EnrolmentID string             `json:"enrolmentId"`
	PrivateKey  ed25519.PrivateKey `json:"privateKey"`
	CodeHash    string             `json:"codeHash"`
	BlockID     string             `json:"blockId,omitempty"`
	Version     string             `json:"version,omitempty"`
}

// errEnrolmentGone is a fetch answered 401: the platform removed the copy's enrolment or let it idle out.
var errEnrolmentGone = errors.New("the platform holds no enrolment for this copy's key")

// readToken reads the cluster's token afresh, since the cluster renews the file in place; an error names the file and never its content.
func readToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("sender: reading the token file %s named by %s: %w", path, TokenFileSetting, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("sender: the token file %s named by %s holds no token", path, TokenFileSetting)
	}
	return token, nil
}

func codeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// loadKey answers nil when no key is stored, and refuses a file that is not a regular file only its owner can access, since it holds the copy's private key.
func loadKey(path string) (*storedKey, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sender: reading the key file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("sender: the key file %s must be a regular file only its owner can read, mode 0600, and is %v", path, info.Mode())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("sender: reading the key file: %w", err)
	}
	var k storedKey
	if err := json.Unmarshal(raw, &k); err != nil {
		return nil, fmt.Errorf("sender: the key file %s does not decode: %w", path, err)
	}
	if k.EnrolmentID == "" || len(k.PrivateKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("sender: the key file %s holds no enrolment and private key", path)
	}
	return &k, nil
}

// saveKey writes the key beside its final path and renames it, so a crash never leaves half a key.
func saveKey(path string, k storedKey) error {
	raw, err := json.Marshal(k)
	if err != nil {
		return fmt.Errorf("sender: encoding the key file: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sender-key-*")
	if err != nil {
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("sender: writing the key file: %w", err)
	}
	return nil
}

// enrolRequest carries a code, or in its place the cluster's token with the release it runs.
type enrolRequest struct {
	Code                string `json:"code,omitempty"`
	ServiceAccountToken string `json:"serviceAccountToken,omitempty"`
	PublicKey           string `json:"publicKey"`
	BlockID             string `json:"blockId,omitempty"`
	Version             string `json:"version,omitempty"`
}

// enrolBody reads the cluster's token at each attempt, so a retry carries the token the cluster renewed.
func (c *copyClient) enrolBody(pub ed25519.PublicKey) ([]byte, error) {
	req := enrolRequest{Code: c.cfg.EnrolmentCode, PublicKey: base64.RawURLEncoding.EncodeToString(pub), BlockID: c.cfg.BlockID, Version: c.cfg.Version}
	if c.byToken {
		token, err := readToken(c.cfg.TokenFile)
		if err != nil {
			return nil, err
		}
		req.ServiceAccountToken = token
	}
	return json.Marshal(req)
}

// enrol stores the private key with the enrolment it proves, so a restart reuses it, and waits out a platform that cannot answer.
func (c *copyClient) enrol(ctx context.Context) (*storedKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sender: making the copy's key: %w", err)
	}
	backOff := backOff{clock: c.cfg.Clock}
	for {
		body, err := c.enrolBody(pub)
		if err != nil {
			return nil, err
		}
		a, err := c.post(ctx, "/v1/agent/enrol", "", body, callTimeout)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil || a.status >= 500 || a.status == http.StatusTooManyRequests:
			c.cfg.Logf("sender: enrolling: %s", describe(a.status, a.raw, err))
			if !backOff.wait(ctx, a.retryAfter) {
				return nil, ctx.Err()
			}
			continue
		case a.status == http.StatusUnauthorized && c.byToken:
			c.cfg.Logf("sender: the platform refused the cluster's token, so this copy tries again with the token its cluster renews: %s", describe(a.status, a.raw, nil))
			if !backOff.wait(ctx, a.retryAfter) {
				return nil, ctx.Err()
			}
			continue
		case a.status == http.StatusUnauthorized:
			c.cfg.Logf("sender: the platform refused the enrolment code; this copy needs a new enrolment code from the console")
			return nil, ErrEnrolmentRefused
		case a.status != http.StatusCreated:
			return nil, fmt.Errorf("sender: enrolling: %s", describe(a.status, a.raw, nil))
		}
		var answer struct {
			EnrolmentID string `json:"enrolmentId"`
		}
		if err := json.Unmarshal(a.raw, &answer); err != nil || answer.EnrolmentID == "" {
			return nil, fmt.Errorf("sender: the platform's enrolment answer names no enrolment: %s", describe(a.status, a.raw, err))
		}
		k := storedKey{EnrolmentID: answer.EnrolmentID, PrivateKey: priv}
		if c.byToken {
			k.BlockID, k.Version = c.cfg.BlockID, c.cfg.Version
		} else {
			k.CodeHash = codeHash(c.cfg.EnrolmentCode)
		}
		if c.cfg.KeyFile != "" {
			if err := saveKey(c.cfg.KeyFile, k); err != nil {
				return nil, fmt.Errorf("sender: enrolled as %s, but its key was not stored, so a restart needs to enrol again: %w", answer.EnrolmentID, err)
			}
		}
		c.cfg.Logf("sender: enrolled as %s", answer.EnrolmentID)
		return &k, nil
	}
}

// replaceKey swaps in the key of a new enrolment, so the next copy token is signed by it.
func (c *copyClient) replaceKey(k *storedKey) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.key, c.token, c.expires = k, "", time.Time{}
}

// copyToken answers a token the copy's key signs, minting a new one a minute before the last expires, since the platform records a copy's request once per new token.
func (c *copyClient) copyToken() (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	now := c.cfg.Clock.Now()
	if c.token != "" && now.Add(time.Minute).Before(c.expires) {
		return c.token, nil
	}
	header, err := json.Marshal(map[string]string{"alg": "EdDSA", "kid": c.key.EnrolmentID, "typ": "JWT"})
	if err != nil {
		return "", err
	}
	expires := now.Add(TokenLifetime)
	claims, err := json.Marshal(map[string]any{"sub": c.key.EnrolmentID, "aud": c.origin + "/v1/agent", "iat": now.Unix(), "exp": expires.Unix()})
	if err != nil {
		return "", err
	}
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	c.token = signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.key.PrivateKey, []byte(signed)))
	c.expires = expires
	return c.token, nil
}

// maxAnswerBytes bounds what the copy reads of any answer, far above a job's largest body.
const maxAnswerBytes = 16 << 20

// answer is what the platform answered a post: its status, its body, and the wait a 429 names, zero when it names none.
type answer struct {
	status     int
	raw        []byte
	retryAfter time.Duration
}

// post asks the platform once; no answer, or a 5xx, may come from an address the platform has left, so its connection is given up, while a call the copy itself cut short, or any other answer, a 429 included, keeps it.
func (c *copyClient) post(ctx context.Context, path, token string, body []byte, timeout time.Duration) (answer, error) {
	client := c.connections.current()
	a, err := c.postOver(ctx, client, path, token, body, timeout)
	if ctx.Err() == nil && (err != nil || a.status >= 500) {
		c.connections.fail(client)
	}
	return a, err
}

func (c *copyClient) postOver(ctx context.Context, client *http.Client, path, token string, body []byte, timeout time.Duration) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+path, bytes.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	return answer{status: resp.StatusCode, raw: raw, retryAfter: retryAfterOf(resp)}, err
}

// retryAfterOf reads a 429's Retry-After in whole seconds, as the platform writes it, held to LongestRetryAfter.
func retryAfterOf(resp *http.Response) time.Duration {
	if resp.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(min(seconds, int(LongestRetryAfter/time.Second))) * time.Second
}

// describe names a failed call for a log line, trimming the platform's answer so a long one cannot flood the log.
func describe(status int, raw []byte, err error) string {
	if err != nil {
		return err.Error()
	}
	if len(raw) > 200 {
		raw = raw[:200]
	}
	return fmt.Sprintf("the platform answered %d %s", status, bytes.TrimSpace(raw))
}
