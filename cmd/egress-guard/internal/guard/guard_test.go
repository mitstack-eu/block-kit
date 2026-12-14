// The guard admits a copy's CONNECT only to an exact host its block may reach, with a TLS server name equal to that host.
package guard_test

import (
	"bufio"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/cmd/egress-guard/internal/guard"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const (
	subjectA   = "system:serviceaccount:copies:mitstack-copy-first-block"
	subjectB   = "system:serviceaccount:copies:mitstack-copy-second-block"
	clusterKid = "cluster-key"
	waitLimit  = 10 * time.Second
)

// addresses is the stand-in DNS, with public names on TEST-NET-3 so the guard's own address checks still run.
var addresses = map[string]string{
	"api.example.com":       "203.0.113.10",
	"old.example.net":       "203.0.113.11",
	"other.example.org":     "203.0.113.12",
	"private.example.com":   "10.0.0.5",
	"loopback.example.com":  "127.0.0.1",
	"linklocal.example.com": "169.254.169.254",
	"incluster.example.com": "198.51.100.7",
}

const inCluster = "198.51.100.0/24"

var clusterKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

// cluster signs copies' tokens as a cluster's API server does, RS256 under one key its key set serves.
type cluster struct{ key *rsa.PrivateKey }

func newCluster(t *testing.T) cluster {
	t.Helper()
	key, err := clusterKey()
	if err != nil {
		t.Fatal(err)
	}
	return cluster{key: key}
}

func (c cluster) keys() json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": clusterKid,
		"n": base64.RawURLEncoding.EncodeToString(c.key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(c.key.E)).Bytes()),
	}}})
	return raw
}

func (c cluster) token(t *testing.T, subject, audience string, issued time.Time) string {
	t.Helper()
	return signRS256(t, c.key, map[string]any{"aud": []string{audience}, "sub": subject,
		"iat": issued.Unix(), "nbf": issued.Unix(), "exp": issued.Add(10 * time.Minute).Unix()})
}

func signRS256(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	encode := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	input := encode(map[string]string{"alg": "RS256", "kid": clusterKid}) + "." + encode(claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func job(c cluster, version string, blocks ...guard.Block) guard.Job {
	sum := sha256.Sum256([]byte(version))
	return guard.Job{Version: fmt.Sprintf("%x", sum), Keys: c.keys(), Blocks: blocks}
}

func hosts(names ...string) []guard.Host {
	var held []guard.Host
	for _, name := range names {
		host, port, _ := strings.Cut(name, ":")
		number := 443
		if port != "" {
			_, _ = fmt.Sscan(port, &number)
		}
		held = append(held, guard.Host{Host: host, Port: number})
	}
	return held
}

func twoBlocks(c cluster) guard.Job {
	return job(c, "two-blocks",
		guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com", "api.example.com:80", "old.example.net", "api.example.com:22",
			"private.example.com", "loopback.example.com", "linklocal.example.com", "incluster.example.com")},
		guard.Block{Block: "second-block", Subject: subjectB, Hosts: hosts("other.example.org")})
}

// vendor is a TLS server for one exact name that echoes, and reports how many bytes each connection carried in.
type vendor struct {
	name  string
	roots *x509.CertPool
	addr  string
	ended chan int
}

func newVendor(t *testing.T, name string) *vendor {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	v := &vendor{name: name, roots: x509.NewCertPool(), addr: ln.Addr().String(), ended: make(chan int, 8)}
	v.roots.AddCert(leaf)
	config := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go v.serve(conn, config)
		}
	}()
	return v
}

type countingConn struct {
	net.Conn
	read int
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read += n
	return n, err
}

func (v *vendor) serve(conn net.Conn, config *tls.Config) {
	counted := &countingConn{Conn: conn}
	defer func() { v.ended <- counted.read }()
	defer conn.Close()
	server := tls.Server(counted, config)
	if server.Handshake() != nil {
		_, _ = io.Copy(io.Discard, counted)
		return
	}
	_, _ = io.Copy(server, server)
}

func (v *vendor) carriedIn(t *testing.T) int {
	t.Helper()
	select {
	case n := <-v.ended:
		return n
	case <-time.After(waitLimit):
		t.Fatalf("the connection to %s stayed open; want the guard to close it", v.name)
		return 0
	}
}

// syncBuffer is a log many goroutines write, and wrote holds a mark after each write so a waiting test wakes.
type syncBuffer struct {
	mu    sync.Mutex
	buf   strings.Builder
	wrote chan struct{}
}

func newSyncBuffer() *syncBuffer { return &syncBuffer{wrote: make(chan struct{}, 1)} }

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case b.wrote <- struct{}{}:
	default:
	}
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// rig is a guard serving on loopback, resolving through the stand-in DNS and dialling a vendor in place of each public address.
type rig struct {
	guard   *guard.Guard
	addr    string
	log     *syncBuffer
	vendors map[string]*vendor

	mu      sync.Mutex
	dialled []string
}

func newRig(t *testing.T, tune ...func(*guard.Options)) *rig {
	t.Helper()
	r := &rig{log: newSyncBuffer(), vendors: map[string]*vendor{}}
	for _, name := range []string{"api.example.com", "old.example.net", "other.example.org"} {
		r.vendors[addresses[name]+":443"] = newVendor(t, name)
	}
	opts := guard.Options{DenyRanges: []string{inCluster}, LookupIP: lookup, Dial: r.dial, Log: r.log}
	for _, change := range tune {
		change(&opts)
	}
	g, err := guard.New(opts)
	if err != nil {
		t.Fatalf("guard.New = %v", err)
	}
	server := httptest.NewServer(g.Handler())
	t.Cleanup(server.Close)
	r.guard, r.addr = g, server.Listener.Addr().String()
	return r
}

func lookup(_ context.Context, host string) ([]net.IP, error) {
	address, known := addresses[host]
	if !known {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return []net.IP{net.ParseIP(address)}, nil
}

func (r *rig) dial(ctx context.Context, network, address string) (net.Conn, error) {
	r.mu.Lock()
	r.dialled = append(r.dialled, address)
	r.mu.Unlock()
	v, known := r.vendors[address]
	if !known {
		return nil, errors.New("no vendor stands at " + address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, v.addr)
}

func (r *rig) dials() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.dialled...)
}

// tunnel is the copy's side of one request to the guard, reading through the buffer the response was read with.
type tunnel struct {
	net.Conn
	reader *bufio.Reader
}

func (c tunnel) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (r *rig) ask(t *testing.T, method, target string, header http.Header) (*http.Response, tunnel) {
	t.Helper()
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	req := &http.Request{Method: method, URL: &url.URL{Host: target}, Host: target, Header: header, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}
	if method == http.MethodConnect {
		err = req.Write(conn)
	} else {
		req.URL = &url.URL{Scheme: "http", Host: target, Path: "/"}
		err = req.WriteProxy(conn)
	}
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		t.Fatalf("the guard answered %s %s with no response: %v", method, target, err)
	}
	_ = resp.Body.Close()
	return resp, tunnel{Conn: conn, reader: reader}
}

func bearer(token string) http.Header {
	return http.Header{"Proxy-Authorization": {"Bearer " + token}}
}

func TestGuard_TunnelsACopyToAHostOfItsBlockWhoseServerNameMatches(t *testing.T) {
	c, r := newCluster(t), newRig(t)
	r.guard.Apply(twoBlocks(c))
	v := r.vendors["203.0.113.10:443"]

	resp, conn := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT api.example.com:443 answered %s; want 200", resp.Status)
	}
	client := tls.Client(conn, &tls.Config{ServerName: "api.example.com", RootCAs: v.roots, MinVersion: tls.VersionTLS12})
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatalf("TLS through the tunnel: %v", err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(client, echo); err != nil || string(echo) != "ping" {
		t.Fatalf("the vendor echoed %q, %v; want ping", echo, err)
	}
}

func TestGuard_RefusesBeforeDiallingWhatNoBlockMayReach(t *testing.T) {
	c := newCluster(t)
	now := time.Now()
	foreignKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, method, target string
		header               func(t *testing.T) http.Header
	}{
		{"a request that is not CONNECT", http.MethodGet, "api.example.com:80", tokenA(c, now)},
		{"a host outside the set", http.MethodConnect, "nowhere.example.com:443", tokenA(c, now)},
		{"a host only another block may reach", http.MethodConnect, "other.example.org:443", tokenA(c, now)},
		{"an address literal in place of a name", http.MethodConnect, "203.0.113.10:443", tokenA(c, now)},
		{"port 22", http.MethodConnect, "api.example.com:22", tokenA(c, now)},
		{"a host resolving to a private address", http.MethodConnect, "private.example.com:443", tokenA(c, now)},
		{"a host resolving to a loopback address", http.MethodConnect, "loopback.example.com:443", tokenA(c, now)},
		{"a host resolving to a link-local address", http.MethodConnect, "linklocal.example.com:443", tokenA(c, now)},
		{"a host resolving to an in-cluster address", http.MethodConnect, "incluster.example.com:443", tokenA(c, now)},
		{"no token", http.MethodConnect, "api.example.com:443", func(*testing.T) http.Header { return http.Header{} }},
		{"an expired token", http.MethodConnect, "api.example.com:443", tokenA(c, now.Add(-time.Hour))},
		{"a token for another audience", http.MethodConnect, "api.example.com:443", func(t *testing.T) http.Header {
			return bearer(c.token(t, subjectA, "https://platform.example", now))
		}},
		{"a token signed by a key outside the cluster's set", http.MethodConnect, "api.example.com:443", func(t *testing.T) http.Header {
			return bearer(signRS256(t, foreignKey, map[string]any{"aud": []string{egressnames.GuardAudience}, "sub": subjectA,
				"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}))
		}},
		{"an onward proxy named in X-Upstream-Https-Proxy", http.MethodConnect, "api.example.com:443", func(t *testing.T) http.Header {
			h := bearer(c.token(t, subjectA, egressnames.GuardAudience, now))
			h.Set("X-Upstream-Https-Proxy", "https://proxy.example.com:443")
			return h
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.guard.Apply(twoBlocks(c))
			header := tc.header(t)

			resp, _ := r.ask(t, tc.method, tc.target, header)

			if resp.StatusCode != http.StatusProxyAuthRequired || len(r.dials()) != 0 {
				t.Fatalf("%s %s answered %s and dialled %q; want 407 and nothing dialled", tc.method, tc.target, resp.Status, r.dials())
			}
			if token := strings.TrimPrefix(header.Get("Proxy-Authorization"), "Bearer "); token != "" && strings.Contains(r.log.String(), token) {
				t.Fatalf("the guard's log holds the copy's token")
			}
		})
	}
}

func tokenA(c cluster, issued time.Time) func(t *testing.T) http.Header {
	return func(t *testing.T) http.Header { return bearer(c.token(t, subjectA, egressnames.GuardAudience, issued)) }
}

func TestGuard_RefusesEveryCopyWhileItHoldsNoSet(t *testing.T) {
	c, r := newCluster(t), newRig(t)

	resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))

	if resp.StatusCode != http.StatusProxyAuthRequired || len(r.dials()) != 0 {
		t.Fatalf("with no set held CONNECT answered %s and dialled %q; want 407 and nothing dialled", resp.Status, r.dials())
	}
}

func TestGuard_RefusesAndLogsATokenNamingAnAccountMappedToNeitherBlock(t *testing.T) {
	c, r := newCluster(t), newRig(t)
	r.guard.Apply(twoBlocks(c))
	token := c.token(t, "system:serviceaccount:copies:stranger", egressnames.GuardAudience, time.Now())

	resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(token))

	logged := r.log.String()
	if resp.StatusCode != http.StatusProxyAuthRequired || len(r.dials()) != 0 {
		t.Fatalf("CONNECT answered %s and dialled %q; want 407 and nothing dialled", resp.Status, r.dials())
	}
	if !strings.Contains(logged, "system:serviceaccount:copies:stranger") || strings.Contains(logged, token) {
		t.Fatalf("the guard logged %q; want the stranger's account named and its token absent", logged)
	}
}

func TestGuard_ClosesATunnelWhoseClientHelloDoesNotNameItsHost(t *testing.T) {
	c, ech := newCluster(t), echConfigList(t, "api.example.com")
	cases := map[string]func(conn net.Conn, v *vendor){
		"no server name": func(conn net.Conn, v *vendor) {
			_ = tls.Client(conn, &tls.Config{ServerName: "203.0.113.10", RootCAs: v.roots, MinVersion: tls.VersionTLS12}).Handshake()
		},
		"another server name": func(conn net.Conn, v *vendor) {
			_ = tls.Client(conn, &tls.Config{ServerName: "other.example.org", RootCAs: v.roots, MinVersion: tls.VersionTLS12}).Handshake()
		},
		"an encrypted client hello whose outer name is the host": func(conn net.Conn, v *vendor) {
			_ = tls.Client(conn, &tls.Config{ServerName: "api.example.com", RootCAs: v.roots, MinVersion: tls.VersionTLS13,
				EncryptedClientHelloConfigList: ech}).Handshake()
		},
		"no TLS at all": func(conn net.Conn, _ *vendor) {
			_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: api.example.com\r\n\r\n")
			_, _ = io.Copy(io.Discard, conn)
		},
	}
	for name, speak := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.guard.Apply(twoBlocks(c))
			v := r.vendors["203.0.113.10:443"]
			resp, conn := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("CONNECT api.example.com:443 answered %s; want the tunnel opened before the hello", resp.Status)
			}
			_ = conn.SetDeadline(time.Now().Add(waitLimit))

			speak(conn, v)

			if n := v.carriedIn(t); n != 0 {
				t.Fatalf("the vendor received %d bytes; want none before a hello naming api.example.com", n)
			}
		})
	}
}

func TestGuard_ClosesATunnelWhoseCopySendsNoHelloInTime(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, func(o *guard.Options) { o.HelloTimeout = 100 * time.Millisecond })
	r.guard.Apply(twoBlocks(c))

	resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", tokenA(c, time.Now())(t))

	if n := r.vendors["203.0.113.10:443"].carriedIn(t); resp.StatusCode != http.StatusOK || n != 0 {
		t.Fatalf("CONNECT answered %s and the vendor received %d bytes; want 200 and the tunnel closed with none", resp.Status, n)
	}
}

// keptOpen is a connection whose Close fails and leaves it open.
type keptOpen struct{ net.Conn }

func (keptOpen) Close() error { return errors.New("close refused") }

func TestApply_CountsATunnelItCouldNotCloseAsOpenAndLogsWhy(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, func(o *guard.Options) {
		dial := o.Dial
		o.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dial(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return keptOpen{conn}, nil
		}
	})
	r.guard.Apply(twoBlocks(c))
	if resp, _ := r.ask(t, http.MethodConnect, "old.example.net:443", tokenA(c, time.Now())(t)); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT old.example.net:443 answered %s; want 200", resp.Status)
	}

	r.guard.Apply(job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")}))

	if logged := r.log.String(); strings.Count(logged, `"tunnels_closed":0`) != 2 || !strings.Contains(logged, "close refused") {
		t.Fatalf("the guard logged %q; want no tunnel counted closed and the close's error named", logged)
	}
}

func TestApply_DropsAndLogsEachEntryNoCopyCouldUse(t *testing.T) {
	c := newCluster(t)
	cases := []struct {
		name, want string
		edit       func(j *guard.Job)
	}{
		{"a key no signature verifies against", "cannot be used", func(j *guard.Job) { j.Keys = json.RawMessage(`{"keys":[{"kty":"RSA","kid":"k"}]}`) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := newSyncBuffer()
			g, err := guard.New(guard.Options{Log: log})
			if err != nil {
				t.Fatal(err)
			}
			j := job(c, tc.name, guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
			tc.edit(&j)

			g.Apply(j)

			if logged := log.String(); !strings.Contains(logged, "dropped an entry of the set") || !strings.Contains(logged, tc.want) {
				t.Fatalf("applying the set logged %q; want an entry dropped since %q", logged, tc.want)
			}
		})
	}
}

func TestGuard_KeepsAServersErrorLinesInItsJSONLog(t *testing.T) {
	log := newSyncBuffer()
	g, err := guard.New(guard.Options{Log: log})
	if err != nil {
		t.Fatal(err)
	}

	before := log.String()
	g.ErrorLog("http").Print("http: TLS handshake error")

	written := strings.TrimPrefix(log.String(), before)
	var line struct{ Source, Msg string }
	if json.Unmarshal([]byte(written), &line) != nil || line.Source != "http" || line.Msg != "http: TLS handshake error" {
		t.Fatalf("the guard logged %q; want one JSON line from source http holding the server's line", written)
	}
}

func TestGuard_LogsGoproxysWarningAboutAClosedTunnelAsJSONAndNothingOnTheErrorOutput(t *testing.T) {
	stderr := captureStderr(t)
	c, r := newCluster(t), newRig(t)
	r.guard.Apply(twoBlocks(c))
	token := c.token(t, subjectA, egressnames.GuardAudience, time.Now())
	resp, conn := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(token))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT api.example.com:443 answered %s; want the tunnel opened before the hello", resp.Status)
	}
	_ = conn.SetDeadline(time.Now().Add(waitLimit))

	_ = tls.Client(conn, &tls.Config{ServerName: "other.example.org", MinVersion: tls.VersionTLS12}).Handshake()

	logged, errorOutput := awaitEither(t, "Error copying to client", r.log, stderr)
	if errorOutput != "" {
		t.Fatalf("the error output holds %q; want every line in the guard's JSON log", errorOutput)
	}
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		if !json.Valid([]byte(line)) || strings.Contains(line, token) {
			t.Fatalf("the guard logged %q; want JSON lines holding no token", line)
		}
	}
}

// captureStderr points os.Stderr at a pipe for the test, since goproxy writes to whatever os.Stderr is when the guard is built.
func captureStderr(t *testing.T) *syncBuffer {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	captured, original, copied := newSyncBuffer(), os.Stderr, make(chan struct{})
	os.Stderr = write
	go func() { _, _ = io.Copy(captured, read); close(copied) }()
	t.Cleanup(func() {
		os.Stderr = original
		_ = write.Close()
		<-copied
		_ = read.Close()
	})
	return captured
}

func awaitEither(t *testing.T, want string, log, stderr *syncBuffer) (logged, errorOutput string) {
	t.Helper()
	deadline := time.After(waitLimit)
	for {
		logged, errorOutput = log.String(), stderr.String()
		if strings.Contains(logged+errorOutput, want) {
			return logged, errorOutput
		}
		select {
		case <-log.wrote:
		case <-stderr.wrote:
		case <-deadline:
			t.Fatalf("neither the guard's log %q nor the error output %q came to hold %q", logged, errorOutput, want)
		}
	}
}

// echConfigList is an ECHConfigList of one X25519 key whose public name is publicName, the name a client's outer hello carries.
func echConfigList(t *testing.T, publicName string) []byte {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u16, public := binary.BigEndian.AppendUint16, key.PublicKey().Bytes()
	// Config id 1 with DHKEM(X25519, HKDF-SHA256), then the one suite HKDF-SHA256 with AES-128-GCM.
	body := append(u16(u16([]byte{1}, 0x0020), uint16(len(public))), public...)
	body = u16(u16(u16(body, 4), 0x0001), 0x0001)
	body = append(append(append(body, 0, byte(len(publicName))), publicName...), 0, 0)
	config := append(u16(u16(nil, 0xfe0d), uint16(len(body))), body...)
	return append(u16(nil, uint16(len(config))), config...)
}

func TestGuard_MatchesNoWildcardSuffixOrPatternAHeldSetCarries(t *testing.T) {
	c := newCluster(t)
	for _, shape := range []string{"*.example.com", "*", ".example.com", "example.com", "*example.com", "api.*.com", "api.example.*", "api.example.com.*"} {
		t.Run(shape, func(t *testing.T) {
			r := newRig(t)
			r.guard.Apply(job(c, shape, guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts(shape)}))

			resp, _ := r.ask(t, http.MethodConnect, "api.example.com:443", bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now())))

			if resp.StatusCode != http.StatusProxyAuthRequired || len(r.dials()) != 0 {
				t.Fatalf("with %q held, CONNECT api.example.com:443 answered %s and dialled %q; want 407, since only an exact name is admitted", shape, resp.Status, r.dials())
			}
		})
	}
}
