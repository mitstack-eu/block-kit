package platformstandin

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

const (
	// ServingLine is what the stand-in logs once it holds its certificate and serves, which Start waits to read.
	ServingLine = "the platform stand-in serves"
	// StoppedLine opens the line the stand-in logs when it cannot serve.
	StoppedLine = "the platform stand-in stopped"
	// shortLived is Let's Encrypt's profile that issues a certificate for an IP address.
	shortLived = acme.ProfileName("shortlived")
	// certificateStepLimit bounds one call to Let's Encrypt, which answers in seconds, so a stalled order names its step.
	certificateStepLimit = 3 * time.Minute
	tokenFile            = "token"
)

// Serve runs the stand-in under a Let's Encrypt certificate for address, with the token kept in state.
func Serve(ctx context.Context, address netip.Addr, state string, logf func(string, ...any)) error {
	token, err := os.ReadFile(filepath.Join(state, tokenFile))
	if err != nil || len(strings.TrimSpace(string(token))) == 0 {
		return fmt.Errorf("reading the stand-in's token from %s: %w", filepath.Join(state, tokenFile), errors.Join(err, errors.New("it must hold a token")))
	}
	challenges := &sync.Map{}
	challengeServer := &http.Server{Addr: ":80", ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if response, ok := challenges.Load(r.URL.Path); ok {
			_, _ = io.WriteString(w, response.(string))
			return
		}
		http.NotFound(w, r)
	})}
	challengeListener, err := net.Listen("tcp", challengeServer.Addr)
	if err != nil {
		return fmt.Errorf("listening for Let's Encrypt's HTTP challenge: %w", err)
	}
	go func() { logf("the challenge listener stopped: %v", challengeServer.Serve(challengeListener)) }()
	cert, err := orderCertificate(ctx, address, state, challenges, logf)
	if err != nil {
		return fmt.Errorf("the certificate for %s: %w", address, err)
	}
	origin := "https://" + address.String()
	server := &http.Server{
		Addr: ":443", Handler: New(origin, strings.TrimSpace(string(token))), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	logf("%s at %s", ServingLine, origin)
	return server.ServeTLS(listener, "", "")
}

// orderCertificate keeps the certificate it orders and its key in state, readable by root alone.
func orderCertificate(ctx context.Context, address netip.Addr, state string, challenges *sync.Map, logf func(string, ...any)) (tls.Certificate, error) {
	account, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	o := certificateOrder{client: &acme.Client{Key: account, DirectoryURL: acme.LetsEncryptURL}, limit: certificateStepLimit, logf: logf}
	if err := o.step(ctx, "registering the ACME account", func(ctx context.Context) error {
		_, err := o.client.Register(ctx, &acme.Account{}, acme.AcceptTOS)
		return err
	}); err != nil {
		return tls.Certificate{}, err
	}
	var order *acme.Order
	if err := o.step(ctx, "ordering a certificate for "+address.String(), func(ctx context.Context) (err error) {
		order, err = o.client.AuthorizeOrder(ctx, acme.IPIDs(address.String()), acme.WithOrderIssuanceProfile(shortLived))
		return err
	}); err != nil {
		return tls.Certificate{}, err
	}
	for _, url := range order.AuthzURLs {
		if err := o.answerChallenge(ctx, url, challenges); err != nil {
			return tls.Certificate{}, err
		}
	}
	if err := o.step(ctx, "waiting for the order to be ready", func(ctx context.Context) (err error) {
		order, err = o.client.WaitOrder(ctx, order.URI)
		return err
	}); err != nil {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{IPAddresses: []net.IP{address.AsSlice()}}, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	var chain [][]byte
	if err := o.step(ctx, "finalising the order and fetching the certificate", func(ctx context.Context) (err error) {
		chain, _, err = o.client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
		return err
	}); err != nil {
		return tls.Certificate{}, err
	}
	var certPEM []byte
	for _, der := range chain {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := errors.Join(os.WriteFile(filepath.Join(state, "key.pem"), keyPEM, 0o600), os.WriteFile(filepath.Join(state, "certificate.pem"), certPEM, 0o600)); err != nil {
		return tls.Certificate{}, err
	}
	logf("Let's Encrypt issued a %s certificate for %s", shortLived, address)
	return tls.X509KeyPair(certPEM, keyPEM)
}

// certificateOrder runs each call of one certificate order as a named step under the step limit.
type certificateOrder struct {
	client *acme.Client
	limit  time.Duration
	logf   func(string, ...any)
}

// step logs name before its call, so a stall shows where the order stands, and names it in the error that ends it.
func (o certificateOrder) step(ctx context.Context, name string, call func(context.Context) error) error {
	o.logf("Let's Encrypt: %s", name)
	ctx, cancel := context.WithTimeout(ctx, o.limit)
	defer cancel()
	err := call(ctx)
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		// The library retries a rate-limited call until the limit and then returns Let's Encrypt's last answer.
		return fmt.Errorf("the order stopped at %q after %s: %w", name, o.limit, err)
	}
	return fmt.Errorf("the order stopped at %q: %w", name, err)
}

func (o certificateOrder) answerChallenge(ctx context.Context, url string, challenges *sync.Map) error {
	var authz *acme.Authorization
	if err := o.step(ctx, "reading the authorisation", func(ctx context.Context) (err error) {
		authz, err = o.client.GetAuthorization(ctx, url)
		return err
	}); err != nil || authz.Status == acme.StatusValid {
		return err
	}
	for _, challenge := range authz.Challenges {
		if challenge.Type != "http-01" {
			continue
		}
		response, err := o.client.HTTP01ChallengeResponse(challenge.Token)
		if err != nil {
			return err
		}
		path := o.client.HTTP01ChallengePath(challenge.Token)
		challenges.Store(path, response)
		if err := o.step(ctx, "serving the HTTP challenge at "+path, func(ctx context.Context) error {
			_, err := o.client.Accept(ctx, challenge)
			return err
		}); err != nil {
			return err
		}
		return o.step(ctx, "waiting for Let's Encrypt to validate the address", func(ctx context.Context) error {
			_, err := o.client.WaitAuthorization(ctx, url)
			return err
		})
	}
	return errors.New("the certificate authority offered no HTTP challenge for the address")
}
