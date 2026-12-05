// Package hostca keeps the certificate authority a Docker host makes for itself and issues each app on the host a
// certificate from it, so the host's edge and an app's health check reach the app over TLS.
package hostca

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// The files an authority's directory and an app's certificate directory hold.
const (
	AuthorityCertFile = "ca.crt"
	AuthorityKeyFile  = "ca.key"
	CertFile          = "tls.crt"
	KeyFile           = "tls.key"
)

const (
	authorityYears  = 10
	certificateDays = 90
	day             = 24 * time.Hour
	serialBits      = 128
	keyMode         = 0o600
	certMode        = 0o644
	dirMode         = 0o700
	authorityName   = "mitstack host authority"
	certPEMType     = "CERTIFICATE"
	keyPEMType      = "PRIVATE KEY"
)

var (
	containerNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	loopback        = net.IPv4(127, 0, 0, 1)
)

type authority struct {
	cert *x509.Certificate
	key  crypto.Signer
}

// EnsureAuthority makes a ten-year authority of path length 0 in dir unless dir holds one already, and reports whether
// it made one. It refuses a dir holding only one of the authority's two files.
func EnsureAuthority(dir string, now time.Time) (bool, error) {
	if err := named(dir); err != nil {
		return false, err
	}
	certPath, keyPath := filepath.Join(dir, AuthorityCertFile), filepath.Join(dir, AuthorityKeyFile)
	hasCert, err := present(certPath)
	if err != nil {
		return false, err
	}
	hasKey, err := present(keyPath)
	if err != nil {
		return false, err
	}
	if hasCert && hasKey {
		_, err := loadAuthority(dir)
		return false, err
	}
	if hasCert || hasKey {
		return false, fmt.Errorf("the authority in %s holds only one of %s and %s; restore the other, or remove both to make a new authority",
			dir, AuthorityCertFile, AuthorityKeyFile)
	}
	if err := makeAuthority(dir, now); err != nil {
		return false, err
	}
	return true, nil
}

func makeAuthority(dir string, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("making the authority's key: %w", err)
	}
	serial, err := newSerial()
	if err != nil {
		return err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: authorityName},
		NotBefore:             now,
		NotAfter:              now.AddDate(authorityYears, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("signing the authority's certificate: %w", err)
	}
	return writePair(dir, AuthorityCertFile, AuthorityKeyFile, der, key)
}

// Issue writes outDir's certificate and key for the container name and 127.0.0.1, signed by the authority in
// authorityDir and ending 90 days from now. It refuses an authority that ends before the certificate would.
func Issue(authorityDir, name, outDir string, now time.Time) error {
	if err := named(authorityDir, outDir); err != nil {
		return err
	}
	if !containerNameRe.MatchString(name) {
		return fmt.Errorf("%q is not a container name of 1 to 63 lowercase letters, digits and inner hyphens", name)
	}
	ca, err := loadAuthority(authorityDir)
	if err != nil {
		return err
	}
	notAfter := now.AddDate(0, 0, certificateDays)
	if ca.cert.NotAfter.Before(notAfter) {
		return fmt.Errorf("the authority in %s ends %s, before a certificate issued now would on %s; make a new authority",
			authorityDir, ca.cert.NotAfter.Format(time.RFC3339), notAfter.Format(time.RFC3339))
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("making %s's key: %w", name, err)
	}
	serial, err := newSerial()
	if err != nil {
		return err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{name},
		IPAddresses:  []net.IP{loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return fmt.Errorf("signing %s's certificate: %w", name, err)
	}
	return writePair(outDir, CertFile, KeyFile, der, key)
}

// DaysLeft is the number of whole days before the certificate in certDir ends, below zero once it has. It fails a
// certificate the authority in authorityDir did not sign or whose key is not the one beside it, which a caller renews.
func DaysLeft(authorityDir, certDir string, now time.Time) (int, error) {
	if err := named(authorityDir, certDir); err != nil {
		return 0, err
	}
	ca, err := loadAuthority(authorityDir)
	if err != nil {
		return 0, err
	}
	certPath := filepath.Join(certDir, CertFile)
	cert, err := readCert(certPath)
	if err != nil {
		return 0, err
	}
	if err := cert.CheckSignatureFrom(ca.cert); err != nil {
		return 0, fmt.Errorf("%s is not signed by the authority in %s: %w", certPath, authorityDir, err)
	}
	key, err := readKey(filepath.Join(certDir, KeyFile))
	if err != nil {
		return 0, err
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		return 0, fmt.Errorf("the key beside %s is not the certificate's", certPath)
	}
	left := cert.NotAfter.Sub(now)
	days := int(left / day)
	if left < 0 && left%day != 0 {
		days--
	}
	return days, nil
}

func loadAuthority(dir string) (authority, error) {
	cert, err := readCert(filepath.Join(dir, AuthorityCertFile))
	if err != nil {
		return authority{}, err
	}
	key, err := readKey(filepath.Join(dir, AuthorityKeyFile))
	if err != nil {
		return authority{}, err
	}
	if !key.PublicKey.Equal(cert.PublicKey) || !cert.IsCA {
		return authority{}, fmt.Errorf("the authority in %s is no CA certificate with the key beside it", dir)
	}
	return authority{cert: cert, key: key}, nil
}

func readKey(path string) (*ecdsa.PrivateKey, error) {
	der, err := readPEM(path, keyPEMType)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("parsing the key %s: %w", path, err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s holds no ECDSA key", path)
	}
	return key, nil
}

// named refuses an empty directory, which a shell's unset variable gives and the system reads as the working directory.
func named(dirs ...string) error {
	for _, dir := range dirs {
		if dir == "" {
			return errors.New("an empty directory names nothing; give the directory's path")
		}
	}
	return nil
}

func readCert(path string) (*x509.Certificate, error) {
	der, err := readPEM(path, certPEMType)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parsing the certificate %s: %w", path, err)
	}
	return cert, nil
}

func readPEM(path, wantType string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != wantType {
		return nil, fmt.Errorf("%s holds no PEM %s", path, wantType)
	}
	return block.Bytes, nil
}

func present(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	return true, nil
}

func newSerial() (*big.Int, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, fmt.Errorf("drawing a serial number: %w", err)
	}
	return serial, nil
}

// writePair writes the key before the certificate, each by rename, so a reader never sees a certificate without its key.
func writePair(dir, certName, keyName string, certDER []byte, key *ecdsa.PrivateKey) error {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("encoding the key for %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("making %s: %w", dir, err)
	}
	if err := writeFile(filepath.Join(dir, keyName), pem.EncodeToMemory(&pem.Block{Type: keyPEMType, Bytes: keyDER}), keyMode); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, certName), pem.EncodeToMemory(&pem.Block{Type: certPEMType, Bytes: certDER}), certMode)
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
