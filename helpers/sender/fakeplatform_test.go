package sender_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	path, query, auth string
	header            http.Header
	raw               []byte
	body              map[string]any
	enrolment         string
}

// fakePlatform stands in for the platform's agent routes: it enrols with the codes and cluster tokens it holds, verifies each copy token, hands out the jobs a test places and records every message.
type fakePlatform struct {
	t   *testing.T
	srv *httptest.Server

	mu               sync.Mutex
	codes            map[string]bool
	keys             map[string]ed25519.PublicKey
	taken            []taken
	fetchedWhileFull bool
	// fetchAnswers and enrolAnswers answer the first fetches or enrolments with these statuses, at once, a 429 naming retryAfter.
	fetchAnswers, enrolAnswers []int
	retryAfter                 string
	// answeringAtOnce, when set, runs as a fetch or an enrolment is answered one of those statuses, before the copy reads the answer.
	answeringAtOnce func()
	refuse          map[string][]int
	// renewHold, when set, holds each renewal until the test sends on it or closes it, telling renewsHeld as one arrives.
	renewHold, renewsHeld chan struct{}
	moved                 string
	closed                *sync.Cond
	// connections counts each one until its last handler has returned, which is when the server calls it closed.
	connections, handedOut, answered int

	jobs     chan fakeJob
	fetches  chan struct{}
	messages chan map[string]any
}

// newFakePlatform enrols a copy sending one of valid as its code or as its cluster token.
func newFakePlatform(t *testing.T, valid ...string) *fakePlatform {
	t.Helper()
	p := &fakePlatform{t: t, codes: map[string]bool{}, keys: map[string]ed25519.PublicKey{},
		jobs: make(chan fakeJob, 64), fetches: make(chan struct{}, 64), messages: make(chan map[string]any, 64)}
	for _, c := range valid {
		p.codes[c] = true
	}
	p.closed = sync.NewCond(&p.mu)
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(p.serve))
	p.srv.Config.ConnState = p.countConnection
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	return p
}

// config is a sender config pointed at the fake, trusting its certificate.
func (p *fakePlatform) config(code, keyFile string) sender.Config {
	return sender.Config{Origin: p.srv.URL, EnrolmentCode: code, KeyFile: keyFile, Client: p.srv.Client()}
}

// tokenConfig is a sender config pointed at the fake that proves the copy by the cluster token in tokenFile.
func (p *fakePlatform) tokenConfig(tokenFile, keyFile string) sender.Config {
	return sender.Config{Origin: p.srv.URL, TokenFile: tokenFile, KeyFile: keyFile, Client: p.srv.Client()}
}

func (p *fakePlatform) clockedConfig(t *testing.T, code string) (sender.Config, *fakeClock) {
	cfg, clock := p.config(code, keyFile(t)), newFakeClock()
	cfg.Clock = clock
	return cfg, clock
}

func (p *fakePlatform) place(j fakeJob) { p.jobs <- j }

func (p *fakePlatform) countConnection(_ net.Conn, state http.ConnState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connections += map[http.ConnState]int{http.StateNew: 1, http.StateClosed: -1}[state]
	p.closed.Broadcast()
}

// placeAfterStop waits until every connection of a stopped copy has closed, since a fetch still on its way there would take j and lose it.
func (p *fakePlatform) placeAfterStop(j fakeJob) {
	p.srv.Client().CloseIdleConnections()
	p.mu.Lock()
	for p.connections > 0 {
		p.closed.Wait()
	}
	p.mu.Unlock()
	p.place(j)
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

func (p *fakePlatform) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	rec := taken{path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"), header: r.Header.Clone(), raw: raw}
	_ = json.Unmarshal(raw, &rec.body)
	if r.URL.Path != "/v1/agent/enrol" {
		rec.enrolment = p.copyOf(r.Header.Get("Authorization"))
	}
	p.mu.Lock()
	p.taken = append(p.taken, rec)
	p.mu.Unlock()

	switch {
	case r.URL.Path == p.moved:
		http.Redirect(w, r, "/moved", http.StatusTemporaryRedirect)
	case r.URL.Path == "/v1/agent/enrol" && p.answeredAtOnce(w, &p.enrolAnswers):
	case r.URL.Path == "/v1/agent/enrol":
		p.enrol(w, rec.body)
	case rec.enrolment == "":
		http.Error(w, `{"error":"a valid copy token is required"}`, http.StatusUnauthorized)
	case r.URL.Path == "/v1/agent/fetch":
		p.fetch(w, r)
	case r.URL.Path == "/v1/agent/send":
		p.send(w, r, rec.body)
	default:
		http.NotFound(w, r)
	}
}

// answeredAtOnce answers the next queued status, a refusal with an error body naming it.
func (p *fakePlatform) answeredAtOnce(w http.ResponseWriter, answers *[]int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(*answers) == 0 {
		return false
	}
	status := (*answers)[0]
	*answers = (*answers)[1:]
	if p.answeringAtOnce != nil {
		p.answeringAtOnce()
	}
	if status == http.StatusTooManyRequests && p.retryAfter != "" {
		w.Header().Set("Retry-After", p.retryAfter)
	}
	http.Error(w, fmt.Sprintf(`{"error":"the platform's queued answer %d"}`, status), status)
	return true
}

func (p *fakePlatform) enrol(w http.ResponseWriter, body map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	code, _ := body["code"].(string)
	token, _ := body["serviceAccountToken"].(string)
	pubText, _ := body["publicKey"].(string)
	pub, err := base64.RawURLEncoding.DecodeString(pubText)
	if !p.codes[code] && !p.codes[token] || err != nil || len(pub) != ed25519.PublicKeySize {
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
	p.mu.Unlock()
	p.fetches <- struct{}{}
	if p.answeredAtOnce(w, &p.fetchAnswers) {
		return
	}
	select {
	case j := <-p.jobs:
		if r.Context().Err() != nil {
			p.jobs <- j
			return
		}
		p.mu.Lock()
		p.handedOut++
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(j)
	case <-r.Context().Done():
	}
}

func (p *fakePlatform) send(w http.ResponseWriter, r *http.Request, body map[string]any) {
	kind, _ := body["kind"].(string)
	if kind == "renew" && p.renewHold != nil {
		p.renewsHeld <- struct{}{}
		select {
		case <-p.renewHold:
		case <-r.Context().Done():
			return
		}
	}
	p.mu.Lock()
	var answer int
	if q := p.refuse[kind]; len(q) > 0 {
		answer, p.refuse[kind] = q[0], q[1:]
	} else if kind == "result" {
		p.answered++
	}
	p.mu.Unlock()
	if answer != 0 {
		if answer == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", p.retryAfter)
		}
		http.Error(w, `{"error":"refused"}`, answer)
		return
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

// fakeClock fires a timer only when a test fires it, and moves its time on by that timer, so a renewal or a back-off runs without waiting.
type fakeClock struct {
	asked  chan fakeTimer
	offset atomic.Int64
}

type fakeTimer struct {
	d    time.Duration
	fire chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{asked: make(chan fakeTimer, 256)} }

func (c *fakeClock) Now() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	tm := fakeTimer{d: d, fire: make(chan time.Time, 1)}
	c.asked <- tm
	return tm.fire
}

// fire takes a timer within half a second of d, since the time left to a deadline is measured on a clock that runs on.
func (c *fakeClock) fire(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case tm := <-c.asked:
			if (tm.d - d).Abs() < 500*time.Millisecond {
				c.offset.Add(int64(d))
				tm.fire <- c.Now()
				return
			}
		case <-deadline:
			t.Fatalf("no timer of %v was asked for within five seconds", d)
		}
	}
}

// awaitRenewed wakes the copy while the time stands still, until the claim's end it waits for shows that it has read the answer to its last renewal.
func (c *fakeClock) awaitRenewed(t *testing.T) {
	t.Helper()
	const whole = sender.ClaimLifetime - 5*time.Second
	var next fakeTimer
	for deadline := time.After(5 * time.Second); ; {
		select {
		case tm := <-c.asked:
			switch {
			case tm.d == sender.RenewEvery:
				next = tm
			case tm.d < whole-sender.RenewEvery/2:
				tm.fire <- c.Now()
			case next.fire != nil && tm.d <= whole:
				c.asked <- next
				return
			}
		case <-deadline:
			t.Fatalf("the copy waited for no claim's end %v away within five seconds", whole)
		}
	}
}
