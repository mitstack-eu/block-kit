package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	imageName   = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9.-]*(:[0-9]+)?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+$`)
	imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// publishedBase is what a run knows of the image a base commit published, and the tools that read it.
type publishedBase struct {
	crane, cosign, files, registry, name, template, issuer, repository, commit, branch string
}

func runPublishedBase(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("published-base", stderr)
	var p publishedBase
	fs.StringVar(&p.crane, "crane", "", "the crane program")
	fs.StringVar(&p.cosign, "cosign", "", "the cosign program")
	fs.StringVar(&p.files, "files", "", "the base commit's .github/workflows folder")
	fs.StringVar(&p.registry, "registry", "", "the registry path the repository publishes its images under")
	fs.StringVar(&p.name, "name", "", "the image's name")
	fs.StringVar(&p.template, "template", "", "the signing identity of the running template")
	fs.StringVar(&p.issuer, "issuer", "", "the issuer of the signing run's token")
	fs.StringVar(&p.repository, "repository", "", "the repository whose run must have signed, as <owner>/<name>")
	fs.StringVar(&p.commit, "commit", "", "the base commit")
	fs.StringVar(&p.branch, "branch", "", "the repository's default branch")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	missing := ""
	// cosign leaves out the check of an empty value.
	fs.VisitAll(func(f *flag.Flag) {
		if f.Value.String() == "" {
			missing = f.Name
		}
	})
	if missing != "" {
		fmt.Fprintf(stderr, "no image the base commit published can be proven, since the run gives no -%s\n", missing)
		return 1
	}
	image, err := p.prove()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, image)
	return 0
}

// prove returns by digest the image the base commit published, and fails unless one signature of it proves that a push of that commit to the default branch ran the template, which built the commit itself.
func (p publishedBase) prove() (string, error) {
	repository := strings.TrimSuffix(p.registry, "/") + "/" + p.name
	if !imageName.MatchString(repository) {
		return "", fmt.Errorf("%q is no image name", repository)
	}
	// Anyone who can push could move the tag, so it only finds the digest.
	digest, err := output(p.crane, "digest", repository+":"+p.commit)
	if err != nil {
		return "", fmt.Errorf("the registry shows no image the base commit published: %w", err)
	}
	digest = strings.TrimSpace(digest)
	if !imageDigest.MatchString(digest) {
		return "", fmt.Errorf("the registry names no digest for %s:%s, but %q", repository, p.commit, digest)
	}
	image := repository + "@" + digest
	bundles, err := output(p.cosign, "download", "signature", image)
	if err != nil {
		return "", fmt.Errorf("the signatures of %s cannot be read: %w", image, err)
	}
	refused := []error{fmt.Errorf("%s carries no signature that proves it was built from the base commit", image)}
	notOnce := p.signedOnce(repository, digest, bundles)
	for bundle := range strings.Lines(bundles) {
		if err := p.counts(bundle, digest, notOnce); err != nil {
			refused = append(refused, err)
			continue
		}
		return image, nil
	}
	return "", errors.Join(refused...)
}

// counts fails unless bundle is a signature of digest by the base commit's own run, which built that commit; notOnce tells why the image has not exactly one signature.
func (p publishedBase) counts(bundle, digest string, notOnce error) error {
	identity, workflow, err := signer([]byte(bundle), p.template, p.repository, p.commit, p.branch, notOnce)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "signature")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(path, []byte(bundle), 0o600); err != nil {
		return err
	}
	if _, err := output(p.cosign, "verify-blob-attestation", "--bundle", path, "--type", "https://sigstore.dev/cosign/sign/v1",
		"--digest", strings.TrimPrefix(digest, "sha256:"), "--digestAlg", "sha256",
		"--certificate-identity", identity, "--certificate-oidc-issuer", p.issuer,
		"--certificate-github-workflow-repository", p.repository, "--certificate-github-workflow-sha", p.commit,
		"--certificate-github-workflow-ref", "refs/heads/"+p.branch, "--certificate-github-workflow-trigger", "push"); err != nil {
		return fmt.Errorf("a signature does not verify as a run of %s at %s: %w", p.repository, p.commit, err)
	}
	template, _, err := parseTemplate(p.template)
	if err != nil {
		return err
	}
	return buildsOwnCommit(p.files, workflow, template)
}

// output runs a program and returns what it prints, with its own words in the error when it fails.
func output(program string, args ...string) (string, error) {
	var out, errs strings.Builder
	cmd := exec.Command(program, args...)
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(program), args[0], err, strings.TrimSpace(errs.String()))
	}
	return out.String(), nil
}
