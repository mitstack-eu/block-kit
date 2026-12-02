package dockerhost_test

import (
	"encoding/json"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
)

var (
	cockpit = dockerhost.TelemetryExport{
		MetricsEndpoint: "https://6170692e.metrics.cockpit.fr-par.scw.cloud/otlp/v1/metrics",
		LogsEndpoint:    "https://6170692e.logs.cockpit.fr-par.scw.cloud/otlp/v1/logs",
		TokenHeader:     "X-TOKEN",
	}
	hostTelemetry = dockerhost.Telemetry{Containers: []string{"pull-agent"}}
)

const telemetrySub = "sub_0123456789ab"

func decodeJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return v
}

func TestOTLPBackend_ReadsTheBoundResourcesOutputs(t *testing.T) {
	outputs := map[string]string{
		"otlpMetricsEndpoint": cockpit.MetricsEndpoint,
		"otlpLogsEndpoint":    cockpit.LogsEndpoint,
		"otlpTokenHeader":     cockpit.TokenHeader,
		"otlpTracesEndpoint":  "https://6170692e.traces.cockpit.fr-par.scw.cloud/otlp/v1/traces",
		"subscriptionId":      "sub_cockpit",
	}

	got := dockerhost.OTLPBackend(outputs)

	if got != cockpit {
		t.Errorf("OTLPBackend(%v) = %+v; want %+v", outputs, got, cockpit)
	}
}

func TestTelemetryConfig_ShipsTheJournalEachContainersLogsAndTheMetricsThroughOneExporter(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "telemetry-config.json"))
	if err != nil {
		t.Fatalf("reading the golden config: %v", err)
	}

	file, err := hostTelemetry.Config(cockpit, telemetrySub)

	if err != nil {
		t.Fatalf("Config(%+v, %q): %v", cockpit, telemetrySub, err)
	}
	if file.Path != "/run/mitstack-telemetry/config.yaml" || file.Mode != "0644" {
		t.Errorf("the config is written to %s with mode %s; want /run/mitstack-telemetry/config.yaml with mode 0644", file.Path, file.Mode)
	}
	got := decodeJSON(t, []byte(file.Content))
	if !reflect.DeepEqual(got, decodeJSON(t, want)) {
		t.Errorf("Config(%+v, %q) =\n%s\nwant testdata/telemetry-config.json:\n%s", cockpit, telemetrySub, file.Content, want)
	}
	exporters, _ := got["exporters"].(map[string]any)
	otlp, _ := exporters["otlp_http"].(map[string]any)
	if len(exporters) != 1 || otlp == nil {
		t.Fatalf("the config holds the exporters %v; want the one otlp_http", exporters)
	}
	if _, set := otlp["tls"]; set {
		t.Errorf("the exporter sets tls %v; want the default, which verifies the backend's certificate", otlp["tls"])
	}
}

func TestTelemetryConfig_ReadsThePushTokenFromMemoryNeverFromTheHostsDisk(t *testing.T) {
	file, err := hostTelemetry.Config(cockpit, telemetrySub)

	if err != nil {
		t.Fatalf("Config(%+v, %q): %v", cockpit, telemetrySub, err)
	}
	extensions, _ := decodeJSON(t, []byte(file.Content))["extensions"].(map[string]any)
	auth, _ := extensions["bearertokenauth"].(map[string]any)
	if token, _ := auth["filename"].(string); !strings.HasPrefix(token, "/run/") {
		t.Errorf("the Collector reads the push token from %v; want a file under /run, which systemd keeps in memory", auth["filename"])
	}
}

func TestTelemetryConfig_TakesOTLPLogRecordsOverHTTPOnTheHostsLoopbackAlone(t *testing.T) {
	file, err := hostTelemetry.Config(cockpit, telemetrySub)

	if err != nil {
		t.Fatalf("Config(%+v, %q): %v", cockpit, telemetrySub, err)
	}
	receivers, _ := decodeJSON(t, []byte(file.Content))["receivers"].(map[string]any)
	otlp, _ := receivers["otlp"].(map[string]any)
	protocols, _ := otlp["protocols"].(map[string]any)
	if _, http := protocols["http"]; len(protocols) != 1 || !http {
		t.Errorf("the otlp receiver declares the protocols %v; want OTLP/HTTP alone", protocols)
	}
	for name, protocol := range protocols {
		settings, _ := protocol.(map[string]any)
		endpoint, _ := settings["endpoint"].(string)
		if !onLoopback(endpoint) {
			t.Errorf("the otlp receiver's %s protocol listens on %q; want 127.0.0.1 and a port, never the Collector's default", name, endpoint)
		}
	}
	for _, endpoint := range endpointsIn(receivers) {
		if !onLoopback(endpoint) {
			t.Errorf("a receiver listens on %q; want 127.0.0.1 alone", endpoint)
		}
	}
}

func TestTelemetryConfig_PassesOTLPRecordsThroughTheJournalsProcessorsInTheLogsPipelineAlone(t *testing.T) {
	file, err := hostTelemetry.Config(cockpit, telemetrySub)

	if err != nil {
		t.Fatalf("Config(%+v, %q): %v", cockpit, telemetrySub, err)
	}
	service, _ := decodeJSON(t, []byte(file.Content))["service"].(map[string]any)
	pipelines, _ := service["pipelines"].(map[string]any)
	var takenBy []string
	for name, pipeline := range pipelines {
		if slices.Contains(namesIn(pipeline, "receivers"), "otlp") {
			takenBy = append(takenBy, name)
		}
	}
	if names := slices.Sorted(maps.Keys(pipelines)); !slices.Equal(names, []string{"logs", "metrics"}) {
		t.Errorf("the config runs the pipelines %v; want logs and metrics alone, so no traces pipeline", names)
	}
	if !slices.Equal(takenBy, []string{"logs"}) {
		t.Errorf("the otlp receiver feeds the pipelines %v; want the logs pipeline alone", takenBy)
	}
	logs := pipelines["logs"]
	if !slices.Contains(namesIn(logs, "receivers"), "journald") {
		t.Errorf("the logs pipeline is %v; want the journal beside the otlp receiver", logs)
	}
	if processors := namesIn(logs, "processors"); !slices.Contains(processors, "redaction") || !slices.Contains(processors, "resource/subscription") {
		t.Errorf("the logs pipeline runs the processors %v; want redaction and resource/subscription among them", processors)
	}
	if exporters := namesIn(logs, "exporters"); !slices.Equal(exporters, []string{"otlp_http"}) {
		t.Errorf("the logs pipeline exports through %v; want otlp_http alone", exporters)
	}
}

// endpointsIn returns every endpoint value found at any depth under the decoded config section v.
func endpointsIn(v any) []string {
	var found []string
	switch v := v.(type) {
	case map[string]any:
		for key, child := range v {
			if endpoint, isString := child.(string); key == "endpoint" && isString {
				found = append(found, endpoint)
			}
			found = append(found, endpointsIn(child)...)
		}
	case []any:
		for _, child := range v {
			found = append(found, endpointsIn(child)...)
		}
	}
	return found
}

func onLoopback(endpoint string) bool {
	host, port, err := net.SplitHostPort(endpoint)
	return err == nil && host == "127.0.0.1" && port != ""
}

// namesIn returns the names the decoded pipeline holds under key.
func namesIn(pipeline any, key string) []string {
	settings, _ := pipeline.(map[string]any)
	values, _ := settings[key].([]any)
	var names []string
	for _, value := range values {
		name, _ := value.(string)
		names = append(names, name)
	}
	return names
}

func TestTelemetryConfig_RefusesAnExportOrContainerItCannotTrust(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*dockerhost.Telemetry, *dockerhost.TelemetryExport, *string)
	}{
		{"a metrics endpoint over plain http", func(_ *dockerhost.Telemetry, e *dockerhost.TelemetryExport, _ *string) {
			e.MetricsEndpoint = "http://6170692e.metrics.cockpit.fr-par.scw.cloud/otlp/v1/metrics"
		}},
		{"no logs endpoint", func(_ *dockerhost.Telemetry, e *dockerhost.TelemetryExport, _ *string) { e.LogsEndpoint = "" }},
		{"no token header", func(_ *dockerhost.Telemetry, e *dockerhost.TelemetryExport, _ *string) { e.TokenHeader = "" }},
		{"a token header carrying a second line", func(_ *dockerhost.Telemetry, e *dockerhost.TelemetryExport, _ *string) {
			e.TokenHeader = "X-TOKEN\r\nHost: evil.example.com"
		}},
		{"no subscription id", func(_ *dockerhost.Telemetry, _ *dockerhost.TelemetryExport, sub *string) { *sub = "" }},
		{"a container name carrying a shell command", func(h *dockerhost.Telemetry, _ *dockerhost.TelemetryExport, _ *string) {
			h.Containers = []string{"agent;reboot"}
		}},
		{"the edge named again", func(h *dockerhost.Telemetry, _ *dockerhost.TelemetryExport, _ *string) {
			h.Containers = []string{"caddy"}
		}},
		{"a container named twice", func(h *dockerhost.Telemetry, _ *dockerhost.TelemetryExport, _ *string) {
			h.Containers = []string{"pull-agent", "pull-agent"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, e, sub := dockerhost.Telemetry{Containers: slices.Clone(hostTelemetry.Containers)}, cockpit, telemetrySub
			tc.mutate(&h, &e, &sub)

			file, err := h.Config(e, sub)

			if err == nil {
				t.Errorf("Config(%+v, %q) rendered\n%s\nwant an error", e, sub, file.Content)
			}
		})
	}
}

func TestTelemetryUnit_RunsThePinnedCollectorWithEachContainersLogPath(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "telemetry.service"))
	if err != nil {
		t.Fatalf("reading the golden unit: %v", err)
	}

	unit, err := hostTelemetry.Unit()

	if err != nil {
		t.Fatalf("Unit(): %v", err)
	}
	if unit.Path != "/etc/systemd/system/mitstack-telemetry.service" || unit.Mode != "0644" || unit.Content != string(want) {
		t.Errorf("Unit() = %s mode %s:\n%s\nwant /etc/systemd/system/mitstack-telemetry.service mode 0644:\n%s", unit.Path, unit.Mode, unit.Content, want)
	}
}

func TestTelemetryUnit_StartsTheCollectorWithEachLogPathDockerNames(t *testing.T) {
	ran, out, err := runExecStart(t, `echo "/var/lib/docker/containers/$4/$4-json.log"`)

	if err != nil || ran == "" {
		t.Fatalf("the unit's start command = %v after docker run %q: %s; want docker run", err, ran, out)
	}
	args := strings.Split(strings.TrimSuffix(ran, "\n"), "\n")
	for _, env := range []string{
		"MITSTACK_LOG_0=/hostfs/var/lib/docker/containers/caddy/caddy-json.log",
		"MITSTACK_LOG_1=/hostfs/var/lib/docker/containers/pull-agent/pull-agent-json.log",
	} {
		if i := slices.Index(args, env); i < 1 || args[i-1] != "-e" {
			t.Errorf("docker run %q; want -e %s", args, env)
		}
	}
	if got := args[len(args)-2:]; !slices.Equal(got, []string{dockerhost.TelemetryImage, "--config=/run/mitstack-telemetry/config.yaml"}) {
		t.Errorf("docker run ends with %q; want the pinned image %s and its config", got, dockerhost.TelemetryImage)
	}
}

func TestTelemetryUnit_FailsToStartWhileDockerNamesNoLogPathForAContainer(t *testing.T) {
	for name, inspect := range map[string]string{
		"an inspect that fails":       `[ "$4" != pull-agent ] || exit 1; echo "/var/lib/docker/containers/$4/$4-json.log"`,
		"an inspect that prints none": `[ "$4" = pull-agent ] || echo "/var/lib/docker/containers/$4/$4-json.log"`,
	} {
		t.Run(name, func(t *testing.T) {
			ran, out, err := runExecStart(t, inspect)

			if err == nil || ran != "" {
				t.Errorf("after %s the unit's start command = %v after docker run %q: %s; want it failed before docker run, so systemd retries it", name, err, ran, out)
			}
		})
	}
}

// runExecStart runs the unit's start command with a docker whose inspect runs the shell text inspect, and returns the
// arguments of the docker run it made, one a line.
func runExecStart(t *testing.T, inspect string) (string, []byte, error) {
	t.Helper()
	unit, err := hostTelemetry.Unit()
	if err != nil {
		t.Fatalf("Unit(): %v", err)
	}
	var command string
	for _, line := range strings.Split(unit.Content, "\n") {
		if rest, found := strings.CutPrefix(line, "ExecStart=/bin/sh -c '"); found {
			command = strings.ReplaceAll(strings.TrimSuffix(rest, "'"), "$$", "$")
		}
	}
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	fake := "#!/bin/sh\nif [ \"$1\" = inspect ]; then " + inspect + "; exit 0; fi\nprintf '%s\\n' \"$@\" > " + calls + "\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	ran, _ := os.ReadFile(calls)
	return string(ran), out, err
}
