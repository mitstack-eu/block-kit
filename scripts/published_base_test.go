package scripts_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/internal/signaturetest"
)

func TestImageGates_JudgeAgainstTheImageAnUnbuildableBaseCommitPublishedOnlyWhereItsSignatureProvesThatCommit(t *testing.T) {
	t.Parallel()
	const image, template = "ghcr.io/example/app@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "https://github.com/acme/kit/.github/workflows/ci-go.yml@refs/tags/v0.140.0"
	for name, c := range map[string]struct {
		signedAt int
		link     map[string]string
	}{
		"signed at the base commit":      {signedAt: 2},
		"signed at the commit before":    {signedAt: 1},
		"a workflow file that is a link": {signedAt: 2, link: map[string]string{".github/workflows/other.yml": "#ci.yml"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proven := c.signedAt == 2 && c.link == nil
			const workflow = "on: push\njobs:\n  go:\n    uses: acme/kit/.github/workflows/ci-go.yml@v0.140.0\n"
			// The head changes its workflow file and how git writes that file, since neither may reach the check of the base commit.
			repo, shas := gitRepo(t, writes("go.mod", "module example.com/app\n\ngo 1.26\n"), writes("Dockerfile", "FROM scratch\n"),
				change{write: map[string]string{".github/workflows/ci.yml": workflow, ".github/workflows/lib/notes.txt": "GitHub reads no folder here\n"}, link: c.link},
				change{write: map[string]string{".github/workflows/ci.yml": workflow + "    with:\n      ref: other\n", ".gitattributes": "*.yml text eol=crlf\n"}})
			g := newGateRun(t, repo, []string{"trivy", "crane", "cosign"})
			writeFile(t, filepath.Join(g.bin, "docker"), strings.Replace(stubTool, "\nreport=", "\n[[ \"$*\" != \"build \"*\" block-kit-ci/app:base \"* ]] || exit 1\nreport=", 1))
			g.answerTrivy(gobinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "CVE-2026-10", "CVE-2026-11"), gobinary("usr/local/bin/kubectl", "k8s.io/kubernetes", "CVE-2026-10"))
			g.answer("crane", strings.TrimPrefix(image, "ghcr.io/example/app@")+"\n", "0")
			g.answer("cosign", signaturetest.Run{Identity: template, Workflow: "https://github.com/example/app/.github/workflows/ci.yml@refs/heads/main", Commit: shas[c.signedAt]}.Bundle(t)+"\n", "0")
			text, exit := g.run([]string{"STUB_BASE=" + image, "SCAN_RANGE=" + shas[2] + ".." + shas[3], "JUDGE_AGAINST_BASE=true", "REGISTRY=ghcr.io/example",
				"SIGNER_IDENTITY=" + template, "DEFAULT_BRANCH=main", "GITHUB_REPOSITORY=example/app"}, "image-gates.sh", repo, `{"name":"app","dockerfile":"Dockerfile","context":"."}`, t.TempDir())
			wantNaming(t, "image-gates.sh", text, exit, 1, "FAIL: trivy-image trivy:CVE-2026-11")
			for said, want := range map[string]bool{"\ncarried: trivy:CVE-2026-10 ": proven, " --image-src remote " + image + "\n": proven,
				"FAIL: trivy-image trivy:CVE-2026-10 ": !proven, "every finding is judged as new": !proven, "\nimage rm " + image: false} {
				if strings.Contains(text+g.calls(), said) != want {
					t.Errorf("%q said is %t, want %t:\n%s%s", said, !want, want, text, g.calls())
				}
			}
		})
	}
}
