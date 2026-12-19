package ghapi_test

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	token  = "ghs_super-secret-installation-token-999"
	widget = "/repos/acme/widget"
	gitops = "/repos/acme/gitops"
)

const (
	shaBase       = "0b95b71f5e6d0a8c4ad1e7f3c2b9a6d5e4f3a2b1"
	shaBaseTree   = "044b28c11d42ac5f2be6151bfdb013f46694c297"
	shaParentTree = "2ecf75eabe776947a73f03bf5fa7cc3574f6b69b"
	shaNewTree    = "5d890c4e1b2a3f4e5d6c7b8a9f0e1d2c3b4a5f6e"
	shaNewCommit  = "423bd6305a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d"
)

// mainSHA, mainTree and rebuiltTree are the commit main points at, its tree, and the tree rebuilt over it, at generation gen.
func mainSHA(gen int) string     { return fmt.Sprintf("a%039d", gen) }
func mainTree(gen int) string    { return fmt.Sprintf("b%039d", gen) }
func rebuiltTree(gen int) string { return fmt.Sprintf("c%039d", gen) }

// reply is one scripted answer: status 0 means 200, and {auth} in body echoes the request's Authorization header, as a proxy or a misconfigured host might.
type reply struct {
	status int
	body   string
}

var notFound = reply{http.StatusNotFound, `{"message":"Not Found"}`}

type call struct {
	key    string
	body   map[string]any
	auth   string
	accept string
	at     time.Time
}

// fakeGitHub answers each "METHOD request-URI" from its routes, consuming replies in order with the last one repeating, answers an unscripted create-blob request with its content's Git blob SHA as GitHub does, and records every request, stamped by now when set.
type fakeGitHub struct {
	mu       sync.Mutex
	routes   map[string][]reply
	headers  map[string]http.Header
	fallback *reply
	calls    []call
	now      func() time.Time
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.RequestURI()
	var body map[string]any
	decodeErr := json.NewDecoder(r.Body).Decode(&body)
	var at time.Time
	if f.now != nil {
		at = f.now()
	}
	f.calls = append(f.calls, call{key: key, body: body, auth: r.Header.Get("Authorization"), accept: r.Header.Get("Accept"), at: at})
	if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		http.Error(w, "the fake GitHub could not decode the request body: "+decodeErr.Error(), http.StatusBadRequest)
		return
	}
	if _, scripted := f.routes[key]; !scripted && isBlobPost(r) {
		answerBlob(w, body)
		return
	}
	if isEmptyTreePost(r, body) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(invalidTreeInfo))
		return
	}
	rep := notFound
	if replies, ok := f.routes[key]; ok {
		rep = replies[0]
		if len(replies) > 1 {
			f.routes[key] = replies[1:]
		}
	} else if f.fallback != nil {
		rep = *f.fallback
	}
	for k, vs := range f.headers[key] {
		w.Header()[k] = vs
	}
	if rep.status != 0 {
		w.WriteHeader(rep.status)
	}
	_, _ = w.Write([]byte(strings.ReplaceAll(rep.body, "{auth}", r.Header.Get("Authorization"))))
}

// invalidTreeInfo is GitHub's answer to a create-tree request whose tree array is empty.
const invalidTreeInfo = `{"message":"Invalid tree info","documentation_url":"https://docs.github.com/rest/git/trees#create-a-tree","status":"422"}`

// isEmptyTreePost marks the create-tree request GitHub refuses with 422 Invalid tree info.
func isEmptyTreePost(r *http.Request, body map[string]any) bool {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/git/trees") {
		return false
	}
	entries, ok := body["tree"].([]any)
	return ok && len(entries) == 0
}

func isBlobPost(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git/blobs")
}

// answerBlob answers a create-blob request with the SHA of its base64 content, and refuses any other encoding, which the kit never sends.
func answerBlob(w http.ResponseWriter, body map[string]any) {
	content, err := base64.StdEncoding.DecodeString(fmt.Sprint(body["content"]))
	if body["encoding"] != "base64" || err != nil {
		http.Error(w, `{"message":"the fake GitHub takes only base64 blobs"}`, http.StatusUnprocessableEntity)
		return
	}
	sha := blobSHA(string(content))
	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprintf(w, `{"sha":%q,"url":"https://api.github.com/repos/acme/gitops/git/blobs/%s"}`, sha, sha)
}

// blobSHA is the Git blob SHA of content, the name GitHub gives a blob.
func blobSHA(content string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content)))
	return hex.EncodeToString(sum[:])
}

func (f *fakeGitHub) callsTo(key string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.key == key {
			out = append(out, c)
		}
	}
	return out
}

// fakeClock is a clock whose Sleep moves it forward at once, so a paced test waits on no wall time.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return nil
}

// pacedOn gives c a content pace of its own on clock, so its waits move clock forward and share no other test's window.
func pacedOn(c *ghapi.Client, clock *fakeClock) *ghapi.Client {
	c.Pace = ghapi.NewContentPace(clock.Now, clock.Sleep)
	return c
}

func (f *fakeGitHub) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.key)
	}
	return out
}

// accepts returns the Accept header of the first request to key.
func (f *fakeGitHub) accepts(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.key == key {
			return c.accept
		}
	}
	return ""
}

// bodies returns the decoded bodies of every request to key, in order.
func (f *fakeGitHub) bodies(key string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, c := range f.calls {
		if c.key == key {
			out = append(out, c.body)
		}
	}
	return out
}

func serve(t *testing.T, f *fakeGitHub) *ghapi.Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return ghapi.NewClient(srv.URL, token, srv.Client())
}

func get(path string) string   { return "GET " + path }
func post(path string) string  { return "POST " + path }
func patch(path string) string { return "PATCH " + path }
func put(path string) string   { return "PUT " + path }
func del(path string) string   { return "DELETE " + path }

func strp(s string) *string { return &s }

// jsonBody decodes a literal JSON body the way the fake decodes a request's.
func jsonBody(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return m
}

// errAny stands for any error at all where a row asserts no particular one.
var errAny = errors.New("any error")

// apiCase drives one Client call against scripted routes and pins its result, its error and every request it made, in order.
type apiCase struct {
	name    string
	routes  map[string][]reply
	headers map[string]http.Header
	call    func(c *ghapi.Client) (any, error)
	want    any
	err     error
	notErr  error
	errHas  string
	// refused wants a refusal of ghapi.ClassGitHubRefused, and retryable wants an error that is no refusal.
	refused, retryable bool
	requests           []string
	check              func(t *testing.T, f *fakeGitHub)
}

func runAPICases(t *testing.T, cases []apiCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeGitHub{routes: tc.routes, headers: tc.headers}
			c := serve(t, f)

			got, err := tc.call(c)

			switch {
			case tc.err == nil && err != nil:
				t.Fatalf("error = %v, want none", err)
			case tc.err != nil && err == nil:
				t.Fatalf("got %#v and no error, want %v", got, tc.err)
			case tc.err != nil && tc.err != errAny && !errors.Is(err, tc.err):
				t.Errorf("error = %v, want it to wrap %v", err, tc.err)
			case tc.notErr != nil && errors.Is(err, tc.notErr):
				t.Errorf("error = %v, want it not to wrap %v", err, tc.notErr)
			}
			if err != nil && (strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), tc.errHas)) {
				t.Errorf("error = %q, want it to say %q and never carry the token", err, tc.errHas)
			}
			var refusal *handler.Refused
			switch isRefusal := errors.As(err, &refusal); {
			case tc.refused && (!isRefusal || refusal.Class != ghapi.ClassGitHubRefused):
				t.Errorf("error = %v, want a refusal of class %q", err, ghapi.ClassGitHubRefused)
			case tc.retryable && isRefusal:
				t.Errorf("error = %v, want a retryable error rather than a refusal", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
			if keys := f.keys(); !slices.Equal(keys, tc.requests) {
				t.Errorf("requests = %q\nwant       %q", keys, tc.requests)
			}
			for _, c := range f.calls {
				if c.auth != "Bearer "+token {
					t.Errorf("%s carried Authorization %q, want the client's bearer token", c.key, c.auth)
				}
			}
			if tc.check != nil {
				tc.check(t, f)
			}
		})
	}
}

// wrappedBase64 encodes content the way the contents API does, in 60-character lines.
func wrappedBase64(content string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(content))
	var b strings.Builder
	for len(enc) > 60 {
		b.WriteString(enc[:60] + "\n")
		enc = enc[60:]
	}
	b.WriteString(enc + "\n")
	return b.String()
}

// huge is valid JSON past any sane single-object bound, which an unbounded decoder reads fine.
func huge(fields string) string {
	return `{` + fields + `,"padding":"` + strings.Repeat("a", 2<<20) + `"}`
}

// paddedTo is a JSON object holding fields, padded to exactly n bytes.
func paddedTo(fields string, n int) string {
	head := `{` + fields + `,"padding":"`
	return head + strings.Repeat("a", n-len(head)-2) + `"}`
}

// longCommit is GitHub's answer for commit sha on tree with a 9,500-byte message after the tree, as GitHub orders the fields.
func longCommit(sha, tree string) string {
	return `{"sha":"` + sha + `","tree":{"sha":"` + tree + `"},"message":"` + strings.Repeat("Merge the release notes. ", 380) + `","parents":[]}`
}

// treeAnswer is GitHub's create-tree answer for a root of n files, led by the tree's SHA as GitHub sends it, at about 231 bytes an entry.
func treeAnswer(sha string, n int) string {
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"path":"process-%02d-deployment.json","mode":"100644","type":"blob","sha":"%040d","size":1024,`+
			`"url":"https://api.github.com/repos/acme/gitops/git/blobs/%040d"}`, i, i, i)
	}
	return `{"sha":"` + sha + `","url":"https://api.github.com/repos/acme/gitops/git/trees/` + sha + `","tree":[` + strings.Join(entries, ",") + `],"truncated":false}`
}
