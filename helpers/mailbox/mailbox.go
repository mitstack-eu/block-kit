// Package mailbox, an optional helper tied to no provider, opens, takes and closes a subscription's one-time mailboxes
// on the platform, into which a short-lived helper server deposits one result for its operator.
package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
)

const (
	callTimeout = 10 * time.Second
	// maxAnswerBytes is above a filled take's answer, whose deposit is at most 4096 bytes before base64.
	maxAnswerBytes = 16 << 10
)

// ErrMissing is a take of a mailbox that expired, was taken or closed, or never existed.
var ErrMissing = errors.New("the platform holds no such mailbox: it expired, was taken or closed, or never existed")

// Platform is the platform's API and the operator's events-callback pass for one subscription.
type Platform struct {
	BaseURL      string
	Subscription string
	Token        string
	// HTTPClient defaults to one that waits ten seconds at most; no client follows a redirect.
	HTTPClient *http.Client
	// Resolve names a host's addresses and defaults to the system resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Box is an opened mailbox. Addresses are the upload host's IPv4 addresses, the only ones a helper needs to reach.
type Box struct {
	ID          string
	UploadURL   string
	UploadToken string
	ExpiresAt   time.Time
	Addresses   []netip.Addr
}

// Refusal is an answer of the platform that is neither the route's success nor a missing mailbox.
type Refusal struct {
	Status  int
	Call    string
	Message string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("mailbox %s: the platform answered %d: %s", r.Call, r.Status, r.Message)
}

// Open opens a mailbox and names its upload host's IPv4 addresses, closing it again when it cannot name any.
func (p Platform) Open(ctx context.Context) (Box, error) {
	raw, err := p.call(ctx, "open", http.MethodPost, p.path(), http.StatusCreated)
	if err != nil {
		return Box{}, err
	}
	var answer struct {
		ID          string    `json:"id"`
		UploadURL   string    `json:"uploadUrl"`
		UploadToken string    `json:"uploadToken"`
		ExpiresAt   time.Time `json:"expiresAt"`
	}
	jsonErr := json.Unmarshal(raw, &answer)
	if jsonErr != nil || answer.ID == "" || answer.UploadURL == "" || answer.UploadToken == "" {
		err := fmt.Errorf("mailbox open: the platform's answer is not an opened mailbox: %w", cmpErr(jsonErr, "it lacks the id, the upload address or the upload token"))
		return Box{}, errors.Join(err, p.closeUnused(ctx, answer.ID))
	}
	box := Box{ID: answer.ID, UploadURL: answer.UploadURL, UploadToken: answer.UploadToken, ExpiresAt: answer.ExpiresAt}
	if box.Addresses, err = p.addresses(ctx, box.UploadURL); err != nil {
		return Box{}, errors.Join(err, p.closeUnused(ctx, box.ID))
	}
	return box, nil
}

// closeUnused closes a mailbox Open cannot hand back, even once ctx has ended, so it holds none of the subscription's open slots.
func (p Platform) closeUnused(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	return p.Close(context.WithoutCancel(ctx), id)
}

func cmpErr(err error, otherwise string) error {
	if err != nil {
		return err
	}
	return errors.New(otherwise)
}

// Take answers the deposit and true once the mailbox is filled, deleting it, and false while it waits.
func (p Platform) Take(ctx context.Context, id string) ([]byte, bool, error) {
	raw, err := p.call(ctx, "take", http.MethodPost, p.path()+"/"+url.PathEscape(id)+"/take", http.StatusOK)
	if err != nil {
		return nil, false, err
	}
	var answer struct {
		State   string `json:"state"`
		Content []byte `json:"content"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, false, errors.New("mailbox take: the platform's answer is not a mailbox's state")
	}
	switch answer.State {
	case "waiting":
		return nil, false, nil
	case "filled":
		return answer.Content, true, nil
	}
	return nil, false, fmt.Errorf("mailbox take: the platform answered the state %q, which this kit does not know", answer.State)
}

// Close deletes a mailbox, so its upload token dies at once; one already gone closes quietly.
func (p Platform) Close(ctx context.Context, id string) error {
	_, err := p.call(ctx, "close", http.MethodDelete, p.path()+"/"+url.PathEscape(id), http.StatusNoContent)
	if errors.Is(err, ErrMissing) {
		return nil
	}
	return err
}

func (p Platform) path() string {
	return strings.TrimSuffix(p.BaseURL, "/") + "/v1/subscriptions/" + url.PathEscape(p.Subscription) + "/mailboxes"
}

func (p Platform) call(ctx context.Context, call, method, target string, want int) ([]byte, error) {
	if p.BaseURL == "" || p.Subscription == "" || p.Token == "" {
		return nil, fmt.Errorf("mailbox %s: the platform's address, the subscription and the pass are all needed", call)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, fmt.Errorf("mailbox %s: the platform's address is not a URL", call)
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("mailbox %s: %w", call, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := bounded.Read(resp, "mailbox "+call, maxAnswerBytes)
	switch {
	case resp.StatusCode == http.StatusNotFound && call != "open":
		return nil, ErrMissing
	case resp.StatusCode != want:
		return nil, errors.Join(&Refusal{Status: resp.StatusCode, Call: call, Message: message(raw)}, readErr)
	}
	return raw, readErr
}

func (p Platform) client() *http.Client {
	if p.HTTPClient == nil {
		return defaultClient
	}
	c := *calllog.Client(p.HTTPClient)
	c.CheckRedirect = noRedirect
	return &c
}

// noRedirect keeps the pass from following a redirect to a host the caller did not name.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var defaultClient = &http.Client{Timeout: callTimeout, Transport: calllog.Transport(nil), CheckRedirect: noRedirect}

func message(raw []byte) string {
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Error == "" {
		return "the answer is not the route's JSON"
	}
	return body.Error
}

func (p Platform) addresses(ctx context.Context, uploadURL string) ([]netip.Addr, error) {
	u, err := url.Parse(uploadURL)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("mailbox open: the upload address the platform answered is not a URL")
	}
	host := u.Hostname()
	var found []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		found = []netip.Addr{addr}
	} else {
		resolve := p.Resolve
		if resolve == nil {
			resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
			}
		}
		if found, err = resolve(ctx, host); err != nil {
			return nil, fmt.Errorf("mailbox open: resolving the upload host %s: %w", host, err)
		}
	}
	var v4 []netip.Addr
	for _, a := range found {
		if a = a.Unmap(); a.Is4() && !slices.Contains(v4, a) {
			v4 = append(v4, a)
		}
	}
	if len(v4) == 0 {
		return nil, fmt.Errorf("mailbox open: the upload host %s has no IPv4 address a helper's firewall could admit", host)
	}
	return v4, nil
}
