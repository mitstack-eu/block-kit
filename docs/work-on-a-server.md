# Running commands and copying tools on a server

This page is for a block author who needs something done on a server. It covers three
helpers: `helpers/hostexec` runs a script there, `helpers/tools` copies a program
onto it, and `helpers/mailbox` lets it hand back one short result.

## Running a script

`hostexec` reaches an EC2 instance through AWS Systems Manager (SSM), or any server
over SSH.

```go
h, err := hostexec.SSMHost(hostexec.Kind(host["execKind"]), host["execTarget"], "", region, cloudid.Env(creds))
if err != nil {
	return err
}
out, err := hostexec.RunOutput(ctx, h, "docker ps --format '{{.Names}}'")
```

`host` holds the outputs of the host your block requires.

| Field of `hostexec.Host` | `KindSSM`, `aws-ssm` | `KindSSH` |
|---|---|---|
| `Target` | The instance id | `user@hostname` |
| `Credential` | Empty | The private key in PEM, kept in a private file for the call |
| `Region` | Required, because there is no default | Not used |
| `Env` | The environment of the `aws` program. When it is not empty, it replaces your operator's own | The same, for `ssh` |

`Run` waits for the script to end, and `RunOutput` also returns its trimmed output.
On SSM a script that fails gives a `*hostexec.CommandFailed` with the exit code and
the output. The kit does not remove secrets from that output, so do it with
[`safe.Scrub`](calling-services.md#secrets-in-logs-and-hosts-in-requests).

> Never put a secret in an SSM script. AWS keeps the text of each command for up to
> [30 days](https://docs.aws.amazon.com/systems-manager/latest/userguide/running-commands.html),
> and anyone who may call `list-commands` in the account can read it there. The SSM
> agent also writes it to files on the server.

On SSM the call asks for the result every five seconds, for up to ten minutes or
longer when your time limits say so. Four options change it:

- `WithComment`: a text of at most 100 bytes
- `WithDeliveryTimeout`: 30 seconds to 30 days
- `WithExecutionTimeout`: 1 second to 48 hours
- `WithDetachedPoll`: goes on asking after your context ends

SSH refuses all four. `SSMHost` answers `hostexec.ErrNotSSM` for a host that is not
reached through SSM.

## Copying a tool out of an image

Do not let a server download a program from a release page while it runs. Such a
download fails whenever the page does, and the kit's
[check on downloads](block-checks.md#where-ci-runs-it) fails your block. Copy the
program out of a container image named by digest:

```sh
bash copy-tool.sh <repository>:<tag>@sha256:<digest> <path in the image> <sha256> <destination>
```

`tools.CopyScript` is the text of that script, and `tools.Age.Args(dest)` returns the
four arguments for one tool. The script reads the image through Docker where Docker
runs, and otherwise straight from the registry. The second way takes only
`linux/amd64` images and needs bash, curl, Python 3, tar and coreutils. The script
writes the destination only when the sha256 matches. It exits 1 and names the image
and the failed read otherwise.

The kit publishes one image, `tools.Image`. It is empty on the main branch and set in
each release, so build on a released version of the kit.

| In `helpers/tools` | What it is |
|---|---|
| `Age`, `AgeKeygen` | The encryption program age |
| `K3sInstaller` | The installer of k3s |
| `KubeBenchConfig` | The checks of kube-bench for k3s, as a list of files |
| `NSAFramework`, `NSAConfigInputs` | The rules kubescape checks a cluster against |
| `Probe`, at `ProbePath` | [The health probe](docker-host-apps.md#checking-an-app-from-inside-its-container) for an app without a shell |
| `Cert`, at `CertPath` | [The certificate program](docker-host.md#reaching-an-app-over-tls-inside-the-host) of a Docker host |
| `SignInCA`, and the program at `SignInPath` | [The sign-in companion](docker-host.md#opening-an-app-only-to-an-organisations-members) and the certificates it trusts |
| `CopyScriptPath` | The script itself, for an image build that uses `COPY --from` |

Copy a program whose publisher ships an image from that image. Describe it with a
`tools.File` of your own, with `Image`, `Path` and `SHA256`. These publishers ship one:

| Program | Image | Path in the image |
|---|---|---|
| k3s | `registry.rancher.com/rancher/k3s-upgrade` | `/opt/k3s` |
| kubescape | `quay.io/kubescape/kubescape-cli` | `/usr/bin/kubescape` |
| kube-bench | `public.ecr.aws/aquasecurity/kube-bench` | `/usr/local/bin/kube-bench` |

Straight from the registry the script signs in anonymously, so it reads public images
only. Compressed with `gzip -9` and encoded in base64 it stays under 4,000 bytes, so it
fits in the start-up data of a new server.

In a test, `toolstest.New(t)` starts a registry of your own. `Push` puts an image in
it, `Env()` points the script at it, and `Fail`, `Swap` and `RefuseTokens` make a
copy fail. `Reads()` lists what the script read.

## Getting one result back

A mailbox is an address at the platform where a server can leave one short text
without holding a credential of yours. Your operator makes it while it answers a
request:

```go
base, token, err := events.PlatformFrom(ctx)
if err != nil {
	return err
}
boxes := mailbox.Platform{BaseURL: base, Subscription: d.SubscriptionID, Token: token}
box, err := boxes.Open(ctx)
```

Hand the server `box.UploadURL` and `box.UploadToken`. Within 15 minutes it sends one text
of at most 4,096 bytes, as a `PUT` to that address with the header
`Authorization: Bearer <token>`. If the server's outgoing traffic is limited, allow
`box.Addresses`, the IPv4 addresses of the upload host. `boxes.Take(ctx, box.ID)` answers false while the
mailbox is empty. Once it is filled, the call returns the text and deletes it, so
keep what you read. `boxes.Close` removes a mailbox you no longer need, and
`mailbox.ErrMissing` says that it expired, was read or was closed. In a test,
`mailboxtest.New(t, subscription)` is a fake platform that holds mailboxes.
