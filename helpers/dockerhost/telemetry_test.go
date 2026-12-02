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

const (
	telemetrySub     = "sub_0123456789ab"
	cockpitTraces    = "https://6170692e.traces.cockpit.fr-par.scw.cloud/otlp/v1/traces"
	appReceiver      = "otlp/apps"
	appLoginCheck    = "basicauth/apps"
	bridgeGateway    = `echo 172.17.0.1`
	logPathsOfDocker = `echo "/var/lib/docker/containers/$4/$4-json.log"`
)

var appPipelines = []string{"logs/apps", "metrics/apps"}

func withTraces(e dockerhost.TelemetryExport) dockerhost.TelemetryExport {
	e.TracesEndpoint = cockpitTraces
	return e
}

func renderedConfig(t *testing.T, e dockerhost.TelemetryExport) map[string]any {
	t.Helper()
	file, err := hostTelemetry.Config(e, telemetrySub)
	if err != nil {
		t.Fatalf("Config(%+v, %q): %v", e, telemetrySub, err)
	}
	return decodeJSON(t, []byte(file.Content))
}

func section(config map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		config, _ = config[key].(map[string]any)
	}
	return config
}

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
		"otlpTracesEndpoint":  cockpitTraces,
		"subscriptionId":      "sub_cockpit",
	}

	got := dockerhost.OTLPBackend(outputs)

	if want := withTraces(cockpit); got != want {
		t.Errorf("OTLPBackend(%v) = %+v; want %+v", outputs, got, want)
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
	hostReceivers := maps.Clone(receivers)
	delete(hostReceivers, appReceiver)
	for _, endpoint := range endpointsIn(hostReceivers) {
		if !onLoopback(endpoint) {
			t.Errorf("a receiver of the host's own records listens on %q; want 127.0.0.1 alone", endpoint)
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
	if names := slices.Sorted(maps.Keys(pipelines)); !slices.Equal(names, []string{"logs", "logs/apps", "metrics", "metrics/apps"}) {
		t.Errorf("the config runs the pipelines %v; want the host's and the apps' logs and metrics, and no traces pipeline", names)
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

func TestTelemetryConfig_TakesAppRecordsOverHTTPOnTheAddressTheUnitGivesBehindALoginCheck(t *testing.T) {
	config := renderedConfig(t, cockpit)

	protocols := section(config, "receivers", appReceiver, "protocols")
	http := section(protocols, "http")
	if len(protocols) != 1 || http == nil {
		t.Errorf("the %s receiver declares the protocols %v; want OTLP/HTTP alone", appReceiver, protocols)
	}
	if endpoint := http["endpoint"]; endpoint != "${env:MITSTACK_APP_OTLP_ADDRESS}" {
		t.Errorf("the %s receiver listens on %v; want ${env:MITSTACK_APP_OTLP_ADDRESS}, the address the unit reads from Docker", appReceiver, endpoint)
	}
	if check := section(http, "auth")["authenticator"]; check != appLoginCheck {
		t.Errorf("the %s receiver checks a login with %v; want %s", appReceiver, check, appLoginCheck)
	}
	if file := section(config, "extensions", appLoginCheck, "htpasswd")["file"]; file != dockerhost.TelemetryAppLogins || !strings.HasPrefix(dockerhost.TelemetryAppLogins, dockerhost.TelemetryDir+"/") {
		t.Errorf("%s reads its logins from %v; want dockerhost.TelemetryAppLogins %q, under %s", appLoginCheck, file, dockerhost.TelemetryAppLogins, dockerhost.TelemetryDir)
	}
	if started := namesIn(config["service"], "extensions"); !slices.Contains(started, appLoginCheck) {
		t.Errorf("the service starts the extensions %v; want %s among them", started, appLoginCheck)
	}
}

func TestTelemetryConfig_WritesEachAppRecordsAppAndSubscriptionFromItsLoginAndNeverTheHostsSubscription(t *testing.T) {
	config := renderedConfig(t, withTraces(cockpit))

	pipelines := section(config, "service", "pipelines")
	for _, name := range append(slices.Clone(appPipelines), "traces/apps") {
		pipeline := pipelines[name]
		if receivers := namesIn(pipeline, "receivers"); !slices.Equal(receivers, []string{appReceiver}) {
			t.Errorf("the %s pipeline takes records from %v; want %s alone", name, receivers, appReceiver)
		}
		processors := namesIn(pipeline, "processors")
		redacted, tagged := slices.Index(processors, "redaction"), slices.Index(processors, "resource/app")
		if redacted < 0 || tagged < redacted || !slices.Contains(processors, "transform/app") || slices.Contains(processors, "resource/subscription") {
			t.Errorf("the %s pipeline runs the processors %v; want redaction, then resource/app and transform/app, and never resource/subscription", name, processors)
		}
		if exporters := namesIn(pipeline, "exporters"); !slices.Equal(exporters, []string{"otlp_http"}) {
			t.Errorf("the %s pipeline exports through %v; want otlp_http alone", name, exporters)
		}
	}
	for _, name := range []string{"logs", "metrics"} {
		if receivers := namesIn(pipelines[name], "receivers"); slices.Contains(receivers, appReceiver) {
			t.Errorf("the host's %s pipeline takes records from %v; want none from %s, whose records carry an app's own subscription", name, receivers, appReceiver)
		}
	}
	if from := fromContextsIn(section(config, "processors", "resource/app")); !slices.Equal(from, []string{"auth.username"}) {
		t.Errorf("resource/app reads the request's %v; want auth.username, the login the request passed", from)
	}
}

func TestTelemetryConfig_ExportsAppTracesOnlyWhenTheBackendNamesATracesEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name       string
		export     dockerhost.TelemetryExport
		wantTraces string
	}{
		{"a backend with no traces endpoint keeps the logs and metrics pipelines alone", cockpit, ""},
		{"a backend with a traces endpoint gains the apps' traces pipeline", withTraces(cockpit), cockpitTraces},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := renderedConfig(t, tc.export)

			pipelines := slices.Sorted(maps.Keys(section(config, "service", "pipelines")))
			want := []string{"logs", "logs/apps", "metrics", "metrics/apps"}
			if tc.wantTraces != "" {
				want = append(want, "traces/apps")
			}
			if !slices.Equal(pipelines, want) {
				t.Errorf("the config runs the pipelines %v; want %v", pipelines, want)
			}
			exporter := section(config, "exporters", "otlp_http")
			if traces, _ := exporter["traces_endpoint"].(string); traces != tc.wantTraces {
				t.Errorf("the exporter sends traces to %q; want %q", traces, tc.wantTraces)
			}
			if _, set := exporter["tls"]; set {
				t.Errorf("the exporter sets tls %v; want the default, which verifies the backend's certificate", exporter["tls"])
			}
		})
	}
}

func fromContextsIn(processor map[string]any) []string {
	actions, _ := processor["attributes"].([]any)
	var found []string
	for _, action := range actions {
		settings, _ := action.(map[string]any)
		if from, set := settings["from_context"].(string); set {
			found = append(found, from)
		}
	}
	return found
}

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
		{"a traces endpoint over plain http", func(_ *dockerhost.Telemetry, e *dockerhost.TelemetryExport, _ *string) {
			e.TracesEndpoint = "http://6170692e.traces.cockpit.fr-par.scw.cloud/otlp/v1/traces"
		}},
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
	ran, out, err := runExecStart(t, logPathsOfDocker, bridgeGateway)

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
			ran, out, err := runExecStart(t, inspect, bridgeGateway)

			if err == nil || ran != "" {
				t.Errorf("after %s the unit's start command = %v after docker run %q: %s; want it failed before docker run, so systemd retries it", name, err, ran, out)
			}
			if reason := "Docker names no log path for pull-agent"; !strings.Contains(string(out), reason) {
				t.Errorf("after %s the unit's start command printed %q; want %q, so the journal says why it stopped", name, out, reason)
			}
		})
	}
}

func TestTelemetryUnit_BindsTheAppReceiverToTheDefaultBridgesGatewayOnItsOwnPort(t *testing.T) {
	ran, out, err := runExecStart(t, logPathsOfDocker, `[ "$2 $5" = "inspect bridge" ] || exit 1; echo 172.17.0.1`)

	if err != nil || ran == "" {
		t.Fatalf("the unit's start command = %v after docker run %q: %s; want docker run", err, ran, out)
	}
	args := strings.Split(strings.TrimSuffix(ran, "\n"), "\n")
	env := "MITSTACK_APP_OTLP_ADDRESS=172.17.0.1:" + dockerhost.TelemetryAppPort
	if i := slices.Index(args, env); i < 1 || args[i-1] != "-e" {
		t.Errorf("docker run %q; want -e %s, the default bridge's gateway, which every app network reaches", args, env)
	}
}

func TestTelemetryUnit_FailsToStartWhileDockerNamesNoGatewayForTheDefaultBridge(t *testing.T) {
	for name, gateway := range map[string]string{
		"a network inspect that fails":       `exit 1`,
		"a network inspect that prints none": `:`,
	} {
		t.Run(name, func(t *testing.T) {
			ran, out, err := runExecStart(t, logPathsOfDocker, gateway)

			if err == nil || ran != "" {
				t.Errorf("after %s the unit's start command = %v after docker run %q: %s; want it failed before docker run, so systemd retries it", name, err, ran, out)
			}
			if reason := "Docker names no gateway for the default bridge"; !strings.Contains(string(out), reason) {
				t.Errorf("after %s the unit's start command printed %q; want %q, so the journal says why it stopped", name, out, reason)
			}
		})
	}
}

func TestTelemetryUnit_MakesAnEmptyLoginFileOnlyWhileTheHostHoldsNone(t *testing.T) {
	for _, tc := range []struct {
		name, held, want string
	}{
		{"a host with no login file gets an empty one", "", ""},
		{"a host whose agent wrote its apps' logins keeps them", "shop.sub_0000000shop1:{SHA}fixture\n", "shop.sub_0000000shop1:{SHA}fixture\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			logins := filepath.Join(dir, filepath.Base(dockerhost.TelemetryAppLogins))
			if tc.held != "" {
				if err := os.WriteFile(logins, []byte(tc.held), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			ran, out, err := runExecStartWith(t, logPathsOfDocker, bridgeGateway, logins)

			if err != nil || ran == "" {
				t.Fatalf("the unit's start command = %v after docker run %q: %s; want docker run", err, ran, out)
			}
			info, err := os.Stat(logins)
			if err != nil {
				t.Fatalf("after the unit's start command the login file: %v; want it present, since the Collector refuses to start without it", err)
			}
			got, _ := os.ReadFile(logins)
			if string(got) != tc.want || info.Mode().Perm() != 0o600 {
				t.Errorf("the login file holds %q with mode %v; want %q with mode 0600", got, info.Mode().Perm(), tc.want)
			}
		})
	}
}

// runExecStart runs the unit's start command with a docker whose inspect runs the shell text inspect and whose network
// inspect runs gateway, and returns the arguments of the docker run it made, one a line.
func runExecStart(t *testing.T, inspect, gateway string) (string, []byte, error) {
	t.Helper()
	return runExecStartWith(t, inspect, gateway, filepath.Join(t.TempDir(), filepath.Base(dockerhost.TelemetryAppLogins)))
}

// runExecStartWith is runExecStart with the host's login file at logins.
func runExecStartWith(t *testing.T, inspect, gateway, logins string) (string, []byte, error) {
	t.Helper()
	unit, err := hostTelemetry.Unit()
	if err != nil {
		t.Fatalf("Unit(): %v", err)
	}
	var command string
	for _, line := range strings.Split(unit.Content, "\n") {
		if rest, found := strings.CutPrefix(line, "ExecStart=/bin/sh -c '"); found {
			command = strings.NewReplacer("$$", "$", dockerhost.TelemetryAppLogins, logins).Replace(strings.TrimSuffix(rest, "'"))
		}
	}
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	fake := "#!/bin/sh\nif [ \"$1\" = inspect ]; then " + inspect + "; exit 0; fi\n" +
		"if [ \"$1\" = network ]; then " + gateway + "; exit 0; fi\nprintf '%s\\n' \"$@\" > " + calls + "\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	ran, _ := os.ReadFile(calls)
	return string(ran), out, err
}
