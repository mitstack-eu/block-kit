package sender_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/sender"
)

// fakeJob is one job as the platform's fetch hands it out.
type fakeJob struct {
	Job            string `json:"job"`
	Claim          int    `json:"claim"`
	Operation      string `json:"operation"`
	Body           []byte `json:"body"`
	KeyID          string `json:"keyId"`
	Signature      string `json:"signature"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// taken is one request the fake platform took, its body decoded as a JSON object when it is one.
type taken struct {
	path, query string
	raw         []byte
	body        map[string]any
	enrolment   string
}

// fakePlatform stands in for the platform's agent routes, which no kit fake models yet: it enrols with the codes it holds, verifies each copy token, hands out the jobs a test places and records every message.
type fakePlatform struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	codes     map[string]bool
	keys      map[string]ed25519.PublicKey
	taken     []taken
	handedOut int
	answered  int
	// fetchedWhileFull is set when a fetch arrives while its copy holds sender.MaxJobs unanswered jobs.
	fetchedWhileFull bool
	// failFetches answers that many fetches 503 before handing out any job.
	failFetches int

	jobs     chan fakeJob
	fetches  chan struct{}
	messages chan map[string]any
}

func newFakePlatform(t *testing.T, validCodes ...string) *fakePlatform {
	t.Helper()
	p := &fakePlatform{t: t, codes: map[string]bool{}, keys: map[string]ed25519.PublicKey{},
		jobs: make(chan fakeJob, 64), fetches: make(chan struct{}, 64), messages: make(chan map[string]any, 64)}
	for _, c := range validCodes {
		p.codes[c] = true
	}
	p.srv = httptest.NewTLSServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

// config is a sender config pointed at the fake, trusting its certificate.
func (p *fakePlatform) config(code, keyFile string) sender.Config {
	return sender.Config{Origin: p.srv.URL, EnrolmentCode: code, KeyFile: keyFile, Client: p.srv.Client()}
}

func (p *fakePlatform) place(j fakeJob) { p.jobs <- j }

func (p *fakePlatform) expireCode(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes[code] = false
}

func (p *fakePlatform) failNextFetches(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failFetches = n
}

func (p *fakePlatform) requests(path string) []taken {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []taken
	for _, r := range p.taken {
		if path == "" || r.path == path {
			out = append(out, r)
		}
	}
	return out
}

func (p *fakePlatform) agentRequests() int {
	var n int
	for _, r := range p.requests("") {
		if strings.HasPrefix(r.path, "/v1/agent/") {
			n++
		}
	}
	return n
}

// nextMessage waits for the next message of kind, failing the test when none arrives in five seconds.
func (p *fakePlatform) nextMessage(kind string) map[string]any {
	p.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-p.messages:
			if m["kind"] == kind {
				return m
			}
		case <-deadline:
			p.t.Fatalf("no %s message reached the platform within five seconds", kind)
		}
	}
}

func (p *fakePlatform) awaitFetches(n int) {
	p.t.Helper()
	deadline := time.After(5 * time.Second)
	for range n {
		select {
		case <-p.fetches:
		case <-deadline:
			p.t.Fatalf("fewer than %d fetches reached the platform within five seconds", n)
		}
	}
}

func (p *fakePlatform) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	rec := taken{path: r.URL.Path, query: r.URL.RawQuery, raw: raw}
	_ = json.Unmarshal(raw, &rec.body)
	if r.URL.Path != "/v1/agent/enrol" {
		rec.enrolment = p.copyOf(r.Header.Get("Authorization"))
	}
	p.mu.Lock()
	p.taken = append(p.taken, rec)
	p.mu.Unlock()

	switch {
	case r.URL.Path == "/v1/agent/enrol":
		p.enrol(w, rec.body)
	case rec.enrolment == "":
		http.Error(w, `{"error":"a valid copy token is required"}`, http.StatusUnauthorized)
	case r.URL.Path == "/v1/agent/fetch":
		p.fetch(w, r)
	case r.URL.Path == "/v1/agent/send":
		p.send(w, rec.body)
	default:
		http.NotFound(w, r)
	}
}

func (p *fakePlatform) enrol(w http.ResponseWriter, body map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	code, _ := body["code"].(string)
	pubText, _ := body["publicKey"].(string)
	pub, err := base64.RawURLEncoding.DecodeString(pubText)
	if !p.codes[code] || err != nil || len(pub) != ed25519.PublicKeySize {
		http.Error(w, `{"error":"enrolment refused"}`, http.StatusUnauthorized)
		return
	}
	id := fmt.Sprintf("enr_%d", len(p.keys)+1)
	p.keys[id] = ed25519.PublicKey(pub)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"enrolmentId": id, "blockId": "test-block", "version": "1.0.0"})
}

func (p *fakePlatform) fetch(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	if p.handedOut-p.answered >= sender.MaxJobs {
		p.fetchedWhileFull = true
	}
	failing := p.failFetches > 0
	if failing {
		p.failFetches--
	}
	p.mu.Unlock()
	p.fetches <- struct{}{}
	if failing {
		http.Error(w, `{"error":"unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	select {
	case j := <-p.jobs:
		p.mu.Lock()
		p.handedOut++
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(j)
	case <-r.Context().Done():
	}
}

func (p *fakePlatform) send(w http.ResponseWriter, body map[string]any) {
	if body["kind"] == "result" {
		p.mu.Lock()
		p.answered++
		p.mu.Unlock()
	}
	p.messages <- body
	w.WriteHeader(http.StatusNoContent)
}

// copyOf answers the enrolment a bearer token proves under the platform's rules, or empty when it proves none.
func (p *fakePlatform) copyOf(header string) string {
	token, ok := strings.CutPrefix(header, "Bearer ")
	parts := strings.Split(token, ".")
	if !ok || len(parts) != 3 {
		return ""
	}
	var hdr struct{ Alg, Kid string }
	var claims struct {
		Sub, Aud string
		Iat, Exp int64
	}
	if decodeSegment(parts[0], &hdr) != nil || decodeSegment(parts[1], &claims) != nil || hdr.Alg != "EdDSA" {
		return ""
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	p.mu.Lock()
	pub := p.keys[hdr.Kid]
	p.mu.Unlock()
	lifetime := time.Unix(claims.Exp, 0).Sub(time.Unix(claims.Iat, 0))
	switch {
	case err != nil || pub == nil || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig):
		return ""
	case claims.Sub != hdr.Kid || claims.Aud != p.srv.URL+"/v1/agent" || lifetime <= 0 || lifetime > sender.TokenLifetime:
		return ""
	}
	return hdr.Kid
}

func decodeSegment(segment string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// fakeClock fires each After once a test advances past it, so a renewal or a back-off runs without waiting.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
	added  chan time.Duration
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Now(), added: make(chan time.Duration, 256)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, fakeTimer{at: c.now.Add(d), ch: ch})
	c.mu.Unlock()
	c.added <- d
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	kept := c.timers[:0]
	for _, tm := range c.timers {
		if tm.at.After(c.now) {
			kept = append(kept, tm)
			continue
		}
		tm.ch <- c.now
	}
	c.timers = kept
}

// awaitTimer waits until the code under test asks for a timer of d, failing the test after five seconds.
func (c *fakeClock) awaitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-c.added:
			if got == d {
				return
			}
		case <-deadline:
			t.Fatalf("no timer of %v was asked for within five seconds", d)
		}
	}
}
