package main

// mitstack-cert makes a host's authority once, issues an app's certificate from it and prints a certificate's days left, exiting 1 on a failure it names and 2 on a usage it does not know.

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/hostca"
)

func TestRun_MakesTheAuthorityIssuesAnAppsCertificateAndCountsItsDays(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	authority, app := filepath.Join(t.TempDir(), "authority"), filepath.Join(t.TempDir(), "shop")
	cert := filepath.Join(app, hostca.CertFile)
	for _, tc := range []struct {
		args string
		want int
		says string
	}{
		{"authority " + authority, 0, "made the authority in " + authority},
		{"authority " + authority, 0, "kept the authority in " + authority},
		{"issue " + authority + " shop-web " + app, 0, "issued " + cert + " for shop-web and 127.0.0.1"},
		{"days-left " + cert, 0, "90\n"},
		{"issue " + authority + " Shop " + app, 1, "Shop"},
		{"days-left " + filepath.Join(app, "none.crt"), 1, "none.crt"},
		{"", 2, "usage: mitstack-cert"},
		{"renew " + cert, 2, "usage: mitstack-cert"},
		{"issue " + authority + " shop-web", 2, "usage: mitstack-cert"},
	} {
		out := &bytes.Buffer{}

		got := run(strings.Fields(tc.args), out, func() time.Time { return now })

		if got != tc.want || !strings.Contains(out.String(), tc.says) {
			t.Errorf("run(%q) = %d, printing %q; want %d and a line saying %q", tc.args, got, out, tc.want, tc.says)
		}
	}

	raw, _ := os.ReadFile(filepath.Join(authority, hostca.AuthorityCertFile))
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("the authority's certificate holds no PEM block:\n%s", raw)
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !ca.IsCA || ca.MaxPathLen != 0 || !ca.MaxPathLenZero {
		t.Errorf("the program's authority = %v; want a CA of path length 0", err)
	}
}
