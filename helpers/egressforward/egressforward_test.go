// A copy's calls out leave through the loopback forwarder, which opens each tunnel at the named guard with the copy's current token.
package egressforward_test

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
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

// printProxyFor makes the test binary print the proxy a fresh Go client takes to the https host it names, as a copy's client reads it once after Start.
const printProxyFor = "EGRESSFORWARD_TEST_PRINT_PROXY_FOR"

func TestMain(m *testing.M) {
	if host := os.Getenv(printProxyFor); host != "" {
		proxy, _ := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: host}})
		fmt.Print(proxy)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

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
	conn, buffered, _ := w.(http.Hijacker).Hijack()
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

func startCopy(t *testing.T, guard *standIn, token, tokenName string, presets ...string) (proxyAddr, tokenFile string) {
	t.Helper()
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
	tokenFile = filepath.Join(t.TempDir(), cmp.Or(tokenName, "token"))
	if token != "" {
		writeToken(t, tokenFile, token)
	}
	settings(t, server.Listener.Addr().String(), tokenFile)
	for _, preset := range presets {
		name, value, _ := strings.Cut(preset, "=")
		t.Setenv(name, value)
	}
	if guard.down {
		server.Close()
	}
	proxy, err := egressforward.Start(t.Context(), log.New(guard, "", 0))
	if err != nil || !strings.HasPrefix(proxy, "http://127.0.0.1:") || os.Getenv("HTTPS_PROXY") != proxy {
		t.Fatalf("Start = %q, %v with HTTPS_PROXY %q; want HTTPS_PROXY naming a forwarder on a loopback address", proxy, err, os.Getenv("HTTPS_PROXY"))
	}
	return strings.TrimPrefix(proxy, "http://"), tokenFile
}

func settings(t *testing.T, guard, tokenFile string) {
	t.Setenv(egressnames.GuardAddressSetting, guard)
	t.Setenv(egressnames.TokenFileSetting, tokenFile)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
}

func writeToken(t *testing.T, file, token string) {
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
	_, _ = io.WriteString(conn, "ping")
	echo := make([]byte, len("ping"))
	n, _ := io.ReadFull(reader, echo)
	return resp.Status, string(echo[:n])
}

func TestStart_StartsNothingWithoutAGuardAndRefusesSettingsNoTunnelCouldUse(t *testing.T) {
	cases := []struct{ name, guard, tokenFile, wantErr, wantLogged string }{
		{"no guard named starts nothing and says so, and the copy calls directly as on a host with no guard", "", "", "", egressnames.GuardAddressSetting + " names no egress guard"},
		{"a guard named with no token file is refused", "127.0.0.1:1", "", egressnames.TokenFileSetting + " names no token file", ""},
		{"a guard address that is no host:port is refused", "guard", "token", "no host:port", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings(t, tc.guard, tc.tokenFile)
			var logged strings.Builder

			proxy, err := egressforward.Start(t.Context(), log.New(&logged, "", 0))

			if proxy != "" || os.Getenv("HTTPS_PROXY") != "" || (err == nil) != (tc.wantErr == "") || !strings.Contains(fmt.Sprint(err), tc.wantErr) || !strings.Contains(logged.String(), tc.wantLogged) {
				t.Fatalf("Start = %q, %v with HTTPS_PROXY %q, logging %q; want no forwarder, an error holding %q and a log holding %q", proxy, err, os.Getenv("HTTPS_PROXY"), logged.String(), tc.wantErr, tc.wantLogged)
			}
		})
	}
}

func TestStart_LeavesTheCopyAndAnyChildItStartsNoSettingThatSkipsTheForwarder(t *testing.T) {
	const host = "api.example.com"
	cases := []struct{ name, preset string }{
		{"a NO_PROXY naming the host no longer sends the copy's own client around the forwarder", "NO_PROXY=" + host},
		{"a lowercase no_proxy naming the host no longer sends it around either", "no_proxy=" + host},
		{"a mixed-case No_Proxy, which a Python child reads, is gone", "No_Proxy=" + host},
		{"a mixed-case All_Proxy naming another proxy, which a child reads, is gone", "All_Proxy=socks5://elsewhere:1080"},
		{"a lowercase https_proxy naming another proxy, which a child reads first, names the forwarder", "https_proxy=http://elsewhere:3128"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxyAddr, _ := startCopy(t, &standIn{}, "token-one", "", tc.preset)

			proxy, name := "http://"+proxyAddr, strings.Split(tc.preset, "=")[0]
			child := exec.Command(os.Args[0])
			child.Env = append(os.Environ(), printProxyFor+"="+host)
			viaGo, err := child.Output()
			left, kept := os.LookupEnv(name)
			if err != nil || string(viaGo) != proxy || os.Getenv("https_proxy") != proxy || (kept && left != proxy) {
				t.Errorf("with %s, Go's client calls %s through %q, %v, and a child inherits https_proxy %q and %s %q; want the forwarder %s alone", tc.preset, host, viaGo, err, os.Getenv("https_proxy"), name, left, proxy)
			}
		})
	}
}

func TestChildEnv_GivesAChildTheForwarderUnderEveryProxyNameAndNoBypassWhileAGuardIsNamed(t *testing.T) {
	const forwarder = "http://127.0.0.1:4750"
	t.Setenv(egressnames.GuardAddressSetting, "guard:4750")
	t.Setenv("HTTPS_PROXY", forwarder)
	guard, kept, fromStart := egressnames.GuardAddressSetting+"=guard:4750", "AWS_PROFILE=builder", "HTTPS_PROXY="+forwarder
	onForwarder := []string{guard, kept, fromStart, "https_proxy=" + forwarder, "HTTP_PROXY=" + forwarder, "http_proxy=" + forwarder}
	unguarded := []string{kept, "NO_PROXY=api.example.com", "https_proxy=http://elsewhere:3128"}
	cases := []struct {
		name      string
		env, want []string
		wantErr   error
	}{
		{"a guard and the forwarder named give all four proxy names the forwarder and keep every other setting", []string{guard, kept, fromStart}, onForwarder, nil},
		{"a bypass in any case, as NO_PROXY, no_proxy, No_Proxy, ALL_PROXY or All_Proxy, is dropped",
			[]string{guard, kept, fromStart, "NO_PROXY=api.example.com", "no_proxy=api.example.com", "No_Proxy=api.example.com", "ALL_PROXY=socks5://elsewhere:1080", "All_Proxy=socks5://elsewhere:1080"}, onForwarder, nil},
		{"a proxy name in any case naming another proxy, as https_proxy, Https_Proxy or Http_Proxy, is replaced",
			[]string{guard, kept, "https_proxy=http://elsewhere:3128", "Https_Proxy=http://elsewhere:3128", "Http_Proxy=http://elsewhere:3128", fromStart}, onForwarder, nil},
		{"any other name ending in _proxy, as ftp_proxy or FTP_PROXY, is dropped", []string{guard, kept, fromStart, "ftp_proxy=http://elsewhere:3128", "FTP_PROXY=http://elsewhere:3128"}, onForwarder, nil},
		{"a repeated HTTPS_PROXY gives the forwarder its last value, as a child reads it", []string{guard, kept, "HTTPS_PROXY=http://old.example.com:3128", fromStart}, onForwarder, nil},
		{"no guard named in the argument leaves it as it is, though the process names one", unguarded, unguarded, nil},
		{"a guard named and then named as empty counts as none", append([]string{guard, egressnames.GuardAddressSetting + "="}, unguarded...), append([]string{guard, egressnames.GuardAddressSetting + "="}, unguarded...), nil},
		{"a guard with no forwarder in the argument is refused, though the process names one", []string{guard, kept}, nil, egressforward.ErrNoForwarder},
		{"a guard with an empty forwarder is refused", []string{guard, kept, "HTTPS_PROXY="}, nil, egressforward.ErrNoForwarder},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			given := slices.Clone(tc.env)

			got, err := egressforward.ChildEnv(tc.env)

			if !errors.Is(err, tc.wantErr) || (got == nil) != (tc.want == nil) || !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(tc.want))) || !slices.Equal(tc.env, given) {
				t.Errorf("ChildEnv(%q) = %q, %v; want %q, %v and the argument left as it was", given, got, err, tc.want, tc.wantErr)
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
			request: connect, wantStatus: egressnames.TokenFileSetting + " names cannot be read", wantLogged: "no such file or directory"},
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
