# Scanning another project's image

This page is for a maintainer who changes `scripts/scan-image.sh` or a repository that
runs it. The script scans an image that another project built, such as the proxy a
cluster installs. A block's own image does not pass here, but through
[the image gates](block-checks.md#how-the-image-gates-judge-the-image).

You cannot repair another project's image. So the script refuses only what is new
compared with the images you ran before. The drawing shows the questions it asks for each
finding. It was read from `scripts/scan-image.sh` and
`scripts/go-2026-5932-exception.sh`.

```mermaid
flowchart TD
    start([A finding in the image])
    q1{Is it a secret, or a<br/>flaw with a fixed version?}
    q2{Did an image that ran<br/>before hold it too?}
    q3{Is it GO-2026-5932, and<br/>does the exception hold?}
    ignored[Not reported]
    carried[Recorded as carried]
    accepted[Accepted]
    refused[Refused, and the<br/>scan fails]
    start --> q1
    q1 -- no --> ignored
    q1 -- yes --> q2
    q2 -- yes --> carried
    q2 -- no --> q3
    q3 -- yes --> accepted
    q3 -- no --> refused
```

## Running it

```sh
scripts/scan-image.sh <image> <image that ran before>...
```

The images that ran before are the ones that the commit you start from installed in this
image's place. Pull them first. To raise `traefik:v3.7.13` to `traefik:v3.7.22`, run
`scripts/scan-image.sh traefik:v3.7.22 traefik:v3.7.13`. When your change leaves the
image alone, name the same image twice.

- A flaw is carried when an earlier image holds the same ID in the same package of the
  same file, or of the operating system.
- A secret is carried when an earlier image has one in the same file under the same rule.
  **A second secret in that file is then carried too**, without a warning.
- An earlier image that the scanner cannot read carries nothing, so every finding stops.
- Never use it for your own image. Your own mistakes would be carried as well.

[Adding a scan of your own](ci-findings.md#adding-a-scan-of-your-own) shows the whole CI
job, and how `FINDINGS_FILE` brings the findings into a run's report.

## The one exception

The advisory GO-2026-5932 marks a whole Go package, `golang.org/x/crypto/openpgp`, as
unsafe. The scanner reports it for every OpenTofu provider that uses another part of
`golang.org/x/crypto`. The script accepts it only when all of this is true:

- the finding is in a provider's program under `/var/cache/tofu-plugins`;
- the program contains code of `golang.org/x/crypto` and none of its `openpgp` package;
- the provider's newest release still requires a version of `golang.org/x/crypto` without
  the fix. Otherwise the message tells you to move to that release.

When one of these cannot be read, the finding is refused.

## Testing a change

Run `go test ./scripts/`. The tests replace the scanner, Docker and the Go vulnerability
database, but they download `golang.org/x/crypto` and govulncheck, so they need a
network.

A pull request that changes the scan also runs `scan-image-proof.yml`. It scans real
providers and compares the result with a list in the workflow. You can also start it by
hand on `main` from the Actions tab.

| Provider | Must refuse |
|---|---|
| AWS 6.73.0 | GO-2026-5932 |
| Scaleway 2.89.0 and 2.92.1 | GO-2026-5932, CVE-2026-78661, CVE-2026-97045 and CVE-2026-97054 |

No row expects an accepted finding today, so only the tests in
`scripts/go_2026_5932_exception_test.go` prove when the exception holds. A row ignores
findings that it does not list, and a row that lists none fails.

**When a row fails, change the row and leave the scan alone.** The scan's own `accepted`
or `refused` line gives the reason. Correct the row's list, or move the row to another
provider release, with the checksum that the registry publishes for it.
