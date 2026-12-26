package kittest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

const (
	egressDialTimeout = 5 * time.Second
	// egressCertLifetime outlasts any test run, and a certificate starts an hour back so a skewed clock still trusts it.
	egressCertLifetime = 24 * time.Hour
	egressCertBackdate = time.Hour
)

// EgressTunnel is one tunnel a client asked an EgressRecorder for: the host:port it named and the Proxy-Authorization it carried.
type EgressTunnel struct {
	Target             string
	ProxyAuthorization string
}

// EgressRecorder is a CONNECT proxy that records every tunnel asked of it, then answers the tunnel as the host it names,
// with a certificate EgressTransport trusts, by relaying each request in it to the plain HTTP address its answer
// function gives at that moment.
type EgressRecorder struct {
	listener net.Listener
	server   *http.Server
	upstream *http.Transport
	answer   func(target string) (string, error)

	mu      sync.Mutex
	tunnels []EgressTunnel
	open    map[net.Conn]struct{}
}

// StartEgressRecorder serves a recorder on a loopback port, and a nil answer refuses every tunnel once it is recorded.
func StartEgressRecorder(answer func(target string) (string, error)) (*EgressRecorder, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listening on a loopback port for the egress recorder: %w", err)
	}
	r := &EgressRecorder{
		listener: listener,
		upstream: &http.Transport{DialContext: (&net.Dialer{Timeout: egressDialTimeout}).DialContext},
		answer:   answer,
		open:     map[net.Conn]struct{}{},
	}
	r.server = &http.Server{Handler: r, ReadHeaderTimeout: egressDialTimeout}
	go func() { _ = r.server.Serve(listener) }()
	return r, nil
}

// Address is the recorder's host:port, the form the egress guard's setting takes.
func (r *EgressRecorder) Address() string { return r.listener.Addr().String() }

// ProxyURL is the recorder's address as HTTPS_PROXY takes it.
func (r *EgressRecorder) ProxyURL() string { return "http://" + r.Address() }

// Close stops the recorder and ends every tunnel it still holds open.
func (r *EgressRecorder) Close() error {
	err := r.server.Close()
	r.mu.Lock()
	for conn := range r.open {
		_ = conn.Close()
	}
	r.open = nil
	r.mu.Unlock()
	r.upstream.CloseIdleConnections()
	return err
}

// Tunnels lists every tunnel asked of the recorder, in the order asked.
func (r *EgressRecorder) Tunnels() []EgressTunnel {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.tunnels)
}

// Targets lists each host:port the tunnels named once, sorted.
func (r *EgressRecorder) Targets() []string {
	var targets []string
	for _, tunnel := range r.Tunnels() {
		targets = append(targets, tunnel.Target)
	}
	slices.Sort(targets)
	return slices.Compact(targets)
}

func (r *EgressRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodConnect {
		http.Error(w, "the egress recorder carries CONNECT alone, as HTTPS_PROXY sends it", http.StatusMethodNotAllowed)
		return
	}
	target := strings.ToLower(req.Host)
	r.mu.Lock()
	r.tunnels = append(r.tunnels, EgressTunnel{Target: target, ProxyAuthorization: req.Header.Get("Proxy-Authorization")})
	r.mu.Unlock()
	if err := r.reachAnswer(target); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	if !r.track(client) {
		return
	}
	defer r.untrack(client)
	if _, err := io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		return
	}
	host, _, _ := net.SplitHostPort(target)
	r.relayEach(tls.Server(readerConn{Conn: client, reader: buffered.Reader}, answeringAs(host)), target)
}

// reachAnswer refuses a tunnel no test server can answer, so the client sees the failure a dead host would give.
func (r *EgressRecorder) reachAnswer(target string) error {
	if r.answer == nil {
		return fmt.Errorf("the egress recorder answers no tunnel, so %s is refused once recorded", target)
	}
	addr, err := r.answer(target)
	if err != nil {
		return fmt.Errorf("no test server answers for %s: %w", target, err)
	}
	conn, err := net.DialTimeout("tcp", addr, egressDialTimeout)
	if err != nil {
		return fmt.Errorf("the test server at %s answering for %s cannot be reached: %w", addr, target, err)
	}
	return conn.Close()
}

// relayEach asks who answers for each request the tunnel carries, so a test that swaps its server over a kept tunnel reaches the new one.
func (r *EgressRecorder) relayEach(conn net.Conn, target string) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		resp, err := r.relayOne(req, target)
		if err != nil {
			return
		}
		err = resp.Write(conn)
		_ = resp.Body.Close()
		if err != nil || req.Close || resp.Close {
			return
		}
	}
}

func (r *EgressRecorder) relayOne(req *http.Request, target string) (*http.Response, error) {
	addr, err := r.answer(target)
	if err != nil {
		return nil, err
	}
	req.URL.Scheme, req.URL.Host, req.RequestURI = "http", addr, ""
	return r.upstream.RoundTrip(req)
}

// track reports false, closing conn, once the recorder is closed, since Close ends only the tunnels already tracked.
func (r *EgressRecorder) track(conn net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open == nil {
		_ = conn.Close()
		return false
	}
	r.open[conn] = struct{}{}
	return true
}

func (r *EgressRecorder) untrack(conn net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.open, conn)
}

// readerConn reads through the buffer the hijack hands back, which may already hold the client's first bytes.
type readerConn struct {
	net.Conn
	reader io.Reader
}

func (c readerConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func answeringAs(host string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return recorderAuthority.certificateFor(host)
		},
	}
}

// EgressTransport is Go's default transport, whose https calls follow HTTPS_PROXY, trusting the certificates an
// EgressRecorder answers with and no others, so a test never reaches a real host.
func EgressTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: recorderAuthority.roots()}
	return transport
}

// recorderAuthority is made once per test process, since every recorder in it answers to the one HTTPS_PROXY.
var recorderAuthority = &authority{leaves: map[string]*tls.Certificate{}}

type authority struct {
	once sync.Once
	err  error
	cert *x509.Certificate
	key  *ecdsa.PrivateKey

	mu     sync.Mutex
	leaves map[string]*tls.Certificate
}

func (a *authority) ready() error {
	a.once.Do(func() { a.cert, a.key, a.err = newAuthority(time.Now()) })
	return a.err
}

// roots is empty when the authority could not be made, so every answered tunnel then fails its handshake.
func (a *authority) roots() *x509.CertPool {
	pool := x509.NewCertPool()
	if a.ready() == nil {
		pool.AddCert(a.cert)
	}
	return pool
}

func newAuthority(now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("making the egress recorder's authority key: %w", err)
	}
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "kittest egress recorder"},
		NotBefore:             now.Add(-egressCertBackdate),
		NotAfter:              now.Add(egressCertLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("signing the egress recorder's authority certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	return cert, key, err
}

func (a *authority) certificateFor(host string) (*tls.Certificate, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if leaf, ok := a.leaves[host]; ok {
		return leaf, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("making the key answering for %s: %w", host, err)
	}
	template := &x509.Certificate{
		Subject:     pkix.Name{CommonName: host},
		DNSNames:    []string{host},
		NotBefore:   a.cert.NotBefore,
		NotAfter:    a.cert.NotAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, fmt.Errorf("signing the certificate answering for %s: %w", host, err)
	}
	leaf := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	a.leaves[host] = leaf
	return leaf, nil
}

// ReachesCheck is what CheckReaches found: each recorded host:port no spec.reaches entry admits, and each entry no
// recorded host fills.
type ReachesCheck struct {
	Unlisted  []string
	Unreached []string
}

// CheckReaches holds each host:port in targets against the spec.reaches entries of manifest.
func CheckReaches(manifest []byte, targets []string) (ReachesCheck, error) {
	parsed, err := contract.ParseManifest(manifest)
	if err != nil {
		return ReachesCheck{}, fmt.Errorf("reading the manifest's spec.reaches: %w", err)
	}
	entries := parsed.Block.Spec.Reaches
	templates := make([]contract.ReachTemplate, len(entries))
	for i, entry := range entries {
		if templates[i], err = contract.ParseReachTemplate(entry); err != nil {
			return ReachesCheck{}, fmt.Errorf("spec.reaches[%d]: %w", i, err)
		}
	}
	var check ReachesCheck
	reached := make([]bool, len(entries))
	for _, target := range targets {
		if !admitAll(templates, target, reached) {
			check.Unlisted = append(check.Unlisted, target)
		}
	}
	for i, entry := range entries {
		if !reached[i] {
			check.Unreached = append(check.Unreached, entry)
		}
	}
	return check, nil
}

func admitAll(templates []contract.ReachTemplate, target string, reached []bool) bool {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return false
	}
	admitted := false
	for i, template := range templates {
		if template.Admits(host, port) {
			reached[i], admitted = true, true
		}
	}
	return admitted
}

// RunRecordingEgress runs the tests through an EgressRecorder and fails the run for each host spec.reaches lacks, and after a whole passing run for each entry no test reached, which a shard of a split run reports for the shards to be judged joined.
func RunRecordingEgress(m *testing.M, manifest []byte, answer func(target string) (string, error)) int {
	reportFolder, err := takeReachesReportFolder()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
		return 1
	}
	recorder, err := StartEgressRecorder(answer)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
		return 1
	}
	defer func() { _ = recorder.Close() }()
	if err := routeHTTPSThrough(recorder.ProxyURL()); err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
		return 1
	}
	code := m.Run()
	check, err := CheckReaches(manifest, recorder.Targets())
	if err != nil {
		fmt.Fprintln(os.Stderr, reachesFailure(err.Error()))
		return 1
	}
	problems := unlistedProblems(check)
	if code == 0 && wholeRun() {
		problems = append(problems, unreachedProblems(check)...)
	}
	for _, problem := range problems {
		fmt.Fprintln(os.Stderr, reachesFailure(problem))
	}
	if reportFolder != "" {
		if err := writeReachesReport(reportFolder, check, code); err != nil {
			fmt.Fprintln(os.Stderr, reachesFailure(err.Error()))
			return 1
		}
	}
	if len(problems) > 0 && code == 0 {
		return 1
	}
	return code
}

func routeHTTPSThrough(proxyURL string) error {
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("clearing %s: %w", name, err)
		}
	}
	if err := os.Setenv("HTTPS_PROXY", proxyURL); err != nil {
		return fmt.Errorf("pointing HTTPS_PROXY at the egress recorder: %w", err)
	}
	return nil
}

func reachesFailure(problem string) string { return "FAIL: spec.reaches check: " + problem }

func unlistedProblems(check ReachesCheck) []string {
	var problems []string
	for _, target := range check.Unlisted {
		problems = append(problems, fmt.Sprintf("the tests called %s, which no spec.reaches entry admits; list the host", target))
	}
	return problems
}

func unreachedProblems(check ReachesCheck) []string {
	var problems []string
	for _, entry := range check.Unreached {
		problems = append(problems, fmt.Sprintf("spec.reaches lists %q, which no test called; remove it, or test the call that needs it", entry))
	}
	return problems
}

// wholeRun reports whether every test ran, since a filtered or short run leaves calls out that the block still makes.
func wholeRun() bool { return !flagSet("test.run") && everyTestAskedForRan() }

// everyTestAskedForRan leaves -run out, since that is how a shard is handed its share.
func everyTestAskedForRan() bool {
	return !flagSet("test.skip") && !flagSet("test.list") && !testing.Short()
}

func flagSet(name string) bool {
	f := flag.Lookup(name)
	return f != nil && f.Value.String() != ""
}
