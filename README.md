# block-kit

block-kit is the Go module you write a mitstack block's operator with. This
page, for a developer building a first block, explains what a block and its
operator are, follows one call into your code, names the packages to import
and the optional ones, and ends with a block to copy. Its commands name
v0.4.0, the first release under the name block-kit.

## What a block and its operator are

mitstack is a platform that runs managed services for apps. A block is one such
service, described by the `manifest.yaml` file in the block's repository. The
manifest names the block, its version and the resources it creates. A resource
is one object at a provider, such as a firewall in a Hetzner Cloud project.
Each resource has a resource type (the exact sort of object it is, written
`<capability>.<name>`, where the capability names the provider, as in
`hetzner.firewall`), and a name in the manifest, which is its type unless the
manifest gives another. Once created, a resource has an identity, the values
such as an id that find it at the provider, and outputs, the values such as an
address that other blocks of the app may read.

An app uses a block through a subscription, and the block marks everything it
creates with the subscription's id, as a tag or a label, so mitstack can always
find what a subscription owns. The engine, the part of mitstack that drives
every subscription, sends the block four lifecycle calls over HTTPS.
`subscribe` creates the resources, `upgrade` brings them to a new version of
the block, `validate` reports whether each one stands and changes nothing, and
`unsubscribe` deletes them. The operator is the program you write with this kit
to answer those calls, a small HTTP server shipped as a container image.

## How one lifecycle call reaches your code

Your block's code implements `handler.Resource`, an interface of two methods.
`Ensure` creates what is missing. `Delete` deletes, and returns any outputs the
answer should still carry once the resources are gone, usually none. Each
resource has an observer, whose one method,
`ObserveResource(ctx, ref)`, gets the resource's name, type and identity and
the call's `contract.Desired` in a `contract.ResourceRef`, and asks the
provider about it. It returns a `contract.Observation`: `contract.Present`,
`contract.Absent` or `contract.Unknown`, and the resource's outputs. A
resource that stands but fails answers present and names the failure its type
lists, as
[Observing resources](docs/observe.md#a-resource-that-stands-but-fails)
explains. The kit's
`observe` package has observers for common resource types, and you write one
for any other type. A type whose snapshot entry carries an observe spec needs
no observer, because `observe.KitObserver` runs the spec, as
[Observing resources](docs/observe.md#observing-a-type-that-carries-an-observe-spec)
explains. `handler.New` takes a `handler.Config` holding your code,
the observers, your manifest and the address of mitstack's public keys. It
returns the HTTP handler your operator serves, which answers calls on
`POST /hook`, the path your manifest's endpoint ends in:

```mermaid
sequenceDiagram
    participant E as mitstack engine
    participant H as the handler in your operator
    participant B as your block code and its observers
    E->>H: POST /hook with a signed subscribe call
    Note over H: webhook checks the signature, then handler checks the call
    H->>B: EnsureResources(ctx, desired), which returns each identity
    loop until present, at most 20 times by default
        H->>B: ObserveResource(ctx, ref) on the resource's observer
        B-->>H: present, absent or unknown
    end
    H-->>E: the answer, with each resource and its outputs
```

1. The handler first runs the kit's `webhook` checks that mitstack signed the
   call, that it is under five minutes old and that it is not a replay. A call
   that fails one answers 401 and never reaches your code, and the answer
   reads `refused:untrusted-request: <reason>`, a refusal the engine does not
   retry. When the handler holds no key for the call and cannot fetch the
   platform's signing keys, it answers 503, which the engine retries.
2. The handler decodes the call and checks a token mitstack signs into it,
   which names the block and subscription the call is for, so a call cannot be
   replayed to another block. A mismatch answers 401 too. The handler hands
   your code the call as a `contract.Desired`: the subscription, its settings,
   the provider credentials it carries and the resources mitstack recorded.
3. On `subscribe` and `upgrade`, the handler calls your `EnsureResources`, the
   one method of the `handler.ResourceReporter` interface, which does the work
   of `Ensure` and also returns each identity. Write it, since an observer
   finds its resource by that identity. The handler checks whether your code
   has it and calls `Ensure` only for code without it. On `unsubscribe` it
   calls `Delete`, and on `validate` neither.
4. The handler then waits for the call to settle, which means it asks each
   resource's observer until the provider shows the state the call asked for,
   20 times at most by default, where unknown means the provider cannot tell
   yet. A `validate` asks each observer once.
5. The handler answers with each resource's state and outputs. A call that
   has not settled answers that it is still in progress, and the engine sends
   it again later or asks with `validate`, so `Ensure` and `Delete` must be
   safe to repeat.

## What a validate tells a builder

A block that reads an app's repository can say on a `validate` what it will
do for the app and what stops it, before it writes anything. Its observer
returns these in `Observation.Findings`, each a `contract.Finding`. A
finding's `Kind` field sorts it: `contract.FindingPlan` says what the block
will do, and `contract.FindingBlocker` says what stops it. `Text` says either in plain
words, and a blocker's `Fix` says what the builder changes. The handler reads
findings on a `validate` alone and scrubs the request's secrets from them.

A validate that finds a blocker answers 400, a refusal of class `blocker`
that names each blocker and its fix, and the answer still carries every
finding. An answer with no findings carries no `findings` key. Here a block's
`ci-workflows` resource is not yet landed, and the Dockerfile it would build
names no port. The answer, from
[`examples/validate-answer.json`](examples/validate-answer.json):

```json
{
  "outputs": null,
  "error": "refused:blocker: resource \"ci-workflows\": the Dockerfile names no port, so the host cannot route requests to the app (fix: add an EXPOSE line naming the port the app listens on)",
  "statusDetail": "refused:blocker: resource \"ci-workflows\": the Dockerfile names no port, so the host cannot route requests to the app (fix: add an EXPOSE line naming the port the app listens on)",
  "resources": {
    "ci-workflows": {
      "observe": {
        "state": "absent",
        "type": "github.workflow-file",
        "findings": [
          {
            "kind": "plan",
            "text": "adds .github/workflows/build.yml, which builds the image from the Dockerfile at the repository root"
          },
          {
            "kind": "blocker",
            "text": "the Dockerfile names no port, so the host cannot route requests to the app",
            "fix": "add an EXPOSE line naming the port the app listens on"
          }
        ]
      }
    }
  }
}
```

`TestDeclared_AValidateWithFindingsAnswersTheBytesTheReadmeShows` in
`handler/declared_test.go` serves that validate through the handler and fails
when the answer differs from the file. `kittest.CheckResponse` fails an answer
that carries a blocker finding but is no refusal, since the engine would read
it as a pass.

### The settings an app reads

A block that starts an app can say on a `validate` which settings the app
reads and what fills each one. Its observer returns them in
`Observation.Settings`, a `contract.Settings`. Its `File` names the file the
block read in the app's repository, `Branch` and `Commit` say where it read
the file, and `Found` says whether the file was there. Each of its
`Variables` is a `contract.Setting` holding the variable's `Name`, a
`Source`, which takes one of five values, and for some sources a `Secret`
naming an app secret or a `Block` naming a block. An app secret is a value the app's
owner stores in mitstack under a lower-case name, such as `app-key`, which
the block hands the app as a variable.

| `Source` | What fills the setting |
|---|---|
| `contract.SettingFromSecret`, `secret` | The app secret that `Secret` names |
| `contract.SettingFromBlock`, `block` | A value the block that `Block` names gives, such as a database's password |
| `contract.SettingFromRepository`, `repository` | The app's repository itself |
| `contract.SettingRunWithout`, `run-without` | Nothing, and the app runs without it |
| `contract.SettingMissing`, `missing` | Nothing yet, and `Secret` names the app secret that would fill it, when one can |

A block answers `repository` for a setting the app's repository itself
fills, such as a value its own config file sets, and `run-without` for one
the app starts without. `missing` is for a setting the app needs and nothing
fills yet. A block that cannot tell these apart answers `missing`.

A setting carries names and never a value. The `helpers/dotenv` package's
`Names` reads the names a file of `NAME=value` lines assigns and leaves
their values behind. The handler reads settings on a `validate` alone, as it
reads findings. It answers 500 for a source outside the five, and for any
name equal to one of the request's secret values, without printing the
value. An answer with no settings carries no `settings` key, so a block that
fills none answers as before. Here the block read `config/.env.dist` and
found five settings. The resource reads `absent` because the validate ran
before the block created anything, and a missing setting is reported, not
refused. The answer, from
[`examples/validate-settings-answer.json`](examples/validate-settings-answer.json):

```json
{
  "outputs": null,
  "absent": true,
  "resources": {
    "ci-workflows": {
      "observe": {
        "state": "absent",
        "type": "github.workflow-file",
        "settings": {
          "file": "config/.env.dist",
          "branch": "main",
          "commit": "9fceb02d0ae598e95dc970b74767f19372d61af8",
          "found": true,
          "variables": [
            {
              "name": "APP_KEY",
              "source": "missing",
              "secret": "app-key"
            },
            {
              "name": "MAIL_PASSWORD",
              "source": "secret",
              "secret": "mail-password"
            },
            {
              "name": "DB_PASSWORD",
              "source": "block",
              "block": "docker-postgres"
            },
            {
              "name": "LOG_CHANNEL",
              "source": "repository"
            },
            {
              "name": "FEATURE_FLAG_URL",
              "source": "run-without"
            }
          ]
        }
      }
    }
  }
}
```

`TestDeclared_AValidateWithSettingsAnswersTheBytesTheReadmeShows` in
`handler/declared_test.go` serves that validate through the handler and fails
when the answer differs from the file.

### A check that needs a created app

A builder runs a dry run before the app exists, so its request carries no
`appId`. Some checks read something only a created app has, such as a record
the platform keys by the app's id. Such a check returns `handler.NeedsApp`,
a refusal of class `needs-app` that names why the check waits:

```go
if ref.Desired.AppID == "" {
	return contract.Observation{}, handler.NeedsApp("its check reads the app's delivery record, which exists once the app is created")
}
```

The platform counts that answer as checked at create when the dry run names
no app, and lists the block and its reason in the report. Once the app exists
the request carries its id, and the platform reads the same answer as a
refusal, so no block can skip a check on a created app. Give it only for a
request with no `appId`. A check that fails for any other cause refuses as
before.

`TestDeclared_AValidateWhoseCheckNeedsACreatedAppAnswersTheNeedsAppRefusalNamingWhy`
in `handler/declared_test.go` serves that answer through the handler.

A check that reads the app's name has a one-line path. The platform fills
`handler.ParamAppName`, the `appName` param, for every block, and leaves it
out only for a dry run that names neither an app nor an app name, such as a
stack page's requirement check. Call `handler.NeedsAppName(ref.Desired)`
before reading the name, and return its error when it is not nil. It answers
`handler.NeedsApp` for such a request and nil for any other, so a request
with a name or an app is checked as before.

## What a block imports

A block must import the four packages at the root of this repository,
`contract`, `handler`, `observe` and `webhook`, and its tests must import
`verify/kittest`: your code is written against their types, and blockverify,
the check every block must pass before its image ships, runs your tests'
kittest checks. Everything else is optional, in `helpers` when tied to no
provider and in `capabilities` per provider:

| Package | Who imports it | What it gives you |
|---|---|---|
| `contract` | Every block | The call's types, such as `contract.Desired` and `contract.Observation`, and the manifest parser |
| `handler` | Every block | `handler.New`, which serves the lifecycle calls over your code |
| `observe` | Every block | Observers for common resource types, such as `observe.HetznerFirewall`, and listers, which your tests use to find everything marked with a subscription's id |
| `webhook` | Every block | The signature checks the handler runs, and `webhook.LogBuffer`, which holds the recent log lines mitstack reads from your operator |
| `verify/kittest` | Every block's tests | The checks blockverify requires your tests to run |
| `verify/platformstandin` | A block's scratch test that proves its server enrols and signs its reports | A stand-in for the platform's enrolment (where a server registers itself), report and node-reports routes, started on a scratch Hetzner server and deleted after; see [Proving enrolment and signed reports on a scratch server](docs/testing.md#proving-enrolment-and-signed-reports-on-a-scratch-server) |
| `helpers/safe` | A block that logs values from a call, or calls an API at an address a call supplies | Secret scrubbing for logs, and an allowlist of the hosts the operator trusts, so a call cannot redirect it |
| `helpers/bounded` | A block that calls an API with its own HTTP client | One read of an answer in bounded memory, which fails naming the call and the bound when the answer runs past it |
| `helpers/guardedhttp` | A capability operator that calls its vendor with an org's credential | An HTTP client that sends only https requests to declared hosts, follows no redirect, and refuses a loopback, private, link-local or unspecified address before it connects |
| `helpers/callhold` | A block whose own client calls a service that refuses calls sent too fast | A hold on each credential after a refusal. Each held call is refused at once with the time the pause ends, one call then goes out to test the limit, and the pause doubles while the refusals continue |
| `helpers/events` | A block that reports its own progress during long work | Progress reports to mitstack while a long call runs |
| `helpers/sender` | An operator whose copies, its running processes, fetch their own work from the platform, in place of taking its lifecycle calls | The loop that enrols a copy once with a one-hour enrolment code, fetches each lifecycle call the platform would have sent its `/hook`, runs it through the block's own handler and sends back the answer and events, with every secret the call carries cut from the events and from the answer's text. The platform takes those events only from the first platform release built on this kit release, so test first on a scratch block, your block published under an id of its own and subscribed only by a test app: enrol its copy with its own code and read its log for refused events, since a release whose copy ever enrolled never goes back to today's calls; see [Fetching a copy's jobs from the platform](docs/helpers.md#fetching-a-copys-jobs-from-the-platform) |
| `helpers/claim` | A block whose clean-up goes on after its call ended | `claim.CleanUp`, a context for that clean-up, which ends once another copy may hold the job; see [Cleaning up after a call ended](docs/helpers.md#cleaning-up-after-a-call-ended) |
| `helpers/operator` | An operator that serves only the kit's own routes, `/hook`, `/logs`, `/healthz` and the root `/` | `operator.Main`, the whole `main` of such an operator: it reads the settings, starts the sender and the egress forwarder, serves the routes and stops on SIGTERM; see [Starting an operator in one line](docs/helpers.md#starting-an-operator-in-one-line) |
| `helpers/archive` | A block that reads the files of a gzipped tar it downloads, such as one a release carries | `archive.Read`, which hands over each entry from memory, writes nothing to disk, stops at 64 MiB unpacked and refuses an archive that arrived damaged; see [Reading an archive from a release](docs/helpers.md#reading-an-archive-from-a-release) |
| `helpers/mailbox` | A block whose short-lived helper server sends a result back | Opens, reads and closes the one-time mailboxes through which a helper server hands its operator one result, with a fake in `helpers/mailbox/mailboxtest`; see [Running the rescue script from a helper server](docs/helpers.md#running-the-rescue-script-from-a-helper-server) |
| `helpers/credrefresh` | A block whose short-lived credential must outlive one call | A cache that renews a credential before it expires |
| `helpers/hostexec` | A block that runs a shell script on a server | One script run over AWS Systems Manager or SSH |
| `helpers/dotenv` | A block that reads which settings an app reads from a file in its repository | `Names`, which reads the names a file of `NAME=value` lines assigns and leaves every value behind |
| `helpers/dockerhost` | A block that builds a host running apps as Docker containers, or lands an app on one | The host's setup: Docker alone, the `appnet` network, a caddy edge routing each hostname to its app, sshd locked to key login, the sizes each app reserves on it, the reader of the host's newest node report and the commit its agent last synced, `SubscriptionLogs`, which reads one subscription's own containers' output from that report, `WebContainer`, which runs one container with a web address and a backed-up folder for the whole org, and `FinalBackup`, an unsubscribe's wait for the host to upload a last backup |
| `helpers/telemetry` | A block that runs the OpenTelemetry Collector on a host or a cluster | The Collector's image, the masks for secrets and personal data, and where a bound telemetry backend takes its pushes, the same on every host; see [What every Collector shares](docs/helpers.md#what-every-collector-shares) |
| `helpers/reach` | A block that serves an app at a URL | A probe that records whether the app answers |
| `helpers/delivery` | A block that waits on an app's build and deploy | The type of the answer mitstack gives when a block asks what happened to one commit of an app: the gates' verdict, how the build ended and why, the deploy's state and the phase they add up to. Two sample answers in `helpers/delivery/testdata`, one healthy and one whose build mitstack itself could not serve, are the files mitstack's own tests prove it writes |
| `helpers/healthz` | Every block, since the platform's edge asks each operator for `/healthz` | The health handler, a module of its own that an operator on any kit release mounts |
| `helpers/reportproof` | A cluster or server block whose nodes report to mitstack | The proof that signs each report, and the check that verifies it |
| `helpers/reportsender` | A block that builds a server with cloud-init, the tool that sets a new server up at its first boot from files and commands, and no Kubernetes, which proves it is ready by its own report | The files its cloud-init writes: a sender that enrols the server once, trading a one-use token for a report token, the secret it sends with each report, and posts a signed report every five minutes, holding the block's readiness check as the report's state; see [Sending a server's own report](docs/helpers.md#sending-a-servers-own-report) |
| `helpers/statesender` | A block with a program on the user's own machines that knows how the block's resources are doing | A sender, in Go and as a script, that posts each change of state to mitstack, a sign of life while nothing changes and a complete list every hour, and sends all states again after a request mitstack did not take; see [Sending the state of your resources](docs/helpers.md#sending-the-state-of-your-resources) |
| `helpers/redundancy` | A block that removes or replaces one member of a redundant set, such as a gateway, an etcd member or a database instance | The guard an operator calls before it removes a member, which refuses the removal unless fresh readings show the rest of the set keeping its minimum |
| `helpers/k3stest` | A block's test that needs a real Kubernetes cluster | `k3stest.Start`, which runs k3s, a small Kubernetes, in a Docker container until the test ends; see [Running a Kubernetes cluster in a test](docs/testing.md#running-a-kubernetes-cluster-in-a-test) |
| `helpers/tools` | A block whose machines or workflows need a tool while they run, such as age on a Docker host or k3s on a node | `copy-tool.sh`, which copies one file out of an image named by digest, the kit's tools image `ghcr.io/mitstack-eu/block-kit-tools` and the path and sha256 of each file it holds, and `toolstest`, a fake registry for your tests |
| `capabilities/aws/cloudid` | A block whose resources live in AWS | Short-lived AWS credentials for the AWS account a call names |
| `capabilities/aws/adopt` | A block whose retried subscribe may find its own AWS resources already made | The choice to create, adopt or refuse each resource by the subscription tag `observe.AWSSubscriptionTag`, refusing another subscription's or an untagged resource. A block moving from a tag of its own passes that tag as `Legacy`, and adopt marks each resource only that tag names for retagging |
| `capabilities/aws/awsnames` | A block that creates an app's account-unique AWS resources | The one name of each under the block's own prefix, such as the ECR repository, the instance and deploy roles and the CloudFormation stack |
| `capabilities/aws/handover` | A block that replaces an app's host and keeps its data | A snapshot of the app's EBS data volume, returned only once it completes and marked under the block's own tag prefix so its orphan sweep keeps it |
| `helpers/credentialrunner` | A block that writes a CI workflow | `credentialrunner.For`, the runner of a job that holds a credential: the runner mitstack gave the app when its output `isolatesJobs` reads `true`, and GitHub's hosted runner otherwise. `credentialrunner.BySize` gives the label of each size the runner offers, for a job that holds none |
| `helpers/tftpl` | A block that renders in Go a template its OpenTofu module also renders | The subset of `templatefile` the module uses, refusing a missing or unused value and any other directive |
| `capabilities/aws/apphostname` | A block that gives an app its hostname | The app's A record in mitstack's apps zone, held by one subscription, with an in-memory zone for tests in `capabilities/aws/apphostname/apphostnametest` |
| `capabilities/github/ghapi` | A block that calls the GitHub API, or names a repository under the org's GitHub account | A GitHub REST client whose host the operator decides, `Connector`, which makes that client from a request's GitHub connection, `MoveBranch`, which moves a branch only from the commit it was read at, `DeleteVariables`, which removes Actions variables, and `Owner` and `AppID`, which read the GitHub account and App id a request carries |
| `capabilities/github/cicheck` | A block that offers a check to the CI pipeline of an app, or runs the offered ones | `Contribution`, the JSON of the output `ciCheckContribution` of a `github.workflow-file` resource |
| `capabilities/github/gitops` | A block that deploys to Kubernetes through Argo CD | Commits the block's files to a GitOps repository and judges the deploy, with test fakes in `capabilities/github/gitops/gitopstest` |
| `capabilities/github/landing` | A block that lands files in an app's repository | Records each file it lands, and at unsubscribe removes every one main still carries unchanged through one pull request per repository. `landing.Withdraw` removes a file the block's new version drops at the upgrade, and keeps one the app changed. [Withdrawing a file an upgrade drops](docs/helpers.md#withdrawing-a-file-an-upgrade-drops) shows how to call it. The package comes with a fake of GitHub in `capabilities/github/landing/landingtest` that any block's tests can hold a repository in |
| `capabilities/hetzner/robot` | A block that adopts a Hetzner dedicated server | Hetzner's Robot webservice: adopt, name and release a server, boot it into the rescue system and back, couple a vSwitch and write the Robot firewall, hand a secret to the server from a short-lived Cloud server behind a pinned TLS key, and run the rescue script from a short-lived Cloud server in the customer's project so the operator never connects to the server, as [Running the rescue script from a helper server](docs/helpers.md#running-the-rescue-script-from-a-helper-server) describes, with a fake of the webservice in `capabilities/hetzner/robot/robottest`. The rescue SSH session is the module `capabilities/hetzner/robot/rescuessh`, with a fake rescue system in `rescuessh/rescuesshtest` |
| `capabilities/hetzner/cloud` | A block that creates Hetzner Cloud servers whose public address DNS records name, reads a server's `serverType` input, or waits on the Cloud actions its calls start | A primary IPv4 that outlives its server: a replacement takes the same address, and removing the block deletes it, with a fake of the Cloud API in `capabilities/hetzner/cloud/cloudtest`. `cloud.ServerTypes` reads the `serverType` input as the ordered list of types the block tries, and refuses a type the block does not run on, a repeat, or a list longer than the block takes. `cloud.WaitForActions` is every Hetzner Cloud block's wait on the actions its calls start, through its own client's waiter, bounded by the call's context, and its error names what the actions do beside Hetzner's error. `cloud.NoCapacity` reports whether a refused order's error code means its location has no room for it. The methods `CreateServer`, `Servers` and `DeleteServers` of a `*cloud.Client` make a server whose address dies with it, and list and delete servers by their labels. Its `CreateSSHKey` and `DeleteSSHKeys` register a labelled key such a server admits for root, and delete keys by their labels |
| `capabilities/s3store` | A block that reads what an S3-compatible bucket holds, such as its backups | A read-only client that lists every object under a prefix, the part of a key before its file name, with key, size and time. It also lists the folders under a prefix, split on a delimiter such as `/`, and follows the store's pages, of at most 1,000 entries each, to the last, or stops at a number of pages the caller names and says whether more remain. It logs each call, and when the store answers 503 SlowDown, meaning it is getting calls too fast, it pauses every call made with that access key. It is a module of its own, released by tags such as `capabilities/s3store/v0.1.0` |

## Tools a block reads while it runs

A tool your block fetches from a GitHub release page while it runs fails
whenever GitHub's release downloads do. Your block copies each such tool out
of a container image named by digest instead, so its bytes are fixed and it
comes from a registry. Three parts of the kit serve this:

1. The tools image, `ghcr.io/mitstack-eu/block-kit-tools`, holds each tool
   whose publisher ships no image of its own, such as age and the k3s
   installer. Each kit release publishes it and pins its digest in
   `tools.Image`.
2. The helper `helpers/tools` ships `copy-tool.sh`, which copies one file out
   of an image by digest and checks its sha256. It uses Docker where Docker
   runs, and otherwise reads the image over the registry's HTTP API, as on a
   node with no container runtime yet.
3. The shared check `scripts/check-runtime-downloads.sh` runs on every block, in
   the publish workflow's `scripts` job. It fails a block whose shipped files
   name a `releases/download` URL, naming the file and line.

For example, a Docker host that has written `tools.CopyScript` to
`copy-tool.sh` copies age with:

```sh
bash copy-tool.sh ghcr.io/mitstack-eu/block-kit-tools:<tag>@sha256:<digest> /age/age \
  eb7dd1b518f0a307c99cd97782623c5321da049154b04acd2d98d21aa7bc9b2c /var/lib/mitstack-agent/age
```

[Copying a tool out of an image by digest](docs/helpers.md#copying-a-tool-out-of-an-image-by-digest)
lists what the image holds and how to test a block against the kit's fake
registry, and
[Where CI runs it](docs/block-checks.md#where-ci-runs-it) covers the check.

## How mitstack reads a teardown's commits

A block that lands files removes them at unsubscribe through
`landing.Remove`, which opens a pull request and merges it. Those removal
commits are the block's teardown: the commits its unsubscribe lands to take
away what it added.

Every teardown commit ends with a trailer, a `Key: value` line closing the
commit message, that names the subscription being removed. Both the pull
request's own commit and the squash commit the merge puts on main carry it:

```text
mitstack: remove the files subscription sub_0a1b2c3d4e5f landed

Mitstack-Subscription: sub_0a1b2c3d4e5f
```

The platform's CI webhook reads that trailer, so a removal does not build or
deploy the app it is taking down. A push to main whose head commit names a
subscription being removed starts no build. While a whole app is being
deleted, mitstack starts no build and commits no deploy for it.

A removal can still start a build in two cases. The first is a main with a
merge queue. The webhook reads the last paragraph alone, and GitHub can add a
paragraph of `Co-authored-by:` lines after the trailer there, so the removal's
commit can start one.

The second is the pull request build of a teardown's own branch,
`mitstack/<subscription>/remove`, which mitstack does start. The repository's
ruleset for main requires that build's check to pass before the removal can
merge. mitstack knows the branch by its prefix, which `landing.BranchPrefix`
returns as `mitstack/<subscription>/`.

Your block gets all of this by calling `landing.Remove`, with no code of its
own. `Remove` is in `capabilities/github/landing/remove.go`.

## A minimal block to copy

[`examples/hetzner-firewall`](examples/hetzner-firewall) is a complete block
that keeps one empty Hetzner Cloud firewall for each subscription, the simplest
resource a provider offers for free. Every call carries the credentials of each
connection the block uses (a connection is an account the subscriber connected
at a provider, such as a Hetzner Cloud project), filed under the connection's
name, here `hetzner`. The manifest's `verbConnections` (a verb is a lifecycle
call) names the connections a `validate` and an `unsubscribe` need, so the
platform can leave the others out of those calls. The example names its Hetzner
connection for both, since the observer and `Delete` use it. [Writing the
manifest](docs/manifest.md) explains every key. The manifest, from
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

The block's code, from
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

`EnsureResources` reports the firewall under its name, its type
`hetzner.firewall`, with the identity `firewallId` that
`observe.HetznerFirewall` asks Hetzner about. The other files:

- `config.go` embeds `manifest.yaml` and `type-snapshot.json` and builds the
  `handler.Config`: `Resource` holds the block,
  `Observers` files `observe.HetznerFirewall` under the resource's name,
  `Manifest` and `Types` hold the manifest and the type snapshot, and `Logs` a
  log buffer. [Serving lifecycle calls](docs/handler.md) explains each field.
- `main.go` starts the operator through `operator.Main`, which serves the
  handler on port 8080 and hands the config its `JWKSURL`. That address is
  the JSON Web Key Set holding mitstack's public keys, which the `webhook`
  checks verify signatures with: `https://api.mitstack.dev/.well-known/jwks.json`
  in production. `operator.Main` takes `MITSTACK_JWKS_URL` when it is set, and
  otherwise the key set beneath the platform origin in `MITSTACK_API_ORIGIN`.
  A deployment whose copies fetch their jobs may set only that origin, so
  the operator needs no second address.
- `hetzner.go` makes the Hetzner Cloud calls and labels each firewall with the
  subscription's id.
- `type-snapshot.json` is the `hetzner.firewall` entry of mitstack's type
  catalogue, its list of every resource type and its outputs. The handler and
  `kittest.AssertBlock` read it, and you copy your own types' entries from the
  catalogue, as [Writing the manifest](docs/manifest.md) explains.
- `block_test.go` runs blockverify's three required tests against a fake
  Hetzner API: `TestDeclaredResources`, which calls `kittest.AssertBlock`, and
  tests named `TestUnsubscribeDeletes...` and `TestNoSecretLeak...`.

To start your own block, copy the folder into a new repository and delete the
`replace` line from its `go.mod`, which points the example at the kit beside
it, so that `go mod tidy` fetches block-kit v0.4.0 instead. Change the module
path, `metadata.id`, `metadata.owner` to your org's slug and the endpoint,
swap the firewall for your resource in every file, and run your tests and
blockverify from the copy:

```sh
go test ./...
go run github.com/mitstack-eu/block-kit/verify/blockverify@v0.4.0 --standalone .
```

blockverify runs only with `--standalone`, which checks the block in the
directory you name, here `.`, on its own. It runs nine suites, groups of
checks, and a passing block ends with `VERDICT: PASS — 9 suite(s)`.

## The rest of the repository

`verify` also holds `blockverify` and three packages no block imports.
`blockprov` and `provenance` sign a record of the repository, commit and CI
run that built a block's image, and `attest` checks the platform's signed
record that a block passed blockverify. Your block's CI calls the kit's
publish workflow, as [Running the block checks](docs/block-checks.md) shows,
and that workflow runs `blockprov` for you. `examples` holds the example,
`cmd` and `scripts` the kit's own commands, and `board` mitstack's
work-tracker tooling, a Go module no block uses. `docs` holds these pages:

| Page | What it covers |
|---|---|
| [Writing the manifest](docs/manifest.md) | Every manifest key, block ids, resource types and the type snapshot |
| [Serving lifecycle calls](docs/handler.md) | `handler.New`, the trust checks, each call, errors, retries and the answer |
| [Observing resources](docs/observe.md) | What an observer returns, the kit's observers, and the listers that find what a subscription holds |
| [Testing a block](docs/testing.md) | `kittest.AssertBlock` and the secret-leak and teardown checks |
| [Running the block checks](docs/block-checks.md) | What blockverify judges and where CI runs it |
| [The optional helpers](docs/helpers.md) | `helpers` and the AWS and GitHub capability packages |
| [Deploying through GitOps](docs/gitops.md) | The `gitops` package and Argo CD |
| [The Go CI template](docs/ci-template.md) | The shared workflow that builds, tests, scans, pushes and signs a Go repository's images |
| [Building an OpenTofu provider from its source](docs/provider-build.md) | The `build-provider.yml` workflow, for a provider the image scan refuses: it compiles the provider with a newer Go and publishes it as an image to copy it from |
| [Logging a run in to a registry](docs/registry-login.md) | The `registry-login` action, which logs a workflow in by the `openbao-jwt` method and ends the login with the run |
| [Reporting a check on an app's commit](docs/check-actions.md) | The three actions that get a token to an app's repository, open a check on a commit there and close it with a result |
| [Maintaining the kit](docs/maintainers.md) | Releases, delivery records and the kit's own checks |

## Licence

block-kit is licensed under the [Business Source License 1.1](LICENSE). You
may read, copy and change the kit, and use it in production only to build,
run or operate what the mitstack platform manages. Each release, `v0.4.0` and
every later one, becomes Apache-2.0 four years after it is published.
