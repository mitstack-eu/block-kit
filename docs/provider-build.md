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
   `ghcr.io/<your repository>-<name>-provider`.
6. The run's summary prints the image's name with its digest, and your
   `Dockerfile` copies the provider from there.

The first job may only read your repository. The second may write packages, so
it checks out no code and runs none of what the first one compiled. GitHub
makes a new package private, and the workflow changes no package's visibility.

## Calling the workflow

This example builds the AWS provider for a block. Replace `v1.2.3` with a kit
release:

```yaml
name: AWS provider
on:
  pull_request:
    paths: [.github/workflows/provider.yml]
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
| `version-variable` | The Go variable the provider reads its version from, which its release build sets. Leave it out when the provider has none |
| `lock-file` | The path of your lock file, `.terraform.lock.hcl` by default |
| `runs-on` | The runner that compiles, as a JSON list. The AWS provider needs 12 GiB of memory, and a smaller provider needs less |
| `credential-runs-on` | The runner of the job that writes the package, as a JSON list, `["ubuntu-latest"]` by default |

A pull request from a fork builds nothing, because its run may not write
packages.

## Copying the provider into the image

Name the image the summary printed in a stage of your `Dockerfile`, and copy it
into the folder OpenTofu reads plugins from. The image holds the provider at
the path OpenTofu expects below that folder:

```dockerfile
FROM ghcr.io/your-org/your-block-aws-provider@sha256:<digest> AS provider

FROM <the operator image>
COPY --from=provider / /var/cache/tofu-plugins/
```

The package is private, so the job that builds your image needs
`packages: read` and a login to `ghcr.io`. The kit's `publish-block.yml` does
both for an OpenTofu-only block, so its caller grants no more than
[Running the block checks](block-checks.md) says.

## Raising the provider's version

1. Set the new version in your `.tf` file, in the lock file and in the
   workflow's `version`, and set `commit` to the commit the new tag names.
2. Open the pull request. The first job stops and prints the new hash, which
   starts with `h1:`.
3. Put that hash in the lock file in place of the old one and push. The run
   now publishes the image and prints its name.
4. Put that name in the `Dockerfile` and push again.

The build leaves times and owners out, so the same inputs are meant to give the
same digest in every run. Start the workflow by hand to compare.

## Where each part lives

| Part | File |
|---|---|
| The two jobs, their inputs and the push | `.github/workflows/build-provider.yml` |
| The fetch, the compile, the hash check and the archive | `scripts/build-provider.sh` |
