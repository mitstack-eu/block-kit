// A copy's calls out leave through the loopback forwarder, which opens each tunnel at the named guard with the copy's current token.
package egressforward_test

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const target = "example.com:443"

// standIn plays the guard: it notes each request with its token, then refuses it, ignores it, breaks the tunnel or echoes its bytes, and it keeps the forwarder's log.
type standIn struct {
	refuse, down, reset, silent bool
	mu                          sync.Mutex
	asked                       []string
	log                         bytes.Buffer
}

func (g *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.asked = append(g.asked, r.Method+" "+r.Host+" "+r.Header.Get("Proxy-Authorization"))
	g.mu.Unlock()
	if g.refuse {
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	conn, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	if g.silent {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
	if g.reset {
		_, _ = io.ReadFull(buffered, make([]byte, len("ping")))
		_ = conn.(*net.TCPConn).SetLinger(0)
		return
	}
	_, _ = io.Copy(conn, buffered)
}

func (g *standIn) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.log.Write(p)
}

func (g *standIn) seen() (asked []string, logged string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked), g.log.String()
}

func startCopy(t *testing.T, guard *standIn, token, tokenName string) (proxyAddr, tokenFile string) {
	t.Helper()
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
	tokenFile = filepath.Join(t.TempDir(), cmp.Or(tokenName, "token"))
	if token != "" {
		writeToken(t, tokenFile, token)
	}
	t.Setenv(egressnames.GuardAddressSetting, server.Listener.Addr().String())
	t.Setenv(egressnames.TokenFileSetting, tokenFile)
	t.Setenv("HTTPS_PROXY", "")
	if guard.down {
		server.Close()
	}
	proxy, err := egressforward.Start(t.Context(), log.New(guard, "", 0))
	if err != nil || !strings.HasPrefix(proxy, "http://127.0.0.1:") || os.Getenv("HTTPS_PROXY") != proxy {
		t.Fatalf("Start = %q, %v with HTTPS_PROXY %q; want HTTPS_PROXY naming a forwarder on a loopback address", proxy, err, os.Getenv("HTTPS_PROXY"))
	}
	return strings.TrimPrefix(proxy, "http://"), tokenFile
}

func writeToken(t *testing.T, file, token string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func tunnel(t *testing.T, proxyAddr, requestLine string) (status, echoed string) {
	t.Helper()
	conn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	_, _ = fmt.Fprintf(conn, "%s HTTP/1.1\r\nHost: %s\r\n\r\n", requestLine, target)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("the forwarder gave no answer to %s: %v", requestLine, err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.Status, ""
	}
	_, _ = io.WriteString(conn, "ping")
	echo := make([]byte, len("ping"))
	_, _ = io.ReadFull(reader, echo)
	return resp.Status, string(echo)
}

func TestStart_StartsNothingWithoutAGuardAndRefusesSettingsNoTunnelCouldUse(t *testing.T) {
	cases := []struct{ name, guard, tokenFile, wantErr, wantLogged string }{
		{"no guard named starts nothing and says so, and the copy calls directly as on a host with no guard", "", "", "", egressnames.GuardAddressSetting + " names no egress guard"},
		{"a guard named with no token file is refused", "127.0.0.1:1", "", egressnames.TokenFileSetting + " names no token file", ""},
		{"a guard address that is no host:port is refused", "guard", "token", "no host:port", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(egressnames.GuardAddressSetting, tc.guard)
			t.Setenv(egressnames.TokenFileSetting, tc.tokenFile)
			t.Setenv("HTTPS_PROXY", "")
			var logged strings.Builder

			proxy, err := egressforward.Start(t.Context(), log.New(&logged, "", 0))

			if proxy != "" || os.Getenv("HTTPS_PROXY") != "" || (err == nil) != (tc.wantErr == "") || !strings.Contains(fmt.Sprint(err), tc.wantErr) || !strings.Contains(logged.String(), tc.wantLogged) {
				t.Fatalf("Start = %q, %v with HTTPS_PROXY %q, logging %q; want no forwarder, an error holding %q and a log holding %q", proxy, err, os.Getenv("HTTPS_PROXY"), logged.String(), tc.wantErr, tc.wantLogged)
			}
		})
	}
}

func TestForwarder_OpensEachTunnelAtTheGuardWithTheCopysCurrentTokenAndNeverShowsIt(t *testing.T) {
	const connect = "CONNECT " + target
	egressforward.SetDialTimeout(t, 500*time.Millisecond)
	cases := []struct {
		name, token, tokenName, renewTo, request, wantStatus, wantLogged string
		guard                                                            *standIn
		wantAsked                                                        []string
	}{
		{name: "a named guard is asked for the tunnel with the copy's token, and the tunnel carries the call", guard: &standIn{},
			token: "token-one", request: connect, wantStatus: "200 OK", wantAsked: []string{connect + " Bearer token-one"}},
		{name: "a token file the kubelet renewed is read afresh for the next tunnel", guard: &standIn{}, token: "token-one", renewTo: "token-two",
			request: connect, wantStatus: "200 OK", wantAsked: []string{connect + " Bearer token-one", connect + " Bearer token-two"}},
		{name: "a missing token file fails the call with an error naming why, and the guard is asked nothing", guard: &standIn{},
			request: connect, wantStatus: "no such file or directory", wantLogged: "no such file or directory"},
		{name: "a token file holding only blanks fails the call as a missing one does", guard: &standIn{},
			token: " ", request: connect, wantStatus: "holds no token", wantLogged: "holds no token"},
		{name: "a token file path holding a line break is answered and logged on one line", guard: &standIn{},
			tokenName: "line\nbreak", request: connect, wantStatus: "line break", wantLogged: "line break"},
		{name: "a tunnel the guard refuses fails and is logged, and neither the log nor the answer holds the token", guard: &standIn{refuse: true},
			token: "token-secret-one", request: connect, wantStatus: "407", wantLogged: "407", wantAsked: []string{connect + " Bearer token-secret-one"}},
		{name: "a request that is not CONNECT is refused before the guard is asked", guard: &standIn{},
			token: "token-one", request: "GET http://example.com/", wantStatus: "405"},
		{name: "a guard that cannot be reached fails the call and is logged with why", guard: &standIn{down: true},
			token: "token-one", request: connect, wantStatus: "connection refused", wantLogged: "connection refused"},
		{name: "a guard that never answers fails the call within the dial timeout", guard: &standIn{silent: true},
			token: "token-one", request: connect, wantStatus: "gave no answer", wantLogged: "gave no answer", wantAsked: []string{connect + " Bearer token-one"}},
		{name: "a tunnel the guard breaks is logged with why", guard: &standIn{reset: true},
			token: "token-one", request: connect, wantStatus: "200 OK", wantLogged: "connection reset by peer", wantAsked: []string{connect + " Bearer token-one"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxyAddr, tokenFile := startCopy(t, tc.guard, tc.token, tc.tokenName)
			if tc.renewTo != "" {
				tunnel(t, proxyAddr, tc.request)
				writeToken(t, tokenFile, tc.renewTo)
			}

			status, echoed := tunnel(t, proxyAddr, tc.request)

			asked, logged := tc.guard.seen()
			if !strings.Contains(status, tc.wantStatus) || (status == "200 OK" && echoed != "ping" && !tc.guard.reset) {
				t.Errorf("%s answered %q and echoed %q; want an answer holding %q and ping echoed through an open tunnel", tc.request, status, echoed, tc.wantStatus)
			}
			if !slices.Equal(asked, tc.wantAsked) {
				t.Errorf("the guard was asked %q; want %q", asked, tc.wantAsked)
			}
			if !strings.Contains(logged, tc.wantLogged) || (strings.TrimSpace(tc.token) != "" && strings.Contains(status+logged, tc.token)) {
				t.Errorf("the answer %q and the log %q; want the log holding %q and neither holding the token %q", status, logged, tc.wantLogged, tc.token)
			}
		})
	}
}
