package main

// published-base prints the image a base commit published only where its signature proves the repository's default branch built it from that commit.

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/internal/signaturetest"
)

const (
	signingTemplate = "https://github.com/acme/kit/.github/workflows/ci-go.yml@refs/tags/"
	branchTemplate  = "https://github.com/acme/kit/.github/workflows/ci-go.yml@refs/heads/main"
	baseCommit      = "cccccccccccccccccccccccccccccccccccccccc"
	publishedDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	publishedImage  = "ghcr.io/example/app@" + publishedDigest
)

// asSigned is the answer that stands for the one bundle of the publication's signed run.
const asSigned = "as signed"

// publication is a published image as the registry and the base commit show it.
type publication struct {
	flags   map[string]string
	files   map[string]string
	signed  signaturetest.Run
	answers map[string]string
}

// published runs published-base over a proven publication after change, with a crane and a cosign that print the answer to each verb and fail on a verb without one.
func published(t *testing.T, change func(*publication)) (image, log, calls string, exit int) {
	t.Helper()
	dir := t.TempDir()
	p := &publication{
		flags: map[string]string{"crane": filepath.Join(dir, "crane"), "cosign": filepath.Join(dir, "cosign"), "files": filepath.Join(dir, "workflows"),
			"registry": "ghcr.io/example", "name": "app", "template": signingTemplate + "v0.141.0", "issuer": "https://issuer.example",
			"repository": "example/app", "commit": baseCommit, "branch": "main"},
		files:   map[string]string{"ci.yml": caller},
		signed:  signaturetest.Run{Identity: signingTemplate + "v0.140.0", Workflow: "https://github.com/example/app/.github/workflows/ci.yml@refs/heads/main", Commit: baseCommit},
		answers: map[string]string{"crane.digest": publishedDigest + "\n", "cosign.download": asSigned, "cosign.verify-blob-attestation": ""},
	}
	if change != nil {
		change(p)
	}
	if p.answers["cosign.download"] == asSigned {
		p.answers["cosign.download"] = p.signed.Bundle(t) + "\n"
	}
	files := map[string]string{}
	for name, content := range p.files {
		files[filepath.Join("workflows", name)] = content
	}
	maps.Copy(files, p.answers)
	for _, tool := range []string{"crane", "cosign"} {
		files[tool] = "#!/bin/sh\necho \"" + tool + " $*\" >> '" + dir + "/calls'\n[ \"$2\" != --bundle ] || cat \"$3\" >> '" + dir + "/calls'\n[ -e '" + dir + "/" + tool + ".'\"$1\" ] || { echo \"" + tool + " $1 refused\" >&2; exit 1; }\ncat '" + dir + "/" + tool + ".'\"$1\"\n"
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"published-base"}
	for _, name := range slices.Sorted(maps.Keys(p.flags)) {
		args = append(args, "-"+name, p.flags[name])
	}
	var out, errs bytes.Buffer
	exit = Run(args, &out, &errs)
	made, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out.String(), errs.String(), string(made), exit
}

func wantProven(t *testing.T, change func(*publication)) (calls string) {
	t.Helper()
	image, log, calls, exit := published(t, change)
	if exit != 0 || image != publishedImage+"\n" {
		t.Errorf("exit = %d printing %q; want 0 printing the image\n%s", exit, image, log)
	}
	return calls
}

func wantUnproven(t *testing.T, naming string, change func(*publication)) {
	t.Helper()
	image, log, _, exit := published(t, change)
	if exit != 1 || image != "" || !strings.Contains(log, naming) {
		t.Errorf("exit = %d printing %q; want 1 printing no image and saying %q\n%s", exit, image, naming, log)
	}
}

func signedAs(change func(*signaturetest.Run)) func(*publication) {
	return func(p *publication) { change(&p.signed) }
}

func answering(verb, answer string) func(*publication) {
	return func(p *publication) { p.answers[verb] = answer }
}

func refusing(verb string) func(*publication) {
	return func(p *publication) { delete(p.answers, verb) }
}

func TestPublishedBase_VerifiesTheSignatureOfTheDigestAgainstTheBaseCommitsOwnRun(t *testing.T) {
	var bundle string
	calls := wantProven(t, func(p *publication) {
		p.flags["registry"] += "/"
		bundle = p.signed.Bundle(t) + "\n"
		p.answers["cosign.download"] = bundle
	})

	for _, want := range []string{
		"cosign verify-blob-attestation --bundle ", " --certificate-github-workflow-trigger push\n" + bundle,
		"crane digest ghcr.io/example/app:" + baseCommit + "\n",
		"cosign download signature " + publishedImage + "\n",
		" --type https://sigstore.dev/cosign/sign/v1 --digest " + strings.TrimPrefix(publishedDigest, "sha256:") + " --digestAlg sha256" +
			" --certificate-identity " + signingTemplate + "v0.140.0 --certificate-oidc-issuer https://issuer.example" +
			" --certificate-github-workflow-repository example/app --certificate-github-workflow-sha " + baseCommit +
			" --certificate-github-workflow-ref refs/heads/main --certificate-github-workflow-trigger push\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls:\n%s\nwant one holding %q", calls, want)
		}
	}
}

func TestPublishedBase_AcceptsEachReleaseFromTheOldestProvenOneToTheRunningOne(t *testing.T) {
	for _, release := range []string{"v0.135.0", "v0.141.0"} {
		wantProven(t, signedAs(func(s *signaturetest.Run) { s.Identity = signingTemplate + release }))
	}
}

func TestPublishedBase_AcceptsAProvenSignatureBesideOneThatDoesNotCount(t *testing.T) {
	wantProven(t, func(p *publication) {
		other := p.signed
		other.Commit = strings.Repeat("a", 40)
		p.answers["cosign.download"] = other.Bundle(t) + "\n" + p.signed.Bundle(t) + "\n"
	})
}

func TestPublishedBase_RefusesAnImageWithoutAFullProof(t *testing.T) {
	identity := func(value string) func(*publication) {
		return signedAs(func(s *signaturetest.Run) { s.Identity = value })
	}
	workflow := func(value string) func(*publication) {
		return signedAs(func(s *signaturetest.Run) { s.Workflow = value })
	}
	for name, c := range map[string]struct {
		change func(*publication)
		naming string
	}{
		"the registry names no image":            {refusing("crane.digest"), "crane digest refused"},
		"the registry names no digest":           {answering("crane.digest", "sha256:bbbb\n"), "names no digest"},
		"the signatures cannot be read":          {refusing("cosign.download"), "cosign download refused"},
		"the image carries no signature":         {answering("cosign.download", ""), "carries no signature"},
		"the signature is no bundle":             {answering("cosign.download", "{}\n"), "certificate cannot be read"},
		"the certificate cannot be read":         {answering("cosign.download", `{"verificationMaterial":{"certificate":{"rawBytes":"AAAA"}}}`), "certificate cannot be read"},
		"the signature does not verify":          {refusing("cosign.verify-blob-attestation"), "cosign verify-blob-attestation refused"},
		"another workflow signed it":             {identity("https://github.com/acme/kit/.github/workflows/other.yml@refs/tags/v0.140.0"), "other.yml"},
		"a workflow of another project signed":   {identity("https://github.com/other/kit/.github/workflows/ci-go.yml@refs/tags/v0.140.0"), "other/kit"},
		"an older template signed it":            {identity(signingTemplate + "v0.134.0"), "v0.134.0"},
		"a template newer than this one signed":  {identity(signingTemplate + "v0.141.1"), "v0.141.1"},
		"a template at no release signed it":     {identity(branchTemplate), "refs/heads/main"},
		"a template at a pre-release signed it":  {identity(signingTemplate + "v0.140.0-rc1"), "v0.140.0-rc1"},
		"the certificate names two identities":   {identity(signingTemplate + "v0.140.0 " + signingTemplate + "v0.140.1"), "no single identity"},
		"this template runs at no release":       {func(p *publication) { p.flags["template"] = branchTemplate }, "no release"},
		"another repository's workflow ran":      {workflow("https://github.com/example/other/.github/workflows/ci.yml@refs/heads/main"), "example/other"},
		"the workflow ran on another branch":     {workflow("https://github.com/example/app/.github/workflows/ci.yml@refs/heads/other"), "refs/heads/other"},
		"the workflow came from another commit":  {signedAs(func(s *signaturetest.Run) { s.Commit = strings.Repeat("a", 40) }), strings.Repeat("a", 40)},
		"the commit does not hold that workflow": {workflow("https://github.com/example/app/.github/workflows/gone.yml@refs/heads/main"), "holds no gone.yml"},
		"the registry reads as an option":        {func(p *publication) { p.flags["registry"] = "--insecure" }, "no image name"},
		"the name leaves the registry's path":    {func(p *publication) { p.flags["name"] = "app@sha256:cc" }, "no image name"},
	} {
		t.Run(name, func(t *testing.T) { wantUnproven(t, c.naming, c.change) })
	}
	for _, name := range []string{"crane", "cosign", "files", "registry", "name", "template", "issuer", "repository", "commit", "branch"} {
		t.Run("the run gives no "+name, func(t *testing.T) {
			wantUnproven(t, "gives no -"+name, func(p *publication) { p.flags[name] = "" })
		})
	}
}
