// The sender a server block renders spends its enrolment token once and posts signed reports to a fake platform.
package reportsender_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/helpers/reportsender"
)

const (
	subscription   = "sub_server0123456789"
	enrolmentToken = "enrolment-token-sentinel-for-the-sender"
	reportToken    = "abababababababababababababababababababababababababababababababab"
	readyCheck     = `printf '{"ready": true, "services": 2}'`
	// retryOnTheNextRun is EX_TEMPFAIL, the status of a run that leaves the enrolment to the timer's next run.
	retryOnTheNextRun = 75
	stoppedForGood    = 1
	stoppedFile       = "enrolment-stopped"
	notBeforeFile     = "enrolment-not-before"
	enrolmentRoute    = "/v1/cluster-enrolments"
)

type answer struct {
	status     int
	retryAfter string
	location   string
	hangUp     bool
}

type request struct {
	at     time.Time
	method string
	header http.Header
	body   []byte
}

// fakePlatform answers enrolments in the order given, repeating the last, stores every report it is sent, and records any other request as stray.
type fakePlatform struct {
	*httptest.Server
	mu         sync.Mutex
	answers    []answer
	enrolments []request
	reports    []request
	strays     []request
}

func newFakePlatform(t *testing.T, answers ...answer) *fakePlatform {
	t.Helper()
	p := &fakePlatform{answers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+enrolmentRoute, p.enrol)
	mux.HandleFunc("POST /v1/cluster-reports", p.report)
	mux.HandleFunc("/", p.stray)
	p.Server = httptest.NewTLSServer(mux)
	t.Cleanup(p.Close)
	return p
}

func record(r *http.Request) request {
	body, _ := io.ReadAll(r.Body)
	return request{at: time.Now(), method: r.Method, header: r.Header.Clone(), body: body}
}

func (p *fakePlatform) enrol(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.enrolments = append(p.enrolments, record(r))
	next := p.answers[min(len(p.enrolments), len(p.answers))-1]
	if next.hangUp {
		hangUp(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if next.retryAfter != "" {
		w.Header().Set("Retry-After", next.retryAfter)
	}
	if next.location != "" {
		w.Header().Set("Location", next.location)
	}
	w.WriteHeader(next.status)
	if next.status == http.StatusOK {
		_ = json.NewEncoder(w).Encode(map[string]string{"reportToken": reportToken})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "enrolment refused"})
}

// hangUp closes the connection without an answer, as a platform that is restarting does.
func hangUp(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		panic(err)
	}
	_ = conn.Close()
}

func (p *fakePlatform) report(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+reportToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	p.reports = append(p.reports, record(r))
	w.WriteHeader(http.StatusNoContent)
}

func (p *fakePlatform) stray(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.strays = append(p.strays, record(r))
	w.WriteHeader(http.StatusNotFound)
}

func (p *fakePlatform) seen() (enrolments, reports []request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.enrolments), slices.Clone(p.reports)
}

func (p *fakePlatform) everyRequest() []request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Concat(p.enrolments, p.reports, p.strays)
}

// server is a rendered sender written under a root of its own, as cloud-init writes it on a server.
type server struct {
	root     string
	files    map[string]reportsender.File
	platform *fakePlatform
}

func requestFor(p *fakePlatform) context.Context {
	return events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: subscription,
		Callback: &events.Callback{URL: p.URL + "/v1/webhooks/operator-events", Token: "callback-token"}})
}

func render(t *testing.T, p *fakePlatform, sender reportsender.Sender) server {
	t.Helper()
	files, err := sender.Render(requestFor(p))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	s := server{root: t.TempDir(), files: map[string]reportsender.File{}, platform: p}
	for _, f := range files {
		s.files[f.Path] = f
		path := s.path(f.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f.Content), f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func senderWith(check string) reportsender.Sender {
	return reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: check}
}

func (s server) path(onServer string) string {
	return filepath.Join(s.root, onServer)
}

// setConfig changes one member of the config the server holds, as a test that cannot wait a whole minute needs.
func (s server) setConfig(t *testing.T, name string, value any) {
	t.Helper()
	path := s.path(reportsender.ConfigFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatalf("the rendered config %s is not a JSON object: %v", raw, err)
	}
	config[name] = value
	raw, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// configSeconds reads a whole number of seconds from the config the server holds.
func (s server) configSeconds(t *testing.T, name string) time.Duration {
	t.Helper()
	raw, err := os.ReadFile(s.path(reportsender.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatalf("the rendered config %s is not a JSON object: %v", raw, err)
	}
	n, ok := config[name].(float64)
	if !ok || n <= 0 {
		t.Fatalf("the rendered config holds %s as %v, want a positive number of seconds", name, config[name])
	}
	return time.Duration(n) * time.Second
}

// run starts the sender as its rendered service unit's ExecStart does, trusting only the fake platform's certificate.
func (s server) run(t *testing.T) (string, error) {
	t.Helper()
	return s.runTrusting(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.platform.Certificate().Raw}))
}

// runTrusting starts the sender trusting only the PEM certificates given.
func (s server) runTrusting(t *testing.T, trusted []byte) (string, error) {
	t.Helper()
	for _, tool := range []string{"python3", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the sender needs %s on PATH, as a cloud-init server has it: %v", tool, err)
		}
	}
	argv := strings.Fields(unitSettings(t, s.unit(t, ".service"))["Service.ExecStart"])
	if len(argv) < 2 {
		t.Fatalf("the service unit's ExecStart %q names no program and script", argv)
	}
	for i, arg := range argv[1:] {
		if strings.HasPrefix(arg, "/") {
			argv[i+1] = s.path(arg)
		}
	}
	certFile := filepath.Join(t.TempDir(), "trusted.pem")
	if err := os.WriteFile(certFile, trusted, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Base(argv[0]), argv[1:]...)
	cmd.Env = append(os.Environ(), "REPORT_SENDER_ROOT="+s.root, "SSL_CERT_FILE="+certFile)
	var stderr strings.Builder
	cmd.Stderr = &stderr

	err := cmd.Run()

	return stderr.String(), err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	return -1
}

// untrustedCertificate is a fresh self-signed certificate for the loopback address, which no fake platform serves.
func untrustedCertificate(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "not the platform"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func (s server) unit(t *testing.T, suffix string) string {
	t.Helper()
	for path, f := range s.files {
		if strings.HasPrefix(path, "/etc/systemd/system/") && strings.HasSuffix(path, suffix) {
			return f.Content
		}
	}
	t.Fatalf("Render wrote no systemd unit ending in %s", suffix)
	return ""
}

// unitSettings reads a systemd unit's settings keyed by section and name, as "Timer.OnUnitActiveSec".
func unitSettings(t *testing.T, unit string) map[string]string {
	t.Helper()
	settings := map[string]string{}
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(unit))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]")
			continue
		}
		if name, value, found := strings.Cut(line, "="); found {
			settings[section+"."+name] = value
		}
	}
	return settings
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", path, err)
	}
	return err == nil
}

// alive reports whether a process runs, counting a zombie as ended.
func alive(t *testing.T, pid int) bool {
	t.Helper()
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatalf("read the state of process %d: %v", pid, err)
	}
	_, rest, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(rest, "Z") && !strings.HasPrefix(rest, "X")
}

type report struct {
	MadeAt string          `json:"madeAt"`
	JWKS   json.RawMessage `json:"jwks"`
	State  map[string]any  `json:"state"`
	Checks struct {
		Contract string   `json:"contract"`
		Names    []string `json:"names"`
	} `json:"checks"`
}

func decodeReport(t *testing.T, r request) report {
	t.Helper()
	var got report
	if err := json.Unmarshal(r.body, &got); err != nil {
		t.Fatalf("the report %s is not a JSON object: %v", r.body, err)
	}
	return got
}

func TestSender_SpendsTheEnrolmentTokenOnceAndReportsWithTheReportToken(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	first, err1 := s.run(t)
	second, err2 := s.run(t)

	if err1 != nil || err2 != nil {
		t.Fatalf("the sender failed (%v, %v):\n%s\n%s", err1, err2, first, second)
	}
	enrolments, reports := p.seen()
	if len(enrolments) != 1 {
		t.Fatalf("two runs sent %d enrolments, want 1", len(enrolments))
	}
	if got := enrolments[0].header.Get("Authorization"); got != "Bearer "+enrolmentToken {
		t.Errorf("the enrolment carried Authorization %q, want the enrolment token as its bearer", got)
	}
	var body struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	if err := json.Unmarshal(enrolments[0].body, &body); err != nil || body.SubscriptionID != subscription {
		t.Errorf("the enrolment body %s (%v) does not name subscriptionId %s", enrolments[0].body, err, subscription)
	}
	if len(reports) != 2 {
		t.Fatalf("two runs posted %d reports, want 2", len(reports))
	}
	for _, out := range []string{first, second} {
		if strings.Contains(out, enrolmentToken) || strings.Contains(out, reportToken) {
			t.Errorf("the sender logged a token:\n%s", out)
		}
	}
}

func TestSender_KeepsTheReportTokenAndKeyRootOnlyAndRemovesTheEnrolmentToken(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	out, err := s.run(t)

	if err != nil {
		t.Fatalf("the sender failed (%v):\n%s", err, out)
	}
	kept, err := os.ReadFile(s.path(reportsender.ReportTokenFile))
	if err != nil || strings.TrimSpace(string(kept)) != reportToken {
		t.Errorf("the report token file holds %q (%v), want the token the platform answered", kept, err)
	}
	for _, path := range []string{reportsender.ReportTokenFile, reportsender.KeyFile} {
		if got := mode(t, s.path(path)); got != 0o600 {
			t.Errorf("%s has mode %o, want 600", path, got)
		}
	}
	if got := mode(t, s.path(reportsender.StateDir)); got != 0o700 {
		t.Errorf("%s has mode %o, want 700", reportsender.StateDir, got)
	}
	if _, err := os.Stat(s.path(reportsender.EnrolmentTokenFile)); !os.IsNotExist(err) {
		t.Errorf("the enrolment token file is still there after the spend (%v), want it removed", err)
	}
}

// Each case is a run whose one enrolment the platform answers with something time may change, followed by a run it admits.
func TestSender_EndsTheRunOnARetryableAnswerAndEnrolsOnALaterRun(t *testing.T) {
	cases := []struct {
		name   string
		answer answer
		logs   string
	}{
		{"a 401 from a platform that does not admit the server yet", answer{status: http.StatusUnauthorized}, "answered 401"},
		{"a 429 with no Retry-After", answer{status: http.StatusTooManyRequests}, "answered 429"},
		{"a 503 with no Retry-After", answer{status: http.StatusServiceUnavailable}, "answered 503"},
		{"a 503 whose Retry-After is not a time", answer{status: http.StatusServiceUnavailable, retryAfter: "soon"}, "answered 503"},
		{"a 500 with no Retry-After", answer{status: http.StatusInternalServerError}, "answered 500"},
		{"a connection closed with no answer", answer{hangUp: true}, "not reached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newFakePlatform(t, tc.answer, answer{status: http.StatusOK})
			s := render(t, p, senderWith(readyCheck))

			first, err1 := s.run(t)
			enrolmentsAfterFirst, reportsAfterFirst := p.seen()
			if exists(t, s.path(filepath.Join(reportsender.StateDir, notBeforeFile))) {
				t.Errorf("after %s the sender set a time before which it calls no more, want none", tc.name)
			}
			second, err2 := s.run(t)

			if got := exitCode(err1); got != retryOnTheNextRun {
				t.Errorf("after %s the run exited %d (%v), want %d:\n%s", tc.name, got, err1, retryOnTheNextRun, first)
			}
			if len(enrolmentsAfterFirst) != 1 || len(reportsAfterFirst) != 0 {
				t.Errorf("after %s the run sent %d enrolments and %d reports, want 1 and 0", tc.name, len(enrolmentsAfterFirst), len(reportsAfterFirst))
			}
			if !strings.Contains(first, tc.logs) || !strings.Contains(first, "next run") {
				t.Errorf("after %s the run logged %q, want a line holding %q that says the next run asks again", tc.name, first, tc.logs)
			}
			if err2 != nil {
				t.Fatalf("the run after the platform admitted the server failed (%v):\n%s", err2, second)
			}
			enrolments, reports := p.seen()
			if len(enrolments) != 2 || len(reports) != 1 {
				t.Errorf("the two runs sent %d enrolments and %d reports, want 2 and 1", len(enrolments), len(reports))
			}
			if exists(t, s.path(filepath.Join(reportsender.StateDir, stoppedFile))) {
				t.Errorf("after %s the sender recorded that it stopped for good, want nothing recorded", tc.name)
			}
			if strings.Contains(first+second, enrolmentToken) {
				t.Errorf("the sender logged the enrolment token:\n%s\n%s", first, second)
			}
		})
	}
}

// Each case is a refusal asking for a wait, a run that comes before the wait is over, and a run after it.
func TestSender_CallsNoMoreBeforeTheRetryAfterOfA429OrA503EndsAndCallsOnceItHas(t *testing.T) {
	const twoMinutes = 2 * time.Minute
	cases := []struct {
		name       string
		status     int
		retryAfter func() string
		wait       func(t *testing.T, s server) time.Duration
	}{
		{"a 429 asking for 120 seconds", http.StatusTooManyRequests,
			func() string { return "120" }, func(*testing.T, server) time.Duration { return twoMinutes }},
		{"a 503 asking for a time two minutes ahead", http.StatusServiceUnavailable,
			func() string { return time.Now().Add(twoMinutes).UTC().Format(http.TimeFormat) }, func(*testing.T, server) time.Duration { return twoMinutes }},
		{"a 503 asking for a day, past the longest wait", http.StatusServiceUnavailable,
			func() string { return "86400" }, func(t *testing.T, s server) time.Duration { return s.configSeconds(t, "longestRetryAfterSeconds") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newFakePlatform(t, answer{status: tc.status, retryAfter: tc.retryAfter()}, answer{status: http.StatusOK})
			s := render(t, p, senderWith(readyCheck))
			notBefore := s.path(filepath.Join(reportsender.StateDir, notBeforeFile))

			started := time.Now()
			first, err1 := s.run(t)
			ended := time.Now()

			if got := exitCode(err1); got != retryOnTheNextRun {
				t.Fatalf("after %s the run exited %d (%v), want %d:\n%s", tc.name, got, err1, retryOnTheNextRun, first)
			}
			if !exists(t, notBefore) {
				t.Fatalf("after %s the sender set no time before which it calls no more, want %s in its state directory:\n%s", tc.name, notBeforeFile, first)
			}
			if got := mode(t, notBefore); got != 0o600 {
				t.Errorf("the time before which the sender calls no more has mode %o, want 600", got)
			}
			raw, err := os.ReadFile(notBefore)
			if err != nil {
				t.Fatal(err)
			}
			held := strings.TrimSpace(string(raw))
			at, err := time.Parse(time.RFC3339, held)
			if err != nil {
				t.Fatalf("the sender holds %q as the time before which it calls no more, want an RFC 3339 time: %v", held, err)
			}
			wait := tc.wait(t, s)
			if earliest, latest := started.Add(wait-2*time.Second), ended.Add(wait+2*time.Second); at.Before(earliest) || at.After(latest) {
				t.Errorf("after %s the sender calls again from %s, want between %s and %s", tc.name, at, earliest, latest)
			}

			second, err2 := s.run(t)
			if got := exitCode(err2); got != retryOnTheNextRun {
				t.Errorf("a run before %s exited %d (%v), want %d:\n%s", held, got, err2, retryOnTheNextRun, second)
			}
			if enrolments, _ := p.seen(); len(enrolments) != 1 {
				t.Errorf("a run before %s made %d enrolments in all, want the first run's 1 alone", held, len(enrolments))
			}
			if !strings.Contains(second, held) {
				t.Errorf("a run before the wait ended logged %q, want a line naming %s", second, held)
			}

			past := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
			if err := os.WriteFile(notBefore, []byte(past+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			third, err3 := s.run(t)
			if err3 != nil {
				t.Fatalf("the run after the wait ended failed (%v):\n%s", err3, third)
			}
			enrolments, reports := p.seen()
			if len(enrolments) != 2 || len(reports) != 1 {
				t.Errorf("the three runs sent %d enrolments and %d reports, want 2 and 1", len(enrolments), len(reports))
			}
			if exists(t, notBefore) {
				t.Errorf("the run after the wait ended left %s in place, want it removed", notBeforeFile)
			}
		})
	}
}

func TestSender_StopsForGoodOnAnyOther4xx(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusConflict, http.StatusRequestEntityTooLarge} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			p := newFakePlatform(t, answer{status: status}, answer{status: http.StatusOK})
			s := render(t, p, senderWith(readyCheck))

			first, err1 := s.run(t)
			second, err2 := s.run(t)

			enrolments, reports := p.seen()
			if exitCode(err1) != stoppedForGood || exitCode(err2) != stoppedForGood {
				t.Errorf("after a %d the runs exited %d and %d (%v, %v), want %d on both", status, exitCode(err1), exitCode(err2), err1, err2, stoppedForGood)
			}
			if len(enrolments) != 1 || len(reports) != 0 {
				t.Errorf("after a %d two runs sent %d enrolments and %d reports, want 1 and 0", status, len(enrolments), len(reports))
			}
			for _, out := range []string{first, second} {
				if !strings.Contains(out, "answered "+strconv.Itoa(status)) || !strings.Contains(out, "stops for good") {
					t.Errorf("the sender logged %q, want a line naming the %d and that it stops for good", out, status)
				}
			}
		})
	}
}

func TestSender_SendsNothingToAPlatformWhoseCertificateItDoesNotTrust(t *testing.T) {
	t.Parallel()
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	out, err := s.runTrusting(t, untrustedCertificate(t))

	if err == nil {
		t.Errorf("the run against a platform whose certificate it does not trust exited 0, want a failure:\n%s", out)
	}
	if got := p.everyRequest(); len(got) != 0 {
		t.Errorf("the platform received %d requests over a connection the sender should have refused, want none", len(got))
	}
}

func TestSender_FollowsNoRedirectSoItsBearerReachesNoOtherHost(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			elsewhere := newFakePlatform(t, answer{status: http.StatusOK})
			p := newFakePlatform(t, answer{status: status, location: elsewhere.URL + enrolmentRoute})
			s := render(t, p, senderWith(readyCheck))

			out, err := s.run(t)

			if err == nil {
				t.Errorf("the run whose enrolment was redirected exited 0, want a failure:\n%s", out)
			}
			for _, r := range elsewhere.everyRequest() {
				if got := r.header.Get("Authorization"); got != "" {
					t.Errorf("after a %d the other host received %s carrying Authorization %q, want no bearer there", status, r.method, got)
				}
			}
		})
	}
}

func TestSender_PostsAReportItsOwnKeySetVerifies(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))
	started := time.Now().Truncate(time.Second)

	out, err := s.run(t)

	if err != nil {
		t.Fatalf("the sender failed (%v):\n%s", err, out)
	}
	_, reports := p.seen()
	if len(reports) != 1 {
		t.Fatalf("the sender posted %d reports, want 1", len(reports))
	}
	posted := reports[0]
	got := decodeReport(t, posted)
	if err := reportproof.Verify(posted.header.Get(reportproof.Header), posted.body, got.JWKS, p.URL, time.Now()); err != nil {
		t.Errorf("Verify refused the report's %s: %v", reportproof.Header, err)
	}
	madeAt, err := time.Parse(time.RFC3339, got.MadeAt)
	if err != nil || madeAt.Before(started) || madeAt.After(posted.at) {
		t.Errorf("the report's madeAt %q (%v) is not a time between the run's start and the post", got.MadeAt, err)
	}
	if want := map[string]any{"ready": true, "services": float64(2)}; !reflect.DeepEqual(got.State, want) {
		t.Errorf("the report's state is %v, want what the readiness check printed, %v", got.State, want)
	}
	if got.Checks.Contract != "node-report/v1" || got.Checks.Names == nil || len(got.Checks.Names) != 0 {
		t.Errorf("the report's checks are %+v, want contract node-report/v1 naming no check", got.Checks)
	}
}

func TestSender_ReportsWhyTheStateIsUnreadableWhenTheCheckGivesNoObject(t *testing.T) {
	cases := []struct {
		name   string
		check  string
		reason string
	}{
		{"a check that fails", "echo starting; exit 3", "exited 3"},
		{"a check that prints no JSON", "echo ready", "printed no JSON"},
		{"a check that prints a list", "echo '[true]'", "not an object"},
		{"a check that prints more than the sender reads", `head -c 70000 /dev/zero | tr '\0' x`, "printed more than"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakePlatform(t, answer{status: http.StatusOK})
			s := render(t, p, senderWith(tc.check))

			out, err := s.run(t)

			if err != nil {
				t.Fatalf("the sender failed (%v):\n%s", err, out)
			}
			_, reports := p.seen()
			if len(reports) != 1 {
				t.Fatalf("the sender posted %d reports, want 1:\n%s", len(reports), out)
			}
			reason, _ := decodeReport(t, reports[0]).State["unreadable"].(string)
			if !strings.Contains(reason, tc.reason) {
				t.Errorf("for %s the report's state is %s, want an unreadable member holding %q", tc.name, reports[0].body, tc.reason)
			}
		})
	}
}

func TestSender_EndsTheCheckAndEveryProcessItStartedAtTheCheckTimeout(t *testing.T) {
	t.Parallel()
	p := newFakePlatform(t, answer{status: http.StatusOK})
	pidFile := filepath.Join(t.TempDir(), "background.pid")
	s := render(t, p, senderWith(`sleep 600 & echo $! > `+pidFile+`; printf '{"ready": true}'`))
	s.setConfig(t, "checkTimeoutSeconds", 1)

	out, err := s.run(t)

	raw, readErr := os.ReadFile(pidFile)
	pid, atoiErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if readErr != nil || atoiErr != nil {
		t.Fatalf("the check wrote no pid of its background process (%v, %v)", readErr, atoiErr)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err != nil {
		t.Fatalf("the sender failed (%v):\n%s", err, out)
	}
	if alive(t, pid) {
		t.Errorf("the check's background process %d still runs after the check timed out, want it ended", pid)
	}
	_, reports := p.seen()
	if len(reports) != 1 {
		t.Fatalf("the sender posted %d reports, want 1:\n%s", len(reports), out)
	}
	if reason, _ := decodeReport(t, reports[0]).State["unreadable"].(string); !strings.Contains(reason, "past 1 second") {
		t.Errorf("the report's state is %s, want an unreadable member saying the check's output was held past 1 second", reports[0].body)
	}
}

func TestRender_RunsTheSenderEveryReportIntervalOnceTheStartCommandEnablesItsTimer(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	timer := unitSettings(t, s.unit(t, ".timer"))

	every, err := time.ParseDuration(timer["Timer.OnUnitActiveSec"])
	if err != nil || every != reportsender.ReportInterval || reportsender.ReportInterval != 5*time.Minute {
		t.Errorf("the timer runs the sender every %q (%v), want ReportInterval, 5m0s", timer["Timer.OnUnitActiveSec"], err)
	}
	if timer["Install.WantedBy"] != "timers.target" {
		t.Errorf("the timer is wanted by %q, want timers.target", timer["Install.WantedBy"])
	}
	var timerName string
	for path := range s.files {
		if strings.HasSuffix(path, ".timer") {
			timerName = filepath.Base(path)
		}
	}
	if args := strings.Fields(reportsender.StartCommand); !slices.Contains(args, "enable") || !slices.Contains(args, timerName) {
		t.Errorf("StartCommand %q does not enable the rendered timer %s", reportsender.StartCommand, timerName)
	}
}

func TestRender_RefusesWhatTheSenderCannotRunWith(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	withCallback := func(url, sub string) context.Context {
		return events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: sub, Callback: &events.Callback{URL: url, Token: "t"}})
	}
	cases := []struct {
		name   string
		ctx    context.Context
		sender reportsender.Sender
	}{
		{"a request with no events callback", events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: subscription}), senderWith(readyCheck)},
		{"a platform that is not https", withCallback("http://api.test.local/v1/webhooks/operator-events", subscription), senderWith(readyCheck)},
		{"a request naming no subscription", withCallback(p.URL+"/v1/webhooks/operator-events", ""), senderWith(readyCheck)},
		{"no readiness check", requestFor(p), senderWith("")},
		{"an enrolment token holding a newline", requestFor(p), reportsender.Sender{EnrolmentToken: enrolmentToken + "\nX=1", ReadinessCheck: readyCheck}},
		{"no enrolment token", requestFor(p), reportsender.Sender{ReadinessCheck: readyCheck}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files, err := tc.sender.Render(tc.ctx)

			if err == nil {
				t.Fatalf("Render rendered %d files, want a refusal of %s", len(files), tc.name)
			}
			if strings.Contains(err.Error(), enrolmentToken) {
				t.Errorf("the refusal %q carries the enrolment token", err)
			}
		})
	}
}
