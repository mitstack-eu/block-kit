// Package signaturetest makes the signature bundles the image gates read, for their tests.
package signaturetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"math/big"
	"net/url"
	"strings"
	"testing"
)

// Run holds what a signing certificate says about the run that signed, with a space between several identities.
type Run struct{ Identity, Workflow, Commit string }

// Bundle is a cosign bundle whose certificate holds r, as cosign download signature prints it.
func (r Run) Bundle(t testing.TB) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1)}
	for name := range strings.FieldsSeq(r.Identity) {
		identity, err := url.Parse(name)
		if err != nil {
			t.Fatal(err)
		}
		cert.URIs = append(cert.URIs, identity)
	}
	for id, value := range map[int]string{18: r.Workflow, 19: r.Commit} {
		der, err := asn1.MarshalWithParams(value, "utf8")
		if err != nil {
			t.Fatal(err)
		}
		cert.ExtraExtensions = append(cert.ExtraExtensions, pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, id}, Value: der})
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return `{"verificationMaterial":{"certificate":{"rawBytes":"` + base64.StdEncoding.EncodeToString(der) + `"}}}`
}
