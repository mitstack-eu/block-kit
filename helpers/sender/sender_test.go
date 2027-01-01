// Package sender_test drives the fetch loop against a fake of the platform's agent routes, with an operator built on the kit's handler.
package sender_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	"github.com/mitstack-eu/block-kit/helpers/claim"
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

func newPlainOperator(t *testing.T, mutate ...func(*handler.Config)) *testOperator {
	fake := &kittest.FakeResource{}
	return newTestOperator(t, fake, fake, mutate...)
}

func newTestOperator(t *testing.T, r handler.Resource, observer handler.Observer, mutate ...func(*handler.Config)) *testOperator {
	t.Helper()
	s := kittest.NewSigner(t, "kid-1", 7)
	cfg := handler.Config{Resource: r, Manifest: []byte(testManifest), JWKSURL: s.JWKSServer(t),
		Observers: map[string]handler.Observer{"r": observer}}
	for _, m := range mutate {
		m(&cfg)
	}
	h, err := handler.New(cfg)
	require(t, err == nil, "handler.New: %v", err)
	at := time.Now()
	if cfg.Now != nil {
		at = cfg.Now()
	}
	return &testOperator{t: t, signer: s, h: h, at: at}
}

func (o *testOperator) obo(subscriptionID, orgID, appID string) string {
	o.t.Helper()
	tok, err := webhook.MintOBO(o.signer.Private, o.signer.Kid,
		webhook.OBOClaims{Audience: "test-block", OrgID: orgID, AppID: appID, SubscriptionID: subscriptionID}, time.Hour, o.at)
	require(o.t, err == nil, "minting an OBO token: %v", err)
	return tok
}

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

func (o *testOperator) call(body []byte) (int, []byte) {
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, o.signer.HookRequest(o.t, "/hook", body))
	return rec.Code, rec.Body.Bytes()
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

func runForAtMostFiveSeconds(h http.Handler, cfg sender.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return sender.Run(ctx, h, cfg)
}

func keyFile(t *testing.T) string {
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
	require(t, err == nil, "the result's body %q is not base64: %v", encoded, err)
	return int(status), body
}

// heldResource holds each Ensure until the test releases it, so a job stays in flight.
type heldResource struct {
	*kittest.FakeResource
	started chan struct{}
	release chan struct{}
}

func newHeldOperator(t *testing.T) (*heldResource, *testOperator) {
	held := &heldResource{FakeResource: &kittest.FakeResource{}, started: make(chan struct{}, 64), release: make(chan struct{})}
	return held, newTestOperator(t, held, held.FakeResource)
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

func await(t *testing.T, arrived <-chan struct{}, n int, what string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for range n {
		select {
		case <-arrived:
		case <-deadline:
			t.Fatalf("fewer than %d %s within five seconds", n, what)
		}
	}
}

func TestRun_AnOperatorGivenNeitherACodeNorATokenFileStartsNoSenderNamingBothAndServesTodaysCallUnchanged(t *testing.T) {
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
	op := newPlainOperator(t)
	cfg := sender.ConfigFromEnv(env(map[string]string{"MITSTACK_API_ORIGIN": platform.srv.URL, "MITSTACK_SENDER_KEY_FILE": keyFile(t),
		"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}))
	cfg.Client = platform.srv.Client()
	logged := captureLog(&cfg)

	err := runForAtMostFiveSeconds(op.h, cfg)
	status, raw := op.call(op.body(map[string]any{"eventsCallback": map[string]any{
		"url": callback.URL + "/v1/webhooks/operator-events", "token": "evt-token"}}))

	require(t, err == nil, "Run with no enrolment inside a Kubernetes service = %v; want nil, returned on its own", err)
	require(t, logged.has("sender: no enrolment", sender.EnrolmentCodeSetting, sender.TokenFileSetting),
		"the copy logged %q; want a line opening %q that names both %s and %s", logged.all(), "sender: no enrolment", sender.EnrolmentCodeSetting, sender.TokenFileSetting)
	resp, decodeErr := contract.DecodeResponse(raw)
	require(t, status == http.StatusOK && decodeErr == nil && !resp.Pending, "today's subscribe answered %d %s; want 200 with a settled answer", status, raw)
	mu.Lock()
	defer mu.Unlock()
	require(t, slices.Equal(posted, []string{"/v1/webhooks/operator-events completed"}), "today's callback took %q; want its completed event alone", posted)
	require(t, platform.agentRequests() == 0, "the copy with no enrolment made %d requests to /v1/agent/*; want 0", platform.agentRequests())
}

func TestRun_AnOperatorWithACodeBesideATokenFileInsideAKubernetesServiceEnrolsWithTheCodeAndKeyAloneAndFetchesAJobByItsEnrolmentAlone(t *testing.T) {
	platform := newFakePlatform(t, "code-1", clusterToken)
	op := newPlainOperator(t)
	path := keyFile(t)
	cfg := sender.ConfigFromEnv(env(map[string]string{"MITSTACK_API_ORIGIN": platform.srv.URL, "MITSTACK_ENROLMENT_CODE": "code-1",
		sender.TokenFileSetting: tokenFile(t, clusterToken), "MITSTACK_SENDER_KEY_FILE": path, "KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}))
	cfg.Client = platform.srv.Client()
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, cfg)
	result := platform.nextMessage("result")

	status, body := resultOf(t, result)
	resp, err := contract.DecodeResponse(body)
	require(t, result["job"] == "job_1" && result["claim"] == 1.0 && status == http.StatusOK && err == nil && !resp.Pending, "the copy answered %v with %d %s; want job_1 under claim 1 answered 200 and settled", result, status, body)
	enrols := platform.requests("/v1/agent/enrol")
	require(t, len(enrols) == 1 && len(enrols[0].body) == 2 && enrols[0].body["code"] == "code-1" && enrols[0].body["publicKey"] != nil && enrols[0].auth == "", "the copy enrolled with %v; want one enrolment carrying the code and public key alone, and no Authorization", enrols)
	for _, r := range platform.requests("") {
		carried := fmt.Sprint(r.header) + string(r.raw)
		require(t, slices.Contains([]string{"/v1/agent/enrol", "/v1/agent/fetch", "/v1/agent/send"}, r.path) && !strings.Contains(carried, "serviceaccount") && !strings.Contains(carried, "eyJhbGciOiJSUzI1NiIs") && !strings.Contains(carried, clusterToken),
			"the copy sent %s with %s; want only the three agent routes and no service-account token", r.path, carried)
		require(t, r.path != "/v1/agent/fetch" || len(r.raw) == 0 && r.query == "" && r.enrolment == "enr_1", "a fetch carried body %q and query %q under enrolment %q; want neither, under enr_1's token alone", r.raw, r.query, r.enrolment)
	}
	info, statErr := os.Stat(path)
	require(t, statErr == nil && info.Mode().Perm() == 0o600, "the stored key file is %v, %v; want it written with mode 0600", info, statErr)
}

func TestRun_ACopyRestartedAfterItsCodesHourKeepsItsEnrolmentAndEnrolsAgainOnlyWithANewCode(t *testing.T) {
	platform := newFakePlatform(t, "code-1", "code-2")
	op := newPlainOperator(t)
	path := keyFile(t)
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))
	stop := startSender(t, op.h, platform.config("code-1", path))
	platform.nextMessage("result")
	require(t, stop() == nil, "the first run did not end cleanly")
	platform.mu.Lock()
	platform.codes["code-1"] = false
	platform.mu.Unlock()

	platform.placeAfterStop(op.job("job_2", op.body(map[string]any{"idempotencyKey": "idem-2"})))
	stop = startSender(t, op.h, platform.config("code-1", path))
	restarted := platform.nextMessage("result")
	require(t, stop() == nil, "the restarted run did not end cleanly")
	restartEnrols := len(platform.requests("/v1/agent/enrol"))
	platform.placeAfterStop(op.job("job_3", op.body(map[string]any{"idempotencyKey": "idem-3"})))
	startSender(t, op.h, platform.config("code-2", path))
	result := platform.nextMessage("result")

	require(t, restarted["job"] == "job_2" && restartEnrols == 1, "the restart with the expired code answered %v after %d enrolments; want job_2 after 1, since its stored key keeps its enrolment", restarted, restartEnrols)
	fetches := platform.requests("/v1/agent/fetch")
	require(t, result["job"] == "job_3" && fetches[len(fetches)-1].enrolment == "enr_2", "the copy given code-2 answered %v and last fetched under %q; want job_3 under a new enrolment enr_2", result, fetches[len(fetches)-1].enrolment)
}

func TestRun_ACopyWhoseStoredKeyIsGoneAndWhoseCodeHasExpiredLogsItNeedsANewCodeAndMakesNoFetch(t *testing.T) {
	platform := newFakePlatform(t)
	op := newPlainOperator(t)
	cfg := platform.config("code-expired", keyFile(t))
	logged := captureLog(&cfg)

	err := runForAtMostFiveSeconds(op.h, cfg)

	require(t, errors.Is(err, sender.ErrEnrolmentRefused) && !strings.Contains(err.Error(), "code-expired"), "Run = %v; want ErrEnrolmentRefused, never quoting the code", err)
	require(t, logged.has("new enrolment code"), "the copy logged %q; want a line saying it needs a new enrolment code", logged.all())
	require(t, len(platform.requests("/v1/agent/fetch")) == 0, "the copy made %d fetches; want 0", len(platform.requests("/v1/agent/fetch")))
}

const clusterToken, rotatedClusterToken = "cluster-token-first", "cluster-token-rotated"

func tokenFile(t *testing.T, token string) string {
	path := filepath.Join(t.TempDir(), "token")
	require(t, os.WriteFile(path, []byte(token+"\n"), 0o600) == nil, "writing the token file %s", path)
	return path
}

func TestRun_ATokenCopyRefusedAtEnrolmentOrIdledOutForSevenDaysEnrolsAgainWithTheTokenReadAfreshAndLogsNoToken(t *testing.T) {
	for _, tc := range []struct {
		name        string
		refuse      func(p *fakePlatform)
		servedUnder string
	}{
		{"its token refused at enrolment", func(p *fakePlatform) { p.enrolAnswers = []int{http.StatusUnauthorized} }, "enr_1"},
		{"its enrolment idle for seven days, refused at fetch", func(p *fakePlatform) { p.fetchAnswers = []int{http.StatusUnauthorized} }, "enr_2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform := newFakePlatform(t, clusterToken, rotatedClusterToken)
			tc.refuse(platform)
			op := newPlainOperator(t)
			path, file, clock := keyFile(t), tokenFile(t, clusterToken), newFakeClock()
			// The kubelet renews the token in place, here as the platform refuses the old one.
			platform.answeringAtOnce = func() {
				if err := os.WriteFile(file, []byte(rotatedClusterToken), 0o600); err != nil {
					t.Errorf("rotating the token file: %v", err)
				}
			}
			cfg := platform.tokenConfig(file, path)
			cfg.Clock = clock
			logged := captureLog(&cfg)
			platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

			stop := startSender(t, op.h, cfg)
			clock.fire(t, sender.FirstBackOff)
			result := platform.nextMessage("result")
			err := stop()

			enrols, fetches := platform.requests("/v1/agent/enrol"), platform.requests("/v1/agent/fetch")
			require(t, len(enrols) == 2 && enrols[1].body["serviceAccountToken"] == rotatedClusterToken && result["job"] == "job_1" && fetches[len(fetches)-1].enrolment == tc.servedUnder,
				"the copy enrolled with %v and answered %v; want a second enrolment with the rotated token, then job_1 answered under %s", enrols, result, tc.servedUnder)
			require(t, logged.has("401", "queued answer 401"), "the copy logged %q; want a line quoting the platform's 401 and its reason", logged.all())
			stored, _ := os.ReadFile(path)
			for _, held := range append(logged.all(), fmt.Sprint(err), string(stored)) {
				require(t, len(stored) > 0 && !strings.Contains(held, "cluster-token"), "%q holds a cluster token; want none in a log line, the run's error or the stored key file", held)
			}
		})
	}
}

func TestRun_ATokenCopyRestartedKeepsItsStoredEnrolmentAndOneOfANewReleaseEnrolsAgain(t *testing.T) {
	platform := newFakePlatform(t, clusterToken)
	op := newPlainOperator(t)
	upgraded := newPlainOperator(t, func(c *handler.Config) {
		c.Manifest = []byte(strings.Replace(testManifest, "version: 1.0.0", "version: 1.1.0", 1))
	})
	cfg := platform.tokenConfig(tokenFile(t, clusterToken), keyFile(t))
	for i, h := range []*testOperator{op, op, upgraded} {
		platform.placeAfterStop(h.job(fmt.Sprintf("job_%d", i), h.body(map[string]any{"idempotencyKey": fmt.Sprintf("idem-%d", i)})))
		stop := startSender(t, h.h, cfg)
		platform.nextMessage("result")
		require(t, stop() == nil, "run %d did not end cleanly", i)
	}

	enrols := platform.requests("/v1/agent/enrol")
	require(t, len(enrols) == 2 && enrols[0].body["version"] == "1.0.0" && enrols[1].body["version"] == "1.1.0",
		"three runs enrolled with %v; want the restart of 1.0.0 to keep its enrolment, and 1.1.0 to enrol again naming its version", enrols)
}

func TestRun_ATokenEnrolmentRefusedForItsReleaseEndsTheRunQuotingThePlatformAndNotTheToken(t *testing.T) {
	platform := newFakePlatform(t, clusterToken)
	platform.enrolAnswers = []int{http.StatusUnprocessableEntity}

	err := runForAtMostFiveSeconds(newPlainOperator(t).h, platform.tokenConfig(tokenFile(t, clusterToken), keyFile(t)))

	require(t, err != nil && strings.Contains(err.Error(), "queued answer 422") && !strings.Contains(err.Error(), clusterToken) && platform.agentRequests() == 1,
		"Run = %v after %d agent requests; want the one enrolment's 422 reason quoted and no token", err, platform.agentRequests())
}

func TestRun_TheEnrolRequestByCodeAndByTokenMatchesTheGoldenCopyOfThePlatformsSchema(t *testing.T) {
	var golden struct {
		Source struct{ Commit string }
		Schema struct {
			Required             []string
			AdditionalProperties bool
			Properties           map[string]struct{ Type string }
		}
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "agent-enrol-request.golden.json"))
	require(t, err == nil && json.Unmarshal(raw, &golden) == nil && len(golden.Source.Commit) == 40 && !golden.Schema.AdditionalProperties && len(golden.Schema.Properties) > 0,
		"the golden copy decodes as %+v (%v); want a full platform commit SHA and a closed schema", golden, err)
	for _, form := range []string{"code-1", clusterToken} {
		platform := newFakePlatform(t, form)
		cfg := platform.config(form, keyFile(t))
		if form == clusterToken {
			cfg = platform.tokenConfig(tokenFile(t, form), "")
		}

		startSender(t, newPlainOperator(t).h, cfg)
		await(t, platform.fetches, 1, "fetches reached the platform")

		body := platform.requests("/v1/agent/enrol")[0].body
		for name, value := range body {
			_, isText := value.(string)
			require(t, golden.Schema.Properties[name].Type == "string" && isText, "the enrol request carries %s = %v, which the platform's schema at %s does not declare a string", name, value, golden.Source.Commit)
		}
		for _, name := range golden.Schema.Required {
			_, sent := body[name]
			require(t, sent, "the enrol request carries no %s, which the platform's schema at %s requires", name, golden.Source.Commit)
		}
	}
}

// chattyResource reports progress naming a secret value its request carries, as a careless block might.
type chattyResource struct{ *kittest.FakeResource }

const chattyCut = "the bearer of the code sent Bearer [REDACTED], connecting with [REDACTED] now"

const secret = "hunter2-database-password"

func (r chattyResource) Ensure(ctx context.Context, d contract.Desired) error {
	_ = events.EmitProgress(ctx, "the bearer of the code sent Bearer abc1234, connecting with "+d.SecretInputs["dbPassword"]+" now")
	return r.FakeResource.Ensure(ctx, d)
}

func TestRun_AJobCarryingASecretValueHasItCutFromItsProgressTextBeforeItIsSent(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, chattyResource{fake}, fake)
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1", "secretInputs": map[string]any{"dbPassword": secret}})))

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	progress := platform.nextMessage("progress")

	require(t, progress["text"] == chattyCut && progress["job"] == "job_1" && progress["claim"] == 1.0, "the progress message was %v; want job_1 under claim 1 with text %q", progress, chattyCut)
	for _, r := range platform.requests("/v1/agent/send") {
		kittest.AssertNoSecret(t, "a message the copy sent", string(r.raw), secret)
	}
}

func TestRun_ALogsJobIsAnsweredByTheLogsHandlerWithinTenSeconds(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	var deadline time.Time
	var hasDeadline bool
	op := newPlainOperator(t, func(c *handler.Config) {
		c.Manifest = []byte(logsManifest)
		c.SubscriptionLogs = func(ctx context.Context, _ contract.Desired) ([]string, error) {
			deadline, hasDeadline = ctx.Deadline()
			return []string{"line one"}, nil
		}
	})
	platform.place(op.job("job_1", op.body(map[string]any{"operation": "logs", "idempotencyKey": "idem-logs", "filters": map[string]any{"limit": 10}})))

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	status, body := resultOf(t, platform.nextMessage("result"))

	require(t, status == http.StatusOK && strings.Contains(string(body), "line one"), "the logs job answered %d %s; want 200 carrying the subscription's lines", status, body)
	left := time.Until(deadline)
	require(t, hasDeadline && left > 0 && left <= sender.LogsDeadline, "the logs handler ran with deadline set %v and %v left; want at most %v", hasDeadline, left, sender.LogsDeadline)
}

func TestRun_ACopyHoldingEightJobsAsksForNoNinth(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	held, op := newHeldOperator(t)
	for i := 1; i <= sender.MaxJobs+1; i++ {
		platform.place(op.job(fmt.Sprintf("job_%d", i), op.body(map[string]any{
			"subscriptionId": fmt.Sprintf("sub-%d", i), "idempotencyKey": fmt.Sprintf("idem-%d", i)})))
	}

	startSender(t, op.h, platform.config("code-1", keyFile(t)))
	await(t, held.started, sender.MaxJobs, "jobs reached the operator")
	held.release <- struct{}{}
	platform.nextMessage("result")
	await(t, held.started, 1, "jobs reached the operator")
	for range sender.MaxJobs {
		held.release <- struct{}{}
	}

	platform.mu.Lock()
	defer platform.mu.Unlock()
	require(t, !platform.fetchedWhileFull, "the copy fetched while it held %d unanswered jobs; want no fetch until it answers one", sender.MaxJobs)
}

func TestRun_ALongJobHasItsClaimRenewedEveryTwentySecondsHoweverSlowTheAnswerAndItsRefusedResultSentAgain(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.renewHold, platform.renewsHeld = make(chan struct{}), make(chan struct{}, 8)
	platform.refuse, platform.retryAfter = map[string][]int{"result": {http.StatusServiceUnavailable, http.StatusTooManyRequests}}, "7"
	held, op := newHeldOperator(t)
	cfg, clock := platform.clockedConfig(t, "code-1")
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, cfg)
	await(t, held.started, 1, "jobs reached the operator")
	for range 2 {
		clock.fire(t, sender.RenewEvery)
		await(t, platform.renewsHeld, 1, "renewals reached the platform while none was answered")
	}
	close(platform.renewHold)
	clock.awaitRenewed(t)
	for range 2 {
		clock.fire(t, sender.RenewEvery)
	}
	for i := range 4 {
		r := platform.nextMessage("renew")
		require(t, r["job"] == "job_1" && r["claim"] == 1.0, "renewal %d was %v; want job_1 under claim 1", i+1, r)
	}
	held.release <- struct{}{}
	clock.fire(t, sender.FirstBackOff)
	clock.fire(t, 7*time.Second)
	result := platform.nextMessage("result")

	require(t, result["job"] == "job_1", "the long job's result was %v; want job_1's, sent again after its refusal", result)
	sent := platform.requests("/v1/agent/send")
	require(t, sent[len(sent)-2].conn != sent[len(sent)-3].conn, "the result answered 503 was sent again over the connection it was refused on; want a new one")
}

func TestRun_ARenewalItsJobsAnswerCutsShortKeepsTheConnection(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.srv = platform.startServer("HTTP/2.0")
	platform.renewHold, platform.renewsHeld = make(chan struct{}), make(chan struct{}, 8)
	held, op := newHeldOperator(t)
	cfg, clock := platform.clockedConfig(t, "code-1")
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, cfg)
	clock.fire(t, sender.RenewEvery)
	await(t, platform.renewsHeld, 1, "renewals reached the platform")
	held.release <- struct{}{}
	platform.nextMessage("result")

	sent := platform.requests("/v1/agent/send")
	require(t, sent[len(sent)-1].conn == sent[0].conn, "the renewal went out over %s and the result over %s; want one connection", sent[0].conn, sent[len(sent)-1].conn)
}

func TestRun_AJobWhoseRenewalIsAnswered409IsStopped(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.refuse = map[string][]int{"renew": {http.StatusConflict}}
	held, op := newHeldOperator(t)
	cfg, clock := platform.clockedConfig(t, "code-1")
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, op.h, cfg)
	await(t, held.started, 1, "jobs reached the operator")
	clock.fire(t, sender.RenewEvery)

	require(t, platform.nextMessage("result")["job"] == "job_1", "the result was not job_1's")
}

func TestRun_AJobNothingRenewsStopsFiveSecondsBeforeItsClaimEndsWithItsHangingProviderCallAndSendsNoResult(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.renewHold, platform.renewsHeld = make(chan struct{}), make(chan struct{}, 8)
	proceed, called, cut, cleaning := make(chan struct{}), make(chan struct{}, 1), make(chan struct{}, 1), make(chan error, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		called <- struct{}{}
		<-r.Context().Done()
		cut <- struct{}{}
	}))
	t.Cleanup(provider.Close)
	op := newTestOperator(t, &kittest.FakeResource{}, &kittest.FakeResource{})
	cfg, clock := platform.clockedConfig(t, "code-1")
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

	startSender(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Mitstack-Idempotency-Key") == "idem-2" {
			return
		}
		<-proceed
		_ = events.EmitProgress(r.Context(), "calling the provider")
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, provider.URL, nil)
		_, _ = http.DefaultClient.Do(req)
		cleanUp, end := claim.CleanUp(r.Context(), time.Minute)
		defer end()
		cleaning <- cleanUp.Err()
	}), cfg)
	clock.fire(t, sender.RenewEvery)
	await(t, platform.renewsHeld, 1, "renewals reached the platform")
	clock.offset.Add(int64(2 * time.Second))
	close(proceed)
	await(t, called, 1, "calls reached the provider")
	clock.offset.Add(int64(5 * time.Second))
	platform.renewHold <- struct{}{}
	platform.nextMessage("renew")
	clock.fire(t, sender.RenewEvery)
	await(t, platform.renewsHeld, 1, "renewals reached the platform")
	// The event sent at 22 seconds counts, not the renewal sent at 20 and answered at 27, so at 47 the copy has 30 left to 77.
	clock.fire(t, 30*time.Second)
	await(t, cut, 1, "provider calls were cut off")
	require(t, <-cleaning != nil, "the handler's clean-up may still call the provider; want it ended with the claim")

	platform.place(op.job("job_2", op.body(map[string]any{"subscriptionId": "sub-2", "idempotencyKey": "idem-2"})))
	result := platform.nextMessage("result")
	require(t, result["job"] == "job_2", "the copy sent %v; want no result for the job it stopped, which the platform hands on", result)
}

func TestRun_RefusedEventsAreLoggedAndOpenOneNewConnectionASecondOnlyAfterA5xxAndAJobWhoseBodyDoesNotDecodeSendsNoEventText(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.refuse = map[string][]int{"progress": {http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusBadRequest, http.StatusTemporaryRedirect}}
	cfg, clock := platform.clockedConfig(t, "code-1")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The next fetch is held by now, so it takes no connection the events could use.
		<-platform.fetches
		<-platform.fetches
		for _, later := range []time.Duration{0, 0, 0, sender.FirstBackOff, sender.FirstBackOff, sender.FirstBackOff} {
			clock.offset.Add(int64(later))
			_ = events.EmitProgress(r.Context(), "dialled with hunter2 as its password")
		}
		w.WriteHeader(http.StatusBadRequest)
	})
	platform.place(fakeJob{Job: "job_1", Claim: 1, Operation: "subscribe", Body: []byte("not a request")})
	logged := captureLog(&cfg)

	startSender(t, h, cfg)
	progress := platform.nextMessage("progress")
	platform.nextMessage("result")

	require(t, progress["text"] == "[REDACTED]", "the job whose body does not decode sent progress text %q; want it cut whole", progress["text"])
	require(t, logged.has("job_1", "progress"), "the copy logged %q; want a line naming job_1's refused progress", logged.all())
	sent := platform.requests("/v1/agent/send")
	require(t, sent[1].conn != sent[0].conn && sent[2].conn == sent[1].conn && sent[3].conn != sent[2].conn, "three events answered 503 at once and one a second later went out over %s, %s, %s and %s; want a new connection for the second and the fourth", sent[0].conn, sent[1].conn, sent[2].conn, sent[3].conn)
	require(t, sent[4].conn == sent[3].conn && sent[5].conn == sent[3].conn, "events answered 400 and 307 and the next, a second apart, went out over %s, %s and %s; want one connection", sent[3].conn, sent[4].conn, sent[5].conn)
}

func TestRun_AHandlerThatPanicsHasItsJobAnswered500AndItsPanicLoggedWithoutTheJobsSecrets(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	op := newTestOperator(t, &kittest.FakeResource{}, &kittest.FakeResource{})
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1", "secretInputs": map[string]any{"dbPassword": secret}})))
	cfg := platform.config("code-1", keyFile(t))
	logged := captureLog(&cfg)

	startSender(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("dialled with " + secret) }), cfg)
	status, _ := resultOf(t, platform.nextMessage("result"))

	require(t, status == http.StatusInternalServerError, "the panicking job answered %d; want 500", status)
	require(t, logged.has("job_1", "panicked", "dialled with [REDACTED]"), "the copy logged %q; want the panic logged with the job's secret cut", logged.all())
}

func TestRun_AResultHasTheJobsSecretsCutFromItsTextAndCarriesItsOutputsAsTheHandlerWroteThem(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	op := newTestOperator(t, &kittest.FakeResource{}, &kittest.FakeResource{})
	platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1", "secretInputs": map[string]any{"dbPassword": secret}})))
	answer, _ := json.Marshal(contract.Response{Outputs: map[string]string{"host": "db"}, SecretOutputs: map[string]string{"password": secret},
		Error: "dialled with " + secret, StatusDetail: "at " + secret, LastError: "was " + secret, Resources: map[string]contract.ResourceOutcome{"r": {Ensure: &contract.CallOutcome{
			Error: "refused " + secret, StatusDetail: "at " + secret, Degraded: &contract.Degraded{Cause: "lost " + secret, Detail: "since " + secret}, Findings: []contract.Finding{{Kind: contract.FindingBlocker, Text: "uses " + secret, Fix: "rotate " + secret}}},
			Observe: &contract.CallOutcome{State: contract.Present, OperatorMessage: &contract.OperatorMessage{Title: "open " + secret, Text: "holds " + secret, WhoActs: contract.UserActs,
				Link: &contract.MessageLink{URL: "https://github.com/" + secret + "?secret=ITS_NAME&tab=2", Label: "see " + secret}}}}}})

	startSender(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(answer) }), platform.config("code-1", keyFile(t)))
	_, body := resultOf(t, platform.nextMessage("result"))

	var got contract.Response
	require(t, json.Unmarshal(body, &got) == nil && got.Resources["r"].Ensure != nil, "the result body %s does not decode", body)
	require(t, strings.Count(string(body), secret) == 1, "the result carried %s; want the secret in its secret output alone", body)
	require(t, got.Resources["r"].Observe.OperatorMessage.Link.URL == "https://github.com/[REDACTED]?secret=ITS_NAME&tab=2", "the result carried %s; want the link whole but for the secret", body)
	require(t, got.SecretOutputs["password"] == secret && got.Outputs["host"] == "db", "the result carried outputs %v and secret outputs %v; want them as the handler wrote them", got.Outputs, got.SecretOutputs)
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
			atTime := func(c *handler.Config) { c.Now = func() time.Time { return at } }
			today, fetchedOp := newTestOperator(t, todays, todays, atTime), newTestOperator(t, fetched, fetched, atTime)
			fields["obo"] = today.obo(fields["subscriptionId"].(string), fields["orgId"].(string), fields["appId"].(string))
			body, _ := json.Marshal(fields)
			wantStatus, wantBody := today.call(body)
			platform := newFakePlatform(t, "code-1")
			platform.place(fetchedOp.job("job_1", body))

			startSender(t, fetchedOp.h, platform.config("code-1", keyFile(t)))
			status, got := resultOf(t, platform.nextMessage("result"))

			require(t, status == wantStatus && bytes.Equal(got, wantBody), "the fetched %s answered %d %s; want what today's call answered, %d %s", name, status, got, wantStatus, wantBody)
		})
	}
}

func TestRun_AFetchOrEnrolmentIsAskedAgainOnceItsWaitEndsAndOverANewConnectionOnlyWhenThePlatformCouldNotAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, retryAfter string
		fetch, enrol     []int
		wait             time.Duration
		opensNew         bool
	}{
		{"a fetch answered 503 opens a new one", "", []int{http.StatusServiceUnavailable}, nil, sender.FirstBackOff, true},
		{"a fetch answered 500 opens a new one", "", []int{http.StatusInternalServerError}, nil, sender.FirstBackOff, true},
		{"a fetch cut off with no answer opens a new one", "", []int{cutOff}, nil, sender.FirstBackOff, true},
		{"an enrolment answered 503 opens a new one", "", nil, []int{http.StatusServiceUnavailable}, sender.FirstBackOff, true},
		{"a fetch empty at once keeps its own", "", []int{http.StatusNoContent}, nil, sender.FirstBackOff, false},
		{"a fetch answered 429 naming no wait keeps its own", "", []int{http.StatusTooManyRequests}, nil, sender.FirstBackOff, false},
		{"a fetch answered 429 naming seven seconds keeps its own", "7", []int{http.StatusTooManyRequests}, nil, 7 * time.Second, false},
		{"an enrolment answered 429 naming seven seconds keeps its own", "7", nil, []int{http.StatusTooManyRequests}, 7 * time.Second, false},
		{"a fetch answered 429 naming a day waits the longest wait", "86400", []int{http.StatusTooManyRequests}, nil, sender.LongestRetryAfter, false},
	} {
		for _, proto := range protocols {
			t.Run(tc.name+" over "+proto, func(t *testing.T) {
				platform := newFakePlatform(t, "code-1")
				platform.srv = platform.startServer(proto)
				platform.fetchAnswers, platform.enrolAnswers, platform.retryAfter = tc.fetch, tc.enrol, tc.retryAfter
				cfg, clock := platform.clockedConfig(t, "code-1")

				startSender(t, newPlainOperator(t).h, cfg)
				endWait := clock.awaitAsked(t, tc.wait)
				await(t, platform.fetches, len(tc.fetch), "fetches reached the platform")
				select {
				case <-platform.fetches:
					t.Fatalf("a fetch reached the platform before the wait of %v ended; want none", tc.wait)
				case <-time.After(50 * time.Millisecond):
				}
				endWait()
				await(t, platform.fetches, 1, "fetches reached the platform")

				asked := platform.requests("")
				require(t, len(asked) == 3 && asked[2].proto == proto && (asked[2].conn != asked[0].conn) == tc.opensNew, "the copy made %d requests, the first over %s and the third over %s in %s; want 3 in %s, and a new connection: %v", len(asked), asked[0].conn, asked[2].conn, asked[2].proto, proto, tc.opensNew)
				platform.awaitOpen(1)
			})
		}
	}
}

func TestRun_ACopyWhoseHeldFetchIsRefusedFetchesNextFromTheMovedAddressAndItsJobInFlightDeliversItsResult(t *testing.T) {
	for i := range 4 {
		proto, proxied := protocols[i%2], i > 1
		t.Run(fmt.Sprintf("%s, through a proxy %v", proto, proxied), func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			platform.renewHold, platform.renewsHeld = make(chan struct{}), make(chan struct{}, 8)
			platform.refuse = map[string][]int{"renew": {http.StatusServiceUnavailable}}
			platform.srv = platform.startServer(proto)
			moved := platform.startServer(proto).Listener.Addr().String()
			held, op := newHeldOperator(t)
			cfg, clock := platform.clockedConfig(t, "code-1")
			renewalRefused := make(chan struct{}, 8)
			cfg.Logf = func(format string, args ...any) {
				if strings.Contains(fmt.Sprintf(format, args...), "renewing job job_1: the platform could not answer: the platform answered 503") {
					renewalRefused <- struct{}{}
				}
			}
			var address atomic.Value
			address.Store(platform.srv.Listener.Addr().String())
			dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, address.Load().(string))
			}
			transport := cfg.Client.Transport.(*http.Transport)
			transport.DialContext = dial
			if proxied {
				transport.DialContext, transport.Proxy = nil, http.ProxyURL(tunnelling(t, dial))
			}
			platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1"})))

			startSender(t, op.h, cfg)
			await(t, platform.fetches, 2, "fetches reached the platform")
			clock.fire(t, sender.RenewEvery)
			await(t, platform.renewsHeld, 1, "renewals reached the platform")
			address.Store(moved)
			platform.heldAnswers <- http.StatusServiceUnavailable
			clock.fire(t, sender.FirstBackOff)
			await(t, platform.fetches, 1, "fetches reached the platform")

			next := platform.requests("/v1/agent/fetch")[2]
			require(t, next.server == moved && next.proto == proto, "the fetch after the refusal reached %s in %s; want the moved address %s in %s", next.server, next.proto, moved, proto)
			platform.renewHold <- struct{}{}
			await(t, renewalRefused, 1, "refused renewals were logged")
			// The new connection is old enough here for a refusal of its own to replace it.
			clock.offset.Add(int64(sender.FirstBackOff))
			held.release <- struct{}{}
			status, body := resultOf(t, platform.nextMessage("result"))
			require(t, status == http.StatusOK, "the job in flight as the fetch was refused answered %d %s; want 200", status, body)
			sent := platform.requests("/v1/agent/send")
			require(t, proto == "HTTP/1.1" || sent[len(sent)-1].conn == next.conn, "a renewal refused over the old connection moved the result off the new one, %s, to %s", next.conn, sent[len(sent)-1].conn)
		})
	}
}

func TestRun_ACopyOpensConnectionsOfItsOwnAndLeavesTheProcessesAndItsCallersOpen(t *testing.T) {
	// Every test server holds one certificate, so the first one's client trusts them all.
	process, trusting := http.DefaultTransport, newFakePlatform(t).startServer("HTTP/2.0").Client().Transport.(*http.Transport)
	t.Cleanup(func() { http.DefaultTransport = process })
	http.DefaultTransport = trusting
	unset := &http.Transport{}
	unset.Clone() // This makes net/http choose HTTP/2 as a first request does, which it would not once the trust is set.
	unset.TLSClientConfig.RootCAs = trusting.TLSClientConfig.RootCAs
	hook := func(string, *tls.Conn) http.RoundTripper { t.Error("the copy called its caller's hook"); return nil }
	hooked := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: unset.TLSClientConfig.RootCAs, NextProtos: []string{"h2"}}, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{"h2": hook}}
	for _, tc := range []struct {
		name     string
		client   *http.Client
		opensNew bool
	}{
		{"no client", nil, true},
		{"a transport with nothing set but whom it trusts", &http.Client{Transport: unset}, true},
		{"a transport whose HTTP/2 hook reaches its caller's connections", &http.Client{Transport: hooked}, true},
		{"a caller's own type of transport goes on serving", &http.Client{Transport: struct{ http.RoundTripper }{trusting}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			platform.srv = platform.startServer("HTTP/2.0")
			platform.fetchAnswers = []int{http.StatusServiceUnavailable}
			cfg, clock := platform.clockedConfig(t, "code-1")
			cfg.Client = tc.client
			processCalls := func() string {
				resp, err := http.Get(platform.srv.URL + "/process")
				require(t, err == nil && resp.Body.Close() == nil, "the process's own call: %v", err)
				calls := platform.requests("/process")
				return calls[len(calls)-1].conn
			}

			before := processCalls()
			startSender(t, newPlainOperator(t).h, cfg)
			clock.fire(t, sender.FirstBackOff)
			await(t, platform.fetches, 2, "fetches reached the platform")
			after, f := processCalls(), platform.requests("/v1/agent/fetch")

			require(t, (f[1].conn != f[0].conn) == tc.opensNew && f[1].proto == "HTTP/2.0", "the copy fetched from %s and then %s in %s; want a new connection: %v, in HTTP/2.0", f[0].conn, f[1].conn, f[1].proto, tc.opensNew)
			require(t, after == before, "the process called from %s and then %s; want its connection kept", before, after)
		})
	}
}

func TestRun_AFetchAnswered403EndsTheRunWithErrReleaseNotAdmittedAndLogsWhy(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	platform.fetchAnswers = []int{http.StatusForbidden}
	cfg := platform.config("code-1", keyFile(t))
	logged := captureLog(&cfg)

	err := runForAtMostFiveSeconds(newPlainOperator(t).h, cfg)

	fetches := len(platform.requests("/v1/agent/fetch"))
	require(t, errors.Is(err, sender.ErrReleaseNotAdmitted) && fetches == 1, "Run = %v after %d fetches; want ErrReleaseNotAdmitted after the one fetch", err, fetches)
	require(t, logged.has("release", "verified"), "the copy logged %q; want a line saying the platform refuses its release as not verified", logged.all())
	platform.awaitOpen(0)
}

func TestRun_AHookJobWhoseHandlerOutlivesItsCallLimitIsAnswered504NamingTheLimitAndItsSlotTakesTheNextJob(t *testing.T) {
	platform := newFakePlatform(t, "code-1")
	stuck := make(chan struct{})
	op := newTestOperator(t, &kittest.FakeResource{}, &kittest.FakeResource{})
	cfg, clock := platform.clockedConfig(t, "code-1")
	for i := 1; i <= sender.MaxJobs; i++ {
		platform.place(op.job(fmt.Sprintf("job_%d", i), op.body(map[string]any{"idempotencyKey": fmt.Sprintf("idem-%d", i), "answerWithin": 30})))
	}
	platform.place(op.job("job_next", op.body(map[string]any{"idempotencyKey": "idem-next"})))

	startSender(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Mitstack-Idempotency-Key") != "idem-next" {
			<-stuck
		}
	}), cfg)
	t.Cleanup(func() { close(stuck) })
	clock.fire(t, 30*time.Second)
	status, body := resultOf(t, platform.nextMessage("result"))
	next := platform.nextMessage("result")
	nextStatus, _ := resultOf(t, next)

	require(t, status == http.StatusGatewayTimeout && strings.Contains(string(body), `"error":"the operator did not answer within 30s"`),
		"the job whose handler never answered was answered %d %s; want 504 with an error naming its 30s limit", status, body)
	require(t, next["job"] == "job_next" && nextStatus == http.StatusOK, "after a stuck job passed its limit the copy answered %v with %d; want job_next answered 200", next["job"], nextStatus)
}

func TestRun_ABackgroundCleanUpGoesOnOnlyWhenThePlatformTookTheAnswerWithinTheCallLimitAndTheClaim(t *testing.T) {
	for name, tc := range map[string]struct{ refusal, wantResult, limit int }{
		"the platform takes the answer and then no event": {0, http.StatusAccepted, 1},
		"the platform says the claim is gone":             {http.StatusConflict, 0, 1},
		"the platform refuses the answer":                 {http.StatusBadRequest, 0, 1},
		"the platform is down until the claim ends":       {http.StatusServiceUnavailable, 0, 1},
		"the call limit passes":                           {0, http.StatusGatewayTimeout, 1},
		"the copy stops":                                  {0, 0, 60},
	} {
		t.Run(name, func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			platform.refuse = map[string][]int{"result": {tc.refusal}, "progress": {http.StatusConflict}}
			op := newPlainOperator(t)
			platform.place(op.job("job_1", op.body(map[string]any{"idempotencyKey": "idem-1", "answerWithin": tc.limit})))
			started := make(chan context.Context, 1)
			cfg, clock := platform.clockedConfig(t, "code-1")

			stop := startSender(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cleanUp, end := claim.CleanUp(context.WithoutCancel(r.Context()), 5*time.Second)
				t.Cleanup(end)
				// The renewal loop asks for its own timers before the time moves, so that none of them is the one fired below.
				for (<-clock.asked).d < 50*time.Second {
				}
				clock.offset.Add(int64(10 * time.Second))
				started <- cleanUp
				if tc.wantResult == http.StatusGatewayTimeout || tc.limit > 1 {
					<-r.Context().Done()
				}
				w.WriteHeader(http.StatusAccepted)
			}), cfg)
			if tc.wantResult != 0 {
				status, body := resultOf(t, platform.nextMessage("result"))
				require(t, status == tc.wantResult && strings.Contains(string(body), "1s") == (status == http.StatusGatewayTimeout), "the job was answered %d %s; want %d, and a 504 that names the 1s limit", status, body, tc.wantResult)
			}
			cleanUp, goesOn := <-started, tc.wantResult == http.StatusAccepted
			if tc.refusal == http.StatusServiceUnavailable {
				clock.fire(t, 45*time.Second)
			}
			if tc.limit > 1 {
				_ = stop()
			}
			if goesOn {
				require(t, events.EmitProgress(cleanUp, "still installing") != nil, "the platform took an event of a job it had an answer to; want it refused")
			} else {
				<-cleanUp.Done()
			}
			require(t, goesOn && cleanUp.Err() == nil || !goesOn && errors.Is(cleanUp.Err(), context.Canceled), "the background clean-up reads %v; want it to go on: %v", cleanUp.Err(), goesOn)
		})
	}
}

func TestRun_TodaysCallCutsEachSecretValueOfTheRequestFromAnEventItPostsToTheCallback(t *testing.T) {
	details := make(chan string, 4)
	callback := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var ev struct{ Status, Detail string }
		_ = json.NewDecoder(r.Body).Decode(&ev)
		if ev.Status == "progress" {
			details <- ev.Detail
		}
	}))
	defer callback.Close()
	fake := &kittest.FakeResource{}
	op := newTestOperator(t, chattyResource{fake}, fake)

	op.call(op.body(map[string]any{"secretInputs": map[string]any{"dbPassword": secret},
		"eventsCallback": map[string]any{"url": callback.URL + "/v1/webhooks/operator-events", "token": "evt-token"}}))

	close(details)
	got := <-details
	require(t, got == chattyCut, "today's callback took progress %q; want %q", got, chattyCut)
}

func TestRun_AnAnswerThatRedirectsOrRefusesTheTokenEndsTheRunAndNoRedirectIsFollowed(t *testing.T) {
	for _, setup := range []func(*fakePlatform){
		func(p *fakePlatform) { p.moved = "/v1/agent/enrol" },
		func(p *fakePlatform) { p.moved = "/v1/agent/fetch" },
		func(p *fakePlatform) { p.fetchAnswers = []int{http.StatusUnauthorized} },
	} {
		platform := newFakePlatform(t, "code-1")
		setup(platform)

		err := runForAtMostFiveSeconds(newPlainOperator(t).h, platform.config("code-1", keyFile(t)))

		moved := len(platform.requests("/moved"))
		require(t, err != nil && !errors.Is(err, context.DeadlineExceeded) && moved == 0, "Run = %v after %d requests to %s's redirect; want an error and none", err, moved, platform.moved)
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
		{"an origin carrying a password", func(_ *testing.T, cfg *sender.Config) {
			cfg.Origin = strings.Replace(cfg.Origin, "https://", "https://user:pw-secret@", 1)
		}},
		{"a code with no key file to keep the key in", func(_ *testing.T, cfg *sender.Config) { cfg.KeyFile = "" }},
		{"a token file that does not exist", func(t *testing.T, cfg *sender.Config) {
			cfg.EnrolmentCode, cfg.TokenFile = "", filepath.Join(t.TempDir(), "gone")
		}},
		{"a token file holding no token", func(t *testing.T, cfg *sender.Config) { cfg.EnrolmentCode, cfg.TokenFile = "", tokenFile(t, " ") }},
		{"a token file with half a release named", func(t *testing.T, cfg *sender.Config) {
			cfg.EnrolmentCode, cfg.TokenFile, cfg.BlockID = "", tokenFile(t, "t"), "b"
		}},
		{"a stored key file others can read", func(t *testing.T, cfg *sender.Config) {
			require(t, os.WriteFile(cfg.KeyFile, []byte(`{}`), 0o644) == nil, "writing the key file")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			platform := newFakePlatform(t, "code-1")
			op := newPlainOperator(t)
			cfg := platform.config("code-1", keyFile(t))
			tc.mutate(t, &cfg)

			err := runForAtMostFiveSeconds(op.h, cfg)

			require(t, err != nil && !errors.Is(err, context.DeadlineExceeded) && platform.agentRequests() == 0 && !strings.Contains(err.Error(), "pw-secret"), "Run = %v after %d agent requests; want a refusal before any request, quoting no password", err, platform.agentRequests())
		})
	}
}

func TestJWKSURLFromEnv_AnswersTheSetAddressElseTheKeySetBeneathAnOriginTheSenderAccepts(t *testing.T) {
	const origin, keys = "https://api.example.test", "https://api.example.test/.well-known/jwks.json"
	cases := []struct {
		name, jwks, origin, want string
		refused                  bool
	}{
		{"a set address is answered unchanged over the origin", "https://k.example.test/k.json", origin, "https://k.example.test/k.json", false},
		{"an origin alone answers the platform's key set beneath it", "", origin, keys, false},
		{"an origin with a trailing slash answers the same key set", "", origin + "/", keys, false},
		{"a blank address counts as unset and answers the key set beneath the origin", " \n", origin, keys, false},
		{"an origin with a query is refused", "", origin + "?x=1", "", true},
		{"neither setting answers nothing, so the handler's own refusal still fires", "", "", "", false},
		{"an origin that is not https is refused", "", "http://api.example.test", "", true},
		{"an origin with a path is refused", "", origin + "/v1", "", true},
		{"an origin carrying a password is refused without quoting it", "", "https://u:pw-secret@api.example.test", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sender.JWKSURLFromEnv(env(map[string]string{sender.JWKSURLSetting: tc.jwks, sender.OriginSetting: tc.origin}))

			require(t, got == tc.want && (err != nil) == tc.refused && (err == nil || !strings.Contains(err.Error(), "pw-secret")), "JWKSURLFromEnv(%q, %q) = %q, %v; want %q, refused %v, quoting no password", tc.jwks, tc.origin, got, err, tc.want, tc.refused)
		})
	}
}

type logLines struct {
	mu    sync.Mutex
	lines []string
}

func captureLog(cfg *sender.Config) *logLines {
	l := &logLines{}
	cfg.Logf = func(format string, args ...any) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.lines = append(l.lines, fmt.Sprintf(format, args...))
	}
	return l
}

func (l *logLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

func (l *logLines) has(words ...string) bool {
	return slices.ContainsFunc(l.all(), func(line string) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(line, w) })
	})
}

func require(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}
