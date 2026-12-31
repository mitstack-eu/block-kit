package telemetry_test

import (
	_ "embed"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/telemetry"
)

const subscription = "sub_0123456789ab"

var backend = telemetry.Export{
	MetricsEndpoint: "https://metrics.backend.example/otlp/v1/metrics",
	LogsEndpoint:    "https://logs.backend.example/otlp/v1/logs",
	TracesEndpoint:  "https://traces.backend.example/otlp/v1/traces",
	TokenHeader:     "X-TOKEN",
}

//go:embed testdata/secrets.json
var secrets []byte

// shipped is a span attribute as it leaves the Collector, whose redaction masks a value whole under a blocked key and
// each match of a blocked value elsewhere, with the same regexp engine as this one.
func shipped(t *testing.T, key, value string) string {
	t.Helper()
	processors, err := telemetry.Processors(subscription)
	redaction, _ := processors["redaction"].(map[string]any)
	keys, _ := redaction["blocked_key_patterns"].([]string)
	values, _ := redaction["blocked_values"].([]string)
	dropped, isDrop := strings.CutPrefix(telemetry.DropUnmaskable, `delete_matching_keys(span.attributes, "`)
	dropped, isWhole := strings.CutSuffix(dropped, `")`)
	if err != nil || len(keys) == 0 || len(values) == 0 || !isDrop || !isWhole {
		t.Fatalf("the redaction is %v (error %v) and the drop %q; want blocked keys, blocked values and one delete_matching_keys", redaction, err, telemetry.DropUnmaskable)
	}
	for _, pattern := range append([]string{dropped}, keys...) {
		if regexp.MustCompile(pattern).MatchString(key) {
			return ""
		}
	}
	for _, pattern := range values {
		value = regexp.MustCompile(pattern).ReplaceAllString(value, "****")
	}
	return value
}

func TestProcessors_WithTheSpanDropMaskEveryFixtureSecretOfEveryHost(t *testing.T) {
	var fixtures []struct{ Key, Value, Secret string }
	if err := json.Unmarshal(secrets, &fixtures); err != nil || len(fixtures) == 0 {
		t.Fatalf("decoding testdata/secrets.json: %v after %d fixtures", err, len(fixtures))
	}
	for _, f := range fixtures {
		t.Run(f.Key, func(t *testing.T) {
			if got := shipped(t, f.Key, f.Value); strings.Contains(got, f.Secret) {
				t.Errorf("%s = %q leaves the host as %q; want %q masked", f.Key, f.Value, got, f.Secret)
			}
		})
	}
}

func TestProcessors_LeaveARecordWithNoSecretWhole(t *testing.T) {
	for key, value := range map[string]string{
		"http.request.method": "POST",
		"url.path":            "/orders/42",
		"log.line":            "order 42 shipped at 12:30:01 in 0.25s",
	} {
		if got := shipped(t, key, value); got != value {
			t.Errorf("%s = %q leaves the host as %q; want it whole", key, value, got)
		}
	}
}

func TestProcessors_TagEachRecordWithTheSubscriptionAndNeverMaskTheHostsOwnNames(t *testing.T) {
	got, err := telemetry.Processors(subscription, "container.name", "k8s.pod.name")

	want := map[string]any{"attributes": []any{
		map[string]any{"key": telemetry.SubscriptionKey, "value": subscription, "action": "upsert"}}}
	if err != nil || !reflect.DeepEqual(got["resource/subscription"], want) {
		t.Errorf("resource/subscription is %v (error %v); want %v", got["resource/subscription"], err, want)
	}
	redaction, _ := got["redaction"].(map[string]any)
	if ignored := []string{telemetry.SubscriptionKey, "container.name", "k8s.pod.name"}; !reflect.DeepEqual(redaction["ignored_keys"], ignored) {
		t.Errorf("the redaction ignores the keys %v; want %v", redaction["ignored_keys"], ignored)
	}
}

func TestProcessors_RefuseAnEmptySubscription(t *testing.T) {
	if got, err := telemetry.Processors(""); err == nil {
		t.Errorf(`Processors("") = %v; want an error`, got)
	}
}

func TestOTLPBackend_ReadsTheBoundResourcesOutputs(t *testing.T) {
	outputs := map[string]string{
		"otlpMetricsEndpoint": backend.MetricsEndpoint,
		"otlpLogsEndpoint":    backend.LogsEndpoint,
		"otlpTracesEndpoint":  backend.TracesEndpoint,
		"otlpTokenHeader":     backend.TokenHeader,
		"subscriptionId":      "sub_backend",
	}

	got := telemetry.OTLPBackend(outputs)

	if got != backend {
		t.Errorf("OTLPBackend(%v) = %+v; want %+v", outputs, got, backend)
	}
}

func TestExportValidate_RefusesAnExportNoCollectorCanTrust(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*telemetry.Export)
		refused string
	}{
		{"every address over https", func(*telemetry.Export) {}, ""},
		{"a backend that takes no traces", func(e *telemetry.Export) { e.TracesEndpoint = "" }, ""},
		{"a metrics endpoint over plain http", func(e *telemetry.Export) { e.MetricsEndpoint = "http://metrics.backend.example" }, "metrics endpoint"},
		{"no logs endpoint", func(e *telemetry.Export) { e.LogsEndpoint = "" }, "logs endpoint"},
		{"a traces endpoint over plain http", func(e *telemetry.Export) { e.TracesEndpoint = "http://traces.backend.example" }, "traces endpoint"},
		{"no token header", func(e *telemetry.Export) { e.TokenHeader = "" }, "token header"},
		{"a token header carrying a second line", func(e *telemetry.Export) { e.TokenHeader = "X-TOKEN\r\nHost: evil.example.com" }, "token header"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			export := backend
			tc.mutate(&export)

			err := export.Validate()

			if tc.refused == "" && err != nil {
				t.Errorf("Validate(%+v) = %v; want it accepted", export, err)
			}
			if tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)) {
				t.Errorf("Validate(%+v) = %v; want an error naming the %s", export, err, tc.refused)
			}
		})
	}
}

func TestExportTokenAuth_SendsTheTokenBareUnderTheBackendsHeader(t *testing.T) {
	got := backend.TokenAuth("/run/telemetry/token")

	if want := map[string]any{"header": "X-TOKEN", "scheme": "", "filename": "/run/telemetry/token"}; !reflect.DeepEqual(got, want) {
		t.Errorf("TokenAuth = %v; want %v", got, want)
	}
}
