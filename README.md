# block-kit

block-kit is the Go library you write a mitstack block with. It handles the
signed calls, the checks and the release, so your code only creates and deletes
resources at a provider.

This page is for a developer building a first block. mitstack is a platform that
builds and runs apps, and calls each app's blocks. After you sign in to
mitstack,
[its guide for block authors](https://api.mitstack.dev/docs/how-to/author-and-publish-a-block)
shows the whole way from an idea to a published block.

The picture shows what the kit gives and what is built on it. It was read from
the imports of `handler/`, `helpers/operator/` and `verify/`, and from
`publish-block.yml`.

```mermaid
flowchart TD
    mitstack[mitstack]
    op[An operator: a block's own,<br/>the ready-made OpenTofu one,<br/>or one with talos-cluster-kit]
    ci[A block's CI]
    subgraph kit [block-kit]
        handler{{handler: checks and<br/>answers each call}}
        observe[observe:<br/>reads resources]
        extra[helpers and<br/>capabilities]
        publish[publish-block.yml:<br/>runs blockverify]
    end
    providers(Providers, such as Hetzner)
    mitstack -- sends signed<br/>calls to --> op
    op -- answers mitstack<br/>through --> handler
    op -- uses --> extra
    extra -- send<br/>progress to --> mitstack
    extra -- call --> providers
    handler -- reads resources<br/>with --> observe
    observe -- asks, through<br/>your client --> providers
    ci -- calls --> publish
    publish -- sends the release<br/>record to --> mitstack
```

## What a block and its operator are

- A **block** is a managed service that apps use. Its `manifest.yaml` names it,
  its version and the resources it creates.
- A **resource** is one object at a provider, such as a firewall. It has a type,
  written `<capability>.<name>` as in `hetzner.firewall`, an identity that finds
  it at the provider, and outputs that other blocks of the app may read.
- A **subscription** is one app's use of a block. The block marks everything it
  creates with the subscription's id, so mitstack can always find it.
- The **operator** is the program you write: a small HTTP server, shipped as a
  container image, that answers mitstack's four lifecycle calls.

| Call | What your block does |
|---|---|
| `subscribe` | Creates the resources |
| `upgrade` | Brings them to a new version of the block |
| `validate` | Reports whether each one stands, and changes nothing |
| `unsubscribe` | Deletes them |

## Use it

The example [`examples/hetzner-firewall`](examples/hetzner-firewall) is a
complete block that keeps one empty Hetzner Cloud firewall for each
subscription.

1. Copy its folder into a new repository.
2. Delete the `replace` line from `go.mod` and run `go mod tidy`, which then
   fetches block-kit v0.4.0.
3. Change the module path, and in the manifest `metadata.id`, `metadata.owner`
   (your org's slug) and the endpoint.
4. Swap the firewall for your resource in every file, and copy your type's entry
   into `type-snapshot.json`, as
   [The type snapshot](docs/manifest.md#the-type-snapshot) shows.
5. Run your tests and the checks every block must pass:

   ```sh
   go test ./...
   go run github.com/mitstack-eu/block-kit/verify/blockverify@v0.4.0 --standalone .
   ```

   A passing block ends with `VERDICT: PASS — 9 suite(s)`.
6. Call the kit's workflow from your CI, as
   [Where CI runs it](docs/block-checks.md#where-ci-runs-it) shows.

This is the example's manifest. `verbConnections` names the provider accounts
that a `validate` and an `unsubscribe` need, so the platform can leave the
others out. From
[`examples/hetzner-firewall/manifest.yaml`](examples/hetzner-firewall/manifest.yaml):

```yaml
apiVersion: mitstack/v1beta
type: block
metadata:
  id: hetzner-firewall
  name: Hetzner firewall
  owner: acme
spec:
  version: 0.1.0
  description: Keeps one empty Hetzner Cloud firewall for each subscription.
  resources: [hetzner.firewall]
  lifecycle:
    endpoint: https://hetzner-firewall.example.com/hook
    operations: [subscribe, unsubscribe, upgrade, validate]
    contract: kit/v1
    verbConnections:
      validate: [hetzner]
      unsubscribe: [hetzner]
```

And this is its code, from
[`examples/hetzner-firewall/block.go`](examples/hetzner-firewall/block.go):

```go
package main

import (
	"context"

	"github.com/mitstack-eu/block-kit/contract"
)

const firewallResource = "hetzner.firewall"

// block creates and deletes the subscription's firewall, and observe.HetznerFirewall reports whether it stands.
type block struct{ cloud *hetzner }

func (b block) EnsureResources(ctx context.Context, d contract.Desired) ([]contract.CreatedResource, error) {
	id, err := b.cloud.ensureFirewall(ctx, d)
	if err != nil {
		return nil, err
	}
	return []contract.CreatedResource{{Name: firewallResource, Type: firewallResource, Identity: map[string]string{"firewallId": id}}}, nil
}

func (b block) Delete(ctx context.Context, d contract.Desired) (map[string]string, error) {
	return nil, b.cloud.deleteFirewalls(ctx, d)
}

// Ensure completes handler.Resource, and the handler calls EnsureResources in its place.
func (b block) Ensure(ctx context.Context, d contract.Desired) error {
	_, err := b.EnsureResources(ctx, d)
	return err
}
```

`main.go` starts it with `operator.Main` on port 8080. `MITSTACK_JWKS_URL` is
the address of mitstack's public keys, in production
`https://api.mitstack.dev/.well-known/jwks.json`. Without it, the operator uses
the key set beneath `MITSTACK_API_ORIGIN`.

## How it works

The kit's `handler` stands between mitstack and your code. The drawing follows
one `subscribe`, as `handler/` runs it.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant H as handler
    participant B as Your code
    participant O as Your observers
    M->>H: POST /hook, signed
    H->>H: check signature, age and replay
    H->>B: EnsureResources
    B-->>H: identity of each resource
    loop each resource, until one is not present
        H->>O: ObserveResource
        O-->>H: present, absent or unknown
    end
    alt every resource is present
        H-->>M: state and outputs of each resource
    else one is not present yet
        H-->>M: pending, so mitstack asks again
    end
```

- **A call that is not trusted never reaches your code.** One that is badly
  signed, over five minutes old, replayed or meant for another block gets 401,
  which mitstack does not retry. When the operator cannot fetch the signing
  keys it answers 503, which mitstack does retry.
- **Your code must be safe to repeat.** A call that is still in progress says
  so, and mitstack sends it again or asks with `validate`.
- **An `unsubscribe` calls `Delete`. A `validate` calls neither method**, and
  asks each observer once.
- **An observer reads one resource at the provider.** `observe` has observers
  for common types, and
  [some types need none](docs/observe.md#observing-a-type-that-carries-an-observe-spec).

[Serving lifecycle calls](docs/handler.md) gives every rule.

### What a validate tells a builder

Before it writes anything, a block can say what it will do for an app and what
stops it. A blocker answers 400 and names the fix.
[What a validate can tell a builder](docs/validate-answers.md) shows how.

### The settings an app reads

A block that starts an app can also list the settings the app reads and what
fills each one, by name and never by value.
[The same page](docs/validate-answers.md#which-settings-an-app-reads) lists the
five sources.

## How mitstack reads a teardown's commits

A block that puts files in an app's repository removes them at unsubscribe with
`landing.Remove`, which opens a pull request and merges it. Each of those
commits ends with a line naming the subscription, such as
`Mitstack-Subscription: sub_0a1b2c3d4e5f`. mitstack reads that line and starts
no build for the removal, except in two cases:

- **A main with a merge queue.** GitHub can add `Co-authored-by:` lines after
  the line, and mitstack reads the last paragraph alone, so the removal can
  start a build.
- **The removal's own branch**, `mitstack/<subscription>/remove`. Its pull
  request is built, because the rules for main ask for that check.

While a whole app is being deleted, mitstack starts no build and commits no
deploy for it.

## What's inside

```text
.
├── contract/      the calls' types and the manifest parser
├── handler/       serves the lifecycle calls over your code
├── observe/       observers for common resource types
├── webhook/       signature checks and the log buffer
├── helpers/       optional parts tied to no provider
├── capabilities/  optional parts for AWS, GitHub, Hetzner and S3 stores
├── verify/        blockverify, kittest and the signed release record
├── cmd/           the kit's own commands
├── scripts/       what the workflows run, and the check actions
├── security/      the scanners' settings, pins and stop rules
├── examples/      the block above
└── docs/          the pages below
```

Every block imports the four packages at the root, and its tests import
`verify/kittest`. Everything else is optional, and
[the helpers page](docs/helpers.md) says when to import each package. For
example, `helpers/sender` lets an operator
[fetch its calls](docs/run-an-operator.md#fetching-jobs-instead-of-being-called)
instead of receiving them. `helpers/healthz` and `capabilities/s3store` are Go
modules of their own, with their own release tags.

## Go deeper

Find your question under the job you are doing.

### Describing the block

| Your question | Page |
|---|---|
| How do I write `manifest.yaml`? | [Writing a block's manifest](docs/manifest.md) |
| How do I say what the block needs and creates? | [Requirements and resources](docs/requirements-and-resources.md) |
| How do I list the hosts my operator calls? | [The hosts an operator calls](docs/outside-hosts.md) |
| How do I describe a service that an organisation connects once? | [Writing a capability's manifest](docs/capability-manifest.md) |
| What if my block is only OpenTofu? | [An OpenTofu-only block](docs/opentofu-only.md) |

### Answering mitstack's calls

| Your question | Page |
|---|---|
| How do I start the operator, or let it fetch its calls? | [Starting an operator](docs/run-an-operator.md) |
| What happens on each call, error and retry? | [Serving lifecycle calls](docs/handler.md) |
| What is in a request, and what goes in an answer? | [The request and the answer](docs/request-and-answer.md) |
| What may my code do during a `validate`? | [Answering a validate](docs/answer-a-validate.md) |
| How do I show a plan, a blocker or an app's settings? | [What a validate can tell a builder](docs/validate-answers.md) |
| What if the work is not finished yet? | [Waiting and long work](docs/waits.md) |
| How do I replace a server without losing its data? | [Replacing a resource that holds data](docs/replacements.md) |
| How do I hand out or check a credential? | [Handing out credentials](docs/credentials.md) |
| How do I show an app's log lines? | [Serving logs](docs/logs.md) |

### Reporting whether a resource stands

| Your question | Page |
|---|---|
| Which observer do I use, and what may it answer? | [Observing resources](docs/observe.md) |
| When does the kit read a resource for me? | [Letting the kit read a resource](docs/observe-spec.md) |
| How do I read something inside a cluster? | [Reading node reports](docs/observe-node-reports.md) |
| How does my server send such a report? | [Signing and sending a server's report](docs/node-reports.md) |
| Which part of a report is judged? | [Splitting a report](docs/report-state.md) |

### Working with a provider

[Finding the helper you need](docs/helpers.md) lists every optional package.

| Your question | Page |
|---|---|
| How do I call an API without leaking a secret or hitting its limit? | [Calling other services safely](docs/calling-services.md) |
| How do I call out from a cluster that allows only named hosts? | [Calling out through the egress guard](docs/egress-guard.md) |
| How do I use the GitHub API? | [Calling the GitHub API](docs/github.md) |
| Whose is a repository that already exists? | [Telling whose a GitHub repository is](docs/github-ownership.md) |
| How do I put files in an app's repository? | [Landing files in a repository](docs/landing-files.md) |
| How do I deploy through Argo CD? | [Deploying through GitOps](docs/gitops.md) |
| How do I use AWS or S3 storage? | [Using AWS and S3 storage](docs/aws-and-s3.md) |
| How do I create servers at Hetzner? | [Hetzner Cloud](docs/hetzner-cloud.md) and [Hetzner dedicated servers](docs/hetzner-robot.md) |
| How do I run a script or copy a tool on a server? | [Running commands on a server](docs/work-on-a-server.md) |
| How do I keep data or members safe on a server? | [Keeping data and members safe](docs/keep-data-safe.md) |
| How do I build a Docker host? | [Setting up a Docker host](docs/docker-host.md) and [its logs and metrics](docs/docker-host-telemetry.md) |
| How do I run something on a Docker host? | [An app](docs/docker-host-apps.md), or [a database or web container](docs/docker-host-data.md) |

### Testing the block

| Your question | Page |
|---|---|
| Which tests does every block need? | [Testing a block](docs/testing.md) |
| How do I prove that nothing is left behind and no secret leaks? | [Testing removal and secrets](docs/testing-removal-and-secrets.md) |
| How does a test find everything a subscription holds? | [Listing what a subscription holds](docs/list-tagged.md) |
| How do I test two instances at once? | [Testing several instances](docs/testing-several-instances.md) |
| How do I test a replacement or long work? | [Testing replacements and long work](docs/testing-replacements.md) |
| How do I test the hosts my operator calls? | [Testing your outside calls](docs/testing-outside-calls.md) |
| How do I test a GitOps deploy? | [Testing a GitOps block](docs/gitops-testing.md) |
| How do I test with a real server? | [Testing on a scratch server](docs/testing-on-a-scratch-server.md) |

### Checking and publishing it in CI

| Your question | Page |
|---|---|
| What must a block pass, and where? | [Running the block checks](docs/block-checks.md) |
| How is a version published? | [Publishing a block](docs/publishing.md) |
| Why was my comment or my wait refused? | [The comment check and the wait check](docs/comment-and-wait-checks.md) |
| What does the shared Go CI do? | [The Go CI template](docs/ci-template.md), with pages on [building and testing](docs/ci-tests.md) and [judging images](docs/ci-findings.md) |
| How do I replace a provider the scan refuses? | [Building an OpenTofu provider](docs/provider-build.md) |
| How does a run log in to a registry? | [Logging a run in to a registry](docs/registry-login.md) |
| How do I report a check on an app's commit? | [Reporting a check](docs/check-actions.md) |

### Changing the kit itself

| Your question | Page |
|---|---|
| How is the kit tested and released? | [Maintaining the kit](docs/maintainers.md) |
| How does a release reach the blocks? | [How a kit release is offered](docs/kit-bumps.md) |
| How does the kit move to a newer Go? | [Moving to a new Go release](docs/kit-go-release.md) |
| How is another project's image scanned? | [Scanning another project's image](docs/kit-image-scan.md) |

## Licence

[Business Source License 1.1](LICENSE). You may read, copy and change the kit,
and use it in production only to build, run or operate what the mitstack
platform manages. Each release, `v0.4.0` and every later one, becomes Apache-2.0
four years after it is published.
