// The guard admits a copy's CONNECT only to an exact host its block may reach, with a TLS server name equal to that host.
package guard_test

import (
	"bufio"
	"cmp"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/cmd/egress-guard/internal/guard"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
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

// noExactHost is the reason the guard logs for an entry the manifest rule would refuse.
const noExactHost = "the manifest rule admits no such exact host and port"

// notABlockID is how the kit's block id grammar starts its refusal of an id, short of the angle brackets the JSON log escapes.
const notABlockID = "is neither a community id"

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
	encode := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	input := encode(map[string]string{"alg": "RS256", "kid": clusterKid}) + "." + encode(map[string]any{"aud": []string{audience}, "sub": subject,
		"iat": issued.Unix(), "nbf": issued.Unix(), "exp": issued.Add(10 * time.Minute).Unix()})
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, digest[:])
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
		number, _ := strconv.Atoi(cmp.Or(port, "443"))
		held = append(held, guard.Host{Host: host, Port: number})
	}
	return held
}

func twoBlocks(c cluster) guard.Job {
	return job(c, "two-blocks",
		guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com", "api.example.com:80", "old.example.net",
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
	return within(t, v.ended, "the connection to "+v.name+" stayed open; want the guard to close it")
}

func within[T any](t *testing.T, next <-chan T, stalled string) T {
	t.Helper()
	select {
	case value := <-next:
		return value
	case <-time.After(waitLimit):
		t.Fatal(stalled)
	}
	var none T
	return none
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

// rig is a guard serving on loopback, resolving through the stand-in DNS, dialling a vendor in place of each public address and reading the time as elapsed after the Unix epoch.
type rig struct {
	guard   *guard.Guard
	addr    string
	log     *syncBuffer
	vendors map[string]*vendor
	elapsed atomic.Int64

	mu      sync.Mutex
	dialled []string
}

func newRig(t *testing.T, tune ...func(*guard.Options)) *rig {
	t.Helper()
	r := &rig{log: newSyncBuffer(), vendors: map[string]*vendor{}}
	for _, name := range []string{"api.example.com", "old.example.net", "other.example.org"} {
		r.vendors[addresses[name]+":443"] = newVendor(t, name)
	}
	opts := guard.Options{DenyRanges: []string{inCluster}, LookupIP: lookup, Dial: r.dial, Log: r.log, MaxSetAge: time.Hour,
		Now: func() time.Time { return time.Unix(0, r.elapsed.Load()) }}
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

// open asks for a tunnel to target as the first block's copy, and fails the test unless the guard opens it.
func (r *rig) open(t *testing.T, c cluster, target string) tunnel {
	t.Helper()
	resp, conn := r.ask(t, http.MethodConnect, target, c.bearerA(t))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s answered %s; want the tunnel opened before the hello", target, resp.Status)
	}
	_ = conn.SetDeadline(time.Now().Add(waitLimit))
	return conn
}

// apply applies j and fails the test when the guard refuses it.
func (r *rig) apply(t *testing.T, j guard.Job) {
	t.Helper()
	if err := r.guard.Apply(j); err != nil {
		t.Fatalf("applying the set %s returned %v; want it applied", j.Version, err)
	}
}

func onDial(wrap func(net.Conn) net.Conn) func(*guard.Options) {
	return func(o *guard.Options) {
		dial := o.Dial
		o.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dial(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return wrap(conn), nil
		}
	}
}

func TestGuard_RefusesBeforeDiallingWhatNoBlockMayReach(t *testing.T) {
	c := newCluster(t)
	now := time.Now()
	foreignKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const stranger = "system:serviceaccount:copies:stranger"
	token := func(subject, audience string, issued time.Time) string { return c.token(t, subject, audience, issued) }
	a, upstream := bearer(token(subjectA, egressnames.GuardAudience, now)), bearer(token(subjectA, egressnames.GuardAudience, now))
	upstream.Set("X-Upstream-Https-Proxy", "https://proxy.example.com:443")
	cases := []struct {
		name, method, target, logged, reason string
		header                               http.Header
	}{
		{"a request that is not CONNECT", http.MethodGet, "api.example.com:80", "", "not_connect", a},
		{"a host outside the set", http.MethodConnect, "nowhere.example.com:443", "", "host_not_reached", a},
		{"a host only another block may reach", http.MethodConnect, "other.example.org:443", "", "host_not_reached", a},
		{"an address literal in place of a name", http.MethodConnect, "203.0.113.10:443", "", "host_not_reached", a},
		{"an IPv6 literal the proxy cannot read as a host", http.MethodConnect, "[2001:db8::1]:443", "", "request_unreadable", a},
		{"a host resolving to a private address", http.MethodConnect, "private.example.com:443", "", "address_refused", a},
		{"a host resolving to a loopback address", http.MethodConnect, "loopback.example.com:443", "", "address_refused", a},
		{"a host resolving to a link-local address", http.MethodConnect, "linklocal.example.com:443", "", "address_refused", a},
		{"a host resolving to an in-cluster address", http.MethodConnect, "incluster.example.com:443", "", "address_refused", a},
		{"no token", http.MethodConnect, "api.example.com:443", "", "no_token", http.Header{}},
		{"a token without the Bearer scheme", http.MethodConnect, "api.example.com:443", "", "no_token", http.Header{"Proxy-Authorization": {token(subjectA, egressnames.GuardAudience, now)}}},
		{"an expired token", http.MethodConnect, "api.example.com:443", "", "token_refused", bearer(token(subjectA, egressnames.GuardAudience, now.Add(-time.Hour)))},
		{"a token naming an account no block maps", http.MethodConnect, "api.example.com:443", stranger, "account_unmapped", bearer(token(stranger, egressnames.GuardAudience, now))},
		{"a token for another audience", http.MethodConnect, "api.example.com:443", "", "token_refused", bearer(token(subjectA, "https://platform.example", now))},
		{"a token signed by a key outside the cluster's set", http.MethodConnect, "api.example.com:443", "", "token_refused", bearer(cluster{foreignKey}.token(t, subjectA, egressnames.GuardAudience, now))},
		{"an onward proxy named in X-Upstream-Https-Proxy", http.MethodConnect, "api.example.com:443", "", "onward_proxy", upstream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.apply(t, twoBlocks(c))

			resp, _ := r.ask(t, tc.method, tc.target, tc.header)

			if resp.StatusCode != http.StatusProxyAuthRequired || len(r.dials()) != 0 {
				t.Fatalf("%s %s answered %s and dialled %q; want 407 and nothing dialled", tc.method, tc.target, resp.Status, r.dials())
			}
			token, logged := strings.TrimPrefix(tc.header.Get("Proxy-Authorization"), "Bearer "), r.log.String()
			if (token != "" && strings.Contains(logged, token)) || !strings.Contains(logged, tc.logged) {
				t.Fatalf("the guard logged %q; want %q named and the copy's token absent", logged, tc.logged)
			}
			if got, want := r.refusals(t), map[string]float64{tc.reason: 1}; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("the guard counted the refusals %v; want %v", got, want)
			}
		})
	}
}

func (r *rig) refusals(t *testing.T) map[string]float64 {
	t.Helper()
	served := httptest.NewRecorder()
	r.guard.Metrics().ServeHTTP(served, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(served.Body)
	if err != nil {
		t.Fatalf("the guard's metrics are no Prometheus text: %v", err)
	}
	counts := map[string]float64{}
	for _, metric := range families[egressnames.RefusedTunnelsMetric].GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == egressnames.RefusedTunnelsReasonLabel && metric.GetCounter().GetValue() > 0 {
				counts[label.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}
	return counts
}

func (c cluster) bearerA(t *testing.T) http.Header {
	return bearer(c.token(t, subjectA, egressnames.GuardAudience, time.Now()))
}

func TestGuard_ClosesATunnelWhoseClientHelloDoesNotNameItsHost(t *testing.T) {
	c, ech := newCluster(t), echConfigList(t, "api.example.com")
	handshake := func(name string) func(net.Conn, *vendor) {
		return func(conn net.Conn, v *vendor) {
			_ = tls.Client(conn, &tls.Config{ServerName: name, RootCAs: v.roots, MinVersion: tls.VersionTLS12}).Handshake()
		}
	}
	cases := map[string]struct {
		helloTimeout time.Duration
		dropOnDial   bool
		ageOnDial    bool
		reason       string
		speak        func(conn net.Conn, v *vendor)
	}{
		"no server name":      {speak: handshake("203.0.113.10")},
		"another server name": {speak: handshake("other.example.org")},
		"a host the set dropped while the tunnel was dialled":            {dropOnDial: true, speak: handshake("api.example.com")},
		"a set that passed its maximum age while the tunnel was dialled": {ageOnDial: true, speak: handshake("api.example.com")},
		"no hello within the hello timeout":                              {helloTimeout: 100 * time.Millisecond, reason: "hello_timeout", speak: func(net.Conn, *vendor) {}},
		"an encrypted client hello whose outer name is the host": {speak: func(conn net.Conn, v *vendor) {
			_ = tls.Client(conn, &tls.Config{ServerName: "api.example.com", RootCAs: v.roots, MinVersion: tls.VersionTLS13,
				EncryptedClientHelloConfigList: ech}).Handshake()
		}},
		"no TLS at all": {speak: func(conn net.Conn, _ *vendor) {
			_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: api.example.com\r\n\r\n")
			_, _ = io.Copy(io.Discard, conn)
		}},
		"a hello that does not end within the bytes the gate holds": {speak: func(conn net.Conn, _ *vendor) {
			hello := append([]byte{1, 0, 0xea, 0x60}, make([]byte, 11000)...)
			var records []byte
			for _, b := range hello {
				records = append(records, 0x16, 3, 1, 0, 1, b)
			}
			_, _ = conn.Write(records)
			_, _ = io.Copy(io.Discard, conn)
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var r *rig
			r = newRig(t, func(o *guard.Options) { o.HelloTimeout = cmp.Or(tc.helloTimeout, time.Hour) }, onDial(func(conn net.Conn) net.Conn {
				if tc.dropOnDial {
					if err := r.guard.Apply(job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("old.example.net")})); err != nil {
						t.Errorf("applying the trimmed set returned %v; want it applied", err)
					}
				}
				if tc.ageOnDial {
					r.elapsed.Add(int64(2 * time.Hour))
				}
				return conn
			}))
			r.apply(t, twoBlocks(c))
			v := r.vendors["203.0.113.10:443"]

			tc.speak(r.open(t, c, "api.example.com:443"), v)

			if n := v.carriedIn(t); n != 0 {
				t.Fatalf("the vendor received %d bytes; want none before a hello naming api.example.com", n)
			}
			if got, want := r.refusals(t), map[string]float64{cmp.Or(tc.reason, "hello_refused"): 1}; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("the guard counted the refusals %v; want %v", got, want)
			}
		})
	}
}

type keptOpen struct{ net.Conn }

func (keptOpen) Close() error { return errors.New("close refused") }

func TestApply_CountsATunnelItCouldNotCloseAsOpenAndLogsWhy(t *testing.T) {
	c := newCluster(t)
	r := newRig(t, onDial(func(conn net.Conn) net.Conn { return keptOpen{conn} }))
	r.apply(t, twoBlocks(c))
	r.open(t, c, "old.example.net:443")

	r.apply(t, job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")}))

	if logged := r.log.String(); strings.Count(logged, `"tunnels_closed":0`) != 2 || !strings.Contains(logged, "close refused") {
		t.Fatalf("the guard logged %q; want no tunnel counted closed and the close's error named", logged)
	}
}

type refusesFirstClose struct {
	net.Conn
	closes atomic.Int32
	second error
}

func (c *refusesFirstClose) Close() error {
	if c.closes.Add(1) == 1 {
		return errors.New("close refused")
	}
	return cmp.Or(c.second, c.Conn.Close())
}

type logged struct {
	Level     string `json:"level"`
	Msg       string `json:"msg"`
	Version   string `json:"version"`
	Block     string `json:"block"`
	Closed    int    `json:"tunnels_closed"`
	StillOpen int    `json:"tunnels_still_open"`
	Error     string `json:"error"`
}

func logLines(t *testing.T, log *syncBuffer) []logged {
	t.Helper()
	var lines []logged
	for _, raw := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var line logged
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("the guard logged %q, which is no JSON line: %v", raw, err)
		}
		lines = append(lines, line)
	}
	return lines
}

func applied(t *testing.T, log *syncBuffer, version string) logged {
	t.Helper()
	for _, line := range logLines(t, log) {
		if line.Msg == "egress guard applied a set" && line.Version == version {
			return line
		}
	}
	t.Fatalf("the guard logged %q; want a line saying it applied the set %s", log.String(), version)
	return logged{}
}

func TestApply_ClosesOnTheNextAppliedSetATunnelWhoseCloseFailedCountingItOpenUntilThen(t *testing.T) {
	for name, second := range map[string]error{
		"the second close succeeds":                    nil,
		"the second close finds the connection closed": fmt.Errorf("close tcp: %w", net.ErrClosed),
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			r := newRig(t, onDial(func(conn net.Conn) net.Conn { return &refusesFirstClose{Conn: conn, second: second} }))
			r.apply(t, twoBlocks(c))
			old := r.vendors["203.0.113.11:443"]
			client := tls.Client(r.open(t, c, "old.example.net:443"), &tls.Config{ServerName: "old.example.net", RootCAs: old.roots, MinVersion: tls.VersionTLS12})
			if err := client.Handshake(); err != nil {
				t.Fatalf("TLS through the tunnel to old.example.net: %v", err)
			}
			trimmed := job(c, "trimmed", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
			again := job(c, "trimmed again", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})

			r.apply(t, trimmed)
			r.apply(t, again)

			first, next := applied(t, r.log, trimmed.Version), applied(t, r.log, again.Version)
			if first.Closed != 0 || first.StillOpen != 1 || next.Closed != 1 || next.StillOpen != 0 {
				t.Fatalf("the guard logged closed %d and still open %d, then closed %d and still open %d; want 0 and 1, then 1 and 0",
					first.Closed, first.StillOpen, next.Closed, next.StillOpen)
			}
			old.carriedIn(t)
		})
	}
}

func TestApply_NarrowsTheHeldSetToASetWhoseKeySetItRefusesKeepingTheHeldKeys(t *testing.T) {
	c, r := newCluster(t), newRig(t)
	r.apply(t, twoBlocks(c))
	old := r.vendors["203.0.113.11:443"]
	client := tls.Client(r.open(t, c, "old.example.net:443"), &tls.Config{ServerName: "old.example.net", RootCAs: old.roots, MinVersion: tls.VersionTLS12})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS through the tunnel to old.example.net: %v", err)
	}
	broken := job(c, "broken keys", guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com", "added.example.com")})
	broken.Keys = json.RawMessage(`{"keys":[{"kty":"RSA","kid":"k"}]}`)

	if err := r.guard.Apply(broken); err == nil || !strings.Contains(err.Error(), broken.Version) {
		t.Fatalf("applying a set whose key set fails its check returned %v; want an error naming its version %s", err, broken.Version)
	}

	old.carriedIn(t)
	for _, target := range []string{"old.example.net:443", "added.example.com:443"} {
		if resp, _ := r.ask(t, http.MethodConnect, target, c.bearerA(t)); resp.StatusCode != http.StatusProxyAuthRequired {
			t.Fatalf("CONNECT %s answered %s after a refused set that does not admit it beside the held set; want 407", target, resp.Status)
		}
	}
	r.open(t, c, "api.example.com:443")
}

func TestApply_LogsABlockWithHostsAndNoAccountOncePerAppliedSet(t *testing.T) {
	c, r := newCluster(t), newRig(t)
	versions := []string{job(c, "first").Version, job(c, "second").Version}

	for _, version := range []string{"first", "second"} {
		r.apply(t, job(c, version, guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")},
			guard.Block{Block: "unbound-block", Hosts: hosts("other.example.org")}, guard.Block{Block: "hostless-block"}))
	}

	named := map[string]int{}
	for _, line := range logLines(t, r.log) {
		if line.Block == "unbound-block" || line.Block == "hostless-block" {
			named[line.Block+" "+line.Version]++
		}
	}
	want := map[string]int{"unbound-block " + versions[0]: 1, "unbound-block " + versions[1]: 1}
	if fmt.Sprint(named) != fmt.Sprint(want) {
		t.Fatalf("the guard logged lines naming %v; want one line naming unbound-block for each set and none naming hostless-block", named)
	}
}

func TestApply_AdmitsACopyOfAnOrgOwnedBlockToItsHostAndNoOtherBlocksHost(t *testing.T) {
	const owned = "@some-owner/some-block"
	c, r := newCluster(t), newRig(t)
	vendor := r.vendors["203.0.113.10:443"]

	r.apply(t, job(c, "owned", guard.Block{Block: owned, Subject: subjectA, Hosts: hosts("api.example.com")},
		guard.Block{Block: "second-block", Subject: subjectB, Hosts: hosts("other.example.org")}))

	client := tls.Client(r.open(t, c, "api.example.com:443"), &tls.Config{ServerName: "api.example.com", RootCAs: vendor.roots, MinVersion: tls.VersionTLS12})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS through the tunnel the copy of %s opened to api.example.com: %v", owned, err)
	}
	if resp, _ := r.ask(t, http.MethodConnect, "other.example.org:443", c.bearerA(t)); resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("CONNECT other.example.org:443 as the copy of %s answered %s; want 407, since only second-block reaches it", owned, resp.Status)
	}
	for _, line := range logLines(t, r.log) {
		if line.Msg == "egress guard dropped an entry of the set" && line.Block == owned {
			t.Fatalf("the guard logged %+v; want no entry of %s dropped", line, owned)
		}
	}
}

func TestApply_DropsAndLogsEachEntryNoCopyCouldUse(t *testing.T) {
	c := newCluster(t)
	type row = struct {
		name, want string
		edit       func(j *guard.Job)
	}
	entry := func(block, subject, host string) func(j *guard.Job) {
		return func(j *guard.Job) {
			j.Blocks = append(j.Blocks, guard.Block{Block: block, Subject: subject, Hosts: hosts(host)})
		}
	}
	cases := []row{
		{"a last label starting with a digit", noExactHost, func(j *guard.Job) { j.Blocks[0].Hosts = append(hosts("example.1a"), j.Blocks[0].Hosts...) }},
		{"the pattern *.example.com", noExactHost, entry("first-block", subjectA, "*.example.com")},
		{"a block id with an uppercase letter and an underscore", notABlockID, entry("Second_Block", subjectB, "other.example.org")},
		{"an org-owned block id whose owner has an uppercase letter", notABlockID, entry("@Some-Owner/some-block", subjectB, "other.example.org")},
		{"an org-owned block id with a second slash", notABlockID, entry("@some-owner/some/block", subjectB, "other.example.org")},
		{"an org-owned block id with no name after its owner", notABlockID, entry("@some-owner/", subjectB, "other.example.org")},
		{"an account two blocks name", "named by more than one block", entry("second-block", subjectA, "other.example.org")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			j := job(c, tc.name, guard.Block{Block: "first-block", Subject: subjectA, Hosts: hosts("api.example.com")})
			tc.edit(&j)

			r.apply(t, j)

			if logged := r.log.String(); !strings.Contains(logged, "dropped an entry of the set") || !strings.Contains(logged, tc.want) {
				t.Fatalf("applying the set logged %q; want an entry dropped since %q", logged, tc.want)
			}
			if tc.want == noExactHost {
				r.open(t, c, "api.example.com:443")
			}
		})
	}
}

func TestNew_RefusesToStartWithAProxyInItsEnvironment(t *testing.T) {
	for _, setting := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Run(setting, func(t *testing.T) {
			t.Setenv("HTTPS_PROXY", "")
			t.Setenv("https_proxy", "")
			t.Setenv(setting, "http://proxy.example.com:3128")

			if _, err := guard.New(guard.Options{Log: io.Discard}); err == nil || !strings.Contains(err.Error(), setting) {
				t.Fatalf("guard.New = %v; want it refused, naming %s", err, setting)
			}
		})
	}
}

func TestGuard_LogsGoproxysWarningAboutAClosedTunnelAsJSONAndNothingOnTheErrorOutput(t *testing.T) {
	stderr := captureStderr(t)
	c, r := newCluster(t), newRig(t)
	r.apply(t, twoBlocks(c))

	_ = tls.Client(r.open(t, c, "api.example.com:443"), &tls.Config{ServerName: "other.example.org", MinVersion: tls.VersionTLS12}).Handshake()

	logged, errorOutput := awaitEither(t, "Error copying to client", r.log, stderr)
	if errorOutput != "" || !strings.Contains(logged, `"source":"goproxy"`) {
		t.Fatalf("the error output holds %q; want every line in the guard's JSON log", errorOutput)
	}
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		// Every token is a JWT, whose header starts eyJ once encoded.
		if !json.Valid([]byte(line)) || strings.Contains(line, "eyJ") {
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
