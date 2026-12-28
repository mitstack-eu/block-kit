// A block's main in one line serves the hook, its log and the health check, calls out through the guard, fetches jobs once enrolled, stops on SIGTERM and names what keeps it from starting.
package operator_test

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

func TestRun_AnswersTheHealthCheckAndAProbeOfTheRootUntilSIGTERM(t *testing.T) {
	t.Setenv("MITSTACK_JWKS_URL", "https://platform.example/jwks.json")
	t.Setenv("LISTEN_ADDR", "127.0.0.1:0")
	logged, ended, address := make(lines, 100), make(chan error, 1), ""
	log.SetOutput(logged)
	defer log.SetOutput(os.Stderr)
	go func() { ended <- operator.Run(newConfig, webhook.NewLogBuffer(1)) }()
	for address == "" {
		_, address, _ = strings.Cut(strings.TrimSpace(<-logged), "operator listening on ")
	}
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/healthz", nil), http.StatusOK, "ok")
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/", nil), http.StatusOK, "ok")
	answers(t, httptest.NewRequest(http.MethodGet, "http://"+address+"/unknown", nil), http.StatusNotFound, "not found")
	if err := errors.Join(syscall.Kill(os.Getpid(), syscall.SIGTERM), <-ended); err != nil {
		t.Errorf("the operator ended with %v on SIGTERM; want it to stop without an error", err)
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
