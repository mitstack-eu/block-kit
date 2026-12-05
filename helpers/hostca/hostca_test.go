package hostca_test

// A host's authority lives ten years and signs no further authority, keeps its bytes once made, issues an app a 90-day certificate for its container's name and 127.0.0.1, and counts the days of only a certificate it signed with its key beside it.

import (
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/hostca"
)

var now = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

func readCert(t *testing.T, path string) *x509.Certificate {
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

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func newAuthority(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "authority")
	if _, err := hostca.EnsureAuthority(dir, now); err != nil {
		t.Fatalf("EnsureAuthority(%s): %v", dir, err)
	}
	return dir
}

func TestEnsureAuthority_MakesATenYearAuthorityThatSignsNoFurtherAuthority(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "authority")

	made, err := hostca.EnsureAuthority(dir, now)

	if err != nil || !made {
		t.Fatalf("EnsureAuthority(%s) = %v, %v; want a new authority", dir, made, err)
	}
	ca := readCert(t, filepath.Join(dir, hostca.AuthorityCertFile))
	if !ca.IsCA || !ca.BasicConstraintsValid || ca.MaxPathLen != 0 || !ca.MaxPathLenZero {
		t.Errorf("the authority has IsCA %v, MaxPathLen %d and MaxPathLenZero %v; want a CA of path length 0", ca.IsCA, ca.MaxPathLen, ca.MaxPathLenZero)
	}
	if want := now.AddDate(10, 0, 0); !ca.NotAfter.Equal(want) || ca.NotBefore.After(now) {
		t.Errorf("the authority runs %s to %s; want from %s at the latest to %s", ca.NotBefore, ca.NotAfter, now, want)
	}
	if mode := modeOf(t, filepath.Join(dir, hostca.AuthorityKeyFile)); mode != 0o600 {
		t.Errorf("the authority's key has mode %o; want 0600", mode)
	}
}

func TestEnsureAuthority_OfAHostWhoseAuthorityExistsKeepsItAndItSignsTheSecondApp(t *testing.T) {
	dir := newAuthority(t)
	certBefore, _ := os.ReadFile(filepath.Join(dir, hostca.AuthorityCertFile))
	keyBefore, _ := os.ReadFile(filepath.Join(dir, hostca.AuthorityKeyFile))
	second, later := filepath.Join(t.TempDir(), "second-app"), now.AddDate(0, 1, 0)

	made, err := hostca.EnsureAuthority(dir, later)
	issueErr := hostca.Issue(dir, "second-web", second, later)

	if err != nil || made || issueErr != nil {
		t.Fatalf("EnsureAuthority again = %v, %v and Issue = %v; want the authority kept and the certificate issued", made, err, issueErr)
	}
	certAfter, _ := os.ReadFile(filepath.Join(dir, hostca.AuthorityCertFile))
	keyAfter, _ := os.ReadFile(filepath.Join(dir, hostca.AuthorityKeyFile))
	if string(certAfter) != string(certBefore) || string(keyAfter) != string(keyBefore) {
		t.Errorf("the authority's files changed when it was ensured again")
	}
	if err := readCert(t, filepath.Join(second, hostca.CertFile)).CheckSignatureFrom(readCert(t, filepath.Join(dir, hostca.AuthorityCertFile))); err != nil {
		t.Errorf("the second app's certificate is not signed by the kept authority: %v", err)
	}
}

func TestEnsureAuthority_RefusesAnAuthorityHalfOnDisk(t *testing.T) {
	for _, kept := range []string{hostca.AuthorityCertFile, hostca.AuthorityKeyFile} {
		t.Run("only "+kept, func(t *testing.T) {
			dir := newAuthority(t)
			for _, name := range []string{hostca.AuthorityCertFile, hostca.AuthorityKeyFile} {
				if name != kept {
					_ = os.Remove(filepath.Join(dir, name))
				}
			}
			before, _ := os.ReadFile(filepath.Join(dir, kept))

			made, err := hostca.EnsureAuthority(dir, now)

			after, _ := os.ReadFile(filepath.Join(dir, kept))
			if err == nil || made || string(after) != string(before) || !strings.Contains(err.Error(), dir) {
				t.Errorf("EnsureAuthority with only %s = %v, %v; want a refusal naming %s, the file left as it was", kept, made, err, dir)
			}
		})
	}
}

func TestIssue_GivesTheContainerAndLoopbackA90DayCertificateTheAuthoritySigned(t *testing.T) {
	authority, out := newAuthority(t), filepath.Join(t.TempDir(), "shop")

	err := hostca.Issue(authority, "shop-web", out, now)

	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	cert, ca := readCert(t, filepath.Join(out, hostca.CertFile)), readCert(t, filepath.Join(authority, hostca.AuthorityCertFile))
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, name := range []string{"shop-web", "127.0.0.1"} {
		if _, err := cert.Verify(x509.VerifyOptions{DNSName: name, Roots: roots, CurrentTime: now}); err != nil {
			t.Errorf("the certificate does not verify for %s against the authority: %v", name, err)
		}
	}
	if cert.IsCA || len(cert.DNSNames) != 1 || len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("the certificate is a CA %v for %v and %v; want a leaf for shop-web and 127.0.0.1 alone", cert.IsCA, cert.DNSNames, cert.IPAddresses)
	}
	if want := now.AddDate(0, 0, 90); !cert.NotAfter.Equal(want) {
		t.Errorf("the certificate ends %s; want %s", cert.NotAfter, want)
	}
	if mode := modeOf(t, filepath.Join(out, hostca.KeyFile)); mode != 0o600 {
		t.Errorf("the app's key has mode %o; want 0600", mode)
	}
}

func TestIssue_RefusesWhatItCannotSignHonestly(t *testing.T) {
	authority := newAuthority(t)
	for _, tc := range []struct {
		name, authority, container string
		at                         time.Time
		says                       string
	}{
		{"an empty name", authority, "", now, `""`},
		{"a name with capitals", authority, "Shop-web", now, "Shop-web"},
		{"a name with a space", authority, "shop web", now, "shop web"},
		{"a name holding a path", authority, "../shop-web", now, "../shop-web"},
		{"a directory holding no authority", t.TempDir(), "shop-web", now, hostca.AuthorityCertFile},
		{"an authority ending before the certificate would", authority, "shop-web", now.AddDate(10, 0, -30), "ends"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "app")

			err := hostca.Issue(tc.authority, tc.container, out, tc.at)

			_, statErr := os.Stat(filepath.Join(out, hostca.CertFile))
			if err == nil || !strings.Contains(err.Error(), tc.says) || statErr == nil {
				t.Errorf("Issue(%q) = %v, writing a certificate %v; want a refusal saying %q and nothing written", tc.container, err, statErr == nil, tc.says)
			}
		})
	}
}

func TestDaysLeft_CountsTheWholeDaysBeforeTheCertificateEnds(t *testing.T) {
	authority, out := newAuthority(t), t.TempDir()
	if err := hostca.Issue(authority, "shop-web", out, now); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	for _, tc := range []struct {
		at   time.Time
		want int
	}{
		{now, 90},
		{now.AddDate(0, 0, 60).Add(time.Hour), 29},
		{now.AddDate(0, 0, 91), -1},
	} {
		got, err := hostca.DaysLeft(authority, out, tc.at)

		if err != nil || got != tc.want {
			t.Errorf("DaysLeft at %s = %d, %v; want %d", tc.at, got, err, tc.want)
		}
	}
}

// A certificate days-left cannot vouch for fails it, so a caller renews it rather than trust a count.
func TestDaysLeft_FailsACertificateItsAuthorityCannotVouchFor(t *testing.T) {
	authority := newAuthority(t)
	issued := func(from, name string) string {
		dir := t.TempDir()
		if err := hostca.Issue(from, name, dir, now); err != nil {
			t.Fatalf("Issue: %v", err)
		}
		return dir
	}
	foreign, rekeyed, corrupt, keyless := issued(newAuthority(t), "shop-web"), issued(authority, "shop-web"), issued(authority, "shop-web"), issued(authority, "shop-web")
	swapped, _ := os.ReadFile(filepath.Join(issued(authority, "blog-web"), hostca.KeyFile))
	_ = os.WriteFile(filepath.Join(rekeyed, hostca.KeyFile), swapped, 0o600)
	_ = os.WriteFile(filepath.Join(corrupt, hostca.CertFile), nil, 0o644)
	_ = os.Remove(filepath.Join(keyless, hostca.KeyFile))
	for _, tc := range []struct{ name, authority, certDir string }{
		{"no certificate yet", authority, t.TempDir()},
		{"a certificate another authority signed", authority, foreign},
		{"a key that is not the certificate's", authority, rekeyed},
		{"an empty certificate", authority, corrupt},
		{"a certificate with no key", authority, keyless},
		{"a directory holding no authority", t.TempDir(), rekeyed},
	} {
		got, err := hostca.DaysLeft(tc.authority, tc.certDir, now)

		if err == nil || got != 0 {
			t.Errorf("DaysLeft of %s = %d, %v; want 0 and an error", tc.name, got, err)
		}
	}
}

func TestEveryCall_RefusesADirectoryItCannotUse(t *testing.T) {
	authority, file := newAuthority(t), filepath.Join(t.TempDir(), "a-file")
	_ = os.WriteFile(file, nil, 0o644)

	madeEmpty, ensureEmpty := hostca.EnsureAuthority("", now)
	madeUnder, ensureUnder := hostca.EnsureAuthority(filepath.Join(file, "authority"), now)
	noAuthority := hostca.Issue("", "shop-web", t.TempDir(), now)
	noOut := hostca.Issue(authority, "shop-web", "", now)
	_, daysErr := hostca.DaysLeft(authority, "", now)

	for name, err := range map[string]error{"EnsureAuthority": ensureEmpty, "Issue with no authority": noAuthority, "Issue with no certificate directory": noOut, "DaysLeft": daysErr} {
		if err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("%s of an empty directory = %v; want a refusal naming the empty directory", name, err)
		}
	}
	if madeEmpty || madeUnder || ensureUnder == nil {
		t.Errorf("EnsureAuthority under a file = %v, %v, and of an empty directory made %v; want nothing made and an error", madeUnder, ensureUnder, madeEmpty)
	}
}
