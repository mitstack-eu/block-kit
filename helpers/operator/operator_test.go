// A block's main in one line serves the hook, its log and the health check, calls out through the guard, fetches jobs once enrolled, stops on SIGTERM and names what keeps it from starting.
package operator_test

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/mitstack-eu/block-kit/helpers/operator"
	"github.com/mitstack-eu/block-kit/verify/kittest"
	"github.com/mitstack-eu/block-kit/webhook"
)

const manifest = "apiVersion: mitstack/v1beta\ntype: block\nmetadata:\n  id: one-line-main\n  name: one-line-main\nspec:\n  version: 1.0.0\n  reaches:\n    - api.example.com\n  resources:\n    - { name: role, type: aws.iam-role }\n" +
	"  lifecycle:\n    endpoint: https://one-line-main.example/hook\n    operations: [subscribe, unsubscribe, upgrade, validate]\n    contract: kit/v1\n"

func main() { operator.Main(newConfig) }

func newConfig(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
	if failure := os.Getenv("ONE_LINE_MAIN_FAILS"); failure != "" {
		return handler.Config{}, errors.New(failure)
	}
	return handler.Config{Resource: callingBlock{}, Manifest: []byte(cmp.Or(os.Getenv("ONE_LINE_MAIN_MANIFEST"), manifest)), JWKSURL: jwksURL, Logs: logs,
		Observers: map[string]handler.Observer{"role": callingBlock{}}}, nil
}

// callingBlock calls the one host its manifest declares at each subscribe, and no test deletes it.
type callingBlock struct{ handler.Resource }

func (callingBlock) Ensure(context.Context, contract.Desired) error {
	_, err := http.Get("https://api.example.com/")
	return err
}

func (callingBlock) ObserveResource(context.Context, contract.ResourceRef) (contract.Observation, error) {
	return contract.Observation{State: contract.Absent}, nil
}

func TestMain(m *testing.M) {
	kittest.RunMainWhenAsked(main)
	os.Exit(m.Run())
}

func hookBody(t *testing.T, signer *kittest.Signer, operation string) []byte {
	t.Helper()
	obo, err := webhook.MintOBO(signer.Private, signer.Kid, webhook.OBOClaims{Audience: "one-line-main", OrgID: "org-1", SubscriptionID: "sub-1"}, time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return kittest.Envelope("nonce-"+operation, time.Now(), map[string]any{"operation": operation, "subscriptionId": "sub-1", "blockId": "one-line-main", "orgId": "org-1", "idempotencyKey": "idem-" + operation, "obo": obo})
}

func answers(tb testing.TB, req *http.Request, wantStatus int, wantBody string) {
	tb.Helper()
	req.RequestURI = ""
	resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}).Do(req)
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != wantStatus || !strings.Contains(string(body), wantBody) {
		tb.Errorf("%s %s answered %d %q, %v; want %d with %q", req.Method, req.URL, resp.StatusCode, body, err, wantStatus, wantBody)
	}
}

func TestMain_ServesEachRouteAndCallsOutThroughTheEgressGuardItsSettingsName(t *testing.T) {
	signer := kittest.NewSigner(t, "kid-egress", 11)
	kittest.AssertCallsOutThroughTheGuard(t, kittest.OperatorProcess{ListenSetting: "LISTEN_ADDR", Manifest: []byte(manifest), Env: []string{"MITSTACK_JWKS_URL=" + signer.JWKSServer(t)},
		CallOut: func(tb testing.TB, base string) {
			answers(tb, signer.HookRequest(t, base+"/hook", hookBody(t, signer, "subscribe")), http.StatusInternalServerError, "api.example.com")
			answers(tb, signer.LogsRequest(t, base+"/logs", time.Now()), http.StatusOK, "operator listening on 127.0.0.1:")
		}})
}

func TestMain_FetchesACallAsAJobOnlyOnceEnrolled(t *testing.T) {
	signer := kittest.NewSigner(t, "kid-fetch", 13)
	status, body := kittest.AssertFetchesJobsOnlyOnceEnrolled(t, kittest.FetchingProcess{ListenSetting: "LISTEN_ADDR", Signer: signer, Operation: "validate",
		Body: hookBody(t, signer, "validate"), Env: []string{"MITSTACK_JWKS_URL=" + signer.JWKSServer(t)}})
	if status != http.StatusOK {
		t.Errorf("main answered %d %s to a fetched validate; want 200", status, body)
	}
}

type lines chan string

func (l lines) Write(line []byte) (int, error) { l <- string(line); return len(line), nil }

// started runs the operator in this process, and returns its address and a stop that sends SIGTERM and returns what the operator ended with.
func started(t *testing.T, options ...operator.Option) (address string, stop func() error) {
	t.Helper()
	t.Setenv("MITSTACK_JWKS_URL", "https://platform.example/jwks.json")
	t.Setenv("LISTEN_ADDR", "127.0.0.1:0")
	logged, ended := make(lines, 100), make(chan error, 1)
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	go func() { ended <- operator.Run(newConfig, webhook.NewLogBuffer(1), options...) }()
	for address == "" {
		_, address, _ = strings.Cut(strings.TrimSpace(<-logged), "operator listening on ")
	}
	return address, func() error { return errors.Join(syscall.Kill(os.Getpid(), syscall.SIGTERM), <-ended) }
}

func TestRun_AnswersTheHealthCheckAndAProbeOfTheRootUntilSIGTERM(t *testing.T) {
	address, stop := started(t)
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/healthz", nil), http.StatusOK, "ok")
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/", nil), http.StatusOK, "ok")
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/unknown", nil), http.StatusNotFound, "not found")
	if err := stop(); err != nil {
		t.Errorf("the operator ended with %v on SIGTERM; want it to stop without an error", err)
	}
}

// openCall leaves a call under way at address, which ends once finish sends its body.
func openCall(t *testing.T, address string) (finish func()) {
	t.Helper()
	call, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = call.Close() })
	_, _ = io.WriteString(call, "POST /hook HTTP/1.1\r\nHost: one-line-main\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n")
	// The server sends 100 Continue once the handler reads the body, so the call is under way from then on.
	if asked, err := bufio.NewReader(call).ReadString('\n'); err != nil || !strings.Contains(asked, "100 Continue") {
		t.Fatalf("the operator answered %q, %v to a call whose body is still to come; want 100 Continue", asked, err)
	}
	return func() { _, _ = io.WriteString(call, "{}") }
}

func TestRun_ACallThatOutlastsTheGivenStopLimitEndsTheOperatorNamingTheLimit(t *testing.T) {
	address, stop := started(t, operator.WithStopLimit(50*time.Millisecond), operator.WithWork(nil, nil))
	openCall(t, address)

	if err := stop(); err == nil || !strings.Contains(err.Error(), "within 50ms of the stop") {
		t.Errorf("the operator ended with %v; want an error naming the 50ms it was given", err)
	}
}

func TestRun_InterruptsTheWorkAsTheStopBeginsAndWaitsForItOnceTheCallsEnded(t *testing.T) {
	const limit = time.Minute
	interrupted, stopped := make(chan struct{}), make(chan error, 1)
	var waiting atomic.Bool
	var left time.Duration
	address, stop := started(t, operator.WithStopLimit(limit), operator.WithWork(func() { close(interrupted) }, func(ctx context.Context) error {
		waiting.Store(true)
		deadline, _ := ctx.Deadline()
		left = time.Until(deadline)
		return nil
	}))
	finish := openCall(t, address)
	select {
	case <-interrupted:
		t.Fatal("the work was interrupted before the operator was told to stop")
	default:
	}

	go func() { stopped <- stop() }()
	<-interrupted
	if waiting.Load() {
		t.Error("the operator waited for the work while a call was still under way, so it would miss work that call starts")
	}
	finish()

	if err := <-stopped; err != nil || !waiting.Load() {
		t.Errorf("the operator ended with %v and waited for the work = %t; want no error, true", err, waiting.Load())
	}
	if left <= 0 || left > limit {
		t.Errorf("the work had %s left to end in; want at most the stop limit of %s", left, limit)
	}
}

func TestRun_WorkLeftAtTheStopLimitEndsTheOperatorSayingSo(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	for want, wait := range map[string]func(context.Context) error{
		"two programs are still running":                                func(ctx context.Context) error { <-ctx.Done(); return errors.New("two programs are still running") },
		"the work beside the calls did not end within 50ms of the stop": func(context.Context) error { <-release; return nil },
	} {
		t.Run(want, func(t *testing.T) {
			_, stop := started(t, operator.WithStopLimit(50*time.Millisecond), operator.WithWork(nil, wait))

			if err := stop(); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the operator ended with %v; want an error saying %q", err, want)
			}
		})
	}
}

func TestRun_NamesWhatKeepsItFromStarting(t *testing.T) {
	for want, env := range map[string]map[string]string{
		"MITSTACK_JWKS_URL or MITSTACK_API_ORIGIN is required":  {"MITSTACK_JWKS_URL": ""},
		"reading where the platform publishes its signing keys": {"MITSTACK_JWKS_URL": "", "MITSTACK_API_ORIGIN": "ftp://platform.example"},
		"starting the egress forwarder":                         {egressnames.GuardAddressSetting: "guard.example:3128", "ONE_LINE_MAIN_FAILS": "configured before the forwarder"},
		"the block's own failure":                               {"ONE_LINE_MAIN_FAILS": "the block's own failure"},
		"building the lifecycle handler":                        {"ONE_LINE_MAIN_MANIFEST": "none"},
		"listening on 256.0.0.1:1":                              {"LISTEN_ADDR": "256.0.0.1:1"},
	} {
		t.Run(want, func(t *testing.T) {
			t.Setenv("MITSTACK_JWKS_URL", "https://platform.example/jwks.json")
			for name, value := range env {
				t.Setenv(name, value)
			}
			if err := operator.Run(newConfig, webhook.NewLogBuffer(1)); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the operator ended with %v; want an error naming %q", err, want)
			}
		})
	}
}
