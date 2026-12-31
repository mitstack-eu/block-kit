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

1. The source job names the commit the run builds. When you name a ref, every
   later job checks out the commit the source job found for it, so a branch
   that moves during the run changes nothing. When you build another
   repository, the source job also fetches that commit, as "Building another
   repository" below explains.
2. The build job first builds each frontend your Go code embeds, as
   "Building a frontend your Go code embeds" below explains. It then builds,
   vets, lints and tests every Go module in your repository. A module that
   holds no Go package, such as one that only pins tools, is skipped and named
   in the log. Each module's tests write a coverage profile, the file
   `go test -coverprofile` writes to record which statements ran. The coverage
   job then joins every module's profile and fails when the coverage drops
   below your floor. It runs even when a test failed, so the `coverage` output
   still holds a figure. When the tests run on one runner, the build job judges
   the floor as well, on the same profiles, so both jobs fail together. Tests
   too slow for one runner can be split across several runners, called shards,
   with the `test-shards` input, as "Splitting slow tests across runners" below
   explains.
3. The govulncheck job looks for a known vulnerability in a function your code
   calls.
4. The security job runs the source scanners: gitleaks over the commits the run
   brings, osv-scanner over every lockfile, Trivy over settings files, Semgrep
   over Go and shell code, and zizmor over your workflows.
5. The image job builds each image on the runner, scans it once with Trivy for
   vulnerabilities, licences and secrets, and writes its CycloneDX SBOM, the
   list of every package inside the image. It then checks that the image's user
   can write each folder listed under the image's `writable-paths` key, which
   the second table below describes, and records the base images the build
   pulled. It saves the image only while the image's name still points at the
   image it scanned, since the script you name in the `extra-check` input runs
   after the scan and could point the name at another one. Before it uploads
   the image and the SBOM, it takes the sha256 of both and reports them in the
   `stored-digests` output.
6. Only when the build, coverage, govulncheck, security and image jobs all pass,
   every shard of the build job included, the push job pushes each image,
   tagged with the commit id it was built from. It first compares every stored
   image with its reported digest, and pushes none of them when one differs, has
   no digest or is missing. It never pushes on a pull request, or on the run
   GitHub's merge queue makes to test a pull request before merging it. A run
   that finds another image under that tag reuses it only when its signature
   comes from this template, called by your repository, in a run at the same
   commit. A re-run of the same run is one. Any other image is replaced with
   this run's own on GitHub's registry. A tag in ECR cannot be replaced, so
   there the push job fails and pushes nothing. When you name another
   repository in `repository` or another commit in `ref`, the signature still
   carries your own repository and the commit your workflow ran at, so it does
   not show which commit the image was built from. On GitHub's registry such a
   run therefore reuses no image and pushes its own. On ECR it reuses one when
   your workflow ran at the same commit, even if that image was built from
   another one.
7. The sign job signs each pushed digest, the sha256 that names exactly one
   image, with the signing tool cosign in its keyless mode, which ties the
   signature to the run's identity instead of a stored key, then verifies it.
   It runs only the kit's own scripts, so nothing from your repository runs
   beside the signing token.
8. The report job writes `security-report.json` with the number of findings per
   scanner, the findings in each scanned image and every job's result, and shows
   it as the run's summary. It compares each SBOM the image job stored with its
   reported digest before it stores the SBOM again. One that differs or has no
   digest is left out, and the verdict is `fail`.

The build and image jobs log in to ghcr.io, GitHub's container registry,
before any of your code runs, the `setup` command from the inputs below
included. Each of the two jobs grants its token `packages: read` alone, so a
test or a `Dockerfile` may pull a private package your repository can read,
and neither job can push. The login runs docker, so the runners of these two
jobs must have it, as GitHub's own Ubuntu runners do. Your calling job
still grants `packages: write`, as the example below shows, because the push
and sign jobs ask for it.

A package your repository published with its own workflow can be read from
the start. Any other private package must list your repository with the Read
role under "Manage Actions access" in the package's settings, as
[GitHub's guide](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#ensuring-workflow-access-to-your-package)
shows. Without it the pull fails with "failed to authorize".

Docker keeps the login in `~/.docker/config.json`. A runner you host yourself
keeps that folder between runs, so each job logs out again once your code has
run, however it ended. When you build another repository the two jobs skip
the login, so that repository's code never runs beside your token and cannot
read a private package.

Each tool the template runs is fixed by version and sha256 in block-kit's
`security/tools.pin`, and every other file under `security/` named on this
page is the kit's too, except your own `security/exceptions.yaml`. A tool that
cannot be downloaded, or whose file does not match its pin, fails its job.

## How to call it

Call the template from a job of your own workflow, at a release of the kit.
Every job then runs the scripts and pins of that one commit. Pin `uses:` to
the release's tag. A block's publish run needs one, since the platform records
a block's release only when publish-block.yml ran at a release tag, and a call
pinned by commit SHA passes the scan but fails that step. The template's
zizmor scan accepts a tag for block-kit alone, as
[What stops a run](#what-stops-a-run) explains. The tags page,
https://github.com/mitstack-eu/block-kit/tags, lists every release tag. Below,
`v1.2.3` stands for a release.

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
| `images` | The images to build, as a JSON list; each names `name`, `dockerfile` and `context`, and may add `platform`, `build-args`, `writable-paths` and `push` as the next table shows; `[]` builds none | Required |
| `registry` | Where each image is pushed, as `<registry>/<name>` | Empty |
| `login` | How the push logs in: `github-packages` with the run's token, or `ecr`; any other value is refused | Empty |
| `aws-role`, `aws-region` | The role an `ecr` login, to Amazon's container registry, assumes with the short-lived identity token GitHub issues to the run, and the registry's region; an empty role uses the AWS credentials the runner already holds | Empty, `eu-central-1` |
| `push` | Push the images once every check passed, on a push, a manual run or a `repository_dispatch` run only, the last being a run another system starts through GitHub's API | `false` |
| `sign` | Sign each pushed digest | `true` |
| `private-images` | Keep the images private. Before a push the job asks the registry for the package's list of tags with no credential. When the registry answers with the list, the package is public, so the job pushes nothing and fails. After the push it asks for the pushed image the same way, and fails when it gets it. A read that fails for another reason than the registry's refusal, such as a network error, fails the job too | `false` |
| `extra-check` | A script in your repository, run once for each image with the local image reference as its first argument; a non-zero exit fails that image | Empty |
| `coverage-floor` | The lowest statement coverage of all your modules' tests together, in percent | `0` |
| `race` | Run the tests with Go's race detector | `false` |
| `test-shards` | The number of runners the build job splits the tests across, a whole number from 1, each one a runner that `build-runs-on` names, or `runs-on` when that is empty. GitHub runs at most 256 copies of one job and fails the run above that. Changing it renames the build job's checks, the results GitHub shows on a pull request for each job, so a branch rule naming them must change too. A branch rule is the repository setting that holds a pull request back until the checks it names pass. [Splitting slow tests across runners](#splitting-slow-tests-across-runners) gives the names and says how to choose the number | `1` |
| `judge-images-against-base` | Judge each image against the same image built from the base commit, as [Judging a finding against the base commit](#judging-a-finding-against-the-base-commit) describes | `false` |
| `third-party-files` | A shell command, run from the root of the base commit's files, that prints one path per line, relative to that root, for each settings file your repository takes from another project, such as a rendered Helm chart. The same section describes it | Empty |
| `setup` | A shell command the build job runs from your repository's root after Go is installed, before it builds any frontend your Go code embeds and before the Go build, such as one that generates files your Go code embeds. The build fails at the first line of it that fails | Empty |
| `refuse-fixable-exceptions` | Refuse an exception for a vulnerability once a fixed version of the package exists | `false` |
| `repository`, `ref` | The repository to build, as `<owner>/<name>`, and the commit, branch or tag; an empty repository builds your own, and an empty ref builds the run's commit or the named repository's default branch | Empty |
| `checkout-token-url`, `checkout-token-audience` | The https address of a route you host, which trades the run's identity token for a token that can only read the named repository, and the audience, the name of the intended receiver that GitHub writes into the identity token, so that only a route expecting that name accepts it. Both are required once `repository` is set | Empty |
| `runs-on` | The runner labels, as a JSON list, of every job that cannot ask GitHub for an identity token, among them every job that runs your code, except a job whose own input in the next row is set | `["ubuntu-latest"]` |
| `build-runs-on`, `coverage-runs-on`, `govulncheck-runs-on`, `image-runs-on` | The runner labels, as a JSON list, of one job each: the build and test job with every shard of it, the job that joins the coverage, the Go vulnerability scan, and the job that builds and checks the images. Set one to give a heavy job a larger runner than the others; an empty one takes the runner `runs-on` names | Empty |
| `credential-runs-on` | The runner labels, as a JSON list, of the source, push and sign jobs, the only jobs that can ask for one. A separate list lets a caller keep the runners that hold credentials apart from the runners that run its code | `["ubuntu-latest"]` |

No input names a Go release. The build and govulncheck jobs install the Go
that your repository's `go.mod` files ask for, on each one's `toolchain` line
or else its `go` line. When your repository holds several modules, such as
`api/go.mod` and `worker/go.mod` with no `go.mod` at the root, the jobs
install the newest Go any of them asks for, which builds the others too. A
`go.mod` at the root counts the same as one in a subfolder, so the newest Go
among all of them wins. A `go.mod` under a `testdata` or `vendor` folder is
left out. When no `go.mod` is left, the build and govulncheck jobs fail at
their step "Name the go.mod asking for the newest Go". A repository with no
Go calls the security workflow alone, as
[Scanning a repository with no Go](#scanning-a-repository-with-no-go) shows.
A `go.mod` holding `go 1.26.0` and `toolchain go1.27.5` gets Go 1.27.5, since
the `toolchain` line wins when both are present. The image, report and
security jobs compile none of your Go code, only the kit's own tools, so they
install the Go named in the kit's own `go.mod` at the release tag you call.
The script `scripts/go-version-file.sh`, in block-kit's repository, makes the
choice among your repository's own `go.mod` files.

Each entry of `images` may add four keys of its own.

| Key | What it sets |
|---|---|
| `platform` | The platform to build the image for, such as `linux/arm64`; empty builds for the runner's own |
| `build-args` | Build arguments, as an object of strings; each name must be a shell variable name |
| `writable-paths` | Folders the image's user must be able to write, absolute or relative to the image's working directory; a path holding `..` is refused |
| `push` | `false` judges the image by every gate and never pushes it, so `digests` leaves it out; any value other than `true` or `false` fails the image. The default is `true` |

`scripts/image-gates.sh` also reads an `image` key, a reference to an image
already on the runner, which it judges in place of a build. The template
builds every image itself and fails an entry you pass it that names an
`image`, since its push job signs each image as the commit's own build.
The kit's block workflow, `publish-block.yml`, runs the script that way on the
image of a block written only in OpenTofu, which its own job builds.
[block-checks.md](block-checks.md#where-ci-runs-it) describes that workflow.

Each image is built from the files of the commit the run checked out and from
nothing else, and the Dockerfile comes from the same commit. The build sees no
`.git` folder, so a Dockerfile that copies everything with `COPY . .` ships no
history. It sees no file your repository does not hold, such as one your
`setup` command made. A Dockerfile that reads `.git` fails. A Go binary built
inside the image carries no version stamp, the commit and time that
`go version -m` prints. If your program shows its commit, hand it over as a
build argument, such as `"build-args":{"COMMIT":"${{ github.sha }}"}`, and read
it in the Dockerfile with `ARG COMMIT`.

A file kept in Git LFS, Git's store for large files, arrives as the small
pointer file Git holds in its place. To keep a committed file out of the image,
list it in a `.dockerignore` file.

An entry whose `dockerfile` or `context` holds `..` fails before the build,
since such a path could name a file outside the commit.

The writable-folder check starts the image offline, as its own user and for
its own platform, and runs `test -d <path> -a -w <path>` for each folder. The
image must therefore hold a `test` command, and the runner must be able to
start an image of that platform. A folder that is missing or that the user
cannot write fails the image, and so does an image the runner cannot start.

The template hands five outputs to the job that called it.

| Output | What it holds |
|---|---|
| `digests` | Each pushed image with its digest, as `{"<name>": "<registry>/<name>@sha256:..."}`, so a later job can tag or deploy exactly what was checked |
| `coverage` | The statement coverage of all your modules' tests together, in percent, whether or not it met the floor and even when a test failed. With several shards it comes from every shard's profiles joined. It is empty only when no test run wrote a coverage profile, such as when no module compiled |
| `base-images` | The base images each image was built on, each with the digest its registry served, as `{"<name>": [{"reference", "digest"}]}`; the list comes from the record of pulled images that Docker writes during the build, and an image whose record cannot be read lists none, and its log says so without failing the run |
| `stored-digests` | The sha256 of each image tarball and SBOM the image job stored, as `{"<name>": {"image": "sha256:...", "sbom": "sha256:..."}}`, on a pull request too. An image that failed a gate or is marked `push: false` has no `image` key, since its tarball, the file that holds an image, is not saved. [Checking a stored image yourself](#checking-a-stored-image-yourself) shows how to use it |
| `gates` | Each job's result and the report's verdict, as `{"gates": {...}, "verdict": "pass"}` or `"fail"`. The keys of `gates` are the jobs `source`, `build`, `coverage`, `govulncheck`, `image`, `security`, `push` and `sign`, with `stored-sboms` as `failure` beside them when a stored SBOM is not the one the image job reported. Each other value is the result GitHub gives that job: `success`, `failure`, `cancelled` or `skipped`. GitHub gives the build job one result for all its shards together, so `build` is one key however many shards run. The verdict is `fail` when a job ended other than `success` or `skipped`, a scan left no findings file, or a finding stops the run |

The kit's own `ci.yml` calls the template this way and tags the pushed digest
with the release version. A block's `publish-block.yml` calls it the same
way, at its own release, with a `github-packages` or an `ecr` login, whichever
registry the block's caller names. For a caller that names no registry it asks
for no push, so the template only builds and checks. Its publish job gives the
block's pushed digest the release version, once the signature verifies as
this template's, and [block-checks.md](block-checks.md#where-ci-runs-it) says
what a block's caller grants.

Every repository is linted with the kit's settings in
`security/golangci.yml`. A `.golangci.yml` in your repository is not read.

No input loosens a scan. A run that should report a finding always fails until
the code is fixed or the finding is accepted as "Accepting a finding you cannot
fix yet" below shows.

## Splitting slow tests across runners

A test run that takes longer than its test timeout fails the build job. This
happens most often when `race: true` runs the tests under Go's race detector.
A `setup` input of `echo "GOFLAGS=-timeout=45m" >> "$GITHUB_ENV"` raises the
timeout for the build job's later steps, since writing to the file that
`GITHUB_ENV` names is how a step hands a variable to the steps after it. A
higher timeout lets the run pass, but it still takes as long on one runner.
Instead, set `test-shards`
to the number of runners to split the tests across. Each runner is called a
shard: a copy of the build job that runs on a runner of its own at the same
time as the others. GitHub runs at most 256 copies of one job, so that is the
upper limit. A good first value is the run's current test
time divided by the time you want, rounded up. Added to the example above, the
line below splits the tests across four runners.

```yaml
    with:
      test-shards: 4
```

Every shard does what the build job does on one runner, the `setup` command
and the frontend builds included, so a timeout `setup` writes to `GITHUB_ENV`
holds on each. Only the first shard builds, vets and lints, since the result is
the same on every runner. Each shard splits every Go module on its own: it
lists the module's top-level test names, sorts them and takes one name in
every `test-shards` names. With four shards, shard 1 takes the first, fifth
and ninth names, shard 2 the second, sixth and tenth, and so on. The split is
the same on every run, but it counts tests, not their time, so one shard can
take longer than another.
A test's subtests run with it. A shard that gets none of a module's tests still
writes a coverage profile for it, with every statement uncovered. Every shard
runs to its end when another fails, so one run names every failing test.

Listing the test names runs each test binary once with `-list`, and Go runs a
package's `TestMain` before it lists. A `TestMain` that starts a database or a
container therefore starts it once more per package in each shard. Each shard
also hands its test names to `go test` as one argument, which Linux caps at
128 KiB. A module with many thousands of tests can pass that limit, and the
build job then fails with "argument list too long". Move some of its packages
into a Go module of their own, since each module's names are passed apart.

A check is the result GitHub shows for each job on a pull request. A branch
rule, the repository setting that holds a pull request back until the checks
it names pass, names each check in full: the id of your job that calls the
template, a space, a slash, a space and the template job's name. With the `go`
job of the example above and one shard, the build job's check is
`go / build and test`. With four shards there are four checks,
`go / build and test 1` to `go / build and test 4`, and no check named
`go / build and test`. A rule naming the build job must therefore list each
shard's check, and must change whenever `test-shards` does. The coverage job
has one check whatever the number of shards, `go / coverage`. It judges only
what the shards leave to it, the floor and the `spec.reaches` entries described
below. It runs after a failed shard too, so it can pass with a failing test and
cannot stand in for the shards' checks.

Each shard uploads its coverage profiles as an artifact named after its
number, `ci-go-coverage-1`, `ci-go-coverage-2` and so on, even when one of its
tests failed. The coverage job downloads every one, joins them, counts a
statement as covered when any shard covered it, and judges your floor once, so
the figure is the same as one runner would report.

The same artifact carries what a mitstack block's tests reached. A block lists
the hosts it calls under `spec.reaches` in its manifest, and
[`kittest.RunRecordingEgress`](testing.md#recording-the-hosts-your-tests-call)
compares that list with the hosts its tests called. An unlisted host fails the
shard that called it. An entry a shard's tests did not reach goes into that
shard's report, and the coverage job judges the reports of each package
together:

- An entry that any shard reached passes.
- An entry that no shard reached fails the job, with the line a run on one
  runner prints.
- A shard that handed over no report of a package another shard reported fails
  the job, named by its number. A test that panics or runs into its timeout
  ends the run before the report, so its shard is named here too.
- When a shard's test failed, or `-skip` or `-short` left tests out, the job
  says so and judges none of that package's entries. A run on one runner
  leaves them unjudged too.

A module that never calls `RunRecordingEgress` is not judged.

The two halves come from two places: your `go.mod` picks the `kittest` that
writes the report, and your `uses:` line picks the workflow that joins the
reports. Name the same block-kit release in both. When the release in `go.mod`
is too old to write a report, each shard fails and says to raise it. When the
release in `uses:` is too old to join them, no unreached entry is judged and
nothing in the run says so. When block-kit's release job opens a pull request
in your repository to take a new release, it raises `uses:` and the `go.mod` at
the root alone. Raise the kit yourself in the `go.mod` of any other module
whose tests call `RunRecordingEgress`.

## Building a frontend your Go code embeds

A `//go:embed` line in a Go file names files or folders that `go build`
copies into the program, so the program can serve them without reading the
disk. A Go program that serves its own web pages often embeds the folder its
frontend build writes, such as `//go:embed all:ui/dist`, where `all:` also
takes files whose names start with `.` or `_`. That folder is build output, so
your commit leaves it out, and the Go build would fail on a pattern matching
no files. The build job therefore builds each such frontend after your `setup`
command and before the Go build, with no input to set.

1. The job reads the `//go:embed` lines of your Go files, leaving out those
   under `testdata` and `vendor`.
2. For each embedded folder your commit lacks, or holds only as files whose
   names start with `.` or `_`, it looks for a `package.json` in the
   embedded folder's parent, then in each folder further up. The search
   includes the root folder of the Go module holding the embedding file, and
   goes no higher. The first `package.json` it finds marks that folder's
   frontend. Say your repository has a module in `web/` whose `web/main.go`
   embeds `all:ui/dist`, and
   `web/ui` holds a `package.json`: the frontend is `web/ui`. When no
   `package.json` sits between the embedded folder and the module root, the
   job logs the folder and skips it, and the Go build then fails on the embed
   that matches no files.
3. It sets up one Node version for every frontend. The job takes the
   frontends in the order git lists the Go files that embed them, which is
   sorted by path, and reads
   the Node version from the first frontend only. The first of these that
   exists decides: the first frontend's `.nvmrc`, then its `.node-version`,
   then an `.nvmrc` at your repository's root, then a `.node-version` there,
   then the Node version the first frontend's `package.json` names under
   `volta.node`, `engines.node` or `devEngines.runtime`. With none of those
   it uses Node 24. The job turns off the package cache that Node's setup
   step offers, so each run downloads the frontend's packages afresh.
4. In each frontend it runs `npm ci` when a `package-lock.json` or
   `npm-shrinkwrap.json` is there, and `npm install` otherwise, then
   `npm run build`. A `pnpm-lock.yaml` or `yarn.lock` does not count as a
   lockfile here, so a frontend holding only one of those gets `npm install`.
5. It fails in these cases, and each message names the files it knows of.
   - When the `package.json` is not valid JSON, the message names that
     `package.json` and the frontend's folder.
   - When the `package.json` has no `build` script, the message names it and
     lists each embedded folder with the Go file that embeds it.
   - When `npm ci` or `npm install` fails, the message names the frontend's
     folder. When `npm run build` fails, it names the frontend's
     `package.json`.
   - When the build left an embedded folder without a file whose name starts
     with neither `.` nor `_`, the message names that folder and the Go file
     that embeds it.

The job also builds a frontend whose folder your commit holds only as files
whose names start with `.` or `_`, such as a placeholder `.gitkeep`. `all:`
would embed such a file, but the folder holds no built frontend to serve. The
job never rebuilds an embedded folder that already holds a file whose name
starts with neither `.` nor `_`, whether your commit holds it or your `setup`
command wrote it. The script `scripts/embedded-frontends.sh`, in block-kit's
repository, does the finding and the building. The frontend the build job
builds never reaches your image, since the image job builds from your commit
alone. A `Dockerfile` that serves the frontend therefore builds it itself,
usually in an earlier `FROM node` stage whose output a later stage copies.

## Building another repository

A caller can build a repository other than its own, such as a service that
builds its users' apps. It names the repository and its ref, and a route that
exchanges the run's identity for a token reading that one repository.

```yaml
jobs:
  go:
    uses: mitstack-eu/block-kit/.github/workflows/ci-go.yml@v1.2.3
    permissions: {contents: read, packages: write, id-token: write}
    with:
      repository: example/app
      ref: 0123456789abcdef0123456789abcdef01234567
      checkout-token-url: https://example.com/checkout-token
      checkout-token-audience: https://example.com
      images: '[{"name":"app","dockerfile":"Dockerfile","context":"."}]'
```

The source job asks GitHub for the run's identity token for that audience, posts
it to the route with `{"repo": "<owner>/<name>", "purpose": "checkout"}`, and
reads `token` from the answer. It clones the commit with that token, which
reaches git only through its environment, so neither the checkout nor the
artifact holds it. The commit then travels to every other job as the
artifact `ci-go-source`, with its git history, so no job that runs the
repository's code holds the run's identity.

A route that is empty, is no https address, or gives no token fails the source
job and names the route.

## What stops a run

Each scanner's report is judged by `security/securitygate`, a small Go program
in the kit, against one stop rule per scanner.

| Scanner | What stops the run |
|---|---|
| gitleaks | Any secret in the commits a pull request, merge queue entry or push to the default branch brings; on any other run, every commit since the head left the default branch |
| osv-scanner | Any known vulnerability in a locked dependency |
| govulncheck | A vulnerable function your code calls; a vulnerable package your code only imports is listed in the report and does not stop the run |
| Trivy, image | A vulnerability with a fix, a licence Trivy puts in its forbidden category such as AGPL-3.0, and any secret |
| Trivy, settings | A high or critical misconfiguration, such as a privileged Kubernetes container |
| Semgrep | Any finding of the kit's Go and shell rules in `security/semgrep`, in code outside test files |
| zizmor | A medium or higher finding in a workflow, even one a `zizmor: ignore` comment in the workflow silences, and a finding whose severity is none of zizmor's known levels |

A scanner that writes no report fails its job too, and so does one that exits
with an error. So does one that reads no file while your repository holds files
it should read, since such a pass would prove nothing. A repository that holds
no file zizmor reads passes the zizmor scan.

zizmor reads the workflows in `.github/workflows`, `.github/dependabot.yml`,
`.pre-commit-config.yaml` and `.pre-commit-hooks.yaml` at your repository's
root, and every `action.yml` in any folder. It reads such a file even when your
`.gitignore` lists it.

A `uses:` line must name a full commit SHA, save a call to block-kit, which
may name a release tag such as `v1.2.3` instead. A rule on the kit's
repository stops anyone moving or deleting such a tag. zizmor's own settings
cannot tell a tag from a branch, so `scripts/scan-source.sh` runs it twice.
The first run, with the kit's `security/zizmor-config.yml`, accepts a call to
block-kit at any ref and requires a full commit SHA everywhere else. The
second, with `security/zizmor-kit-refs.yml`, lists each call to block-kit not
pinned by commit, and the scan fails each one whose ref is not
`v<major>.<minor>.<patch>`. A call to block-kit at any other ref, such as a
branch or `v1.2.3-rc1`, stops the run with a line like
`FAIL: zizmor zizmor:unpinned-uses on .github/workflows/ci.yml (high)`.

A file zizmor cannot load stops the run, and the job log names the file and the
reason. Only such a file does: a key zizmor does not know, in a workflow it can
otherwise load, stops nothing. The kit pins zizmor's version in
`security/tools.pin`. If GitHub accepts a workflow that version cannot load,
your run stays stopped until you change the file or the kit takes a newer
zizmor.

Semgrep keeps its own default of leaving test code out. It reads no file
ending in `_test.go` and nothing under a folder named `test` or `tests`. Keep
code that ships out of such folders, since Semgrep never reads it there. A
file Semgrep could only partly read stops the run as any other Semgrep error
does.

Trivy's settings scan skips every folder named `testdata` or `tests`, at any
depth, since test fixtures hold settings written to fail on purpose. Keep
settings that ship out of such folders.

osv-scanner reports every vulnerable module your Go modules require, whether
or not your code calls it. govulncheck alone judges whether a call reaches the
vulnerable function.

### Judging a finding against the base commit

A repository that ships another project's binaries or settings cannot fix
their findings itself. For such a repository the image gates and the settings
scan can stop a change only when it makes things worse. They compare the
change with its base commit, the commit the change starts from:

| Event | Base commit |
|---|---|
| Pull request | The pull request's base commit |
| Merge queue entry | The queue's base commit |
| Push to the default branch | The commit the branch pointed at before the push |

Any other run has no base commit, so every finding stops as usual. That covers
a manual run, a run building a named repository or ref, and a push to any other
branch, whose author chose the commit it moved from.

A finding names a rule, such as a CVE ID or a Trivy check ID, and the artifact
it sits in: a binary in the image, the operating system's packages, or a
settings file. A finding is carried when the base commit's scan held the same
rule in the same artifact. A carried finding is recorded and does not stop the
run. Every other finding stops as before, which is what "strict" means below.

With `judge-images-against-base` set, the image job also builds each image
from the base commit's files and scans it the same way. A vulnerability is
carried when the same package of the same binary path, or of the operating
system, held the same ID at the base. A raised binary therefore stops on each
ID the version it replaces did not hold, and an added binary stops on every
fixable finding.

A package in any language is also carried when it sits in the layers of the
base image the final image starts from, and that image comes from another
project. The `FROM` line must pin it by its digest, as in
`FROM node:22@sha256:<digest>`, and no part of its image path may be your
repository's owner. A mirror or proxy path such as
`harbor.example.net/proxy/ghcr.io/<owner>/base` therefore counts as your
owner's own image. Such a package is carried when the image built from the
base commit held the same ID in the same package, also within the layers of
its own pinned base image. A raise of the pin therefore stops on each ID the
old base image did not hold. The gate reads the base image's layers from
Docker's image store, pulling the image by its digest for the platform of the
image it built. If that pull fails, the base image's layers stay strict, and
the log says so.

A file your `Dockerfile` downloads from another project is carried in the same
way when its origin shows at both commits. Fetch it with `ADD` and pin its
checksum, as in
`ADD --checksum=sha256:<digest> https://dl.k8s.io/release/v1.35.0/bin/linux/amd64/kubectl /usr/local/bin/kubectl`.
The build then records the URL and the digest, and the gate copies the file
Trivy reports out of each image. A finding in that file is carried when its
bytes match a download the build recorded, at the head and at the base, and
the base held the same ID in the same package. These cases keep it strict:

- a `curl` inside a `RUN` step, which records nothing
- a file changed after its download, which no longer matches
- a URL with your repository's owner in its path or host, such as
  `https://github.com/<owner>/app/releases/...` or
  `https://<owner>.github.io/...`, since that is your own release
- every download of a `Dockerfile` holding one `ADD` without `--checksum` whose
  source is a URL or a variable such as `${TOOL_URL}`, since a variable can
  name a URL that serves whatever it holds on the day

These stay strict:

- a binary whose Go module is declared in any `go.mod` your repository tracks,
  at the head or the base, wherever it sits, even when it was downloaded
- a binary whose Go module path names your repository's owner, such as another
  of your own repositories, since its code is your own as well
- a package of no shown origin: a file whose report names no Go module it was
  built from, outside the base image's layers, that is no download pinned by its
  checksum at both commits, since only a `go.mod`, a base image or a recorded
  download tells the gate which code comes from another project
- every package in the layers of a base image named by its tag alone, since the
  base commit's build would pull whatever that tag names on the day, or of a
  base image your repository's owner publishes
- an image with `build-args`, since those come from your workflow at the head
  and the base build would take them too
- every image of a repository that declares no Go module, since nothing then
  tells its own binaries from another project's
- a prebuilt image, and every licence and secret

With `third-party-files` set, the settings scan also scans the base commit's
files. The command runs in the base commit's files, from their root, and
prints paths relative to that root. A repository whose rendered charts each
start with a fixed header line could list them with
`grep -rlE '^# Rendered from the [a-z-]+ chart' charts`. A finding in a listed
file is carried when that file held the same ID at the base, however many
places in the file now break that rule. A file the command does not list stays
strict. So does a listed file the change adds, since a settings finding is
fixed by editing the file, not by waiting for a release.

Both inputs live in your workflow file, which the change itself may edit. Keep
that file under review, for example through a code owner, since a change to
either input changes what may carry.

Each image finding names in the findings file the `layer` that added it. Each
carried finding stays in the findings file with `carried` set, the job log
names it on a `carried:` line, and `security-report.json` counts it per
severity. When the base cannot be built, scanned or listed, the job log says so
and every finding stops. An image that no longer builds has one more way, which
the next section describes.

#### When the base commit no longer builds

A base commit can stop building although nobody changed it, for example when a
download its `Dockerfile` names disappears. The image job then looks for the
image that commit published when it was pushed to your default branch, and
scans that one instead.

The job accepts the published image only when its signature proves where it
came from. All of this must hold:

- The signature verifies for the digest the job scans. It comes from this
  template, called by your repository, on a push of the base commit to your
  default branch. The tag only finds the digest and proves nothing.
- The template that signed it is release v0.135.0 or newer, and not newer than
  the one running. Older releases could sign an image an earlier run had
  pushed, without checking which commit that run built. Such an image keeps its
  earlier signature, so releases v0.127.1 to v0.134.0 count only when the
  registry lists exactly one signature. For these releases that list counts only
  from the `ghcr.io` packages of your repository's own owner, whose name comes
  from GitHub and not from the pull request. An image you publish elsewhere
  stays strict for them.
- No workflow file at the base commit that calls a reusable workflow names a
  `ref` or a `repository`, the two inputs that make the template build another
  commit. Such a file may call only this template or another workflow file of
  the same commit, and every key in it called `with` must list something on the
  lines below it. A variable called `REF` under `env` is allowed, but one
  called `WITH` is not.
- The check can read every workflow file at that commit. It reads plain block
  style, with each key and its value on one line and scripts under `|` or `>`.
  Any other form is refused, such as a quoted key, a `{ }` mapping with content,
  an anchor or a tab. A link in place of a file is refused too.

When any part is missing, unreadable or different, the job log says which one
and every finding stops. The job logs in to `ghcr.io` only, so a private image
in another registry cannot be read and stays strict.

The rules above on what stays strict also hold for a published image. One group
of findings carries from a built base only. It is a finding in a package that is
neither an operating system package nor in another project's Go binary, and that
came with the base image or a pinned download. Only a build records where such a
package came from, so with a published image that finding stops.

The signature names the commit but not the image, so another image of the same
commit could stand in this one's place. Two people could arrange that:

- Someone who can write to your packages can move the other image, with its
  signature, to this image's name.
- Someone who opens a pull request can change the image's `name` or its
  `registry` in the workflow file. They can also change its `dockerfile` or
  `context`, so that a base commit which still builds fails and the published
  image is read instead. The same file decides whether this gate runs at all, so
  keep it under review.

The most either could do is carry a finding in another project's software which
that other image held under the same ID, in the same file or the operating
system, and in the same package. A finding in your own binaries, a secret or a
licence is never carried.

Releases v0.127.1 to v0.134.0 leave more room to someone who can write to your
packages. They can put any image the same release signed under the commit's tag,
even another repository's, and have the push job run again, which signs it. When
they then take the earlier signature off the registry's list, the image looks as
if it was signed once, although it was built from something else.

Even then the image carries no other finding than those described above.

## Accepting a finding you cannot fix yet

The scanners read ignore files and inline ignore comments from the tree they
scan, so a pull request could hide its own finding. Such a file or comment is
called a silencer here. The security job fails a repository that tracks a
silencer: a file such as `.gitleaksignore`, `.trivyignore`,
`trivy-secret.yaml` or `.semgrepignore`, or a `trivy:ignore` or
`tfsec:ignore` comment. A `//nolint` comment in a Go file counts too, since
the linter golangci-lint drops the finding it marks. The check reads the text
alone, so it also refuses `//nolint` inside a Go string. Fix what the linter
reports, because no exception accepts a lint finding.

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
decision. An entry for a Trivy settings finding may expire at most one year
ahead, so it is renewed each year.

With `refuse-fixable-exceptions` set, an entry for a vulnerability that would
stop the run is refused once a released version of the package fixes it, and
the log names that version. A fix that exists only as a commit does not count.

## Scanning a repository with no Go

A repository with no Go code calls the security workflow alone. It runs the
same source scanners and silencer check, and writes its own
`security-report.json`, which names the commit and repository the scans read.
It takes these inputs.

| Input | What it sets | Default |
|---|---|---|
| `report` | Write `security-report.json` from these scans; `ci-go.yml` turns it off and writes one report for its whole run | `true` |
| `ref` | The commit, branch or tag to scan in place of the run's own | Empty |
| `source-artifact` | An artifact of the same run holding `source.tar`, a checkout packed with its whole git history as `scripts/fetch-source.sh` writes it, scanned in place of your repository. `ci-go.yml` hands its `ci-go-source` artifact over this way | Empty |
| `runs-on` | The runner labels of every job, as a JSON list | `["ubuntu-latest"]` |
| `refuse-fixable-exceptions` | Refuse an exception for a vulnerability that would stop the run once a released version fixes it | `false` |
| `third-party-files` | A shell command, run in the base commit's files, that prints one per line the settings files your repository takes from another project | Empty |

```yaml
jobs:
  security:
    uses: mitstack-eu/block-kit/.github/workflows/security.yml@v1.2.3
    permissions: {contents: read}
```

## Adding your own image scans to the report

A repository that installs another project's images scans them in a job of its
own. That job can add its findings to the template's `security-report.json`, so
one report covers the whole run.

1. Scan each image with the kit's `scripts/scan-image.sh`, setting
   `FINDINGS_FILE` to a path that ends in `.findings.json`. Give each image a
   file name of its own.
2. Give the script a second argument, the image your base commit installed in
   this one's place. A finding both images hold is then marked `carried` and does
   not stop the run. Give the same image twice when your change leaves it alone.
   Without a second argument, every finding stops the run. Your
   `security/exceptions.yaml` does not apply to this scan. The script itself
   accepts one advisory, GO-2026-5932, in an OpenTofu provider binary that holds
   none of the vulnerable code, and marks it `excepted`.
3. Upload the files as an artifact, even when the scan refused an image. Its
   name starts with `findings-` and differs from the template's own, which are
   `findings-govulncheck`, `findings-trivy-image` and one per source scanner,
   such as `findings-semgrep`.
4. Make the job that calls the template wait for yours with `needs`. The report
   job reads the artifacts the run holds when it starts, and it waits only for
   the template's own jobs.

The example raises a proxy from 3.0.0 to 3.1.0. It checks block-kit out into
the folder `block-kit`, at the release the template is called at, and installs
Go because the script builds the program that judges the findings.

```yaml
jobs:
  installed-images:
    runs-on: ubuntu-latest
    permissions: {contents: read}
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          repository: mitstack-eu/block-kit
          ref: v1.2.3
          path: block-kit
          persist-credentials: false
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: block-kit/go.mod
          cache: false
      - env:
          IMAGE: registry.example.com/proxy:3.1.0
          PREDECESSOR: registry.example.com/proxy:3.0.0
          FINDINGS_FILE: ${{ runner.temp }}/findings/proxy.findings.json
        run: |
          docker pull "$IMAGE"
          docker pull "$PREDECESSOR"
          bash block-kit/scripts/scan-image.sh "$IMAGE" "$PREDECESSOR"
      - uses: actions/upload-artifact@043fb46d1a93c77aae656e7c1c64a875d1fc6a0a # v7.0.1
        if: ${{ !cancelled() }}
        with:
          name: findings-installed-images
          path: ${{ runner.temp }}/findings/*.findings.json
          if-no-files-found: error
  go:
    needs: installed-images
    if: ${{ !cancelled() }}
    uses: mitstack-eu/block-kit/.github/workflows/ci-go.yml@v1.2.3
    permissions: {contents: read, packages: write, id-token: write}
    with:
      images: '[]'
```

The report then lists each image under `scanned_images`. The images the template
builds are listed there too, each by its `name`.

What a list holds depends on who scanned the image. The list of an image you
scan with `scripts/scan-image.sh` holds the vulnerabilities that have a fixed
version, and the secrets. An empty one can therefore belong to an image with a
vulnerability nobody has fixed yet. The list of an image the template builds
holds the vulnerabilities without a fixed version and the licences as well.

```json
"scanned_images": [
  {
    "image": "registry.example.com/proxy:3.1.0",
    "findings": [
      {
        "tool": "trivy-image",
        "rule": "trivy:CVE-2026-1234",
        "object": "stdlib@v1.26.0",
        "severity": "high",
        "stops": true,
        "excepted": false,
        "fixed": "1.26.1",
        "artifact": "usr/local/bin/proxy",
        "carried": true,
        "layer": "sha256:192ef72f2d77ba1ab2ecf129e48326122398b53a3b67f8b5301e97c807a02eb3"
      }
    ]
  }
]
```

A finding with `stops` set fails the report job unless it is also `carried` or
`excepted`. So an image your job refuses over a finding fails the report job as
well, and that job's log names the image and the finding.

The `if` on the `go` job lets the template start after your job refused an image,
so the report is still written. When the template also pushes images of your own,
make the push depend on your scan job, so a refused image stops the push too:

```yaml
    with:
      push: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.installed-images.result == 'success' }}
```

An image Trivy did not finish scanning has no file, and the report cannot tell
that one is missing. Your job fails in that case, so make it a required check
beside the template's.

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

## Checking a stored image yourself

One job of a run cannot see how another job made a file, so a job that uses a
stored image should prove it is the one the gates passed. The image job stores
each image as a tarball in the run's `ci-go-images` artifact, which GitHub
keeps for one day. The digest reaches your job as an output of the image job,
apart from the artifact, so changing the artifact does not change the digest.
The script in your `extra-check` input runs inside the image job, so the
digests do not protect you from one that sets out to change the files or the
output. Name only a script you trust.

For an image named `app`, the output looks like this:

```json
{
  "app": {
    "image": "sha256:254eddf15d9534e3b20c55469077aa2f24f167aa4b897a36381d3e251e4829c2",
    "sbom": "sha256:ff1b2d95440b441b0bcea089c776669531f6bf88861b40c5dceb771820076173"
  }
}
```

The push job compares the `image` digests and the report job the `sbom` ones.
Neither comparison has an input that turns it off. To check an image in a job of
your own, such as one that starts it for a test:

1. Add the job to the workflow that calls the template, with `needs` naming the
   calling job, here `go`.
2. Download the `ci-go-images` artifact.
3. Read the image's digest from `needs.go.outputs.stored-digests`.
4. Compare it with the sha256 of `<name>.tar`, and stop when they differ or the
   output holds no digest.

```yaml
  use-image:
    needs: go
    runs-on: ubuntu-latest
    steps:
      - uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2
        with:
          name: ci-go-images
          path: ${{ runner.temp }}/images
      - env:
          STORED_DIGESTS: ${{ needs.go.outputs.stored-digests }}
        run: |
          reported=$(jq -er '.app.image' <<<"$STORED_DIGESTS")
          stored="sha256:$(sha256sum < "$RUNNER_TEMP/images/app.tar" | cut -d' ' -f1)"
          echo "app: the stored image is $stored, and the image job reported $reported"
          [ "$stored" = "$reported" ]
          docker load -i "$RUNNER_TEMP/images/app.tar"
```

This digest is the sha256 of the tarball. It differs from the one in the
`digests` output, which names the image in the registry once it is pushed.

## Where each part lives

| Part | File |
|---|---|
| The template and its jobs | `.github/workflows/ci-go.yml` |
| Fetching another repository's commit | `scripts/fetch-source.sh` |
| The source scanners on their own | `.github/workflows/security.yml` |
| The SBOM rescan | `.github/workflows/scan-sbom.yml` |
| The Go version the build and govulncheck jobs install | `scripts/go-version-file.sh` |
| Finding and building each frontend the Go code embeds | `scripts/embedded-frontends.sh` |
| Building, vetting, linting and testing, or testing one shard's share | `scripts/build-go.sh` |
| The coverage floor, judged on every shard's profiles joined | `scripts/join-coverage.sh` |
| The `spec.reaches` entries no shard's tests reached | `scripts/join-reaches.sh` |
| Each source scanner's run | `scripts/scan-source.sh` and `scripts/scan-govulncheck.sh` |
| The image build, scan, SBOM, writable folders, base images and stored digests | `scripts/image-gates.sh` |
| The comparison of a stored file with its digest | `compare_stored` in `scripts/template-lib.sh` |
| The push, the private check, the login and the signature | `scripts/push-images.sh`, `scripts/registry-login.sh` and `scripts/sign-images.sh` |
| The silencer check | `scripts/refuse-silencers.sh` |
| The proof that a published image was built from the base commit | `published.go`, `signer.go`, `reused.go` and `owncommit.go` in `security/securitygate`, which `published_base` in `scripts/image-gates.sh` calls |
| The stop rules, the exceptions and the report | `security/securitygate`, in `judge.go`, `exceptions.go` and `report.go` |
| The pinned tools and the scanners' own settings | `security/tools.pin` and the other files in `security/` |
