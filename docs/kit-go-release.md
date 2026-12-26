# Moving the kit to a new Go release

This page is for a maintainer of block-kit. It gives the steps to build the kit with a
newer Go, most often because the image scan refuses a flaw in Go's own library.

The `toolchain` line of `go.mod` names the Go release the kit builds on. Every workflow
step and Dockerfile that names a release must name the same one, and a test holds them to
it. The `go` line of `go.mod` is something else: the oldest Go that a block may use. Leave
it as it is.

## Finding the release that fixes a flaw

The job `go / image gates` prints a line like this for each program in the image:

```text
FAIL: trivy-image trivy:CVE-2026-97050 on stdlib@v1.26.11 (unknown)
```

Run the same scan yourself. It builds your last commit, so commit your change first:

```sh
EXTRA_CHECK=scripts/check-kit-image.sh bash scripts/image-gates.sh . \
  '{"name":"block-kit-tools","dockerfile":"helpers/tools/Dockerfile","context":".","platform":"linux/amd64"}' out
jq -r '.Results[]?.Vulnerabilities[]? | select(.PkgName == "stdlib") | "\(.VulnerabilityID) \(.FixedVersion)"' \
  out/block-kit-tools.trivy.json | sort -u
```

Each line gives a flaw and the releases that fix it:

```text
CVE-2026-97048 1.26.12, 1.27.5
CVE-2026-97050 1.27.5
```

Take the oldest Go line that every flaw lists, here 1.27, and on that line the highest
release, here 1.27.5.

## Moving the kit

1. Set the `toolchain` line of `go.mod` to the new release. When a flaw made you move,
   also raise the constant `oldestCleanGo` in `scripts/go_release_agreement_test.go`.
2. Run the test. It names every place that still has the old release:

   ```sh
   go test ./scripts/ -run TestGoRelease_
   ```

   ```text
   .github/workflows/ci.yml:29 names Go 1.26.11; the kit's go.mod names toolchain go1.27.5
   ```

3. Change each place. In a Dockerfile, change the digest too. Get it with
   `docker buildx imagetools inspect golang:<release>-alpine` and write it behind the
   tag, as `golang:1.27.5-alpine@sha256:<digest>`. **Docker builds from the digest and
   ignores the tag**, and the test reads only the tag, so nothing warns you about an old
   digest.
4. A new Go gives the tools image's programs other bytes, so its build stops until their
   checksums are right. Print the new ones:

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

5. Replace the four lines with the same names in `helpers/tools/tools.sha256`, and leave
   its other lines alone.
6. Build the image again:

   ```sh
   docker build --platform linux/amd64 -f helpers/tools/Dockerfile -t block-kit-tools .
   ```

One place takes its Go release from its caller instead: the `go-version` input of
`scan-sbom.yml`. The one of `build-provider.yml` belongs to
[the provider that is built](provider-build.md).
