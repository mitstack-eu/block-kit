package mailbox_test

// An operator opens, takes and closes its subscription's one-time mailboxes, and a helper deposits into one once.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/mailbox"
	"github.com/mitstack-eu/block-kit/helpers/mailbox/mailboxtest"
)

const (
	subscription = "sub_0123456789"
	namedHost    = "api.example.test"
)

func newPlatform(t *testing.T) (*mailboxtest.Fake, mailbox.Platform) {
	t.Helper()
	f := mailboxtest.New(t, subscription)
	return f, mailbox.Platform{BaseURL: f.URL, Subscription: subscription, Token: f.Token}
}

// byName names the fake's platform by namedHost, with every request still reaching the fake's own listener.
func byName(t *testing.T, p mailbox.Platform, addrs ...netip.Addr) mailbox.Platform {
	t.Helper()
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		t.Fatal(err)
	}
	listener := u.Host
	u.Host = namedHost + ":" + u.Port()
	p.BaseURL = u.String()
	p.HTTPClient = &http.Client{Transport: toListener{listener}}
	p.Resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != namedHost {
			t.Errorf("resolved %q, want the platform's host %s", host, namedHost)
		}
		return addrs, nil
	}
	return p
}

type toListener struct{ host string }

func (l toListener) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = l.host
	return http.DefaultTransport.RoundTrip(req)
}

func deposit(t *testing.T, box mailbox.Box, token string, body []byte) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, box.UploadURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestMailbox_AHelperDepositsOnceAndTheOperatorTakesItOnce(t *testing.T) {
	_, p := newPlatform(t)
	ctx := context.Background()

	box, err := p.Open(ctx)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !strings.HasPrefix(box.ID, "mbx_") || box.UploadToken == "" || !box.ExpiresAt.After(time.Now()) {
		t.Fatalf("Open answered %+v, want an mbx_ id, an upload token and an expiry ahead", box)
	}
	if _, filled, err := p.Take(ctx, box.ID); err != nil || filled {
		t.Fatalf("a take before the deposit answered filled=%v, %v, want it waiting", filled, err)
	}
	if code := deposit(t, box, box.UploadToken, []byte("exit 0\nefi yes\n")); code != http.StatusNoContent {
		t.Fatalf("the deposit answered %d, want 204", code)
	}
	if code := deposit(t, box, box.UploadToken, []byte("forged")); code != http.StatusUnauthorized {
		t.Errorf("a second deposit answered %d, want 401", code)
	}

	content, filled, err := p.Take(ctx, box.ID)
	if err != nil || !filled || string(content) != "exit 0\nefi yes\n" {
		t.Fatalf("the take answered %q filled=%v, %v, want the first deposit", content, filled, err)
	}
	if _, _, err := p.Take(ctx, box.ID); !errors.Is(err, mailbox.ErrMissing) {
		t.Errorf("a second take answered %v, want ErrMissing, since the take deletes the mailbox", err)
	}
}

func TestMailbox_OpenNamesTheUploadHostsOwnAddressForAnAddressedPlatform(t *testing.T) {
	_, p := newPlatform(t)

	box, err := p.Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if want := netip.MustParseAddr("127.0.0.1"); len(box.Addresses) != 1 || box.Addresses[0] != want {
		t.Errorf("the box names the addresses %v, want only %v, the upload host's own", box.Addresses, want)
	}
}

func TestMailbox_OpenResolvesANamedPlatformToItsIPv4AddressesAlone(t *testing.T) {
	_, p := newPlatform(t)
	p = byName(t, p, netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10"), netip.MustParseAddr("192.0.2.11"))

	box, err := p.Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	want := []netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")}
	if len(box.Addresses) != 2 || box.Addresses[0] != want[0] || box.Addresses[1] != want[1] {
		t.Errorf("the box names the addresses %v, want the IPv4 ones %v", box.Addresses, want)
	}
	if !strings.HasPrefix(box.UploadURL, "http://"+namedHost+":") {
		t.Errorf("the upload URL is %q, want it on the platform's host name, so its certificate matches", box.UploadURL)
	}
}

func TestMailbox_OpenRefusesAPlatformWithNoIPv4AddressAndClosesTheMailbox(t *testing.T) {
	f, p := newPlatform(t)
	p = byName(t, p, netip.MustParseAddr("2001:db8::10"))

	if _, err := p.Open(context.Background()); err == nil {
		t.Fatal("Open answered a box for a host with no IPv4 address, which the helper's firewall could never admit")
	}
	if open := f.Open(); open != 0 {
		t.Errorf("the platform holds %d open mailboxes after the refused open, want 0", open)
	}
}

func TestMailbox_ATakeAfterTheExpiryAnswersMissing(t *testing.T) {
	f, p := newPlatform(t)
	ctx := context.Background()
	box, err := p.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}

	f.Advance(15*time.Minute + time.Second)

	if _, _, err := p.Take(ctx, box.ID); !errors.Is(err, mailbox.ErrMissing) {
		t.Errorf("a take after the expiry answered %v, want ErrMissing", err)
	}
	if code := deposit(t, box, box.UploadToken, []byte("late")); code != http.StatusUnauthorized {
		t.Errorf("a deposit after the expiry answered %d, want 401", code)
	}
}

func TestMailbox_CloseKillsTheTokenAndAMissingMailboxClosesQuietly(t *testing.T) {
	f, p := newPlatform(t)
	ctx := context.Background()
	box, err := p.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Close(ctx, box.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if code := deposit(t, box, box.UploadToken, []byte("after close")); code != http.StatusUnauthorized {
		t.Errorf("a deposit after the close answered %d, want 401", code)
	}
	if err := p.Close(ctx, box.ID); err != nil {
		t.Errorf("closing a mailbox already gone answered %v, want nil, so a clean-up can run twice", err)
	}
	if open := f.Open(); open != 0 {
		t.Errorf("the platform holds %d open mailboxes, want 0", open)
	}
}

func TestMailbox_APassForAnotherSubscriptionIsRefused(t *testing.T) {
	_, p := newPlatform(t)
	ctx := context.Background()
	box, err := p.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := p
	other.Subscription = "sub_another"

	_, _, err = other.Take(ctx, box.ID)

	var refusal *mailbox.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden {
		t.Errorf("a take under another subscription's path answered %v, want a *Refusal with status 403", err)
	}
}

func TestMailbox_ARefusedOpenNamesItsStatusAndNeverTheToken(t *testing.T) {
	_, p := newPlatform(t)
	ctx := context.Background()
	for range 4 {
		if _, err := p.Open(ctx); err != nil {
			t.Fatal(err)
		}
	}

	_, err := p.Open(ctx)

	var refusal *mailbox.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusConflict {
		t.Fatalf("a fifth open answered %v, want a *Refusal with status 409", err)
	}
	if strings.Contains(err.Error(), p.Token) {
		t.Errorf("the refusal %q carries the operator's token", err)
	}
}

func TestMailbox_AnUnknownTakeStateIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"sealed"}`))
	}))
	t.Cleanup(srv.Close)
	p := mailbox.Platform{BaseURL: srv.URL, Subscription: subscription, Token: "token"}

	if _, filled, err := p.Take(context.Background(), "mbx_"+strings.Repeat("0", 40)); err == nil || filled {
		t.Errorf("a take answering the state sealed gave filled=%v, %v, want an error", filled, err)
	}
}

func TestMailbox_TheClientFollowsNoRedirect(t *testing.T) {
	var followed bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	t.Cleanup(target.Close)
	srv := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	t.Cleanup(srv.Close)
	p := mailbox.Platform{BaseURL: srv.URL, Subscription: subscription, Token: "token"}

	if _, err := p.Open(context.Background()); err == nil || followed {
		t.Errorf("an open answered by a redirect gave %v and followed=%v, want an error and no request to the redirect's host", err, followed)
	}
}

func TestMailbox_AnOpenWhoseAnswerCannotBeUsedClosesTheMailboxItNamed(t *testing.T) {
	id := "mbx_" + strings.Repeat("a", 40)
	var closed string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			closed = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + id + `","uploadUrl":"https://api.example.test/v1/mailboxes/` + id + `"}`))
	}))
	t.Cleanup(srv.Close)
	p := mailbox.Platform{BaseURL: srv.URL, Subscription: subscription, Token: "token"}

	_, err := p.Open(context.Background())

	if err == nil {
		t.Fatal("an open answering no upload token succeeded, want an error")
	}
	if want := "/v1/subscriptions/" + subscription + "/mailboxes/" + id; closed != want {
		t.Errorf("the client closed %q, want %s, so the mailbox it cannot use holds no open slot", closed, want)
	}
}
