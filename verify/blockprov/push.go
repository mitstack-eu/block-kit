package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/verify/provenance"
)

const (
	ociManifestType = "application/vnd.oci.image.manifest.v1+json"
	// defaultPushTimeout bounds one request with its body, so it leaves a record time to upload over a slow line.
	defaultPushTimeout = 5 * time.Minute
)

var emptyOCIConfig = []byte("{}")

// recordTag is the tag the publish workflow's probe also derives in shell, so the two must agree.
func recordTag(imageDigest string) string {
	return "sha256-" + strings.TrimPrefix(imageDigest, "sha256:") + ".prov"
}

func sha256Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func runPush(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recordPath := fs.String("record", "", "path to the record.json to push")
	registry := fs.String("registry", "", "registry host — bare (assumed https) or scheme+host")
	repo := fs.String("repo", "", "repository name inside the registry")
	imageDigest := fs.String("image-digest", "", "the image digest the record describes, sha256:...")
	username := fs.String("username", "", "registry basic auth username")
	password := fs.String("password", "", "registry basic auth password — mutually exclusive with --password-env")
	passwordEnv := fs.String("password-env", "", "environment variable holding the registry basic auth password — mutually exclusive with --password, and the way to keep a live credential out of argv")
	timeout := fs.Duration("timeout", defaultPushTimeout, "how long to wait for each of the registry's answers, an upload included")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stdout, err)
		return 2
	}
	if *recordPath == "" || *registry == "" || *repo == "" || *imageDigest == "" || *username == "" {
		fmt.Fprintln(stdout, "blockprov push: --record, --registry, --repo, --image-digest and --username are all required")
		return 2
	}
	if (*password == "") == (*passwordEnv == "") {
		fmt.Fprintln(stdout, "blockprov push: exactly one of --password or --password-env is required")
		return 2
	}

	resolvedPassword := *password
	if *passwordEnv != "" {
		resolvedPassword = os.Getenv(*passwordEnv)
		if resolvedPassword == "" {
			fmt.Fprintf(stdout, "blockprov push: environment variable %q named by --password-env is empty or unset\n", *passwordEnv)
			return 2
		}
	}

	recordBytes, err := os.ReadFile(*recordPath)
	if err != nil {
		fmt.Fprintf(stdout, "blockprov push: reading record: %v\n", err)
		return 1
	}

	client := &ociClient{
		base:     normalizeRegistry(*registry),
		repo:     *repo,
		username: *username,
		password: resolvedPassword,
		actions:  "push,pull",
		http:     &http.Client{Timeout: *timeout},
	}

	recordDigest, err := client.uploadBlob(recordBytes)
	if err != nil {
		fmt.Fprintf(stdout, "blockprov push: %v\n", err)
		return 1
	}
	configDigest, err := client.uploadBlob(emptyOCIConfig)
	if err != nil {
		fmt.Fprintf(stdout, "blockprov push: %v\n", err)
		return 1
	}

	// No subject descriptor: a referrer would not survive the platform's untagged-image lifecycle policy, so the manifest is a tagged artifact.
	manifest := map[string]interface{}{
		"schemaVersion": 2,
		"mediaType":     ociManifestType,
		"artifactType":  provenance.ArtifactType,
		"config": map[string]interface{}{
			"mediaType": "application/vnd.oci.empty.v1+json",
			"digest":    configDigest,
			"size":      len(emptyOCIConfig),
		},
		"layers": []map[string]interface{}{
			{
				"mediaType": provenance.ArtifactType,
				"digest":    recordDigest,
				"size":      len(recordBytes),
			},
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		fmt.Fprintf(stdout, "blockprov push: encoding manifest: %v\n", err)
		return 1
	}

	tag := recordTag(*imageDigest)
	if err := client.refuseHeldRecord(tag); err != nil {
		fmt.Fprintf(stdout, "blockprov push: %v\n", err)
		return 1
	}
	if err := client.putManifest(tag, manifestBytes); err != nil {
		fmt.Fprintf(stdout, "blockprov push: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "blockprov push: pushed %s/%s:%s\n", client.base, *repo, tag)
	return 0
}

// normalizeRegistry leaves a scheme+host as given so a test can point --registry at a plain-http httptest server.
func normalizeRegistry(registry string) string {
	if strings.HasPrefix(registry, "http://") || strings.HasPrefix(registry, "https://") {
		return registry
	}
	return "https://" + registry
}

type ociClient struct {
	base     string
	repo     string
	username string
	password string
	// actions is what the client asks a registry's token service to allow on repo.
	actions string
	token   string
	http    *http.Client
}

// drainAndClose reads body to completion so the transport can reuse the connection.
func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, body)
	body.Close()
}

func (c *ociClient) do(method, rawURL string, body []byte, contentType string) (*http.Response, error) {
	req, err := c.request(method, rawURL, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.send(req)
}

// send answers a registry that asks for a Bearer token, as ghcr.io does, with one bought for the basic credentials, and every other registry gets the credentials themselves.
func (c *ociClient) send(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil || c.token != "" || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	challenge, asked := strings.CutPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer ")
	if !asked {
		return resp, nil
	}
	drainAndClose(resp.Body)
	if err := c.fetchToken(challenge); err != nil {
		return nil, fmt.Errorf("asking the registry for a token: %w", err)
	}
	again := req.Clone(req.Context())
	if req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	again.Header.Set("Authorization", "Bearer "+c.token)
	return c.http.Do(again)
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// fetchToken sends the password only to the registry's own scheme and host, since the challenge naming the token service arrives before anything proved who wrote it.
func (c *ociClient) fetchToken(challenge string) error {
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		params[m[1]] = m[2]
	}
	registry, err := url.Parse(c.base)
	if err != nil {
		return err
	}
	realm, err := url.Parse(params["realm"])
	if err != nil {
		return err
	}
	if realm.Scheme != registry.Scheme || realm.Host != registry.Host {
		return fmt.Errorf("its token service %q is on another host than %s, so the password is not sent there", params["realm"], c.base)
	}
	query := realm.Query()
	query.Set("service", params["service"])
	query.Set("scope", "repository:"+c.repo+":"+c.actions)
	realm.RawQuery = query.Encode()

	req, err := http.NewRequest(http.MethodGet, realm.String(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.username, c.password)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the token service returned %d", resp.StatusCode)
	}
	var answer struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, pulledMaxBytes)).Decode(&answer); err != nil {
		return fmt.Errorf("decoding the token service's answer: %w", err)
	}
	if c.token = cmp.Or(answer.Token, answer.AccessToken); c.token == "" {
		return errors.New("the token service's answer holds no token")
	}
	return nil
}

func (c *ociClient) request(method, rawURL string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, rawURL, reader)
	if err != nil {
		return nil, fmt.Errorf("building %s %s: %w", method, rawURL, err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		req.SetBasicAuth(c.username, c.password)
	}
	return req, nil
}

func (c *ociClient) uploadBlob(data []byte) (digest string, err error) {
	digest = sha256Digest(data)

	startURL := c.base + "/v2/" + c.repo + "/blobs/uploads/"
	startResp, err := c.do(http.MethodPost, startURL, nil, "")
	if err != nil {
		return "", fmt.Errorf("starting blob upload: %w", err)
	}
	drainAndClose(startResp.Body)
	if startResp.StatusCode/100 != 2 {
		return "", fmt.Errorf("starting blob upload: registry returned %d", startResp.StatusCode)
	}
	location := startResp.Header.Get("Location")
	if location == "" {
		return "", fmt.Errorf("starting blob upload: registry returned no Location header")
	}

	putURL, err := resolveAgainst(c.base, location)
	if err != nil {
		return "", fmt.Errorf("resolving blob upload location: %w", err)
	}
	putURL, err = withQueryParam(putURL, "digest", digest)
	if err != nil {
		return "", fmt.Errorf("adding digest to blob upload location: %w", err)
	}

	putResp, err := c.do(http.MethodPut, putURL, data, "application/octet-stream")
	if err != nil {
		return "", fmt.Errorf("completing blob upload: %w", err)
	}
	defer drainAndClose(putResp.Body)
	if putResp.StatusCode/100 != 2 {
		return "", fmt.Errorf("completing blob upload: registry returned %d", putResp.StatusCode)
	}
	return digest, nil
}

// refuseHeldRecord fails where tag already holds a record, on a registry that issued a token, since ghcr.io lets a push move a tag that ECR keeps.
func (c *ociClient) refuseHeldRecord(tag string) error {
	if c.token == "" {
		return nil
	}
	req, err := c.request(http.MethodGet, c.base+"/v2/"+c.repo+"/manifests/"+tag, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", ociManifestType)
	resp, err := c.send(req)
	if err != nil {
		return fmt.Errorf("reading whether %s holds a record: %w", tag, err)
	}
	defer drainAndClose(resp.Body)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil
	case resp.StatusCode/100 == 2:
		return fmt.Errorf("%s already holds a record, which another version of this image may own; replacing it is refused", tag)
	}
	return fmt.Errorf("reading whether %s holds a record: registry returned %d", tag, resp.StatusCode)
}

func (c *ociClient) putManifest(tag string, manifest []byte) error {
	manifestURL := c.base + "/v2/" + c.repo + "/manifests/" + tag
	resp, err := c.do(http.MethodPut, manifestURL, manifest, ociManifestType)
	if err != nil {
		return fmt.Errorf("pushing manifest: %w", err)
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("pushing manifest: registry returned %d", resp.StatusCode)
	}
	return nil
}

// resolveAgainst accepts an absolute or registry-relative ref, as the OCI distribution spec allows either.
func resolveAgainst(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(r).String(), nil
}

func withQueryParam(rawURL, key, value string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
