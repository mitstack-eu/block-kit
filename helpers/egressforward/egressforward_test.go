// A copy's calls out leave through the loopback forwarder, which opens each tunnel at the named guard with the copy's current token.
package egressforward_test

import (
	"bufio"
	"bytes"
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

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const target = "example.com:443"

// standIn plays the guard: it notes each request with its token, then refuses it or echoes the tunnel's bytes, and it keeps the forwarder's log.
type standIn struct {
	refuse, down bool
	mu           sync.Mutex
	asked        []string
	log          bytes.Buffer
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
	_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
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

// startCopy names the stand-in guard and a token file in the copy's settings, writes token there unless it is empty, and starts the forwarder.
func startCopy(t *testing.T, guard *standIn, token string) (proxyAddr, tokenFile string) {
	t.Helper()
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
	tokenFile = filepath.Join(t.TempDir(), "token")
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

// tunnel sends a request line to the forwarder as a copy's client does and, once answered 200, sends ping through the tunnel and reads its echo.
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
	cases := []struct{ name, guard, tokenFile, wantErr string }{
		{"no guard named starts nothing, so the copy calls directly as on AWS today", "", "", ""},
		{"a guard named with no token file is refused", "127.0.0.1:1", "", egressnames.TokenFileSetting + " names no token file"},
		{"a guard address that is no host:port is refused", "guard", "token", "no host:port"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(egressnames.GuardAddressSetting, tc.guard)
			t.Setenv(egressnames.TokenFileSetting, tc.tokenFile)
			t.Setenv("HTTPS_PROXY", "")

			proxy, err := egressforward.Start(t.Context(), log.New(io.Discard, "", 0))

			if proxy != "" || os.Getenv("HTTPS_PROXY") != "" || (err == nil) != (tc.wantErr == "") || !strings.Contains(fmt.Sprint(err), tc.wantErr) {
				t.Fatalf("Start = %q, %v with HTTPS_PROXY %q; want no forwarder and an error holding %q", proxy, err, os.Getenv("HTTPS_PROXY"), tc.wantErr)
			}
		})
	}
}

func TestForwarder_OpensEachTunnelAtTheGuardWithTheCopysCurrentTokenAndNeverShowsIt(t *testing.T) {
	const connect = "CONNECT " + target
	cases := []struct {
		name, token, renewTo, request, wantStatus, wantLogged string
		guard                                                 *standIn
		wantAsked                                             []string
	}{
		{name: "a named guard is asked for the tunnel with the copy's token, and the tunnel carries the call", guard: &standIn{},
			token: "token-one", request: connect, wantStatus: "200 OK", wantAsked: []string{connect + " Bearer token-one"}},
		{name: "a token file the kubelet renewed is read afresh for the next tunnel", guard: &standIn{}, token: "token-one", renewTo: "token-two",
			request: connect, wantStatus: "200 OK", wantAsked: []string{connect + " Bearer token-one", connect + " Bearer token-two"}},
		{name: "a missing token file fails the call with an error naming the setting, and the guard is asked nothing", guard: &standIn{},
			request: connect, wantStatus: egressnames.TokenFileSetting, wantLogged: egressnames.TokenFileSetting},
		{name: "a token file holding only blanks fails the call as a missing one does", guard: &standIn{},
			token: " ", request: connect, wantStatus: egressnames.TokenFileSetting, wantLogged: egressnames.TokenFileSetting},
		{name: "a tunnel the guard refuses fails and is logged, and neither the log nor the answer holds the token", guard: &standIn{refuse: true},
			token: "token-secret-one", request: connect, wantStatus: "407", wantLogged: "407", wantAsked: []string{connect + " Bearer token-secret-one"}},
		{name: "a request that is not CONNECT is refused before the guard is asked", guard: &standIn{},
			token: "token-one", request: "GET http://example.com/", wantStatus: "405"},
		{name: "a guard that cannot be reached fails the call and is logged", guard: &standIn{down: true},
			token: "token-one", request: connect, wantStatus: "cannot be reached", wantLogged: "cannot be reached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxyAddr, tokenFile := startCopy(t, tc.guard, tc.token)
			if tc.renewTo != "" {
				tunnel(t, proxyAddr, tc.request)
				writeToken(t, tokenFile, tc.renewTo)
			}

			status, echoed := tunnel(t, proxyAddr, tc.request)

			asked, logged := tc.guard.seen()
			if !strings.Contains(status, tc.wantStatus) || (status == "200 OK" && echoed != "ping") {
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
