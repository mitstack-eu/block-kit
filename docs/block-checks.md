# Running the block checks on your block

This page is for a block author. It says what a block must pass, how you run the
same checks before you push, and how your CI runs them on every event.

`blockverify` is the kit's command that runs every check the platform holds a
block to. A passing result becomes the block's attestation, the platform's
signed record that the catalog shows as a verified badge.
[The README](../README.md#what-a-block-and-its-operator-are) explains a block, a
resource and an operator.

| Your question | Page |
|---|---|
| How is a version published, to which registries? | [Publishing a block](publishing.md) |
| What if my block has no Go code? | [An OpenTofu-only block](opentofu-only.md) |
| What do the Go build and the scans check? | [The Go CI template](ci-template.md) |

## Run it locally

Go fetches the kit with no credential. From your block's directory, with the
kit release you want in place of `v0.4.0`:

```sh
go run github.com/mitstack-eu/block-kit/verify/blockverify@v0.4.0 --standalone .
```

The run takes about a minute. A passing block ends with this line, in which
`kit v0.4.0` is the oldest release your `go.mod` may require:

```text
VERDICT: PASS — 9 suite(s), kit v0.4.0, standalone mode
```

A failing suite prints its reason, such as the missing test.

| Flag | What it adds |
|---|---|
| `--json` | The report in the form the attestation is made from |
| `--opentofu-only` | The checks for a block with no Go code |
| `--api-url https://api.mitstack.dev` | Compares your `type-snapshot.json` with the platform's, as CI does. From kit v0.51.0 on |
| `--base-manifest <path>`, `--changed-files <path>` | Judges the version bump, as CI does on a pull request |

To judge a branch against `origin/main`, with `<tag>` a
[kit release](https://github.com/mitstack-eu/block-kit/tags):

```sh
git show origin/main:manifest.yaml > /tmp/base-manifest.yaml
git diff --no-renames -z --name-only origin/main > /tmp/changed-files
go run github.com/mitstack-eu/block-kit/verify/blockverify@<tag> --standalone \
  --base-manifest /tmp/base-manifest.yaml --changed-files /tmp/changed-files .
```

When your type snapshot is out of date, refresh it and commit it:

```sh
curl -fsS https://api.mitstack.dev/v1/resource-types/snapshots/latest -o type-snapshot.json
```

## What blockverify judges

Nine suites run in this order. One failing suite makes the whole verdict `fail`.
A suite that does not apply reports `skipped` with the reason.

| Suite | What must be true |
|---|---|
| `trust-plumbing` | `manifest.yaml` declares `contract: kit/v1`. Your `go.mod` requires block-kit v0.4.0 or later and no `operator-kit`. A file that is no test imports `handler`, and none declares a function the kit owns. A block that calls GitHub follows [the GitHub API rule](#the-github-api-rule) |
| `contract` | A file that is no test imports `handler`, whose answers the kit's own tests prove |
| `secret-safety` | A test named `TestNoSecretLeak…` passes. With a `"/logs"` route, `TestNoSecretLeak_LogsEndpoint` passes too, and with `verify-connection` in the manifest, `TestNoSecretLeak_VerifyConnection`, which sends such a request |
| `guarded-client` | Only with `verify-connection`. The operator builds no HTTP client or dialer of its own and imports `helpers/guardedhttp`, and `TestGuardedClient` calls `kittest.AssertGuardedClient` and passes |
| `teardown` | A test named `TestUnsubscribeDeletes…` proves that an unsubscribe leaves nothing at your fake provider. A block that lands files [also proves they are gone](testing.md#proving-a-block-that-lands-files) |
| `resources` | `TestDeclaredResources` calls `kittest.AssertBlock` and passes |
| `replacement` | Only for state declared under `spec.continuity` with the handover `snapshot`. `TestReplacementDrill` calls `kittest.AssertReplacement` and passes [for every such unit](testing-replacements.md#the-replacement-drill) |
| `deliverable` | The block has its own `Dockerfile`, which copies nothing from `examples/operator-kit` |
| `manifest` | The manifest passes [the platform's own checks](manifest.md) as `mitstack/v1beta`. With `--api-url`, the [type snapshot](manifest.md#the-type-snapshot) matches the platform's for every type the manifest uses, its `version` number aside |

A file with a `TestNoSecretLeak` or `TestUnsubscribeDeletes` test must not use
`kittest.FakeResource`, since that would test the kit's fake and not your block.
[Testing a block](testing.md) shows each test. The kit's own functions, such as
`verifyEd25519Sig` and `EmitProgress`, are listed as `kitOwnedFuncs` in
`verify/blockverify/trustplumbing.go`.

### When you must raise the version

A pull request that changes any file except Markdown, `.github/` and `LICENSE`
must raise `spec.version`. The publish job never replaces a version that is
already in the registry, so such a change would merge and never ship. A new
version needs a `spec.releaseClass`, which is `correctness-fix`, `feature` or
`breaking`, and a `spec.releaseNote`, one paragraph on what changes.

### The floor and operator-kit

The oldest kit release a block may require moves only by a deliberate decision,
so a new kit release never fails your block. `github.com/mitstack-eu/operator-kit`
is the kit's former name and is refused at any version. Move by changing the
requirement and the import paths, since the contract is the same. A manifest in
the retired version `mitstack/v1alpha` is refused too.

## How a block reports each resource's identity

An identity is the set of values that find a resource at its provider, such as
`{"bucket": "app-state"}`. Every resource must report one once it is present, so
that a bill or an audit finding leads back to its app.

`EnsureResources` reports what it created, and an observer reports what it read
in `Observation.Identity`. When the work goes on after `EnsureResources`
answers, the observer reports it later. `kittest.AssertBlock` fails your block
with one of these messages:

| Message | What it means |
|---|---|
| `observed present after subscribe with no identity` | A resource stands and reported no identity |
| `observed present after unsubscribe re-sent for 10s, want absent` | A resource still stands after ten seconds of repeated unsubscribes |

Build the block in its test with the settings `main` uses. A setting that only
the test changes can let the check pass while production records no identity.

## The GitHub API rule

This rule stops a forged request from sending your GitHub token to another host.
It holds for a block that reads `Secrets["github"]` for more than `owner`, reads
`Instances["github"]` or names `api.github.com`. Such a block must meet both
conditions:

- It gets the API host from the kit, through `ghapi.Base`, `ghapi.BaseFromEnv`
  or a `ghapi.Connector`, or from its own `urlguard.go`, whose
  `allowedGitHubHosts()` lists the trusted hosts.
- It never builds a URL by appending to a variable named `apiBase`.

The suite also follows your imports: each `github.com/mitstack-eu/` package your
code uses is judged the same way, `ghapi` aside. A package Go cannot load fails
the suite. `ghapi.Owner` and `ghapi.AppID` alone do not bring a block under the
rule.

## Where CI runs it

Your CI calls the kit's workflow `publish-block.yml`:

```yaml
jobs:
  block:
    permissions:
      contents: write
      actions: write
      id-token: write
      packages: write
    uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@v0.101.0
    with:
      block-id: hetzner-firewall
      ecr-repository: mitstack-hetzner-firewall
      kit-ref: v0.101.0
      runs-on: ${{ vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}
```

1. Name the same [release tag](https://github.com/mitstack-eu/block-kit/tags) in
   `uses:` and `kit-ref`. A call to a branch or to a tag such as `v1.2.3-rc1`
   fails the scan of your workflows, and a call pinned by commit fails when it
   publishes.
2. Grant all four permissions. GitHub refuses to start the workflow otherwise,
   even when your block does not use one of them.
3. Set the Actions variable `CREDENTIAL_RUNS_ON`, on your repository or
   organisation, to a JSON list such as `["ubuntu-latest"]`. Without it the run
   stops, unless your call passes `credential-runs-on`.
4. Require these checks on `main`: `block / credential-runner`,
   `block / conformance`, `block / secrets` and `block / scripts`. GitHub counts
   a skipped required check as passed, so leaving out the first would let a
   failure through.

The picture shows the jobs for a block written in Go, read from
`publish-block.yml`. An arrow means that the second job waits for the first, and
a failure in any of them stops `publish`.

```mermaid
flowchart TD
    cred[credential-runner: accepts the runner for credentials]
    conf[conformance: blockverify and your alert rules]
    scripts[scripts: shell scripts and downloads]
    go[go: build, tests, scans and image]
    secrets[secrets: passes when all of go passed]
    publish[publish: version tag, signed record, release tag]
    cred -- lets start --> go
    conf -- goes before --> go
    scripts -- goes before --> go
    go -- reports to --> secrets
    secrets -- allows, on main --> publish
```

| Job | What it fails on |
|---|---|
| `conformance` | A failing suite, [a refused import](#how-a-blocks-imports-are-judged) or [a failing alert rule test](#how-a-blocks-alert-rules-are-tested). On a pull request also [a comment](maintainers.md#judging-the-comments-in-a-pull-request) or [a fixed sleep or polling interval](maintainers.md#judging-the-waits-a-pull-request-adds) that the change adds |
| `go` | Any gate of [the Go CI template](ci-template.md#what-stops-a-run) |
| `secrets` | Any failure in the template's build, tests or scans |
| `scripts` | A finding of shellcheck 0.11.0, or a shipped file that names a GitHub `releases/download` address |
| `delivery` | On a pull request, only when the variable `TRACKER_BASE_URL` names a Plain board: code committed before its tests, or a board key that is not `In Progress` or `Pull Request`. It needs the `TRACKER_API_TOKEN` secret, except on a pull request by Dependabot. [Its README](https://github.com/mitstack-eu/plain-delivery#how-the-delivery-check-judges-a-pull-request) gives the rules |

Instead of polling for provider work, `EnsureResources` starts it and returns,
and mitstack asks again later.

A tool that your block downloads from a release page while it runs fails when
GitHub does, so
[copy it from an image by digest](work-on-a-server.md#copying-a-tool-out-of-an-image).
Tests, `testdata/` and your top-level `.github/` are not searched. There is no
list of exceptions, so reword a line that only mentions such an address. To run
both script checks yourself:

```sh
git clone --branch <tag> https://github.com/mitstack-eu/block-kit ../block-kit
bash ../block-kit/scripts/lint-scripts.sh .
bash ../block-kit/scripts/check-runtime-downloads.sh .
```

### Inputs you may add

| Input | Default | What it does |
|---|---|---|
| `runs-on` | Required | The runner of every job without a credential, as a JSON list of labels |
| `credential-runs-on` | The variable `CREDENTIAL_RUNS_ON` | The runner of every job that holds a credential |
| `ecr-repository` | None | Where the image goes. Without it, everything is checked and [nothing is published](publishing.md) |
| `extra-images` | `[]` | More images that must pass the image gates and are never pushed, such as `'[{"name":"agent","dockerfile":"agent/Dockerfile","context":"agent"}]'`. Each name must be unique |
| `test-shards` | `1` | [Splits the Go tests](ci-template.md#splitting-slow-tests-across-runners) across that many runners |
| `opentofu-only` | `false` | [For a block with no Go code](opentofu-only.md) |
| `platform-verdict`, `post-attestation` | `false` | [Ask the platform](#asking-the-platform-from-the-shared-workflow) |

There is no input for the Go version: it comes from your `go.mod`, and a call
that still passes `go-version` does not start. Your `Dockerfile` and tests may
[pull private ghcr.io images](ci-template.md#private-packages-and-your-code)
that your repository can read.

### Which runner may hold a credential

The jobs with a credential are `base-image`, `delivery`, `platform-verdict`,
`attest`, `publish` and the template's `source`, `push` and `sign`. They never
run on `runs-on`, which may be a pool you share with other repositories.

`credential-runner` accepts only one GitHub-hosted label, `ubuntu-latest` or one
such as `ubuntu-24.04`, or exactly the value of `CREDENTIAL_RUNS_ON`. The order
of a list counts. It fails the run when neither the input nor the variable is
set, when the value is not JSON, and when it names no runner. Two mistakes in
the variable itself behave differently:

- With `[]`, GitHub may place `credential-runner` on any self-hosted runner open
  to your repository.
- With a label no runner has, the jobs wait for one.

### Running chosen Go tests on a branch of your block

A branch whose name starts with `test-run/` runs one job, `test-run`, and
nothing that holds a credential or publishes.

1. Add this to your CI workflow and merge it to your default branch, since
   GitHub offers a manual start only for a workflow there:

   ```yaml
   on:
     workflow_dispatch:
       inputs:
         runs-on:
           description: The runner of the jobs that hold no credential, as a JSON list of labels
           type: string
           default: ''
   ```

   In the call, pass
   `runs-on: ${{ inputs.runs-on || vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}`.
   Give each job of your own the condition
   `${{ !startsWith(github.ref, 'refs/heads/test-run/') }}`.
2. Commit with the arguments of `go test` as the last paragraph, push and start:

   ```sh
   git switch -c test-run/plan
   git commit --allow-empty -m "Test the plan" -m "Go-Test-Args: ./internal/plan/ -run TestPlan -count=1"
   git push origin test-run/plan
   gh workflow run ci.yml --ref test-run/plan -f runs-on='["ubuntu-latest"]'
   ```

3. Read the job's log, then delete the branch.

Always use a commit of its own, as `--allow-empty` makes. The skipped jobs are
reported on the tested commit and count as passed, so a test run of a pull
request's own commit could hide a failed check. The arguments may hold letters,
digits, spaces and `_ . / = , ^ $ | -`, with no quotes. Anything else fails the
job before a test runs.

### How a block's imports are judged

A block builds on a kit and never on the platform or on another block.
`checkimports` reads every Go file of your module, tests included, and refuses:

| Import | What to do instead |
|---|---|
| A package of `github.com/mitstack/api`, the platform's core | Call mitstack over its HTTP API |
| A package of a module whose `manifest.yaml` says `type: block` or `type: capability` | Read the other block's outputs through a requirement in your manifest, or move shared code to a kit |

```sh
go run github.com/mitstack-eu/block-kit/cmd/checkimports@<tag> .
```

It exits 0 when nothing is refused and 1 when something is, naming the file and
line. It exits 2 when it cannot judge: `go list` failed, a dependency is missing
from `go.mod`, or the `type` line of a manifest holds no plain value. A file
that your default build leaves out is always checked against the core, and the
result says how many imports could be checked against nothing else.

### How a block's alert rules are tested

Keep each rule group in a file of its own, such as `rules/metrics/disk.yaml`,
and its tests under `testdata/rules/`. CI runs them with promtool 3.16.0. A test
file names its group without the leading `rules/`:

```yaml
rule_files:
  - metrics/disk.yaml
evaluation_interval: 1m
tests:
  - name: a disk at 90% used fires DiskAlmostFull
    interval: 1m
    input_series:
      - series: 'disk_used_ratio{host="h1"}'
        values: '0.9x10'
    alert_rule_test:
      - eval_time: 10m
        alertname: DiskAlmostFull
        exp_alerts:
          - exp_labels: {severity: warning, host: h1}
```

The step fails on a failing test and on a `rule_files` entry your block does not
hold. It also fails when `testdata/rules/` has no `*.yaml` test, or has any other
file at its top or a folder below. A block without that folder passes. Locally,
with the kit cloned as above, run
`bash ../block-kit/scripts/run-rule-tests.sh .`.

### How the image gates judge the image

Every event builds your image and scans it before anything is pushed, by the
rules in [What stops a run](ci-template.md#what-stops-a-run). An exception for a
vulnerability is refused once a released version fixes it, so move your block to
that release. For a finding in an OpenTofu provider that has no fixed release
yet, you can
[build the provider yourself](provider-build.md).

### Checks for an OpenTofu-only block

A block that is only an OpenTofu module sets `opentofu-only: true` and runs
`blockverify --standalone --opentofu-only .`. The six suites that judge a Go
operator are then skipped, and the module's own tests run instead.
[An OpenTofu-only block](opentofu-only.md) gives the setup and every check.

### Asking the platform from the shared workflow

Two inputs let CI call the platform with the `MITSTACK_API_TOKEN` secret, so
pass `secrets: inherit` with them:

| Input | When | What it does |
|---|---|---|
| `platform-verdict: true` | Pull request | Sends `manifest.yaml` to `POST https://api.mitstack.dev/v1/blocks/apply?dryRun=true`, which runs the platform's real checks and writes nothing. A refusal fails the job with the platform's reason. Require `block / platform-verdict` on `main` |
| `post-attestation: true` | Push to the default branch, once every check passed | Fetches the platform's manifest, runs blockverify on it and posts the report as your attestation. Not for an OpenTofu-only block |

A repository that mitstack created for your block already holds that secret. It
opens only that block's manifest, attestations and dry run. Its own
`block-verify.yml` posts the attestation, so delete that file when you turn on
`post-attestation`. For a repository you created yourself, make a token on the
API Tokens page of the mitstack console.

GitHub gives no secret to a pull request from a fork, so `platform-verdict`
fails there. A maintainer pushes the branch to the block's own repository to get
the verdict. `api-url` names another platform than `https://api.mitstack.dev`.

### Publishing to a Harbor registry too

A block can publish each version to a Harbor registry beside Amazon's.
[Adding a Harbor registry](publishing.md#adding-a-harbor-registry) gives the
three inputs, and what to do when the login or the copy fails.

### Posting the release's record to the platform

Set `record-api-url: https://api.mitstack.dev`, and each release's signed record
goes to the platform, which admits the release by its signature, with no token.
[Sending the record](publishing.md#sending-the-record-to-the-platform) explains
the answers and how to repeat it.
