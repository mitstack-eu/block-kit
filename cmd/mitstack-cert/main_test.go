package main

// mitstack-cert makes a host's authority once, issues an app's certificate from it and prints a certificate's days left on stdout, naming a failure on stderr with exit 1 and a usage it does not know with exit 2.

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
	none := t.TempDir()
	for _, tc := range []struct {
		args       string
		want       int
		out, error string
	}{
		{"authority " + authority, 0, "made the authority in " + authority + "\n", ""},
		{"authority " + authority, 0, "kept the authority in " + authority + "\n", ""},
		{"issue " + authority + " shop-web " + app, 0, "issued " + cert + " for shop-web and 127.0.0.1\n", ""},
		{"days-left " + authority + " " + app, 0, "90\n", ""},
		{"issue " + authority + " Shop " + app, 1, "", "Shop"},
		{"days-left " + authority + " " + none, 1, "", none},
		{"", 2, "", "usage: mitstack-cert"},
		{"renew " + cert, 2, "", "usage: mitstack-cert"},
		{"days-left " + cert, 2, "", "usage: mitstack-cert"},
	} {
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}

		got := run(strings.Fields(tc.args), out, errOut, func() time.Time { return now })

		if got != tc.want || out.String() != tc.out || !strings.Contains(errOut.String(), tc.error) || (tc.error == "") != (errOut.Len() == 0) {
			t.Errorf("run(%q) = %d, printing %q and on stderr %q; want %d, printing %q and on stderr a line saying %q", tc.args, got, out, errOut, tc.want, tc.out, tc.error)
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
