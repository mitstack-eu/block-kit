# Building and testing in the Go CI

This page is for a maintainer whose repository calls
[the Go CI template](ci-template.md). It covers which Go is installed, how slow
tests are split, how a web frontend inside a Go program is built, and how you
build a repository other than your own.

## Which Go is installed

The template has no input for it. It installs the Go that your `go.mod` names on
its `toolchain` line, or else on its `go` line. With several modules it takes the
newest that any of them asks for. Files under `testdata` and `vendor` do not
count. With no `go.mod` left, the run fails at the step "Name the go.mod asking
for the newest Go". A repository without Go
[calls the scans alone](ci-template.md#scanning-a-repository-with-no-go).

Every module is built, vetted, linted and tested. One that holds no Go package is
skipped and named in the log.

## How the tests are split

With `test-shards` above 1, each shard is a copy of the `build` job on a runner
of its own. The first one alone builds and lints. For every module, each shard
sorts the names of the top-level tests and takes its share by turns: with four
shards, the first takes tests 1, 5 and 9. The `coverage` job joins the results
of all shards, so the figure is the same as from one runner. A failing shard
does not stop the others.

- One test always runs whole, with its subtests, so a single test over Go's time
  limit still fails. Raise the limit with this `setup`:
  `echo "GOFLAGS=-timeout=45m" >> "$GITHUB_ENV"`.
- The split counts tests, not their time, so one shard can take longer.
- A `TestMain` runs one extra time per package in each shard, because Go runs it
  before it lists the tests. One that starts a database starts it again.
- A module with many thousands of tests can fail with
  `argument list too long`. Move some packages into a module of their own.

## Building a frontend your Go code embeds

A Go program can carry its web pages inside it, with a line such as
`//go:embed all:ui/dist`. That folder is built, not committed, so the `build`
job builds it before the Go build. You set nothing.

```mermaid
flowchart TD
    embed{{Go file embeds a folder}} --> built{Does the folder already<br/>hold a real file?}
    built -- yes --> skip[Leave it as it is]
    built -- no --> find{Is there a package.json<br/>in its parent, up to<br/>the module's root?}
    find -- no --> fail[Skip it, and the Go build fails]
    find -- yes --> node[Set up Node]
    node --> run[npm ci or npm install,<br/>then npm run build]
    run --> check{Does the folder now<br/>hold a real file?}
    check -- yes --> go[Go build]
    check -- no --> stop[Fail and name the folder]
```

The drawing follows `scripts/embedded-frontends.sh`. A real file is one whose
name starts with neither `.` nor `_`, so a `.gitkeep` does not count. Files under
`testdata` and `vendor` are not read.

- **Node's version** is the same for every frontend. It comes from the first
  frontend's `.nvmrc` or `.node-version`, then from the same files at the root,
  then from `volta.node`, `engines.node` or `devEngines.runtime` in its
  `package.json`. Otherwise it is Node 24.
- **`npm ci`** runs when there is a `package-lock.json` or
  `npm-shrinkwrap.json`. A `pnpm-lock.yaml` or `yarn.lock` does not count, so
  such a frontend gets `npm install`.
- **The job fails** on a `package.json` that is not valid JSON or has no `build`
  script, and when a command fails. The message names the file or folder.

The result never reaches your image, which is built from the commit alone. A
Dockerfile that serves the frontend builds it itself, usually in an earlier
`FROM node` stage.

## Building another repository

A service that builds its users' apps can build a repository other than its own.
You host a route that trades the run's identity for a token that can read that
one repository:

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

1. The `source` job asks GitHub for an identity token for that audience, so only
   a route that expects the name accepts it.
2. It posts the token to your route with
   `{"repo": "<owner>/<name>", "purpose": "checkout"}` and reads `token` from the
   answer. A route that is missing, is not `https` or gives no token fails the
   job, which names the route.
3. It fetches the commit and hands it to the other jobs as the artifact
   `ci-go-source`, with its history. The token is in neither.

No job that runs the other repository's code holds the run's identity. The login
to ghcr.io is skipped too, so that code cannot read your private packages.
Without a `ref`, the default branch is built.
