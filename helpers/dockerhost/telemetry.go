package dockerhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// TelemetryImage is the OpenTelemetry Collector the host runs, the build talos-cluster-kit's clusters run.
	TelemetryImage = "docker.io/otel/opentelemetry-collector-contrib:0.163.1@sha256:1175b03003053962012f5a231f5567f66a3e8fdb960c7835c0e48f7aa1555806"
	// TelemetryMetrics serves the Collector's own metrics, its failed exports among them, to the host alone.
	TelemetryMetrics = "http://127.0.0.1:8888/metrics"
	// TelemetryOTLPLogs is where a program on the host posts its own OTLP/HTTP log records, an address no other machine reaches.
	TelemetryOTLPLogs    = "http://" + telemetryOTLPAddress + "/v1/logs"
	telemetryOTLPAddress = "127.0.0.1:4318"
	// TelemetryAppPort is where the Collector takes an app's OTLP/HTTP records, on the default bridge's gateway, which a
	// container on any app network reaches.
	TelemetryAppPort = "4319"
	// TelemetryAppLogins holds one htpasswd line for each app subscription, its user named <app>.<subscription>; the
	// Collector reads it only as it starts, so a changed set of logins needs a restart of the unit.
	TelemetryAppLogins = TelemetryDir + "/apps.htpasswd"
	// TelemetryDir sits on the memory-backed /run so the push token never reaches disk.
	TelemetryDir      = "/run/mitstack-telemetry"
	TelemetryUnitName = "mitstack-telemetry.service"
	telemetryName     = "mitstack-telemetry"
	edgeContainer     = "caddy"
	// hostRoot is where the Collector's container sees the host's root, which its journal and log readers run against.
	hostRoot = "/hostfs"
)

// TelemetryExport is where one OTLP/HTTP exporter pushes, and the header its leased push token goes in.
type TelemetryExport struct {
	MetricsEndpoint string
	LogsEndpoint    string
	// TracesEndpoint is empty for a backend that takes no traces, and the Collector then runs no traces pipeline.
	TracesEndpoint string
	TokenHeader    string
}

// OTLPBackend reads the export from the outputs of a bound otlp-backend resource.
func OTLPBackend(outputs map[string]string) TelemetryExport {
	return TelemetryExport{
		MetricsEndpoint: outputs["otlpMetricsEndpoint"],
		LogsEndpoint:    outputs["otlpLogsEndpoint"],
		TracesEndpoint:  outputs["otlpTracesEndpoint"],
		TokenHeader:     outputs["otlpTokenHeader"],
	}
}

// Telemetry ships a host's journal, its metrics and the logs of the edge and of each container Containers names.
type Telemetry struct {
	Containers []string
}

var (
	headerFieldName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
	containerName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// telemetryMasks are talos-cluster-kit's masks for a secret or a person's data, applied before a record leaves a host.
var telemetryMasks = []string{
	`(?i)(token|secret|password|passwd|apikey|api_key|credential|private_key|privatekey)[a-z0-9_.-]*["']?\s*[:=]\s*["']?[^\s"',}]+`,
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

func (t Telemetry) containers() ([]string, error) {
	names := []string{edgeContainer}
	for _, name := range t.Containers {
		if !containerName.MatchString(name) || slices.Contains(names, name) {
			return nil, fmt.Errorf("the telemetry's container %q is no container name, or one already shipped", name)
		}
		names = append(names, name)
	}
	return names, nil
}

func (e TelemetryExport) validate() error {
	var errs []error
	endpoints := map[string]string{"metrics": e.MetricsEndpoint, "logs": e.LogsEndpoint}
	if e.TracesEndpoint != "" {
		endpoints["traces"] = e.TracesEndpoint
	}
	for signal, address := range endpoints {
		if u, err := url.Parse(address); err != nil || u.Scheme != "https" || u.Hostname() == "" {
			errs = append(errs, fmt.Errorf("the telemetry export's %s endpoint %q is no https address", signal, address))
		}
	}
	if !headerFieldName.MatchString(e.TokenHeader) {
		errs = append(errs, fmt.Errorf("the telemetry export's push token header %q is no header name", e.TokenHeader))
	}
	return errors.Join(errs...)
}

// Config is the Collector's YAML config written as JSON; with no tls key, its exporter verifies the backend's certificate.
func (t Telemetry) Config(e TelemetryExport, subscription string) (File, error) {
	names, err := t.containers()
	if err != nil {
		return File{}, err
	}
	if err := e.validate(); err != nil {
		return File{}, err
	}
	if subscription == "" {
		return File{}, errors.New("the telemetry names no subscription to tag its records with")
	}
	receivers := map[string]any{
		"journald": map[string]any{"root_path": hostRoot, "journalctl_path": "/usr/bin/journalctl", "priority": "info", "start_at": "end"},
		// The receiver opens only the protocols it names, so OTLP/gRPC stays shut.
		"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{"endpoint": telemetryOTLPAddress}}},
		"otlp/apps": map[string]any{"protocols": map[string]any{"http": map[string]any{
			"endpoint": "${env:" + appAddressEnv + "}", "auth": map[string]any{"authenticator": "basicauth/apps"}}}},
		"host_metrics": map[string]any{"root_path": hostRoot, "collection_interval": "60s", "scrapers": map[string]any{
			"cpu": map[string]any{}, "disk": map[string]any{}, "filesystem": map[string]any{}, "load": map[string]any{},
			"memory": map[string]any{}, "network": map[string]any{}}},
	}
	logReceivers := []string{"journald", "otlp"}
	for i, name := range names {
		receivers["file_log/"+name] = map[string]any{
			"include":   []string{"${env:MITSTACK_LOG_" + strconv.Itoa(i) + "}"},
			"start_at":  "end",
			"operators": []any{map[string]any{"type": "container", "format": "docker", "add_metadata_from_filepath": false}},
			"resource":  map[string]any{"container.name": name},
		}
		logReceivers = append(logReceivers, "file_log/"+name)
	}
	exporter := map[string]any{"metrics_endpoint": e.MetricsEndpoint, "logs_endpoint": e.LogsEndpoint,
		"auth": map[string]any{"authenticator": "bearertokenauth"}}
	appProcessors := []string{"memory_limiter", "redaction", "resource/app", "transform/app"}
	pipelines := map[string]any{
		"logs": map[string]any{"receivers": logReceivers, "exporters": []string{"otlp_http"},
			"processors": []string{"memory_limiter", "redaction", "resource/subscription", "batch"}},
		"metrics": map[string]any{"receivers": []string{"host_metrics"}, "exporters": []string{"otlp_http"},
			"processors": []string{"memory_limiter", "redaction", "resource/subscription", "transform/datapoints", "batch"}},
		"logs/apps": map[string]any{"receivers": []string{"otlp/apps"}, "exporters": []string{"otlp_http"},
			"processors": append(slices.Clone(appProcessors), "batch")},
		"metrics/apps": map[string]any{"receivers": []string{"otlp/apps"}, "exporters": []string{"otlp_http"},
			"processors": append(slices.Clone(appProcessors), "transform/datapoints", "batch")},
	}
	if e.TracesEndpoint != "" {
		exporter["traces_endpoint"] = e.TracesEndpoint
		pipelines["traces/apps"] = map[string]any{"receivers": []string{"otlp/apps"}, "exporters": []string{"otlp_http"},
			"processors": append(slices.Clone(appProcessors), "batch")}
	}
	config := map[string]any{
		"extensions": map[string]any{
			"bearertokenauth": map[string]any{"header": e.TokenHeader, "scheme": "", "filename": TelemetryDir + "/token"},
			"basicauth/apps":  map[string]any{"htpasswd": map[string]any{"file": TelemetryAppLogins}},
		},
		"receivers": receivers,
		"processors": map[string]any{
			"memory_limiter": map[string]any{"check_interval": "1s", "limit_percentage": 80, "spike_limit_percentage": 20},
			"redaction": map[string]any{
				"allow_all_keys": true, "redact_all_types": true, "summary": "info",
				"ignored_keys":         []string{"mitstack.subscription.id", "container.name"},
				"blocked_key_patterns": []string{"(?i)(token|secret|password|apikey|credential|private_key|authorization|cookie)"},
				"blocked_values":       telemetryMasks,
			},
			"resource/subscription": map[string]any{"attributes": []any{
				map[string]any{"key": "mitstack.subscription.id", "value": subscription, "action": "upsert"}}},
			// The login an app pushed with names its app and subscription, over whatever its records claim.
			"resource/app": map[string]any{"attributes": []any{
				map[string]any{"key": loginAttribute, "from_context": "auth.username", "action": "upsert"}}},
			"transform/app": map[string]any{
				"log_statements":    []any{tagFromLogin, dropClaims("scope"), dropClaims("log")},
				"metric_statements": []any{tagFromLogin, dropClaims("scope"), dropClaims("datapoint")},
				"trace_statements":  []any{tagFromLogin, dropClaims("scope"), dropClaims("span"), dropClaims("spanevent")},
			},
			"transform/datapoints": map[string]any{"metric_statements": []string{
				`set(datapoint.attributes["mitstack.subscription.id"], resource.attributes["mitstack.subscription.id"])`}},
			"batch": map[string]any{},
		},
		"exporters": map[string]any{"otlp_http": exporter},
		"service": map[string]any{
			"extensions": []string{"bearertokenauth", "basicauth/apps"},
			"telemetry": map[string]any{"metrics": map[string]any{"readers": []any{map[string]any{"pull": map[string]any{
				"exporter": map[string]any{"prometheus": map[string]any{"host": "127.0.0.1", "port": 8888}}}}}}},
			"pipelines": pipelines,
		},
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return File{}, err
	}
	return File{Path: TelemetryDir + "/config.yaml", Mode: readableMode, Content: string(raw) + "\n"}, nil
}

const (
	appAddressEnv  = "MITSTACK_APP_OTLP_ADDRESS"
	loginAttribute = "mitstack.login"
)

var tagFromLogin = map[string]any{"context": "resource", "statements": []string{
	`set(resource.attributes["service.namespace"], Split(resource.attributes["` + loginAttribute + `"], ".")[0])`,
	`set(resource.attributes["mitstack.subscription.id"], Split(resource.attributes["` + loginAttribute + `"], ".")[1])`,
	`delete_key(resource.attributes, "` + loginAttribute + `")`,
}}

func dropClaims(context string) map[string]any {
	return map[string]any{"context": context, "statements": []string{
		`delete_key(` + context + `.attributes, "service.namespace")`,
		`delete_key(` + context + `.attributes, "mitstack.subscription.id")`,
	}}
}

// Unit runs the Collector with only SYS_CHROOT, the capability journalctl's chroot needs, and resolves each container's
// log path once as it starts, so a recreated container needs a restart of the unit.
func (t Telemetry) Unit() (File, error) {
	names, err := t.containers()
	if err != nil {
		return File{}, err
	}
	// The Collector refuses to start without its login file, which the host's agent writes only once an app subscribes.
	resolve := []string{
		fmt.Sprintf(`{ [ -e %[1]s ] || (umask 077 && : >%[1]s); }`, TelemetryAppLogins),
		readOrStop("apps", `docker network inspect -f "{{(index .IPAM.Config 0).Gateway}}" bridge`, "no gateway for the default bridge"),
	}
	run := []string{"exec docker run --rm --name " + telemetryName,
		"--network host --userns host --user 0:0 --read-only --cap-drop ALL --cap-add SYS_CHROOT --security-opt no-new-privileges",
		"--memory 256m --pids-limit 128 -v /:" + hostRoot + ":ro -v " + TelemetryDir + ":" + TelemetryDir + ":ro",
		"-e " + appAddressEnv + "=$$apps:" + TelemetryAppPort}
	for i, name := range names {
		resolve = append(resolve, readOrStop("log"+strconv.Itoa(i), `docker inspect -f "{{.LogPath}}" `+name, "no log path for "+name))
		run = append(run, fmt.Sprintf("-e MITSTACK_LOG_%d=%s$$log%d", i, hostRoot, i))
	}
	run = append(run, TelemetryImage, "--config="+TelemetryDir+"/config.yaml")
	content := "[Unit]\nDescription=mitstack telemetry Collector\nRequires=docker.service\nAfter=docker.service\n\n" +
		"[Service]\nExecStartPre=-/usr/bin/docker rm -f " + telemetryName + "\n" +
		"ExecStart=/bin/sh -c '" + strings.Join(append(resolve, strings.Join(run, " ")), " && ") + "'\n" +
		"Restart=always\nRestartSec=15\n\n[Install]\nWantedBy=multi-user.target\n"
	return File{Path: "/etc/systemd/system/" + TelemetryUnitName, Mode: readableMode, Content: content}, nil
}

// readOrStop is a step of the unit's start command that sets variable to what command prints, or stops the start with
// the reason in the journal when it prints nothing.
func readOrStop(variable, command, missing string) string {
	return fmt.Sprintf(`{ %[1]s=$$(%[2]s) && [ -n "$$%[1]s" ] || { echo "mitstack-telemetry: Docker names %[3]s" >&2; exit 1; }; }`,
		variable, command, missing)
}
