//go:build telemetrycollector

package dockerhost_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
)

// otlpGRPCPort is where the Collector's otlp receiver opens OTLP/gRPC by default.
const otlpGRPCPort = "4317"

// The pinned Collector masks a password before it leaves the host and counts a push the backend refused.
func TestTelemetryCollector_MasksSecretsAndCountsARefusedPush(t *testing.T) {
	next, edgeLog := startCollector(t)
	line := `{"log":"login ok password=hunter2 for user\n","stream":"stdout","time":"2026-12-01T20:00:00.000000000Z"}` + "\n"
	if err := os.WriteFile(edgeLog, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	logs := logsPushHolding(next, "login ok")
	res, err := http.Get(dockerhost.TelemetryMetrics)

	if err != nil {
		t.Fatalf("GET %s: %v", dockerhost.TelemetryMetrics, err)
	}
	metrics, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(logs, "hunter2") || !strings.Contains(logs, telemetrySub) || !strings.Contains(logs, "caddy") {
		t.Errorf("the edge's log reached the backend as %q; want the password masked, the subscription id and the container name", logs)
	}
	failed := false
	for _, l := range strings.Split(string(metrics), "\n") {
		if rest, found := strings.CutPrefix(l, "otelcol_exporter_send_failed_metric_points{"); found && !strings.HasSuffix(rest, "} 0") {
			failed = true
		}
	}
	if !failed {
		t.Errorf("%s holds no failed metric points after a push answered 401:\n%s", dockerhost.TelemetryMetrics, metrics)
	}
}

func TestTelemetryCollector_ExportsARecordPostedOnLoopbackAndAnswersNowhereElse(t *testing.T) {
	next, _ := startCollector(t)
	record := `{"resourceLogs":[{"resource":{"attributes":[{"key":"mitstack.subscription.id","value":{"stringValue":"sub_spoofed"}}]},` +
		`"scopeLogs":[{"logRecords":[{"body":{"stringValue":"backup done password=hunter2"}}]}]}]}`

	res, err := http.Post(dockerhost.TelemetryOTLPLogs, "application/json", strings.NewReader(record))

	if err != nil {
		t.Fatalf("POST %s: %v", dockerhost.TelemetryOTLPLogs, err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST %s answered %s; want 200 OK", dockerhost.TelemetryOTLPLogs, res.Status)
	}
	logs := logsPushHolding(next, "backup done")
	if strings.Contains(logs, "hunter2") || strings.Contains(logs, "sub_spoofed") || !strings.Contains(logs, telemetrySub) {
		t.Errorf("the posted record reached the backend as %q; want the password masked and the subscription id %s in place of the one it claimed", logs, telemetrySub)
	}
	for _, address := range addressesBeyondTheReceiver(t) {
		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			conn.Close()
			t.Errorf("%s answered; want the Collector to take OTLP on %s alone", address, dockerhost.TelemetryOTLPLogs)
		}
	}
}

// startCollector runs the pinned Collector on the host as its unit does, pushing to a test backend that refuses every
// metrics push, and returns once the first metrics push arrives, with the next push and the edge's log file.
func startCollector(t *testing.T) (next func() string, edgeLog string) {
	t.Helper()
	pushes := make(chan string, 64)
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			if z, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
				body, _ = io.ReadAll(z)
			}
		}
		if r.Header.Get("X-TOKEN") != "push-token-for-the-test" {
			body = []byte("no push token")
		}
		if r.URL.Path == "/otlp/v1/metrics" {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.Header().Set("Content-Type", "application/x-protobuf")
		}
		select {
		case pushes <- r.URL.Path + " " + string(body):
		default:
		}
	}))
	t.Cleanup(backend.Close)
	// Not t.TempDir, which may sit under GOTMPDIR in a home that root with every capability dropped cannot pass through.
	dir, err := os.MkdirTemp(os.TempDir(), "telemetry-collector-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	export := dockerhost.TelemetryExport{
		MetricsEndpoint: backend.URL + "/otlp/v1/metrics", LogsEndpoint: backend.URL + "/otlp/v1/logs", TokenHeader: "X-TOKEN",
	}
	config, err := hostTelemetry.Config(export, telemetrySub)
	if err != nil {
		t.Fatal(err)
	}
	unit, err := hostTelemetry.Unit()
	if err != nil {
		t.Fatal(err)
	}
	edgeLog = filepath.Join(dir, "caddy-json.log")
	// The runner owns these files, and root with every capability dropped reads only a file it owns or one open to all.
	for name, content := range map[string]string{
		"config.yaml": config.Content, "token": "push-token-for-the-test", "caddy-json.log": "", "pull-agent-json.log": "",
		"ca.pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: backend.Certificate().Raw})),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	realDocker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nif [ \"$1\" = inspect ]; then echo \"" + dir + "/$4-json.log\"; exit 0; fi\nexec " + realDocker + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	name := "mitstack-telemetry-test-" + strconv.Itoa(os.Getpid())
	var command string
	for _, line := range strings.Split(unit.Content, "\n") {
		if rest, found := strings.CutPrefix(line, "ExecStart=/bin/sh -c '"); found {
			command = strings.NewReplacer("$$", "$", "--name mitstack-telemetry", "--name "+name+" -e SSL_CERT_FILE="+dockerhost.TelemetryDir+"/ca.pem",
				"-v "+dockerhost.TelemetryDir+":", "-v "+dir+":").Replace(strings.TrimSuffix(rest, "'"))
		}
	}
	var output bytes.Buffer
	collector := exec.Command("/bin/sh", "-c", command)
	collector.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	collector.Stdout, collector.Stderr = &output, &output
	if err := collector.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command(realDocker, "rm", "-f", name).Run()
		_ = collector.Wait()
		if t.Failed() {
			t.Logf("the Collector's output:\n%s", output.String())
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	next = func() string {
		t.Helper()
		select {
		case push := <-pushes:
			return push
		case <-ctx.Done():
			t.Fatalf("the backend received no further push within two minutes")
			return ""
		}
	}
	for !strings.HasPrefix(next(), "/otlp/v1/metrics ") {
	}
	return next, edgeLog
}

// logsPushHolding skips the metrics pushes and the journal's pushes that arrive before the one holding text.
func logsPushHolding(next func() string, text string) string {
	for {
		if push := next(); strings.HasPrefix(push, "/otlp/v1/logs ") && strings.Contains(push, text) {
			return push
		}
	}
}

// addressesBeyondTheReceiver returns every address that must refuse a dial, since only the receiver may answer; a
// link-local address is left out, since a dial to one needs an interface name.
func addressesBeyondTheReceiver(t *testing.T) []string {
	t.Helper()
	receiver, err := url.Parse(dockerhost.TelemetryOTLPLogs)
	if err != nil {
		t.Fatal(err)
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	addresses, beyondLoopback := []string{net.JoinHostPort(receiver.Hostname(), otlpGRPCPort)}, false
	for _, a := range interfaces {
		ip, isIP := a.(*net.IPNet)
		if !isIP || ip.IP.String() == receiver.Hostname() || ip.IP.IsLinkLocalUnicast() {
			continue
		}
		beyondLoopback = beyondLoopback || !ip.IP.IsLoopback()
		for _, port := range []string{receiver.Port(), otlpGRPCPort} {
			addresses = append(addresses, net.JoinHostPort(ip.IP.String(), port))
		}
	}
	if !beyondLoopback {
		t.Fatalf("the host has no address beyond loopback, so no dial stands in for another machine on the network")
	}
	return addresses
}
