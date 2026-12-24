# Building an OpenTofu provider from its source

This page is for the author of a block whose image carries an OpenTofu
provider, the plugin through which OpenTofu calls one cloud or service. The
kit's `build-provider.yml` workflow compiles a provider from its own source
and publishes it as a small image your `Dockerfile` copies it from. The page
covers when you need it, how to call it and how to raise the provider later.

You need it when the image scan refuses the provider the registry offers. That
provider was compiled once, with the Go and the modules of its release day, so
a flaw found in either stays in it. Only a new compile takes the fix in.

## How a provider gets into your image

1. You call the workflow with the provider's release, the commit its tag names
   and the Go to compile it with.
2. The first job fetches the release and stops when its tag names another
   commit.
3. It raises the modules you name, compiles the provider and works out its
   hash, the value that identifies its exact content.
4. It stops when your `.terraform.lock.hcl`, OpenTofu's list of the provider
   hashes it accepts, does not hold that hash. The message names the hash.
5. The second job puts the provider in an image that holds nothing else, and
   pushes it to GitHub's registry as
   `ghcr.io/<your repository>-<name>-provider`, where `<name>` is the
   provider's, such as `aws`.
6. The run's summary prints the image's name with its digest, and your
   `Dockerfile` copies the provider from there.

The first job may only read your repository. The second may write packages, so
it checks out no code and runs none of what the first one compiled. It gets
the provider as one archive file, and stops when that is another file than the
one the first job checked.

The workflow never sets who may read the package. After the first run, open the
package's settings on GitHub and check that the visibility is the one you want.
In a public package, anybody can download the provider you compiled.

## Calling the workflow

This example builds the AWS provider for a block. Save it as
`.github/workflows/provider.yml` in the block's repository, and replace
`v1.2.3` with a kit release:

```yaml
name: AWS provider
on:
  pull_request:
    paths: [.github/workflows/provider.yml, .terraform.lock.hcl]
  workflow_dispatch:
permissions: {}
jobs:
  provider:
    uses: mitstack-eu/block-kit/.github/workflows/build-provider.yml@v1.2.3
    permissions: {contents: read, packages: write}
    with:
      repository: hashicorp/terraform-provider-aws
      version: 6.75.0
      commit: 1a255867a555566ae80f4af1ccc930e775c941c7
      go-version: 1.27.5
      modules: golang.org/x/net@v0.64.0
      version-variable: github.com/hashicorp/terraform-provider-aws/version.ProviderVersion
      runs-on: '["your-large-runner"]'
```

| Input | What it holds |
|---|---|
| `repository` | The provider's GitHub repository, `<owner>/terraform-provider-<name>`. OpenTofu then knows the provider as `<owner>/<name>` |
| `version` and `commit` | The release without the `v` of its tag, and the full commit that tag names |
| `go-version` | The full Go release that compiles the provider, such as 1.27.5, since another one gives another hash. The provider's `go.mod` must accept it, since the build downloads no other |
| `modules` | The Go modules to raise first, one space apart. Leave it out when the release's own modules pass the scan. The build stops when a module you name would go down, because the release already requires a newer version |
| `version-variable` | The Go variable the provider reads its version from, which its release build sets. Look for `-X <package>.<variable>=` in the release's build files, such as `.goreleaser.yml` or a workflow under `.github/workflows/`, and give its `<package>.<variable>`. Leave it out when no build file sets one |
| `lock-file` | The path of your lock file, `.terraform.lock.hcl` by default |
| `runs-on` | The runner that compiles, as a JSON list, which you must name. The AWS provider compiles on a runner with 12 GiB of memory |
| `credential-runs-on` | The runner of the job that writes the package, as a JSON list, `["ubuntu-latest"]` by default |

A pull request from a fork builds nothing, because its run may not write
packages.

## Building the provider for the first time

1. Require the provider's exact version in your `.tf` file and run `tofu init`
   once. It writes `.terraform.lock.hcl` with the hashes of the registry's
   package.
2. Commit that file with the workflow above and open a pull request. The first
   job stops and prints the hash of its own build, which starts with `h1:`.
3. In this provider's entry of the lock file, replace every hash with that one,
   so that OpenTofu accepts your build and refuses the registry's package. Keep
   it on a line of its own, as `tofu init` wrote it, and leave the entries of
   other providers alone. The build refuses a lock file with a `/* */` comment.
4. Push. The run now publishes the image and prints its name for the
   `Dockerfile`.

## Copying the provider into the image

Name the image the summary printed in a stage of your `Dockerfile`, and copy it
into the folder OpenTofu reads plugins from. The image holds the provider at
the path OpenTofu expects below that folder. The second `FROM` names the
opentofu-operator image your block already builds on, which
[Checks for an OpenTofu-only block](block-checks.md#checks-for-an-opentofu-only-block)
describes:

```dockerfile
FROM ghcr.io/your-org/your-block-aws-provider@sha256:<digest> AS provider

FROM <the opentofu-operator image>
COPY --from=provider --chown=10001:10001 / /var/cache/tofu-plugins/
```

`10001:10001` is the user and group the opentofu-operator image runs as. It must
own the copied folders, because OpenTofu writes any other provider of your
module beside this one. A block built on another image names that image's user,
and copies into the folder its OpenTofu settings name as `plugin_cache_dir`.

To pull a private package, the job that builds your image needs
`packages: read` and a login to `ghcr.io`. The kit's `publish-block.yml` logs
in for an OpenTofu-only block, and the `packages: write` its caller already
grants covers the reading.

## Raising the provider's version

1. Set the new version in your `.tf` file, in the lock file and in the
   workflow's `version`, and set `commit` to the commit the new tag names.
2. Open the pull request. The first job stops and prints the new hash, which
   starts with `h1:`.
3. Put that hash in the lock file in place of the old one and push. The run
   now publishes the image and prints its name.
4. Put that name in the `Dockerfile` and push again.

The image records no build time and no file owner, so the same inputs are meant
to give the same digest in every run. Start the workflow by hand to compare.

## Where each part lives

| Part | File |
|---|---|
| The two jobs, their inputs and the push | `.github/workflows/build-provider.yml` |
| The fetch, the compile, the hash check and the archive | `scripts/build-provider.sh` |
