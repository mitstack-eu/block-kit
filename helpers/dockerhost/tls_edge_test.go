//go:build edgecaddy

package dockerhost_test

import (
	"bufio"
	"context"
	"crypto/tls"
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
	"github.com/mitstack-eu/block-kit/helpers/hostca"
)

// TestEdge_ARealCaddyReachesATLSOnlyAppItsHostsAuthoritySignedAndRefusesAnother renders two TLS routes with Site and
// runs them in the caddy image CADDY_IMAGE names, one in front of an app the host's authority signed and one in front
// of an app another authority signed.
func TestEdge_ARealCaddyReachesATLSOnlyAppItsHostsAuthoritySignedAndRefusesAnother(t *testing.T) {
	image := os.Getenv("CADDY_IMAGE")
	if image == "" {
		t.Fatal("CADDY_IMAGE names no caddy image")
	}
	own, other := t.TempDir(), t.TempDir()
	signed, foreign := tlsOnlyApp(t, own), tlsOnlyApp(t, other)
	const edgeAuthority = "/etc/caddy/tls/" + hostca.AuthorityCertFile
	edgePort := strconv.Itoa(freePort(t))
	caddyfile := "{\n  admin off\n  auto_https off\n}\n"
	for hostname, app := range map[string]*httptest.Server{"signed.example.com": signed, "foreign.example.com": foreign} {
		route := dockerhost.Route{Hostname: hostname, Upstream: "localhost:" + portOf(app), UpstreamCA: edgeAuthority}
		site, err := dockerhost.Edge{PublicIP: publicIP}.Site(route)
		if err != nil {
			t.Fatal(err)
		}
		caddyfile += strings.Replace(site, hostname+" {", "http://"+hostname+":"+edgePort+" {", 1)
	}
	config := filepath.Join(t.TempDir(), "Caddyfile")
	if err := os.WriteFile(config, []byte(caddyfile), 0o644); err != nil {
		t.Fatal(err)
	}
	runCaddy(t, image, "-v", config+":/etc/caddy/Caddyfile:ro", "-v", filepath.Join(own, hostca.AuthorityCertFile)+":"+edgeAuthority+":ro")

	reached, refused := throughEdge(t, edgePort, "signed.example.com"), throughEdge(t, edgePort, "foreign.example.com")

	if reached.StatusCode != http.StatusOK || reached.Header.Get("X-Served-Over") != "TLS" {
		t.Errorf("the app the host's authority signed answered %d over %q through the edge; want 200 over TLS", reached.StatusCode, reached.Header.Get("X-Served-Over"))
	}
	if refused.StatusCode != http.StatusBadGateway {
		t.Errorf("the app another authority signed answered %d through the edge; want 502, the edge refusing its certificate", refused.StatusCode)
	}
}

// tlsOnlyApp serves only over TLS, on a certificate the authority in dir issued for localhost and 127.0.0.1.
func tlsOnlyApp(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	issued := t.TempDir()
	if _, err := hostca.EnsureAuthority(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := hostca.Issue(dir, "localhost", issued, time.Now()); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(issued, hostca.CertFile), filepath.Join(issued, hostca.KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			w.Header().Set("X-Served-Over", "TLS")
		}
	}))
	app.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	app.StartTLS()
	t.Cleanup(app.Close)
	return app
}

func runCaddy(t *testing.T, image string, mounts ...string) {
	t.Helper()
	args := append(append([]string{"run", "-d", "--rm", "--network", "host"}, mounts...), image)
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker run %s: %v\n%s", image, err, out)
	}
	container := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", container).CombinedOutput()
			t.Logf("caddy logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", container).Run()
	})
	waitForLog(t, container, "serving initial configuration")
}

// waitForLog follows the container's log until a line holds want, which caddy writes once its listeners are bound.
func waitForLog(t *testing.T, container, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logs, w := io.Pipe()
	defer logs.Close()
	follow := exec.CommandContext(ctx, "docker", "logs", "-f", container)
	follow.Stdout, follow.Stderr = w, w
	if err := follow.Start(); err != nil {
		t.Fatalf("docker logs -f %s: %v", container, err)
	}
	go func() { _ = w.CloseWithError(follow.Wait()) }()
	lines := bufio.NewScanner(logs)
	for lines.Scan() {
		if strings.Contains(lines.Text(), want) {
			return
		}
	}
	t.Fatalf("caddy logged no %q within 30 seconds: %v", want, lines.Err())
}

func throughEdge(t *testing.T, port, hostname string) *http.Response {
	t.Helper()
	r, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+port+"/", nil)
	r.Host = hostname
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET / for %s through caddy: %v", hostname, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res
}
