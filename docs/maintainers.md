# Maintaining the kit

This page is for people who change block-kit itself. It says how to test the kit, how a
merge becomes a release, and how that release reaches the blocks. As a block author you
need only the two sections on [comments](#judging-the-comments-in-a-pull-request) and
[waits](#judging-the-waits-a-pull-request-adds).

The drawing shows that a merge into `main` releases the kit by itself, and that the
blocks then get a pull request without anyone asking. It was read from
`.github/workflows/ci.yml` and `open-kit-bumps.yml`.

```mermaid
flowchart TD
    dev([You])
    pr[Pull request]
    main{{main of block-kit}}
    images[Checked and signed images,<br/>tools and egress guard]
    release[Release job]
    tag[New kit tag]
    bump[Bump job]
    blocks[Block repositories]
    dev -- opens --> pr
    pr -- merges, once the<br/>required checks pass, into --> main
    main -- builds and pushes --> images
    main -- after its tests<br/>pass, starts --> release
    release -- tags with the<br/>new version --> images
    release -- cuts --> tag
    release -- hands the<br/>new tag to --> bump
    bump -- opens a pull request in --> blocks
    blocks -- require the kit by --> tag
```

## Testing the kit

Run these from the repository's root before you open a pull request:

```sh
go vet ./... && go test ./...
go -C examples/hetzner-firewall vet ./... && go -C examples/hetzner-firewall test ./...
go run ./verify/blockverify --standalone examples/hetzner-firewall
go run ./cmd/checkimports .
```

`./...` leaves out the modules nested in the kit. Test each with `go -C <module> vet ./...`
and `go -C <module> test ./...`. CI also scans the marked ones with
`go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 -C <module> -scan package ./...`, and a
known vulnerability fails the run. That scan does not cover the kit's own module.

| Module | Why it is separate | Scanned |
|---|---|---|
| `capabilities/hetzner/robot/rescuessh` | It logs in to a rescue system over SSH | Yes |
| `capabilities/s3store` | It needs the AWS SDK for Go | Yes |
| `cmd/egress-guard` | It needs Smokescreen, a proxy | Yes |
| `helpers/healthz` | An operator on any kit release can use it | No |

**Add no other dependency.** The kit's own module takes only `golang.org/x/crypto` with
the `golang.org/x/sys` it builds on, and `golang.org/x/net`. `CLAUDE.md` gives the reason
for each. The kit may not require a module nested in itself, and a test refuses that. So
`helpers/operator` answers `/healthz` itself, and a change to that answer belongs in
`helpers/healthz` too.

### Tests that need Docker

CI runs these on every pull request and push:

| What it proves | Command |
|---|---|
| The tools image holds the right files, and its programs run | `docker build --platform linux/amd64 -f helpers/tools/Dockerfile -t block-kit-tools:ci .`, then `bash scripts/check-kit-image.sh block-kit-tools:ci` |
| The egress guard's image works | `docker build --platform linux/amd64 -f cmd/egress-guard/Dockerfile -t egress-guard:ci .`, then `bash scripts/check-kit-image.sh egress-guard:ci` |
| The sign-in route and the TLS route work in a real Caddy | `CADDY_IMAGE=caddy:2 go test -tags edgecaddy -run '^TestEdge_' ./helpers/dockerhost` |
| The Docker host's telemetry collector accepts its settings | `go test -tags telemetrycollector -run '^TestTelemetryCollector_' ./helpers/dockerhost` |
| A Kubernetes cluster starts on both kinds of Docker engine | `go test -tags k3scluster -run '^TestK3sCluster_' ./helpers/k3stest` |

The last one needs an engine that allows privileged containers, on a machine with
cgroup v2. It starts and removes a second engine by itself.
`check-kit-image.sh` fails on an image name it does not know, so a new image needs its
own checks there.

### Files that a test compares

| When you change | Do this in the same commit |
|---|---|
| The manifest's Go types in `contract` | `go run ./cmd/manifest-schema > contract/manifest.schema.json` |
| `manifest.yaml` or `block.go` of the example | Change the same code in the README |
| The Go release | Follow [Moving the kit to a new Go release](kit-go-release.md) |
| The image scan | Read [Scanning another project's image](kit-image-scan.md) |

## Release

Every push to `main` that changes a file cuts the next patch version, such as v0.4.4
after v0.4.3. A line of its own in a commit message changes that:

| Line | Result |
|---|---|
| `kit-release: minor` | Raises the minor version, so v0.4.3 becomes v0.5.0. Use it for every change that breaks the Go API |
| `kit-release: major` | Refused while the newest version starts with v0. Go never lets a published version be used again, so v1.0.0 is cut by hand |

The required `test` job tries the release on a pull request, so a refused line fails
before the merge. Try it yourself with:

```sh
bash scripts/release-block-kit.sh --dry-run --base origin/main --head HEAD
```

The release job then takes these steps:

1. It works out the next version.
2. It checks the signatures of the tools image and the egress guard's image, and tags
   both with that version.
3. It pulls the tools image without a login. **GitHub makes a new package private**, so
   this fails until an owner makes the package public in its settings. Then run the job
   again. Make a new egress guard package public too: no step checks that one.
4. It copies every file out of the published tools image.
5. It cuts the kit's tag, and then the tags of the nested modules that changed.

A run that failed or was skipped loses nothing. The next push, or a manual start of the
workflow on `main`, cuts the release that is due.

The tag sits on a commit that `main` does not hold. That commit writes the tools image's
digest into `tools.Image`, which is empty on `main`. So a block must require a kit tag,
never a commit of `main`.

The modules `rescuessh`, `healthz` and `s3store` have tags of their own, such as
`helpers/healthz/v0.1.0`, by the same rules. The first tag of the kit, and of each such
module, is cut by hand. `release-block-kit.sh --module <path>` releases one module.

## How a release reaches the blocks

A new tag changes nothing until a block's `go.mod` requires it. So the `bump` job opens
a pull request in every repository that requires an older kit, and it merges by itself
once that repository's checks pass. A red check keeps it open for a person.
[How a kit release is offered to the blocks](kit-bumps.md) gives the conditions, the
tokens it uses, and what to do when it fails.

## Judging the comments in a pull request

A pull request fails when a comment it adds holds an issue key or points at a line of a
file, or when a file it touches has too many comments.
[The comment check](comment-and-wait-checks.md#the-comment-check) gives the limits. In
the kit, run:

```sh
base="$(git merge-base origin/main HEAD)"
go run ./cmd/commentcheck -base "$base" .
```

## Judging the waits a pull request adds

A pull request fails when it adds a fixed sleep or a timer that asks again and again.
Wait for a signal instead. Where there is none, a call from mitstack answers pending, and
other code uses the waiter that the other side's own client library provides.
[The wait check](comment-and-wait-checks.md#the-wait-check) shows how to choose, what is
refused, and what a reviewer must check. In the kit, run:

```sh
go run ./cmd/checkpolls -base "$(git merge-base origin/main HEAD)"
```

## Board keys and test order

The job `block / delivery` fails a pull request whose code comes before its tests, or
whose issue keys are not claimed on the board. After a merge, `record delivery` marks
those issues as delivered. Both run commands of `mitstack-eu/plain-delivery`, at the
releases that `ci.yml` names. `publish-block.yml` runs the same release of `pr-delivery`
for blocks, so change that number in both files.
