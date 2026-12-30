package main

// A release that could sign an earlier run's image again counts only where the owner's own packages list one signature, since such an image keeps its earlier one.

import (
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/internal/signaturetest"
)

// signedOnceBy is a publication an older release signed, whose image has the listed signatures in the registry.
func signedOnceBy(release, listed string) func(*publication) {
	return func(p *publication) {
		p.signed.Identity = signingTemplate + release
		p.answers["crane.manifest"] = listed
	}
}

func TestPublishedBase_AcceptsAnOlderReleaseWhereTheRegistryListsOneSignature(t *testing.T) {
	for _, release := range []string{"v0.127.1", "v0.134.0"} {
		calls := wantProven(t, signedOnceBy(release, `{"manifests":[{}]}`))
		if want := "crane manifest ghcr.io/example/app:sha256-" + strings.TrimPrefix(publishedDigest, "sha256:") + "\n"; !strings.Contains(calls, want) {
			t.Errorf("calls:\n%s\nwant the signatures listed by %q", calls, want)
		}
	}
}

func TestPublishedBase_FindsThePackagesOfAnOwnerWhoseNameHoldsCapitals(t *testing.T) {
	wantProven(t, func(p *publication) {
		signedOnceBy("v0.134.0", `{"manifests":[{}]}`)(p)
		p.flags["repository"] = "Example/App"
		p.signed.Workflow = "https://github.com/Example/App/.github/workflows/ci.yml@refs/heads/main"
	})
}

func TestPublishedBase_RefusesAnOlderReleaseOnAnyOtherListOfSignatures(t *testing.T) {
	const naming = "exactly one signature"
	for name, listed := range map[string]string{"two listed": `{"manifests":[{},{}]}`, "none listed": `{"manifests":[]}`, "no list": `{}`, "a cut-off list": `{"manifests":[{}`, "an empty answer": ""} {
		t.Run(name, func(t *testing.T) { wantUnproven(t, naming, signedOnceBy("v0.134.0", listed)) })
	}
	t.Run("the list cannot be read", func(t *testing.T) {
		wantUnproven(t, naming, signedAs(func(s *signaturetest.Run) { s.Identity = signingTemplate + "v0.134.0" }))
	})
	t.Run("two fetched where one is listed", func(t *testing.T) {
		wantUnproven(t, naming, func(p *publication) {
			signedOnceBy("v0.134.0", `{"manifests":[{}]}`)(p)
			p.answers["cosign.download"] = strings.Repeat(p.signed.Bundle(t)+"\n", 2)
		})
	})
	for _, registry := range []string{"ghcr.io/other", "ghcr.io/example-other", "ghcr.io", "ghcr.io.other.example/example", "registry.example/example", "registry.example/ghcr.io/example"} {
		t.Run("a list in "+registry, func(t *testing.T) {
			wantUnproven(t, "outside ghcr.io/example/", func(p *publication) {
				signedOnceBy("v0.134.0", `{"manifests":[{}]}`)(p)
				p.flags["registry"] = registry
			})
		})
	}
	t.Run("a release older than any known to leave the earlier signature", func(t *testing.T) {
		wantUnproven(t, "v0.127.0", signedOnceBy("v0.127.0", `{"manifests":[{}]}`))
	})
}
