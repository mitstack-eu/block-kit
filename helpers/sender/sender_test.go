// Package sender_test drives the fetch loop against a fake of the platform's agent routes, with an operator built on the kit's handler.
package sender_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/sender"
	"github.com/mitstack-eu/block-kit/verify/kittest"
	"github.com/mitstack-eu/block-kit/webhook"
)

const testManifest = "apiVersion: mitstack/v1beta\ntype: block\nmetadata:\n  id: test-block\n  name: test-block\nspec:\n  version: 1.0.0\n" +
	"  resources:\n    - { name: r, type: aws.vpc }\n  provides: [r]\n  lifecycle:\n    endpoint: https://test-block.example/hook\n" +
	"    operations: [subscribe, unsubscribe, upgrade, validate]\n    contract: kit/v1\n"

var logsManifest = strings.Replace(testManifest, "validate]", "validate, logs]", 1)

// testOperator is an operator built on the kit's handler, whose requests one deterministic signer signs as the platform does.
type testOperator struct {
	t      *testing.T
	signer *kittest.Signer
	h      *handler.Handler
	at     time.Time
}

var nonces atomic.Int64

func newTestOperator(t *testing.T, r handler.Resource, observer handler.Observer, mutate ...func(*handler.Config)) *testOperator {
	t.Helper()
	s := kittest.NewSigner(t, "kid-1", 7)
	cfg := handler.Config{Resource: r, Manifest: []byte(testManifest), JWKSURL: s.JWKSServer(t),
		Observers: map[string]handler.Observer{"r": observer}}
	for _, m := range mutate {
		m(&cfg)
	}
	h, err := handler.New(cfg)
	if err != nil {
		t.Fatalf("handler.New: %v", err)
	}
	at := time.Now()
	if cfg.Now != nil {
		at = cfg.Now()
	}
	return &testOperator{t: t, signer: s, h: h, at: at}
}

func atTime(at time.Time) func(*handler.Config) {
	return func(c *handler.Config) { c.Now = func() time.Time { return at } }
}

func (o *testOperator) obo(subscriptionID, orgID, appID string) string {
	o.t.Helper()
	tok, err := webhook.MintOBO(o.signer.Private, o.signer.Kid,
		webhook.OBOClaims{Audience: "test-block", OrgID: orgID, AppID: appID, SubscriptionID: subscriptionID}, time.Hour, o.at)
	if err != nil {
		o.t.Fatalf("minting an OBO token: %v", err)
	}
	return tok
}

// body is a request body with a fresh nonce for subscription sub-1, its fields laid over the defaults.
func (o *testOperator) body(fields map[string]any) []byte {
	all := map[string]any{"operation": "subscribe", "subscriptionId": "sub-1", "blockId": "test-block", "orgId": "org-1"}
	for k, v := range fields {
		all[k] = v
	}
	sub, _ := all["subscriptionId"].(string)
	all["obo"] = o.obo(sub, "org-1", "")
	return kittest.Envelope(fmt.Sprintf("nonce-%d", nonces.Add(1)), o.at, all)
}

// job is body handed out as the platform's fetch hands a job out, signed over its exact bytes.
func (o *testOperator) job(id string, body []byte) fakeJob {
	var head struct{ Operation, IdempotencyKey string }
	_ = json.Unmarshal(body, &head)
	return fakeJob{Job: id, Claim: 1, Operation: head.Operation, Body: body, KeyID: o.signer.Kid,
		Signature: o.signer.SignBody(body), IdempotencyKey: head.IdempotencyKey}
}

// call sends body as today's call does, over HTTP to the operator's /hook.
func (o *testOperator) call(url string, body []byte) (int, []byte) {
	o.t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/hook", bytes.NewReader(body))
	if err != nil {
		o.t.Fatal(err)
	}
	req.Header.Set("X-Mitstack-Key-Id", o.signer.Kid)
	req.Header.Set("X-Mitstack-Signature-Ed25519", o.signer.SignBody(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		o.t.Fatalf("today's call: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// startSender runs the loop until the returned stop is called or the test ends, and stop answers what Run returned.
func startSender(t *testing.T, h http.Handler, cfg sender.Config) func() error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx, h, cfg) }()
	var once sync.Once
	var err error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Errorf("Run did not return within five seconds of its context ending")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func keyFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "sender-key.json")
}

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func resultOf(t *testing.T, msg map[string]any) (int, []byte) {
	t.Helper()
	status, _ := msg["status"].(float64)
	encoded, _ := msg["body"].(string)
	body, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("the result's body %q is not base64: %v", encoded, err)
	}
	return int(status), body
}

// heldResource holds each Ensure until the test releases it, so a job stays in flight.
type heldResource struct {
	*kittest.FakeResource
	started chan struct{}
	release chan struct{}
}

func newHeldResource() *heldResource {
	return &heldResource{FakeResource: &kittest.FakeResource{}, started: make(chan struct{}, 64), release: make(chan struct{})}
}

func (r *heldResource) Ensure(ctx context.Context, d contract.Desired) error {
	r.started <- struct{}{}
	select {
	case <-r.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.FakeResource.Ensure(ctx, d)
}

func (r *heldResource) awaitStarted(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for range n {
		select {
		case <-r.started:
		case <-deadline:
			t.Fatalf("fewer than %d jobs reached the operator within five seconds", n)
		}
	}
}

func TestRun_AnOperatorWithNoEnrolmentServesTodaysCallUnchangedAndMakesNoAgentRequest(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	var mu sync.Mutex
	var posted []string
	callback := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var ev struct{ Status string }
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		posted = append(posted, r.URL.Path+" "+ev.Status)
		mu.Unlock()
	}))
	defer callback.Close()
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)
	cfg := sender.ConfigFromEnv(env(map[string]string{"MITSTACK_API_ORIGIN": platform.srv.URL, "MITSTACK_SENDER_KEY_FILE": keyFile(t)}))
	cfg.Client = platform.srv.Client()
	stop := startSender(t, op.h, cfg)
	operator := httptest.NewServer(op.h)
	defer operator.Close()

	status, raw := op.call(operator.URL, op.body(map[string]any{"eventsCallback": map[string]any{
		"url": callback.URL + "/v1/webhooks/operator-events", "token": "evt-token"}}))
	err := stop()

	require(t, err == nil, "Run with no enrolment = %v; want nil", err)
	resp, decodeErr := contract.DecodeResponse(raw)
	if status != http.StatusOK || decodeErr != nil || resp.Pending {
		t.Errorf("today's subscribe answered %d %s; want 200 with a settled answer", status, raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"/v1/webhooks/operator-events completed"}; !slices.Equal(posted, want) {
		t.Errorf("today's callback took %q; want %q", posted, want)
	}
	if n := platform.agentRequests(); n != 0 {
		t.Errorf("the copy with no enrolment made %d requests to /v1/agent/*; want 0", n)
	}
}

func TestRun_NeverAsksTheClusterTokenRouteWithOrWithoutAServiceAccountTokenMounted(t *testing.T) {
	cases := []struct {
		name       string
		code       string
		wantEnrols int
	}{
		{"an operator with no enrolment and a service-account token mounted makes no enrol request", "", 0},
		{"an operator with a code and a service-account token mounted enrols with the code alone", "code-1", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			fake := &kittest.FakeResource{}
			op := newTestOperator(t, fake, fake)
			cfg := sender.ConfigFromEnv(env(map[string]string{
				"MITSTACK_API_ORIGIN": platform.srv.URL, "MITSTACK_ENROLMENT_CODE": tc.code, "MITSTACK_SENDER_KEY_FILE": keyFile(t),
				"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443",
			}))
			cfg.Client = platform.srv.Client()

			if tc.code == "" {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				err := sender.Run(ctx, op.h, cfg)
				require(t, err == nil, "Run with no code and a service-account token mounted = %v; want nil, returned on its own", err)
			} else {
				stop := startSender(t, op.h, cfg)
				platform.awaitFetches(1)
				_ = stop()
			}

			enrols := platform.requests("/v1/agent/enrol")
			if len(enrols) != tc.wantEnrols {
				t.Fatalf("the copy made %d enrol requests; want %d", len(enrols), tc.wantEnrols)
			}
			for _, e := range enrols {
				if _, ok := e.body["serviceAccountToken"]; ok || e.body["code"] != tc.code {
					t.Errorf("the enrol request carried %s; want the code %q and no serviceAccountToken", e.raw, tc.code)
				}
			}
		})
	}
}

func TestRun_AnOperatorWithACodeEnrolsFetchesAndAnswersAJob(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)
	path := keyFile(t)
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, platform.config("code-1", path))
	result := platform.nextMessage("result")

	status, body := resultOf(t, result)
	resp, err := contract.DecodeResponse(body)
	if result["job"] != "job_1" || result["claim"] != 1.0 || status != http.StatusOK || err != nil || resp.Pending {
		t.Errorf("the copy answered %v with %d %s; want job_1 under claim 1 answered 200 and settled", result, status, body)
	}
	if n := len(platform.requests("/v1/agent/enrol")); n != 1 {
		t.Errorf("the copy enrolled %d times; want 1", n)
	}
	info, statErr := os.Stat(path)
	if statErr != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the stored key file is %v, %v; want it written with mode 0600", info, statErr)
	}
}

func TestRun_ACopyRestartedAfterItsCodesHourKeepsItsEnrolmentFromItsStoredKey(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)
	path := keyFile(t)
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))
	stop := startSender(t, op.h, platform.config("code-1", path))
	platform.nextMessage("result")
	require(t, stop() == nil, "the first run did not end cleanly")
	platform.expireCode("code-1")
	platform.place(op.job("job_2", op.body(map[string]any{"idempotencyKey": "idem-2"})))

	startSender(t, op.h, platform.config("code-1", path))
	result := platform.nextMessage("result")

	if result["job"] != "job_2" {
		t.Errorf("the restarted copy answered %v; want job_2", result)
	}
	if n := len(platform.requests("/v1/agent/enrol")); n != 1 {
		t.Errorf("the copy enrolled %d times across a restart; want 1, since its stored key keeps its enrolment", n)
	}
	for _, f := range platform.requests("/v1/agent/fetch") {
		if f.enrolment != "enr_1" {
			t.Errorf("a fetch proved enrolment %q; want every fetch under enr_1", f.enrolment)
		}
	}
}

func TestRun_ACopyWhoseStoredKeyIsGoneAndWhoseCodeHasExpiredLogsItNeedsANewCodeAndMakesNoFetch(t *testing.T) {
	platform := newFakePlatform(t)
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)
	var mu sync.Mutex
	var logged []string
	cfg := platform.config("code-expired", keyFile(t))
	cfg.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := sender.Run(ctx, op.h, cfg)

	if !errors.Is(err, sender.ErrEnrolmentRefused) || strings.Contains(err.Error(), "code-expired") {
		t.Errorf("Run = %v; want ErrEnrolmentRefused, never quoting the code", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(logged, func(l string) bool { return strings.Contains(l, "new enrolment code") }) {
		t.Errorf("the copy logged %q; want a line saying it needs a new enrolment code", logged)
	}
	if n := len(platform.requests("/v1/agent/fetch")); n != 0 {
		t.Errorf("the copy made %d fetches; want 0", n)
	}
}

// chattyResource reports progress naming a secret value its request carries, as a careless block might.
type chattyResource struct{ *kittest.FakeResource }

func (r chattyResource) Ensure(ctx context.Context, d contract.Desired) error {
	_ = events.EmitProgress(ctx, "connecting with "+d.SecretInputs["dbPassword"]+" now")
	return r.FakeResource.Ensure(ctx, d)
}

func TestRun_AJobCarryingASecretValueHasItCutFromItsProgressTextBeforeItIsSent(t *testing.T) {
	const secret = "hunter2-database-password"
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, chattyResource{fake}, fake)
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1", "secretInputs": map[string]any{"dbPassword": secret}})))

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	progress := platform.nextMessage("progress")

	if progress["text"] != "connecting with [REDACTED] now" || progress["job"] != "job_1" || progress["claim"] != 1.0 {
		t.Errorf("the progress message was %v; want job_1 under claim 1 with text %q", progress, "connecting with [REDACTED] now")
	}
	for _, r := range platform.requests("/v1/agent/send") {
		kittest.AssertNoSecret(t, "a message the copy sent", string(r.raw), secret)
	}
}

func TestRun_ALogsJobIsAnsweredByTheLogsHandlerWithinTenSeconds(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	var left time.Duration
	var hasDeadline bool
	op := newTestOperator(t, fake, fake, func(c *handler.Config) {
		c.Manifest = []byte(logsManifest)
		c.SubscriptionLogs = func(ctx context.Context, _ contract.Desired) ([]string, error) {
			var deadline time.Time
			deadline, hasDeadline = ctx.Deadline()
			left = time.Until(deadline)
			return []string{"line one"}, nil
		}
	})
	platform.place(op.job("job_1", op.body(map[string]any{"operation": "logs", "idempotencyKey": "idem-logs",
		"filters": map[string]any{"limit": 10}})))

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	status, body := resultOf(t, platform.nextMessage("result"))

	if status != http.StatusOK || !strings.Contains(string(body), "line one") {
		t.Errorf("the logs job answered %d %s; want 200 carrying the subscription's lines", status, body)
	}
	if !hasDeadline || left <= 0 || left > sender.LogsDeadline {
		t.Errorf("the logs handler ran with deadline set %v and %v left; want at most %v", hasDeadline, left, sender.LogsDeadline)
	}
}

func TestRun_ACopyHoldingEightJobsAsksForNoNinth(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	held := newHeldResource()
	op := newTestOperator(t, held, held.FakeResource)
	for i := 1; i <= sender.MaxJobs+1; i++ {
		platform.place(op.job(fmt.Sprintf("job_%d", i), op.body(map[string]any{
			"subscriptionId": fmt.Sprintf("sub-%d", i), "idempotencyKey": fmt.Sprintf("idem-%d", i)})))
	}

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	held.awaitStarted(t, sender.MaxJobs)
	held.release <- struct{}{}
	platform.nextMessage("result")
	held.awaitStarted(t, 1)
	for range sender.MaxJobs {
		held.release <- struct{}{}
	}

	platform.mu.Lock()
	defer platform.mu.Unlock()
	if platform.fetchedWhileFull {
		t.Errorf("the copy fetched while it held %d unanswered jobs; want no fetch until it answers one", sender.MaxJobs)
	}
}

func TestRun_ALongJobHasItsClaimRenewedEveryTwentySeconds(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	held := newHeldResource()
	op := newTestOperator(t, held, held.FakeResource)
	clock := newFakeClock()
	cfg := platform.config("code-1", keyFile(t))
	cfg.Clock = clock
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, cfg)
	held.awaitStarted(t, 1)
	var renewals []map[string]any
	for range 2 {
		clock.awaitTimer(t, sender.RenewEvery)
		clock.Advance(sender.RenewEvery)
		renewals = append(renewals, platform.nextMessage("renew"))
	}
	held.release <- struct{}{}
	result := platform.nextMessage("result")

	for i, r := range renewals {
		if r["job"] != "job_1" || r["claim"] != 1.0 {
			t.Errorf("renewal %d was %v; want job_1 under claim 1", i+1, r)
		}
	}
	if result["job"] != "job_1" {
		t.Errorf("the long job's result was %v; want job_1's", result)
	}
}

func TestRun_AFetchedJobIsAnsweredWithTheStatusAndBodyTodaysCallAnswers(t *testing.T) {
	goldens, err := contract.ValidGoldens()
	require(t, err == nil, "reading the request goldens: %v", err)
	for _, name := range []string{"subscribe", "unsubscribe", "upgrade", "validate"} {
		t.Run(name, func(t *testing.T) {
			var fields map[string]any
			require(t, json.Unmarshal(goldens[name], &fields) == nil, "the %s golden is not a JSON object", name)
			at, err := time.Parse(time.RFC3339, fields["createdAt"].(string))
			require(t, err == nil, "the %s golden's createdAt: %v", name, err)
			todays, fetched := &kittest.FakeResource{Count: 1}, &kittest.FakeResource{Count: 1}
			today := newTestOperator(t, todays, todays, atTime(at))
			fetchedOp := newTestOperator(t, fetched, fetched, atTime(at))
			fields["obo"] = today.obo(fields["subscriptionId"].(string), fields["orgId"].(string), fields["appId"].(string))
			body, _ := json.Marshal(fields)
			operator := httptest.NewServer(today.h)
			defer operator.Close()
			wantStatus, wantBody := today.call(operator.URL, body)
			platform := newFakePlatform(t, "code-1")
			platform.place(fetchedOp.job("job_1", body))

			startSender(t, fetchedOp.h, platform.config("code-1", keyFile(t)))
			status, got := resultOf(t, platform.nextMessage("result"))

			if status != wantStatus || !bytes.Equal(got, wantBody) {
				t.Errorf("the fetched %s answered %d %s; want what today's call answered, %d %s", name, status, got, wantStatus, wantBody)
			}
		})
	}
}

func TestRun_AFetchNamesNoReleaseAndCarriesOnlyItsEnrolmentsToken(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)

	stop := startSender(t, op.h, platform.config("code-1", keyFile(t)))
	platform.awaitFetches(1)
	_ = stop()

	for _, f := range platform.requests("/v1/agent/fetch") {
		if len(f.raw) != 0 || f.query != "" || f.enrolment != "enr_1" {
			t.Errorf("a fetch carried body %q and query %q under enrolment %q; want neither, under enr_1's token alone", f.raw, f.query, f.enrolment)
		}
	}
}

func TestRun_AFetchAnswered503IsAskedAgainOnlyAfterABackOff(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.failNextFetches(1)
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, fake, fake)
	clock := newFakeClock()
	cfg := platform.config("code-1", keyFile(t))
	cfg.Clock = clock

	startSender(t, op.h, cfg)
	platform.awaitFetches(1)
	clock.awaitTimer(t, sender.FirstBackOff)
	before := len(platform.requests("/v1/agent/fetch"))
	clock.Advance(sender.FirstBackOff)
	platform.awaitFetches(1)

	if before != 1 {
		t.Errorf("the copy made %d fetches before its back-off ended; want 1", before)
	}
}

func TestRun_RefusesAnUnsafeConfigurationBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, cfg *sender.Config)
	}{
		{"an origin that is not https", func(_ *testing.T, cfg *sender.Config) {
			cfg.Origin = strings.Replace(cfg.Origin, "https://", "http://", 1)
		}},
		{"a code with no key file to keep the key in", func(_ *testing.T, cfg *sender.Config) { cfg.KeyFile = "" }},
		{"a stored key file others can read", func(t *testing.T, cfg *sender.Config) {
			require(t, os.WriteFile(cfg.KeyFile, []byte(`{}`), 0o644) == nil, "writing the key file")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			fake := &kittest.FakeResource{}
			op := newTestOperator(t, fake, fake)
			cfg := platform.config("code-1", keyFile(t))
			tc.mutate(t, &cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			err := sender.Run(ctx, op.h, cfg)

			if err == nil || errors.Is(err, context.DeadlineExceeded) || platform.agentRequests() != 0 {
				t.Errorf("Run = %v after %d agent requests; want a refusal before any request", err, platform.agentRequests())
			}
		})
	}
}

func require(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}
