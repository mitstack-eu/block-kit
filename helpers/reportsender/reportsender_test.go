// The sender a server block renders spends its enrolment token once and posts signed reports to a fake platform.
package reportsender_test

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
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
	// longestHonestWait is far below the sender's own fallback wait, so a gap under it shows the Retry-After was read.
	longestHonestWait = 10 * time.Second
)

type answer struct {
	status     int
	retryAfter string
}

type request struct {
	at     time.Time
	header http.Header
	body   []byte
}

// fakePlatform answers enrolments in the order given, repeating the last, and stores every report it is sent.
type fakePlatform struct {
	*httptest.Server
	mu         sync.Mutex
	answers    []answer
	enrolments []request
	reports    []request
}

func newFakePlatform(t *testing.T, answers ...answer) *fakePlatform {
	t.Helper()
	p := &fakePlatform{answers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/cluster-enrolments", p.enrol)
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
	w.Header().Set("Content-Type", "application/json")
	if next.retryAfter != "" {
		w.Header().Set("Retry-After", next.retryAfter)
	}
	w.WriteHeader(next.status)
	if next.status == http.StatusOK {
		_ = json.NewEncoder(w).Encode(map[string]string{"reportToken": reportToken})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "enrolment refused"})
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

func (p *fakePlatform) seen() (enrolments, reports []request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.enrolments), slices.Clone(p.reports)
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

// run starts the sender as its rendered service unit's ExecStart does, trusting only the fake platform's certificate.
func (s server) run(t *testing.T) (string, error) {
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
	certFile := filepath.Join(t.TempDir(), "platform.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.platform.Certificate().Raw}), 0o600); err != nil {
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

func TestSender_WaitsTheRetryAfterOfA503AndA429BeforeEnrollingAgain(t *testing.T) {
	p := newFakePlatform(t, answer{http.StatusServiceUnavailable, "1"}, answer{http.StatusTooManyRequests, "2"}, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	out, err := s.run(t)

	if err != nil {
		t.Fatalf("the sender failed (%v):\n%s", err, out)
	}
	enrolments, reports := p.seen()
	if len(enrolments) != 3 || len(reports) != 1 {
		t.Fatalf("the sender sent %d enrolments and %d reports, want 3 and 1:\n%s", len(enrolments), len(reports), out)
	}
	for i, want := range []time.Duration{time.Second, 2 * time.Second} {
		gap := enrolments[i+1].at.Sub(enrolments[i].at)
		if gap < want || gap >= longestHonestWait {
			t.Errorf("after the answer with Retry-After %s the sender asked again after %s, want at least %s and under %s", p.answers[i].retryAfter, gap, want, longestHonestWait)
		}
	}
}

func TestSender_RetriesA401OnItsRefusedIntervalUntilThePlatformAdmitsTheServer(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusUnauthorized}, answer{status: http.StatusUnauthorized}, answer{status: http.StatusOK})
	sender := senderWith(readyCheck)
	sender.RefusedRetry = time.Second
	s := render(t, p, sender)

	out, err := s.run(t)

	if err != nil {
		t.Fatalf("the sender failed (%v):\n%s", err, out)
	}
	enrolments, reports := p.seen()
	if len(enrolments) != 3 || len(reports) != 1 {
		t.Fatalf("the sender sent %d enrolments and %d reports, want 3 and 1:\n%s", len(enrolments), len(reports), out)
	}
	for i := range 2 {
		if gap := enrolments[i+1].at.Sub(enrolments[i].at); gap < sender.RefusedRetry {
			t.Errorf("after a 401 the sender asked again after %s, want at least its refused interval %s", gap, sender.RefusedRetry)
		}
	}
	if got := strings.Count(out, "answered 401"); got != 2 {
		t.Errorf("the sender logged %d refusals naming the 401, want one per refusal, 2:\n%s", got, out)
	}
}

func TestRender_WaitsFiveMinutesAfterA401WhenTheBlockSetsNoInterval(t *testing.T) {
	p := newFakePlatform(t, answer{status: http.StatusOK})
	s := render(t, p, senderWith(readyCheck))

	var config struct {
		RefusedRetrySeconds int `json:"refusedRetrySeconds"`
	}
	err := json.Unmarshal([]byte(s.files[reportsender.ConfigFile].Content), &config)

	if err != nil || time.Duration(config.RefusedRetrySeconds)*time.Second != reportsender.RefusedEnrolmentRetry || reportsender.RefusedEnrolmentRetry != 5*time.Minute {
		t.Errorf("the rendered config holds refusedRetrySeconds %d (%v), want RefusedEnrolmentRetry, 5m0s", config.RefusedRetrySeconds, err)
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
			if err1 == nil || err2 == nil {
				t.Errorf("the sender exited 0 (%v, %v), want a failure on both runs after a %d", err1, err2, status)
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
	cases := map[string]string{
		"a check that fails":          "echo starting; exit 3",
		"a check that prints no JSON": "echo ready",
		"a check that prints a list":  "echo '[true]'",
	}
	for name, check := range cases {
		t.Run(name, func(t *testing.T) {
			p := newFakePlatform(t, answer{status: http.StatusOK})
			s := render(t, p, senderWith(check))

			out, err := s.run(t)

			if err != nil {
				t.Fatalf("the sender failed (%v):\n%s", err, out)
			}
			_, reports := p.seen()
			if len(reports) != 1 {
				t.Fatalf("the sender posted %d reports, want 1:\n%s", len(reports), out)
			}
			reason, ok := decodeReport(t, reports[0]).State["unreadable"].(string)
			if !ok || reason == "" {
				t.Errorf("for %s the report's state is %s, want an object whose unreadable member says why", name, reports[0].body)
			}
		})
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
	shortRetry := senderWith(readyCheck)
	shortRetry.RefusedRetry = 500 * time.Millisecond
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
		{"a refused interval under a second", requestFor(p), shortRetry},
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
