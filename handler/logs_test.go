// A block whose manifest lists logs or log-values answers a signed POST /logs with the lines or filter values its function reads for that subscription's request.
package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/verify/kittest"
	"github.com/mitstack-eu/block-kit/webhook"
)

type logsReader struct {
	calls           []contract.Desired
	platform, token string
	lines           []string
	err             error
}

func (l *logsReader) read(ctx context.Context, d contract.Desired) ([]string, error) {
	l.calls = append(l.calls, d)
	l.platform, l.token, _ = events.PlatformFrom(ctx)
	return l.lines, l.err
}

func servesLogs(t *testing.T, l *logsReader) func(*handler.Config) {
	return then(servesBlock(listsLogs(t)), func(c *handler.Config) { c.SubscriptionLogs = l.read })
}

func listsLogs(t *testing.T) []byte {
	return withManifestEdit(t, plainV1Beta(t), "validate]", "validate, logs]")
}

func (x *harness) logsBody(extra map[string]any) []byte {
	x.t.Helper()
	fields := plainRequest(x.t, x.s, webhook.OBOClaims{Audience: "plain", OrgID: "org-1", AppID: "app-1", SubscriptionID: "sub-1"})
	fields["operation"] = "logs"
	for k, v := range extra {
		fields[k] = v
	}
	return x.envelope(fields)
}

func (x *harness) postLogs(extra map[string]any) (int, []byte) {
	x.t.Helper()
	return x.serve(x.s.HookRequest(x.t, "/logs", x.logsBody(extra)))
}

func TestServeLogs_HandsThePOSTsRequestToTheLogsFunctionAndAnswersTheGETFromTheBuffer(t *testing.T) {
	l := &logsReader{lines: []string{"app: listening on :8080"}}
	x := newHarness(t, &kittest.FakeResource{}, servesLogs(t, l), func(c *handler.Config) {
		c.Logs = webhook.NewLogBuffer(10)
		c.Logs.Append("from the operator buffer")
	})

	status, body := x.postLogs(map[string]any{
		"bindings":       map[string]any{"docker-host": map[string]string{"subscriptionId": "sub-host"}},
		"eventsCallback": map[string]any{"url": "https://api.example/v1/webhooks/operator-events", "token": "callback-token"},
	})
	getStatus, getBody := x.serve(x.s.LogsRequest(t, "/logs", time.Now()))

	if want := `{"lines":["app: listening on :8080"]}` + "\n"; status != http.StatusOK || string(body) != want {
		t.Fatalf("the POST answered %d with %s, want 200 and %s", status, body, want)
	}
	if want := `{"lines":["from the operator buffer"]}` + "\n"; getStatus != http.StatusOK || string(getBody) != want {
		t.Errorf("the signed GET answered %d with %s, want 200 and %s", getStatus, getBody, want)
	}
	if len(l.calls) != 1 || l.calls[0].SubscriptionID != "sub-1" || l.calls[0].Bindings["docker-host"]["subscriptionId"] != "sub-host" {
		t.Errorf("the logs function got %+v, want one call with sub-1's docker-host binding", l.calls)
	}
	if l.platform != "https://api.example" || l.token != "callback-token" {
		t.Errorf("the logs function reaches the platform at %q with token %q, want the request's events callback", l.platform, l.token)
	}
}

func TestServeLogs_RefusesARequestItMustNotServeBeforeTheLogsFunction(t *testing.T) {
	stale := time.Now().Add(-webhook.ReplaySkew - time.Minute).UTC().Format(time.RFC3339Nano)
	cases := []struct {
		name    string
		request func(x *harness) *http.Request
		status  int
	}{
		{"an unsigned POST is a 401", func(x *harness) *http.Request {
			r := x.s.HookRequest(t, "/logs", x.logsBody(nil))
			r.Header.Del("X-Mitstack-Signature-Ed25519")
			return r
		}, http.StatusUnauthorized},
		{"a stale createdAt is a 401", func(x *harness) *http.Request {
			return x.s.HookRequest(t, "/logs", x.logsBody(map[string]any{"createdAt": stale}))
		}, http.StatusUnauthorized},
		{"a token minted for another subscription is a 401", func(x *harness) *http.Request {
			other := mintOBO(t, x.s, webhook.OBOClaims{Audience: "plain", OrgID: "org-1", AppID: "app-1", SubscriptionID: "sub-2"})
			return x.s.HookRequest(t, "/logs", x.logsBody(map[string]any{"obo": other}))
		}, http.StatusUnauthorized},
		{"a lifecycle verb sent to /logs is a 400", func(x *harness) *http.Request {
			return x.s.HookRequest(t, "/logs", x.logsBody(map[string]any{"operation": "subscribe"}))
		}, http.StatusBadRequest},
		{"a logs request sent to /hook is a 400", func(x *harness) *http.Request {
			return x.s.HookRequest(t, "/hook", x.logsBody(nil))
		}, http.StatusBadRequest},
		{"a log-values request sent to /hook is a 400", func(x *harness) *http.Request {
			return x.s.HookRequest(t, "/hook", x.logsBody(map[string]any{"operation": "log-values", "logValues": "node"}))
		}, http.StatusBadRequest},
		{"a log-values request to a block listing no log-values is a 400", func(x *harness) *http.Request {
			return x.s.HookRequest(t, "/logs", x.logsBody(map[string]any{"operation": "log-values", "logValues": "node"}))
		}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &logsReader{lines: []string{"must not leave the block"}}
			f := &kittest.FakeResource{}
			x := newHarness(t, f, servesLogs(t, l))

			status, body := x.serve(tc.request(x))

			if status != tc.status || handler.RefusedClass(decodeResponse(t, body).Error) == "" {
				t.Errorf("status = %d, want a %d refusal with a class; body: %s", status, tc.status, body)
			}
			if len(l.calls) != 0 {
				t.Errorf("the logs function ran %d times, want none", len(l.calls))
			}
			assertCalls(t, f, [3]int{})
		})
	}
}

func TestServeLogs_AReplayedRequestIsRefusedAndReadsNoLines(t *testing.T) {
	l := &logsReader{lines: []string{"one line"}}
	x := newHarness(t, &kittest.FakeResource{}, servesLogs(t, l))
	body := x.logsBody(nil)

	first, _ := x.serve(x.s.HookRequest(t, "/logs", body))
	replay, _ := x.serve(x.s.HookRequest(t, "/logs", body))

	if first != http.StatusOK || replay != http.StatusUnauthorized || len(l.calls) != 1 {
		t.Errorf("first and replayed status = %d, %d with %d reads; want 200, 401 and one read", first, replay, len(l.calls))
	}
}

func TestServeLogs_AnswersWhatTheLogsFunctionReturnsWithTheRequestsSecretsScrubbed(t *testing.T) {
	const secret = "hcloud-token-s3cret"
	type answer = func(context.Context, contract.Desired) ([]string, error)
	cases := map[string]struct {
		read          answer
		status        int
		refusingClass string
	}{
		"lines echoing a secret are a 200": {func(context.Context, contract.Desired) ([]string, error) { return []string{"with " + secret}, nil }, http.StatusOK, ""},
		"a refusal is a 400 with its class": {func(context.Context, contract.Desired) ([]string, error) {
			return nil, handler.Refuse("no-container", "none yet")
		}, http.StatusBadRequest, "no-container"},
		"an error is a 500": {func(context.Context, contract.Desired) ([]string, error) { return nil, errors.New("read " + secret) }, http.StatusInternalServerError, ""},
		"a panic is a 500":  {func(context.Context, contract.Desired) ([]string, error) { panic(secret) }, http.StatusInternalServerError, ""},
	}
	for name, tc := range cases {
		x := newHarness(t, &kittest.FakeResource{}, then(servesBlock(listsLogs(t)), func(c *handler.Config) { c.SubscriptionLogs = tc.read }))

		status, body := x.postLogs(map[string]any{"secrets": map[string]any{"hetzner": map[string]string{"token": secret}}})

		if status != tc.status || strings.Contains(string(body), secret) || (tc.refusingClass != "" && handler.RefusedClass(decodeResponse(t, body).StatusDetail) != tc.refusingClass) {
			t.Errorf("%s: answered %d with %s, want %d with the secret scrubbed and class %q", name, status, body, tc.status, tc.refusingClass)
		}
	}
}

func TestServeLogs_APanicInTheLogsFunctionLogsItsValueScrubbedAsAVerbsPanicDoes(t *testing.T) {
	const secret = "hcloud-token-s3cret"
	logged := captureLog(t)
	panicking := func(context.Context, contract.Desired) ([]string, error) { panic("store client nil, token " + secret) }
	x := newHarness(t, &kittest.FakeResource{}, then(servesBlock(listsLogs(t)), func(c *handler.Config) { c.SubscriptionLogs = panicking }))

	status, _ := x.postLogs(map[string]any{"secrets": map[string]any{"hetzner": map[string]string{"token": secret}}})

	if status != http.StatusInternalServerError || !strings.Contains(logged.String(), "store client nil, token") || strings.Contains(logged.String(), secret) {
		t.Errorf("answered %d and logged %q, want a 500 and the panic's value in the log with the secret scrubbed", status, logged.String())
	}
}

func TestServeLogValues_APanicInTheValuesFunctionAnswersAnErrorNamingTheOperation(t *testing.T) {
	_ = captureLog(t)
	panicking := func(context.Context, contract.Desired) ([]string, error) { panic("store client nil") }
	x := newHarness(t, &kittest.FakeResource{}, then(servesLogValues(t, &logsReader{}, &logsReader{}), func(c *handler.Config) { c.SubscriptionLogValues = panicking }))

	status, body := x.postLogValues("node", nil)

	if got := decodeResponse(t, body); status != http.StatusInternalServerError || !strings.Contains(got.Error, "log-values") {
		t.Errorf("answered %d with %s, want a 500 whose error names the log-values request the block panicked on", status, body)
	}
}

func TestNew_RefusesALogsOrLogValuesDeclarationWithoutItsFunction(t *testing.T) {
	readsLogs := func(c *handler.Config) { c.SubscriptionLogs = (&logsReader{}).read }
	readsValues := func(c *handler.Config) { c.SubscriptionLogValues = (&logsReader{}).read }
	naming := map[string]func(*handler.Config){
		"Config.SubscriptionLogs":       servesBlock(listsLogs(t)),
		"does not list logs":            then(servesBlock(plainV1Beta(t)), readsLogs),
		"Config.SubscriptionLogValues":  then(servesBlock(listsLogValues(t)), readsLogs),
		"does not list log-values":      then(servesLogs(t, &logsReader{}), readsValues),
		"lists log-values without logs": then(servesBlock(withManifestEdit(t, plainV1Beta(t), "validate]", "validate, log-values]")), readsValues),
	}
	for want, config := range naming {
		cfg := baseConfig(t, &kittest.FakeResource{}, kittest.NewSigner(t, "kid-1", 7))
		config(&cfg)

		if _, err := handler.New(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("handler.New error = %v, want a refusal naming %q", err, want)
		}
	}
}

func TestServeLogs_AnswersAsBeforeHandingOnEachFilterOfOnePodsLastFiveMinutesAndRefusesTooManyLinesBeforeTheFunction(t *testing.T) {
	sent, _ := contract.LogsFilters{Since: time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute), Until: time.Now().UTC().Truncate(time.Second), Contains: `timeout "db"`, Limit: 200}.WithOwn([]contract.ManifestLogFilter{{Name: "pod", Pattern: "[-a-z0-9]+", MaxLength: 63}}, map[string]string{"pod": "web-7d9"})
	l := &logsReader{lines: []string{"app: ready"}}
	x := newHarness(t, &kittest.FakeResource{}, servesLogs(t, l))
	_, answer := x.postLogs(map[string]any{"filters": sent})
	tooMany, refusal := x.postLogs(map[string]any{"filters": map[string]any{"limit": 1001}})
	if string(answer) != `{"lines":["app: ready"]}`+"\n" || len(l.calls) != 1 || l.calls[0].LogsFilters != sent || sent.Own()["pod"] != "web-7d9" || tooMany != http.StatusBadRequest || !strings.Contains(string(refusal), "1000") {
		t.Errorf("answered %s, then %d with %s, and the function got %+v; want the block's lines read for %+v, whose pod is web-7d9, then a 400 naming the bound 1000 with no second read", answer, tooMany, refusal, l.calls, sent)
	}
}

func listsLogValues(t *testing.T) []byte {
	return withManifestEdit(t, plainV1Beta(t), "validate]", "validate, logs, log-values]")
}

func servesLogValues(t *testing.T, l, v *logsReader) func(*handler.Config) {
	return then(servesBlock(listsLogValues(t)), func(c *handler.Config) {
		c.SubscriptionLogs = l.read
		c.SubscriptionLogValues = v.read
	})
}

func (x *harness) postLogValues(of string, extra map[string]any) (int, []byte) {
	x.t.Helper()
	fields := map[string]any{"operation": "log-values", "logValues": of}
	for k, v := range extra {
		fields[k] = v
	}
	return x.postLogs(fields)
}

func declaresTenant(t *testing.T, manifest []byte) []byte {
	return withManifestEdit(t, manifest, "contract: kit/v1\n", "contract: kit/v1\n    logFilters: [{name: tenant, description: The tenant whose lines to read., pattern: \"[a-z]+\", maxLength: 12}]\n")
}

func TestServeLogs_RefusesAFilterTheManifestDoesNotTakeBeforeTheFunction(t *testing.T) {
	cases := map[string]struct {
		manifest []byte
		filters  map[string]any
	}{
		"filters.node":    {listsLogs(t), map[string]any{"node": "cp-1"}},
		"filters.service": {listsLogs(t), map[string]any{"service": "etcd"}},
		"filters.tenant":  {declaresTenant(t, listsLogs(t)), map[string]any{"tenant": "INJECT"}},
		"filters.region":  {declaresTenant(t, listsLogs(t)), map[string]any{"region": "INJECT"}},
		"filters.pod":     {declaresTenant(t, listsLogs(t)), map[string]any{"pod": "web-1"}},
	}
	for naming, tc := range cases {
		l := &logsReader{lines: []string{"must not leave the block"}}
		x := newHarness(t, &kittest.FakeResource{}, then(servesLogs(t, l), servesBlock(tc.manifest)))

		status, body := x.postLogs(map[string]any{"filters": tc.filters})

		if status != http.StatusBadRequest || !strings.Contains(string(body), naming) || strings.Contains(string(body), "INJECT") || len(l.calls) != 0 {
			t.Errorf("a logs request with %v answered %d with %s after %d reads, want a 400 naming %s, never the value, and no read", tc.filters, status, body, len(l.calls), naming)
		}
	}
}

func TestServeLogs_HandsTheNodeServiceAndDeclaredFiltersToTheFunctionOfABlockTakingThem(t *testing.T) {
	l := &logsReader{lines: []string{"etcd: ready"}}
	x := newHarness(t, &kittest.FakeResource{}, then(servesLogValues(t, l, &logsReader{}), servesBlock(declaresTenant(t, listsLogValues(t)))))

	status, body := x.postLogs(map[string]any{"filters": map[string]any{"node": "cp-1", "service": "etcd", "tenant": "acme"}})

	if status != http.StatusOK || len(l.calls) != 1 || l.calls[0].LogsFilters.Node != "cp-1" || l.calls[0].LogsFilters.Service != "etcd" || l.calls[0].LogsFilters.Own()["tenant"] != "acme" {
		t.Errorf("answered %d with %s, and the function got %+v; want 200 and one read of tenant acme's etcd lines on node cp-1", status, body, l.calls)
	}
}

func TestServeLogValues_AnswersTheSortedDistinctValuesTheFunctionListsWithTheRequestsSecretsScrubbed(t *testing.T) {
	const secret = "cockpit-token-s3cret"
	until := time.Now().UTC().Truncate(time.Second)
	v := &logsReader{lines: []string{"cp-2", "", "cp-1", "cp-2", "echoes " + secret}}
	x := newHarness(t, &kittest.FakeResource{}, servesLogValues(t, &logsReader{}, v))

	status, body := x.postLogValues("node", map[string]any{
		"filters": map[string]any{"since": until.Add(-time.Hour), "until": until},
		"secrets": map[string]any{"lease:scaleway.cockpit": map[string]string{"token": secret}},
	})

	var answer struct {
		Values []string `json:"values"`
	}
	if err := json.Unmarshal(body, &answer); status != http.StatusOK || err != nil {
		t.Fatalf("answered %d with %s, want 200 and a values answer", status, body)
	}
	if len(answer.Values) != 3 || answer.Values[0] != "cp-1" || answer.Values[1] != "cp-2" || strings.Contains(string(body), secret) {
		t.Errorf("answered values %q, want cp-1, cp-2 and the third with its secret scrubbed, and no empty value, which as a filter would widen the read", answer.Values)
	}
	if len(v.calls) != 1 || v.calls[0].LogValues != "node" || !v.calls[0].LogsFilters.Until.Equal(until) {
		t.Errorf("the values function got %+v, want one call listing node values up to %v", v.calls, until)
	}
}

func TestServeLogValues_AnswersAtMostAThousandValues(t *testing.T) {
	v := &logsReader{}
	for i := range 1500 {
		v.lines = append(v.lines, fmt.Sprintf("node-%04d", i))
	}
	x := newHarness(t, &kittest.FakeResource{}, servesLogValues(t, &logsReader{}, v))

	_, body := x.postLogValues("node", nil)

	var answer struct {
		Values []string `json:"values"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || len(answer.Values) != contract.MaxLogValues || answer.Values[0] != "node-0000" {
		t.Errorf("answered %d values starting %v (%v), want the first %d in order", len(answer.Values), answer.Values[:min(1, len(answer.Values))], err, contract.MaxLogValues)
	}
}

func TestServeLogs_AFailureOfTheLogStoreAnswersFailedAtStoreAndAnyOtherFailureNoPlace(t *testing.T) {
	const secret = "cockpit-token-s3cret"
	storeDown := handler.StoreFailed(errors.New("the store did not answer within 8s with " + secret))
	storeRefused := handler.StoreFailed(handler.Refuse("logs-read-refused", "the store refused %s", secret))
	cases := []struct {
		name         string
		values       bool
		err          error
		wantStatus   int
		wantFailedAt string
	}{
		{"a lines read whose store failed", false, storeDown, http.StatusInternalServerError, contract.LogsFailedAtStore},
		{"a lines read whose store refused the token", false, storeRefused, http.StatusBadRequest, contract.LogsFailedAtStore},
		{"a lines read failing before the store", false, errors.New("reading the hosted apps"), http.StatusInternalServerError, ""},
		{"a values read whose store failed", true, storeDown, http.StatusInternalServerError, contract.LogsFailedAtStore},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, v := &logsReader{err: tc.err}, &logsReader{err: tc.err}
			x := newHarness(t, &kittest.FakeResource{}, servesLogValues(t, l, v))
			secrets := map[string]any{"secrets": map[string]any{"lease:scaleway.cockpit": map[string]string{"token": secret}}}

			status, body := x.postLogs(secrets)
			if tc.values {
				status, body = x.postLogValues("service", secrets)
			}

			got := decodeResponse(t, body)
			if status != tc.wantStatus || got.FailedAt != tc.wantFailedAt || got.Error == "" || strings.Contains(string(body), secret) {
				t.Errorf("answered %d with %s, want %d failing at %q, its cause and the secret scrubbed", status, body, tc.wantStatus, tc.wantFailedAt)
			}
		})
	}
}
