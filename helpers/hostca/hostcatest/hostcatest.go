// Package hostcatest stands up, for a test, an app serving a certificate a host's authority issued.
package hostcatest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/hostca"
)

// TLSServer serves handler only over TLS, on a certificate for name and 127.0.0.1 from the authority in dir, which
// it makes when dir holds none.
func TLSServer(t *testing.T, dir, name string, handler http.Handler) *httptest.Server {
	t.Helper()
	issued := t.TempDir()
	if _, err := hostca.EnsureAuthority(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := hostca.Issue(dir, name, issued, time.Now()); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(issued, hostca.CertFile), filepath.Join(issued, hostca.KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewUnstartedServer(handler)
	app.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	app.StartTLS()
	t.Cleanup(app.Close)
	return app
}

// ReadCert parses the PEM certificate at path, failing the test when it holds none.
func ReadCert(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatalf("%s holds no PEM certificate:\n%s", path, raw)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	return cert
}
