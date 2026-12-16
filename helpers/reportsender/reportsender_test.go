// The sender a server block renders enrols once, ends each run as a refusal says, guards its bearer and posts signed reports to a fake platform.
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
	"maps"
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
	"sync/atomic"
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
	status                                     int
	retryAfter, location, body, raw, reportRaw string
	hangUp                                     bool
	// retryAfterIn asks for a wait as the HTTP date that far past the answer, built when the fake answers as a real platform builds it.
	retryAfterIn time.Duration
}

type request struct {
	at     time.Time
	header http.Header
	body   []byte
}

// fakePlatform answers enrolments in the order given, repeating the last, and stores every report it is sent, answering it with the last answer's reportRaw if set.
type fakePlatform struct {
	*httptest.Server
	mu                  sync.Mutex
	answers             []answer
	enrolments, reports []request
}

func newFakePlatform(t *testing.T, answers ...answer) *fakePlatform {
	p := &fakePlatform{answers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+enrolmentRoute, p.enrol)
	mux.HandleFunc("POST /v1/cluster-reports", p.report)
	p.Server = httptest.NewTLSServer(mux)
	t.Cleanup(p.Close)
	return p
}

func record(r *http.Request) request {
	body, _ := io.ReadAll(r.Body)
	return request{at: time.Now(), header: r.Header.Clone(), body: body}
}

func (p *fakePlatform) enrol(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.enrolments = append(p.enrolments, record(r))
	next := p.answers[min(len(p.enrolments), len(p.answers))-1]
	if next.hangUp || next.raw != "" {
		answerRaw(w, next.raw)
		return
	}
	if next.retryAfterIn != 0 {
		next.retryAfter = time.Now().Add(next.retryAfterIn).UTC().Format(http.TimeFormat)
	}
	for name, value := range map[string]string{"Retry-After": next.retryAfter, "Location": next.location} {
		if value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(next.status)
	if next.body == "" && next.status == http.StatusOK {
		next.body = `{"reportToken": "` + reportToken + `"}`
	}
	_, _ = io.WriteString(w, next.body)
}

func (p *fakePlatform) report(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+reportToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	p.reports = append(p.reports, record(r))
	if raw := p.answers[len(p.answers)-1].reportRaw; raw != "" {
		answerRaw(w, raw)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func answerRaw(w http.ResponseWriter, raw string) {
	conn, _, _ := http.NewResponseController(w).Hijack()
	_, _ = io.WriteString(conn, raw)
	_ = conn.Close()
}

func (p *fakePlatform) seen() (enrolments, reports []request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.enrolments), slices.Clone(p.reports)
}

// otherHost counts every request it is sent, a proxy's CONNECT included, and serves none.
func otherHost(t *testing.T) (url string, requests func() int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { n.Add(1); w.WriteHeader(http.StatusBadGateway) }))
	t.Cleanup(srv.Close)
	return srv.URL, n.Load
}

// server is a rendered sender written under a root of its own, as cloud-init writes it on a server.
type server struct {
	root     string
	files    map[string]reportsender.File
	platform *fakePlatform
}

func requestFor(url, sub string) context.Context {
	return events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: sub, Callback: &events.Callback{URL: url + "/v1/webhooks/operator-events", Token: "callback-token"}})
}

func render(t *testing.T, p *fakePlatform, check string) server {
	t.Helper()
	files, err := reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: check}.Render(requestFor(p.URL, subscription))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	s := server{root: t.TempDir(), files: map[string]reportsender.File{}, platform: p}
	for _, f := range files {
		s.files[f.Path] = f
		if err := os.MkdirAll(filepath.Dir(s.path(f.Path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.path(f.Path), []byte(f.Content), f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s server) path(onServer string) string {
	return filepath.Join(s.root, onServer)
}

func (s server) state(name string) string {
	return s.path(filepath.Join(reportsender.StateDir, name))
}

// config sets each member of set in the config the server holds, as a test that cannot wait a whole minute needs, and returns the result.
func (s server) config(t *testing.T, set map[string]any) map[string]any {
	t.Helper()
	config := map[string]any{}
	raw, err := os.ReadFile(s.path(reportsender.ConfigFile))
	if err == nil {
		err = json.Unmarshal(raw, &config)
	}
	if err == nil && len(set) > 0 {
		maps.Copy(config, set)
		raw, _ = json.Marshal(config)
		err = os.WriteFile(s.path(reportsender.ConfigFile), raw, 0o600)
	}
	if err != nil {
		t.Fatalf("the rendered config: %v", err)
	}
	return config
}

func seconds(config map[string]any, name string) time.Duration {
	n, _ := config[name].(float64)
	return time.Duration(n) * time.Second
}

func (s server) holdCallsUntil(t *testing.T, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(s.path(reportsender.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.state(notBeforeFile), []byte(at.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// run starts the sender as its service unit's ExecStart does, trusting only the PEM given or else the fake platform's certificate.
func (s server) run(t *testing.T, trusted []byte, env ...string) (string, error) {
	t.Helper()
	if trusted == nil {
		trusted = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.platform.Certificate().Raw})
	}
	_, service := s.unit(t, ".service")
	argv := strings.Fields(unitSettings(service)["Service.ExecStart"])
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
	cmd.Env = append(os.Environ(), append([]string{"REPORT_SENDER_ROOT=" + s.root, "SSL_CERT_FILE=" + certFile}, env...)...)
	cmd.WaitDelay = time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	} else if err != nil {
		return -1
	}
	return 0
}

func untrustedCertificate() []byte {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "not the platform"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true}
	der, _ := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func (s server) unit(t *testing.T, suffix string) (path, content string) {
	t.Helper()
	for path, f := range s.files {
		if strings.HasPrefix(path, "/etc/systemd/system/") && strings.HasSuffix(path, suffix) {
			return path, f.Content
		}
	}
	t.Fatalf("Render wrote no systemd unit ending in %s", suffix)
	return "", ""
}

// unitSettings reads a systemd unit's settings keyed by section and name, as "Timer.OnUnitActiveSec".
func unitSettings(unit string) map[string]string {
	settings := map[string]string{}
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(unit))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]")
		} else if name, value, found := strings.Cut(line, "="); found {
			settings[section+"."+name] = value
		}
	}
	return settings
}

func mode(path string) os.FileMode {
	if info, err := os.Stat(path); err == nil {
		return info.Mode().Perm()
	}
	return 0
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// alive reports whether a process runs, counting a zombie as ended.
func alive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	_, rest, _ := strings.Cut(string(stat), ") ")
	return err == nil && !strings.HasPrefix(rest, "Z") && !strings.HasPrefix(rest, "X")
}

type report struct {
	MadeAt string          `json:"madeAt"`
	JWKS   json.RawMessage `json:"jwks"`
	State  map[string]any  `json:"state"`
	Checks map[string]any  `json:"checks"`
}

func decodeReport(t *testing.T, r request) report {
	t.Helper()
	var got report
	if err := json.Unmarshal(r.body, &got); err != nil {
		t.Fatalf("the report %s is not a JSON object: %v", r.body, err)
	}
	return got
}

func TestSender_EnrolsOnceKeepsItsSecretsRootOnlyAndPostsReportsItsOwnKeySetVerifies(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, readyCheck)
	started := time.Now().Truncate(time.Second)

	first, err1 := s.run(t, nil)
	second, err2 := s.run(t, nil)

	if err1 != nil || err2 != nil {
		t.Fatalf("the sender failed (%v, %v):\n%s\n%s", err1, err2, first, second)
	}
	if strings.Contains(first+second, enrolmentToken) || strings.Contains(first+second, reportToken) {
		t.Errorf("the sender logged a token:\n%s\n%s", first, second)
	}
	enrolments, reports := p.seen()
	if len(enrolments) != 1 || len(reports) != 2 {
		t.Fatalf("two runs sent %d enrolments and %d reports, want 1 and 2", len(enrolments), len(reports))
	}
	var body struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	if got := enrolments[0].header.Get("Authorization"); got != "Bearer "+enrolmentToken || json.Unmarshal(enrolments[0].body, &body) != nil || body.SubscriptionID != subscription {
		t.Errorf("the enrolment carried Authorization %q and body %s, want the enrolment token as its bearer and subscriptionId %s", got, enrolments[0].body, subscription)
	}
	if kept, err := os.ReadFile(s.path(reportsender.ReportTokenFile)); err != nil || strings.TrimSpace(string(kept)) != reportToken {
		t.Errorf("the report token file holds %q (%v), want the token the platform answered", kept, err)
	}
	for path, want := range map[string]os.FileMode{reportsender.ReportTokenFile: 0o600, reportsender.KeyFile: 0o600, reportsender.StateDir: 0o700} {
		if got := mode(s.path(path)); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}
	if exists(s.path(reportsender.EnrolmentTokenFile)) {
		t.Errorf("the enrolment token file is still there after the spend, want it removed")
	}
	got := decodeReport(t, reports[0])
	if err := reportproof.Verify(reports[0].header.Get(reportproof.Header), reports[0].body, got.JWKS, p.URL, time.Now()); err != nil {
		t.Errorf("Verify refused the report's %s: %v", reportproof.Header, err)
	}
	if madeAt, err := time.Parse(time.RFC3339, got.MadeAt); err != nil || madeAt.Before(started) || madeAt.After(reports[0].at) {
		t.Errorf("the report's madeAt %q (%v) is not a time between the run's start and the post", got.MadeAt, err)
	}
	if want := map[string]any{"ready": true, "services": float64(2)}; !reflect.DeepEqual(got.State, want) {
		t.Errorf("the report's state is %v, want what the readiness check printed, %v", got.State, want)
	}
	if want := map[string]any{"contract": "node-report/v1", "names": []any{}}; !reflect.DeepEqual(got.Checks, want) {
		t.Errorf("the report's checks are %v, want %v, naming no check", got.Checks, want)
	}
}

func TestSender_EndsEachRunAsTheRefusalOfItsEnrolmentSays(t *testing.T) {
	ok := answer{status: http.StatusOK}
	retry, stop := [2]int{retryOnTheNextRun, 0}, [2]int{stoppedForGood, stoppedForGood}
	cases := []struct {
		name                string
		answers             []answer
		exits               [2]int
		enrolments, reports int
		logs                string
		stopped             bool
	}{
		{"a 401 from a platform that does not admit the server yet", []answer{{status: http.StatusUnauthorized}, ok}, retry, 2, 1, "answered 401", false},
		{"a 429 with no Retry-After", []answer{{status: http.StatusTooManyRequests}, ok}, retry, 2, 1, "answered 429", false},
		{"a 503 with no Retry-After", []answer{{status: http.StatusServiceUnavailable}, ok}, retry, 2, 1, "answered 503", false},
		{"a 503 whose Retry-After is not a time", []answer{{status: http.StatusServiceUnavailable, retryAfter: "soon"}, ok}, retry, 2, 1, "answered 503", false},
		{"a 503 whose Retry-After is 5000 zeros", []answer{{status: http.StatusServiceUnavailable, retryAfter: strings.Repeat("0", 5000)}, ok}, retry, 2, 1, "answered 503", false},
		{"a 503 whose Retry-After is a date in a year of ten digits", []answer{{status: http.StatusServiceUnavailable, retryAfter: "Fri, 31 Dec 9999999999 23:59:59 GMT"}, ok}, retry, 2, 1, "answered 503", false},
		{"a 500", []answer{{status: http.StatusInternalServerError}, ok}, retry, 2, 1, "answered 500", false},
		{"a connection closed with no answer", []answer{{hangUp: true}, ok}, retry, 2, 1, "not reached", false},
		{"a status line that is not HTTP", []answer{{raw: "GARBAGE\r\n\r\n"}, ok}, retry, 2, 1, "not reached", false},
		{"a 200 whose body ends short of its length", []answer{{raw: "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"rep"}, ok}, retry, 2, 1, "not reached", false},
		{"a 200 whose JSON nests 100000 deep", []answer{{status: http.StatusOK, body: strings.Repeat("[", 100000)}, ok}, retry, 2, 1, "not reached", false},
		{"a 200 holding a report token in 70000 bytes", []answer{{status: http.StatusOK, body: `{"reportToken": "` + reportToken + `", "pad": "` + strings.Repeat("a", 70000) + `"}`}, ok}, retry, 2, 1, "not reached", false},
		{"a report answered by a header line past 65536 bytes", []answer{{status: http.StatusOK, reportRaw: "HTTP/1.1 204 No Content\r\nX: " + strings.Repeat("a", 70000) + "\r\n\r\n"}}, stop, 1, 2, "not reached", false},
		{"a 200 holding no usable report token, then the 409 of a spent token", []answer{{status: http.StatusOK, body: `{"reportToken": "short"}`}, {status: http.StatusConflict}},
			[2]int{retryOnTheNextRun, stoppedForGood}, 2, 0, "no report token", true},
		{"a 400", []answer{{status: http.StatusBadRequest}, ok}, stop, 1, 0, "answered 400", true},
		{"a 403", []answer{{status: http.StatusForbidden}, ok}, stop, 1, 0, "answered 403", true},
		{"a 404", []answer{{status: http.StatusNotFound}, ok}, stop, 1, 0, "answered 404", true},
		{"a 409", []answer{{status: http.StatusConflict}, ok}, stop, 1, 0, "answered 409", true},
		{"a 413", []answer{{status: http.StatusRequestEntityTooLarge}, ok}, stop, 1, 0, "answered 413", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newFakePlatform(t, tc.answers...)
			s := render(t, p, readyCheck)

			first, err1 := s.run(t, nil)
			second, err2 := s.run(t, nil)

			if got := [2]int{exitCode(err1), exitCode(err2)}; got != tc.exits {
				t.Errorf("the runs exited %v (%v, %v), want %v:\n%s\n%s", got, err1, err2, tc.exits, first, second)
			}
			if enrolments, reports := p.seen(); len(enrolments) != tc.enrolments || len(reports) != tc.reports {
				t.Errorf("the two runs sent %d enrolments and %d reports, want %d and %d", len(enrolments), len(reports), tc.enrolments, tc.reports)
			}
			if !strings.Contains(first, tc.logs) || (tc.exits[0] == retryOnTheNextRun) != strings.Contains(first, "next run") {
				t.Errorf("the first run logged %q, want a line holding %q that says whether the next run asks again", first, tc.logs)
			}
			if exists(s.state(stoppedFile)) != tc.stopped || (tc.stopped && !strings.Contains(second, "stops for good")) {
				t.Errorf("the record that the sender stopped for good exists: %v, want %v, and the second run logged %q", !tc.stopped, tc.stopped, second)
			}
			if exists(s.state(notBeforeFile)) || strings.Contains(first+second, enrolmentToken) {
				t.Errorf("the sender set a time before which it calls no more, or logged the enrolment token:\n%s\n%s", first, second)
			}
		})
	}
}

// A wait of zero stands for the longest wait the rendered config allows.
func TestSender_CallsNoMoreUntilTheWaitARefusalAskedForEndsAtMostTheLongestWaitAhead(t *testing.T) {
	cases := []struct {
		name     string
		refusal  answer
		recorded bool
		wait     time.Duration
	}{
		{"a 429 asking for 120 seconds", answer{status: http.StatusTooManyRequests, retryAfter: "120"}, false, 2 * time.Minute},
		{"a 503 asking for a time two minutes ahead", answer{status: http.StatusServiceUnavailable, retryAfterIn: 2 * time.Minute}, false, 2 * time.Minute},
		{"a 503 asking for a day", answer{status: http.StatusServiceUnavailable, retryAfter: "86400"}, false, 0},
		{"a 429 asking for more seconds than a number holds", answer{status: http.StatusTooManyRequests, retryAfter: strings.Repeat("9", 5000)}, false, 0},
		{"a 429 asking for 7 seconds behind 5000 zeros", answer{status: http.StatusTooManyRequests, retryAfter: strings.Repeat("0", 5000) + "7"}, false, 7 * time.Second},
		{"a recorded time a day ahead, as a clock set back leaves", answer{status: http.StatusOK}, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newFakePlatform(t, tc.refusal, answer{status: http.StatusOK})
			s := render(t, p, readyCheck)
			calls, wait := 1, tc.wait
			if wait == 0 {
				wait = seconds(s.config(t, nil), "longestRetryAfterSeconds")
			}
			if tc.recorded {
				calls = 0
				s.holdCallsUntil(t, time.Now().Add(24*time.Hour))
			}

			started := time.Now()
			first, err1 := s.run(t, nil)
			raw, err := os.ReadFile(s.state(notBeforeFile))
			held := strings.TrimSpace(string(raw))
			if at, parseErr := time.Parse(time.RFC3339, held); err != nil || parseErr != nil || exitCode(err1) != retryOnTheNextRun ||
				at.Before(started.Add(wait-2*time.Second)) || at.After(time.Now().Add(wait+2*time.Second)) || mode(s.state(notBeforeFile)) != 0o600 {
				t.Fatalf("the first run exited %d (%v) and left %q (%v, %v), want %d and a time %s after the run began, readable by root only:\n%s",
					exitCode(err1), err1, held, err, parseErr, retryOnTheNextRun, wait, first)
			}
			second, err2 := s.run(t, nil)
			if enrolments, _ := p.seen(); exitCode(err2) != retryOnTheNextRun || len(enrolments) != calls || !strings.Contains(second, held) {
				t.Errorf("a run before %s exited %d and made %d enrolments in all, want %d and %d, logging the time:\n%s", held, exitCode(err2), len(enrolments), retryOnTheNextRun, calls, second)
			}

			s.holdCallsUntil(t, time.Now().Add(-time.Second))
			third, err3 := s.run(t, nil)
			if enrolments, reports := p.seen(); err3 != nil || len(enrolments) != calls+1 || len(reports) != 1 || exists(s.state(notBeforeFile)) {
				t.Errorf("the run after the wait ended (%v) made %d enrolments in all and %d reports, want %d and 1 with %s removed:\n%s", err3, len(enrolments), len(reports), calls+1, notBeforeFile, third)
			}
		})
	}
}

func TestSender_SendsItsBearerToNoHostButTheTrustedPlatform(t *testing.T) {
	cases := []struct {
		name             string
		redirect         int
		untrusted, proxy bool
	}{
		{name: "a platform whose certificate it does not trust", untrusted: true},
		{name: "an https_proxy in its environment", proxy: true},
		{name: "a 302 to another host", redirect: http.StatusFound},
		{name: "a 307 to another host", redirect: http.StatusTemporaryRedirect},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			other, requests := otherHost(t)
			p := newFakePlatform(t, answer{status: max(tc.redirect, http.StatusOK), location: other + enrolmentRoute})
			s := render(t, p, readyCheck)
			var trusted []byte
			var env []string
			if tc.untrusted {
				trusted = untrustedCertificate()
			}
			if tc.proxy {
				env = []string{"https_proxy=" + other, "HTTPS_PROXY=" + other, "no_proxy=", "NO_PROXY="}
			}

			out, err := s.run(t, trusted, env...)

			enrolments, reports := p.seen()
			if (err == nil) != tc.proxy || requests() != 0 || (tc.untrusted && len(enrolments)+len(reports) != 0) {
				t.Errorf("the run exited %d (%v), another host received %d requests and the platform %d, want only the run behind a proxy to succeed and no request off the trusted platform:\n%s",
					exitCode(err), err, requests(), len(enrolments)+len(reports), out)
			}
		})
	}
}

// A holder is a process the readiness check left holding its output; one in the check's own process group must end with it.
func TestSender_ReportsWhyTheStateIsUnreadableAndEndsTheCheckAtItsTimeout(t *testing.T) {
	cases := []struct {
		name, check, reason string
		holderKilled        bool
	}{
		{name: "a check that fails", check: "echo starting; exit 3", reason: "exited 3"},
		{name: "a check that prints no JSON", check: "echo ready", reason: "printed no JSON"},
		{name: "a check that prints a list", check: "echo '[true]'", reason: "not an object"},
		{name: "a check that prints 60000 opening brackets", check: `head -c 60000 /dev/zero | tr '\0' '['`, reason: "printed no JSON"},
		{name: "a check that prints more than the sender reads", check: `head -c 70000 /dev/zero | tr '\0' x`, reason: "printed more than"},
		{name: "a background process holding the output", check: `sleep 600 & echo $! > PIDFILE; printf '{"ready": true}'`, reason: "past 1 second", holderKilled: true},
		{name: "a process in a session of its own holding the output", check: `setsid sh -c 'echo $$ > PIDFILE; exec sleep 600' & printf '{"ready": true}'`, reason: "past 1 second"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pidFile := filepath.Join(t.TempDir(), "holder.pid")
			p := newFakePlatform(t, answer{status: http.StatusOK})
			s := render(t, p, strings.ReplaceAll(tc.check, "PIDFILE", pidFile))
			s.config(t, map[string]any{"checkTimeoutSeconds": 1})

			started := time.Now()
			out, err := s.run(t, nil)
			took := time.Since(started)

			if raw, readErr := os.ReadFile(pidFile); readErr == nil {
				pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
				t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
				if tc.holderKilled && alive(pid) {
					t.Errorf("the check's background process %d still runs after the check timed out, want it ended", pid)
				}
			}
			_, reports := p.seen()
			if err != nil || took > 15*time.Second || len(reports) != 1 {
				t.Fatalf("the run took %s, ended with %v and posted %d reports, want one report soon after the check's timeout of 1 second:\n%s", took, err, len(reports), out)
			}
			if reason, _ := decodeReport(t, reports[0]).State["unreadable"].(string); !strings.Contains(reason, tc.reason) {
				t.Errorf("the report's state is %s, want an unreadable member holding %q", reports[0].body, tc.reason)
			}
		})
	}
}

func TestRender_RunsTheSenderOnATimerItsStartCommandEnablesWithItsConfigRootOnly(t *testing.T) {
	s := render(t, newFakePlatform(t, answer{status: http.StatusOK}), readyCheck)
	timerPath, timerUnit := s.unit(t, ".timer")
	_, serviceUnit := s.unit(t, ".service")
	timer, service, config := unitSettings(timerUnit), unitSettings(serviceUnit), s.config(t, nil)

	every, err := time.ParseDuration(timer["Timer.OnUnitActiveSec"])
	if err != nil || every != reportsender.ReportInterval || reportsender.ReportInterval != 5*time.Minute || timer["Install.WantedBy"] != "timers.target" {
		t.Errorf("the timer runs the sender every %q (%v), wanted by %q, want ReportInterval, 5m0s, wanted by timers.target", timer["Timer.OnUnitActiveSec"], err, timer["Install.WantedBy"])
	}
	limit, err := time.ParseDuration(service["Service.TimeoutStartSec"])
	if calls := seconds(config, "callTimeoutSeconds"); err != nil || calls == 0 || limit < seconds(config, "checkTimeoutSeconds")+2*calls {
		t.Errorf("the service unit's TimeoutStartSec is %q (%v), want at least the check timeout and two call timeouts of the config %v", service["Service.TimeoutStartSec"], err, config)
	}

	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "systemctl"), []byte("#!/bin/sh\necho \"$@\" > "+stub+"/called\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(reportsender.StartCommand, reportsender.ConfigDir, s.path(reportsender.ConfigDir)))
	cmd.Env = append(os.Environ(), "PATH="+stub+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	called, _ := os.ReadFile(filepath.Join(stub, "called"))
	if fields := strings.Fields(string(called)); err != nil || !slices.Contains(fields, "enable") || !slices.Contains(fields, filepath.Base(timerPath)) {
		t.Errorf("StartCommand %q ran systemctl with %q (%v, %s), want it to enable the rendered timer", reportsender.StartCommand, called, err, out)
	}
	if got := mode(s.path(reportsender.ConfigDir)); got != 0o700 {
		t.Errorf("after StartCommand %s has mode %o, want 700", reportsender.ConfigDir, got)
	}
}

func TestRender_RefusesWhatTheSenderCannotRunWith(t *testing.T) {
	url := newFakePlatform(t, answer{status: http.StatusOK}).URL
	cases := []struct {
		name   string
		ctx    context.Context
		sender reportsender.Sender
	}{
		{"a request with no events callback", events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: subscription}), reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: readyCheck}},
		{"a platform that is not https", requestFor("http://api.test.local", subscription), reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: readyCheck}},
		{"a request naming no subscription", requestFor(url, ""), reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: readyCheck}},
		{"no readiness check", requestFor(url, subscription), reportsender.Sender{EnrolmentToken: enrolmentToken}},
		{"an enrolment token holding a newline", requestFor(url, subscription), reportsender.Sender{EnrolmentToken: enrolmentToken + "\nX=1", ReadinessCheck: readyCheck}},
		{"no enrolment token", requestFor(url, subscription), reportsender.Sender{ReadinessCheck: readyCheck}},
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
