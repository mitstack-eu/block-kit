# Building an OpenTofu provider from its source

This page is for a block author whose image scan refuses an OpenTofu provider, the
plugin through which OpenTofu calls one cloud or service. The registry's package was
compiled once, on its release day. A flaw found later in its Go version or its modules
stays in it, and only a new build takes the fix in.

The kit's workflow `build-provider.yml` makes that build. The drawing shows that it
publishes nothing until your lock file holds the hash of exactly this build. It was read
from the workflow and `scripts/build-provider.sh`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant Y as Your repository
    participant B as Build job
    participant P as Provider's repository
    participant U as Publish job
    participant G as GitHub registry
    Y->>B: release, commit,<br/>Go version, modules
    B->>P: fetch the release
    P-->>B: the source, or stop when<br/>its tag names another commit
    B->>B: raise the modules,<br/>compile, hash
    B->>Y: is this hash in<br/>.terraform.lock.hcl?
    alt no
        B-->>Y: stop, and<br/>print the hash
    else yes
        B->>U: the provider<br/>as one file
        U->>G: push an image with<br/>only the provider
        U-->>Y: the image's name,<br/>for your Dockerfile
    end
```

## Calling the workflow

Save this as `.github/workflows/provider.yml` in your block's repository. Replace
`v1.2.3` with a [kit release](https://github.com/mitstack-eu/block-kit/tags):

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
| `repository` | The provider's GitHub repository, as `<owner>/terraform-provider-<name>` |
| `version`, `commit` | The release without the `v` of its tag, and the full commit that the tag names |
| `go-version` | The full Go release to compile with. Another one gives another hash. The provider's `go.mod` must accept it, because the build downloads no other |
| `modules` | The Go modules to raise first, one space apart. Optional. The build stops when a module would go down instead |
| `version-variable` | The Go variable that holds the provider's own version, as `<package>.<variable>`. Look for `-X <package>.<variable>=` in the release's build files, such as `.goreleaser.yml`. Leave it out when there is none |
| `lock-file` | The path of your lock file. Default `.terraform.lock.hcl` |
| `runs-on` | The runner that compiles, as a JSON list. Required. The AWS provider compiles on 12 GiB of memory |
| `credential-runs-on` | The runner that publishes, as a JSON list. Default `["ubuntu-latest"]` |

It builds for Linux on amd64 only. A pull request from a fork builds nothing, because
its run may not write packages.

## Building it for the first time

1. Require the provider's exact version in your `.tf` file, and run `tofu init` once. It
   writes `.terraform.lock.hcl`.
2. Commit that file with the workflow above, and open a pull request. The build stops
   and prints its hash, which starts with `h1:`.
3. In the lock file, replace every hash of this provider with that one. OpenTofu then
   accepts your build and refuses the registry's. Keep the hash on a line of its own, and
   leave the other providers alone. A `/* */` comment in the file is refused.
4. Push. The run publishes the image and prints its name.
5. **Check who can read the package**, in its settings on GitHub. The workflow never sets
   that, and anybody can download a provider from a public package.

## Copying it into your image

The image is `ghcr.io/<your repository>-<name>-provider`, all in lowercase. Name it in your
`Dockerfile`. This example builds on the operator image of
[an OpenTofu-only block](opentofu-only.md):

```dockerfile
FROM ghcr.io/your-org/your-block-aws-provider@sha256:<digest> AS provider

FROM <the operator image>
COPY --from=provider --chown=10001:10001 / /var/cache/tofu-plugins/
```

`10001:10001` is the user of that image. It must own the folders, because OpenTofu writes
your other providers beside this one. For another image, use its own user, and the folder
that its OpenTofu settings name as `plugin_cache_dir`.

To pull a private package, the job that builds your image needs `packages: read` and a
login to `ghcr.io`. For an OpenTofu-only block, `publish-block.yml` already logs in, and
the `packages: write` you grant it is enough.

## Raising the version later

1. Set the new version in the `.tf` file, the lock file and the workflow, and set
   `commit` to the new tag's commit.
2. Open a pull request. The build stops and prints the new hash.
3. Put that hash in the lock file and push. The run prints the new image's name.
4. Put that name in the `Dockerfile` and push again.

The image records no build time and no file owner, so the same inputs should give the same
digest. Start the workflow by hand to compare.
