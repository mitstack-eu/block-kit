# The Go CI template

This page is for a maintainer who wires the continuous integration of a Go
repository to the shared workflows of block-kit, called the kit below. That
repository may be a block, which is one of mitstack's installable building
blocks, an app, or the kit itself, the shared Go library and workflows every
block builds on. The page says what one run checks, how to call it, what stops
it, and how a finding you cannot fix yet is accepted.

## How a run works

The template runs every check a Go repository needs in one call, and it pushes
an image only after every check has passed. A pull request therefore shows the
same verdict the merged commit gets.

1. The build job builds, vets, lints and tests every Go module in your
   repository, and fails when statement coverage drops below your floor.
2. The govulncheck job looks for a known vulnerability in a function your code
   calls.
3. The security job runs the source scanners: gitleaks over the commits the run
   brings, osv-scanner over every lockfile, Trivy over settings files, Semgrep
   over Go and shell code, and zizmor over your workflows.
4. The image job builds each image on the runner, scans it once with Trivy for
   vulnerabilities, licences and secrets, and writes its CycloneDX SBOM, the
   list of every package inside the image.
5. Only when all four jobs pass, the push job pushes each image, tagged with
   the commit id it was built from. It never pushes on a pull request, or on
   the run GitHub's merge queue makes to test a pull request before merging it.
6. The sign job signs each pushed digest, the sha256 that names exactly one
   image, keyless with cosign, which ties the signature to the run's identity
   instead of a stored key, then verifies it.
   It runs only the kit's own scripts, so nothing from your repository runs
   beside the signing token.
7. The report job writes `security-report.json` with every finding and every
   job's result, and shows it as the run's summary.

Each tool the template runs is fixed by version and sha256 in block-kit's
`security/tools.pin`, and every other file under `security/` named on this
page is the kit's too, except your own `security/exceptions.yaml`. A tool that
cannot be downloaded, or whose file does not match its pin, fails its job.

## How to call it

Call the template from a job of your own workflow, at a release tag of the
kit. Every job then runs the scripts and pins of that one commit.

```yaml
jobs:
  go:
    uses: mitstack-eu/block-kit/.github/workflows/ci-go.yml@v1.2.3
    permissions: {contents: read, packages: write, id-token: write}
    with:
      images: '[{"name":"app","dockerfile":"Dockerfile","context":"."}]'
      registry: ghcr.io/example
      login: github-packages
      push: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' }}
      coverage-floor: 60
```

| Input | What it sets | Default |
|---|---|---|
| `images` | The images to build, as a JSON list of `name`, `dockerfile`, `context` and an optional `platform`; `[]` builds none | Required |
| `registry` | Where each image is pushed, as `<registry>/<name>` | Empty |
| `login` | How the push logs in: `github-packages` with the run's token, or `ecr` through the run's OIDC token; any other value is refused | Empty |
| `aws-role`, `aws-region` | The role and region of an `ecr` login | Empty, `eu-central-1` |
| `push` | Push the images once every check passed, on a push or a manual run only | `false` |
| `sign` | Sign each pushed digest | `true` |
| `extra-check` | A script in your repository, run once for each image with the local image reference as its first argument; a non-zero exit fails that image | Empty |
| `coverage-floor` | The lowest statement coverage of all your modules' tests together, in percent | `0` |
| `go-version` | The Go release every job installs | `1.26.11` |

The `digests` output lists each pushed image with its digest, so a later job
can tag or deploy exactly what was checked. The kit's own `ci.yml` calls the
template this way and tags the pushed digest with the release version.

No input loosens a scan. A run that should report a finding always fails until
the code is fixed or the finding is accepted as "Accepting a finding you cannot
fix yet" below shows.

## What stops a run

Each scanner's report is judged by `security/securitygate`, a small Go program
in the kit, against one stop rule per scanner.

| Scanner | What stops the run |
|---|---|
| gitleaks | Any secret in the commits the run brings |
| osv-scanner | Any known vulnerability in a locked dependency |
| govulncheck | A vulnerable function your code calls; a vulnerable package your code only imports is listed in the report and does not stop the run |
| Trivy, image | A vulnerability with a fix, a licence Trivy puts in its forbidden category such as AGPL-3.0, and any secret |
| Trivy, settings | A high or critical misconfiguration, such as a privileged Kubernetes container |
| Semgrep | Any finding of the kit's Go and shell rules in `security/semgrep`, in code outside test files |
| zizmor | A medium or higher finding in a workflow, even one a `zizmor: ignore` comment in the workflow silences, and a finding whose severity is none of zizmor's known levels |

A scanner that writes no report fails its job too, and so does one that exits
with an error. So does one that reads no file while your repository holds files
it should read, since such a pass would prove nothing.

Semgrep keeps its own default of leaving test code out. It reads no file
ending in `_test.go` and nothing under a folder named `test` or `tests`. Keep
code that ships out of such folders, since Semgrep never reads it there.

## Accepting a finding you cannot fix yet

The scanners read ignore files and inline ignore comments from the tree they
scan, so a pull request could hide its own finding. Such a file or comment is
called a silencer here. The security job fails a repository that tracks a
silencer: a file such as `.gitleaksignore`, `.trivyignore`,
`trivy-secret.yaml` or `.semgrepignore`, or a `trivy:ignore` or
`tfsec:ignore` comment.

The one place to accept a finding is `security/exceptions.yaml` in your
repository. Each entry names the rule and the object of one finding, says why
it cannot be fixed yet, links the proof over https, and expires on a date.

Every scanner names a finding in its job log the same way, as
`FAIL: <scanner> <rule> on <object> (<severity>)`. Copy the rule and the
object from that line. The rule starts with the scanner's own prefix:
`gitleaks:`, `osv:`, `govulncheck:`, `trivy:`, `semgrep:` or `zizmor:`. The object is a file
path for a secret, a setting, a code pattern or a workflow, and a package at
its version for a vulnerability.

```yaml
exceptions:
  - rule: osv:GO-2026-1234
    object: example.com/lib@v1.4.0
    reason: No release of the library fixes it yet, and the call sits behind an admin login.
    proof: https://github.com/example/lib/issues/88
    expires: 2027-01-31
```

An entry past its date fails the run, so an accepted finding comes back for a
decision.

## Scanning a repository with no Go

A repository with no Go code calls the security workflow alone. It runs the
same source scanners and silencer check, and writes its own
`security-report.json`.

```yaml
jobs:
  security:
    uses: mitstack-eu/block-kit/.github/workflows/security.yml@v1.2.3
    permissions: {contents: read}
```

## Rescanning a stored SBOM

The image job stores each image's SBOM for 90 days in the run's
`security-report` artifact, the same download that holds
`security-report.json`. The `scan-sbom.yml` workflow rescans one of them against
today's vulnerability database, with no pull and no build, and judges it by the
image's stop rule and your exceptions.

`run-id` names the earlier run of your repository that stored the artifact.
Its id is the number at the end of that run's page address. `sbom` names the
file inside the artifact, which the image job calls after the image, such as
`app.cdx.json` for an image named `app`.

```yaml
jobs:
  rescan:
    uses: mitstack-eu/block-kit/.github/workflows/scan-sbom.yml@v1.2.3
    permissions: {contents: read, actions: read}
    with:
      sbom: app.cdx.json
      run-id: '1234567890'
```

## Where each part lives

| Part | File |
|---|---|
| The template and its jobs | `.github/workflows/ci-go.yml` |
| The source scanners on their own | `.github/workflows/security.yml` |
| The SBOM rescan | `.github/workflows/scan-sbom.yml` |
| Build, vet, lint, test and the coverage floor | `scripts/build-go.sh` |
| Each source scanner's run | `scripts/scan-source.sh` and `scripts/scan-govulncheck.sh` |
| The image build, scan and SBOM | `scripts/image-gates.sh` |
| The push, the login and the signature | `scripts/push-images.sh`, `scripts/registry-login.sh` and `scripts/sign-images.sh` |
| The silencer check | `scripts/refuse-silencers.sh` |
| The stop rules, the exceptions and the report | `security/securitygate`, in `judge.go`, `exceptions.go` and `report.go` |
| The pinned tools and the scanners' own settings | `security/tools.pin` and the other files in `security/` |
