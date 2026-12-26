# The Go CI template

This page is for a maintainer who connects a Go repository to block-kit's shared
CI workflow. It says what a run checks, how you call it, what stops it, and how
you accept a finding you cannot fix yet.

| Your question | Page |
|---|---|
| How are Go's version, slow tests, frontends and other repositories handled? | [Building and testing in the Go CI](ci-tests.md) |
| How do I judge another project's findings, or add scans of my own? | [Judging images in the Go CI](ci-findings.md) |

## How a run works

An image is pushed only after every check has passed, and a pull request gets the
same verdict as the merged commit. The picture shows the jobs of `ci-go.yml`. An
arrow means that the second job waits for the first.

```mermaid
flowchart TD
    source[source: names the commit] -- gives the commit to --> build[build: builds, lints and tests]
    source -- gives the commit to --> vuln[govulncheck: vulnerable calls]
    source -- gives the commit to --> security[security: five source scanners]
    source -- gives the commit to --> image[image: builds and scans each image]
    build -- hands test profiles to --> coverage[coverage: judges your floor]
    build -- allows --> push[push: pushes each image]
    coverage -- allows --> push
    vuln -- allows --> push
    security -- allows --> push
    image -- hands checked images to --> push
    push -- hands digests to --> sign[sign: signs each image]
    sign -- goes before --> report[report: always writes the verdict]
```

The `push` job never runs on a pull request or for a merge queue. It compares
each stored image with the sha256 the `image` job reported, and pushes none when
one differs. It tags an image with its commit id. No job that can sign or push
runs your code, and signing uses the run's own identity, with no stored key. The
`report` job waits for every other job and also runs when one failed. Its
`security-report.json` lists each scanner's findings and every job's result, and
is shown as the run's summary.

Every tool is fixed by version and sha256 in the kit's `security/tools.pin`. One
that cannot be downloaded, or does not match, fails its job. Linting uses the
kit's `security/golangci.yml`, and your own `.golangci.yml` is not read.

## How to call it

Name a [release tag](https://github.com/mitstack-eu/block-kit/tags) of the kit,
here `v1.2.3`:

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

A block calls [`publish-block.yml`](block-checks.md#where-ci-runs-it) instead,
which calls this template.

| Input | What it sets | Default |
|---|---|---|
| `images` | The images to build, as a JSON list. `[]` builds none | Required |
| `registry` | Where each image goes, as `<registry>/<name>` | Empty |
| `login` | `github-packages`, with the run's token, or `ecr`, Amazon's registry. Anything else is refused | Empty |
| `aws-role`, `aws-region` | For `ecr`: the role to assume and the region. An empty role uses the AWS credentials the runner already has | Empty, `eu-central-1` |
| `push` | Push once every check passed, on a push, a manual run or a `repository_dispatch` run only | `false` |
| `sign` | Sign each pushed image | `true` |
| `private-images` | Refuse to push when anyone can read the package without a login, and check again after the push. A check that cannot be made fails the job | `false` |
| `extra-check` | A script of yours, run once for each image after its scan, with the image's local name as argument. A failure fails the image | Empty |
| `coverage-floor` | The lowest statement coverage of all modules together, in percent | `0` |
| `race` | Run the tests with Go's race detector | `false` |
| `test-shards` | [Split the tests](#splitting-slow-tests-across-runners) across this many runners, 256 at most | `1` |
| `setup` | A shell command the `build` job runs from the root after Go is installed and before anything is built | Empty |
| `refuse-fixable-exceptions` | Refuse an exception for a vulnerability once a released version fixes it | `false` |
| `judge-images-against-base`, `third-party-files` | [Accept findings that the base commit already had](ci-findings.md#judging-a-finding-against-the-base-commit) | `false`, empty |
| `repository`, `ref`, `checkout-token-url`, `checkout-token-audience` | [Build another repository](ci-tests.md#building-another-repository). `ref` alone picks a commit of your own | Empty |
| `runs-on` | The runner labels, as a JSON list, of every job that runs your code and holds no identity | `["ubuntu-latest"]` |
| `credential-runs-on` | The same for the `source`, `push` and `sign` jobs, which can ask for the run's identity | `["ubuntu-latest"]` |

No input loosens a scan. The Go version comes from
[your `go.mod`](ci-tests.md#which-go-is-installed).

### Settings of one image

Each entry of `images` has a `name`, a `dockerfile` and a `context`, and may
add:

| Key | What it sets |
|---|---|
| `platform` | The platform to build for, such as `linux/arm64`. By default the runner's own |
| `build-args` | Build arguments, as an object of strings |
| `writable-paths` | Folders the image's own user must be able to write. The check starts the image offline, so it must hold a `test` command and the runner must be able to run it |
| `push` | `false` checks the image and never pushes it. The default is `true` |

A path that holds `..` is refused, and so is an entry with an `image` key, since
the template signs only images it built itself.

The image is built from the files of the commit and nothing else. That has four
consequences:

- There is no `.git` folder, so a Dockerfile that reads it fails, and a Go binary
  built inside carries no commit. Pass it as
  `"build-args":{"COMMIT":"${{ github.sha }}"}`.
- What your `setup` command made is not there.
- A file in Git LFS arrives as its small pointer file.
- To leave a committed file out, list it in `.dockerignore`.

### Private packages and your code

The `build` and `image` jobs log in to ghcr.io with read access before your code
runs, and log out afterwards. So your tests and Dockerfiles can pull a private
package that your repository can read. The runner needs Docker for this.

A package your own workflow published works at once. For any other, give your
repository the Read role under "Manage Actions access" in
[the package's settings](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#ensuring-workflow-access-to-your-package).
Without it the pull fails with `failed to authorize`.

### What the call returns

| Output | What it holds |
|---|---|
| `digests` | Each pushed image, as `{"<name>": "<registry>/<name>@sha256:..."}`, so a later job deploys exactly what was checked |
| `coverage` | The coverage in percent, also when a test failed or the floor was missed. Empty only when no test run wrote a profile |
| `base-images` | What each image was built on, as `{"<name>": [{"reference", "digest"}]}`. Empty for an image whose build record cannot be read |
| `stored-digests` | The sha256 of [each stored image and package list](ci-findings.md#checking-a-stored-image-yourself) |
| `gates` | Every job's result and one `verdict`, `pass` or `fail`. It is `fail` when a job neither succeeded nor was skipped, a scan left no findings file, a stored package list changed, or a finding stops the run |

## Splitting slow tests across runners

Set `test-shards` to split the tests across runners, each called a shard. A good
first value is today's test time divided by the time you want, rounded up:

```yaml
    with:
      test-shards: 4
```

**This renames the check.** With the job `go`, `go / build and test` becomes
`go / build and test 1` to `go / build and test 4`. A branch rule that names it
must list each one, and must change whenever the number does. Do not rely on
`go / coverage` instead, since it passes with a failing test.
[How the split works](ci-tests.md#how-the-tests-are-split) covers its limits.

## What stops a run

| Scanner | What stops the run |
|---|---|
| gitleaks | Any secret in the commits that a pull request, merge queue entry or push to the default branch brings. On any other run, in every commit since the branch left the default branch |
| osv-scanner | Any known vulnerability in a locked dependency, whether or not your code calls it |
| govulncheck | A vulnerable function that your code calls. A vulnerable package it only imports is listed and does not stop the run |
| Trivy, on images | A vulnerability that has a fix, a forbidden licence such as AGPL-3.0, and any secret |
| Trivy, on settings files | A high or critical mistake, such as a privileged Kubernetes container |
| Semgrep | Any finding of the kit's Go and shell rules in `security/semgrep` |
| zizmor | A medium or higher finding in a workflow, or one of unknown severity, even one that a `zizmor: ignore` comment silences |

A scanner that ends with an error, writes no report or reads none of the files
it should read stops the run too.

- **Code in test folders is not scanned.** Semgrep skips `_test.go` files and
  folders named `test` or `tests`. Trivy's settings scan skips folders named
  `testdata` or `tests`. Keep nothing there that ships.
- **Every `uses:` line must name a full commit SHA.** Only a call to block-kit
  may name a release tag, `v<major>.<minor>.<patch>`, because nobody can move
  one. A branch or a tag such as `v1.2.3-rc1` stops the run.
- **zizmor must be able to load each file.** It reads your workflows, every
  `action.yml`, `.github/dependabot.yml` and the pre-commit files, also ignored
  ones. If GitHub accepts a file that the pinned zizmor cannot load, change the
  file or wait for a kit release with a newer zizmor.

## Accepting a finding you cannot fix yet

Accept a finding in one place only, `security/exceptions.yaml` in your
repository. Copy the rule and the object from the job's log, which prints
`FAIL: <scanner> <rule> on <object> (<severity>)`:

```yaml
exceptions:
  - rule: osv:GO-2026-1234
    object: example.com/lib@v1.4.0
    reason: No release of the library fixes it yet, and the call sits behind an admin login.
    proof: https://github.com/example/lib/issues/88
    expires: 2027-01-31
```

The `proof` is an `https` link. An entry past its date fails the run, and one for
a Trivy settings finding may last one year at most. With
`refuse-fixable-exceptions`, an entry for a vulnerability is refused once a
released version fixes it, and the log names that version.

A file or comment that hides a finding from a scanner fails the `security` job:
`.gitleaksignore`, `.trivyignore`, `trivy-secret.yaml`, `.semgrepignore`,
`trivy:ignore`, `tfsec:ignore` and `//nolint`, even inside a Go string. No
exception accepts a lint finding, so fix what the linter reports.

## Scanning a repository with no Go

Call the scans alone. They write their own `security-report.json`:

```yaml
jobs:
  security:
    uses: mitstack-eu/block-kit/.github/workflows/security.yml@v1.2.3
    permissions: {contents: read}
```

It takes `runs-on`, `ref`, `refuse-fixable-exceptions` and `third-party-files`,
which work as above. `report: false` writes no report. `source-artifact` names an
artifact of the same run to scan instead, which holds `source.tar` as
`scripts/fetch-source.sh` writes it.

## Adding your own image scans to the report

A repository that installs another project's images can scan them in a job of its
own, and have the findings in the same report.
[Adding a scan of your own](ci-findings.md#adding-a-scan-of-your-own) gives the
steps and a complete workflow.

## Where each part lives

| Part | File |
|---|---|
| The jobs | `.github/workflows/ci-go.yml`, `security.yml` and `scan-sbom.yml` |
| Go version, build, tests and coverage | `scripts/go-version-file.sh`, `build-go.sh` and `join-coverage.sh` |
| Frontends | `scripts/embedded-frontends.sh` |
| Another repository's commit | `scripts/fetch-source.sh` |
| The source scanners and the check for hidden findings | `scripts/scan-source.sh`, `scan-govulncheck.sh` and `refuse-silencers.sh` |
| Image build, scan, package list and digests | `scripts/image-gates.sh` |
| Login, push and signature | `scripts/registry-login.sh`, `push-images.sh` and `sign-images.sh` |
| Stop rules, exceptions and the report | `security/securitygate` |
