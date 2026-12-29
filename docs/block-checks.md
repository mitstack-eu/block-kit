# Running the block checks on your block

This page is for a block author who wants the conformance verdict before
pushing. blockverify is the kit's command that runs every check the platform
holds a block to, so the verdict it prints on your machine is the one your
block's CI reports to the platform. The page covers what each check judges,
how you run it from your block's repository, and where CI runs it for you.

A block is a managed service defined by its `manifest.yaml`, and its operator
is the Go program that answers the platform's lifecycle calls, built in the
block's repository or, for an OpenTofu-only block, taken from
opentofu-operator. An attestation is the platform's signed record that a block
passed every check, which the catalog shows as a verified badge.

## What blockverify judges

blockverify runs nine suites over one block's directory, in this order. A
suite that fails turns the verdict to `fail`, and a partial pass is never
signed. A suite that does not apply to your block reports `skipped` with the
reason.

| Suite | What it checks |
|---|---|
| `trust-plumbing` | `manifest.yaml` exists and declares `contract: kit/v1`, your `go.mod` requires block-kit at or above the floor and no release of operator-kit, and a non-test file imports the kit's `handler`. No non-test file declares a function the kit owns, and a block that calls the GitHub API meets the rule in the next section |
| `contract` | A non-test file imports `handler`, which serves the wire contract. The kit's own tests check the handler against its goldens, the sample request and answer bodies in `contract/goldens` and `contract/response-goldens`, so the suite proves your block answers through that tested code and reports it as the contract verdict |
| `secret-safety` | A test whose name starts `TestNoSecretLeak` exists and passes. An operator that serves `/logs` also needs a passing test named `TestNoSecretLeak_LogsEndpoint`. The suite takes it to serve `/logs` when a non-test file names the route `"/logs"` or imports `helpers/operator`, whose `operator.Main` serves it. When the manifest lists `verify-connection`, a test named `TestNoSecretLeak_VerifyConnection` must exist, send a `verify-connection` request and pass, so the entered credential reaches no answer, log line or `/logs` |
| `guarded-client` | Runs only for a manifest that lists `verify-connection`, and reports `skipped` for every other block. No non-test file builds an HTTP client, transport or dialer of its own or uses `http.DefaultClient`, `http.Get`, `net.Dial` and the like, one imports `helpers/guardedhttp`, and `TestGuardedClient`, which calls `kittest.AssertGuardedClient` on the client the operator builds, exists and passes |
| `teardown` | A test whose name starts `TestUnsubscribeDeletes` exists and passes. It proves that an unsubscribe deletes what a subscribe made, by checking that your fake provider holds nothing for the subscription afterwards. For a block declaring a file-landing type it also runs `TestDeclaredResources`, whose `kittest.AssertBlock` reads the fake repository's main after unsubscribe, and names the path or branch it reports, as [Testing a block](testing.md#proving-a-block-that-lands-files) describes |
| `resources` | `TestDeclaredResources` exists, calls `kittest.AssertBlock` and passes, and the pass names the guards that ran |
| `replacement` | Runs only for a manifest that declares state under `spec.continuity` with the handover `snapshot`, and reports `skipped` for every other block and for an OpenTofu-only block. `TestReplacementDrill` exists, calls `kittest.AssertReplacement` and passes. A test that passes without the drill logging its stages fails the suite, as when it skips before the drill, and so does one that drills only some of the units handed over by snapshot. The drill writes known data, snapshots, replaces the server, restores and observes, and fails a block that loses a datum or reads anything but present and healthy after the restore, as [Proving a replacement](testing.md#proving-a-replacement) describes |
| `deliverable` | The block has its own `Dockerfile`, and it copies nothing from `examples/operator-kit`, the folder of the platform's repository where the kit once lived, which a block's own build cannot reach |
| `manifest` | The manifest parses strictly as `mitstack/v1beta`, and `contract.CheckManifest`, the platform's own checks, accepts it against the block's `type-snapshot.json`, as [Writing the manifest](manifest.md) lists. With `--api-url`, which the shared workflow passes on every pull request and push, the suite also reads the [type snapshot](manifest.md#the-type-snapshot) the platform serves. It fails when `type-snapshot.json` differs from it in a field or an output of a type the manifest requires or declares, leaving out only the type's `version` number. The message names the type and each field and output, and gives the command that refreshes the file. A route that gives no snapshot fails the suite, naming the route and its answer. On a pull request, a `spec.version` that differs from the base branch's manifest needs both `spec.releaseClass` and `spec.releaseNote`. A `spec.version` equal to the base branch's fails when the pull request changes any file other than Markdown, a file under `.github/` or `LICENSE`, and the message names the files and the missing version bump |

An OpenTofu-only block, a module with no Go code of its own, runs
`blockverify --standalone --opentofu-only .`. The flag changes what
`trust-plumbing` judges and skips the six suites that judge a Go operator:
`contract`, `secret-safety`, `guarded-client`, `teardown`, `resources` and `replacement`.
[Checks for an OpenTofu-only block](#checks-for-an-opentofu-only-block) gives
the details.

A file holding a `TestNoSecretLeak` or `TestUnsubscribeDeletes` test must not
build `kittest.FakeResource`, the kit's own stand-in block, because a test over
the kit's fake judges the fake instead of your block. [Testing a
block](testing.md) shows each of the three tests, and the guards
`kittest.AssertBlock` checks.

The functions the kit owns are the trust and event functions it implements
once for every block, such as `verifyEd25519Sig` and `EmitProgress`, which
`kitOwnedFuncs` in `verify/blockverify/trustplumbing.go` lists. A local copy
in your block would drift from the contract, so the suite refuses one by name.

The platform reads a release class as `correctness-fix`, `feature` or
`breaking`, and the release note says in one paragraph what the version
changes. In CI the kit's reusable workflow, described in [Where CI runs
it](#where-ci-runs-it), passes the base branch's manifest and the list of
files the pull request changes to blockverify. The list holds each changed
path ended by a NUL byte, as `git diff -z --name-only` writes it. On your
machine `--base-manifest <path>` and `--changed-files <path>` do the same,
as in this run against `origin/main`, where `<tag>` is a kit release as in
[Run it locally](#run-it-locally):

```sh
git show origin/main:manifest.yaml > /tmp/base-manifest.yaml
git diff --no-renames -z --name-only origin/main > /tmp/changed-files
go run github.com/mitstack-eu/block-kit/verify/blockverify@<tag> --standalone \
  --base-manifest /tmp/base-manifest.yaml --changed-files /tmp/changed-files .
```

A version bump is what publishes a change, because the workflow's publish
job never pushes over a version tag already in your image registry. So a
code or dependency change that keeps the base's version would merge green
and never ship, and the `manifest` suite fails it instead.

## How a block reports each resource's identity

Every resource a block creates reports its identity once it is observed
present. An identity is the set of values that address the resource at its
provider, such as `{"bucket": "app-state"}`. The platform records it and shows
it beside the resource, so a bill line or an audit finding traces to its app.

A block reports the identity through its ensure or its observe. Its ensure,
`EnsureResources` of `handler.ResourceReporter`, reports what it created. Its
observer reports what it read at the provider in the `Identity` field of the
`contract.Observation` it returns. An ensure that answers before its work
finishes has nothing to report yet, so its observer reports the identity once
the resource stands. Every shared observer in `observe` reports, on a present
answer, the identity it observed the resource by.

The `resources` suite checks the rule through `kittest.AssertBlock`, in
`verify/kittest/block.go`. After the subscribe, the check settles a pending
answer with `validate` calls, as the engine does. It then fails each resource
observed present with no identity, naming it, as in
`resource "aws.ebs-volume": observed present after subscribe with no identity`.

The check repeats the unsubscribe as the engine repeats a teardown. While the
answer is not `absent:true`, it sends the unsubscribe again, with each resource
an earlier answer observed absent recorded absent, so a block whose teardown
runs in the background passes once that teardown finishes. A resource still
standing after the check has re-sent the unsubscribe for 10 seconds fails,
named as in
`resource "aws.ebs-volume": observed present after unsubscribe re-sent for 10s, want absent`.

A block's test builds the block as production does, with the settings its
`main` uses. A setting only the test changes, such as a wait for the work to
finish before the subscribe answers, lets the check pass while production
records the resource with no identity.

## The GitHub API rule

The `trust-plumbing` suite holds a block that calls the GitHub API to one more
rule, so that a forged request cannot send the block's GitHub token to another
host. A request hands the operator each connection's secrets in `Secrets` and
its settings, such as its API endpoint, in `Instances`. The suite counts a
block as calling the API when a non-test file reads `Secrets["github"]` for
anything but its `owner`, reads `Instances["github"]`, or names
`api.github.com`. A block that reads the owner and the App id through
`ghapi.Owner` and `ghapi.AppID` reads neither place itself, so those two calls
alone make no block an API caller. A block that calls the API passes only when
both of these hold:

- It resolves the API host a request supplies through the kit or through a
  `urlguard.go` of its own whose `allowedGitHubHosts()` lists the hosts it
  trusts. In the kit, `ghapi.Base` and `ghapi.BaseFromEnv` check the host
  against an allowlist, and a client from a `ghapi.Connector{…}` went through
  that same check.
- It never builds a URL by appending to a variable named `apiBase`, the name
  the suite looks for as an unchecked host.

The suite also follows your block's imports, so moving the GitHub calls into a
shared module keeps them under the rule. It runs `go list -deps ./...` in your
block with any `go.work` turned off, as your image build sees it. That lists
every package your non-test code imports, directly or through another package,
at the versions your `go.mod` pins. A `github.com/mitstack-eu/` package outside
your own module counts as reading the GitHub connection by the same test as
your own files. Such a package is judged by the two conditions above, on every
one of its non-test files. The kit's `ghapi` package is left out, because it
defines the allowlist the rule asks for.

For example, talos-cluster-kit is the shared module of mitstack's Talos
cluster blocks, and its `clusterrepo.Dial` function opens the cluster's GitHub
repository. A Talos cluster block passes with a detail such as
`clusterrepo.Dial reads the GitHub connection at github.com/mitstack-eu/talos-cluster-kit/operator/clusterrepo/repository.go:<line>`.
A package that took its base from the request would fail the suite, naming
the same file and line. A package the Go toolchain cannot load fails the
suite too, since an unread file is no evidence that the rule holds.

## The floor and operator-kit

The floor is the oldest kit release your `go.mod` may require, and today it is
`v0.4.0`, block-kit's first release. blockverify accepts any release at or
above it, `v0.5.0` and later included. The floor moves only by a deliberate
decision, so a new kit release never fails a block that has not picked it up
yet.

operator-kit, `github.com/mitstack-eu/operator-kit`, is the module the kit was
published under before block-kit. A block that still requires it, at any
version, fails, because block-kit is the one kit module the platform
supports. The wire contract is the same, so a block on operator-kit moves by
switching its `go.mod` requirement and its import paths once.

Every suite that reads the lifecycle contract requires `contract: kit/v1`,
the one contract this kit judges. A manifest in the retired `mitstack/v1alpha`
version fails every one of them, because the parser refuses it.

## Run it locally

The kit is a public module, so Go fetches it with no credential. Run the
suites from your block's directory, naming the kit release to run.
`--standalone` tells blockverify to judge that one directory on its own, and
it is the only mode the command has:

```sh
go run github.com/mitstack-eu/block-kit/verify/blockverify@v0.4.0 --standalone .
```

The version is required because `go run` with `@` builds the command outside
your block's module, so your own `go.mod` cannot choose it. A later tag works
the same way. The run takes about a minute, mostly spent compiling and
running your tests. A passing block ends with a line like this, where
`kit v0.4.0` is the floor the suites held your `go.mod` to:

```text
VERDICT: PASS — 9 suite(s), kit v0.4.0, standalone mode
```

A failing suite prints its reason on its own line, such as the missing test or
the manifest key the parser refused. Add `--json` for the machine-readable
report the attestation binds to.

blockverify takes `--api-url` from kit v0.51.0 on. Run such a release with
`--api-url https://api.mitstack.dev` to compare the `type-snapshot.json` at
your block's root with the [type snapshot](manifest.md#the-type-snapshot) the
platform serves, as CI does. When they differ, refresh the file with the
platform's copy and commit it:

```sh
curl -fsS https://api.mitstack.dev/v1/resource-types/snapshots/latest -o type-snapshot.json
```

## Where CI runs it

Your block's CI calls the kit's reusable workflow,
`.github/workflows/publish-block.yml`, with `uses:` and the block's id.
`uses:` names the kit release you call by its tag, as the pinning paragraph
below explains:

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

This call, like every full example call in this guide, passes no
`credential-runs-on` input to name a runner for the jobs holding a credential.
It therefore needs the Actions variable `CREDENTIAL_RUNS_ON`, set on the
repository or its organisation to a JSON list such as `["ubuntu-latest"]`.
Without it the workflow's first job, `credential-runner`, stops the run. The
paragraphs on `runs-on` below explain both.

The `permissions` block grants the most the workflow's jobs may use, because
a called job gets no more than its caller grants. GitHub refuses to start the
workflow when one of its jobs asks for more, and names that job and the
permission. So grant all four lines, even when your block needs none of what
one of them opens.

A Go block's build, tests, scans, image push and signature come from the Go
template, `ci-go.yml`, which [ci-template.md](ci-template.md) describes. The
`go` job calls it at the release your `uses:` line names. The `publish` job and
two of the template's jobs, `push` and `sign`, ask for `packages: write`, so
they can push an image, its signature and its record to ghcr.io, GitHub's
container registry. A block that goes to Amazon's registry instead never uses
that grant. GitHub still counts the permissions of a job the run skips, so the
caller grants `packages: write` all the same.

The template's `build` and `image` jobs log in to ghcr.io before your code
runs, and out after it, with the job's own token and `packages: read`, so
they can only read. Your `Dockerfile` and your tests may therefore pull a
private ghcr.io package, such as an image your own repository publishes. A
package your own repository's workflow published can be read from the start,
and any other must grant your repository read access, as
[ci-template.md](ci-template.md#how-a-run-works) explains. The
`opentofu-conformance` job, which an OpenTofu-only block runs in place of the
Go template, logs in the same way before it builds the image.

The template installs the Go that your `go.mod` names on its `toolchain` line,
or else its `go` line, so the workflow takes no Go version of its own. GitHub
refuses to start a call that passes an input the called workflow does not
define, so drop a `go-version:` line from your call when you move to this
release.

`extra-images` is optional and names further images of a Go block, in the
template's form, such as
`'[{"name":"agent","dockerfile":"agent/Dockerfile","context":"agent"}]'`.
Each passes the same image gates as the block's own image, and none is ever
pushed. The run fails when the input is no JSON list, or when it repeats a
name or reuses the name of the block's own image.

`test-shards` is optional and splits a Go block's tests across that many of
the runners `runs-on` names. Set it, as `test-shards: 3`, when the tests run
into Go's ten-minute limit on one runner. The default is `1`, and an
OpenTofu-only block ignores it. One test always runs whole on one runner, so a
single test over the limit still fails. The template's guide explains the split
and how to choose the number, under
[Splitting slow tests across runners](ci-template.md#splitting-slow-tests-across-runners).

A `spec.reaches` entry that no test on any of the runners called fails the
`block / go / coverage` check, when your tests run through
[`kittest.RunRecordingEgress`](testing.md#recording-the-hosts-your-tests-call).
Name the same block-kit release in `go.mod` as in `uses:`, since the first
writes each runner's report and the second judges the reports.

With one runner and a calling job named `block`, the check that builds and
tests your block is `block / go / build and test`. With three it becomes
`block / go / build and test 1` to `block / go / build and test 3`. The
`secrets` check passes only when every Go check passed, so it fails when any of
them fails, and nothing is published then. A branch rule that names
`block / conformance`, `block / secrets` and `block / scripts` therefore needs
no change when you change the number.

`ecr-repository` names the repository in Amazon Elastic Container Registry
(ECR), AWS's image registry, that receives the image. To release to GitHub's
own registry, name `ghcr-repository` in its place, as
[Releasing to GitHub's registry](#releasing-to-githubs-registry) explains. A Go
block then needs no AWS role.
`kit-ref` names the block-kit tag the workflow builds blockverify and `blockprov` from. The scans
and image gates come from the release your `uses:` line names, so name the
same release in `uses:` and in `kit-ref`.

Pin `uses:` to that block-kit release's tag, from
https://github.com/mitstack-eu/block-kit/tags, not to your block's own tag.
The platform records a block's release
only when publish-block.yml ran at a release tag, so a call pinned by commit
SHA fails at its publish step. The template's zizmor scan checks every
`uses:` line in your repository's workflows. It accepts a call to block-kit
at a release tag of the form `v<major>.<minor>.<patch>`, because a rule on the
kit's repository stops anyone moving or deleting one. It fails a call to
block-kit at a branch or at a tag such as `v1.2.3-rc1`, and a call to any other
repository at anything but a full commit SHA.

For a block that goes to ECR, a mitstack maintainer creates the ECR repository
and a publish role in the platform
repository, mitstack-eu/mitstack, in `deploy/tofu/operators.tf` and
`deploy/tofu/block_publish.tf`. The maintainer then sets the
`AWS_BLOCK_PUBLISH_ROLE_ARN` variable on your repository to the role's ARN,
Amazon's identifier for it.

`runs-on` names the runner of every job that holds no credential, apart from
the `credential-runner` job described below, as a JSON
list of runner labels. It is required and has no default, so each caller
chooses its runner. The example runs those jobs on `ubuntu-latest`, GitHub's
hosted runner, which is free for a public repository. Set the repository
variable `MITSTACK_CI_RUNS_ON` to such a list, as `["self-hosted", "linux"]`,
to move them onto your own runners.

The jobs that hold a credential never run on `runs-on`. Those jobs are
`base-image`, `delivery`, `platform-verdict`, `attest`, `publish` and the
template's `source`, `push` and `sign`. Each one reads a secret, such as the
platform token or the board token, or is granted a write, such as the identity
token that signs a release. A runner pool shared with other repositories runs
their jobs beside yours, so these jobs run where the variable
`CREDENTIAL_RUNS_ON` points, in the same JSON form. You set it yourself, on
your repository, or once on your organisation for all its repositories if you
administer it. Set it to `["ubuntu-latest"]` to run them on GitHub's hosted
runner.

`credential-runs-on` is optional and names, in the same form, a runner for
those jobs in place of the variable. The workflow's first job,
`credential-runner`, runs the kit's `scripts/credential-runner.sh`, holding no
secret and no write, and every job holding a credential waits for it. That job
runs on the runner the variable names, or on `ubuntu-latest` where the variable
is unset. It never runs on a runner an input names, because a call could
otherwise have the runner it asks for judge itself.

When the variable holds `null` or a value that is not JSON, GitHub cannot place
the `credential-runner` job. The run then fails and no job holding a credential
starts, though a check that does not wait for that job still runs. When the
variable holds the empty list `[]`, GitHub may place `credential-runner` on any
self-hosted runner open to your repository. When the variable names a label no
runner has, `credential-runner` waits for one and those jobs wait with it,
whatever runner your call names.

The `credential-runner` job judges the input where you pass one, and else the
variable, and fails the run before any job holding a credential starts in four
cases:

- Neither the input nor the variable is set.
- The value it judges is not JSON.
- The value names no runner, such as `null`, `[]` or a label holding a space,
  as in `["a b"]`.
- The value is neither a hosted label nor equal to the variable's value.

A hosted label is `ubuntu-latest`, or `ubuntu-` followed by a version of two
digits, a dot and two digits, such as `ubuntu-24.04`. It passes as a JSON
string, such as `"ubuntu-latest"`, or as a list holding that one label, such
as `["ubuntu-latest"]`. A list of two labels is no hosted label, even when both
are hosted. Equal means the same JSON, with spacing and the order of an
object's keys aside, but a list's order counts, so `["a", "b"]` does not equal
`["b", "a"]`. Any other label, such as `["ubuntu-24.04-arm"]`, passes only when
the variable holds the same value.

So a call can send these jobs to a runner GitHub hosts, or to the runner named
in the variable by whoever administers the repository or organisation, and
nowhere else.

```yaml
    with:
      runs-on: '["self-hosted", "linux"]'
      credential-runs-on: '["ubuntu-latest"]'
```

Both `ecr-repository` and `ghcr-repository` are optional, and the `publish` job
runs only when you name one of them. Leave both out to publish no image, as for
a block repository the mitstack console or MCP server created in your own
GitHub organisation. The workflow then runs every check below, and the
attestation [`post-attestation`](#asking-the-platform-from-the-shared-workflow)
turns on, and publishes nothing. On a push to your default branch its
`no-registry` job runs in place of `publish` and writes this line to the run's
summary:

```text
No image registry was named in the ghcr-repository or ecr-repository input, so nothing was published.
```

A block you release to either registry can go to a second one as well, as
[Publishing to a Harbor registry too](#publishing-to-a-harbor-registry-too)
explains.

The `conformance` job of `publish-block.yml` runs on every event your CI
calls it for. It runs your tests and `blockverify --standalone`, which judges
your block's directory on its own, and on a pull request it also runs
`commentcheck`, which judges the comments the change adds, as [Maintaining
the kit](maintainers.md#judging-the-comments-in-a-pull-request) explains. On
a pull request it then runs `checkpolls`, which fails a change that adds a
fixed sleep or a polling interval. It passes a `time.Sleep` that can run on the
test clock of Go's `testing/synctest`, and names it for the reviewer. To wait on
provider work, your `EnsureResources` starts it and returns, the subscribe
answers `pending:true`, and the engine asks again later. Other code calls the waiter that the client of
the system it waits on provides, a function that returns once that system
reports the work done, as [Judging the waits a pull request
adds](maintainers.md#judging-the-waits-a-pull-request-adds) explains. When
your block holds alert rule tests under `testdata/rules/`, the job also runs
them on every event, as [How a block's alert rules are
tested](#how-a-blocks-alert-rules-are-tested) explains. On every event it also
runs `checkimports`, which fails a block that imports the platform's core
module or another block's module, as [How a block's imports are
judged](#how-a-blocks-imports-are-judged) explains.

A red verdict stops the `publish` job, so no image ships without a pass. On a
push to your default branch, a Go block's image is pushed by the template's
`push` job, tagged with the commit, once every gate and every block-only check
passed, and the template's `sign` job signs it right after. That happens on
every such push that passes, so each one leaves an image tagged with its
commit in the registry you name. The `publish` job gives that image the
version tag once its signature verifies as the template's. An OpenTofu-only
block's `opentofu-conformance` job builds the image, judges it with the
template's image gates and hands it to `publish` with `manifest.yaml` and its
verdict, and `publish` pushes it. Either way, `publish` then runs `blockprov`,
which builds a provenance record naming your repository, commit and CI run,
signs it with the run's GitHub Actions identity token and pushes it beside the
image.

No job that holds an identity token runs your block's code. GitHub issues one
only to a job that holds the `id-token` permission, and the jobs that hold it,
in `publish-block.yml` and in the template, never build, test or run your
code. The `publish` job checks out nothing of yours and never builds or runs
the image. It reads the files the conformance job handed it as data, with the
kit's own tools. A record's signature therefore says that the kit's steps
wrote the record, and a test of yours that asks GitHub for a token gets none.

Once the image and its record are pushed, the `publish` job cuts your block's
release tag, `v` and the `spec.version` of `manifest.yaml`, such as `v1.2.0`,
at the commit it built. A tag never moves. So before it gives the image a
version tag or pushes a record, the job fails when that tag already names
another commit, and tells you to raise `spec.version`. A later push that keeps
the version, such as a change to a README, finds the image and its record
published, adds no version tag and cuts no release tag. A Go block's run still
pushes and signs its image under the commit tag.

When a run pushes the image and then fails before its record is pushed,
re-run only that run's failed jobs, within one day. The `publish` job
completes a missing record only with the image that was handed to the attempt
that pushed, and the run keeps that hand-over for one day. A rerun of every job
builds the image again, and the `publish` job refuses to complete the record
with that build, because the record signs the verdict of the image already
published. After that day, raise `spec.version` and release again.

A block can keep its source repository private and still show each release
in public. Its public release repository is a second GitHub repository that
holds one commit for each release of the block and nothing else. A publisher is a workflow in your block's repository
that copies each release tag to that public release repository. You write a
publisher only when your block has a public release repository, and a block
holding none skips this step.

The job pushes the tag with the run's own `GITHUB_TOKEN`, and GitHub starts no
workflow run for a push made with that token, so the tag alone never starts
the publisher. The job therefore starts your block's
`.github/workflows/release-publisher.yml` at the tag itself, when your
repository holds that file. It passes the tag as the input `tag`. So the
publisher declares a `workflow_dispatch` trigger, GitHub's trigger for starting
a workflow by an API call, with a `tag` input. `publisher-workflow` is an
optional input of `publish-block.yml` that names a different file, and it
defaults to `release-publisher.yml`.

The job pushes the tag with `contents: write`, starts the publisher with
`actions: write` and signs the record with `id-token: write`. A called
workflow gets no more than its caller grants, so the job of yours that calls
`publish-block.yml`, `block` in the examples, grants all four lines, these
three and the `packages: write` that `publish` and the template's jobs ask for.

Two more jobs run on every event your CI calls the workflow for, and
`publish` waits for both. The `secrets` job passes exactly where every scan of
the template passed. A Go block's scans run in the template's call, and an
OpenTofu-only block's in the `security` job, which calls the template's
`security.yml` alone. Among them, gitleaks reads the commits a pull request,
merge queue entry or push to the default branch brings, and on any other run
every commit since the head left the default branch. It names the commit that
added a secret. [ci-template.md](ci-template.md)
lists every scanner and what stops it.

The `scripts` job runs `scripts/check-runtime-downloads.sh`, which fails when
a file your repository tracks names a GitHub `releases/download` URL, and names
each such file and line. A tool fetched from a release page while your block
runs fails whenever GitHub does, so copy it from an image by digest with
[`helpers/tools`](helpers.md#copying-a-tool-out-of-an-image-by-digest)
instead. Test files, which are those named `*_test.*`, `test_*.py` or
`*.tftest.hcl`, any `testdata/` directory and your repository's own top-level
`.github/` are left out, since none of them ships. A `.github/` directory
deeper in the tree is checked, because a block commits what it holds into
another repository. A build-time download in your block's own `Dockerfile` is
checked too, so fetch it from an image there as well. The check keeps no
allow list, so a line that only mentions such a URL, as a README might, is
reworded or moved into `testdata/`. The same job runs
`scripts/lint-scripts.sh`, which runs the shell-script linter shellcheck
0.11.0 over every shell script your repository tracks. Both scripts come from
the kit at `kit-ref`. `lint-scripts.sh` pins shellcheck's sha256 in the script
and refuses to run a download whose sha256 differs.

To run either on your own checkout, clone the kit beside your block at the
tag your `kit-ref` names, shown as `<tag>`, and run it from your block's
directory:

```sh
git clone --branch <tag> https://github.com/mitstack-eu/block-kit ../block-kit
bash ../block-kit/scripts/lint-scripts.sh .
bash ../block-kit/scripts/check-runtime-downloads.sh .
```

With the calling job named `block`, as above, the checks to require in your
repository's branch protection for `main` are `block / credential-runner`,
`block / conformance`, `block / secrets` and `block / scripts`. Require the
`credential-runner` check too: when it fails, every job holding a credential
is skipped, and GitHub reads a skipped required check as passed.

A fifth check, `block / delivery`, runs on a pull request only when your
organisation or repository defines the Actions variable `TRACKER_BASE_URL`,
the address of a Plain board. It fails a pull request whose code lands before
its tests, or whose title or commits name a board key that is not
`In Progress` or `Pull Request`. It reads the board with the
`TRACKER_API_TOKEN` secret, so pass it with `secrets: inherit` or by name.
GitHub passes no such secret to a pull request that Dependabot opens, and
`pr-delivery` asks the board nothing for the GitHub Apps its README lists by
login, so their pull requests need no token. With no board variable the job
reports as skipped and reads nothing. The command
behind it is `pr-delivery`, and the
[plain-delivery README](https://github.com/mitstack-eu/plain-delivery#how-the-delivery-check-judges-a-pull-request)
says how it sorts each changed file into test, code or other.

When the platform creates a block's repository from its templates, which it
calls scaffolding, the repository also carries
`.github/workflows/block-verify.yml` and a token sealed to the block as the
repository secret `MITSTACK_API_TOKEN`. The token opens three routes, each for
that block alone: its manifest, its attestations and the dry-run apply. On
each push to `main` that workflow does three things with the token:

1. It fetches the platform's copy of the manifest from
   `GET https://api.mitstack.dev/v1/blocks/{id}/manifest` and writes it over
   `manifest.yaml`.
2. It runs `blockverify --standalone --json .` into `report.json`.
3. It posts the report to `POST https://api.mitstack.dev/v1/blocks/{id}/attestations`,
   and the platform signs a passing report as the block's attestation.

### Releasing to GitHub's registry

A block can release to ghcr.io, the registry GitHub gives every repository.
Name the package in `ghcr-repository`, as your GitHub organisation or user, a
slash, and the image's name, all in lower case and with no `ghcr.io/` before
it:

```yaml
    with:
      block-id: billing-db
      ghcr-repository: shop/billing-db
```

No key is stored. The run logs in with the token GitHub gives each job, which
ends with the job and can write only packages of your repository's own
organisation or user. The first release creates the package. The version, the
commit tag, the signature and the provenance record, called the build record
below, all go to that one package, under the same tags as in ECR.

A Go block needs no AWS role for this. An OpenTofu-only block still needs the
role in `AWS_BLOCK_VERIFY_ROLE_ARN`, since its `base-image` job reads the
operator image its `Dockerfile` names from ECR.
[Checks for an OpenTofu-only block](#checks-for-an-opentofu-only-block)
describes that role. No block that names `ghcr-repository` needs the role in
`AWS_BLOCK_PUBLISH_ROLE_ARN`.

A block that has released to ECR raises `spec.version` in the pull request
that moves it. The package on GitHub does not hold the old version, and its
release tag names an earlier commit, so a push to `main` that keeps the version
fails.

| What went wrong | What the run does, and what to do |
|---|---|
| The call names both `ghcr-repository` and `ecr-repository` | It fails before anything is pushed. Name one of them |
| The package belongs to another organisation or user, or is not written as `<owner>/<name>` | It fails before anything is pushed. Correct the input |
| Anyone can read the package while your repository is not public | It fails and cuts no release tag. GitHub never makes a public package private again, so delete the package or choose a new name. Treat any image already pushed there as published |
| The package already holds this version with another image | It fails and leaves the version as it is. Raise `spec.version` |
| An earlier version has the very same image, so its build record is already there | It fails and keeps the earlier record. The new version's tag may already be in the package, and it has no record of its own. Release a new version whose image differs |

GitHub makes a package private when a private repository's workflow publishes
it first. The run checks the package before it pushes your image and again
after. A public repository's package may be public, so a run there makes no
such check.

ECR refuses to move a version to another image, and GitHub's registry does not.
So the run reads the version in the package right before it writes it, and two
runs that release the same version take turns. When a third run with that
version starts, GitHub cancels the one that waits, and the newest run releases
the version if the first did not. A run that releases another version never
waits for them.

Your own repository's workflow can read the package from the start. A workflow
of another repository, such as the one that deploys your block, is refused
until you admit that repository. GitHub offers no way to do this from a
workflow, so do it by hand, once for each package, after its first release:

1. Open the package on GitHub and choose "Package settings".
2. Under "Manage Actions access", choose "Add Repository" and pick the
   repository whose workflow reads the package.
3. Leave its role at "Read".

That workflow then reads the package with its own job token and
`packages: read`.

### Publishing to a Harbor registry too

A block you release to ECR or to GitHub's registry can also publish each
version to a Harbor registry. The rest of this section calls the first of the
two the release registry. Name the Harbor registry in three inputs, which you
pass together. A run given only some of them fails before it publishes a
version, and so does one that names them and no release registry. A call that
names none of them publishes to the release registry alone.

Before your first run, whoever runs the Harbor registry must admit your
repository to it and tell you the Harbor project it may push to. Until then
every run that names the registry fails at the login. The registry was created
by a subscription, an order placed on mitstack. That subscription's outputs
hold two of the values below, and the same person can read them for you.

| Input | Where its value comes from | Example |
|---|---|---|
| `harbor-registry` | The `registryHost` output of the registry's subscription, as `host` or `host:port` | `registry.example.com` |
| `harbor-repository` | The Harbor project your repository may push to, a slash, and the image's name | `shop/billing-db` |
| `harbor-login-address` | The `loginAddress` output of the same subscription, the address of the OpenBao secret store that logs a run in | `https://openbao.example.com` |

```yaml
    with:
      ghcr-repository: shop/billing-db
      harbor-registry: registry.example.com
      harbor-repository: shop/billing-db
      harbor-login-address: https://openbao.example.com
```

No registry key is stored in GitHub. The `publish` job logs in with the run's
own identity and logs out when it ends, also after a failure or a cancelled
run, as [Logging a run in to a registry](registry-login.md) explains. Your call
grants nothing more than before, since `publish` already needs
`id-token: write` to sign the build record.

Both registries hold a version under one digest, the hash that names an image's
exact content. The job copies the released image to the tag `v<version>` in
Harbor, reads back the digest Harbor reports, and fails when the two differ.
The signed build record, the release tag and the post to the platform all come
after that check. A version you released before you named the Harbor registry
is copied too, when a push to `main` still carries that version.

A cluster that runs your block may still start an older version, one a
subscription uses, and pull its image from Harbor. Name each such image in
`harbor-earlier-images`, by its digest and in the registry that holds it now.
Separate them with new lines or spaces:

```yaml
      harbor-earlier-images: |
        ghcr.io/shop/old/billing-db@sha256:1f0c2d4be7a95c3380d6f1b2a49e8c7750b3d2e6f18a4c9b7d05e3f6a2c81b94
        ghcr.io/shop/old/billing-db@sha256:8a37e5d0c4b19f62a7d8e3510fbc26497e0d1a5b3c8f42e6907bd5a1c3e4f208
```

Every push to `main` then copies each one that `harbor-repository` lacks, even
when your version is already released. The copies come after the release and
its post to the platform. A copy gets the tag `sha256-<hex>`, the
digest in a form a tag allows, because Harbor can remove an image that no tag
names. The older image keeps its build record where it is. Only the image is
copied, as for a new version.

The job reads the images with the logins it already has, for your release
registry and for Harbor. For a private package on GitHub's registry, name
`ghcr-repository` and give your repository "Read" on that package, by the steps
that end [Releasing to GitHub's registry](#releasing-to-githubs-registry). A
call that names `ecr-repository` has no login there, so from GitHub's registry
it can copy public packages alone.

Two OpenBao words recur below. A role is the named set of rules that admits
your repository, and its name ends in the repository's numeric id. A lease is
the time a login lives before OpenBao ends it. Whoever runs the registry sets
its length. The lease starts before the release registry gets the version, so it
must last through that step and the copy together, and then through any earlier
images.

| What went wrong | What the run leaves, and what to do |
|---|---|
| Harbor's OpenBao does not admit your repository | The run fails with `refused the login of role github-<id>`, and neither registry gets the version. Ask whoever runs the registry to admit the repository, then re-run the failed jobs |
| An image in `harbor-earlier-images` is not named by its digest | The run fails before it publishes or copies anything. Correct the input |
| An earlier image could not be copied | The version is released, and the step names each copy that failed after trying them all. When it says your repository needs Read on a package, check the digest and give that access. Then re-run the failed jobs, which skip what Harbor already holds |
| The earlier images took over ten minutes together, or the lease ended first | The version is released, and some earlier images are missing. Re-run the failed jobs, which log in anew and copy only those |
| The version did not reach the release registry | Nothing was copied to Harbor. Fix what the step names, then re-run the failed jobs |
| The copy to Harbor failed, took over ten minutes or was cancelled | The release registry holds the version. A new version has no build record and no release tag yet, while one you had already released still has both. Re-run only the failed jobs, which find the version there and copy it |
| Only the logout failed | The release is complete, and the login lives until its lease ends |
| The login's lease ended before the copy did | The copy fails as above. Re-run only the failed jobs. That run logs in anew and finds the version released, so the lease has only the copy to cover. If the copy alone takes longer, make the image smaller and release a new version |
| `harbor-repository` names a project your repository may not push to | The copy fails as above, and a rerun repeats the same input. Correct the input on `main`. The push that brings the correction to `main` also copies the version `manifest.yaml` carries, if you had already released it. For a version with no build record yet, release a new version |
| Harbor's tag already names another digest | The tag is not moved. Release a new version |

A rerun of the failed jobs reads files the first run handed to the `publish`
job, which GitHub keeps for one day. After that day a rerun fails. The next push
to `main` that carries the same version then does the work, if the release
registry does not hold that version yet or you had already released it. A
version it holds without a build record needs a new version instead.

### Running chosen Go tests on a branch of your block

You can run chosen Go tests of your block on your CI's runner without starting
any other check. Dispatch your CI workflow on a branch whose name starts with
`test-run/`. The shared workflow then runs one job, `test-run`, and skips every
other one, so none of its jobs that holds a credential starts and it publishes
nothing. A job your own CI workflow holds beside the call is yours to skip:
give it the condition `${{ !startsWith(github.ref, 'refs/heads/test-run/') }}`.

The job runs on `runs-on` and takes Go from your `go.mod`. It reads the
arguments of `go test` from the last commit's `Go-Test-Args:` trailer, a line in
the last paragraph of the commit message. Keep prose out of that paragraph,
since git may then read no trailer in it.

1. Let a dispatch of your CI workflow name the runner:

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
   A push or a pull request sets no such input, so it keeps your usual runner.
   Merge this to your default branch first, since GitHub offers a dispatch only
   for a workflow that has the trigger there.
2. Commit the code to test with the trailer, and push it to a branch of its own:

   ```sh
   git switch -c test-run/plan
   git commit --allow-empty -m "Test the plan" -m "Go-Test-Args: ./internal/plan/ -run TestPlan -count=1"
   git push origin test-run/plan
   ```
3. Dispatch the workflow on that branch:

   ```sh
   gh workflow run ci.yml --ref test-run/plan -f runs-on='["ubuntu-latest"]'
   ```

The job's log shows the command it runs, here
`go test ./internal/plan/ -run TestPlan -count=1`. The arguments may hold
letters, digits, spaces and the characters `_ . / = , ^ $ | -`. Any other
character, such as `;`, `&` or a quote, fails the job before a test runs, and so
does a commit with no trailer. The job splits the arguments at spaces and hands
them to `go test` as they stand, so `-run TestPlan|TestApply` needs no quotes.

Give the test run a commit of its own, as `--allow-empty` does above. GitHub
reports the skipped jobs on the tested commit, and it reads a skipped required
check as passed, so a test run of a pull request's own commit could hide a check
that failed or has yet to run. Delete the branch once you have read the result.

### How a block's imports are judged

A block builds on a kit and never on the platform's code or on another
module's code. It reaches mitstack over the platform's HTTP API. It reads
another block's outcome from the outputs of a requirement its manifest
declares, and code two blocks share belongs in a kit such as this one.
`checkimports` holds every Go file of your module and of each module nested in
its tree to that rule, tests included, and fails on either of these imports:

| Import | Why it is refused |
|---|---|
| A package of `github.com/mitstack/api`, the module path the platform's core declares in its `go.mod` | A block that compiles against the core breaks whenever the core changes |
| A package of a module whose own `manifest.yaml` says `type: block` or `type: capability` | A block that compiles against another block or a capability depends on that module's code instead of on its declared outputs |

A capability is a module that connects an org to a vendor, such as Sendcloud,
as [The sections of a capability manifest](manifest.md#the-sections-of-a-capability-manifest)
describes. The check exits 0 when no import is refused and 1 when one is. It
exits 2 when it cannot judge the module, for the reasons the next two
paragraphs give.

The check reads a module's type from the top-level `type` key of the
`manifest.yaml` at its root. It reads past a byte-order mark, the invisible
character some editors write at the start of a file, and past quotes and a
trailing comment. That line places a repository in its layer, so no list of
blocks is kept anywhere. A module with no `manifest.yaml`, such as a kit, is
neither a block nor a capability. The check exits 2 when that line holds no
plain value it can read, such as a list, an anchor or a value on the next
line, and names the line, so an unusual spelling never lets a block's import
through.

The check runs `go list` over each module's packages and their tests, and
`go list` downloads any dependency it lacks. It exits 2 when `go list` fails,
cannot load a package or one of its tests, or cannot find an import's module.
A test that closes an import cycle is one such failure, and requiring the
missing module in your `go.mod` fixes the last one. The check skips the
directories the `go` command skips: `testdata`, `vendor`, and any whose name
starts with `.` or `_`.

A file your default build leaves out, such as one behind a `//go:build
integration` line, is still checked against the core module. Its other imports
are checked against a block's module only when `go list` loaded that package
for some other file. When any import was checked against the core alone, the
line a passing run prints says how many, as in this one:

```text
checkimports: judged 2 imports in 2 files of example.com/app, and none reaches the core module or a block's module; 1 import in files the default build leaves out could only be checked against the core module, since go list loaded no package for it
```

The `conformance` job checks the kit out inside your block's tree to build
its tools, then moves it out before this check runs, so the kit is never
judged as part of your block.

A refused import names its file and line, the module it belongs to and the
fix, as in this line for a block importing the core:

```text
main.go:7: imports github.com/mitstack/api/contract, a package of the core module github.com/mitstack/api. A kit or an operator never builds on the core: delete the import and reach mitstack over its HTTP API.
```

Run it from your block's directory before you push, with `<tag>` replaced by
the tag your CI's `kit-ref` names, so you run the release CI runs:

```sh
go run github.com/mitstack-eu/block-kit/cmd/checkimports@<tag> .
```

### How a block's alert rules are tested

A block that writes alert rules to a provider, as the Scaleway Cockpit block
does, keeps each rule group in its own file under `rules/<kind>/`, such as
`rules/metrics/disk.yaml`. The file holds one bare group, the body a
Prometheus-style ruler takes. The block proves its rules with promtool,
Prometheus's own rule checker, whose test files feed a group made-up samples
and name the alerts that must fire at given times. Those test files sit under
`testdata/rules/`, so the block neither embeds nor ships them.

The `conformance` job runs `scripts/run-rule-tests.sh` on every event. The
script fetches promtool 3.16.0 from the Prometheus release into the user's
cache, refuses a binary whose sha256 differs from the one pinned in the
script, and runs every `*.yaml` test file under `testdata/rules/`. promtool
reads only a file that lists its groups, so the script copies each group to
`<kind>/<file>` in a scratch directory under `groups:`, its lines indented and
otherwise unchanged. A test file therefore names its group as
`metrics/disk.yaml`:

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

A failing test fails `block / conformance`, and promtool's output names the
test group, the alert and the time. The step also fails when a test's
`rule_files` names a file the block does not hold, which promtool alone only
warns of. It fails, too, when `testdata/rules/` holds no `*.yaml` test file,
or a file other than a `*.yaml` file at its top, such as a `.yml` file or one
in a folder below, since promtool would skip that file. A block with no
`testdata/rules/` passes the step without fetching promtool. The
`opentofu-conformance` job of an OpenTofu-only block runs the same step. To
run the tests on your own checkout, with the kit cloned beside your block as
above, run this from your block's directory:

```sh
bash ../block-kit/scripts/run-rule-tests.sh .
```

### How the image gates judge the image

Every event judges your block's image with the Go template's image gates,
`scripts/image-gates.sh` at the release your `uses:` line names, before
anything is pushed. Trivy scans the image once for vulnerabilities, licences
and secrets, and the gates write its SBOM, the list of every package in the
image. A finding that the template's stop rule names stops the run, as
[What stops a run](ci-template.md#what-stops-a-run) lists. The workflow sets
`refuse-fixable-exceptions`, so an entry in your `security/exceptions.yaml` for
a vulnerability is refused once a released version fixes it. Fix such a
finding in your block by moving to that release.

A Go block's image is built and judged in the template's `image` job, so a
pull request fails on a finding before it merges. On a push to your default
branch the template pushes the image, tagged with its commit, only once every
gate and every check of this workflow passed, and it signs the digest. The
`publish` job then gives that digest the version tag `v<version>`, once the
signature verifies as the template's at the release your `uses:` line names.
Each push to your default branch pushes and signs an image tagged with its
commit, even when its version is already published. Such an image takes no
version tag.

An OpenTofu-only block's image is built in `opentofu-conformance`, which runs
the same script on it and keeps its findings and SBOM in the run's
`block-image-findings` artifact. The `publish` job pushes that very image.

A finding in an OpenTofu provider's binary, the plugin OpenTofu downloads to
call a cloud's API, stops the run like any other. The block passes again once
the provider ships a release built on the fixed module and the block moves to
that release. Until then you can compile the release yourself on the fixed
module or a newer Go, as
[Building an OpenTofu provider from its source](provider-build.md) shows.

### Checks for an OpenTofu-only block

An OpenTofu-only block has no Go code of its own. It is an OpenTofu module, a
directory of `.tf` files that OpenTofu, the open-source infrastructure tool,
plans and applies. Its operator is opentofu-operator, a Go program built on
this kit that runs the module for each lifecycle call. The block's
`Dockerfile` builds on opentofu-operator's image, pinned by digest, and copies
the module to `/module`. Your CI sets `opentofu-only: true`:

```yaml
jobs:
  block:
    permissions:
      contents: write
      actions: write
      id-token: write
      packages: write
    uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@<tag>
    with:
      block-id: opentofu-s3-bucket
      ecr-repository: mitstack-opentofu-s3-bucket
      kit-ref: <tag>
      runs-on: ${{ vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}
      opentofu-only: true
```

The workflow assumes two AWS roles, which two variables on your block's GitHub
repository name by their ARN, Amazon's identifier for a role. A block that
names `ghcr-repository` in place of `ecr-repository` needs only the first,
`AWS_BLOCK_VERIFY_ROLE_ARN`, on its pushes to `main` too. The platform
repository, mitstack-eu/mitstack, creates both roles in
`deploy/tofu/block_publish.tf` for each block that file lists in
`block_base_images`. A mitstack maintainer adds your block there and sets the
two variables.

| Variable | What its role may do | Which runs may assume it |
|---|---|---|
| `AWS_BLOCK_VERIFY_ROLE_ARN` | Pull the operator image, and nothing else | Your pull requests and pushes to `main` |
| `AWS_BLOCK_PUBLISH_ROLE_ARN` | Push your block's image, and pull the operator image | Pushes to `main` |

The `opentofu-conformance` job runs in place of the Go `conformance` job and
reports under the same check name, so `block / conformance` stays the check
your `main` requires. It first runs blockverify, built from the kit at
`kit-ref`, over your block's tree with `--opentofu-only`. On a pull request it
passes the base branch's manifest and the changed files as the Go job does, so
the `manifest` suite holds `spec.version` to the same rule. A pull request
that changes `main.tf` and keeps the base branch's version fails, naming
`main.tf`. On a pull request it also runs `checkpolls`, as the Go job does.
So a `sleep` the change adds fails there too, whether in a script or in a
shell command a `.tf` file holds, such as the `command` of a `local-exec`
provisioner. [Judging the waits a pull request
adds](maintainers.md#judging-the-waits-a-pull-request-adds) lists every form
the check judges.

With `--opentofu-only`, each suite answers as this table shows:

| Suite | What it judges for an OpenTofu-only block |
|---|---|
| `trust-plumbing` | `manifest.yaml` exists and declares `contract: kit/v1`, a `.tf` or `.tofu` file sits at the root, and no `go.mod` or `.go` file sits anywhere in the tree, a Go test file included. These replace the Go rules on `go.mod`, the kit floor and the `handler` import. A block with Go code of its own runs without the flag |
| `contract`, `secret-safety`, `guarded-client`, `teardown`, `resources`, `replacement` | `skipped`, since each judges a Go operator and the block's operator is opentofu-operator |
| `deliverable`, `manifest` | The same as for any block |

To run it on your machine, add the flag to the command in [What blockverify
judges](#what-blockverify-judges):

```sh
go run github.com/mitstack-eu/block-kit/verify/blockverify@<tag> --standalone --opentofu-only .
```

The operator image is private, and the verify role that pulls it takes
GitHub's identity token. A job of its own, `base image`, therefore pulls the
operator image your `Dockerfile` names and hands it to the conformance job as
a file. That job runs none of your block's code: it reads the `Dockerfile` as
text through GitHub's API. Write the operator image's name there in full,
with its tag or digest and no variable inside it, or the job fails naming it.

The conformance job builds your block's image once on the image it was handed
and runs three checks inside it. It then runs the image gates on that image,
as [How the image gates judge the image](#how-the-image-gates-judge-the-image)
describes. The three checks are these:

| Check | What it runs |
|---|---|
| `tofu fmt -check` | `tofu fmt -check -diff -recursive /module`, which fails on a file OpenTofu would reformat and prints the change |
| `tofu test` | `opentofu-operator mark-secret-outputs`, then `tofu init` with no backend, the place OpenTofu keeps state, which a test run does not need, then `tofu test` over the module's `.tftest.hcl` files, OpenTofu's own test files. The paragraphs below explain the first command |
| `block-verify` | The test binary the operator image carries, which runs the kit's guards over the module. Its `TestDeclaredResources` fails, for example, when `manifest.yaml` declares a resource that `resources.json` does not map to the module |

Here the module is your block's OpenTofu code, which the image holds at
`/module`. `opentofu-operator` is the operator's own program, which the image
carries. Its `mark-secret-outputs` command reads two files at your block
repository's root.

- You write `resources.json`, which maps each declared resource's outputs to
  module outputs. The example below shows its format, and the section "How each
  output maps to a declared resource" of opentofu-operator's
  [`docs/inject-a-module.md`](https://github.com/mitstack-eu/opentofu-operator/blob/main/docs/inject-a-module.md)
  describes every field.
- `type-snapshot.json` is the platform's copy of the catalogue's types, and a
  type marks an output `"secret": true` there. You fetch it with a personal
  token from the console's API Tokens page, as the section "How to fetch the
  type snapshot" of that doc explains:

```bash
curl -sSf https://api.mitstack.dev/v1/resource-types/snapshots/latest \
  -H "Authorization: Bearer $MITSTACK_TOKEN" -o type-snapshot.json
```

This `resources.json` is for a block that keeps backups on Scaleway. Its
manifest declares the bucket OpenTofu's state lives in, and a backup bucket of
the type `scaleway.backup-bucket`:

```json
{
  "resources": [
    { "name": "tofu-state", "backend": true },
    { "name": "backup-bucket", "output": "bucket_name", "identity": "bucket",
      "outputs": {
        "bucket": "bucket_name", "bucketRegion": "bucket_region",
        "bucketEndpoint": "bucket_endpoint",
        "accessKey": "access_key", "secretKey": "secret_key" } }
  ]
}
```

The `resources` list has one entry for each resource your `manifest.yaml`
declares, under the same `name`.

| Field | What it holds |
|---|---|
| `output` | The module output whose value identifies the resource |
| `identity` | The name that value is recorded under. When the type has an `observeSpec` in `type-snapshot.json`, use its `find.identity`. Left out, it is the output's name |
| `outputs` | The outputs of the resource's type, each with the module output that carries its value. Map at least every output the type marks `"required": true` |
| `backend` | `true` on the bucket that holds OpenTofu's state. The operator creates that bucket itself, so its entry names no output |

The command then writes `zz_outputs_override.tf.json` into the module. For
example, when `resources.json` maps a resource's `accessKey` to the module
output `access_key` and the type marks `accessKey` secret, the file marks
`access_key` sensitive to OpenTofu. The operator writes the same file before
each of its own runs, so your tests read each output as production does, and
a test can assert `issensitive(output.access_key)`.

The command fails, and the `tofu test` check with it, when an `output` block
your mapping names holds `sensitive = true`. The message names the file and
the output. Delete that line, since the override sets it.

The command needs opentofu-operator 0.5.9 or later. An older one does not
know it and stops, so the check fails. Your `Dockerfile` already names the
operator image by digest, and that digest is the one you replace. A push to
`main` in mitstack-eu/opentofu-operator that raises its version tags the image
`v` plus that version, such as `v0.5.9`. The last line of its step "Push the
operator image to ECR" reads
`pushed: <registry host>/mitstack-opentofu-operator@sha256:<digest>`. Take the
digest from the run that pushed 0.5.9 or a later version.

The registry host stays the one your `Dockerfile` already names. In a new
block, write it as `<account>.dkr.ecr.eu-central-1.amazonaws.com`, where
`<account>` is the 12-digit number in your repository's
`AWS_BLOCK_VERIFY_ROLE_ARN` variable. The operator image is published in that
region alone, so leave the `aws-region` input of `publish-block.yml` at its
default, which is the same region.

block-verify judges an OpenTofu-only block's module as blockverify's Go
operator suites judge a Go block's code. It comes from the operator image,
while blockverify comes from the kit at `kit-ref`.

On a push to your default branch, the `publish` job pushes the image the
conformance job built and judged. It hands the
output block-verify printed in that image to `blockprov build --block-verify`.
The provenance record's `conformance` then carries block-verify's verdict and
the sha256 of its output. Its `suiteVersion`, the field naming the checks that
judged the block, reads `block-verify@<kit version>`. The record's kit version
is the block-kit version the operator binary in the image was built with,
because the block has no `go.mod` to read it from.

Because block-verify and the operator binary both come from your block's
image, the record trusts what that image carries. A `Dockerfile` that builds
on another image, or replaces `/usr/local/bin/block-verify`, changes the
verdict and the kit version the record carries. So review a change to the
`Dockerfile` as you would a change to the checks themselves.

### Asking the platform from the shared workflow

The reusable workflow runs the same calls itself when your caller sets two
inputs and passes the secret:

```yaml
jobs:
  block:
    permissions:
      contents: write
      actions: write
      id-token: write
      packages: write
    uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@<tag>
    with:
      block-id: "@acme/billing-db"
      ecr-repository: mitstack-billing-db
      kit-ref: <tag>
      runs-on: ${{ vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}
      platform-verdict: true
      post-attestation: true
    secrets: inherit
```

With `platform-verdict: true`, the `platform-verdict` job runs on a pull
request. It posts `manifest.yaml` to
`POST https://api.mitstack.dev/v1/blocks/apply?dryRun=true`. The platform runs
every check a real apply runs, the ones that read its own records included,
and writes nothing. A refusal fails the job with the platform's status and
reason, such as `HTTP 400: {"error":"spec.params is not a field of a
mitstack/v1beta manifest"}`. Add `block / platform-verdict` to the checks
your `main` requires, so a refused manifest cannot merge.

GitHub hands no secret to a pull request from a fork, so on such a pull
request the job fails with `platform-verdict needs the MITSTACK_API_TOKEN
secret`. A maintainer then pushes the branch to the block's own repository to
get the verdict.

With `post-attestation: true`, the `attest` job runs on a push to your default
branch once `conformance`, `secrets` and `scripts` pass. It fetches the
platform's manifest, runs blockverify on it, and posts the report to the
attestations route, as the scaffolded workflow does. A block on the shared
workflow then drops its own `block-verify.yml`. The `attest` job needs the Go
`conformance` job, so it does not run for an OpenTofu-only block.

Both inputs default to `false`, and `api-url` names the platform, which
defaults to `https://api.mitstack.dev`. The two jobs they turn on call the
platform with the `MITSTACK_API_TOKEN` secret. A block whose repository you
created yourself mints that token on the API Tokens page of the mitstack
console and stores it in that secret. Whatever the two inputs say, both
conformance jobs read the served type snapshot from `api-url`, with no token.

### Posting the release's record to the platform

The platform admits a release from the provenance record the `publish` job
signs, and its record route trusts that signature and no caller. So the job
can hand the record over itself, with no token of yours. Name the platform in
`record-api-url`, and the `publish` job posts each release's record to it:

```yaml
jobs:
  block:
    permissions:
      contents: write
      actions: write
      id-token: write
      packages: write
    uses: mitstack-eu/block-kit/.github/workflows/publish-block.yml@<tag>
    with:
      block-id: billing-db
      ecr-repository: mitstack-billing-db
      kit-ref: <tag>
      runs-on: ${{ vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}
      record-api-url: https://api.mitstack.dev
```

The input is empty by default. A caller that leaves it out gets no post step,
and its `publish` job makes no call to the platform.

The post is the job's last step, so it runs once the image, its record, the
release tag and the publisher are done. The step reads the record back from
beside the image with `blockprov pull`. It then sends that record with
`blockprov post`, as the whole body of
`POST https://api.mitstack.dev/v1/block-releases`. The request carries no
`Authorization` header and no cookie, because the record's signature is the
only credential the route reads. The step tries once and follows no redirect,
so a second attempt never hides a refusal.

The step prints the platform's answer in its log and in the run's summary:

| The platform's answer | The job ends | The line the step prints |
|---|---|---|
| `201` with `"action":"stored"` | Green | `https://api.mitstack.dev stored the release record of billing-db 1.2.0.` |
| `200` with `"action":"already-stored"` | Green | `https://api.mitstack.dev already holds the release record of billing-db 1.2.0 and stored nothing new.` |
| Any other status | Red | `https://api.mitstack.dev answered HTTP 403 and stored no release record: binding: no binding under blocks/public names the block "billing-db"` |
| No answer within a minute | Red | `https://api.mitstack.dev gave no answer, so the release record is not known to be stored:` and then the cause |

A refusal's text is the platform's own. It opens with the check the platform
refused, before a colon, as `binding` above. A block that reached its daily
limit of releases reads `the block's daily release cap is reached`, with the
count and the limit.

A red post leaves the image, its record and the release tag as the job pushed
them. Fix what the line names and re-run the run's failed jobs. The rerun
finds the record beside the image and builds none, reads that record back and
posts it, and the platform answers a record it already holds as stored. Like
any rerun of the `publish` job, it also starts your publisher again at the
tag. The `publish` job needs the files the conformance job handed it, which
the run keeps for one day, so after that day re-run every job of the run.

A later push that keeps `spec.version` did not build the image, so it posts
nothing and says so in the step's log and in the run's summary. The record
beside the image is the earlier run's, and the platform checks a record
against the signing keys GitHub serves today, which may no longer hold that
run's key. To post that record, re-run the run that built the image, as
above.

The post is a step of the `publish` job, so a caller that names no registry
publishes nothing and posts nothing.

`runPost` in `verify/blockprov/post.go` sends the record and reads the answer,
and `runPull` in `verify/blockprov/pull.go` reads the record back. The step is
"Post the record to the platform the caller names" in
`.github/workflows/publish-block.yml`.
