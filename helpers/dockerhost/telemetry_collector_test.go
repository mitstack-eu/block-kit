//go:build telemetrycollector

package dockerhost_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"maps"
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
	"github.com/mitstack-eu/block-kit/helpers/telemetry"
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

func TestTelemetryCollector_TagsAnAppsSpanLogRecordAndMetricPointWithItsLoginOverTheAppTheyClaim(t *testing.T) {
	next, _ := startCollector(t)
	network := appNetwork(t)
	records := map[string]string{
		"/v1/traces": `{"resourceSpans":[{"resource":{"attributes":[` + intruderClaim + `]},"scopeSpans":[{` + claimingScope + `"spans":[{"traceId":"5b8efff798038103d269b633813fc60c",` +
			`"spanId":"eee19b7ec3c1b174","name":"checkout","kind":2,"startTimeUnixNano":"1764660000000000000","endTimeUnixNano":"1764660001000000000",` +
			`"events":[{"name":"paid","timeUnixNano":"1764660000500000000","attributes":[` + intruderClaim + `]}],` +
			`"attributes":[` + intruderClaim + `]}]}]}]}`,
		"/v1/logs": `{"resourceLogs":[{"resource":{"attributes":[` + intruderClaim + `]},"scopeLogs":[{` + claimingScope + `"logRecords":[{"body":{"stringValue":"order 42 shipped"},` +
			`"attributes":[` + intruderClaim + `]}]}]}]}`,
		"/v1/metrics": `{"resourceMetrics":[{"resource":{"attributes":[` + intruderClaim + `]},"scopeMetrics":[{` + claimingScope + `"metrics":[{"name":"orders_shipped",` +
			`"sum":{"aggregationTemporality":2,"isMonotonic":true,"dataPoints":[{"asInt":"42","timeUnixNano":"1764660000000000000","attributes":[` + intruderClaim + `]}]}}]}]}]}`,
	}

	for path, record := range records {
		if status := postFromApp(t, network, shopUser+":"+shopPassword, path, record); status != http.StatusOK {
			t.Fatalf("POST %s with shop's login answered %d; want 200", path, status)
		}
	}

	seen := pushesUntil(next, map[string]string{"/otlp/v1/traces": "checkout", "/otlp/v1/logs": "order 42 shipped", "/otlp/v1/metrics": "orders_shipped"})
	for _, marker := range []string{"checkout", "order 42 shipped", "orders_shipped"} {
		push := holding(seen, marker)
		if strings.Contains(push, "intruder") || !holdsAttribute(push, "service.namespace", "shop") || !holdsAttribute(push, "mitstack.subscription.id", shopSubscription) {
			t.Errorf("the record holding %q reached the backend as %q; want it tagged shop and %s, with no trace of the app it claimed", marker, push, shopSubscription)
		}
	}
}

func TestTelemetryCollector_AnswersAnAppRecordWithNoLoginOrAWrongPassword401AndExportsNothing(t *testing.T) {
	next, _ := startCollector(t)
	network := appNetwork(t)
	record := func(body string) string {
		return `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"` + body + `"}}]}]}]}`
	}

	for name, login := range map[string]string{"no login": "", "a wrong password": shopUser + ":wrong-password", "an unknown user": "intruder.sub_0000intruder:" + shopPassword} {
		if status := postFromApp(t, network, login, "/v1/logs", record("refused record")); status != http.StatusUnauthorized {
			t.Errorf("POST /v1/logs with %s answered %d; want 401", name, status)
		}
	}
	if status := postFromApp(t, network, shopUser+":"+shopPassword, "/v1/logs", record("accepted record")); status != http.StatusOK {
		t.Fatalf("POST /v1/logs with shop's login answered %d; want 200", status)
	}

	for _, push := range pushesUntil(next, map[string]string{"/otlp/v1/logs": "accepted record"}) {
		if strings.Contains(push, "refused record") {
			t.Errorf("a refused record reached the backend as %q; want nothing exported without a valid login", push)
		}
	}
}

func TestTelemetryCollector_MasksEveryFixtureSecretInAnAppsSpanAndKeepsTheRest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "telemetry", "testdata", "secrets.json"))
	if err != nil {
		t.Fatalf("reading the fixture secrets: %v", err)
	}
	var fixtures []struct{ Key, Value, Secret string }
	if err := json.Unmarshal(raw, &fixtures); err != nil || len(fixtures) == 0 {
		t.Fatalf("decoding the fixture secrets: %v after %d", err, len(fixtures))
	}
	attributes := []any{map[string]any{"key": "http.request.method", "value": map[string]any{"stringValue": "POST"}}}
	for _, f := range fixtures {
		attributes = append(attributes, map[string]any{"key": f.Key, "value": map[string]any{"stringValue": f.Value}})
	}
	encoded, err := json.Marshal(attributes)
	if err != nil {
		t.Fatal(err)
	}
	next, _ := startCollector(t)
	network := appNetwork(t)
	span := `{"resourceSpans":[{"scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b175","name":"sign-in",` +
		`"kind":2,"startTimeUnixNano":"1764660000000000000","endTimeUnixNano":"1764660001000000000","attributes":` + string(encoded) + `}]}]}]}`

	status := postFromApp(t, network, shopUser+":"+shopPassword, "/v1/traces", span)

	if status != http.StatusOK {
		t.Fatalf("POST /v1/traces with shop's login answered %d; want 200", status)
	}
	push := holding(pushesUntil(next, map[string]string{"/otlp/v1/traces": "sign-in"}), "sign-in")
	for _, f := range fixtures {
		if strings.Contains(push, f.Secret) {
			t.Errorf("the span reached the backend as %q; want %q of its attribute %s masked", push, f.Secret, f.Key)
		}
	}
	if !holdsAttribute(push, "http.request.method", "POST") {
		t.Errorf("the span reached the backend as %q; want its harmless attribute http.request.method kept", push)
	}
}

func TestTelemetryCollector_TakesAppRecordsOnTheDefaultBridgesGatewayAlone(t *testing.T) {
	startCollector(t)
	gateway := bridgeGatewayOf(t)

	conn, err := net.DialTimeout("tcp", net.JoinHostPort(gateway, dockerhost.TelemetryAppPort), time.Second)

	if err != nil {
		t.Fatalf("dialling the apps' receiver on %s:%s: %v", gateway, dockerhost.TelemetryAppPort, err)
	}
	conn.Close()
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range interfaces {
		ip, isIP := a.(*net.IPNet)
		if !isIP || ip.IP.String() == gateway || ip.IP.IsLinkLocalUnicast() {
			continue
		}
		address := net.JoinHostPort(ip.IP.String(), dockerhost.TelemetryAppPort)
		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			conn.Close()
			t.Errorf("%s answered; want the apps' receiver on %s alone", address, gateway)
		}
	}
}

const (
	shopUser         = "shop." + shopSubscription
	shopSubscription = "sub_0000000shop1"
	shopPassword     = "fixture-password-shop"
	intruderClaim    = `{"key":"service.namespace","value":{"stringValue":"intruder"}},` +
		`{"key":"mitstack.subscription.id","value":{"stringValue":"sub_0000intruder"}}`
	claimingScope = `"scope":{"name":"shop-instrumentation","attributes":[` + intruderClaim + `]},`
	curlImage     = "docker.io/curlimages/curl:8.11.1@sha256:c1fe1679c34d9784c1b0d1e5f62ac0a79fca01fb6377cdd33e90473c6f9f9a69"
)

// htpasswdLine is one login in the {SHA} form the Collector's basicauth extension reads.
func htpasswdLine(user, password string) string {
	sum := sha1.Sum([]byte(password))
	return user + ":{SHA}" + base64.StdEncoding.EncodeToString(sum[:]) + "\n"
}

func bridgeGatewayOf(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("docker", "network", "inspect", "-f", "{{(index .IPAM.Config 0).Gateway}}", "bridge").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("reading the default bridge's gateway: %v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// appNetwork makes a network like the one the host's agent makes for an app; the pid keeps two runs apart.
func appNetwork(t *testing.T) string {
	t.Helper()
	name := "app-shop-" + strconv.Itoa(os.Getpid())
	if out, err := exec.Command("docker", "network", "create", name).CombinedOutput(); err != nil {
		t.Fatalf("docker network create %s: %v %s", name, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", name).Run() })
	return name
}

func postFromApp(t *testing.T, network, login, path, body string) int {
	t.Helper()
	args := []string{"run", "--rm", "-i", "--network", network, curlImage, "-s", "-o", "/dev/null", "-w", "%{http_code}",
		"-H", "Content-Type: application/json", "--data-binary", "@-"}
	if login != "" {
		args = append(args, "-u", login)
	}
	cmd := exec.Command("docker", append(args, "http://"+net.JoinHostPort(bridgeGatewayOf(t), dockerhost.TelemetryAppPort)+path)...)
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.Output()
	status, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || convErr != nil {
		t.Fatalf("posting %s from %s: %v %s", path, network, err, out)
	}
	return status
}

func pushesUntil(next func() string, holding map[string]string) []string {
	waiting := maps.Clone(holding)
	var seen []string
	for len(waiting) > 0 {
		push := next()
		seen = append(seen, push)
		for path, text := range waiting {
			if strings.HasPrefix(push, path+" ") && strings.Contains(push, text) {
				delete(waiting, path)
			}
		}
	}
	return seen
}

// holdsAttribute finds the protobuf encoding of one string attribute, a KeyValue whose AnyValue holds the string, in a
// push, with its two fields in either order as protobuf allows; it reads each length as one byte, which holds for a key
// and value under 128 bytes.
func holdsAttribute(push, key, value string) bool {
	anyValue := "\x0a" + string(rune(len(value))) + value
	keyField, valueField := "\x0a"+string(rune(len(key)))+key, "\x12"+string(rune(len(anyValue)))+anyValue
	return strings.Contains(push, keyField+valueField) || strings.Contains(push, valueField+keyField)
}

func holding(pushes []string, text string) string {
	for _, push := range pushes {
		if strings.Contains(push, text) {
			return push
		}
	}
	return ""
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
	export := telemetry.Export{
		MetricsEndpoint: backend.URL + "/otlp/v1/metrics", LogsEndpoint: backend.URL + "/otlp/v1/logs",
		TracesEndpoint: backend.URL + "/otlp/v1/traces", TokenHeader: "X-TOKEN",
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
		filepath.Base(dockerhost.TelemetryAppLogins): htpasswdLine(shopUser, shopPassword),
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
				dockerhost.TelemetryAppLogins, filepath.Join(dir, filepath.Base(dockerhost.TelemetryAppLogins)),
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
