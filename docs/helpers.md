# Finding the helper you need

This page is for a block author who wants to know which optional package of the kit does
a job, and where its page is. Look up what you want to do in the tables. The four core
packages, `contract`, `handler`, `observe` and `webhook`, have
[a page of their own](handler.md).

A package in `helpers/` works with any provider. One in `capabilities/` works with one
provider, such as GitHub. You import only what you use. On these pages, the platform is
mitstack's own service, which calls your operator, and an app is what a mitstack user
runs.

## How the packages fit together

Follow the arrows down from your block's code: the packages you call use the smaller ones
below them, so a pause after a refusal and a log line for each call come with every client
that has an arrow to them.

```mermaid
flowchart TB
    host -- calls GitHub<br/>through ghapi --> clients
    code{{Your block's code}}
    start[operator, sender:<br/>start the program]
    core[handler, observe:<br/>answer the platform]
    subgraph build [What you call for a resource]
        repo[landing, gitops:<br/>files in a repository]
        host[dockerhost:<br/>apps on a Docker host]
        clients[ghapi, cloud, s3store:<br/>clients of a provider]
    end
    hold[callhold:<br/>pauses after a refusal]
    log[calllog, safe:<br/>log without secrets]
    events[events:<br/>reports progress]
    code -- starts with --> start
    start -- serves with --> core
    core -- calls for<br/>each request --> code
    code -- creates and<br/>reads through --> build
    repo -- calls GitHub<br/>through ghapi --> clients
    clients -- pause calls<br/>with --> hold
    clients -- log with --> log
    build -- refuse or<br/>wait with --> core
    hold -- waits with --> core
    core -- reports<br/>with --> events
    core -- logs with --> log
    start -- collects a job's<br/>events from --> events
    host -- reports a<br/>commit with --> events
    repo -- finds the<br/>platform with --> events
    events -- logs with --> log
```

The drawing was read from the imports of `helpers/operator`, `helpers/sender`,
`helpers/dockerhost`, `helpers/callhold`, `helpers/events`, `handler` and the packages under
`capabilities/`. It shows the packages most blocks meet, and the tables list all of them.
Your own code may also call `events`, `calllog` and `callhold` directly. The arrow
from the group to `handler` does not count for `gitops`, which does not import it.

## Running the operator

<a id="starting-an-operator-in-one-line"></a><a id="starting-the-sender"></a><a id="fetching-a-copys-jobs-from-the-platform"></a><a id="asking-the-platform-for-a-lease"></a><a id="calling-out-through-the-egress-guard"></a>

| You want to | Package | Read |
|---|---|---|
| Start an operator in one line | `helpers/operator` | [Starting in one line](run-an-operator.md#starting-in-one-line) |
| Fetch jobs from the platform, for an operator it cannot reach | `helpers/sender` | [Fetching jobs](run-an-operator.md#fetching-jobs-instead-of-being-called) |
| Report progress, or that a commit runs | `helpers/events` | [Reporting progress](run-an-operator.md#reporting-progress-and-commits) |
| Read what happened to an app's commit | `helpers/delivery` | [Reading a commit's story](run-an-operator.md#reading-what-happened-to-an-apps-commit) |
| Get a short-lived credential on a server | `helpers/lease` | [Asking for a lease](run-an-operator.md#asking-for-a-lease-from-your-server) |
| Answer the health check | `helpers/healthz`, a Go module of its own | [The health check](calling-services.md#the-health-check) |
| Call out from a cluster that allows only named hosts | `helpers/egressforward` | [Calling out through the guard](egress-guard.md) |
| Write the labels and settings the cluster and its guard share | `helpers/egressnames` | [The names a cluster writes](egress-guard.md#the-names-a-cluster-writes) |

## Calling another service

<a id="logging-each-call-a-client-makes"></a><a id="calling-a-vendor-with-an-orgs-credential"></a><a id="reading-each-thing-once-in-a-request"></a><a id="reading-an-archive-from-a-release"></a>

| You want to | Package | Read |
|---|---|---|
| Keep secrets out of a log, and refuse an unsafe host | `helpers/safe` | [Secrets and hosts](calling-services.md#secrets-in-logs-and-hosts-in-requests) |
| Check a credential a person typed at its vendor | `helpers/guardedhttp` | [A typed credential](calling-services.md#a-credential-a-person-just-typed) |
| Limit how much of an answer you read | `helpers/bounded` | [Reading an answer](calling-services.md#an-answer-of-unknown-length) |
| Read the files of a downloaded `tar.gz` | `helpers/archive` | [Reading an answer](calling-services.md#an-answer-of-unknown-length) |
| Log one line for each call | `helpers/calllog` | [Logging calls](calling-services.md#one-log-line-for-each-call) |
| Pause when a service asks you to slow down | `helpers/callhold` | [Pausing calls](calling-services.md#a-service-that-asks-you-to-slow-down) |
| Read the same thing only once in a request | `helpers/reqcache` | [Reading once](calling-services.md#reading-each-thing-once-in-a-request) |
| Renew a credential before it ends | `helpers/credrefresh` | [Renewing a credential](calling-services.md#a-credential-that-expires) |
| Report whether an app answers | `helpers/reach` | [Checking an app](calling-services.md#whether-an-app-answers) |

## GitHub

<a id="calling-the-github-api"></a><a id="offering-a-check-to-an-apps-ci-pipeline"></a><a id="removing-the-files-a-block-landed"></a><a id="landing-again-when-the-first-answer-was-lost"></a><a id="withdrawing-a-file-an-upgrade-drops"></a><a id="testing-a-block-that-lands-files"></a>

| You want to | Package | Read |
|---|---|---|
| Read or write repositories, releases and secrets | `capabilities/github/ghapi` | [Calling the GitHub API](github.md) |
| Keep files in an app's repository, and remove them again | `capabilities/github/landing` | [Landing files](landing-files.md) |
| Write the repository a cluster reads its configuration from | `capabilities/github/gitops` | [The GitOps guide](gitops.md) |
| Add a check to an app's CI pipeline | `capabilities/github/cicheck` | [Offering a check](github.md#offering-a-check-to-an-apps-ci-pipeline) |
| Follow the newest tested commit of a public project | `capabilities/github/upstream` | [Following a project](github.md#following-an-open-source-project) |

## A Docker host and its apps

<a id="setting-up-a-docker-host"></a><a id="opening-an-app-only-to-its-orgs-members"></a><a id="reaching-an-app-over-tls-on-the-hosts-own-network"></a><a id="reading-what-the-host-last-synced"></a><a id="how-long-a-host-takes-to-run-a-commit"></a>

| You want to | Package | Read |
|---|---|---|
| Set up a host that runs apps as containers | `helpers/dockerhost` | [Setting up a Docker host](docker-host.md) |
| Check that an app fits, land it and read whether it runs | `helpers/dockerhost` | [Landing an app](docker-host-apps.md) |
| Run a database, or one web container for the organisation | `helpers/dockerhost` | [Database and web container](docker-host-data.md) |
| Send the host's logs and metrics onward | `helpers/dockerhost` | [Logs and metrics](docker-host-telemetry.md) |
| Open an app only to the organisation's members | `helpers/signin` | [Members only](docker-host.md#opening-an-app-only-to-an-organisations-members) |
| Issue certificates for TLS inside the host | `helpers/hostca` | [TLS inside the host](docker-host.md#reaching-an-app-over-tls-inside-the-host) |

## Servers and nodes

<a id="copying-a-tool-out-of-an-image-by-digest"></a><a id="signing-a-node-report"></a><a id="sending-a-servers-own-report"></a><a id="the-continuity-hooks"></a><a id="removing-a-member-of-a-redundant-set"></a>

| You want to | Package | Read |
|---|---|---|
| Run a script on a server over AWS Systems Manager or SSH | `helpers/hostexec` | [Running a script](work-on-a-server.md#running-a-script) |
| Copy a tool, such as `age`, onto a server | `helpers/tools` | [Copying a tool](work-on-a-server.md#copying-a-tool-out-of-an-image) |
| Get one result back from a temporary server | `helpers/mailbox` | [Getting one result back](work-on-a-server.md#getting-one-result-back) |
| Have nodes sign their reports | `helpers/reportproof` | [Signing a report](node-reports.md#signing-a-report) |
| Have a server without Kubernetes report on itself | `helpers/reportsender` | [A server's own report](node-reports.md#letting-a-server-send-its-own-report) |
| Keep data when a server is replaced | `helpers/continuity` | [Snapshot and restore](keep-data-safe.md#taking-and-restoring-a-snapshot) |
| Encrypt a file so the `age` tool opens it | `helpers/age` | [Snapshot and restore](keep-data-safe.md#taking-and-restoring-a-snapshot) |
| Remove a member of a redundant set without losing the set | `helpers/redundancy` | [Removing a member](keep-data-safe.md#removing-a-member-of-a-redundant-set) |

## Hetzner, AWS and S3 storage

<a id="keeping-a-hetzner-cloud-servers-public-address"></a><a id="holding-calls-after-a-hetzner-cloud-rate-limit-refusal"></a><a id="running-the-rescue-script-from-a-helper-server"></a><a id="listing-what-an-s3-compatible-bucket-holds"></a>

| You want to | Package | Read |
|---|---|---|
| Create virtual servers and keep their address | `capabilities/hetzner/cloud` | [Hetzner Cloud](hetzner-cloud.md) |
| Install a rented dedicated server | `capabilities/hetzner/robot`, with `rescuessh`, a Go module of its own | [Hetzner dedicated servers](hetzner-robot.md) |
| Get credentials for the user's AWS account | `capabilities/aws/cloudid` | [AWS credentials](aws-and-s3.md#getting-credentials-for-the-users-account) |
| Give an app a hostname in mitstack's own domain | `capabilities/aws/apphostname` | [Pointing a hostname](aws-and-s3.md#pointing-a-hostname-at-a-host) |
| Recognise your own AWS resources on a retry | `capabilities/aws/adopt` | [Finding a resource](aws-and-s3.md#finding-a-resource-your-block-created-before) |
| Name an app's AWS resources | `capabilities/aws/awsnames` | [Names](aws-and-s3.md#names-for-an-apps-resources) |
| Take a snapshot before you delete a volume | `capabilities/aws/handover` | [Keeping data](aws-and-s3.md#keeping-data-before-you-delete-a-volume) |
| List the files in a bucket | `capabilities/s3store`, a Go module of its own | [Listing files](aws-and-s3.md#listing-files-in-s3-compatible-storage) |

## Settings files, templates and tests

| You want to | Package | What to know |
|---|---|---|
| List the names a `.env` file sets | `helpers/dotenv` | `dotenv.Names(text)` returns names only, never a value |
| Render an OpenTofu template in Go | `helpers/tftpl` | It fills `${name}` and reads `%{ if name != "" }`. It refuses a name without a value, a value without a name, and any other template code |
| Test against a real Kubernetes cluster | `helpers/k3stest` | See [Running a Kubernetes cluster in a test](testing.md#running-a-kubernetes-cluster-in-a-test) |
| Test without the real service | A package ending in `test`, such as `cloudtest` or `landingtest` | The page of the package it belongs to names it |

## Why the guard refuses a tunnel

The [egress guard](egress-guard.md) is the one way out of a cluster that allows only named
hosts. It counts each connection it refuses, by reason, and every reason starts at zero:

```text
egress_guard_refused_tunnels_total{reason="host_not_reached"} 3
```

In code, use the names `egressnames.RefusedTunnelsMetric` and
`egressnames.RefusedTunnelsReasonLabel`. The set in this table is the list of blocks and the
hosts each may reach, which the guard fetches from the platform.

| Reason | The guard refused the tunnel because |
|---|---|
| `no_set` | No set has landed yet |
| `no_token` | The request carries no bearer token |
| `token_refused` | The token fails to verify, has expired or names another audience |
| `account_unmapped` | The set maps the token's account to no block |
| `not_connect` | The request is no `CONNECT` |
| `onward_proxy` | The request names an onward proxy |
| `no_host_port` | The request names no host and port the guard can read |
| `stale_set` | The set is past its maximum age |
| `host_not_reached` | The block may not reach that exact host and port |
| `address_refused` | The name resolves to an address the guard refuses |
| `request_unreadable` | The proxy library refused the request before the guard judged it, as with an IPv6 literal |
| `hello_refused` | The first TLS message names another host, or the set dropped the host meanwhile |
| `hello_timeout` | No first TLS message arrived within ten seconds |
| `tunnel_host_unknown` | The guard was asked to connect without knowing the tunnel's host, so it does not |

## Changing a helper

When you add or change a package, follow [the maintainers' guide](maintainers.md).
