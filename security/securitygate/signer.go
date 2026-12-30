package main

import (
	"cmp"
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type release [3]int

func (r release) compare(o release) int {
	return cmp.Or(cmp.Compare(r[0], o[0]), cmp.Compare(r[1], o[1]), cmp.Compare(r[2], o[2]))
}

func (r release) String() string { return fmt.Sprintf("v%d.%d.%d", r[0], r[1], r[2]) }

// oldestProven is the first template release that signs an earlier run's image again only where a run of the caller's own repository at the same commit signed it before.
var oldestProven = release{0, 135, 0}

var templateIdentity = regexp.MustCompile(`^(https://[^/@ ]+/[^@ ]+)@refs/tags/v(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

// parseTemplate splits the signing identity of a template release into the workflow's address and the release.
func parseTemplate(identity string) (path string, r release, err error) {
	m := templateIdentity.FindStringSubmatch(identity)
	if m == nil {
		return "", r, fmt.Errorf("%q names no release of a workflow", identity)
	}
	for i := range r {
		r[i], _ = strconv.Atoi(m[i+2])
	}
	return m[1], r, nil
}

// signer names the template release and the caller's workflow file a signature claims, for cosign to verify, and fails on a claim no accepted release makes.
func signer(raw []byte, template, repository, commit, branch string, notOnce error) (identity, workflow string, err error) {
	path, running, err := parseTemplate(template)
	if err != nil {
		return "", "", err
	}
	cert, err := signingCertificate(raw)
	if err != nil {
		return "", "", fmt.Errorf("the signature's certificate cannot be read: %w", err)
	}
	identity = cert.URIs[0].String()
	signedPath, signed, err := parseTemplate(identity)
	switch {
	case err != nil:
		return "", "", err
	case signedPath != path:
		return "", "", fmt.Errorf("%s signed it, and only %s may", identity, path)
	case signed.compare(oldestReusing) < 0 || signed.compare(running) > 0:
		return "", "", fmt.Errorf("%s signed it, and only the releases %s to %s are known to build the commit they sign for", identity, oldestReusing, running)
	case signed.compare(oldestProven) < 0 && notOnce != nil:
		return "", "", fmt.Errorf("%s signed it, and a release before %s counts only on an image with exactly one signature: %w", identity, oldestProven, notOnce)
	}
	host, _, _ := strings.Cut(strings.TrimPrefix(path, "https://"), "/")
	config, err := certificateText(cert, 18)
	if err != nil {
		return "", "", err
	}
	file, ours := strings.CutPrefix(config, "https://"+host+"/"+repository+"/.github/workflows/")
	workflow, onBranch := strings.CutSuffix(file, "@refs/heads/"+branch)
	if !ours || !onBranch || !workflowFile.MatchString(workflow) {
		return "", "", fmt.Errorf("the run of %s signed it, which is no workflow of %s on %s", config, repository, branch)
	}
	at, err := certificateText(cert, 19)
	if err != nil {
		return "", "", err
	}
	if at != commit {
		return "", "", fmt.Errorf("a workflow file at commit %s signed it, not one at %s", at, commit)
	}
	return identity, workflow, nil
}

var workflowFile = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.ya?ml$`)

func signingCertificate(raw []byte) (*x509.Certificate, error) {
	var bundle struct {
		VerificationMaterial struct {
			Certificate struct {
				RawBytes []byte `json:"rawBytes"`
			} `json:"certificate"`
		} `json:"verificationMaterial"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(bundle.VerificationMaterial.Certificate.RawBytes)
	if err != nil {
		return nil, err
	}
	if len(cert.URIs) != 1 {
		return nil, errors.New("it names no single identity")
	}
	return cert, nil
}

// certificateText reads one of the fields Sigstore's certificate authority fills from the run's identity token: 18 is the workflow file the run started from, 19 that file's commit.
func certificateText(cert *x509.Certificate, field int) (string, error) {
	id := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, field}
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(id) {
			var text string
			if rest, err := asn1.Unmarshal(ext.Value, &text); err != nil || len(rest) > 0 {
				break
			}
			return text, nil
		}
	}
	return "", fmt.Errorf("the certificate holds no readable field %s", id)
}
