// A copy's calls out leave through the loopback forwarder, which opens each tunnel at the named guard with the copy's current token.
package egressforward_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const target = "example.com"

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// standInGuard answers every CONNECT, recording what it asked, and either refuses it or tunnels it to the vendor.
type standInGuard struct {
	addr   string
	vendor string
	refuse bool

	mu     sync.Mutex
	asked  []string
	tokens []string
}

func newStandInGuard(t *testing.T, vendor string) *standInGuard {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	g := &standInGuard{addr: ln.Addr().String(), vendor: vendor}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go g.serve(conn)
		}
	}()
	return g
}

func (g *standInGuard) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	req, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	g.mu.Lock()
	g.asked = append(g.asked, req.Method+" "+req.Host)
	g.tokens = append(g.tokens, req.Header.Get("Proxy-Authorization"))
	refuse := g.refuse
	g.mu.Unlock()
	if refuse {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Request rejected by proxy\r\nContent-Length: 0\r\n\r\n")
		return
	}
	upstream, err := net.Dial("tcp", g.vendor)
	if err != nil {
		return
	}
	defer upstream.Close()
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
	go func() { _, _ = io.Copy(upstream, reader) }()
	_, _ = io.Copy(conn, upstream)
}

func (g *standInGuard) seen() (asked, tokens []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.asked...), append([]string(nil), g.tokens...)
}

type copyUnderTest struct {
	vendor    *httptest.Server
	guard     *standInGuard
	tokenFile string
	log       *syncBuffer
	proxy     string
}

// startCopy stands up a vendor and a guard, names them in the copy's settings and starts the forwarder.
func startCopy(t *testing.T, token string) *copyUnderTest {
	t.Helper()
	vendor := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "vendor")
	}))
	t.Cleanup(vendor.Close)
	c := &copyUnderTest{vendor: vendor, guard: newStandInGuard(t, vendor.Listener.Addr().String()),
		tokenFile: filepath.Join(t.TempDir(), "token"), log: &syncBuffer{}}
	if token != "" {
		c.writeToken(t, token)
	}
	t.Setenv(egressnames.GuardAddressSetting, c.guard.addr)
	t.Setenv(egressnames.TokenFileSetting, c.tokenFile)
	t.Setenv("HTTPS_PROXY", "")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	proxy, err := egressforward.Start(ctx, log.New(c.log, "", 0))
	if err != nil {
		t.Fatalf("Start = %v; want the forwarder serving", err)
	}
	c.proxy = proxy
	return c
}

func (c *copyUnderTest) writeToken(t *testing.T, token string) {
	t.Helper()
	if err := os.WriteFile(c.tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// call asks the vendor for its page through the forwarder on a tunnel of its own.
func (c *copyUnderTest) call(t *testing.T) (string, error) {
	t.Helper()
	proxy, err := url.Parse(c.proxy)
	if err != nil {
		t.Fatalf("Start answered %q, which is no URL: %v", c.proxy, err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.vendor.Certificate())
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	transport.TLSClientConfig = c.vendor.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	transport.TLSClientConfig.RootCAs = roots
	resp, err := (&http.Client{Transport: transport}).Get("https://" + target + "/")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestStart_StartsNothingAndLeavesHTTPSProxyUnsetWhenNoGuardIsNamed(t *testing.T) {
	t.Setenv(egressnames.GuardAddressSetting, "")
	t.Setenv(egressnames.TokenFileSetting, "")
	t.Setenv("HTTPS_PROXY", "")

	proxy, err := egressforward.Start(t.Context(), log.New(io.Discard, "", 0))

	if proxy != "" || err != nil || os.Getenv("HTTPS_PROXY") != "" {
		t.Fatalf("Start = %q, %v with HTTPS_PROXY %q; want nothing started and the copy calling directly", proxy, err, os.Getenv("HTTPS_PROXY"))
	}
}

func TestStart_RefusesAGuardNamedWithNoTokenFile(t *testing.T) {
	t.Setenv(egressnames.GuardAddressSetting, "127.0.0.1:1")
	t.Setenv(egressnames.TokenFileSetting, "")

	_, err := egressforward.Start(t.Context(), log.New(io.Discard, "", 0))

	if err == nil || !strings.Contains(err.Error(), egressnames.TokenFileSetting) {
		t.Fatalf("Start = %v; want a refusal naming %s", err, egressnames.TokenFileSetting)
	}
}

func TestStart_PointsHTTPSProxyAtALoopbackForwarderWhenAGuardIsNamed(t *testing.T) {
	c := startCopy(t, "token-one")

	proxy, err := url.Parse(c.proxy)

	if err != nil || os.Getenv("HTTPS_PROXY") != c.proxy || !net.ParseIP(proxy.Hostname()).IsLoopback() {
		t.Fatalf("Start = %q with HTTPS_PROXY %q; want HTTPS_PROXY naming the forwarder on a loopback address", c.proxy, os.Getenv("HTTPS_PROXY"))
	}
}

func TestForwarder_OpensEachTunnelAtTheGuardWithTheCopysToken(t *testing.T) {
	c := startCopy(t, "token-one")

	body, err := c.call(t)

	asked, tokens := c.guard.seen()
	if err != nil || body != "vendor" {
		t.Fatalf("the call answered %q, %v; want the vendor's page through the guard", body, err)
	}
	if len(asked) != 1 || asked[0] != "CONNECT "+target+":443" || tokens[0] != "Bearer token-one" {
		t.Fatalf("the guard was asked %q with %q; want one CONNECT %s:443 carrying Bearer token-one", asked, tokens, target)
	}
}

func TestForwarder_ReadsTheTokenFileAfreshForEveryTunnel(t *testing.T) {
	c := startCopy(t, "token-one")
	if _, err := c.call(t); err != nil {
		t.Fatalf("the first call: %v", err)
	}
	c.writeToken(t, "token-two")

	_, err := c.call(t)

	_, tokens := c.guard.seen()
	if err != nil || len(tokens) != 2 || tokens[1] != "Bearer token-two" {
		t.Fatalf("the second call answered %v with the guard seeing %q; want the renewed token on the second tunnel", err, tokens)
	}
}

func TestForwarder_FailsACallWithAnErrorNamingTheTokenSettingWhenTheFileIsMissing(t *testing.T) {
	c := startCopy(t, "")

	_, err := c.call(t)

	asked, _ := c.guard.seen()
	if err == nil || !strings.Contains(err.Error(), egressnames.TokenFileSetting) {
		t.Fatalf("the call answered %v; want an error naming %s", err, egressnames.TokenFileSetting)
	}
	if len(asked) != 0 {
		t.Fatalf("the guard was asked %q; want no tunnel opened without a token", asked)
	}
}

func TestForwarder_LogsARefusedTunnelAndNeverTheToken(t *testing.T) {
	c := startCopy(t, "token-secret-one")
	if _, err := c.call(t); err != nil {
		t.Fatalf("the admitted call: %v", err)
	}
	c.guard.mu.Lock()
	c.guard.refuse = true
	c.guard.mu.Unlock()

	_, err := c.call(t)

	logged := c.log.String()
	if err == nil || !strings.Contains(logged, "407") {
		t.Fatalf("the refused call answered %v and the log holds %q; want the call failing and the guard's 407 logged", err, logged)
	}
	if strings.Contains(logged, "token-secret-one") || strings.Contains(err.Error(), "token-secret-one") {
		t.Fatalf("the log %q or the call's error %q holds the token", logged, err)
	}
}
