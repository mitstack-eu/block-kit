package dockerhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mitstack-eu/block-kit/helpers/telemetry"
)

const (
	// TelemetryMetrics serves the Collector's own metrics, its failed exports among them, to the host alone.
	TelemetryMetrics = "http://127.0.0.1:8888/metrics"
	// TelemetryOTLPLogs is where a program on the host posts its own OTLP/HTTP log records, an address no other machine reaches.
	TelemetryOTLPLogs    = "http://" + telemetryOTLPAddress + "/v1/logs"
	telemetryOTLPAddress = "127.0.0.1:4318"
	// TelemetryAppPort listens on the default bridge's gateway, which a container on any app network reaches.
	TelemetryAppPort = "4319"
	// TelemetryAppLogins has one htpasswd user <app>.<subscription> per subscription, read only as the Collector starts.
	TelemetryAppLogins = TelemetryDir + "/apps.htpasswd"
	// TelemetryDir sits on the memory-backed /run so the push token never reaches disk.
	TelemetryDir      = "/run/mitstack-telemetry"
	TelemetryUnitName = "mitstack-telemetry.service"
	telemetryName     = "mitstack-telemetry"
	edgeContainer     = "caddy"
	collectorHostRoot = "/hostfs"
)

// Telemetry ships a host's journal, its metrics and the logs of the edge and of each container Containers names.
type Telemetry struct {
	Containers []string
}

var containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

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

// Config is the Collector's YAML config written as JSON; with no tls key, its exporter verifies the backend's certificate.
func (t Telemetry) Config(e telemetry.Export, subscription string) (File, error) {
	names, err := t.containers()
	if err != nil {
		return File{}, err
	}
	if err := e.Validate(); err != nil {
		return File{}, err
	}
	if subscription == "" {
		return File{}, errors.New("the telemetry names no subscription to tag its records with")
	}
	receivers := map[string]any{
		"journald": map[string]any{"root_path": collectorHostRoot, "journalctl_path": "/usr/bin/journalctl", "priority": "info", "start_at": "end"},
		// The receiver opens only the protocols it names, so OTLP/gRPC stays shut.
		"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{"endpoint": telemetryOTLPAddress}}},
		"otlp/apps": map[string]any{"protocols": map[string]any{"http": map[string]any{
			"endpoint": "${env:" + appAddressEnv + "}", "auth": map[string]any{"authenticator": "basicauth/apps"}}}},
		"host_metrics": map[string]any{"root_path": collectorHostRoot, "collection_interval": "60s", "scrapers": map[string]any{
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
	pipelines := map[string]any{
		"logs": map[string]any{"receivers": logReceivers, "exporters": []string{"otlp_http"},
			"processors": []string{"memory_limiter", "redaction", "resource/subscription", "batch"}},
		"metrics": map[string]any{"receivers": []string{"host_metrics"}, "exporters": []string{"otlp_http"},
			"processors": []string{"memory_limiter", "redaction", "resource/subscription", "transform/datapoints", "batch"}},
		"logs/apps":    appPipeline(),
		"metrics/apps": appPipeline("transform/datapoints"),
	}
	if e.TracesEndpoint != "" {
		exporter["traces_endpoint"] = e.TracesEndpoint
		pipelines["traces/apps"] = appPipeline()
	}
	processors := telemetry.Processors(subscription, "container.name")
	// The login an app pushed with names its app and subscription, over whatever its records claim.
	processors["resource/app"] = map[string]any{"attributes": []any{
		map[string]any{"key": loginAttribute, "from_context": "auth.username", "action": "upsert"}}}
	processors["transform/app"] = map[string]any{
		"log_statements":    []any{tagFromLogin, dropClaims("scope"), dropClaims("log")},
		"metric_statements": []any{tagFromLogin, dropClaims("scope"), dropClaims("datapoint")},
		"trace_statements": []any{tagFromLogin, dropClaims("scope"), dropClaims("span"), dropClaims("spanevent"),
			map[string]any{"context": "span", "statements": []string{telemetry.DropUnmaskable}}},
	}
	processors["transform/datapoints"] = map[string]any{"metric_statements": []string{telemetry.TagDatapoint}}
	config := map[string]any{
		"extensions": map[string]any{
			"bearertokenauth": e.TokenAuth(TelemetryDir + "/token"),
			"basicauth/apps":  map[string]any{"htpasswd": map[string]any{"file": TelemetryAppLogins}},
		},
		"receivers":  receivers,
		"processors": processors,
		"exporters":  map[string]any{"otlp_http": exporter},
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

// appPipeline skips resource/subscription, so an app's records never carry the host's subscription.
func appPipeline(extra ...string) map[string]any {
	processors := append([]string{"memory_limiter", "redaction", "resource/app", "transform/app"}, extra...)
	return map[string]any{"receivers": []string{"otlp/apps"}, "exporters": []string{"otlp_http"},
		"processors": append(processors, "batch")}
}

const (
	appAddressEnv  = "MITSTACK_APP_OTLP_ADDRESS"
	loginAttribute = "mitstack.login"
)

var tagFromLogin = map[string]any{"context": "resource", "statements": []string{
	`set(resource.attributes["service.namespace"], Split(resource.attributes["` + loginAttribute + `"], ".")[0])`,
	`set(resource.attributes["` + telemetry.SubscriptionKey + `"], Split(resource.attributes["` + loginAttribute + `"], ".")[1])`,
	`delete_key(resource.attributes, "` + loginAttribute + `")`,
}}

func dropClaims(context string) map[string]any {
	return map[string]any{"context": context, "statements": []string{
		`delete_key(` + context + `.attributes, "service.namespace")`,
		`delete_key(` + context + `.attributes, "` + telemetry.SubscriptionKey + `")`,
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
		"--memory 256m --pids-limit 128 -v /:" + collectorHostRoot + ":ro -v " + TelemetryDir + ":" + TelemetryDir + ":ro",
		"-e " + appAddressEnv + "=$$apps:" + TelemetryAppPort}
	for i, name := range names {
		resolve = append(resolve, readOrStop("log"+strconv.Itoa(i), `docker inspect -f "{{.LogPath}}" `+name, "no log path for "+name))
		run = append(run, fmt.Sprintf("-e MITSTACK_LOG_%d=%s$$log%d", i, collectorHostRoot, i))
	}
	run = append(run, telemetry.Image, "--config="+TelemetryDir+"/config.yaml")
	content := "[Unit]\nDescription=mitstack telemetry Collector\nRequires=docker.service\nAfter=docker.service\n\n" +
		"[Service]\nExecStartPre=-/usr/bin/docker rm -f " + telemetryName + "\n" +
		"ExecStart=/bin/sh -c '" + strings.Join(append(resolve, strings.Join(run, " ")), " && ") + "'\n" +
		"Restart=always\nRestartSec=15\n\n[Install]\nWantedBy=multi-user.target\n"
	return File{Path: "/etc/systemd/system/" + TelemetryUnitName, Mode: readableMode, Content: content}, nil
}

func readOrStop(variable, command, missing string) string {
	return fmt.Sprintf(`{ %[1]s=$$(%[2]s) && [ -n "$$%[1]s" ] || { echo "mitstack-telemetry: Docker names %[3]s" >&2; exit 1; }; }`,
		variable, command, missing)
}
