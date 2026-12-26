# Judging images in the Go CI

This page is for a maintainer whose repository calls
[the Go CI template](ci-template.md) and ships or installs software from other
projects. It covers findings you cannot fix yourself, scans of your own, and how
you check or rescan what a run stored.

## Judging a finding against the base commit

You cannot fix a finding in another project's binary. Two inputs let such a
finding pass when the commit your change starts from, the base commit, already
had it. The finding is then called carried: it is recorded and does not stop the
run. Everything else stops as before.

| Event | Base commit |
|---|---|
| Pull request, merge queue entry | The base that GitHub names for it |
| Push to the default branch | The commit the branch pointed at before |
| Any other run, such as a manual one or one that builds a named repository or `ref` | None, so every finding stops |

**Both inputs are in your workflow file, which a change can edit.** Keep that
file under review, for example with a code owner. When the base cannot be built
or scanned, the log says so and every finding stops.

### In images

Set `judge-images-against-base: true`. The `image` job then also builds and scans
each image from the base commit. A vulnerability is carried when the base had the
same ID in the same package of the same binary, or of the operating system, and
the package comes from another project. Two more origins count:

- **The base image of your final stage.** Pin it by digest, as in
  `FROM node:22@sha256:<digest>`. No part of its path may be your repository's
  owner, so a proxy path such as
  `harbor.example.net/proxy/ghcr.io/<owner>/base` counts as your own image.
- **A file you download.** Fetch it with `ADD` and a checksum, as in
  `ADD --checksum=sha256:<digest> https://dl.k8s.io/release/v1.35.0/bin/linux/amd64/kubectl /usr/local/bin/kubectl`,
  in both commits.

These are never carried:

| Case | Why |
|---|---|
| A binary built from a Go module that any `go.mod` in your repository declares, or whose path names your owner | It is your own code |
| A download from an address with your owner in its path or host | It is your own release |
| A download by `curl` in a `RUN` step, or a file changed after its download | Nothing proves where it came from |
| Every download of a Dockerfile that has one `ADD` from a URL or variable without `--checksum` | The address may serve something else tomorrow |
| Packages in a base image named by its tag, or published by your owner | The tag may name another image, or it is your own |
| A package of unknown origin, and a prebuilt image | Nothing proves where it came from |
| An image with `build-args` | The base build would take the new commit's values |
| Every image of a repository with no Go module | Nothing tells your binaries from another project's |
| Every licence and secret | They are always judged |

### In settings files

Set `third-party-files` to a shell command that prints the files you take from
another project, one path per line, relative to the root. It runs in the base
commit's files. For rendered charts that start with a fixed header, it could be
`grep -rlE '^# Rendered from the [a-z-]+ chart' charts`. A finding in a listed
file is carried when that file had the same ID in the base commit. A file your
change adds is judged in full.

### Where you see it

The job log names each carried finding on a `carried:` line, and
`security-report.json` counts them by severity. An image's findings file also
names the layer that added each one.

## Adding a scan of your own

A repository that installs another project's images can scan them in its own job
and add the findings to the run's report.

1. Scan each image with the kit's `scripts/scan-image.sh`. Set `FINDINGS_FILE` to
   a path that ends in `.findings.json`, with a name of its own for each image.
2. Pass as second argument the image that the base commit installed. A finding
   that both hold is then carried. When your change leaves the image alone, pass
   it twice. Without the argument, every finding stops the run.
3. Upload the files as an artifact, also when a scan refused an image. Its name
   starts with `findings-` and must differ from the template's own, such as
   `findings-trivy-image`, `findings-govulncheck` and `findings-semgrep`.
4. Let the job that calls the template wait for yours with `needs`, since the
   report reads the artifacts that exist when it starts.

This example moves a proxy from 3.0.0 to 3.1.0:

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

- **Your exceptions do not apply to this scan.** The script itself accepts one
  advisory, GO-2026-5932, in an OpenTofu provider that holds none of the
  vulnerable code.
- **Make your job a required check.** An image that Trivy did not finish scanning
  has no file, and the report cannot tell that one is missing.
- **Tie your own push to it.** If the template also pushes images, add
  `&& needs.installed-images.result == 'success'` to its `push` input.

The report lists each image under `scanned_images`:

```json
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
```

A finding with `stops` fails the report unless it is also `carried` or
`excepted`. Your scan lists only secrets and vulnerabilities that have a fix, so
an empty list can still hide one that nobody has fixed. For images it builds, the
template also lists licences and vulnerabilities without a fix.

## Rescanning a stored package list

The `image` job keeps each image's package list, its SBOM, for 90 days in the
artifact `security-report`. This workflow judges one against today's
vulnerabilities, by the same rules and your exceptions, without building
anything:

```yaml
jobs:
  rescan:
    uses: mitstack-eu/block-kit/.github/workflows/scan-sbom.yml@v1.2.3
    permissions: {contents: read, actions: read}
    with:
      sbom: app.cdx.json
      run-id: '1234567890'
```

`run-id` is the number at the end of the earlier run's page address. `sbom` is
the image's name with `.cdx.json`.

## Checking a stored image yourself

A job of yours that uses an image from the run should first prove that it is the
one that passed. The images are in the artifact `ci-go-images` for one day, and
their sha256 values arrive separately, in the output `stored-digests`:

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

The output reads `{"<name>": {"image": "sha256:...", "sbom": "sha256:..."}}`. An
image that failed a check or has `push: false` has no `image` value and is not
stored. This sha256 is of the stored file, and differs from the image's digest
in the registry.

The digests do not protect you from your own `extra-check` script, which runs in
the same job. Name only a script you trust.
