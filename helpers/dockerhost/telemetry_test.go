package dockerhost_test

import (
	"encoding/json"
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
	if file.Path != "/etc/mitstack-telemetry/config.yaml" || file.Mode != "0644" {
		t.Errorf("the config is written to %s with mode %s; want /etc/mitstack-telemetry/config.yaml with mode 0644", file.Path, file.Mode)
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
	fake := "#!/bin/sh\nif [ \"$1\" = inspect ]; then echo \"/var/lib/docker/containers/$5/$5-json.log\"; exit 0; fi\n" +
		"printf '%s\\n' \"$@\" > " + calls + "\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")

	out, err := cmd.CombinedOutput()

	if err != nil {
		t.Fatalf("the unit's ExecStart %q: %v\n%s", command, err, out)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("the unit's ExecStart never ran docker run: %v", err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	for _, env := range []string{
		"MITSTACK_LOG_0=/hostfs/var/lib/docker/containers/caddy/caddy-json.log",
		"MITSTACK_LOG_1=/hostfs/var/lib/docker/containers/pull-agent/pull-agent-json.log",
	} {
		if i := slices.Index(args, env); i < 1 || args[i-1] != "-e" {
			t.Errorf("docker run %q; want -e %s", args, env)
		}
	}
	if got := args[len(args)-2:]; !slices.Equal(got, []string{dockerhost.TelemetryImage, "--config=/etc/mitstack-telemetry/config.yaml"}) {
		t.Errorf("docker run ends with %q; want the pinned image %s and its config", got, dockerhost.TelemetryImage)
	}
}
