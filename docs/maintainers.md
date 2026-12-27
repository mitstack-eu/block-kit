# Maintaining the kit

This page is for the people who change block-kit itself: how the kit is
tested, how a release is cut, and the checks every pull request and every push
to `main` runs. A block author needs none of it, except the comment check,
`commentcheck`, and the wait check, `checkpolls`, which a block's own CI runs
too.

## Testing the kit

The kit's module is stdlib-only, with one exception. Its `go.mod` requires
`golang.org/x/crypto`, whose ChaCha20-Poly1305 `helpers/age` seals a snapshot
with, because hand-written cryptography is a security risk and this library is
the Go team's own. That module builds on `golang.org/x/sys`, which `go.mod`
lists as an indirect requirement. No other third-party dependency is ever
added to it. The Robot
rescue system's SSH session sits in a Go module of its own,
`capabilities/hetzner/robot/rescuessh`, with its own `golang.org/x/crypto`
requirement. The read-only S3 lister sits in another, `capabilities/s3store`,
with its own requirement on the AWS SDK for Go's S3 client. That SDK is the
kit's second dependency exception, which `CLAUDE.md` names, and
[helpers.md](helpers.md#listing-what-an-s3-compatible-bucket-holds) describes
what it does. From the repository's root:

```sh
go vet ./... && go test ./...
go -C capabilities/hetzner/robot/rescuessh test ./...
go -C helpers/healthz test ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 -C capabilities/hetzner/robot/rescuessh -scan package ./...
go -C capabilities/s3store vet ./... && go -C capabilities/s3store test ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 -C capabilities/s3store -scan package ./...
go -C examples/hetzner-firewall test ./...
go run ./verify/blockverify --standalone examples/hetzner-firewall
```

The tools image builds with Docker from the repository's root, since it also
holds the sign-in companion built from `cmd/mitstack-signin`, which [the helpers page](helpers.md#opening-an-app-only-to-its-orgs-members) describes, the health probe built from `cmd/mitstack-probe`, and the certificate program built from `cmd/mitstack-cert`, which [the helpers page's TLS section](helpers.md#reaching-an-app-over-tls-on-the-hosts-own-network) describes. A test behind
the `toolsimage` build tag checks each file it holds against
`helpers/tools/tools.sha256` and runs the companion, the probe and the
certificate program. CI runs these tests on every event:

```sh
docker build --platform linux/amd64 -f helpers/tools/Dockerfile -t block-kit-tools:ci .
TOOLS_IMAGE=block-kit-tools:ci go test -tags toolsimage -run '^TestToolsImage_(HoldsEveryFileAtItsPinInALayerOfItsOwn|RunsTheSignInCompanion|RunsTheProbe|RunsTheCertProgram)$' ./helpers/tools
```

A test behind the `edgecaddy` build tag runs the sign-in route `Edge.Site`
renders in a real caddy, on the host's network, and proves that a header a
visitor sends under a member header's name never reaches the app. It also runs
a route with `UpstreamCA`, and proves the edge reaches an app over TLS only when
the host's authority signed the app's certificate. CI runs both against
`caddy:2`, the image every Docker host's edge pulls:

```sh
CADDY_IMAGE=caddy:2 go test -tags edgecaddy -run '^TestEdge_' ./helpers/dockerhost
```

A test behind the `k3scluster` build tag starts the cluster of
`helpers/k3stest` and runs a pod in it to completion. It does so twice: on your
machine's own Docker engine, and on one inside a user namespace, where root has
no rights over the machine itself. The test runs
`scripts/engine-in-user-namespace.sh` to start that second engine, and removes
it at the end. You start nothing yourself. The test needs a Docker engine that
allows privileged containers, on a machine with cgroup v2, the kernel's present
way of sharing out memory and processor time. CI runs it on every event:

```sh
go test -tags k3scluster -run '^TestK3sCluster_' ./helpers/k3stest
```

The rescuessh module, the healthz module, the s3store module and the example
block are Go modules of their own, so `./...` leaves them out and CI tests each
by itself. The healthz module is one so that an operator on any kit release can
mount the health handler without moving its kit pin. CI also runs govulncheck
over every package the rescuessh and s3store modules import, and a known
vulnerability in any of them fails the run. That scan does not cover the kit's own module. The
example's `go.mod`
builds it against the kit in the same checkout. A test in `examples/` holds
every README code fence whose lead-in links a file under `examples/` equal to
that file, so a change to the example's `manifest.yaml` or `block.go` changes
the README in the same commit.

`contract/manifest.schema.json` is generated from the manifest's Go types, and
a contract test fails when the committed file differs from what they generate.
Regenerate it with `go run ./cmd/manifest-schema > contract/manifest.schema.json`.

`scripts/scan-image.sh` accepts the advisory GO-2026-5932 in an OpenTofu
provider binary that holds no openpgp code, as the header of
`scripts/go-2026-5932-exception.sh` describes.

A repository that installs another project's image, such as a kit listing the
images a cluster pulls, runs this repository's `scripts/scan-image.sh <image>
<predecessor>...`. The base commit is the commit the change starts from, such
as a pull request's base. A predecessor is an image that commit installed in
the new image's place, pulled locally before the scan. A change raising
`traefik:v3.7.13` to `traefik:v3.7.22` runs `scan-image.sh traefik:v3.7.22
traefik:v3.7.13`, and a change leaving the image alone names it twice. Trivy, the vulnerability scanner the
script runs, then scans each predecessor too. A vulnerability with the same ID
in the same package of the same binary, or of the operating system, in any
predecessor is recorded on a `scan-image: carried` line and does not stop the
scan. A secret that Trivy's secret scanner finds in the same file under the
same rule, such as the stock key a Debian base image ships, is recorded the
same way. The key is only the file and the rule, so a second key added to that
file under the same rule is recorded too. Any other vulnerability or secret
stops the scan. A predecessor Trivy cannot scan holds nothing, so every
finding then stops. The repository's own images pass the Go template's image
gates instead, since their own binaries would be recorded the same way here.
Those gates stop on every secret, whatever the base commit's image held.

With `FINDINGS_FILE` set to a path, the script also writes there each secret and
each vulnerability that has a fixed version. It marks those a predecessor
carried and those the GO-2026-5932 exception accepts.
[Adding your own image scans to the report](ci-template.md#adding-your-own-image-scans-to-the-report)
shows how a run's security report then lists them.

No block's workflow runs the script,
since a block's image passes the Go template's image gates, as
[How the image gates judge the image](block-checks.md#how-the-image-gates-judge-the-image)
describes. The tests of that exception, in
`scripts/go_2026_5932_exception_test.go`, build stand-in provider binaries
from `scripts/testdata/fixture-provider`. That fixture is a module of its own
requiring golang.org/x/crypto v0.58.0, a release the advisory covers, so the
kit's own `go.mod` never carries that release. The `openpgp` build tag adds an openpgp call, and the `nocrypto` tag
drops x/crypto altogether.

One test in the same file puts a stand-in file at the path of the Scaleway
provider 2.92.1 binary. A stand-in `date` on `PATH` answers a day before 15
December 2026, and a stand-in `sha256sum` answers with that release binary's
digest, since no fixture can hold its bytes. Those are the day and
digest the removed dated exception matched, so the test proves the script
refuses that binary's x/net and standard-library findings even then, and fails
should such an exception come back. The proof workflow below scans the real
binary.

`scripts/testdata/vulndb` stands in for the Go vulnerability database at
vuln.go.dev and holds GO-2026-5932 alone, so the tests never read vuln.go.dev.
A local server answers the registry and `go.mod` reads. The tests still fetch
golang.org/x/crypto and govulncheck through the Go module proxy, so they need
network access. `scripts/scan_image_test.go` drives `scripts/scan-image.sh`
with stand-in `trivy` and `docker` commands, so it needs neither installed.

A pull request that changes the scan also runs
`.github/workflows/scan-image-proof.yml`. It builds one image for each row of
its `matrix`: the AWS provider 6.73.0 and the Scaleway providers 2.89.0 and
2.92.1, each fetched by the checksum the registry publishes. It runs
`scripts/scan-image.sh` on each image. A row lists the findings the scan must
accept in that binary and refuse nowhere, and the findings it must refuse
there and accept nowhere. The row checks only the findings it lists and never
the scan's exit, so an advisory published later for the same binary cannot
fail it. A row that lists no finding fails, since it would prove nothing. A
listed refusal counts only when its line starts with `refused` and gives a
verdict, as `has a fix in` or `the exception no longer covers`, so a refusal
from a read that failed cannot pass the row.

Every row lists GO-2026-5932 as refused. The exception covers an older binary
only while its provider's newest release still requires a vulnerable x/crypto,
and neither provider's newest release does. Both Scaleway rows list
CVE-2026-78661, CVE-2026-97045 and CVE-2026-97054 as refused. That proves the
scan refuses those x/net and standard-library findings in both Scaleway
binaries the rows scan, 2.92.1 included. No row lists a finding as accepted today, so the
tests in `scripts/go_2026_5932_exception_test.go` alone prove when the
exception accepts GO-2026-5932.

When a row fails, its job names each listed finding the scan decided
otherwise, and the scan's own `accepted` or `refused` line for it gives the
reason. The repair is to make the row's lists say
what the scan should decide for that binary, or to move the row to another
provider release with the `shasum` the registry publishes for it, and to leave
the scan as it is. To repeat the proof
on `main` with no change, start the workflow by hand from the repository's
Actions tab, which its `workflow_dispatch` trigger allows.

## The Go release the kit builds on

The `toolchain` line of the kit's `go.mod` names the release the kit builds
on. The templates' jobs that install Go for the kit's own tools read that file
with `go-version-file`, and a block's or app's jobs read their own `go.mod`
the same way. A kit workflow step that still names a release with
`go-version`, as the `test` job in `ci.yml` does, names this one. The
`go-version` input of `scan-sbom.yml` is the one place left that takes a typed
release from its caller. A Dockerfile cannot read `go.mod`, so the
`FROM docker.io/library/golang:` lines of the three Dockerfiles that compile
Go, `helpers/tools/Dockerfile`, `cmd/egress-guard/Dockerfile` and
`examples/hetzner-firewall/Dockerfile`, name the release as well.

`scripts/go_release_agreement_test.go` reads the `toolchain` line and fails
each place that names another release, the `test` job in `ci.yml` among them.
It also fails while that line names a release older than `oldestCleanGo`, a
constant in the same file. That constant names the oldest Go release whose
standard library passes the image scan. The image scan is the Trivy scan that
`scripts/image-gates.sh` runs in the `go / image gates` job, which
`docs/ci-template.md` calls the image job. Run the suite with this command:

```sh
go test ./scripts/ -run TestGoRelease_
```

Each failure names one place by file and line, as in this one:

```text
.github/workflows/ci.yml:29 names Go 1.26.11; the kit's go.mod names toolchain go1.27.5
```

To move the kit to a new release, such as 1.27.6, change the `toolchain` line
of `go.mod`, run the
suite, and change each line it prints. For each Dockerfile, run
`docker buildx imagetools inspect golang:1.27.6-alpine` and copy the value of
its `Digest:` line after the tag, as `golang:1.27.6-alpine@sha256:...`. Docker
builds from the digest and ignores a tag that disagrees with it, so a stale
digest keeps the old Go under a new tag. The suite reads the tag alone and
cannot see a stale digest. The `go` line of the kit's `go.mod`
stays where it is, since it is the oldest Go a block importing the kit may
build on.

When the image scan refuses a standard-library flaw, the job prints a line
such as this one for each Go program in the image:

```text
FAIL: trivy-image trivy:CVE-2026-97050 on stdlib@v1.26.11 (unknown)
```

To learn which Go release fixes it, run the same gate on your machine from the
repository root. It builds your last commit, so commit an edit you want it to see.
Then read the `FixedVersion` of each standard-library finding in the Trivy
report it writes:

```sh
EXTRA_CHECK=scripts/check-kit-image.sh bash scripts/image-gates.sh . \
  '{"name":"block-kit-tools","dockerfile":"helpers/tools/Dockerfile","context":".","platform":"linux/amd64"}' out
jq -r '.Results[]?.Vulnerabilities[]? | select(.PkgName == "stdlib") | "\(.VulnerabilityID) \(.FixedVersion)"' \
  out/block-kit-tools.trivy.json | sort -u
```

Each line names a flaw and the releases that fix it, one for each Go line that
got a fix, as in this output for Go 1.26.11:

```text
CVE-2026-97048 1.26.12, 1.27.5
CVE-2026-97050 1.27.5
```

Pick the oldest Go line that every flaw lists, here 1.27, since 97050 lists no
1.26 release. Then take the highest release on that line among the flaws, here
1.27.5. Raise `oldestCleanGo` to it and move the kit as above.

A new Go compiles the tools image's own programs to new bytes.
`helpers/tools/Dockerfile` has four stages on a `golang` image: `age`,
`signin`, `probe` and `cert`. The `age`, `probe` and `cert` stages each check
their programs against their lines in `helpers/tools/tools.sha256`, so the
image build stops at the first one whose program changed. These commands run
those three stages' build commands in one container and print the four new
lines. They read the image from the `age` stage's `FROM` line and the module
versions from its `go get` line. Run them from the repository root after the
move:

```sh
image=$(awk '/^FROM .*golang:.* AS age$/ {print $2}' helpers/tools/Dockerfile)
mods=$(awk '/go get/ {for (i = 1; i <= NF; i++) if ($i ~ /@/) printf "%s ", $i}' helpers/tools/Dockerfile)
docker run --rm --platform linux/amd64 -v "$PWD":/repo:ro -e MODS="$mods" "$image" sh -euc '
    export CGO_ENABLED=0 GOTOOLCHAIN=local
    flags="-s -w -buildid="
    mkdir /age && cd /age && go mod init build-age
    go get $MODS
    go build -trimpath -ldflags="$flags" -o /out/age/ filippo.io/age/cmd/age filippo.io/age/cmd/age-keygen
    mkdir /src && cd /repo && tar -cf - go.mod helpers/hostca cmd/mitstack-probe cmd/mitstack-cert | tar -xf - -C /src
    cd /src
    go build -trimpath -ldflags="$flags" -o /out/mitstack-probe/ ./cmd/mitstack-probe
    go build -trimpath -ldflags="$flags" -o /out/mitstack-cert/ ./cmd/mitstack-cert
    cd /out && sha256sum age/age age/age-keygen mitstack-probe/mitstack-probe mitstack-cert/mitstack-cert'
```

On the Go 1.27.5 image, the output is these four lines:

```text
51c435adf871fb6ae03fb182b24093a96246725d6db2ed0f85ace658c01c331a  age/age
ce55371ab4f8ef847d2f23200049884e557c8f8d636ba4e397457fdde56915d4  age/age-keygen
ab91720fc66e7b4ee87aab2a8932c7218d9cb6123d4df1472a8956e593c87a1a  mitstack-probe/mitstack-probe
f8602501350b835bc785a3e3056531efb9fd82b33939c7df5e754823db1da086  mitstack-cert/mitstack-cert
```

Replace the `age/age`, `age/age-keygen`, `mitstack-probe/mitstack-probe` and
`mitstack-cert/mitstack-cert` lines in `helpers/tools/tools.sha256` with the
lines your run prints. Then build the image again with the command in the
Dockerfile's header:

```sh
docker build --platform linux/amd64 -f helpers/tools/Dockerfile -t block-kit-tools .
```

## Release

block-kit's first release, v0.4.0, is tagged by hand, because the release
script cuts no tag in a repository that holds no kit tag yet. The version a
module starts at is a choice, not arithmetic.

After the first tag, every push to `main` that changes the tree cuts the next
patch tag, through `scripts/release-block-kit.sh`, which CI runs. A commit
message carrying a `kit-release: minor` line raises the minor level instead
and zeroes the patch level, so v0.4.3 is followed by v0.5.0. A skipped or
failed release run is not lost: the next push resolves its base from the
newest tag and cuts the release the earlier push owed.

A change that breaks the Go API, such as a package move, takes
`kit-release: minor`, which opens the next v0 line, such as v0.5.0. A
`kit-release: major` line would raise a v0 tag to v1.0.0, which is cut by hand
at the commercial launch. So while the newest tag is a v0 version, the script
refuses that line, cuts no tag and fails. Go never reuses a published version,
so a v1.0.0 cut by mistake would stay on the Go module proxy as the kit's
newest release.

Each kit tag also publishes the tools image,
`ghcr.io/mitstack-eu/block-kit-tools`, which `helpers/tools/Dockerfile` builds
and blocks copy their tools from. The `go` job in `.github/workflows/ci.yml`
calls the kit's own [Go CI template](ci-template.md). On a push to `main` the
template builds and scans the image, pushes it under its commit once every
check passed, and signs its digest keyless. The `release` job then takes these
steps:

1. It runs the release script's dry run, which hands the job the planned tag.
2. It runs `scripts/tag-image.sh`, which verifies that the pushed digest
   carries the template's signature and only then tags it with the planned
   version. It fails when that version already names another digest.
3. It pulls the image with no login, which fails while the package is
   private. GitHub makes a new package private, so an owner makes it public
   once in the package's settings, and the job then reruns.
4. It runs the toolsimage tests in `helpers/tools`, which copy every file out
   of the published image through Docker and over the registry's HTTP API.
5. It runs the release script with `--tools-image`, which cuts the tag on a
   commit on top of head. That commit writes the image's reference into
   `tools.Image` in `helpers/tools/tools.go`, since a digest cannot sit in the
   commit its image is built from. `main` itself names no image, and its
   `tools.Image` is empty.

A tag therefore points at a commit `main` never holds. The next push still
finds its base from that tag, since the tag's commit has `main`'s commit as
its parent. A block depends on a kit tag, never on a pseudo-version of a `main`
commit, since Go derives that version from an older tag and its `tools.Image`
is empty.

Each kit tag also publishes the egress guard's image,
`ghcr.io/mitstack-eu/egress-guard`, which `cmd/egress-guard/Dockerfile`
builds. The template builds, scans, checks, pushes and signs it beside the
tools image. The `release` job's tag step then runs `scripts/tag-image.sh`
again, which tags the guard's signed digest with the same planned version. The
guard's module carries no tags of its own, since nothing imports it. Like the
tools image, a new guard package starts private, and an owner makes it public
once in its settings.

`scripts/check-kit-image.sh` is the extra check the template runs on each
image it builds. It reads the image's name from the reference it is given. It
runs the toolsimage tests for the tools image and the guardimage tests in
`cmd/egress-guard` for the guard. It fails on any other name, so a new image
cannot pass with no check run on it.

The names a copy, its cluster and the guard share sit in `helpers/egressnames`,
a package of the kit's main module. Every kit tag carries them, so they need
no release of their own and no kit tag waits on one. A test in `scripts/`
fails when the kit's `go.mod` requires a module nested in the kit. That is why
`helpers/operator` answers `/healthz` itself, with the same status and body as
the healthz module, so a change to that answer belongs in both.

The rescuessh module is released by its own tags, such as
`capabilities/hetzner/robot/rescuessh/v0.1.0`, the form Go resolves for a
module inside a repository. Its first tag is cut by hand, as the kit's was.
After it, the
release job runs `scripts/release-block-kit.sh --module
capabilities/hetzner/robot/rescuessh`, which judges changes under that path
alone and follows the same rules as the kit's tags.

The healthz module is released the same way, by tags such as
`helpers/healthz/v0.1.0`. Its first tag is cut by hand too. After it, the
release job runs `scripts/release-block-kit.sh --module helpers/healthz`.

The s3store module is released the same way, by tags such as
`capabilities/s3store/v0.1.0`. Its first tag is cut by hand too. After it, the
release job runs `scripts/release-block-kit.sh --module capabilities/s3store`.

The release job runs only after a merge, so a pull request carrying the line
has to fail before it merges. The required `test` job in
`.github/workflows/ci.yml` runs `scripts/release-block-kit_test.sh` on every
run. On a pull request it also runs the script's dry run over the pull
request's own commits. To check a branch before you open its pull request, run
the same dry run:

```sh
bash scripts/release-block-kit.sh --dry-run --base origin/main --head HEAD
```

### How a release reaches the blocks

A kit tag changes nothing in a block until the block's `go.mod` requires it.
So once the `release` job cuts a kit tag, the `bump` job opens that change in
every repository that needs it. It calls the reusable workflow
`.github/workflows/open-kit-bumps.yml`, which runs `scripts/open-kit-bumps.sh`.
The workflow takes the released module and its tag as inputs, so another
kit's release job can call it for that kit's own tags.

The script works through a GitHub App, the kit bump App, which the owner
installs only on the block repositories a bump may open in. For a release such
as v0.104.0, the script takes these steps in each repository the App is
installed on:

1. It reads the `go.mod` at the repository's root. A repository that requires
   no `github.com/mitstack-eu/block-kit` there, or already requires v0.104.0
   or later, gets nothing. A pseudo-version, the version Go gives an untagged
   commit, counts as older than the release it leads up to. A module in a
   subfolder is not read, so it keeps the release it requires.
2. It refuses a repository whose `main` requires no status check, through
   branch protection or a ruleset, or whose auto-merge is off, and names it in the run's summary. Auto-merge on a
   branch with no required check would merge an untested change.
3. It clones the repository and commits on the branch
   `kit-bump/block-kit-v0.104.0`. The commit runs `go get` and `go mod tidy`,
   and moves each workflow call into block-kit to v0.104.0. It moves the
   `kit-ref` beside each call with it, the input naming the kit release whose
   tools the call builds. It also moves each action of block-kit that a
   workflow file calls by commit, in
   [a way of its own](#how-a-bump-moves-an-action-called-by-commit). In a
   block, a repository with a root `manifest.yaml`, it also raises the patch
   level of `spec.version`. It sets `releaseClass`, the manifest field saying
   whether a version fixes, adds or breaks behaviour, to `correctness-fix`,
   and writes a release note naming the kit release.
4. It opens the pull request and arms auto-merge, so it merges once every
   check the repository requires passes. A red check keeps it open, and the
   red check is the signal a person reads.
5. It closes any open bump for an older block-kit release in that
   repository, naming the pull request that replaces it.

A run of the same release again finds the bump it opened earlier, arms
auto-merge on it and closes older bumps, in case the earlier run stopped
before it did. The run fails when a repository cannot be read or bumped,
after it has judged every other repository. The `bump` job runs once the
kit tag is pushed, even when a later step of the `release` job fails, since a
rerun of that job finds the tag already cut and plans nothing.

An archived repository gets no bump. The run names it as
`skipped (archived): repository 4101`, as it names a refused one. When the App
reaches only archived repositories, the run names each one as skipped and
ends with exit 0, since nothing failed. When the installation lists no
repository at all, the plan fails with `the installation reaches no
repository`, since an App removed from every repository would otherwise
leave every release green and unbumped.

#### How a bump moves an action called by commit

A repository can call one of the kit's actions by the full commit of a
release, with the release in a comment behind it. The bump replaces both, so
the commit and the comment always name one release. This is such a call at
v0.103.0 of the kit:

```yaml
uses: mitstack-eu/block-kit/scripts/check-actions/open-check@0123456789abcdef0123456789abcdef01234567 # v0.103.0
```

`raise_action_pins` finds these calls in every workflow file, whichever folder
of the kit the action is in. It moves only a call whose comment opens with the
release that `go.mod` required before the bump. An action of another
repository stays as it is. So does a call whose comment names another release,
or the tag of another Go module of the kit, such as `helpers/healthz/v0.1.0`.

The commit comes from the new release's tag, which `tag_commit` reads from the
kit's repository. When it cannot read one, the bump of that repository stops
before anything is pushed, and the run names the repository as failed. The
repository then stays whole on its older release. Re-run the failed `bump` job
in that release's CI run, or leave it to the next kit release.

#### Which repositories a release reaches

The App's installation is the one list of repositories a release reaches. A
repository joins when the owner installs the App on it, and leaves when the
owner removes it. Nothing in the kit names a repository, so no kit change is
needed when a block joins, and no block waits on a person to take a release.
A repository the App is not installed on is never reached, since the run sees
only what the installation lists. A repository installed by mistake is judged
like any other, and gets a bump only where its `main` requires a check and
auto-merge is on.

The job mints two tokens of the kit bump App through the token action,
`actions/create-github-app-token`. Each lives one hour. The App's ID comes from
the repository variable `MITSTACK_KIT_BUMP_APP_ID`, and its private key is the
secret `MITSTACK_KIT_BUMP_APP_PRIVATE_KEY` in the `kit-bump` environment,
which only `main` may use. The job is skipped while the App's ID is unset. The
key reaches the two token steps alone, and no step running `go` or `git`
holds it.

1. The first token reaches every repository of the installation and holds
   contents read and metadata read alone. GitHub lists an installation's
   repositories only to a token minted without named repositories: a token
   narrowed to some repositories lists those alone. With it,
   `scripts/open-kit-bumps.sh --plan` lists the installation, reads each
   root `go.mod`, and writes the bumps owed into a plan under the runner's
   temporary folder.
2. The second token names only the repositories the plan found owed a bump,
   and holds contents, pull requests and workflows write, which a bump needs,
   since it edits `.github/workflows/ci.yml`. A repository that needs no bump
   is never in it. When the plan finds no bump owed, no write token is minted
   and the job ends green.
3. `scripts/open-kit-bumps.sh --bump` opens the planned bumps with the second
   token. Every `go get` and `go mod tidy` fetches modules with the first,
   read-only token, so a block requiring another private module still
   builds, and the write token reaches nothing the bump does not write.

When the plan cannot read one repository, the job still bumps the others and
then fails, naming the one it could not read.

zizmor, the workflow scanner, flags the first token for reaching every
repository of the installation. `security/exceptions.yaml` records that
finding as an exception on `.github/workflows/open-kit-bumps.yml`, with
GitHub's documentation of installation tokens as its proof. The exception
covers the whole file, so the scanner would also pass a second token across
the installation there. The Go test
`TestOpenKitBumpsWorkflow_MintsOneReadOnlyTokenAcrossTheInstallationAndWriteTokensOnlyForPlannedRepositories`
in `scripts/open_kit_bumps_workflow_test.go` is what refuses that: it fails
unless the file mints exactly one token without named repositories, holding
contents read and metadata read alone.

#### What the run prints

The kit is public, so its run log is public, and no line of it names a block
repository. Before it prints anything else, the plan masks the name of every
repository the installation lists, except the released kit's own, so the
runner hides each name in every later line of the job. Every line the script
prints itself names a repository by its numeric id. That covers the log, the
step summary and each refused, skipped, failed or opened repository:

```text
refused: repository 4102: auto-merge is switched off, so a bump would wait for a person
opened: repository 4103, pull request #12
```

The plan's closing line counts the repositories listed, to bump, up to date,
skipped and failed. The bump's closing line counts those opened, already
open, refused and failed. A member of the organisation reads an id's name
with `gh api repositories/4102 --jq .full_name`.

In each clone the job runs `go get` and `go mod tidy`, which fetch modules
without building them, and it runs none of the block's own code or tests.

The script's test, `scripts/open-kit-bumps_test.sh`, runs in the `test` job
against bare git repositories and a fake `gh`. It builds its fixture modules
with the `go` first on your `PATH`, which must be the Go toolchain itself at
the version `ci.yml` pins. A distribution's gccgo package reports an older Go
and fails the fixture's `go mod tidy` before any case runs. To run it
yourself:

```sh
bash scripts/open-kit-bumps_test.sh
```

## Gating and recording a pull request's board keys

The `block / delivery` and `record delivery` jobs run `pr-delivery` and
`board-delivery` from mitstack-eu/plain-delivery at the release tags that
`ci.yml` pins, and that repository's README says what each command does.
`pr-delivery` fails a pull request whose code lands before its tests, or
whose keys are not issues claimed on the board. `publish-block.yml` runs the
same release of it for a block, so a change to that pin edits both workflows.

## Judging the comments in a pull request

`cmd/commentcheck` judges the Go and TypeScript comments a pull request adds,
comparing the working tree with the pull request's base commit. The kit's
`comment check` job runs it on every pull request, and the conformance job of
`publish-block.yml` runs it on a block's pull request.

The check fails when an added comment holds an issue key, which is `MIT-` or
`MS-` followed by digits, or a `file:line` reference. A comment says what the
code does or why, and the key belongs in the commit subject. It also fails
when a file the pull request adds, changes or renames holds a comment share
above its target, whatever the file held at the base. A file's comment share
is the fraction of its lines that are comment lines, and the target is 7% for
a production file and 6% for a test file, such as a `_test.go` file. A file
the pull request leaves alone is not judged, nor is a deleted or generated
file.

In the kit's repository, run the check against the commit your branch started
from:

```sh
base="$(git merge-base origin/main HEAD)"
go run ./cmd/commentcheck -base "$base" .
go run ./cmd/commentcheck -base "$base" -same-code .
go run ./cmd/commentcheck -report cmd/commentcheck
```

The second command proves a change only removes or rewrites comments, and it
fails naming any file whose code differs from the base. The third prints the
comment share of a file or directory and needs no base. In a block's
repository, run the released command instead:

```sh
go run github.com/mitstack-eu/block-kit/cmd/commentcheck@v0.4.0 -base "$(git merge-base origin/main HEAD)" .
```

The check reads the working tree as the head, so a file you moved without
`git mv` is judged as a new file until you stage the move.

## Judging the waits a pull request adds

A wait in a block or in the kit lasts until its upstream, the system it waits
on, is done. GitHub finishing a CI build is one upstream, and a cluster node
coming up is another. A fixed sleep or a timer either waits longer than it
needs or gives up before the upstream is done, so a wait proceeds on the
signal its upstream sends, such as a webhook GitHub calls or a report a node
sends to the platform.

Where the upstream sends no signal, the wait still adds no timer of its own:

- An operator verb answers `pending:true`, and the platform's engine asks
  again with `validate`, leaving a longer gap before each new ask, as [Work
  that outlasts one call](handler.md#work-that-outlasts-one-call) explains.
- Other code calls the waiter its upstream's own client provides, a function
  that returns once the upstream reports the work done, such as
  `ActionClient.WaitFor` in hcloud-go, Hetzner Cloud's Go client.
- Where neither exists, the waiter is written once for that upstream, in the
  kit or in the engine, before the change that needs it.

`cmd/checkpolls` holds a pull request to that. It compares the working tree
with the pull request's base commit, untracked files included, and fails on
a line the change adds in one of these forms:

| Language | Files it judges | The form that fails |
|---|---|---|
| Go | `.go` and `.go.tmpl` | A `time.Sleep(`, `time.Tick(` or `time.NewTicker(` call |
| TypeScript and JavaScript | `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs` and `.cjs` | A `setInterval(` call or a `refetchInterval` option |
| Shell | Every file but prose, such as Markdown and plain text | `sleep` with a number or a variable, run as a command: at the start of a line, after an opening quote, after a workflow's `run:` key, or after a keyword or operator such as `do` or `&&` |

Shell runs from many file types. A `.sh` script holds it, and so does the
`run:` key of a GitHub Actions workflow, which holds a job's shell commands,
and so does a workflow template held in a Go string. So the shell form judges
every file that is not prose. A line that opens with a comment marker, `//` or
a shell `#`, runs nothing and is not judged. A quoted string that opens with
`sleep` and a number is judged as a command, since a `.tf` file or a Go call
can hand that string to the shell, so word a message string another way.

Each failure names the file and line, and the run ends with the advice:

```text
.github/workflows/ci.yml:8: adds a shell sleep: - run: sleep 10
checkpolls: found 1 added line holding a fixed sleep or a polling interval. A wait proceeds on the signal its upstream sends. Where it sends none, an operator verb answers pending and the engine asks again later, and other code calls the waiter its upstream's client provides, as block-kit's docs/maintainers.md explains.
```

The check judges only the lines a change adds, so it takes no flag but
`-base`. A poll the base already holds passes until a change rewrites its line.

It leaves out a file taken from an outside package, copied or rendered from
that package's pinned release, such as the manifests of another project's Helm
chart. Its waits are that project's, and an edit to one would be lost at the
next copy or render. The repository marks the file in its `.gitattributes` with
`linguist-vendored`, an attribute GitHub reads too:

```text
charts/cache.yaml linguist-vendored
```

The run then names every marked file the change adds lines to, with the number
of those lines it would have failed:

```text
charts/cache.yaml: left out, since .gitattributes marks it vendored: 14 added lines sleep or poll
```

A file your own tools generate is no such file. `linguist-generated` alone
changes nothing, so the check still judges it, since its waits are your own and
its generator is the place to remove them.

Only the repository's own `.gitattributes` files count, so a mark in your own or
your machine's git attributes file changes nothing. A mark in
`.git/info/attributes` does count, but that file belongs to one clone and no
pull request can change it.

The mark belongs only on a file the repository's CI proves equal to a fresh
copy or render of its pinned release. That proof is what keeps a hand-written
wait out of the file. The check cannot see whether CI holds such a proof, so a
reviewer confirms it for each file:

1. Read every "left out" line of the run.
2. For each one, find the CI step that proves that very file equal to a fresh
   copy or render, and name the step in the review.
3. Refuse the change where a file has no such step.

A new mark is not the only case. A pattern such as `charts/** linguist-vendored`
also covers each file a later pull request puts under `charts/`, a hand-written
script included. Such a pull request changes no mark, so its "left out" line is
the only sign of it.

A text file marked `-diff` or `binary`, which `git diff` shows no lines of, is
judged like any other. A file whose `.gitattributes` line names a `filter`, as
Git LFS uses, is judged as that filter writes it, so the reviewer looks at such
a line. A binary file is not judged and not named. The check takes a file for
binary when one of its first 8000 bytes is zero, the same test git uses.

A test can run on a clock of its own. Go's `testing/synctest` package gives each
test inside `synctest.Test` a clock that jumps ahead once every goroutine of that
test waits, so a `time.Sleep` there takes no real time. The check leaves such a
line to the reviewer, when it stands in a `_test.go` file that uses that package,
and names it. A `Test` function that does not use the package itself runs on the
real clock, so a sleep written in it still fails.

```text
order_test.go:41: left to the reviewer, since this test file uses testing/synctest: time.Sleep(time.Hour)
checkpolls: judged 60 added lines in 2 files, and left 1 sleep to the reviewer; no other line sleeps or polls on a timer
```

The check cannot tell whether a line it names runs inside `synctest.Test`. The
reviewer confirms that it runs only there, and refuses the change where it does
not. A ticker in such a file still fails, and so does a line that holds a ticker
or a shell sleep beside its `time.Sleep`.

The check cannot see a timer reset inside a loop, a `time.After` in a `select`, or a
cron schedule. Nor can it see a new loop on `runEvery`, the platform engine's
function that runs a job on a fixed interval. A reviewer judges those against
the same standard.

The kit's `test` job in `ci.yml` runs the check on every pull request to the
kit. In a block's CI, `publish-block.yml` runs it on every pull request in
both of its conformance jobs: `conformance` for a Go block and
`opentofu-conformance` for an OpenTofu block. Each builds the check from the
kit at `kit-ref`, the kit tag a block's CI names, as [Where CI runs
it](block-checks.md#where-ci-runs-it) explains. The block's own CI workflow
file, the one that calls `publish-block.yml`, names the kit twice: the tag on
its `uses:` line picks the version of `publish-block.yml` that runs, and
`kit-ref` picks the version of the tools it builds. So a block gets the check
once that file moves both to a kit release whose tree holds `cmd/checkpolls`.

In the kit's repository, run it against the commit your branch started from:

```sh
go run ./cmd/checkpolls -base "$(git merge-base origin/main HEAD)"
```

In a block's repository, run the released command at the tag your `kit-ref`
names, shown as `<tag>`, so your run matches your CI:

```sh
go run github.com/mitstack-eu/block-kit/cmd/checkpolls@<tag> -base "$(git merge-base origin/main HEAD)"
```
