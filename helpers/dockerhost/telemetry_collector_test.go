//go:build telemetrycollector

package dockerhost_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
)

// TestTelemetryCollector_MasksSecretsAndCountsARefusedPush runs the unit's own ExecStart in the pinned image against a
// backend that keeps each log push and answers every metrics push 401, with a docker that names test files as the logs.
func TestTelemetryCollector_MasksSecretsAndCountsARefusedPush(t *testing.T) {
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
	edgeLog := filepath.Join(dir, "caddy-json.log")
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
			command = strings.NewReplacer("$$", "$", "--name mitstack-telemetry", "--name "+name+" -e SSL_CERT_FILE=/etc/mitstack-telemetry/ca.pem",
				"-v /etc/mitstack-telemetry:", "-v "+dir+":").Replace(strings.TrimSuffix(rest, "'"))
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
	defer cancel()
	next := func() string {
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
	line := `{"log":"login ok password=hunter2 for user\n","stream":"stdout","time":"2026-12-01T20:00:00.000000000Z"}` + "\n"
	if err := os.WriteFile(edgeLog, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs string
	for !strings.Contains(logs, "login ok") {
		if push := next(); strings.HasPrefix(push, "/otlp/v1/logs ") {
			logs = push
		}
	}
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
