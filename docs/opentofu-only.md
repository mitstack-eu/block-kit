# An OpenTofu-only block

You can write a block without Go. You write an OpenTofu module, a folder of
`.tf` files that the open-source tool OpenTofu plans and applies, and a program
that already exists, `opentofu-operator`, runs it for each call. This page says
how to set up such a block's CI and what the checks require.

After you sign in to mitstack,
[its guide for block authors](https://api.mitstack.dev/docs/how-to/author-and-publish-a-block)
explains the words used here. The operator has a guide to the module itself,
which is not public. Ask a mitstack maintainer for it when you ask for the image.

The picture shows how the parts fit once the block runs. It is read from this
page's checks in `publish-block.yml` and from the operator's guide.

```mermaid
flowchart TD
    mitstack[mitstack] -- sends lifecycle calls to --> op
    op -- reports progress, states and outputs to --> mitstack
    subgraph image [Your block's image]
        op[opentofu-operator] -- runs --> module{{Your module in /module}}
        map[resources.json and type-snapshot.json] -- tell which outputs are secret to --> op
    end
    module -- creates, changes and deletes --> cloud(Your resources at the provider)
    op -- reads the resources at --> cloud
    op -- creates and keeps state in --> state(State bucket)
```

## Set up the CI

1. Ask a mitstack maintainer to let your block pull the operator image, which is
   private. The maintainer creates two AWS roles and sets two variables on your
   repository:

   | Variable | What its role may do | Which runs may use it |
   |---|---|---|
   | `AWS_BLOCK_VERIFY_ROLE_ARN` | Pull the operator image, and nothing else | Your pull requests and pushes to `main` |
   | `AWS_BLOCK_PUBLISH_ROLE_ARN` | Push your block's image, and pull the operator image | Pushes to `main` |

2. Call the workflow with `opentofu-only: true`:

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
         block-id: my-bucket
         ecr-repository: mitstack-my-bucket
         kit-ref: <tag>
         runs-on: ${{ vars.MITSTACK_CI_RUNS_ON || '["ubuntu-latest"]' }}
         opentofu-only: true
   ```

   Leave `aws-region` at its default, `eu-central-1`, the only region that holds
   the operator image. [Where CI runs it](block-checks.md#where-ci-runs-it)
   explains the other lines.
3. Build your `Dockerfile` on the operator image. Write its full name, with the
   tag or digest, on one line: in `FROM`, or as the default of an `ARG` that
   `FROM` uses. The `base image` job pulls each such name as it is written, so it
   fails when a variable fills in part of one, as in
   `mitstack-opentofu-operator:${VERSION}`.
4. Require the same checks on `main` as any other block. `block / conformance`
   keeps its name.

### Finding the operator image's digest

Use version 0.5.9 of the operator or later, since the `tofu test` check fails on
an older one. Ask the maintainer who gave you access for the digest of the newest
release, because only mitstack can read the run that pushes it. The image is
`mitstack-opentofu-operator@sha256:<digest>`, and the registry's name is
`<account>.dkr.ecr.eu-central-1.amazonaws.com`, where `<account>` is the
12-digit number in your `AWS_BLOCK_VERIFY_ROLE_ARN`.

## Map your outputs in resources.json

`resources.json`, at the root of your repository, has one entry for each
resource your manifest declares, under the same `name`. This one is for a block
that keeps backups on Scaleway:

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

| Field | What it holds |
|---|---|
| `output` | The module output whose value identifies the resource |
| `identity` | The name that value is recorded under. When the type has an `observeSpec` in `type-snapshot.json`, use its `find.identity`. Left out, it is the output's name |
| `outputs` | Each output of the resource's type, with the module output that carries its value. Map at least every output the type marks `"required": true` |
| `backend` | `true` on the bucket that holds OpenTofu's state. The operator creates that bucket itself, so its entry names no output |

Beside it goes `type-snapshot.json`, the platform's copy of the resource types.
[One command](block-checks.md#run-it-locally) fetches it, with no token.

### Secret outputs

Do not write `sensitive = true` on an output you map. The operator reads both
files and marks an output sensitive when its type says `"secret": true`, in a
file it writes into the module, `zz_outputs_override.tf.json`. CI does the same
before `tofu test`, so a test can assert `issensitive(output.access_key)`. When
a mapped output already has the line, the check fails and names the file and the
output. Delete the line.

## What CI checks

First, `blockverify --opentofu-only` judges your files:

| Suite | What it requires |
|---|---|
| `trust-plumbing` | `manifest.yaml` declares `contract: kit/v1`, a `.tf` or `.tofu` file is at the root, and there is no `go.mod` or `.go` file anywhere, tests included |
| `contract`, `secret-safety`, `guarded-client`, `teardown`, `resources`, `replacement` | Nothing. They report `skipped`, because they judge a Go operator |
| `deliverable`, `manifest` | [The same as for any block](block-checks.md#what-blockverify-judges), the raised version included |

A block with any Go code of its own runs without the flag. To run it yourself:

```sh
go run github.com/mitstack-eu/block-kit/verify/blockverify@<tag> --standalone --opentofu-only .
```

A pull request also fails when it adds
[a fixed sleep](maintainers.md#judging-the-waits-a-pull-request-adds), such as
one in the `command` of a `local-exec`. Then the job builds your image and runs
three checks inside it:

| Check | What it does |
|---|---|
| `tofu fmt -check` | Fails on a file OpenTofu would format differently, and prints the change |
| `tofu test` | Marks the secret outputs, then runs your `.tftest.hcl` files without a state backend |
| `block-verify` | Runs the kit's tests on the module, from the operator image. It fails, for example, when the manifest declares a resource that `resources.json` does not map |

Last, [the image gates](block-checks.md#how-the-image-gates-judge-the-image)
scan the image. Their findings and package list stay in the run's
`block-image-findings` artifact. On a push to `main`, exactly this image is
[published](publishing.md).

## Review every change to the Dockerfile

The signed release record carries the verdict of `block-verify` and the kit
version of the operator, and both come from your image. A `Dockerfile` that
builds on another image, or replaces `/usr/local/bin/block-verify`, changes what
the record says. Review such a change as you would a change to the checks.

CI cannot post the attestation for such a block: `post-attestation` needs
the checks for Go.
