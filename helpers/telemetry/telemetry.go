// Package telemetry, an optional helper, holds what every host and cluster shares when it ships its telemetry: the Collector's image, the masks, the backend's addresses and the processors that are the same everywhere.
package telemetry

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
)

const (
	ImageName   = "docker.io/otel/opentelemetry-collector-contrib"
	ImageTag    = "0.167.0"
	ImageDigest = "sha256:f563e1c93442c64c14b6922c9ec92ef611b74af509987e17014e685d64f2b8d0"
	Image       = ImageName + ":" + ImageTag + "@" + ImageDigest
)

const (
	SubscriptionKey = "mitstack.subscription.id"
	// TagDatapoint copies the subscription from a metric's resource to its datapoints, where a backend's labels come from.
	TagDatapoint = `set(datapoint.attributes["` + SubscriptionKey + `"], resource.attributes["` + SubscriptionKey + `"])`
	// DropUnmaskable drops a span's http.request.body, url.query and credential header attributes, since no mask finds every secret in them.
	DropUnmaskable = `delete_matching_keys(span.attributes, "^(http[.]request[.]body|http[.](request|response)[.]header[.](authorization|proxy-authorization|cookie|set-cookie)|url[.]query)$")`
)

const secretNames = `token|secret|password|passwd|apikey|api_key|credential|private_key|privatekey`

func maskedKeys() []string {
	return []string{`(?i)(` + secretNames + `|authorization|cookie)`}
}

func maskedValues() []string {
	return []string{
		`(?i)(` + secretNames + `)[a-z0-9_.-]*["']?\s*[:=]\s*["']?[^\s"',}]+`,
		`(?i)bearer\s+[A-Za-z0-9._~+/-]+=*`,
		`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`,
		`-----BEGIN [A-Z ]*PRIVATE KEY-----`,
		`^[A-Za-z0-9+/]{64}$`,
		`(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]+`,
		`github_pat_[A-Za-z0-9_]+`,
		`(AKIA|ASIA)[A-Z0-9]{12,}`,
		`://[^/\s:@]+:[^/\s@]+@`,
		"[a-zA-Z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+",
		`(?:[0-9]{1,3}\.){3}[0-9]{1,3}`,
		`(?:[0-9a-fA-F]{1,4}:){7}[0-9a-fA-F]{1,4}`,
		`4[0-9]{12}(?:[0-9]{3})?`,
		`5[1-5][0-9]{14}`,
	}
}

// Processors are the ones every Collector runs, by name; the redaction leaves the value of each of ignoredKeys whole.
func Processors(subscription string, ignoredKeys ...string) (map[string]any, error) {
	if subscription == "" {
		return nil, errors.New("the telemetry names no subscription to tag its records with")
	}
	return map[string]any{
		"memory_limiter": map[string]any{"check_interval": "1s", "limit_percentage": 80, "spike_limit_percentage": 20},
		"redaction": map[string]any{
			"allow_all_keys": true, "redact_all_types": true, "summary": "info",
			"ignored_keys":         append([]string{SubscriptionKey}, ignoredKeys...),
			"blocked_key_patterns": maskedKeys(),
			"blocked_values":       maskedValues(),
		},
		"resource/subscription": map[string]any{"attributes": []any{
			map[string]any{"key": SubscriptionKey, "value": subscription, "action": "upsert"}}},
		"batch": map[string]any{},
	}, nil
}

type Export struct {
	MetricsEndpoint string
	LogsEndpoint    string
	// TracesEndpoint is empty for a backend that takes no traces.
	TracesEndpoint string
	TokenHeader    string
}

// OTLPBackend is the export the outputs of a bound otlp-backend resource name.
func OTLPBackend(outputs map[string]string) Export {
	return Export{
		MetricsEndpoint: outputs["otlpMetricsEndpoint"],
		LogsEndpoint:    outputs["otlpLogsEndpoint"],
		TracesEndpoint:  outputs["otlpTracesEndpoint"],
		TokenHeader:     outputs["otlpTokenHeader"],
	}
}

var headerFieldName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func (e Export) Validate() error {
	var errs []error
	endpoints := []struct{ signal, address string }{{"metrics", e.MetricsEndpoint}, {"logs", e.LogsEndpoint}}
	if e.TracesEndpoint != "" {
		endpoints = append(endpoints, struct{ signal, address string }{"traces", e.TracesEndpoint})
	}
	for _, endpoint := range endpoints {
		if u, err := url.Parse(endpoint.address); err != nil || u.Scheme != "https" || u.Hostname() == "" {
			errs = append(errs, fmt.Errorf("the telemetry export's %s endpoint %q is no https address", endpoint.signal, endpoint.address))
		}
	}
	if !headerFieldName.MatchString(e.TokenHeader) {
		errs = append(errs, fmt.Errorf("the telemetry export's push token header %q is no header name", e.TokenHeader))
	}
	return errors.Join(errs...)
}

// TokenAuth is the bearertokenauth extension that sends the token in tokenFile bare, under the backend's own header.
func (e Export) TokenAuth(tokenFile string) map[string]any {
	return map[string]any{"header": e.TokenHeader, "scheme": "", "filename": tokenFile}
}
