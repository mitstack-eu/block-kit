// Package mailboxtest fakes the platform's four mailbox routes for one subscription, as ADR 0159 sets them.
package mailboxtest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/mailbox"
)

const (
	life     = 15 * time.Minute
	maxBytes = 4096
	maxOpen  = 4
)

type box struct {
	mailbox.Box
	filled  bool
	content []byte
}

// Fake answers the mailbox routes of Subscription under the pass Token, and serves as an http.Handler.
type Fake struct {
	*httptest.Server
	Subscription string
	Token        string

	mu     sync.Mutex
	boxes  map[string]*box
	opened []mailbox.Box
	offset time.Duration
}

// New serves a fake for subscription on a test server that closes with t.
func New(t testing.TB, subscription string) *Fake {
	f := NewHandler(subscription, randomHex(16))
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

// NewHandler is a fake for subscription under token, for a caller that serves it itself.
func NewHandler(subscription, token string) *Fake {
	return &Fake{Subscription: subscription, Token: token, boxes: map[string]*box{}}
}

// Advance moves the fake's clock, so a test can pass a mailbox's expiry.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offset += d
}

// Open is how many mailboxes stand open and unexpired.
func (f *Fake) Open() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, b := range f.boxes {
		if f.now().Before(b.ExpiresAt) {
			n++
		}
	}
	return n
}

// Boxes are the mailboxes every open answered, in order, with their upload tokens.
func (f *Fake) Boxes() []mailbox.Box {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mailbox.Box(nil), f.opened...)
}

// Deposit fills mailbox id as its helper would, failing for a mailbox that is missing, expired or filled.
func (f *Fake) Deposit(id string, content []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.live(id)
	if b == nil || b.filled {
		return errors.New("mailboxtest: no open, empty mailbox " + id)
	}
	b.filled, b.content = true, append([]byte{}, content...)
	return nil
}

func (f *Fake) now() time.Time { return time.Now().Add(f.offset) }

func (f *Fake) live(id string) *box {
	b := f.boxes[id]
	if b == nil || !f.now().Before(b.ExpiresAt) {
		return nil
	}
	return b
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPut && len(parts) == 3 && parts[0] == "v1" && parts[1] == "mailboxes":
		f.deposit(w, r, parts[2])
	case len(parts) >= 4 && parts[0] == "v1" && parts[1] == "subscriptions" && parts[3] == "mailboxes":
		if r.Header.Get("Authorization") != "Bearer "+f.Token {
			fail(w, http.StatusUnauthorized, "mailbox request refused")
			return
		}
		if parts[2] != f.Subscription {
			fail(w, http.StatusForbidden, "the token's subscription is not the one named")
			return
		}
		f.operator(w, r, parts[4:])
	default:
		fail(w, http.StatusNotFound, "no such route")
	}
}

func (f *Fake) operator(w http.ResponseWriter, r *http.Request, rest []string) {
	switch {
	case r.Method == http.MethodPost && len(rest) == 0:
		f.open(w, r)
	case r.Method == http.MethodPost && len(rest) == 2 && rest[1] == "take":
		f.take(w, rest[0])
	case r.Method == http.MethodDelete && len(rest) == 1:
		if f.live(rest[0]) == nil {
			fail(w, http.StatusNotFound, "no such mailbox")
			return
		}
		delete(f.boxes, rest[0])
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusMethodNotAllowed, "no such route")
	}
}

func (f *Fake) open(w http.ResponseWriter, r *http.Request) {
	for id, b := range f.boxes {
		if !f.now().Before(b.ExpiresAt) {
			delete(f.boxes, id)
		}
	}
	if len(f.boxes) >= maxOpen {
		fail(w, http.StatusConflict, "the subscription holds its limit of open mailboxes")
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	id := "mbx_" + randomHex(20)
	b := &box{Box: mailbox.Box{ID: id, UploadURL: scheme + "://" + r.Host + "/v1/mailboxes/" + id, UploadToken: randomHex(32), ExpiresAt: f.now().Add(life)}}
	f.boxes[id] = b
	f.opened = append(f.opened, b.Box)
	w.Header().Set("Cache-Control", "no-store")
	answer(w, http.StatusCreated, map[string]any{"id": id, "uploadUrl": b.UploadURL, "uploadToken": b.UploadToken, "expiresAt": b.ExpiresAt})
}

func (f *Fake) take(w http.ResponseWriter, id string) {
	b := f.live(id)
	if b == nil {
		fail(w, http.StatusNotFound, "no such mailbox")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !b.filled {
		answer(w, http.StatusOK, map[string]any{"state": "waiting", "expiresAt": b.ExpiresAt})
		return
	}
	delete(f.boxes, id)
	answer(w, http.StatusOK, map[string]any{"state": "filled", "content": b.content})
}

func (f *Fake) deposit(w http.ResponseWriter, r *http.Request, id string) {
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		fail(w, http.StatusRequestEntityTooLarge, "a deposit holds at most 4096 bytes")
		return
	case err != nil:
		fail(w, http.StatusBadRequest, "could not read the deposit")
		return
	}
	b := f.live(id)
	if b == nil || b.filled || r.Header.Get("Authorization") != "Bearer "+b.UploadToken {
		fail(w, http.StatusUnauthorized, "deposit refused")
		return
	}
	b.filled, b.content = true, content
	w.WriteHeader(http.StatusNoContent)
}

func fail(w http.ResponseWriter, status int, message string) {
	answer(w, status, map[string]string{"error": message})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
