# The optional helpers

This page is for a block author deciding which of the kit's optional packages
a block needs. Every block imports the four core packages at the root, and
none of the packages here: you import one when your block does what it serves.
The `helpers` folder holds the ones tied to no provider, and the
`capabilities` folder holds the ones for one provider's resources. The `gitops`
package has [a page of its own](gitops.md).

| Package | Import it when your block |
|---|---|
| `helpers/safe` | Logs a value from a request, or calls an API whose host a request names |
| `helpers/bounded` | Calls an API with its own HTTP client and reads the answer |
| `helpers/calllog` | Calls an API with an HTTP client of its own, which then logs one line per call |
| `helpers/callhold` | Calls a service that refuses calls sent too fast, and must hold every call made with that API token or key pair until the pause ends |
| `helpers/guardedhttp` | Is a capability operator that calls its vendor with an org's credential |
| `helpers/events` | Reports progress during long work, or reads a platform route |
| `helpers/claim` | Runs a clean-up that goes on after its call ended, as [Cleaning up after a call ended](#cleaning-up-after-a-call-ended) describes |
| `helpers/reqcache` | Wants a read repeated within one request to cost one call, for a source of its own that cannot change under the request, or lists its provider once for all the requests of one health check, as [The requests of one health check](handler.md#the-requests-of-one-health-check) describes |
| `helpers/credrefresh` | Holds a short-lived credential across calls |
| `helpers/lease` | Runs a program on its node that needs a short-lived credential of a resource the block requires or provides, such as a snapshot's upload link |
| `helpers/hostexec` | Runs a shell script on a server over AWS Systems Manager or SSH |
| `helpers/dockerhost` | Sets up a host that runs apps as Docker containers behind a caddy edge, sizes and observes an app on one, runs an app's database or an org's one web container on one, or ships the host's journal, logs and metrics to the org's telemetry backend |
| `helpers/telemetry` | Runs the OpenTelemetry Collector on a host or a cluster, as [What every Collector shares](#what-every-collector-shares) describes |
| `helpers/dotenv` | Lists the names a file of `NAME=value` lines in an app's repository assigns, through `Names`, and leaves every value behind, as [The settings an app reads](../README.md#the-settings-an-app-reads) describes |
| `helpers/reach` | Serves an app at a URL and reports whether it answers |
| `helpers/operator` | Serves only the kit's own routes, so its `main` can be one line, as [Starting an operator in one line](#starting-an-operator-in-one-line) describes |
| `helpers/archive` | Reads the files of a gzipped tar it downloads, as [Reading an archive from a release](#reading-an-archive-from-a-release) describes |
| `helpers/healthz` | Serves its health check, which every block does |
| `helpers/egressforward` | Calls out from a cluster copy, or starts a program there such as `aws` or `tofu`, which then reaches the outside through the egress guard its settings name, as [Calling out through the egress guard](#calling-out-through-the-egress-guard) describes |
| `helpers/egressnames` | Sets up a copy, its cluster or its guard, and needs the labels, settings and block-id check the three share |
| `helpers/reportproof` | Has its nodes sign the reports they post to mitstack |
| `helpers/reportsender` | Builds a server with cloud-init and no Kubernetes that must enrol, its one first call that trades a one-use token for a report token, and then send its own signed report, as [Sending a server's own report](#sending-a-servers-own-report) describes |
| `helpers/statesender` | Has a program on the user's own machines that tells mitstack how its resources are doing as soon as that changes, as [Sending the state of your resources](#sending-the-state-of-your-resources) describes |
| `helpers/redundancy` | Removes or replaces one member of a redundant set, such as a gateway or an etcd member |
| `helpers/tools` | Copies a tool onto a machine or a runner while it runs, such as age onto a Docker host or k3s onto a node |
| `helpers/k3stest` | Has a test that needs a real Kubernetes cluster, as [Running a Kubernetes cluster in a test](testing.md#running-a-kubernetes-cluster-in-a-test) describes |
| `helpers/hostca` | Keeps a Docker host's own certificate authority, and issues and checks the certificates its apps serve over TLS, as [Reaching an app over TLS on the host's own network](#reaching-an-app-over-tls-on-the-hosts-own-network) describes |
| `helpers/signin` | Builds the sign-in companion, a program a Docker host runs to open an app only to its org's members, as [Opening an app only to its org's members](#opening-an-app-only-to-its-orgs-members) describes. A block reads only its constants, such as `signin.ContainerName` |
| `helpers/age` | Encrypts or decrypts a file in the age v1 format with an X25519 key, so the public `age` tool opens what a block wrote |
| `helpers/continuity` | Keeps state that must survive a replacement of its server, such as a volume or an OpenBao store, and serves the `snapshot` and `restore` operations |
| `capabilities/aws/cloudid` | Creates its resources in the org's AWS account |
| `capabilities/aws/apphostname` | Points an app's hostname in mitstack's apps zone at the app's host |
| `capabilities/aws/adopt` | Retries a subscribe that may find its own AWS resources already made, judging each by the kit's subscription tag |
| `capabilities/aws/awsnames` | Names an app's account-unique AWS resources under the caller's prefix, such as its ECR repository and IAM roles |
| `capabilities/aws/handover` | Hands an app's data volume to a replacement host through an EBS snapshot marked under the caller's tag prefix |
| `helpers/credentialrunner` | Writes a CI workflow, and must choose the runner of each job that holds a credential, as [Choosing the runner of a job that holds a credential](#choosing-the-runner-of-a-job-that-holds-a-credential) describes |
| `helpers/tftpl` | Renders in Go an OpenTofu template its module also renders with `templatefile` |
| `capabilities/github/ghapi` | Calls the GitHub REST API with the token a request carries, reads a repository or its newest commits, compares a folder on main with the files a block wants there, moves a branch only from the commit it was read at, holds a token GitHub rate-limited, or reads the GitHub account or App id a request carries |
| `capabilities/github/cicheck` | Offers a check to the CI pipeline of the app through the output `ciCheckContribution`, or reads such an offer |
| `capabilities/github/landing` | Lands files in an app's repository, or keeps them on main through a pull request of its own, and must remove them at unsubscribe or when an upgrade stops landing them |
| `capabilities/github/upstream` | Finds the newest commit of a public open-source project its app follows whose own checks all passed |
| `capabilities/hetzner/cloud` | Creates Hetzner Cloud servers whose public address DNS records name, reads a server's `serverType` input, waits on the Cloud actions its calls start, tells an order refused for want of room in its location from another refused order, or calls Hetzner Cloud through hcloud-go, Hetzner's Go client, and needs its calls held after Hetzner refuses one for its rate limit |
| `capabilities/hetzner/robot` | Adopts a Hetzner dedicated server through Hetzner's Robot webservice, or runs a step on its rescue system from a short-lived helper server, as [Running the rescue script from a helper server](#running-the-rescue-script-from-a-helper-server) describes |
| `helpers/mailbox` | Opens, reads and closes the platform's one-time mailboxes, through which a short-lived helper server hands the operator one result, as [Running the rescue script from a helper server](#running-the-rescue-script-from-a-helper-server) describes |
| `capabilities/s3store` | Lists the objects or folders an S3-compatible bucket holds, such as a backup's files |

## Keeping secrets out of logs and requests out of hosts

`helpers/safe` holds two security rules an operator must keep. The handler
already scrubs the request's secrets from every answer and every log line it
writes, so you need this package only for what your own code logs or calls.

The first rule is that log sanitising and secret scrubbing are two separate jobs.
`safe.Scrub(s, secrets...)` replaces each secret of four or more characters
with `[REDACTED]`, in whatever order you pass them. Where one secret holds
another, or two overlap in the text, the whole stretch they cover reads as one
`[REDACTED]`, so no part of either stays readable beside it.
`safe.LogValue(s)` removes the line breaks and control
characters a crafted value could use to forge a log line.
`safe.LogSafe(s, secrets...)` does both, in that order:

```go
log.Printf("creating the firewall for %s", safe.LogSafe(d.SubscriptionID, d.Secrets["hetzner"]["api_token"]))
```

To scrub every secret the request carries, as the handler does, pass
`d.SecretValues().All()`. `contract.SecretValues` keeps the values apart by
where the request carries them: its connections' secrets, its secret inputs,
the app's secrets and the block's own secrets.

The second rule is that the operator, never the request, picks the host it
sends a token to. A request may carry an endpoint, such as a GitHub instance's
API address, and building a URL from it would let a forged request send the
token anywhere. `safe.TrustedBase(endpoint, allow)` compares the endpoint with
a `safe.Allowlist` you build from constants or operator configuration, and
returns a `safe.Base` built from the allowlist entry. It refuses an endpoint
that is not `https` or not on the list. `base.URL(path)` then joins a path onto
the trusted host.

## Calling a vendor with an org's credential

A capability operator that answers `verify-connection` holds a credential a
person has just typed, so a vendor host that resolves to the operator's own
network would be an attack. `guardedhttp.New` returns an `*http.Client` that
sends a request only when it is `https`, names a host in `Config.Hosts`, and
resolves to no loopback, private, link-local or unspecified address. The
client follows no redirect, since the checks cover only the first URL, and it
uses no proxy from the environment. It dials the address it checked rather
than the host name, so a second lookup cannot answer differently. Every
refusal wraps `guardedhttp.ErrRefused`.

```go
client, err := guardedhttp.New(guardedhttp.Config{Hosts: []string{"panel.sendcloud.sc"}})
```

`Config.Resolve`, `Config.Dial` and `Config.RootCAs` let a test stand a local
TLS server in place of the vendor. The address checks apply whatever they
return. blockverify's `guarded-client` suite requires an operator that answers
`verify-connection` to use this client alone.

## Reading a service's answer

`helpers/bounded` reads an answer in bounded memory and never hands your code a
cut copy, so a person debugging your block never hunts for a malformed answer
the service did not send. `bounded.Read(resp, call, limit)` returns the body.
It refuses a 2xx answer longer than `limit`, naming the call and the limit, and
cuts a refusal's text to `limit`, since the status already says what happened.

```go
raw, err := bounded.Read(resp, "GET /server/42", 1<<20)
// err: GET /server/42: the answer is longer than 1048576 bytes
```

## Logging each call a client makes

A subscription is one app's use of a block. A lifecycle call is a request the
platform sends a block for one subscription, such as a subscribe or a validate,
as [Serving lifecycle calls](handler.md) describes. When a call your block
makes while serving one is slow or fails, you need to know which call it was. A body or
a header can carry a credential, so the line leaves them out.
`helpers/calllog` wraps an `*http.Client` so that each call it makes writes
one log line. The line names the subscription the lifecycle call is for, the one
resource it names and the [health
check](handler.md#the-requests-of-one-health-check) it belongs to. It then names
the method, the host, the route and the answer, and says how many milliseconds
the call took. When the answer says how many calls its rate limit has left, the
line carries that figure too. It never holds the query, a body or any other
header value.

```text
calllog: subscription=sub_0123456789ab resource=- check=- method=GET host=api.scaleway.com route=/cockpit/v1/regions/fr-par/data-sources answer=200 ms=212
calllog: subscription=sub_0123456789ab resource=server check=chk_5d1e88a0 method=GET host=api.hetzner.cloud route=/v1/primary_ips answer=200 ms=95 RateLimit-Remaining=3597
```

The kit's own clients already write this line. They are
[`guardedhttp`](#calling-a-vendor-with-an-orgs-credential), the [Hetzner
Cloud](#keeping-a-hetzner-cloud-servers-public-address) and
[Robot](#adopting-a-hetzner-dedicated-server) clients,
[`ghapi`](#calling-the-github-api), [`lease`](#asking-the-platform-for-a-lease)
and [`events`](#reporting-progress-and-reading-the-platform), and a block
needs no wrapping of its own for them. A block that builds its own client wraps
it once:

```go
var httpClient = calllog.Client(&http.Client{Timeout: 10 * time.Second})
```

Wrapping a client that already writes the line returns it unchanged, so a call
never writes two lines.

The fields follow these rules:

| Field | What it holds |
|---|---|
| `subscription` | The id of the subscription whose lifecycle call the block is serving. The handler puts it on the request's context, so your code passes nothing. A call made outside a served call reads `-` |
| `resource` | The one resource the lifecycle call names, as a validate may, read from the same context. It reads `-` when the call names none, as a subscribe does |
| `check` | The [check id](handler.md#the-requests-of-one-health-check) the lifecycle call carries, the same for every request of one health check. It reads `-` when the call carries none |
| `host` | The host and port. Each label, the part of the host name between two dots, reads `{id}` unless it is a word or a number |
| `route` | The path. Each segment, the part between two slashes, reads `{id}` unless it is a word, as in `/v1/servers/{id}` |
| `answer` | The status, or `canceled` when the request's context was cancelled, `timeout` when a deadline passed, and `error` for any other failure |
| `ms` | The time until the status arrived or the call failed, so reading the body is not counted |
| `RateLimit-Remaining` | The calls the API says are left before its rate limit refuses one, read from the answer's header of that name, which Hetzner Cloud sends. The field is left out when the header is missing or holds anything but a whole number |

A word is lowercase letters, which `-` or `_` may join, as in `data-sources`,
or a version such as `v1`. In a route, a number or a UUID holds a digit, so it
is no word and reads `{id}`. In a host, a label made only of digits is kept, so
an address such as `127.0.0.1` stays whole.
A client that follows a redirect writes one line for each hop.

An identifier made only of lowercase letters reads as a word and stays in the
line. Some APIs name a thing that way, as GitHub does with an owner, a
repository and a branch. A client for such an API passes `calllog.FixedSegments`
with every fixed word its routes hold, and any other segment then reads `{id}`.
`ghapi` does this:

```go
var client = calllog.Client(&http.Client{}, calllog.FixedSegments("repos", "git", "ref", "heads"))
```

With those words, the path `/repos/acme/gitops/git/ref/heads/main` reads
`/repos/{id}/{id}/git/ref/heads/{id}`.

The `RateLimit-Remaining` field shows how close a block is to having its calls
refused. A block calls Hetzner Cloud with an API token, which belongs to one
Hetzner project. Hetzner's API reference limits each project to 3,600 calls an
hour, refilled at one call a second, and this page calls the calls a token has
left under its limit the token's budget. A refusal Hetzner sent on 19 November
2026 named a second limit, of 5,000 calls an hour for the IP address the calls
came from. Whether `RateLimit-Remaining` counts down the per-project limit or
the per-address one is unproven.

The handler also writes one line for each lifecycle call it serves that made
calls through these clients. The line names the subscription, the verb and how
many calls went to each host, so you can see which subscription spends a token's
budget. The verb is the lifecycle call's name, such as `validate`:

```text
calls: subscription=sub_0123456789ab verb=validate api.hetzner.cloud=4
```

Only a call made under the request's context is counted. A call your block
makes under `context.Background()` still writes its own line, but adds nothing
to this one. A lifecycle call that made no counted call writes no such line. A
Hetzner Cloud call the kit [holds after a rate-limit
refusal](#holding-calls-after-a-hetzner-cloud-rate-limit-refusal) never reaches
Hetzner, so it writes no `calllog:` line of its own and adds nothing to the
`calls:` line. The handler sets this up
through `calllog.Counting` and `calllog.Counted`, so your block calls neither.

A validate is the call the platform sends to learn what stands. The handler
answers it by observing each resource the block's manifest declares, as [What
the handler calls for each call](handler.md#what-the-handler-calls-for-each-call)
describes. When the platform ends a validate's request before the block answers,
the handler writes one more line. Like the `calllog:` lines, it goes through
Go's standard `log` package. The handler formats it with `calllog.Ended`, so
your block never calls that. The line holds these parts:

- The subscription, and how long the validate ran.
- After `at resource`, the resource the handler was working on when the request
  ended. The line reads `before any resource` there when it had reached none.
- In `resource=`, the one resource the request named, and in `check=`, its check
  id. Each reads `-` when the request carries none.

The resource worked on and the resource named can differ, as [Serving lifecycle
calls](handler.md#the-line-of-a-validate-whose-request-ended) shows. The lines
of the calls the validate was waiting on come before this line, each marked
`canceled`, or `timeout` when a deadline ended the request.

```text
validate: subscription sub_0123456789ab: the request ended after 5s at resource "scaleway.cockpit" resource=scaleway.cockpit check=chk_5d1e88a0
```

## Reporting progress and reading the platform

The handler sends the lifecycle events for each call itself, as [Serving
lifecycle calls](handler.md#lifecycle-events) describes. `helpers/events` lets
your code send more of them during long work. `events.EmitProgress(ctx,
detail)`, `events.EmitCompleted(ctx)` and `events.EmitFailed(ctx, detail)` post
an advisory event to the request's events callback, the URL and token the
platform puts in every request. They do nothing when the request carries no
callback.

An event is advisory: the platform shows it, and no decision waits on it.

`events.CutSecrets(text, secrets...)` is the one secret filter. It cuts each
value of four characters or more you pass it, then each secret shape it knows,
and returns how many cuts it made. The shapes are a `key=value` or `key: value`
pair whose key names a secret, a bearer token, a JSON web token, a private key
block, a GitHub, AWS, Stripe or Slack token, and the password in a URL. A word
after "bearer" is kept as prose only when it is made of letters alone, holds
fewer than 20 characters, and has no capital after its first letter. So "the
bearer of the request" stays whole, while `Bearer abc1234` and
`Bearer AbCdEfGhIj` are cut. A token of fewer than 20 small letters alone reads
as a word and stays.

Before the events helper posts an event your code emits to the request's events
callback, it runs `CutSecrets` over the detail with every secret value of the
request. The handler puts those values in the `Secrets` field of
`events.Envelope`, the part of the request it places on the context for the
events helper and the call log. A copy that fetches its own jobs, which [Fetching a
copy's jobs from the platform](#fetching-a-copys-jobs-from-the-platform)
describes, runs the same filter over each message it sends.

Each event carries a `sequence`, a whole number the helper sets, so your code
passes nothing for it. Every call the platform sends carries an idempotency
key, a string it repeats when it sends the same call again. The platform keeps
one event per sequence under that key. Without a sequence it would take a
progress event identical to an earlier one for a resend and keep only the
first. The helper reads the number from the clock in microseconds and keeps it
rising within the process. A call sent again often lands in a fresh process,
and the clock still gives that process numbers the first one never sent. The
helper builds and posts a body like this one for a progress event:

```json
{"subscriptionId": "sub_3f9c2b1e8d7a6c5b", "token": "<the callback's token>", "operation": "subscribe",
 "status": "progress", "detail": "creating instance", "idempotencyKey": "sub_3f9c2b1e8d7a6c5b:subscribe:deadbeef",
 "sequence": 1793650412345678}
```

`events.PlatformFrom(ctx)` returns the platform's base URL, the callback URL
without its `/v1/webhooks/operator-events` path, and the callback's token. A
block calls another platform route with that base URL and token, acting for
the call it serves, as `observe.NodeReportsClient` does to read node reports.

Because the token goes to that address, `PlatformFrom` answers an error for one
that is not an https origin such as `https://api.example.com`. A port may
follow the host, and nothing else. A platform on the same machine, at
`localhost`, `127.0.0.1` or `[::1]`, may use http.

`events.ReportCommit(ctx, repository, commit)` tells the platform that a commit
landed on a repository a cluster or a Docker host reads. The platform passes
the report down that cluster's or host's commit stream, so the cluster's Argo
CD or the host's agent pulls the repository at once instead of waiting for its
own timer. It posts one request to `POST /v1/gitops-commits` with the
callback's token, and makes no second request, even after a failure. The
repository is the GitHub `owner/name` the reader pulls:

```json
{"repository": "acme/docker-host-sub-host0123456789", "commit": "2d266ec0449adf437f9226b938817a45da1ed95c"}
```

It returns an error when the platform answers anything but 202, cannot be
reached, or the request carries no callback. Log that error and carry on with
the commit, never undoing or failing it, since the reader's own timer still
takes it. `hostRepo.commit` in `helpers/dockerhost` reports
each commit it lands on a host's repository this way.

## Fetching a copy's jobs from the platform

A copy is one running process of your operator. `helpers/sender` lets a copy
fetch its own jobs from the platform and send back each answer, so the platform
never has to open a connection to it. A release is one version of your block,
and every copy belongs to one release. A job is one signed lifecycle call the
platform would otherwise send to the operator's `/hook`. An enrolment is the
platform's record that a copy's key may fetch its release's jobs. A copy gets
it once, with an enrolment code or with the token its cluster gave it. A copy
with no enrolment keeps serving
lifecycle calls unchanged: `sender.Run` returns at once, and the platform keeps
calling its `/hook`.

A release whose manifest names no `spec.lifecycle.endpoint` has no `/hook` for
the platform to call. The platform then places every job of that release for
its enrolled copies to fetch. A copy of such a release that holds no enrolment
gets no job at all, so enrol each copy before an app subscribes to the release.

No platform release takes event messages yet. The one that will is the first
platform release built on the kit release that ships this sender, since the
platform checks each message against the kit's schema. Until then the platform's
send route takes two kinds of message alone: a job's result, and a renewal, the
message a copy sends every 20 seconds to keep holding a job it fetched. So a
copy that fetches its own jobs loses its progress events. The sender logs each
refused event as not sent, with an answer of 400 whose text reads
`the message must be a JSON object with job, claim and kind`.

The kit cannot tell you when that platform release ships, so test for it on a
scratch block, your block published under an id of its own that no app uses
yet. A subscribe takes a block's current release, so a scratch version of your
own block would reach every app that upgrades. The steps below use the tools of
mitstack's MCP server, and [Starting the sender](#starting-the-sender) explains
how to reach it:

1. Create the scratch block with the tool `create_block`, giving it an `id` of
   its own, and push your block's code into the repository it answers, with a
   handler that calls `events.EmitProgress` during a subscribe. Its CI
   publishes the release through the kit's publish workflow, as
   [Running the block checks](block-checks.md) shows. Then deploy a copy of
   that release.
2. Enrol that copy with a code of its own, asked for under the scratch block's
   id.
3. Create a test app with the tool `create_app`. Then call the tool
   `subscribe` with the scratch block's id as `blockId` and the test app's id
   as `appId`, so the subscribe reaches the copy as a fetched job.
4. Once the subscription settles, read the copy's log. A refusal line means the
   platform still refuses event messages. No refusal means it takes them, and
   only then give a copy of a release in use a code.

Never run this test on a release in use. Once a copy of a release has enrolled,
the platform sends that release's jobs only to its copies, for good.

### Starting an operator in one line

An operator that serves `/hook`, `/logs`, `/healthz` and the root `/`, and
nothing else, needs no start code of its own. `operator.Main`, from the package
`github.com/mitstack-eu/block-kit/helpers/operator`, is its whole `main`:

```go
func main() { operator.Main(newConfig) }

func newConfig(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
	return handler.Config{Resource: block{}, Manifest: manifestYAML, JWKSURL: jwksURL, Logs: logs}, nil
}
```

A block that declares resources also fills `Observers` and `Types`, left out
here.

`newConfig` is the block's own function. It receives the address of the
platform's signing keys and the buffer `GET /logs` answers from, and returns
the configuration [Building a handler](handler.md#building-a-handler)
describes. `Main` does the rest, in this order:

1. It copies every line of Go's standard logger into the log buffer, which
   keeps the last 500.
2. It reads the signing keys' address through `sender.JWKSURLFromEnv`.
3. It starts the egress forwarder, as
   [Calling out through the egress guard](#calling-out-through-the-egress-guard)
   describes, and only then calls `newConfig`, so a call `newConfig` makes
   already goes through the guard.
4. It listens on the address in `LISTEN_ADDR`, or on port 8080 when that
   setting is empty, and serves through `sender.Serve`, which also starts the
   sender.

`GET /` answers 200 as `/healthz` does, because a hosting platform may probe the
root before it sends your operator any traffic.

Because `Main` serves `/logs`, blockverify asks your block for a test named
`TestNoSecretLeak_LogsEndpoint`, to prove that no secret shows there.
[Testing a block](testing.md#the-tests-blockverify-requires) lists it.

On SIGTERM or an interrupt, `Main` lets the calls and jobs under way finish
for up to 25 seconds, which leaves room within the 30 seconds Kubernetes gives
a pod to stop. A setting it cannot use, an error from `newConfig` or an address
it cannot listen on ends the process with status 1 and a line that says which.

Two options change the stop, for an operator that does long work or works on
after it has answered a call. This one interrupts the programs it runs, and
gives them five minutes to undo what they hold:

```go
operator.Main(newConfig,
	operator.WithStopLimit(5*time.Minute),
	operator.WithWork(runs.Interrupt, runs.Wait))
```

`WithStopLimit` replaces the 25 seconds. The host must wait longer than that
before it kills the process, so on Kubernetes set the pod's
`terminationGracePeriodSeconds` a few seconds above it.

`WithWork` names two functions of your own. `Main` calls the first as the stop
begins, while the calls under way still run, so it tells your work to end and
returns without waiting. `Main` calls the second once every call has ended, so
it also waits for work the last call started. Its context ends at the stop
limit, and it returns an error naming what is left when the work did not end.
That error, or a call that outlasts the limit, ends the process with status 1
and a line that says so.

An operator with a route of its own starts itself as the next section shows. It
also starts the egress forwarder itself, with `egressforward.Start`, before its
first call out.

### Starting the sender

A copy is one running process of your operator. A job is one signed lifecycle
call that the platform hands to a copy to fetch, in place of sending it to
`/hook`. An enrolment is the platform's record that a copy's key may fetch its
release's jobs.
[Fetching a copy's jobs from the platform](#fetching-a-copys-jobs-from-the-platform)
says more about each. The sender is the part of `helpers/sender` that enrols a
copy and fetches its jobs. Serve your routes through `sender.Serve`, from the package
`github.com/mitstack-eu/block-kit/helpers/sender`, which answers the platform's
calls and starts the sender beside them. The sender answers each fetched job
through the server's own handler, so a job gets the same answer as the same
call to `/hook`.

In the example below, `h` is the kit's handler from `handler.New`, and `routes`
is your operator's own `http.ServeMux`, which sends `/hook` and `/logs` to `h`
and answers `/healthz`. `ln` is your listener, and `ctx` ends when your process
gets SIGTERM. `Serve` runs `Server` on `Listener` itself, so do not call
`Server.Serve` as well:

```go
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
defer stop()
err := sender.Serve(ctx, sender.Serving{
	Server:    &http.Server{Handler: routes, ReadHeaderTimeout: 10 * time.Second},
	Listener:  ln,
	Config:    sender.ConfigFromEnv(os.Getenv),
	StopLimit: 25 * time.Second,
	Release:   h,
})
```

`Release` is what names the block and version a token enrolment declares, a
token enrolment being a copy enrolling by the token its cluster gave it, as the
token file paragraph further down this section sets out. The kit's handler
answers the block and version from the manifest, so no operator types them. With
no `Release`, `Serve` takes them from the server's handler when that handler is
the kit's own. `Config.BlockID` and `Config.Version`, when you set them, win
over both. `sender.ConfigFromEnv` leaves those two fields empty.

When `ctx` ends, `Serve` ends the fetch it has open and starts no other. The
calls in flight still get their answers and the jobs in flight still send their
results to the platform, for up to `StopLimit`. The platform hands out a job in
its answer to a fetch. When that answer had begun to arrive as `ctx` ended,
`Serve` goes on reading it and serves the job, both within `StopLimit`. Ending
the open fetch takes a moment. A job the platform hands out in that moment is
served too, when its whole answer still arrives. So this copy may answer a job
that was created just after the stop.

`Serve` returns nil once everything in flight has finished. At the limit it
stops waiting for the calls, cancels the jobs still running and returns an
error naming the limit and the ids of those jobs. A job still arriving at the
limit is not started. When the header lines of its answer had arrived, `Serve`
logs the job's id, or that the id had not arrived.

A copy holds a claim on each job it fetched, the hold it keeps by
renewing it every 20 seconds. A cancelled job sends no result and stops
renewing, so its claim lapses. The platform then hands the job to another copy,
or fails it in the two cases that step 4 of
[How a copy serves a job](#how-a-copy-serves-a-job) names. Give your process a
few seconds more than `StopLimit` between the signal and its kill.

A stopping copy can still miss a job. The platform may hand one out before it
sees that the copy stopped asking. When the copy stops reading before the header
lines of that answer have arrived, it cannot know of the job and logs nothing.
The job waits until its claim lapses.

A sender that stops, say on a refused enrolment, logs why and leaves the copy
answering the platform's calls. When the listener fails, `Serve` stops as it
does when `ctx` ends. It returns the listener's failure alone when everything
in flight finished within `StopLimit`. When calls or jobs are still running as
`StopLimit` passes, it joins the failure with an error naming that limit, one
for the calls in flight and one for the fetched jobs, whichever still run.
Before it serves, `Serve` refuses a
`Serving` that has no `Server`, no `Server.Handler`, no `Listener` or no
`StopLimit` above zero. It also refuses one where neither `Release` nor the
server's handler nor `Config` names a release, even for a copy given a code,
so a wiring that could never enrol by token fails at its first start.

An operator that runs its own server instead starts `sender.Run(ctx, h, cfg)`
beside it, with `h` the kit's handler, which names its release, and `cfg` from
`sender.ConfigFromEnv(os.Getenv)`. `sender.Run` blocks until `ctx` ends or
the sender stops, so start it in its own goroutine. It cancels the jobs in flight as soon as `ctx`
ends. It does not start a job that is still arriving then, or that it has not
started yet. When the header lines of that job's answer had arrived, it logs the
job's id, or that the id had not arrived.

An org is the account on mitstack that owns your block, and each person in it
holds a role. An org admin is a person whose role in the block's org is owner
or admin. `sender.ConfigFromEnv` reads four settings. Each name is a constant
of the package, so an operator that deploys copies sets a setting through its
constant rather than typing the name again.

| Setting | What it holds |
|---|---|
| `MITSTACK_API_ORIGIN`, the constant `sender.OriginSetting` | The platform's https origin, such as `https://api.mitstack.dev` |
| `MITSTACK_ENROLMENT_CODE`, the constant `sender.EnrolmentCodeSetting` | The one-hour code for one block and version, which only an org admin can ask for |
| `MITSTACK_PLATFORM_TOKEN_FILE`, the constant `sender.TokenFileSetting` | The path of the token the copy's cluster issued it, such as `/var/run/secrets/mitstack/token` |
| `MITSTACK_SENDER_KEY_FILE`, the constant `sender.KeyFileSetting` | The file the copy keeps its key and enrolment in, on a volume that outlives a restart |

The package also names `MITSTACK_JWKS_URL`, the address of the platform's
signing keys, as `sender.JWKSURLSetting`. `sender.JWKSURLFromEnv` reads it for
the handler's `JWKSURL`, and falls back to the key set beneath
`MITSTACK_API_ORIGIN`, as [Building a handler](handler.md#building-a-handler)
shows.

A token file lets a copy enrol with nobody acting. The cluster that runs the
copy mounts a Kubernetes service-account token, the credential Kubernetes
issues a pod, whose audience is the platform's origin. The cluster renews the
file in place before the token ends. The platform checks the token against the
cluster's own keys, and enrols the copy only for a release it admitted that an
app uses. The enrol request names that release, which the kit's handler answers
from the manifest's id and version through its `Release` method. `Serve` asks
`Serving.Release`, or else the server's handler, and `sender.Run` asks its
handler argument. In both, `Config.BlockID` and `Config.Version` win when you
set them. A mux or a middleware in front of the kit's handler has no `Release`
method, so pass the kit's handler itself, as `Release` for `Serve` or as the
handler argument for `sender.Run`, or set both fields; otherwise `Serve` and
`sender.Run` refuse to start.

A copy given both a code and a token file enrols by the code and leaves the
token unused. A copy enrolling by token may leave `MITSTACK_SENDER_KEY_FILE`
unset, and then holds its key in memory and enrols again after each restart. A
copy given neither a code nor a token file starts no sender. `Serve` and
`sender.Run` then log a line beginning `sender: no enrolment` that names both
settings. `Serve` goes on answering the platform's calls, and `sender.Run`
returns nil.

To ask for a code, the admin connects an MCP client, such as an AI assistant,
to mitstack's MCP server at `https://api.mitstack.dev/v1/mcp` and signs in
through the browser as themselves. The tool `list_blocks` gives each block's
`id` and `version`. The tool `create_agent_enrolment_code` then takes that id
and version, and answers the code. The admin hands the code to whoever deploys the
copy, who sets it as `MITSTACK_ENROLMENT_CODE` within its hour. The API route
behind that tool is
`POST /v1/blocks/{id}/versions/{version}/agent-enrolment-codes`. It refuses an
org token, a token that names no person, since its record names the admin who
asked.

`sender.Run` refuses an origin that is not https or that carries a user, a path
or a query. It also refuses a code with no key file, a key file another user
can read, a token file that is missing or holds no token, and a copy enrolling
by token whose handler names no release, all before it sends any request. It
follows no redirect, so the code and both tokens go to the origin alone.

### How a copy enrols

1. With a code or a token file and no stored key, the copy makes an Ed25519
   key pair.
2. It sends the public half to `POST /v1/agent/enrol`, with the code, or with
   the token and the release it runs.
3. It writes the private key and the enrolment id the platform answers to the
   key file, with mode 0600. Beside them it keeps a hash of the code, or the
   release it enrolled by token for. It never writes the token.
4. From then on the key proves the copy, so a restart after the code's hour
   keeps its enrolment.
5. A copy given a different code, or running a release its stored key was not
   enrolled for, enrols again. So a new release fetches its own jobs. A copy
   that keeps the old code keeps the old release's enrolment until that
   release leaves use.

A refused code ends `sender.Run` with `sender.ErrEnrolmentRefused`, and the
copy logs that it needs a new enrolment code. A refused token, answered 401,
does not end the run. The copy logs the platform's reason, waits a back-off and
tries again, reading the token afresh each time. Any other refusal of a token,
such as 422 for a release the platform has not admitted or no app uses, ends
`sender.Run` with an error that quotes the platform's answer. No log line,
error or key file carries the token.

The enrol request carries no header. By code it carries the code and the
public key alone:

```json
{"code": "<the admin's code>", "publicKey": "dR5YmeL6icSSF6WccFtb9fgekb8lORiq5iXyf_Zle04"}
```

By token it carries the token and the release in place of the code:

```json
{"serviceAccountToken": "<the cluster's token>", "publicKey": "dR5YmeL6icSSF6WccFtb9fgekb8lORiq5iXyf_Zle04", "blockId": "my-block", "version": "1.4.0"}
```

`helpers/sender/testdata/agent-enrol-request.golden.json` holds the platform's
schema for this request, `AgentEnrolRequest` in the platform's
`api/openapi.yaml`, with the platform commit it was copied from. A test checks
both forms against it, so a request the platform would refuse fails here
first.

### How a copy serves a job

The platform keeps one line of waiting jobs for each release. A copy that
takes a job holds a claim on it, a numbered hold that lapses unless renewed.

1. The copy asks `POST /v1/agent/fetch`, carrying nothing but a token its key
   signs. The platform alone decides which release's line the copy reaches.
2. The platform holds that request up to 50 seconds while no job waits. That
   held request is the loop's wait, so the copy never asks on a timer. An empty
   answer that comes back within a second waits a second before the next ask.
3. A job arrives as the signed body the lifecycle call would carry. The sender
   runs it through your handler inside the process, at `/hook`, or at `/logs`
   for a logs read. A logs read gets 10 seconds to answer, the same limit the
   platform's own call to `/logs` has. Any other job gets the call limit its
   request names, `contract.Request.CallLimit`, the time the platform waits
   for that call. At that limit the handler's context ends, and the job is
   answered 504 with an `error` naming the limit, since the platform has
   stopped waiting. That holds whether the handler is still running or returns
   as its context ends. The sender logs a handler that answers after its limit.
   A handler that panics answers 500.
4. While the job runs, the sender starts a renewal of its claim every 20
   seconds, each on its own, so a renewal the platform is slow to take never
   delays the next one. A claim lasts 60 seconds from the last message the
   platform took, so a copy that dies returns its jobs to the line within a
   minute. A copy stops a job by its own timer 55 seconds after it sent the last
   message the platform took, or after the job arrived when the platform has
   taken none yet. The handler's context ends then, which cuts off a provider
   call that carries it, and the copy sends no result. The platform then puts
   the job back in line for another copy. It fails the job instead when this
   was the third claim on it that lapsed, or when the job hands out a
   credential, which the stopped copy may have created already. Pass that
   context to every call your handler makes, since a call without it runs on.
   A few clean-ups in the kit leave the context on purpose, so that a failed
   job leaves nothing half done. The clean-ups of `robot.Helper`,
   `robot.Installer` and `OpenRescueWindow` still end with the claim, because
   they use `claim.CleanUp`, which
   [Cleaning up after a call ended](#cleaning-up-after-a-call-ended)
   describes. With `hostexec.WithDetachedPoll`, the wait for a command that
   already runs on a host does not end with the claim. It goes on as long as
   that command's timeouts allow. `OpenBao.Verify` also discards its scratch
   copy after the claim ended, because that copy holds every secret of the live
   store.
5. The sender sends your handler's status and body back as the job's result,
   a `result` message to `POST /v1/agent/send`, which the platform treats as
   the lifecycle call's answer.

A copy holds at most eight jobs, `sender.MaxJobs`, and asks for no other until
it answers one.

### Cleaning up after a call ended

A call that fails because its context ended may still have to undo what it
began, so its clean-up needs a context that goes on. A plain
`context.WithoutCancel` goes on too long. Once the copy's claim on the job has
ended, another copy may work on the same resources, and a late clean-up would
delete what that copy uses. `claim.CleanUp` from `helpers/claim` gives a
context that ends then:

```go
cleanUp, end := claim.CleanUp(ctx, 5*time.Minute)
defer end()
err := deleteServer(cleanUp, id)
```

`ctx` is the handler's context or one made from it, and `deleteServer` is the
block's own. When the block ends `ctx` itself, for example with a shorter time
limit for one step, the clean-up goes on, for five minutes at most. When the
copy loses the job, the clean-up ends too. That happens when nothing has renewed
the claim until five seconds before it lapses, when the platform answers that
the claim is gone, when the handler's call limit passes, and when the platform
refuses the handler's answer or has not taken it five seconds before the claim
lapses. It also happens when the copy itself shuts down with the job still
running, because nothing renews the claim from then on. Under `sender.Serve`
that is once `StopLimit` has passed. Once the platform took the
answer, no other copy gets that job. The clean-up of work the handler left
running then goes on, even though the platform refuses that work's later
events. In a call the platform makes over HTTP there is no claim, so only the
five minutes count.

Work that a handler leaves running after its answer needs such a context for
itself, not only for its clean-up. Under a plain
`context.WithoutCancel(ctx)` it goes on when the copy lost the job. Start it
under `claim.CleanUp(ctx, limit)` instead, with a limit long enough for the
whole of it, and call the `end` it returns when the work is done.

A clean-up that ended early leaves its resources standing, so the block has to
find them in its next call and go on from there. That call comes when the
platform puts the job back in line, or when the engine or a person, such as
with Retry, sends the request again. Until then the resources stay. The
platform does not put the job back after its third lapsed claim, after the
first one of a job that hands out a credential, or after the call limit
passed.

### What a copy sends while a job runs

An event your code emits through `helpers/events` during a fetched job goes to
`POST /v1/agent/send` as a message, in place of the request's events callback.
A message carries text for people and may carry facts, named values beside the
text. Three functions in `helpers/events` keep secrets out of what the copy
sends:

| Function | What it does |
|---|---|
| `events.CutSecrets` | Replaces with `[REDACTED]` each given secret value in one text, and each part shaped like a secret, such as a private key, a bearer token or the value after `password=` |
| `events.CutMessage` | Runs `CutSecrets` over a message's text and over each of its facts that holds text |
| `events.CutWhole` | Replaces all of a message's text with `[REDACTED]` |

Before it sends an event, the sender runs `CutMessage` with every secret value
the job's request carries. When the job's body does not decode, its secret
values cannot be read, so the sender runs `CutWhole` instead.

The sender runs `CutSecrets` with the same values over the text of the result
too. At its top level that is `error`, `statusDetail`, `lastError` and
`replacesUnknown`. Under each resource's `ensure`, `observe` and `delete`
outcome it is `error`, `statusDetail`, each finding's `text` and `fix`, the
`cause` and `detail` of `unhealthy` and of `degraded`, `waitingOnPerson`'s
`action`, `removing`'s `waitsOn`, `kept`'s `reason`, and the `title`, `text`
and `link` of `operatorMessage`. The result's `outputs`, `secretOutputs`, `resourceSecretOutputs`, `ownSecrets`, `credential` and `lease`
go as your handler wrote them, since the platform seals the secret ones. A body
that is not a JSON object goes uncut, which only a handler of your own that
answers in plain text would send. A handler's panic is logged through
`CutSecrets` with the same values. A renewal carries no text.

A progress message looks like this:

```json
{"kind": "progress", "job": "job_8f2c", "claim": 2, "sequence": 1797426820503582,
 "at": "2026-12-01T17:02:11Z", "text": "Applied 3 of 7 resources"}
```

A message's `kind` says what it reports. The emit functions in
`helpers/events` take text alone, so a message the sender sends carries no
facts today. `contract.CheckFacts` holds the facts
each `kind` may carry, the schema the platform checks a message against:

| A message of `kind` | May carry |
|---|---|
| `progress` | `stage` as text, and `done` and `of` as whole numbers of zero or more |
| `completed` | None |
| `failed` | None |
| `unhealthy` | `resource` as text |

Your operator's code sends the first three kinds, through
`events.EmitProgress`, `events.EmitCompleted` and `events.EmitFailed`. An
`unhealthy` message would also come from your operator's code, to report that
one of its resources has failed and have the platform judge that resource's
health at once. No function in `helpers/events` sends it yet, so no copy sends
one today. It is apart from `contract.Unhealthy`, the field your handler fills
in on a resource's call outcome within a result.

### When the platform cannot answer

A fetch, an enrolment or a result that the network or a 5xx answer fails is
asked again after a wait. The wait starts at one second and doubles up to a
minute. A fetch, an enrolment or a result answered 429 waits the seconds its
`Retry-After` names, at most 15 minutes, `sender.LongestRetryAfter`, and then
asks again. A 429 that names no wait backs off as a 5xx does. The sender logs
each such answer with the platform's text. A result is sent again only while
its claim can still hold.

After a 5xx answer, or a call the network fails, the sender opens a new
connection for its next request. The platform's name may point to another
address by then, and an open connection would keep reaching the old one. For
example, a fetch answered 503 waits one second, looks the name up again and
asks the address it finds. A job running at that moment carries on: a message
already on its way ends over the connection it has, and the job's result goes
over the new one. A 429 or an empty answer comes from a platform that works, so
it keeps the connection.

A failed event is not sent again, and your operator may send the next one at
once. The sender therefore replaces its connections at most once a second,
however many events fail, and sends the ones in between over the connections it
has. The limit does not count connections: requests sent together right after a
replacement may each open one of their own.

A fetch, an enrolment or a result waits at least that second after a failure, so
it is asked again over a new connection, except when another message, such as an
event, fails near it:

1. An event fails while a fetch is held, and the sender replaces its
   connections. If that fetch then fails too, the next one goes out over the
   replacement, which may reach the same address.
2. A fetch fails, and less than a second before its wait ends an event replaces
   the connections and fails over the new ones. The fetch is then asked again
   over those.

If that attempt fails too, the first request sent a second or more after the
last replacement opens a new connection and looks the name up again.

The sender opens these connections through a clone of your
`sender.Config.Client`'s `*http.Transport`, with your proxy and TLS settings.
When you give none, it clones `http.DefaultTransport`. It never closes a
connection your operator's other calls use.

A transport of a type of your own cannot be cloned. The sender uses it as it
is, and that transport decides when to open a new connection. Wrap your
`*http.Transport` in such a type when the sender needs what a clone leaves out:
a protocol you registered with `RegisterProtocol`, or an HTTP/2 setting you made
through `golang.org/x/net/http2`.

A 403 on a fetch ends `sender.Run` with `sender.ErrReleaseNotAdmitted`. The
platform answers 403 while it does not accept the block release the copy runs
for agent jobs, even though the copy's enrolment is valid, and no retry changes
that. A 401, below, is the answer about the enrolment itself. The copy logs the
platform's text, and you start it again once the platform accepts that release.

A 401 on a fetch means the copy's enrolment is gone: someone removed it, or no
copy used it for seven days. A copy enrolling by token waits a back-off, enrols
again with the token read afresh, and carries on fetching. A copy enrolling by
code ends `sender.Run` with an error and logs that it needs a new enrolment
code, and you then delete its key file and give it a new code. A redirect on an
enrolment or a fetch also
ends the run. A 409 on any message stops the job, since the claim it was sent
under is no longer current. An event the platform refuses is logged and not
sent again.

The code lives in `helpers/sender/sender.go`, `enrol.go`, `connections.go` and
`job.go`, and `helpers/sender/sender_test.go` drives it against a fake of the
platform's three routes.

## Reading each thing once in a request

The handler gives every request the platform sends a block a cache, so a
block's passes over the same data cost one read each. A block gets this with no
code of its own when it reads a GitOps repository through
`gitops.GitHubRepository`, the reports a cluster's nodes send through
`observe.NodeReportsClient` or `observe.NodeReported`, and Argo CD's sync
notifications through `gitops.PlatformNotifications`.

The handler observes a block's resources in a pass: once in each `validate`,
and once after the block's own work in a `subscribe`, an `upgrade` or an
`unsubscribe`. Each pass opens its own snapshot, a single view of data that
changes over time, and the changing reads below are kept within that pass
alone. The block's own `Ensure` and `Delete` run outside any snapshot.

Take an `unsubscribe` whose `Delete` reads a server, then deletes it. The pass
that follows opens a new snapshot, reads the server afresh and finds it gone.
It never answers from the `Delete`'s reading, even when the `Delete` read under
a snapshot of its own.

A block may open a snapshot itself with `reqcache.Snapshot`. Inside a pass, it
joins the pass's snapshot, so the pass still reads each thing once. Outside a
pass, each call opens a new one.

Only one `validate` may write: the one the platform sends after a `subscribe`
or an `upgrade` to let the block finish the work that call started. It alone
carries `"settling": true` and names no resource. Every other `validate` is
read-only, and the kit's GitHub and Hetzner clients refuse its writes, so it
commits nothing. The handler guide's section on
[a validate that must write nothing](handler.md#a-validate-that-must-write-nothing)
says more.

| What is read | Kept for |
|---|---|
| A commit's listing, a file of a commit, present or absent, the files a commit changed, and that GitHub knows the commit | The request, since a commit never changes |
| A cluster's node reports, and an app's newest Argo CD notification at a revision | The snapshot of one pass |
| The repository's head | The snapshot of one pass in a read-only `validate` |

Some reads are never kept. Any other request reads the head on every call,
because it may commit: a commit retried after the branch moved, or a read
after your own commit, must see the new head. Outside a pass, a request reads
the node reports and the notifications afresh. That way a block that waits
inside its `Ensure`, polling with `gitops.Wait`, still sees a report or
notification that arrives during the call. An observer must not wait for a
change: within its pass, every repeat read gets the snapshot's first answer, so
the change would never show. A read that failed is
not remembered, so the next ask tries again. Nothing in the table is shared
between two requests, so one organisation's request never gets what another's
token read. Only `reqcache.PerCheck` shares a read between requests, and only
between those of [one health
check](handler.md#the-requests-of-one-health-check) of one subscription.

A block with a source of its own calls `reqcache.Immutable(ctx, key, read)` for
data that cannot change, and `reqcache.Viewed` for data that changes but may
be read once in a pass. Both read every time when the context carries no
cache. Callers that ask for the same key at the same moment share one read. When
that read fails, one of the others reads again, so no caller gets another's
failure. A caller whose own context ends stops waiting. A `read` must not ask
for its own key, since it would wait for itself. `reqcache.Kept(ctx, key)`
returns what the request already read of a key, and neither reads nor waits.

## Holding a short-lived credential

`helpers/credrefresh` caches a credential of any type and renews it before it
expires. `credrefresh.New(resolve)` takes a function that mints a credential
and its expiry, and `Get(ctx)` returns a usable one. It mints a fresh one
inside the renewal margin, `credrefresh.DefaultRenewMargin`, ten minutes, which
the `RenewMargin` field overrides. It fails closed: a
mint that fails or returns an expired credential is an error, never a stale
credential, and a zero expiry counts as unknown and is never cached.

```go
tokens := credrefresh.New(func(ctx context.Context) (string, time.Time, error) {
	return mintInstallationToken(ctx)
})
token, err := tokens.Get(ctx)
```

## Asking the platform for a lease

A lease is one short-lived credential for a resource, such as a signed upload
link for a storage bucket. The resource's provider, the block whose
subscription created the resource and manages it, mints the lease for the
caller that asks.
[Leasing a short-lived credential](handler.md#leasing-a-short-lived-credential)
describes the provider's side. `helpers/lease` is the asking side. This
section is for a block author whose block runs a program on its node, the
machine that reports to mitstack, and that program needs such a credential.

The node asks with its report token, the secret it also sends its reports
with. The node receives that token once, in the platform's answer when it
enrols, and keeps it on its own disk: a Docker host in a file, a cluster in a
Kubernetes Secret. Only the node holds the token, so the program that asks for
a lease runs on the node. An operator holds no report token, since the platform keeps only a digest of it
and sends none in a lifecycle call.
[ADR 0124](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0124-a-block-or-host-leases-a-short-lived-credential-from-a-resources-provider-through-one-platform-route-and-one-kit-operation.md)
holds the reasoning. The program hands the helper the platform's address and
the token:

```go
platform := lease.Platform{BaseURL: "https://api.mitstack.dev", Token: reportToken}
answer, err := platform.Ask(ctx, "scaleway.cockpit", map[string]string{"signals": "metrics,logs"})
```

`Ask` sends one `POST /v1/cluster-leases` with the token as its bearer and
this body:

```json
{"resource": "scaleway.cockpit", "want": {"signals": "metrics,logs"}}
```

`resource` is the reference your manifest uses for a resource the block
requires or provides: its exact type, or its name where two share a type.
`want` is nil or any value that encodes as a JSON object, which the platform
forwards to the provider unread. `answer.Credential` holds the provider's
credential as raw JSON for your code to decode, and `answer.ExpiresAt` its
expiry.

| The route answers | `Ask` returns |
|---|---|
| 200 with a credential that has not expired | The `lease.Answer` |
| 401, for an unknown token or a subscription being removed | A `*lease.Refusal` with `Status` 401 |
| 404, when the node's block neither requires nor provides the resource | A `*lease.Refusal` with `Status` 404 |
| 409, when the provider's block does not list `lease` | A `*lease.Refusal` with `Status` 409 |
| 502, when the provider refused or failed to mint | A `*lease.Refusal` with `Status` 502 and the route's fixed message |
| 503, when the provider is not ready, such as while its subscription is still being built, or when the platform has paused its engine | A `*lease.Refusal` with `Status` 503 and, in `RetryAfter`, the wait the answer names |
| Any other status, or a refusal whose body is not the route's own, as a proxy in front of the platform answers | A `*lease.Refusal` with that status and a fixed message |
| 200 with an expiry that has passed, or with no credential or expiry | An error naming what the answer lacks |

`Ask` sends one request and waits in no loop of its own. After a 503 your
program decides when to ask again, such as on its next scheduled run, and
`RetryAfter` is how long the platform asks it to wait. Read a refusal's fields
with `errors.As`. An error's text names the resource, the status and the
platform's message. It never holds the token, and a message that holds a URL
is withheld:

```text
lease of "scaleway.cockpit": the platform answered 503: lease is not available yet; retry later (Retry-After 30s)
```

`Platform.HTTPClient` is optional. Without one, `Ask` waits ten seconds at most
and follows no redirect, so the token reaches no other host. A client of your
own brings its own timeout.

## Running a script on a server

`helpers/hostexec` runs one shell script on a host and waits for it, without
streaming output or holding a connection. A `hostexec.Host` names the
transport in `Kind`, `hostexec.KindSSM` for an AWS Systems Manager
RunShellScript document or `hostexec.KindSSH` for an SSH connection, and the
`Target`, an EC2 instance id or `user@hostname`. `hostexec.Run` returns an
error for a failed script, and `hostexec.RunOutput` also returns its trimmed
standard output. A failed SSM command arrives as a `*hostexec.CommandFailed`
carrying its exit code and output.

An SSM script never carries a secret, because AWS records every command in
CloudTrail. An SSH host's `Credential` is its PEM private key, which
`hostexec` writes to a private file for the one call. `Region` has no default,
and a non-empty `Env` replaces the subprocess environment, as
`cloudid.Env` builds it. The options `WithComment`, `WithDeliveryTimeout`,
`WithExecutionTimeout` and `WithDetachedPoll` tune an SSM call and are refused
on SSH.

A block that runs scripts on a host another block created reads where to
reach it from the host's outputs. A host resource reports `execKind`, the
transport, and `execTarget`, its address for that transport, and the block
finds them in `Desired.Bindings` under its host requirement's name.
`hostexec.SSMHost(kind, target, credential, region, env)` builds an SSM host
from them. It accepts only the kind `aws-ssm` (`hostexec.KindSSM`) and refuses
any other with `hostexec.ErrNotSSM`, whose message names only the kind it
accepts and none of the host's values. A block that sets no credential passes
`""`:

```go
host := d.Bindings["host"]
h, err := hostexec.SSMHost(hostexec.Kind(host["execKind"]), host["execTarget"], "", region, cloudid.Env(creds))
if err != nil {
	return err
}
out, err := hostexec.RunOutput(ctx, h, "docker ps --format '{{.Names}}'")
```

Here `region` is the subscription's AWS region and `creds` the credentials
`cloudid` resolved, both your block's own.

## Setting up a Docker host

`helpers/dockerhost` holds the setup of a host that runs apps as Docker
containers, so every block that builds such a host runs the same one. The host
gets Ubuntu's `docker.io` package and nothing else of Docker's. Its apps join
the Docker network `appnet`, and a `caddy:2` container in front of them
publishes ports 80 and 443. The package renders text only, and your block
writes it to the host, through cloud-init or over SSH.

The package gives you these files and values, where `edge` is your block's
`dockerhost.Edge`, described below:

| Name | What it is |
|---|---|
| `dockerhost.SSHLockdown()` | An sshd drop-in that turns off password, keyboard-interactive and root login, named to sort before cloud-init's own drop-in |
| `dockerhost.Setup()` | The setup script at `/usr/local/sbin/mitstack-host-setup`, which installs Docker, creates `appnet` and starts the edge |
| `edge.Setup()` | The same script, which also mounts the edge's `RouteDir` into the edge. Use it in place of `dockerhost.Setup()` whenever the edge sets `RouteDir` |
| `edge.Caddyfile()` | The edge's config at `/opt/app/Caddyfile`, which the setup script mounts into the edge |
| `edge.Site(route)` | The text of one route's site, with the edge's compression, to write as a `.caddy` file in `RouteDir` |
| `dockerhost.SiteNames(file)` | The hostnames such a `.caddy` file serves, to find out whether a hostname is taken on the host |
| `dockerhost.Package` | The one Ubuntu package to install, `docker.io` |
| `dockerhost.EdgeRunning` | A shell test that passes only while the edge container runs, for a readiness check |

Each file is a `dockerhost.File` with a `Path`, an octal `Mode` and the
`Content`. The setup script tries the Docker install and the edge start up to
ten times each, ten seconds apart, so one failed package download at boot
does not leave the host without them. It exits 1 when either never succeeds.

A `dockerhost.Edge` names what the edge serves. Each `dockerhost.Route` sends
one hostname to an upstream, a container on `appnet` written as `name:port`,
and caddy gets that hostname a publicly trusted certificate. `PublicIP` is
served too, on caddy's internal certificate authority and proxied to
`IPUpstream`, and plain HTTP is redirected to HTTPS. With no `IPUpstream`,
the IP answers 204 with no body.

Two options are off by default, so an edge that sets neither renders what it
always did:

| Option | What it does |
|---|---|
| `Compress` | Writes `encode zstd gzip` in every site, so caddy compresses each response the client accepts compressed |
| `RouteDir` | A directory on the host, such as `/opt/app/routes`, whose `.caddy` files the Caddyfile imports as more sites. `edge.Setup()` mounts it read-only, so a route added after boot needs a file in it and a caddy reload, not a new Caddyfile |

`edge.Site(route)` returns the text of one site, such as
`shop.example.com {\n  encode zstd gzip\n  reverse_proxy shop-app:8080\n}\n`
with compression on. Write it to `RouteDir` as `<app>.caddy`, then run
`docker exec caddy caddy reload --config /etc/caddy/Caddyfile`. `Site` refuses
a route that `Caddyfile` would refuse.
`Caddyfile` refuses these values, since each could break out of the config:

- an address that is not IPv4, an IPv4-mapped IPv6 address included
- a hostname of one label, a hostname that is an IP address, or one with a
  character other than a lowercase letter, a digit, a dot or a hyphen
- an upstream with no port, or a port outside 1 to 65535
- a hostname routed twice
- a `RouteDir` or a route's `UpstreamCA` that is not an absolute path of
  plain names

```go
edge := dockerhost.Edge{
	PublicIP:   "203.0.113.10",
	IPUpstream: "shop-app:8080",
	Routes: []dockerhost.Route{
		{Hostname: "shop.apps.mitstack.dev", Upstream: "shop-app:8080"},
		{Hostname: "blog.example.org", Upstream: "blog-app:3000"},
	},
	Compress: true,
	RouteDir: "/opt/app/routes",
}
caddyfile, err := edge.Caddyfile()
if err != nil {
	return err
}
```

### Opening an app only to its org's members

The sign-in companion is a small program that runs as one container on each
Docker host, beside the edge, the caddy container that takes the host's web
traffic. The edge asks it about each request to an app that opens only to its
org's members, through caddy's `forward_auth` directive, which lets a request
through only when another program answers it with a 2xx status. The companion
signs a visitor in through mitstack's OAuth routes, `GET /oauth/authorize`
and `POST /oauth/token`, the same ones an MCP client uses. It remembers each
member in a cookie only it can read, sealed with a key it keeps on the host.
It asks mitstack again whether the visitor is still a member at most five
minutes after it last asked. A removed member therefore loses the app within
five minutes. A person who is no member of the app's org sees mitstack's own
page saying so, with status 403, and the app never sees the request.

A `dockerhost.Route` turns this on with its `SignIn` field. With `SignIn`
unset, the route renders exactly what it did before. `dockerhost.SignIn` has
three fields:

| Field | What it holds |
|---|---|
| `AppID` | The app's mitstack id, such as `app_8d21b0c4`. The companion signs a visitor in under the OAuth client id `app:app_8d21b0c4`, which mitstack derives from the app itself, so no block registers a client |
| `SignInHostname` | The app's hostname under `apps.mitstack.dev`, such as `costs.apps.mitstack.dev`, where mitstack sends a member back after sign-in |
| `Hostnames` | Every hostname the app's route serves, the only ones a sign-in sends a visitor back to |

A docker-app-slice route for an app that also serves a custom domain renders
one site per hostname, each with the same `SignIn`:

```go
signIn := &dockerhost.SignIn{
	AppID:          "app_8d21b0c4",
	SignInHostname: "costs.apps.mitstack.dev",
	Hostnames:      []string{"costs.apps.mitstack.dev", "shop.example.com"},
}
edge := dockerhost.Edge{Compress: true}
var route strings.Builder
for _, name := range signIn.Hostnames {
	site, err := edge.Site(dockerhost.Route{Hostname: name, Upstream: "costs-app:8080", SignIn: signIn})
	if err != nil {
		return err
	}
	route.WriteString(site)
}
```

A visitor who opens the custom domain signs in on `SignInHostname`, since
mitstack sends members back only to a hostname under `apps.mitstack.dev`. The
companion then hands the session over to the custom domain with a link that
works once, within 60 seconds, and only in the browser that started the
sign-in.

Each route's site does three things, in order:

1. It deletes the five member headers, `X-Mitstack-User`, `X-Mitstack-Email`,
   `X-Mitstack-Name`, `X-Mitstack-Org` and `X-Mitstack-Role`, from every
   request a visitor sends.
2. It sends every path under `/.mitstack/` to the companion, which answers
   mitstack's return after sign-in, the custom domain's handoff and sign-out
   there. Sign-out ends the session only on a `POST` from the app's own page,
   and only on that hostname. A custom domain's sign-out leaves the session on
   `SignInHostname`, so the visitor's next visit there signs them back in.
3. It asks the companion about every other request through caddy's
   `forward_auth`, and passes it to the app with the five headers only on a
   2xx answer.

`Site` refuses an app id that is not 1 to 64 letters, digits, `-` or `_`, a
hostname in `Hostnames` that a route could not hold, and a `Hostnames` that
leaves out the route's own hostname or `SignInHostname`.

The companion's code is the package `helpers/signin`. Its program,
`cmd/mitstack-signin`, is built from that package into the kit's tools image,
at `tools.SignInPath`, with the CA bundle it trusts beside it. The
hcloud-docker-host block runs it from that image as a container named
`signin.ContainerName` on `appnet`. A volume at `/data` keeps its key and the
sessions signed out across restarts. It holds no mitstack credential. Each
call it makes carries the token mitstack issued for that one member and app,
which opens only `GET /oauth/userinfo`.

### Reaching an app over TLS on the host's own network

Some apps refuse to serve plain HTTP beyond their own container, so the edge
and the app's health check must reach them over TLS. For such an app the host
keeps a certificate authority of its own, issues the app a certificate from
it, and trusts only that authority when it reaches the app. Nothing in the kit
skips verifying a certificate.

The kit supplies the program `mitstack-cert`, which does the certificate
work. Before the first step below, the host copies the program out of the
kit's tools image, `tools.Image`, which is empty on main and names the image
by tag and digest in each tagged kit release, so a block takes it from the
kit release it pins. The block writes the kit's
script `copy-tool.sh`, whose text is `tools.CopyScript`, onto the host. The
value `tools.Cert` in `helpers/tools` is the program's entry in the tools
image: its path there, `/mitstack-cert/mitstack-cert`, and the sha256 that
`helpers/tools/tools.sha256` pins it to. `tools.Cert.Args(dest)` returns the
script's four arguments, where `dest` is the path of the file on the host
that the program lands in, such as `/usr/local/bin/mitstack-cert`. The host
runs `bash copy-tool.sh` followed by those arguments, and the script checks
the program against its sha256 before it writes `dest`, as
[Copying a tool out of an image by digest](#copying-a-tool-out-of-an-image-by-digest)
describes. Each step below runs the program from `dest`, written there as
`mitstack-cert`. The program is built from
`cmd/mitstack-cert` on the package `helpers/hostca`. The `<authority dir>`
and `<cert dir>` in the steps are directories on the host that the host
chooses, such as `/var/lib/app/ca` and `/var/lib/app/shop`.

Steps 1 to 4 belong to the host's own setup. Each time the setup runs, it
runs step 1 once, and steps 3 and 4 for every app. It also runs step 3 on a schedule well
inside a certificate's 90 days, so a certificate is replaced before it ends.
The host runs step 2 for an app only when step 3 calls for a new
certificate, which it does for an app that has none yet. Each run of step 2
writes a new key and certificate, replacing the pair already in
`<cert dir>`. Step 5 belongs to the app's container definition.

1. The host runs `mitstack-cert authority <authority dir>`, which makes an
   authority that lives ten years and may sign no further authority. The
   authority's certificate lands in `<authority dir>` as `ca.crt`, beside its
   key `ca.key` at mode `0600`. Run again, the program keeps the authority it
   finds. The authority directory never goes into an app's container, since
   it holds the key that signs every app's certificate.
2. For each app the host runs
   `mitstack-cert issue <authority dir> <container name> <cert dir>`.
   The certificate names the container, such as `shop-app`, and `127.0.0.1`,
   lives 90 days, and lands in `<cert dir>` as `tls.crt`, beside its key
   `tls.key` at mode `0600`. Straight after each `issue`, the host gives
   `<cert dir>` and the new `tls.key` to the app's user with `chown`, as
   [Who may read the app's key](#who-may-read-the-apps-key) describes,
   since the app cannot read the key until then. The host mounts `<cert dir>` read-only into the
   app's container at a path of the host's choosing, such as `/app-tls`,
   and tells the app, in the way the app takes its settings, to serve
   `/app-tls/tls.crt` and `/app-tls/tls.key`.
3. The host runs `mitstack-cert days-left <authority dir> <cert dir>`, which prints the whole
   days the certificate has left, such as `89` straight after issue, since a
   certificate issued a moment ago has a little less than 90 whole days left. Past the
   certificate's end it prints `-1` for the first day or part of a day, and
   lower after that. The host issues a new certificate when the count is 30
   or less, and also whenever the command exits non-zero. It
   exits non-zero when the certificate or its key is missing or unreadable,
   when the authority did not sign the certificate, or when the key
   is not the certificate's. The host restarts the app only after `issue`
   returns and the `chown` of step 2 is done, since `issue` replaces the key
   and the certificate one after the other, and the app cannot read the new
   key before the `chown`.
4. The host copies `ca.crt` into the edge's `RouteDir` under the name
   `dockerhost.HostAuthorityFile`, which is `mitstack-host-ca.crt`. Each
   `dockerhost.Route` to the app sets its `UpstreamCA` field to
   `dockerhost.EdgeHostAuthority`, which is
   `/etc/caddy/routes/mitstack-host-ca.crt`, the path the edge reads that copy
   at, because the edge mounts `RouteDir` at `/etc/caddy/routes`. The edge mounts that directory only when its `RouteDir` is set, so a
   host using `UpstreamCA` sets it. The edge imports only the `.caddy` files
   of that directory, so the copy
   is never read as a site. The host copies `ca.crt` before it writes the
   first such route, since caddy refuses its whole configuration while a
   route's trust file is missing.
5. The host copies `ca.crt` once more, into a directory of its own that holds
   that copy alone, and mounts that directory read-only into the app's
   container at `/mitstack-tls`. The app's health check runs the kit's health
   probe, `mitstack-probe`, with `-ca /mitstack-tls/ca.crt` and an `https://`
   address, as
   [Checking an app's answer from inside its container](#checking-an-apps-answer-from-inside-its-container)
   shows.

On success, `authority` and `issue` each print one line saying what they did,
such as `issued /var/lib/app/shop/tls.crt for shop-app and 127.0.0.1`, and
`days-left` prints the bare count, such as `89`. Nothing else goes to standard
output. When the program cannot do the work, it exits 1 and names the cause
on standard error. For a command it does not know, it exits 2 and prints its
usage on standard error. It refuses these:

- an empty directory, which an unset shell variable gives
- a container name that is not 1 to 63 lowercase letters, digits and inner
  hyphens
- an authority directory holding only one of `ca.crt` and `ca.key`, so a lost
  key is never quietly replaced by a new authority
- an authority that ends before a certificate issued now would

#### Who may read the app's key

The key belongs to the user who ran the program, at mode `0600`, and a
directory the program makes is at mode `0700`. An app whose user is not the
user who ran the program cannot read either. Docker's userns-remap makes this
so even for root in the container, since it maps a container's users to other
user ids on the host. The host then changes the owner of `<cert dir>` and of
the key in it, with `chown`, to the user id on the host that the app's
container user maps to. That id is the start of the remap range Docker reads
from `/etc/subuid` for its remap user, plus the user id the app runs as inside
its container. The remap user is `dockremap` when the daemon's `userns-remap`
setting is `default`, and its line in `/etc/subuid` reads
`dockremap:<start>:<count>`. The host runs this `chown` after every `issue`
and before it restarts the app, since each issue writes a new key file.

#### How the edge reaches an app over TLS

The edge's `IPUpstream`, the site that answers on the host's public IP,
always reaches its app over plain HTTP. A host therefore never points
`IPUpstream` at an app that serves only TLS.

A route with `UpstreamCA` set renders the upstream as `https://` and names the
container as the server, in Caddy's `tls_server_name` setting. That name is the one the edge checks the app's
certificate against, so the host issues the certificate for the same
container name the route's `Upstream` holds. For an app behind its org's sign-in, the route still
asks the sign-in companion first, as it does without `UpstreamCA`, and then
reaches the app over TLS. A route without sign-in renders like this:

```text
shop.apps.example.com {
  encode zstd gzip
  reverse_proxy https://shop-app:8080 {
    transport http {
      tls_trust_pool file /etc/caddy/routes/mitstack-host-ca.crt
      tls_server_name shop-app
    }
  }
}
```

A block's own tests can call `hostcatest.TLSServer`, from
`helpers/hostca/hostcatest`, to stand up an app serving a certificate the
host's authority issued, and `hostca`'s `EnsureAuthority`, `Issue` and
`DaysLeft` for the files themselves.

### Sizing an app against what the host holds

Every app on a Docker host reserves CPU and memory, and an app that keeps data
of its own also reserves disk, so a host takes no more apps than it can run. A
per-app block is one an app subscribes to on its own, such as
docker-app-slice, the block that lands an app's container on the host. The host repository is the private Git repository the host's own block,
such as hcloud-docker-host, creates for the host. The host's pull agent, a
container on the host, starts each of its top-level directories as one app.

Each per-app block records its app's reservation in that repository at
`<app>/reservations/<block>.json`, where `<app>` is the app's directory and
`<block>` the block's id. `cpuMillis` counts thousandths of a CPU core and
`memoryBytes` counts bytes, so this record reserves half a core and 512 MiB:

```json
{"cpuMillis": 500, "memoryBytes": 536870912}
```

A block whose app keeps data, such as a database, adds `diskBytes`, the bytes
its volume may fill. A record without it reserves no disk, so this one also
reserves 10 GiB:

```json
{"cpuMillis": 250, "memoryBytes": 268435456, "diskBytes": 10737418240}
```

`dockerhost.SumReservations(files, except)` takes the repository's files as a
`map[string][]byte` of each path, relative to the repository's root, to its
content. Your block reads them through its GitHub client, for example by
listing the tree at the head of `main` and reading each path that ends in
`.json` under a `reservations` directory. The function adds up every record,
whichever block wrote it, into one `dockerhost.Reservation`, whose fields are
`CPUMillis`, `MemoryBytes` and `DiskBytes`. It leaves out the path `except`, so
a block counts only what the other blocks hold. A top-level directory whose
name starts with a dot holds no app, so its files never count.

The function returns an error naming the record's path when a record does not
parse, holds more than one JSON value, lacks its CPU or memory amount, holds a
field a `dockerhost.Reservation` lacks, reserves a negative amount or takes the
sum past what an `int64` holds.

The host's allocatable capacity is what the host can give its apps once it
has kept back what its system needs. The host sends it in its node report, the
signed status a host posts to mitstack every few minutes, which [Signing a node
report](#signing-a-node-report) describes. It sits in the report's body under
`host.capacity.allocatable`, in the same three keys, as hcloud-docker-host's
host sends them:

```json
{"host": {"capacity": {"allocatable": {
  "cpuMillis": 3500, "memoryBytes": 7516192768, "diskBytes": 150323855360}}}}
```

`dockerhost.NewestReport` reads the host's newest report and returns it as a
`dockerhost.Report`. The kit reads the capacity strictly: all three keys must
be present, and each must hold a whole number of zero or more. A capacity
that passes is a `dockerhost.Allocatable`, which the report's `Allocatable`
method returns. One that fails counts as none, and the report's
`CapacityError` method names the key, as in
`host.capacity.allocatable lacks memoryBytes`.
[Reading what the host last synced](#reading-what-the-host-last-synced) covers
its arguments and the rest of what it returns.

Your block checks that its own reservation fits before it writes anything, by
calling `dockerhost.CheckRoom(report, found, ask, others)`. The `report` and
`found` arguments are what `dockerhost.NewestReport` returned, and `others` is
what `dockerhost.SumReservations` added up. The `ask` argument is a
`dockerhost.Ask` with three fields. `Part` names what is placed, such as
`shop` or `shop's database`. `Kind` names what the developer should give less
of, such as `app` or `database`. `Size` is the reservation it asks for.

`CheckRoom` answers one of five ways, so every per-app block treats a host the
same:

| The host | `CheckRoom` returns |
|---|---|
| Has sent no node report, or a report without allocatable capacity | A `handler.WaitForSignal` wait naming the missing capacity report, so the engine sends the subscribe again once the host reports |
| Sent a report whose capacity carries an `error` in place of `allocatable` | The same wait, quoting that error |
| Sent a report whose `allocatable` lacks a key, or gives one below zero or as anything but a whole number | The same wait, quoting the key, so a missing measure never reads as a full host |
| Is read absent by the platform, such as a server deleted outside mitstack | A `host-absent` refusal |
| Has too little free beyond what the others reserve | A `host-full` refusal naming the free and the requested amounts |

Otherwise it returns `nil` and your block writes its files. A refusal shows
in the console and nothing lands on the host. A wait writes nothing either,
and [Errors, refusals and panics](handler.md#errors-refusals-and-panics) says
how the engine answers it. `dockerhost.Capacity(report, found, part)` gives
the allocatable capacity alone, with the same wait and `host-absent` refusal,
for a block that checks something else between reading it and sizing.

Five more functions keep every block's sizes the same as the console's, which
reads the same inputs on its subscribe page:

| Function | What it does |
|---|---|
| `dockerhost.ParseCPU(v)` | Reads vCPUs to three decimals, such as `0.5`, or millicores, such as `500m`, into millicores |
| `dockerhost.ParseSize(v)` | Reads a whole number of `Mi` or `Gi`, such as `512Mi` or `10Gi`, into bytes, for memory and disk alike |
| `dockerhost.Free(allocatable, others)` | Takes what the others hold from what the host can give, an amount below zero when they overfill it |
| `want.Fits(free)` | Holds each amount of `want` within `free`. A reservation of no disk fits whatever disk is free |
| `dockerhost.Describe(r)` | Writes the amounts as the console does, such as `0.5 vCPU, 512 MiB and 10 GiB of disk`, rounded down, with the disk only when `r` holds some |

Each parse function returns an error saying what to give, which your block
puts in its refusal of the input. A block that lands an app named `shop`
checks its room like this:

```go
others, err := dockerhost.SumReservations(files, "shop/reservations/docker-app-slice.json")
if err != nil {
	return nil, err
}
ask := dockerhost.Ask{Part: "shop", Kind: "app", Size: want}
if err := dockerhost.CheckRoom(report, found, ask, others); err != nil {
	return nil, err
}
```

### Reading what the host last synced

The host's pull agent fetches the host's repository each minute and starts the
apps it holds, which this page calls a sync. A per-app block's observe answers
`contract.Present`, the app in place, only once the agent has synced a commit
that holds the block's files, and `contract.Unknown` while it cannot tell.
Every block on the host reads that commit the same way, through
`dockerhost.NewestReport`, so a deploy never reads differently from one block
to the next.

`dockerhost.NewestReport(ctx, api, d, hostSubscription)` takes the
`contract.Desired` your observe received as `d`, and as `hostSubscription` the
`subscriptionId` that `d.Bindings` gives under your block's host requirement.
`api` is `observe.NodeReportsClient{}`, which [Observing a resource the
platform cannot reach](observe.md#observing-a-resource-the-platform-cannot-reach)
describes, or a fake of `observe.NodeReportsAPI` in your tests. An `api` that
also has `observe.NewestNodeReportsAPI`'s method, as `NodeReportsClient` does,
is asked for the newest report alone, through the route's `?limit=1`. Any
other `api` is asked for every report it holds, and `NewestReport` keeps the
one received last, so a platform that ignores the limit still gives the newest.
It returns three values: the `dockerhost.Report`, a `found` flag that is `false` while
the host has sent no report, and an error. An empty `hostSubscription` is
refused through `handler.Refuse` with the class `host-binding`, so the
platform shows the subscriber why. A platform that does not answer or a
report that is not JSON returns a plain error. A reader that already holds a
report's body, such as the platform, reads it with
`dockerhost.ReadReport(body)` instead, which fails only on a body that is not
JSON. Each method below decodes its own part of the report, so a capacity or
an agent the kit cannot read never stops your block reading the report's logs
or releases. The report gives you nine things:

| Method | What it gives |
|---|---|
| `report.Allocatable()` | The host's allocatable capacity as a `dockerhost.Allocatable`, and `false` when the report gives none or one the kit cannot read whole |
| `report.CapacityError()` | The error the host sent under `host.capacity.error` in place of its allocatable capacity. hcloud-docker-host sends `nproc, free -b or df -B1 / printed nothing the report can read`, which names the three commands it reads its CPU, memory and disk with. When the report gives a capacity the kit cannot read whole, the method names the key that is missing, below zero or no whole number instead. The method returns an empty string when the report gives its whole capacity or names no error. `Capacity` and `CheckRoom` read the error through this method, so a page that shows a host's room, such as the platform's Room for apps, can quote the error a block waits on |
| `report.SyncedCommit()` | The commit the agent last synced, from the report's `host.agent.syncedCommit` |
| `report.AppRelease(app, subscription)` | The app's newest release command as a `dockerhost.AppRelease`, described below |
| `report.ReleaseAgainst(app, subscription, asked)` | The same release command judged against the image the app's newest deploy asked for, described below |
| `report.AppContainers(app)` | The containers the report lists under the app, each a `dockerhost.Container` that judges its own health, described below |
| `report.AppHealth(app, subscription, causes)` | The health of the app's own containers as one answer, described below |
| `report.ProbeDir()` | The directory on the host that holds its copy of the kit's health probe, a small program that checks whether an address answers. A container without a shell mounts it to check itself. The method answers a refusal of the class `host-release` when the host runs a version of its block too old to keep such a copy, and one of the class `host-probe` when the host failed to make it. Before the host's first try it answers a wait, so the platform asks again |
| `report.Decode(&v)` | The report's whole body decoded into your own struct, for fields only your block reads, such as the host's volumes |

`SyncedCommit` never reads the agent's log. The report carries only the log's
last 20 lines, and a deploy's image pulls can fill them all. When the report
cannot name a commit, `SyncedCommit` returns an error, and your block answers
`contract.Unknown` with that error as its status detail.

The field is absent when the host runs a version of the hcloud-docker-host
block older than `dockerhost.SyncedCommitSince`, 0.8.0. The error then says
to upgrade the host's subscription to 0.8.0 or later. The field is `null`
from the moment the agent restarts on a new version until its first sync,
and the error says the next sync names the commit.

```go
report, found, err := dockerhost.NewestReport(ctx, observe.NodeReportsClient{}, d, hostSubscription)
if err != nil {
	return contract.Observation{}, err
}
if !found {
	return contract.Observation{State: contract.Unknown, StatusDetail: "the host has sent no node report yet"}, nil
}
commit, err := report.SyncedCommit()
if err != nil {
	return contract.Observation{State: contract.Unknown, StatusDetail: err.Error()}, nil
}
```

An app's release command is a command, such as `php artisan migrate --force`,
that its block writes for the host to run once on each new image of the app,
before that image replaces the app's container. A command that fails leaves the
app on the image it ran, and the host keeps the failed run in its report until
the next release command runs. The report's `releases` entry holds each app's
newest run, and its `apps` entry each app's containers. The host labels each
container `mitstack.dev/subscription` with the subscription of the block whose
compose service made it.

`report.AppRelease(app, subscription)` reads `app`'s newest run, and the image
of the app's running container whose label is `subscription`. Pass your own
block's subscription, `d.SubscriptionID`, not the host's. It returns a
`dockerhost.AppRelease`:

| Field or method | What it gives |
|---|---|
| `Failed` | `true` while the app's newest release command exited non-zero |
| `FailedDigest` | The digest of the image that command failed on, empty while it passed |
| `ServingDigest` | The digest of the image the app's running container serves, empty when none runs |
| `Serves()` | Whether any image of the app serves, `false` after a failed first deploy |

An app with no release command, or one the report names no release of, reads
as not failed. While `Failed` holds, your block still answers
`contract.Present`, since its files are in place, and sets `Unhealthy` on the
observation, so the platform shows that cause and detail until a release
passes. Write the cause as one sentence, and put what the report says in the
detail:

```go
const releaseFailed = "the app's release command failed, so the host serves the previous image or none"

release, err := report.AppRelease(app, d.SubscriptionID)
if err != nil {
	return contract.Observation{}, err
}
obs := contract.Observation{State: contract.Present}
if release.Failed {
	serving := "no digest serves the app"
	if release.Serves() {
		serving = "the host serves " + release.ServingDigest
	}
	obs.Unhealthy = &contract.Unhealthy{Cause: releaseFailed,
		Detail: "the release command failed on " + release.FailedDigest + ", and " + serving}
}
```

### Reading a host by its facts

A host can also state each thing it reads as a [fact](#stating-what-your-program-read),
one named value with the time it was read. A fact arrives as soon as its value
changes, and your block reads only the facts it needs. `dockerhost.HostFacts`
gives the answers of a node report from those facts:

```go
host := dockerhost.HostFacts{
	API: observe.FactsClient{}, Desired: d, Host: hostSubscription,
	Fallback: observe.NodeReportsClient{},
}
commit, err := host.SyncedCommit(ctx)
var notRead *observe.FactNotReadError
if errors.As(err, &notRead) {
	return contract.Observation{State: contract.Unknown, StatusDetail: err.Error()}, nil
}
```

| Method | Answers as |
|---|---|
| `Capacity(ctx, part)` and `CheckRoom(ctx, ask, others)` | `dockerhost.Capacity` and `dockerhost.CheckRoom` |
| `SyncedCommit(ctx)` and `ProbeDir(ctx)` | The report's methods of the same names |
| `AppContainers(ctx, app)` | `report.AppContainers`, with `Logs` and `HealthCheck` empty, since a fact holds no output |
| `AppHealth(ctx, app, subscription, causes)` | `report.AppHealth`, without the words of a failing health check |
| `AppRelease(ctx, app, subscription)` and `ReleaseAgainst(ctx, app, subscription, asked)` | The report's methods of the same names |

A fact can be missing, unreadable, or older than 72 minutes, which is the
longest a running sender leaves one unsent. The method then returns a
`handler.WaitForSignal` wait that holds an `*observe.FactNotReadError`. The
error says nothing about the thing itself, so never take the thing for gone on
it. An observer answers `contract.Unknown`, as above. A removal returns the
error, so the platform tries again later and nothing is removed.

Set `Fallback` while some hosts still run a release that sends node reports
alone. `HostFacts` reads the newest report of a host that has never stated its
`agent` fact. A host that has stated it once is read by its facts from then on.

### Judging a release against the image a deploy asked for

A deploy is mitstack writing a new image for an app into the host's
repository, after the builder, the person who owns the app, pushes a commit.
When the new image's release command fails, or its container never turns
healthy, mitstack rolls back: it writes the earlier image into the file again,
and the host returns to it.

The host keeps a failed run in its report until the next release command runs,
and it runs none for an image whose release already passed. So when a builder
reverts a bad commit and the deploy asks for the earlier image again, the
report still names the failed run on the newer image.
`report.ReleaseAgainst(app, subscription, asked)` judges that newest run
against `asked`, the image the app's newest deploy asked for. A failure on an
older image then stops counting once the asked image serves, meaning a running
container of the app runs it. The platform calls the same function when it
judges whether a deploy turned healthy, and every block calls it for the app's
health, so both read one record by one rule.

The asked image comes from the app's image file, `image.env` in the host's
repository, which `dockerhost.ImageFile` reads and writes. A deploy writes one
line, `APP_IMAGE=`, naming the image it asks for. A rollback writes two lines.
The first, `APP_IMAGE=`, names the earlier image the host returns to, and is
the only line the host's agent reads. The second, `APP_ROLLED_BACK_FROM=`,
names the image the failed deploy asked for. After image `bbbb` fails and
mitstack returns the app to image `aaaa`, the file reads:

```text
APP_IMAGE=ghcr.io/acme/shop@sha256:aaaa
APP_ROLLED_BACK_FROM=ghcr.io/acme/shop@sha256:bbbb
```

The asked image is then `bbbb`, so the app reads failed until the next deploy
rewrites the file with one line, even a deploy of `aaaa` again.

`dockerhost.ParseImageFile(text)` reads the file, skipping any line it does
not define, as the host's agent does. `.Asked()` gives the asked image: the
`APP_ROLLED_BACK_FROM=` image when the file names one, and the `APP_IMAGE=`
image otherwise. `ImageFile.String()` writes the file back. A file that names
`APP_IMAGE=` twice, which mitstack never writes, reads by its last line.

Read the file at the commit the host's agent synced, the commit
`report.SyncedCommit()` names, so the asked image is the one the report
describes. Read it with your block's GitHub client, from the host's repository,
at `<app>/image.env`, where `app` is the app's directory in that repository. A
file the commit does not hold reads as empty.

`ReleaseAgainst` returns a `dockerhost.AskedRelease`, which carries the
`AppRelease` fields and two more. `AskedDigest` is the digest the asked image
pins, empty when `asked` is. `ExitCode` is the newest release command's exit
code, 0 when it passed or none ran, for a message that names it:

| Method | When it holds |
|---|---|
| `FailedOnAsked()` | The newest release command failed on the asked image, or failed at all when `asked` is empty |
| `AskedAbsent()` | A release failed on an older image and no container of your subscription runs the asked one |

A block that calls `ReleaseAgainst` checks these two methods in place of
`Failed`, which still holds for a failure on any image.

1. While `FailedOnAsked` holds, the block reports the release failed, with the
   cause and detail `AppRelease` describes above.
2. While `AskedAbsent` holds, no release failed on the asked image. The block
   reports that no container runs the asked image, under a cause of its own,
   and never that a release failed.
3. Once the asked image serves, neither holds, and the block reports the app
   healthy whatever the older failure was.

In this sample, `client` is your block's GitHub client, `repository` the
host's repository, `commit` the synced commit and `app` the app's directory:

```go
text, _, err := client.ReadFileAt(ctx, repository, commit, app+"/image.env")
if err != nil {
	return contract.Observation{}, err
}
file := dockerhost.ParseImageFile(string(text))
release, err := report.ReleaseAgainst(app, d.SubscriptionID, file.Asked())
if err != nil {
	return contract.Observation{}, err
}
switch {
case release.FailedOnAsked():
	// the release command failed on release.FailedDigest
case release.AskedAbsent():
	// no container runs release.AskedDigest
}
```

### Judging a container's health

A part is one piece of an app that a block's subscription creates, such as
the app's container or its database, and the console lists each part on the
app's page. The Docker host sends a node report each time one of its
containers starts, stops or changes health, and the report lists each
container's state and health. A block reads its part's container from the
host's newest report, so the console never shows the part ready while its app
is down. Every reader judges a container by one rule, `container.Read()`. The
rule reads the state first and the health after it:

| What the report shows | `Read()` answers |
|---|---|
| State `restarting`, `exited`, `dead` or `paused` | `dockerhost.ContainerNotRunning` |
| State `running`, health `unhealthy` | `dockerhost.ContainerUnhealthy` |
| State `running`, health `healthy`, or no health check (`none` or no field) | `dockerhost.ContainerHealthy` |
| State `running`, health `starting`, or a state such as `created` | `dockerhost.ContainerStarting`, neither healthy nor failed |

`reading.Failed()`, on the value `Read()` returns, holds for the two failed
answers.

`container.Unhealthy(causes)` turns a failed answer into the observation's
`Unhealthy`, and answers nil otherwise. `causes` is a
`dockerhost.ContainerCauses` holding one sentence for a container not running
and one for a container reading unhealthy, as
[A resource that stands but fails](observe.md#a-resource-that-stands-but-fails)
says to write a cause. The detail names the container and what it reads, such
as `shop-web reads restarting`. It quotes no log line, so a crash loop reads
the same at every restart. An unhealthy container's detail ends with what its
health check said, which may change between two readings. The platform applies
the block again once for an unhealthy cause, a re-drive, and then waits naming
the cause while that cause and its detail stay the same. The container's last
lines stay in the part's logs.

`report.AppHealth(app, subscription, causes)` judges the containers the report
lists under the app with that subscription. It answers the first failed one's
`Unhealthy`. While none has failed and one still starts, it answers why
instead, and your observer reads unknown. The platform then keeps the healthy
or unhealthy verdict it last recorded for the part. A deploy whose new image
is still starting therefore starts no re-drive, and a crash loop that
alternates between restarting and starting keeps its one failure until a start
runs healthy.

A deploy recreates the container, and the report can catch the old one
stopped. Compose first creates the replacement under a name that puts the
first 12 characters of the old container's id before the old name, such as
`ff02de420708_shop-web`, and then stops the old one. The host sends a report
as soon as a container stops, so that report lists the old container `exited`
or `dead` beside its replacement. `container.Replacement(listed)`, given the
app's containers from `report.AppContainers(app)`, finds that replacement, and
`AppHealth` waits while it is listed, so a deploy reads no failure.

Two cases hide a failure from this rule. A container whose start failed stays
`created` with no further event, so its part waits, though the deploy run that
started it fails. A crash-looping container with no health check reads
`running` and healthy in a report taken between restarts, since the report
carries no restart count. So give every container your block runs a health
check in the compose file it writes. A block calls `AppHealth` this way, where
`app` is the app's name, `d` is the request's `contract.Desired` and `obs` is
the observation the observer builds:

```go
var causes = dockerhost.ContainerCauses{
	NotRunning: "the app's container is not running on the host",
	Unhealthy:  "the app's container reads unhealthy on the host",
}

unhealthy, waits, err := report.AppHealth(app, d.SubscriptionID, causes)
switch {
case err != nil:
	return contract.Observation{}, err
case waits != "":
	return contract.Observation{State: contract.Unknown, StatusDetail: waits}, nil
}
obs.Unhealthy = unhealthy
```

#### Checking an app's answer from inside its container

An app's image may hold no shell, no `wget` and no `curl`, so a health check
that needs one of them fails an app that serves. The kit's tools image, the
public image each kit release publishes, holds a probe for this case,
`cmd/mitstack-probe`, at `tools.ProbePath`. It fetches
the one URL it is given and exits 0 when the answer is below 400, judging a
redirect by its own status without following it. It exits 1 for an answer of
400 or above, a refused connection or no answer within four seconds, and
prints one line saying which. Given no URL or more than one, it prints its
usage and exits 2.

Given `-ca <file>` before an `https://` URL, the probe trusts only the
authority certificates in that file. An app whose certificate they did not
sign fails it with exit 1, as does a file it cannot read. Given `-ca` with an
`http://` URL, it prints its usage and exits 2.

Given `-min-days <days>` before an `https://` URL, the probe also counts the
whole days left on the certificate the app serves. It exits 1 once fewer days
are left than the number given, so a certificate whose renewal keeps failing
reads unhealthy before it ends. Its one line names the days left, as
`GET https://127.0.0.1:8080/ answered 200 OK, and its certificate has 20 days left, fewer than 21`.
Given `-min-days` with an `http://` URL, or with no whole number above zero,
it prints its usage and exits 2. A probe older than the flag also exits 2 on
it, so a block passes `-min-days` only to a host whose probe knows it.

A block copies the probe out of the tools image into a directory of its own on
the host, with the image named by digest as
[Copying a tool out of an image by digest](#copying-a-tool-out-of-an-image-by-digest)
says. `tools.Probe` names the probe's path in the image and its sha256, so
`copy-tool.sh` copies it as it copies any other tool, and the image's build
checks the probe it built against that pin. The copy keeps the probe's name,
`mitstack-probe`. The block then bind-mounts that directory read-only into the
app's container at `/mitstack-probe`, the directory of `tools.ProbePath`, and
names the probe in exec form, so no shell runs. In the compose file a block
writes, with the directory's path on the host in place of `<dir>`, that reads:

```json
"volumes": [{"type": "bind", "source": "<dir>", "target": "/mitstack-probe", "read_only": true}],
"healthcheck": {"test": ["CMD", "/mitstack-probe/mitstack-probe", "http://127.0.0.1:8080/"]}
```

An app reached over TLS, as
[Reaching an app over TLS on the host's own network](#reaching-an-app-over-tls-on-the-hosts-own-network)
describes, also gets a copy of the authority's `ca.crt` in a read-only mount,
here at `/mitstack-tls/ca.crt`. Mount a directory that holds that copy alone,
never the authority directory, which holds the authority's key. Its health
check also names the fewest days its certificate may have left. With 21 days,
it reads:

```json
"healthcheck": {"test": ["CMD", "/mitstack-probe/mitstack-probe", "-ca", "/mitstack-tls/ca.crt", "-min-days", "21", "https://127.0.0.1:8080/"]}
```

Mount the probe's directory, not the probe's copy itself. A bind mount of a
file holds that file, so a running container keeps the old probe after
`copy-tool.sh` replaces the probe's copy by rename. A mount of the directory shows the new copy at once, and
the container's next health check runs it. Keep the directory in place, since
its mount holds the directory the same way.

Under userns-remap the container's users map to unprivileged users on the
host. Both the probe's copy and its directory must therefore be open to every user,
mode `0755` for instance. With the directory at `0700`, the probe fails with
`permission denied`. On Docker 29.1.3 with the overlay2 storage driver and
userns-remap, the mount survives a restart of the Docker daemon, and the probe
then runs as it did before.

Do not mount the tools image itself into the container with a Compose image
mount, since on a Docker host it fails in two ways:

1. Docker 29.1.3 names an image mount's directory after the image reference.
   A reference pinned by digest makes that name longer than Linux allows, so
   the container is never created and Compose prints
   `mkdir …: file name too long`. Ubuntu 24.04's package is
   `docker.io-app 29.1.3-0ubuntu3~24.04.2` as of November 2026, and Docker
   29.1.4 carries the fix.
2. On the overlay2 storage driver, with or without userns-remap, an image
   mount with a subpath does not survive a restart of the Docker daemon, as
   [moby issue 50999](https://github.com/moby/moby/issues/50999) reports. The
   container fails to start after the restart, and a later
   `docker compose up` with the same file cannot start it either. A run on
   Docker 29.1.3 with userns-remap also found that a mount with no subpath
   comes back empty, so the health check fails from then on.

A reboot restarts the daemon, so the second failure can stop an app that was
serving.

### How long a host takes to run a commit

`dockerhost.CatchUpBound` is 26 minutes. It is the longest the host's agent
may take from a commit to main of the host's Git repository to the node report
that says the commit runs. The agent takes four steps one after another, so
the bound adds the longest each may take. The hcloud-docker-host block, which
sets up the host, documents each timing:

| Step | Longest it takes |
|---|---|
| The agent's next pull of main | 1 minute |
| The app's release command, which the agent stops at its limit | 15 minutes |
| The wait for the app's new containers to report healthy | 5 minutes |
| The host's next node report | 5 minutes |

An observer uses it as the `By` of a resource catching up, as
[A resource catching up with a change](observe.md#a-resource-catching-up-with-a-change)
explains.

### How a block waits for its final backup

A per-app block that keeps data on the host takes a last backup before it
removes that data. `dockerhost.FinalBackup` holds that wait, so each block runs
one copy. The block gives it two functions over its own repository client:
`Held` reads the request in `<block>.backup-request`, and `Ask` commits a new
one.

```go
done, err := dockerhost.FinalBackup{
	App: "shop", Block: "docker-app-slice", Kept: "shop's persisted files", Now: time.Now(),
	Held: readRequest, Ask: commitRequest,
}.Done(ctx, observe.NodeReportsClient{}, d, hostSubscription)
if err != nil || !done {
	return err
}
```

`Done` answers true once the newest node report names that request uploaded,
and at once when the report lists no volume of the block, which then holds
nothing. While the host has not uploaded it, the error is a `handler.Wait`. A
failed run, or a host that takes no backups, gives an error naming why and
nothing may be removed.

Set `MaxAge` to limit what a removal tried again later can lose. Say someone
removes a block, the host uploads the backup, and the removal then stops
before it takes the data. The block keeps running, and a second try days later
would find that old backup and accept it. With
`MaxAge: dockerhost.LongestBackup + time.Hour`, `Done` asks for a new backup
when the uploaded one started longer ago than that, and waits for it. A second
try within those three hours still accepts the first backup, so what was
written since that backup started is lost.

`LongestBackup` is two hours: one to write the backup, where the host stops it,
and one to upload it, which is an assumption the host does not enforce. Give
`MaxAge` more than that. When a backup takes longer than `MaxAge`, `Done` finds
it too old each time and asks for another, so the removal never finishes. Left
out, `Done` accepts an upload of any age.

A lost host can send no node report, so `Done` would wait on one until the
delete budget ends. The wait ends sooner when the platform has seen the host
gone itself: its own observer read the host's server absent, and the request
carries that as `d.Absences`, as [The request your code
receives](handler.md#the-request-your-code-receives) describes.

`DoneByFacts(ctx, host)` answers the same from a `dockerhost.HostFacts`, for a
block that [reads the host by its facts](#reading-a-host-by-its-facts). It
waits on a fact it cannot read and asks for no backup meanwhile.

`Done` reads the host through `NewestReport(ctx, api, d, hostSubscription)`,
which first calls `d.AttestedAbsent(hostSubscription)`. For an attested host,
`NewestReport` returns a report that lists no volume and reads no node report,
so `Done` finishes at once: a host holding no volume of the block has nothing to
back up. On that report `SyncedCommit` returns an error naming the observer and
the resource instead of a commit, since a gone host syncs none. A host with no
attestation that has uploaded no report yet still makes `Done` return a
`handler.Wait`.

### Running an app's database on the host

An org's Docker host is a server that runs the org's apps as Docker
containers, as "Setting up a Docker host" describes. The host follows a GitHub
repository with one directory per app. Its pull agent, a program on the host,
applies each new commit of that repository by starting or stopping the
containers the app's directory describes.

A block that runs one app's database there, such as docker-postgres, does the
same work whatever its engine, the database program it runs, such as
PostgreSQL or MariaDB. `dockerhost.Database` holds that work once, so the
block writes only what its engine needs: the image, the entrypoint, the dump
and the restore.

#### Wiring a Database into the handler

A `Database` is the block's `handler.Resource`, the part that answers a
subscribe, an upgrade and an unsubscribe, as [Building a
handler](handler.md#building-a-handler) describes. It is also the observer of
its one resource, the code that reads what the resource is now, as [What an
observer answers](observe.md#what-an-observer-answers) describes. It reads the
database container's output for the block's logs call too.

```go
db := dockerhost.Database{
	Block:   "docker-postgres",
	Type:    "hetzner.docker-postgres-database",
	Engine:  postgres(),
	Reports: observe.NodeReportsClient{},
}
h, err := handler.New(handler.Config{
	Resource: db, Observers: db.Observers(), SubscriptionLogs: db.SubscriptionLogs,
	Manifest: manifestYAML, JWKSURL: jwksURL, Logs: logs,
})
```

In this example, `postgres()` is the block's own function that returns its
`Engine`, which the table below describes. `manifestYAML`, `jwksURL` and
`logs` are what every block hands `handler.New`, as [Building a
handler](handler.md#building-a-handler) describes. The fields of a `Database`
are these:

| Field | What it is |
|---|---|
| `Block` | The block's id, which names its files in the app's directory and labels its volume and backups |
| `Type` | The catalogue type of the database resource, the type the manifest's resource names |
| `Engine` | What the engine needs, in the table below |
| `Reports` | Where the host's node reports come from: `observe.NodeReportsClient{}` in production, and the fake in a test |
| `Facts` | `observe.FactsClient{}` to [read the host by its facts](#reading-a-host-by-its-facts), and nil to read its node reports alone. Give `Reports` too, since the container's output and its count of tables are no facts, and a host that states no facts yet is read by its reports |
| `GitHub` | Makes the client of the host's repository. Leave it nil in production, and the client waits 30 seconds at most per call |
| `Now` | The clock, nil for the system clock |

The manifest declares one resource, named `dockerhost.DatabaseResource`, and
requires `host`, the org's Docker host subscription. The `Database` reads the
host's `subscriptionId` and `clusterRepoUrl` from that binding, and the
subscription's `github` connection gives it the token for the repository. The
host itself uploads each backup to its own backup bucket, so the `Database`
reads no bucket binding.

#### What a subscribe writes

A subscribe or an upgrade reads these inputs:

| Input | What it is | Default |
|---|---|---|
| `appName` | The app's directory on the host: lowercase letters, digits and hyphens | none |
| `dbCpu` | The CPU the database reserves, such as `0.5` or `250m` | `0.5` |
| `dbMemory` | The memory it reserves, such as `512Mi` or `1Gi` | `512Mi` |
| `dbDisk` | The size of its volume, such as `1Gi` | `1Gi` |
| `groups` | The privilege groups to make, as a JSON list of entries with `name` and `rights`, such as `[{"name":"shop_owner","rights":"connect,create-schema"}]`. A group cannot log in, and holds only the rights listed, each one of the engine's `Roles.Rights` | none |
| `logins` | The extra logins to make, as a JSON list of entries with `name` and `groups`, such as `[{"name":"shop_api","groups":"shop_owner"}]`. A login joins only the groups its own `groups` field lists, and each must be a group the `groups` input asks for | none |

A group or login name is a lowercase letter or underscore followed by up to 62
lowercase letters, digits and underscores. Each name is used once across both
lists. No name may be `app` or a name the engine's `Roles.Reserved` matches. A
login may not take the name of the secret the database's own password is kept
under, `password` unless the block's `PasswordSecret` names another. Nor may a
login be `db`, since an app reads a login by its name in capitals followed by
`_USER` and `_PASSWORD`, and `DB_USER` and `DB_PASSWORD` are the names it reads
the database's own login by. The observer checks the names and rights before it
reads the app or the subscription. So a validate request the platform sends
before the app or its subscription exists, its dry run, gets the same
`invalid-param` refusal.

The `Database` then writes four files in the app's directory, in one commit:

| File | What it holds |
|---|---|
| `<block>.compose.yaml` | The Compose file that runs the engine's image as the container `<app>-<Service>` on the app's own network, `app-<app>`, with no port published on the host |
| `<block>.env.names` | The one line `DB_PASSWORD=generated:<block>:password`, or the secret the block's `PasswordSecret` names in place of `password`. The host reads this file into the database container's own environment. It makes a random password once, keeps it on the host, and hands it to the container as `DB_PASSWORD` |
| `<block>.backup` | The lines `service=`, `command=` with the engine's dump, `restore=` with its restore and `every=24h`, which tell the host how and how often to back the database up |
| `reservations/<block>.json` | The CPU, memory and disk the database reserves, which "Sizing an app against what the host holds" reads |

The compose file's volume, `<Service>-data`, carries the label
`eu.mitstack.size` with the disk the database reserves. The host makes a
volume with that label as a file of that size, so the database can never
fill more of the host's disk.

The container carries these labels, so a host that sees it stop can say what
stopped:

| Label | What it names |
|---|---|
| `mitstack.dev/subscription` | The block's subscription |
| `mitstack.dev/resource` | The resource your manifest declares, which is `database` here |
| `mitstack.dev/app` | The app |
| `mitstack.dev/engine-version` | The engine's version, only when the block offers a choice of versions |

A container written by an older kit release has no `mitstack.dev/resource`. It
gets the label at your block's next deploy, and the host then recreates it once,
on the same volume.

Once a subscription asks for a group or a login, the four files change in
three places:

- The compose file runs the engine's `Roles.Entrypoint`, and sets
  `DB_GROUPS` and `DB_LOGINS` in the container's environment. Each holds
  space-separated `name=item,item` entries sorted by name, such as
  `DB_LOGINS=shop_api=shop_owner,shop_reader`.
- The `env.names` file adds one line per login,
  `DB_PASSWORD_<LOGIN>=generated:<block>:<login>`, with the login's name in
  upper case. The host makes and keeps a separate password for each login.
- The backup file runs the engine's `Roles.Dump` and `Roles.Restore`, which
  keep each object's owner and grants.

The compose file keeps this form after a later request takes every group and
login out, with both variables empty. At its next start the engine then drops
each group and login it made earlier that the request no longer asks for. A subscription that never asked for a group or a login
gets the four files exactly as they were before groups and logins existed.

#### Choosing the engine's version

An engine whose `Versions` is set lets a subscription choose which of its
versions it runs through one input. `Versions` has four fields, which the
`Versions` row of [What the engine gives](#what-the-engine-gives) also lists:

- `Input` names the param that picks the version, such as `storeVersion`.
- `Default` is the version the engine's own `Image`, `DataDir` and
  `Environment` run.
- `Each` maps every other version's name to a `dockerhost.Version`, which
  holds that version's own `Image`, `DataDir` and `Environment`.
- `Tables` is a health check that prints how many tables the app's database
  holds.

No version reads another's data, so a change of version starts the database
empty, and the `Database` refuses one while the app's database holds a table.

A request that leaves the input empty gets the four files exactly as they
were before versions existed, running `Versions.Default` with the engine's own
`Image`, `DataDir` and `Environment`. A request naming a version changes the
compose file in three places:

- The image and the volume's mount point are the version's own, from
  `Versions.Each`, or the engine's for `Versions.Default`. The version's
  `Environment` adds to the engine's.
- The health check is `Versions.Tables`, which prints how many tables the
  app's database holds and fails as the engine's own check would. The host's
  node report carries that number as the check's newest output.
- The label `mitstack.dev/engine-version` names the version.

A change of version starts from the compose file the host's repository holds
for the database at the head of main. It reads the version that file's label
names, or `Versions.Default` when it names none, and checks three things
before it writes anything:

1. When that compose file runs the engine's own health check, the database
   cannot report its tables, so the change is refused as
   `version-unchecked`. The refusal tells you to name the version it runs
   first, and the new one once the database reads active again.
2. The change takes the number only from a node report the host sent within
   six minutes, its five-minute report interval and a minute, whose agent
   synced main's head and whose container reads healthy. Without such a
   report, or when the check has printed no number yet, the change waits
   for the next report. A database whose container is unhealthy or keeps
   restarting therefore cannot change version until it runs healthy again.
3. When the number is above zero, the change is refused as
   `version-holds-data`. At zero, the database lands on the new version.

Even a number that passes may be a few minutes old by the time the container
restarts: up to six minutes for the report, 30 seconds for the health check,
and the agent's next sync. An app writing in that span writes into the old
version, whose data stays in its own data directory on the volume, since no
change of version deletes data.

So for an engine `store` whose `Default` is `2`, moving a database whose
version was never set to `1` takes two upgrades. The first sets
`storeVersion` to `2`, which restarts the database with the counting health
check and keeps its data. The second sets it to `1` once the database reads
active, and lands only while the app's database holds no table.

#### How the app reaches its database

The `Database` hands the app's other blocks its connection only through the
resource's outputs, and the password never leaves the host. Once the database
reads present, the outputs for the app `shop` and the block `docker-postgres`
read:

| Output | Value |
|---|---|
| `host` | `shop-postgres`, the container's name on the app's network |
| `port` | The engine's port, such as `5432` |
| `dbName` | `app`, which `dockerhost.DatabaseName` names |
| `username` | `app`, which `dockerhost.DatabaseUser` names |
| `passwordSecret` | `generated:docker-postgres:password`, the host's name for the password |
| `loginSecrets` | Comma-separated `LOGIN=generated:docker-postgres:LOGIN` entries, the host's name for each extra login's password. It is set only while the subscription asks for a login |

An `env.names` file is the host's list of `NAME=SOURCE` lines: the app's own
file, `env.names`, fills the app's environment, and a block's
`<block>.env.names` fills that block's container. The block that runs the app
writes `DB_PASSWORD=generated:docker-postgres:password`, or any variable name
it chooses, into the app's `env.names`. The host then fills that variable from
the same password the database's container reads.

A block whose databases already keep their password under another secret sets
`PasswordSecret`, a function that reads that secret's name from the
subscription's request. The host then keeps the password it holds, since the
`env.names` line and the `passwordSecret` output name that secret. A function
returning `WORDPRESS_DB_PASSWORD` for docker-mariadb writes
`DB_PASSWORD=generated:docker-mariadb:WORDPRESS_DB_PASSWORD`. A nil function,
or one returning an empty name, keeps `password`.

#### When a subscribe is refused

The `Database` writes nothing, and answers a refusal naming its class, when
any of these holds:

| Class | When |
|---|---|
| `app-taken` | The app's directory already holds this block's compose file for another subscription |
| `invalid-param` | An input does not parse, names a version the engine does not run, or the block's `PasswordSecret` names a secret that is neither a lowercase slug nor a variable name. For `groups` and `logins` this covers an unknown field such as `superuser`, a name off the pattern or used twice, a reserved name, a right outside the engine's list, a login joining a group `groups` does not name, and an engine without `Roles` |
| `disk-fixed` | An upgrade asks for a disk other than the volume's, which the host cannot resize |
| `version-unchecked` | An upgrade asks for another version of a database whose health check does not count its tables |
| `version-holds-data` | An upgrade asks for another version while the database's health check reports the app's database holding a table |
| `host-takes-no-backups` | The host's node report says its backups fail, such as for a host made without a backup public key |
| `host-absent` | The platform reads the database's host absent |
| `host-full` | The database's reservation does not fit in what the host can give its apps less what its other apps reserve |

A host that has sent no node report giving its capacity yet gets no refusal.
The subscribe writes nothing and waits for that report, as
[Sizing an app against what the host holds](#sizing-an-app-against-what-the-host-holds)
describes. A change of version waits the same way, writing nothing, until a
recent report counts the database's tables, as
[Choosing the engine's version](#choosing-the-engines-version) describes.

#### What the engine gives

An `Engine` names the rest:

| Field | What it is |
|---|---|
| `Service` | The compose service, which also names the container and the volume |
| `Image` | The engine's image, pinned by digest |
| `Port`, `DataDir` | The port the database listens on, and where its volume mounts |
| `Entrypoint` | The container's entrypoint. It reads the password as `$DB_PASSWORD`, which `dockerhost.PasswordVariable` names, and the kit escapes each `$` for Compose |
| `Command`, `Environment`, `Healthcheck` | The container's command, its fixed environment and its health check's test, as Compose takes them |
| `Dump`, `Restore` | One command line each, which the engine writes to connect as `dockerhost.DatabaseUser` to `dockerhost.DatabaseName`, reading the password from `$DB_PASSWORD`. The host splits `Dump` into words as a shell would, runs it in the container without a shell, and keeps what it writes to its output as the backup, so a line that reads a variable calls `sh -c` itself. A host that replaces a lost one runs `Restore` through `sh -c` in the new container, with the newest backup on its input |
| `Trouble` | A regular expression. While the database waits on a container that starts, or that is down before the database ever read active, the newest output line it matches is quoted in the status detail of that wait, and nil quotes none. A failure's detail quotes no output |
| `Roles` | How the engine makes groups and logins, or nil for an engine that makes none. `Rights` lists the rights a group may hold. `Reserved` matches the names the engine keeps for itself. `Entrypoint`, `Dump` and `Restore` replace the engine's own once a subscription asks for roles. The entrypoint reads `DB_GROUPS`, `DB_LOGINS` and each login's `DB_PASSWORD_<LOGIN>` at every start |
| `Versions` | The versions a subscription may choose between, or nil for an engine that runs one. `Input` names the param, `Default` is the version the engine's own fields run, `Each` maps every other version's name to a `dockerhost.Version` holding its `Image`, `DataDir` and `Environment`, and `Tables` is the health check that prints how many tables the app's database holds, as [Choosing the engine's version](#choosing-the-engines-version) describes |

#### Removing the database and reading it

An unsubscribe asks the host for a final backup through `FinalBackup`, as "How
a block waits for its final backup" describes, and removes the files only once
that backup is uploaded to the host's backup bucket.

The observer reads the database present once the newest node report shows
that the pull agent has applied a commit holding the database's files as main
holds them, and that its container is running and past starting. A commit
that changed only other files leaves the database current.

A database has read active once its subscription has been active, which the
platform tells the block by sending a request without `neverActive`. From then
on, a container that stops running is present but unhealthy with
`dockerhost.DatabaseNotRunning` as its cause, and one that reads unhealthy with
`dockerhost.DatabaseUnhealthy`. Before that, either one waits, since a new
database may restart while it sets itself up. The database also waits while a
recreate replaces its container, as "Judging a container's health" describes.
`container.DatabaseHealth` holds this rule for a block that reads its database
container itself.

A block's test drives the `Database` against `dockerhosttest.Host`, a fake of
the host's repository and of the node report, the signed status the host sends
the platform. The fake's fields set what its next node report holds, such as a
silent host, a lagging agent or a container's state.
`dockerhosttest.NewDatabase(t, db)` serves the block's own `Database` from a
fresh fake at a fixed clock. It fails the test on a request to the host whose
GitHub token is not `dockerhosttest.Token`, the token every subscription the
harness builds carries. When your `Database` sets any `Facts`, the fake answers
the same state as facts. For a test that holds a recorded node report,
`dockerhosttest.FactsOf(t, report)` gives the facts of that host. The
`dockerhosttest.Database` that `NewDatabase` answers gives a block's tests
these:

| Name | What a test gets |
|---|---|
| `Desired(app, params)` | The app's subscription, with its host and bucket requirements met by the fake |
| `dockerhosttest.Requirements()` | The same two requirements, as `kittest.Block` takes them |
| `Land(t, desired)` | A subscribe that fails the test unless the database lands |
| `Compose`, `BackupLine` | The app's compose file, and one `key=value` line of its backup file |
| `Observe` | What the platform reads of the database: its state and its outputs |
| `Process` | The database served as a newly started operator |
| `ListTagged` | Each app whose compose file carries a subscription's label, which `kittest.AssertBlock` reads to find what a subscription made |
| `Lose` | An app's files removed from the host, as a person deleting them by hand would, for `kittest.AssertBlock` |
| `Breaking(faults)` | The database with each write to the host made a side effect that `kittest.AssertTeardownAfterBrokenSetup` may break |
| `Holds` | Every file on the host but its README, which `kittest.AssertTeardownAfterBrokenSetup` reads after the teardown |

`dockerhosttest.AssertDatabase(t, db)` runs the scenarios every database block
holds against the block's own `Database`, each as a subtest named for what it
proves:

- Each app lands on its own network with no published port and its volume at
  its disk.
- The password stays on the host, and the app's directory holds the
  database's four files alone, so no file hands the app its connection.
- The outputs carry the connection and the password's secret name, and no
  password.
- A reservation past the host's free CPU, memory or disk is refused, and
  nothing is written.
- An upgrade keeps the volume, its size and its mount.
- Nothing is removed until the final backup reads uploaded.

The block's own tests then check only what its engine owns, such as its image,
its data directory, its dump and restore lines, and its port.

`dockerhosttest.Create(t, service, network, env...)` makes a `Container`,
without starting it, under the local Docker daemon. `service` is one service
of a compose file the `Database` rendered, such as
`d.Compose(t, "shop").Services["postgres"]`. `network` is a Docker network to
join, or empty for the default one, and each `env` is a `NAME=value` the test
sets, such as the password the host would generate. The container runs the
service as the host would, with its labels and environment, on a volume of its
own. It leaves out the service's restart policy, so a
test that stops the container decides itself when it starts again. A block's
tests use it to run their real engine through these, and each wait fails the
test after four minutes:

| Name | What it does |
|---|---|
| `dockerhosttest.Scratch(t, what)` | A fresh Docker name whose container, volume and network are removed when the test ends |
| `dockerhosttest.Docker(stdin, args...)` | One docker command, answering its output |
| `Container.Must(args...)` | One docker command that fails the test on an error |
| `Container.WaitForLine(text)` | A wait on the container's own output, followed as Docker streams it, for a line holding `text` |
| `Container.WaitHealthy()` | A wait on Docker's health events for the container to read healthy |
| `Container.Exec(line, stdin)` | A shell line run in the container, as the host runs a backup file's line |
| `Container.Recreate(service, network, env...)` | The container removed and made again from a newly rendered service on the same volume, as the host does when the service's settings change |

### Running one web container for the whole org

`dockerhost.WebContainer` runs one container on the org's Docker host with a
web address and one kept folder, for a block that serves the whole org, such as
an internal wiki. The host backs the folder up every day. A host runs at most
one container of the block, and a second subscription is refused.

Your block fills in the fields below and calls four methods. Each method takes
the request's `contract.Desired`, which must hold three things:

- the `appName` param, which names the container's directory on the host even
  though no app is involved
- the GitHub connection, since the host runs what its GitHub repository holds
- a requirement named `host` met by a Docker host, declared in your manifest as
  `requires: [{ name: host, type: [hetzner.docker-host] }]`

Your manifest also declares a resource for the container, and `Resource` below
repeats that resource's name.

| Field | What it is |
|---|---|
| `Block` | The name of the container's files, service and volume, as a lowercase slug. Give your block's own id, since the host names the folder's backups by it |
| `Resource` | The name your manifest gives the container's resource, under which the platform records the identity `Land` answers. A removal takes off the container that identity names, even when the same host now gives another repository or none, or `appName` has changed since |
| `Kind` | What a refusal calls it, such as `wiki` |
| `Image`, `Port` | The image, pinned by digest, and the port it serves HTTP on. The host reads the container healthy while `/` answers below 400 |
| `Command` | A command in place of the image's own, one word per item. Leave it out to run the image's own |
| `DataDir`, `DiskBytes` | Where the kept folder mounts, and the size of its volume, which never changes after the first subscribe. The host gives the folder to the user the image declares, and leaves it to root when the image declares none. Declare that user by number, since the host looks a name up by running `id` inside the image, and does not start the container when the image has no such command |
| `Reports` | `observe.NodeReportsClient{}`, or in your tests the fake host `dockerhosttest.Host` |
| `Facts` | `observe.FactsClient{}` to [read the host by its facts](#reading-a-host-by-its-facts), or the same fake host. `Reports` is then read only for the output of a container that is not healthy, which no fact holds, and for a host that states no facts yet. It may be nil, and an answer then quotes no output |
| `GitHub`, `Now` | A test's own GitHub client and clock, nil in production |

| Method | What it does |
|---|---|
| `Land(ctx, d, ask)` | Writes the container's files once every check passes, and answers the identity to record. It commits nothing when the host already holds them |
| `Check(ctx, d, ask)` | Runs the same checks and writes nothing, for a dry run before the subscribe |
| `Observe(ctx, d, causes)` | Reads the container absent, unknown while the host has yet to run it, or present. `causes` is a `dockerhost.ContainerCauses`: its `NotRunning` is the sentence answered when the container stopped, and its `Unhealthy` the one for a failed health check |
| `Remove(ctx, d)` | Asks the host for a final backup, waits until it is uploaded, and then removes the files. A removal tried again more than three hours after that backup started asks for a new one. It leaves a directory another subscription holds as it is, and a `route.caddy` that serves another container now |

`Observe`, `Remove`, `Land` and `Check` all fail when the container's compose
file names no subscription, since nobody can then tell whose container it is.
Restore the file in the host's repository to go on.

`Land` and `Check` take a `dockerhost.WebContainerAsk` as `ask`, which holds
what one subscription asks:

| Field | What it is |
|---|---|
| `Hostname` | The address the host serves the container on, in lower case |
| `CPUMillis`, `MemoryBytes` | What the container reserves and is held to |
| `Environment` | The container's variables. They are committed to the host's repository as plain text, so put no secret in them. `WebContainer` has no way to hand the container a secret |

The kept folder stays on the host it was made on. When the `host` requirement
names another host than the recorded one, `Remove` refuses with `host-fixed`
and keeps every file, since the other host cannot tell whether the folder holds
data. `Observe` reads unknown then. Give the block its own host again to go on.

Three things pass without notice:

- `Observe` judges the host's newest report whatever its age, so a host that
  stopped reporting still reads as it last did.
- `Observe` reads the container and not its route, so it still reads healthy
  after another container took over `route.caddy` and the address with it. The
  next `Land` or `Check` refuses that with `app-taken`.
- `Remove` ends once the files are out of the host's repository. The host stops
  the container and deletes the folder at its next sync, which `Remove` does not
  wait for.

A route on the host does not create the DNS record, so your block writes that
itself. For a hostname in mitstack's apps zone, take these steps, which
[Pointing an app's hostname at its host](#pointing-an-apps-hostname-at-its-host)
describes in full:

1. Call `apphostname.ReadClaim` first. It writes nothing, and refuses a hostname
   another subscription holds.
2. Call `Land`, or `Check` in a dry run, which stops here. Either can answer a
   wait for the host, so in this order a person hears at once that the address
   is taken.
3. Call `Apply` on the claim that step 1 returned, which writes the record.

Say your block is called `org-wiki`, and someone subscribes with the `appName`
`notes`. `Land` then writes four files in the host's repository:

| File | What it holds |
|---|---|
| `notes/org-wiki.compose.yaml` | The container, its limits, its health check and its volume |
| `notes/route.caddy` | The edge's route from the hostname to the container |
| `notes/org-wiki.backup` | The volume the host backs up every 24 hours |
| `notes/reservations/org-wiki.json` | The CPU, memory and disk the container reserves |

The container carries the first three labels of
[a database's container](#what-a-subscribe-writes). Its `mitstack.dev/resource`
is the `Resource` you set below. A container from a release that wrote no such
label is recreated once at the next deploy, as a database's is.

```go
wiki := dockerhost.WebContainer{
	Block: "org-wiki", Resource: "wiki", Kind: "wiki",
	Image: image, Port: 8080, DataDir: "/srv/pages", DiskBytes: 5 << 30,
	Reports: observe.NodeReportsClient{},
}
identity, err := wiki.Land(ctx, d, dockerhost.WebContainerAsk{
	Hostname: "notes.apps.example.org", CPUMillis: 500, MemoryBytes: 512 << 20,
	Environment: map[string]string{"WIKI_CLIENT": client},
})
```

`Land` and `Check` refuse with one of these classes:

| Class | When |
|---|---|
| `invalid-subscription` | The subscription's id is not 1 to 64 letters, digits, underscores and hyphens |
| `missing-github-access` | The request carries no GitHub token or no GitHub owner |
| `host-binding` | The host's repository is outside the GitHub connection's account or has no usable name, or the binding names no host subscription |
| `untrusted-api-base` | The GitHub connection's API address is not one the kit trusts |
| `app-taken` | The host already holds a directory of that name which this subscription did not write, or the directory's `route.caddy` serves another container since |
| `one-per-host` | The host already runs a container of this block under another name |
| `host-fixed` | The `host` requirement names another host than the one that holds the kept folder |
| `name-fixed` | `appName` differs from the name the kept folder is under |
| `invalid-param` | `appName` or `Hostname` is not a name the host can use |
| `hostname-taken` | Another app's route on the host already serves the hostname |
| `host-full` | The container does not fit in what the host has free |
| `host-takes-no-backups` | The host's report says its backups fail |
| `host-release`, `host-probe` | The host holds no copy of the health probe, as `report.ProbeDir()` answers |
| `host-absent` | The platform reads the host absent |
| `disk-fixed` | `DiskBytes` differs from the size the volume was made at |

A request that names neither an app nor an `appName` is refused as
`handler.NeedsAppName` answers it.

When the host has not reported its capacity or copied its health probe yet,
`Land` and `Check` write nothing and answer an error the kit reads as a wait. Return it as it
is, and the platform asks again.

### Shipping a host's journal, logs and metrics

`dockerhost.Telemetry` sets up a host to send its journal, the logs of its
edge and of the containers you name, and its metrics to the org's telemetry
backend. The journal is the host's system log. The edge is the `caddy`
container in front of the host's apps, as
[Setting up a Docker host](#setting-up-a-docker-host) describes. The program
that sends them is the OpenTelemetry Collector, an open-source agent that
reads logs and metrics and pushes them on. It pushes over OTLP, the
OpenTelemetry protocol, here carried over HTTPS, to a backend such as
Scaleway Cockpit, which stores and graphs an org's logs and metrics.

Your block never names a backend itself. Its manifest requires one by type,
as `requires: [{type: scaleway.cockpit}]`. The platform then hands your block
the outputs of the Cockpit the org subscribed to, and refuses the subscribe
when the org has none. Every resource of that type is of the `otlp-backend`
kind, whose outputs name two push endpoints and the header the push token goes
in. Each verb your block runs receives a `contract.Desired`, called `d` below.
Its `Bindings` field holds those outputs, keyed by the type name.

The Collector sends through one exporter with TLS verification on, which
means it checks the backend's certificate. Before a log line leaves the host,
the Collector masks any value shaped like a password, token, key, email
address, IP address or card number. The image and the masks come from
`helpers/telemetry`, as [What every Collector shares](#what-every-collector-shares)
describes.

A program on the host can hand the Collector its own log records too, such as
the result of a backup run. It posts them as OTLP over plain HTTP to
`dockerhost.TelemetryOTLPLogs`, which is `http://127.0.0.1:4318/v1/logs`. The
Collector listens there on the host's loopback address alone, so no other
machine can reach it, and it opens no OTLP/gRPC port. Those records go through
the same masking as the journal's. They also carry the subscription id that
`Config` stamps on every record, which replaces any id a record names itself.

A post carries an OTLP logs request as JSON, with
`Content-Type: application/json`. This one sends a single line:

```json
{"resourceLogs": [{"scopeLogs": [{"logRecords": [{"body": {"stringValue": "backup done"}}]}]}]}
```

An app on the host can send its own logs, metrics and traces as well, and
each app gets its own login, so one app cannot pass its records off as
another's. An app's containers sit on a Docker network of their own, so they
cannot reach the host's loopback address. The Collector therefore takes an
app's records over OTLP/HTTP on port `dockerhost.TelemetryAppPort`, `4319`, at
the gateway of Docker's default `bridge` network. The host holds that address,
and a container on any Docker network on the host reaches it.

The Collector's systemd unit reads the gateway from Docker each time it
starts. Your block's agent reads it the same way and hands it to the app, with
`docker network inspect -f "{{(index .IPAM.Config 0).Gateway}}" bridge`. On
most hosts that prints `172.17.0.1`, so an app posts to
`http://172.17.0.1:4319/v1/logs`, `/v1/metrics` or `/v1/traces` with HTTP basic
auth.

Your block's agent makes each app's login. It picks a random password for each
app subscription, hands the app its user and password, and writes one htpasswd
line for it to `dockerhost.TelemetryAppLogins`. The user is
`<app>.<subscription>`, as `shop.sub_0000000shop1`. The line stores the
password as `{SHA}` and the base64 SHA-1 of the password, the form
`htpasswd -nbs <user> <password>` prints. Write the file with mode `0600`,
because anyone who reads it can try to guess the passwords behind the hashes.

The file sits in the memory-backed `/run`, so a reboot empties it until your
agent writes it again. The Collector reads the file only as it starts, so
your agent restarts `TelemetryUnitName` after each change to the set of
logins. The unit makes an empty file when the host holds none, because the
Collector refuses to start without it.

The Collector stamps each app's record with the app and subscription its login
names, as `service.namespace` and `mitstack.subscription.id`, over any the
record claims itself. The app's records go through the same masking as the
host's. An app's span, one timed step of a trace, also loses the attributes
`http.request.body` and `url.query` and those of its credential headers,
because no mask finds every secret in them.

Traces leave the host only when the backend names a traces endpoint.
`telemetry.OTLPBackend` reads it from the bound resource's
`otlpTracesEndpoint` output into the `TracesEndpoint` field, and the Collector
then runs a traces pipeline for the apps' records.

In this example, `t` ships the logs of a container named `pull-agent` beside
the edge's, and renders the Collector's two files:

```go
t := dockerhost.Telemetry{Containers: []string{"pull-agent"}}
config, err := t.Config(telemetry.OTLPBackend(d.Bindings["scaleway.cockpit"]), d.SubscriptionID)
if err != nil {
	return err
}
unit, err := t.Unit()
```

Each is a `dockerhost.File` with a `Path`, a `Mode` and its `Content`. As with
the package's other files, your block writes both to the host, through
cloud-init or over SSH. systemd then runs the unit, which starts the Collector
on the config.

| Name | What it is |
|---|---|
| `dockerhost.Telemetry` | The setup, whose `Containers` field names the containers to ship logs from beside the edge, each once |
| `t.Config(export, subscription)` | The Collector's config at `TelemetryDir`/`config.yaml`, pushing to the `telemetry.Export` you pass and stamping every record with the subscription id |
| `t.Unit()` | The systemd unit at `/etc/systemd/system/` named `TelemetryUnitName`, which runs the Collector read-only with every capability dropped but `SYS_CHROOT`, which the journal reader needs |
| `dockerhost.TelemetryUnitName` | The unit's name, `mitstack-telemetry.service` |
| `dockerhost.TelemetryDir` | The directory holding the config and the push token, `/run/mitstack-telemetry`, which sits in memory |
| `dockerhost.TelemetryMetrics` | The address on the host where the Collector serves its own metrics, `http://127.0.0.1:8888/metrics` |
| `dockerhost.TelemetryOTLPLogs` | The address on the host where a program posts its own OTLP log records, `http://127.0.0.1:4318/v1/logs` |
| `dockerhost.TelemetryAppPort` | The port on the default bridge's gateway where an app posts its own records with its login, `4319` |
| `dockerhost.TelemetryAppLogins` | The htpasswd file of the apps' logins, `/run/mitstack-telemetry/apps.htpasswd` |

`Config` refuses an endpoint that is not HTTPS, a missing endpoint or header,
a header that is no HTTP field name, and an empty subscription. Both `Config`
and `Unit` refuse a container name that could break out of the unit's shell
line, a name given twice, and the edge's own name, which the Collector always
reads.

The unit looks up each container's log file as it starts. While Docker names
no log file for one, the unit fails to start, and systemd tries again 15
seconds later.

#### The push token

The push token stays out of the config, so a program on the host has to fetch
it. Your block needs a host script for this, a program it puts on the host
that runs on a timer, such as every five minutes. The script leases the token,
which means it asks the platform for a short-lived token and gets one with an
expiry. It posts to the platform's lease route, `POST /v1/cluster-leases`,
with the host's report token as its credential. The report token is the secret
the host sends its reports with, as
[Asking the platform for a lease](#asking-the-platform-for-a-lease) describes.
The request names the backend's type and the signals:

```json
{"resource": "scaleway.cockpit", "want": {"signals": "metrics,logs"}}
```

The platform passes the request to the Cockpit's block, which mints a token
that can push metrics and logs and cannot read them. The answer looks like
this, with `expiresAt` at most a day away:

```json
{"credential": {"token": "…", "otlpMetricsEndpoint": "https://…", "otlpLogsEndpoint": "https://…", "otlpTokenHeader": "X-TOKEN"}, "expiresAt": "2026-12-02T20:00:00Z"}
```

The endpoints and the header are the same ones `d.Bindings` gives your block.
The script uses the lease's, since the host has no bindings of its own. It
writes the token to `token` in `TelemetryDir`, readable by root alone. It
leases a new one once 11 hours or less of the old one are left, which leaves
the old token valid while the new one replaces it. The Collector reads the
token from that file.

`TelemetryDir` sits under `/run`, which systemd keeps in memory, so the token
never reaches the host's disk. A reboot empties it, config included, so the
script must keep the config's source on the disk. Keep the rendered config in
a place only your block writes, or keep the config rendered with placeholders,
which the next section describes. After a reboot, systemd starts the unit your
script enabled on an earlier run. The unit has no config to run on yet, so
systemd restarts it every 15 seconds and it ships nothing. The script's next
run leases a new token, writes the config into `TelemetryDir` again and
restarts the unit, which then runs the Collector.

A push the backend refuses raises one of two counts the Collector serves at
`TelemetryMetrics`: `otelcol_exporter_send_failed_metric_points` or
`otelcol_exporter_send_failed_log_records`. Your host script can read them into
the node report a host sends the platform, as
[Signing a node report](#signing-a-node-report) describes.

#### Where a host takes its config from

The Collector runs as root and can read the host's whole disk, so the host
must take its config only from your block. A host that writes `config` as
your block rendered it meets this already.

Some hosts receive files through a repository that apps can also write to,
which the host cannot trust. If your host takes any file from such a
repository, it takes the config only as your block's release vouches for it.
A release is one version of your block. Your block puts the config into the
host's repository with the host's other files, and the host keeps the file
only when its sha256 matches the one your block answers.
Your block renders the config once per release, calling `Config` with
placeholders that `Config` accepts. Any HTTPS address serves as an endpoint,
any HTTP field name as the header, and any non-empty text as the subscription:

```go
config, err := t.Config(telemetry.Export{
	MetricsEndpoint: "https://otlp-backend.invalid/v1/metrics",
	LogsEndpoint:    "https://otlp-backend.invalid/v1/logs",
	TokenHeader:     "X-Leased-Header",
}, "the-hosts-subscription")
```

The kit has no helper that serves these digests, so your block serves them
itself. It answers a JSON map from each host file's name to the hex sha256 of
the file's exact bytes. For the config, those bytes are `config.Content`,
trailing newline included:

```json
{"release": "0.29.0", "sha256": {"telemetry.yaml": "3f1c…", "mitstack-telemetry.service": "9a0b…"}}
```

The host script fetches that answer from your block through the platform's
HTTPS address, never from the repository. It takes a file the repository delivers
only when the file's sha256 matches the answer's. On each run the host script
reads the config it took, puts the lease's endpoints and header and the host's
own subscription in place of the placeholders, and writes the result into
`TelemetryDir`.

The `telemetrycollector` build tag runs the rendered unit against the real
Collector image and a fake backend answering 401, proving the masking and the
failed-export count:
`go test -tags telemetrycollector -run '^TestTelemetryCollector_' ./helpers/dockerhost`.

## What every Collector shares

A block that sets up a host or a cluster may run the OpenTelemetry Collector
on it, the agent that pushes logs, metrics and traces to the org's telemetry
backend. `helpers/telemetry` holds the parts that must be the same wherever
the Collector runs, so every host is measured and masked one way. Take them
from here and keep no copy in your block.

| Name | What it is |
|---|---|
| `telemetry.Image` | The Collector's image, pinned by tag and digest. `ImageName`, `ImageTag` and `ImageDigest` hold its parts, for a chart that takes them apart |
| `telemetry.Processors(subscription, ignoredKeys...)` | The processors every Collector runs, keyed by the names below, or an error for an empty subscription. The masks leave the value of each key in `ignoredKeys` alone, such as `container.name` |
| `telemetry.SubscriptionKey` | The attribute that names a record's subscription, `mitstack.subscription.id` |
| `telemetry.TagDatapoint` | A `transform` statement that copies the subscription onto each datapoint of a metric |
| `telemetry.DropUnmaskable` | A `transform` statement that removes the attributes `http.request.body`, `url.query` and those of the credential headers from a span |
| `telemetry.Export` | Where the Collector pushes: its metrics, logs and optional traces endpoints and the header the push token goes in |
| `telemetry.OTLPBackend(outputs)` | The `Export` the outputs of a bound `otlp-backend` resource give |
| `export.Validate()` | An error for an endpoint that is not HTTPS, a missing metrics or logs endpoint, and a header that is no HTTP field name |
| `export.TokenAuth(tokenFile)` | The `bearertokenauth` extension that sends the push token in that file under the backend's header |

`Processors` returns these four:

| Processor | What it does |
|---|---|
| `memory_limiter` | Refuses records before the Collector runs out of memory |
| `redaction` | Masks secrets and personal data by key name and by the shape of the value |
| `resource/subscription` | Writes the subscription id over any a record claims |
| `batch` | Groups records into fewer pushes |

Each value is a plain map, so it marshals to JSON, which the Collector reads as
YAML. Your block adds its own processors to the map and names the pipelines
itself. A pipeline runs only the processors it lists, so list `redaction` in
every one:

```go
export := telemetry.OTLPBackend(d.Bindings["scaleway.cockpit"])
if err := export.Validate(); err != nil {
	return err
}
processors, err := telemetry.Processors(d.SubscriptionID, "container.name")
if err != nil {
	return err
}
processors["transform/spans"] = map[string]any{
	"trace_statements": []string{telemetry.DropUnmaskable},
}
```

## Reporting whether an app answers

`helpers/reach` judges whether an app is serving at its URL and records the
verdict as the output keys every provider reports: `appUrl`, `reachable`,
`certTrusted`, `appHostname` and `publicIp`. A `reach.Checker` probes the
`appUrl` in a resource's outputs, and when the hostname does not resolve yet it
probes the host's `publicIp` instead. `Checker.Evaluate(ctx, outputs)` returns
a `reach.Result`, and `reach.Apply(outputs, result)` copies the outputs with
the verdict written in. Outputs without an `appUrl` count as reachable, so a
block that serves no web app is never held back.

The probe dials only a host under `apps.mitstack.dev`, a custom domain
`reach.VerifiedCustomDomain` confirmed, or a public IP address, so a request
cannot point it at a private address or the cloud's metadata endpoint.
`reach.ValidateCustomDomain` is the check `VerifiedCustomDomain` runs before
any lookup, and a block calls it alone when it validates a requested domain.
It refuses anything but a bare hostname, such as a scheme, a port, a path, a
wildcard, a brace or a control character, so the value never becomes config in
an edge's Caddy or ACME setup, and it accepts an empty domain. A
status below 500 counts as serving, and so does a TLS failure on certificate
trust alone, since it proves the app's edge is up.

## Answering the health check

The platform's edge and a cluster's pod probe ask each operator for `/healthz`,
and an operator that answers at all is up. `helpers/healthz` holds the one
handler every operator mounts, so no operator writes its own:

```go
mux.Handle(healthz.Path, healthz.Handler())
```

The handler answers 200 with the body `ok`. It is the Go module
`github.com/mitstack-eu/block-kit/helpers/healthz`, released by its own tags
such as `helpers/healthz/v0.1.0`. A block requires it beside whatever kit
release it builds on, so taking it moves no other pin. An operator that starts
through `operator.Main` answers the health check already.

## Reading an archive from a release

`archive.Read`, from `helpers/archive`, reads a gzipped tar your block holds in
memory, such as a file it downloaded from a release. It calls your function
once for each entry, in the archive's order, directories and links included.
Your function decides by the header which entries it reads, and leaves the rest
unread:

```go
files := map[string][]byte{}
err := archive.Read(packed, func(header *tar.Header, content io.Reader) error {
	if header.Typeflag != tar.TypeReg {
		return nil
	}
	body, err := io.ReadAll(content)
	files[header.Name] = body
	return err
})
```

`Read` writes nothing to disk, so a hostile path in an archive reaches no file
unless your block writes it. Check each name yourself before you use it as a
path. A small archive can unpack to a huge one, so `Read` stops with
`archive.ErrTooLarge` once either of two sizes passes `archive.MaxUnpacked`,
64 MiB. One is the unzipped tar, its headers and the entries you skip included.
The other is the sum of the sizes its entries state, which also counts the
holes of a sparse entry, a file whose empty stretches the archive only
describes. `Read` puts no limit on `packed`, so give the download itself the
limit `archive.MaxPacked`, 32 MiB.

An archive cut short or damaged on the way fails too, and its checksum is only
read at the very end. So use nothing you collected when `Read` returns an
error.

## Calling out through the egress guard

This section is for the author of a block whose operator runs as a copy on a
hosting cluster and calls services outside it. On such a cluster the copy
reaches the outside only through the egress guard. The guard is a proxy that
admits each block to the exact host names its manifest lists under `reaches`,
and refuses everything else. It admits no wildcard, suffix or pattern, so a
block lists each host it calls in full.

### What the block does

An operator that starts through `operator.Main` makes no call of its own here,
since `operator.Main` starts the forwarder. Any other operator calls
`egressforward.Start` once, at the top of `main`, before it makes any call out:

```go
if _, err := egressforward.Start(ctx, log.Default()); err != nil {
	log.Fatal(err)
}
```

`Start` reads two settings from the environment, which the cluster writes
into the copy's pod:

| Setting | What it holds |
|---|---|
| `MITSTACK_EGRESS_GUARD`, the constant `egressnames.GuardAddressSetting` | The guard's address as `host:port`, such as `egress-guard.mitstack-egress:4750` |
| `MITSTACK_EGRESS_TOKEN_FILE`, the constant `egressnames.TokenFileSetting` | The path of the copy's token for the guard, such as `/var/run/secrets/mitstack-egress/token` |

When the first setting is empty, as on a host with no guard, `Start` starts
nothing, logs that it found no guard and returns an empty string, and every
call goes out directly. When it
names a guard, `Start` serves a small forwarder on a loopback address and
points both `HTTPS_PROXY` and `https_proxy` at it. It also removes every
`NO_PROXY` and `ALL_PROXY` from the process, whatever their case, because a
host named in `NO_PROXY` would skip the forwarder. Go's standard HTTP client
reads these settings once, at its first call through a proxy, which is why
`Start` comes first. `Start` fails when the guard's address is no `host:port`
or no token file is named.

[Proving the hosts your block reaches](testing.md#proving-the-hosts-your-block-reaches)
shows how a test proves that `main` calls `Start` first and that `reaches`
lists every host your code calls.

### What the forwarder does for each call

For each tunnel the client asks for, the forwarder reads the token file
afresh. The cluster renews that token in place every few minutes, so a
renewed token reaches the next tunnel. The forwarder then asks the guard for
the same tunnel, carrying the token in the `Proxy-Authorization` header. When
the guard refuses, the client gets a 502 whose reason names the host and the
guard's answer. Neither that answer nor the forwarder's log line holds the
token. A missing or empty token file fails the call with an error naming
`MITSTACK_EGRESS_TOKEN_FILE` and the file. A guard that cannot be reached, or
gives no answer within ten seconds, fails the call with an error saying so,
and the forwarder logs a tunnel that breaks with the cause.

`Start` sets the HTTPS names alone, so the forwarder carries HTTPS calls and a
plain HTTP call never reaches it. An HTTPS call to a service inside the
cluster goes through the forwarder as well, and the guard judges its host as
it judges any other.

### Starting a program behind the guard

Your operator may run a program of its own, such as `aws` or `tofu`, and that
program must also leave through the forwarder. Each tool reads a different
proxy name: the `aws` CLI and curl read a lowercase name before the uppercase
one, and Python reads any name ending in `_proxy` whatever its case. A child
handed the copy's environment as it stands can therefore skip the forwarder.

`egressforward.ChildEnv(env []string) ([]string, error)` builds the
environment such a program needs. Your operator calls it on the environment
it would hand the program, after `Start` has run:

```go
env, err := egressforward.ChildEnv(os.Environ())
if err != nil {
	return err
}
cmd.Env = append(env, "AWS_REGION="+region)
```

It works on the list it is handed and never reads the process environment.

| What the list holds | What `ChildEnv` returns |
|---|---|
| No guard named in `MITSTACK_EGRESS_GUARD`, or an empty one | The list unchanged, as on a host with no guard |
| A guard and the forwarder in `HTTPS_PROXY` | The list with every setting whose name ends in `_proxy`, in any case, removed, such as `NO_PROXY`, `No_Proxy`, `All_Proxy` or `ftp_proxy`, and then `HTTPS_PROXY`, `https_proxy`, `HTTP_PROXY` and `http_proxy` added, all set to the forwarder |
| A guard and no forwarder, or an empty `HTTPS_PROXY`, as when `Start` has not run | No list, and the error `egressforward.ErrNoForwarder`, because the program could reach nothing outside |

When a name appears twice in the list, `ChildEnv` reads the last one, as the
program would. Because `HTTP_PROXY` names the forwarder too, a plain HTTP call
from the program reaches the forwarder and is refused, since the forwarder
carries HTTPS tunnels alone.

`ChildEnv` keeps every other setting as it was. Settings one tool alone needs,
such as `AWS_PROFILE` or `AWS_CONFIG_FILE`, stay your operator's to set or
remove. `cloudid.Resolve` builds the environment of its own `aws` call this
way and returns the same error. `cloudid.Env` returns the copy's environment
with the credentials added, so pass its result through `ChildEnv` too before
you hand it to a program.

### The names the copy, its cluster and the guard share

`helpers/egressnames` holds every name the three parties must agree on, so no
repository types its own copy. It is a package of the kit's own module, so the
kit tag a repository already requires carries it, and it needs nothing beyond
Go's standard library.

| Name | Value | What it marks |
|---|---|---|
| `CopyBlockLabel` | `mitstack.dev/copy-of-block` | A service account as one block's copy. Its value is the block's id |
| `GuardOnlyNamespaceLabel` and `GuardOnlyNamespaceValue` | `mitstack.dev/egress-guard-only` set to `true` | A namespace whose pods reach the outside only through the guard |
| `GuardAudience` | `mitstack-egress-guard` | The audience a copy's token names for the guard |
| `GuardAuthorizationPrefix` | `Bearer ` | The start of the `Proxy-Authorization` a copy sends the guard, before its token |
| `CopyAccountPrefix` | `mitstack-copy-` | The start of a block's own service account name, such as `mitstack-copy-hetzner-firewall` |

`CheckBlockID(id)` answers nil when a block id is a lowercase DNS label of at
most 63 characters. That form fits a label value and an account name, so a
cluster checks each id with it before writing either.

### How the guard decides

The guard is the program in `cmd/egress-guard`, a module of its own so that no
block building on the kit takes in Smokescreen, the proxy library it is built
on. The kit publishes it as the image `ghcr.io/mitstack-eu/egress-guard`.
It fetches its host sets from the platform's reach route and holds the newest
one. Until the first set lands, it refuses every call. It admits a tunnel when
all of these hold:

1. The request is a CONNECT and names no onward proxy.
2. The token verifies against the cluster's key set, names
   `mitstack-egress-guard` as its audience and has not expired, and its
   subject is the account the set maps to one block. A block's id is the
   name its manifest gives it in `metadata.id`. When the guard applies a set,
   it judges each entry's id with `contract.ParseBlockID`, the grammar every
   manifest's id follows. That grammar admits a community id such as
   `some-block`, and an id an org owns such as `@some-owner/some-block`. The
   owner and the name are each 1 to 40 lowercase letters, digits and dashes,
   and each starts and ends with a letter or digit. The guard drops and logs
   each entry whose id that grammar refuses, such as `Some_Block`. It
   never writes an id into a label value or an account name, so the narrower
   `CheckBlockID` rule above does not apply to it. A cluster is still bound by
   that rule. It can write a community id into a label value or an account
   name, but never an id an org owns, since `@` and `/` fit in neither.
3. That block's hosts hold the exact host name and port asked for. When the
   guard applies a set, it judges each entry with `contract.IsReachHost`, the
   rule the manifest parser holds. It drops and logs each entry that rule
   refuses, such as one for port 22 or `example.1a`, whose last label starts
   with a digit. It applies the rest of the set.
4. The name resolves to a public address. The guard refuses a private,
   loopback, link-local or carrier-grade NAT address, and any address in the
   ranges its `-deny` flag names, such as the cluster's own. The guard
   refuses to start without that flag.
5. The copy's TLS hello names that same host as its server name and carries
   no encrypted hello. The host receives no byte before this check passes.

A block whose entry names hosts and no account has no copy that can reach
them. The guard logs that block once for each set it applies.

When a new set drops a host, the guard closes every open tunnel to it. A
tunnel whose copy sends no TLS hello within ten seconds is closed as well.
When a close fails, the guard counts that tunnel in the field
`tunnels_still_open` of its line for the applied set. It closes the tunnel
again when it applies its next set.

### How the guard counts the tunnels it refuses

The guard serves its metrics in the Prometheus text format on the address its
`-metrics-listen` flag names, `:4751` by default. It refuses to start when it
cannot listen there. The counter `egressnames.RefusedTunnelsMetric` counts
each tunnel it refuses, with the label `egressnames.RefusedTunnelsReasonLabel`
naming why. A monitoring system imports those two names from the kit rather
than typing them. The guard serves every reason from its start, each at zero
until it refuses a tunnel for that reason, so an alert on a rising count
needs no first refusal to see the series. The reasons are these:

| Reason | The guard refused the tunnel because |
|---|---|
| `no_set` | No set has landed yet |
| `no_token` | The request carries no bearer token |
| `token_refused` | The token fails to verify, has expired or names another audience |
| `account_unmapped` | The set maps the token's account to no block |
| `not_connect` | The request is no CONNECT |
| `onward_proxy` | The request names an onward proxy |
| `no_host_port` | The request names no host and port the guard can read |
| `stale_set` | The set is past its maximum age |
| `host_not_reached` | The block reaches no such exact host and port |
| `address_refused` | The name resolves to an address the guard refuses |
| `request_unreadable` | The proxy library refused the request before the guard judged it, as with an IPv6 literal |
| `hello_refused` | The TLS hello names another host, or the set dropped the host meanwhile |
| `hello_timeout` | No TLS hello arrived within ten seconds |
| `tunnel_host_unknown` | The dial reached the guard without the tunnel's host, so the guard does not dial it |

A sample line of the metrics:

```text
egress_guard_refused_tunnels_total{reason="host_not_reached"} 3
```

### How the guard follows its reach route

The route holds a fetch for at most `egressnames.ReachHoldLimit` while the
set has not changed. The guard gives up a fetch that takes longer than that
limit plus a short margin, and asks again. When an answer repeats the version
the guard already holds and comes back within a second, the guard waits out
the rest of that second before it asks again.

When the route answers 401, 403, 404 or 410, the token or the subscription
will not work again. The guard then stops, and its restart reads the token
file afresh and refuses every call until its first set lands. Any other
failure, such as a 5xx answer, a network error or an answer it cannot read,
may pass. The guard logs it, keeps the set it holds, and asks again after a
wait that doubles from one second up to thirty. A `Retry-After` header on the
answer sets that wait, capped at thirty seconds.

A set whose key set fails its check is refused. The guard logs the refusal as
an error naming the set's version, and keeps the set it holds, keys included.
The refused set can still only narrow what the guard holds. A host or account
it no longer names is dropped at once and its open tunnels close, while a host
it adds stays refused. The narrowed set is no longer the version it carries,
so the guard's next fetch names no version, and the route answers its current
set at once. That fetch still waits the same doubling wait, so a route that
keeps serving the refused set is not asked in a tight loop. Once the route
serves a set whose key set passes, even the version the guard held before,
the guard applies it in full and names its version in the next fetch, which
the route holds again until the set changes. A refused answer does not count
as an answer for the maximum age below, so a route that serves only refused
sets still ages the guard into refusing every tunnel.

The guard serves its set only while the route's newest answer is younger than
the maximum age its `-max-set-age` flag sets, ten minutes by default. Ten
minutes is the longest a copy's token lives. Every answer counts, including
one that repeats the version the guard holds when the route's hold limit runs
out, so a set the platform leaves unchanged never ages out. The guard refuses
to start with a maximum age no longer than one held fetch may last, the route's
hold limit plus fifteen seconds. A shorter age would make a quiet route look
stale. Past the maximum age, a failing route may be hiding a removed host or a
rotated key. So the guard refuses every new tunnel, and logs each refusal with
the set's age, until its next good fetch. A tunnel opened before the set aged
stays open until the next set that removes its host. A refusal reads like
this:

```text
the guard's set is 10m3s old, past its maximum age of 10m0s, so it may hold a removed host or a rotated key
```

The guard writes every line as JSON on its standard output, including why it
could not start.

## Signing a node report

This section is for the author of a block whose machines report to mitstack,
such as a Kubernetes cluster block or a block that runs one Docker server.
A node is one machine of that cluster or that server. A node report is the
JSON body a node posts to mitstack's `/v1/cluster-reports` on a schedule,
saying what it finds, such as its nodes and the objects labelled with a
subscription's id. The node sends it with its report token, a secret the block
writes onto the node for that one subscription.

A report token alone proves only that the sender holds the token. Whoever
holds a leaked one could post a report claiming a subscription's objects are
gone. A report proof ties each report to a key that only the node's own side
holds, so mitstack can tell the node's report from a forged one.
`helpers/reportproof` holds the signing and the check, so every block and
mitstack share one implementation.

### What a proof is

A proof is a JSON Web Token, or JWT: three base64url parts joined by dots, a
header, the claims and a signature. The header names the signing algorithm as
`alg`, either `RS256` for an RSA key or `EdDSA` for an Ed25519 key, and the
key's id as `kid`. The claims hold:

| Claim | What it holds |
|---|---|
| `aud` | The audiences the token is for: mitstack's origin, such as `https://api.mitstack.dev`, and `reportproof.Audience(body)`, which is `report-sha256:` followed by the lowercase hex SHA-256 of the exact bytes posted |
| `exp` | When it expires, ten minutes after it is made |
| `nbf` | When it starts to hold |

The node sends the proof in the `Mitstack-Report-Proof` header, named by
`reportproof.Header`. The public keys a proof is checked against travel in
the report's `jwks` member, a JSON Web Key Set or JWKS: an object whose `keys`
array holds one public key per entry, each named by its `kid`.

### What the block does and what the node does

Your block puts the signing onto its nodes, and each node then signs every
report it posts. A node signs in one of two ways:

| Node | What your block gives it | What the node does for each report | The `jwks` member it reports |
|---|---|---|---|
| A Kubernetes node | `reportproof.TokenRequestScript`, a Go string holding the script `scripts/token-request.sh`, written into the node's job, for example as an environment variable it runs with `bash -c`. Also a Role that grants the report's service account `create` on `serviceaccounts/token` for its own name alone | It runs the script, which asks the Kubernetes API server to mint a token through the TokenRequest API. The API server signs it with its own service-account key, so the node holds no private key | The API server's key set, read from `/openid/v1/jwks` |
| A server with no Kubernetes that runs Go, such as an agent your block builds | An Ed25519 key it generates on the server and keeps there, with a `kid` you choose, such as the server's name | It calls `reportproof.Sign(key, kid, body, "https://api.mitstack.dev", time.Now())`, which returns the proof as a string | `reportproof.KeySet(kid, publicKey)` |
| A server with no Kubernetes and no Go, such as a Docker host built from cloud-init | `reportproof.SignScript`, the script `scripts/sign.sh`, and a key the server generates with `openssl genpkey -algorithm ed25519`. `helpers/reportsender` writes both, with a sender that posts the reports, as [Sending a server's own report](#sending-a-servers-own-report) describes | It runs the script's `proof` mode, which prints byte for byte the proof `Sign` makes for that key and time | What the script's `keyset` mode prints, byte for byte what `KeySet` makes |

The script takes the body file, the report URL, the namespace and the
service account, in that order, and prints the token on its standard output:

```bash
bash token-request.sh /tmp/body.json https://api.mitstack.dev/v1/cluster-reports mitstack-node mitstack-node-report
```

That runs `kubectl create token mitstack-node-report -n mitstack-node
--audience https://api.mitstack.dev --audience report-sha256:<digest>
--duration 10m`. The script refuses a report URL that is not https.

The sign script needs only bash and openssl, which Ubuntu's base image holds.
It takes the key file and the `kid`, and for a proof also the platform's
origin, the body file and the Unix time to mint the proof at:

```bash
bash sign.sh keyset /var/lib/mitstack/report.key host-1
bash sign.sh proof /var/lib/mitstack/report.key host-1 https://api.mitstack.dev /tmp/body.json "$(date +%s)"
```

`keyset` prints the JSON the report carries as its `jwks` member, and
`proof` prints the value of the report's `Mitstack-Report-Proof` header. It
refuses a `kid` of anything but letters, digits, dots, underscores and
hyphens, an origin that is not https, and a time that is not a whole number
written without leading zeros, since each is written into the proof's JSON. It
also refuses a key file that holds no Ed25519 key.

A Docker host also holds its commit stream open, the connection over which the
platform passes it each commit that `events.ReportCommit` reports, as
[Reporting progress and reading the platform](#reporting-progress-and-reading-the-platform) describes. The
`stream` mode prints the token the host opens that stream with, byte for byte
what `reportproof.SignStream(key, kid, origin, subject, now)` makes in Go. It
takes the key file, the `kid`, the platform's origin, the subject and the Unix
time, in that order. The token lasts ten minutes. Its audience names the
platform's origin and `cluster-signals`, the value of
`reportproof.StreamAudience`. Its subject is the host's own subscription id.
The mode refuses a subject of anything but
letters, digits, dots, colons, underscores and hyphens:

```bash
bash sign.sh stream /var/lib/mitstack/report.key docker-host https://api.mitstack.dev sub_host0123456789 "$(date +%s)"
```

### How a proof is checked

Your block does not call `Verify`. It is the check the receiving side runs:
`reportproof.Verify(proof, body, keySet, origin, now)` answers nil when every
condition below holds, and otherwise an error naming the first that fails,
such as `the proof was minted for another body`:

1. The key set parses, and no `kid` in it is empty or repeated.
2. The header's `kid` names a key of the set, and the header's `alg` is the
   one that key's type signs with, so an RSA key accepts only `RS256` and an
   Ed25519 key only `EdDSA`.
3. That key verifies the signature.
4. `aud` holds both the origin and `reportproof.Audience(body)`.
5. `exp` is present and not past, `nbf` if present has come, and `exp` is no
   more than ten minutes away. Each time allows `reportproof.Leeway`, one
   minute, for clocks that drift.

`reportproof.VerifySubject(token, keySet, audience, now)` runs the same
checks on a token that signs no body, such as a copy's token for the egress
guard. It requires `aud` to hold the one audience given and returns the
token's `sub`, refusing a token that names no subject.

## Sending a server's own report

This section is for the author of a block that builds a server with cloud-init
and runs no Kubernetes on it. Cloud-init is the tool that sets a new server up
at its first boot, from the files and commands its creator hands it. Such a
server proves it is ready by a report it signs and sends itself, so the block
never logs in to it to look.

Three words recur below:

- To enrol is the server's first call to mitstack, which proves the server
  belongs to its subscription and gets back a token for its reports. The
  subscription is the app's use of your block that created the server.
- The enrolment token is a one-use secret the block makes for one server, which
  the server spends on that first call.
- The report token is the secret mitstack answers the enrolment with, which the
  server sends with every report after it.

The helper is the package `helpers/reportsender` of this kit, and it has two
halves. The Go half, `reportsender.Sender`, runs in your
block when it builds the server's cloud-init, and returns the files the server
needs. The other half is the program `send-report.py`, one of those files,
which runs on the server itself. The server's image needs systemd,
`/usr/bin/python3`, `bash` and `openssl` beside the usual core utilities.

### Minting the enrolment token

Your block mints a fresh enrolment token for each server it creates, and
mitstack checks the token against a digest your block publishes. The block
publishes only the digest, so the token itself never leaves the server's
cloud-init. Mint them like this:

1. Make the token from at least 32 random bytes, such as 32 bytes from
   `crypto/rand` written as 64 hex characters. The Go half, which the next
   section describes, accepts 32 to 512 letters, digits and `._~+/=-`.
2. Take the SHA-256 of the token string, with no trailing newline.
3. Encode that hash in RFC 4648 base32, drop the `=` padding, and lowercase it.
4. Publish the result as the `enrolmentTokenSha256` output of the resource
   that stands for the server. An output is a named value a resource reports
   to mitstack.

The resource's type must declare that output. Types belong to mitstack's
catalogue, not to your block, and your block's `type-snapshot.json` copies the
ones it uses, as [The type snapshot](manifest.md#the-type-snapshot) describes.
Pick a type whose snapshot lists `enrolmentTokenSha256` among its `outputs`,
such as `hetzner.server`. If none fits, the type needs that output added in
mitstack's catalogue before your block can use this helper.

Your block reports the digest in the `Outputs` of that resource's observation,
the answer its observer gives mitstack about the resource, as [What an
observer answers](observe.md#what-an-observer-answers) describes. The observer
runs again on later calls, long after the token was minted, so keep the digest
where it can read it back, such as in the resource's `Identity` or in a label
on the server. Report it as soon as the server exists, since the server may
call as soon as it boots. Mint once per server. A call sent again for a server
that already exists mints no new token and renders no new cloud-init, since
the server ran its cloud-init at first boot and holds its token already. It
reports the digest it kept, as before.

Until mitstack holds the digest, it answers an enrolment 503 with a
`Retry-After` of 30 seconds, and the server asks again on a later run.

```go
raw := make([]byte, 32)
if _, err := rand.Read(raw); err != nil {
	return err
}
token := hex.EncodeToString(raw)
sum := sha256.Sum256([]byte(token))
digest := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
```

For the token `enrol-0123456789abcdef0123456789abcdef`, the digest is
`si7dfiznw5as4474qt4iji4b63hjiwew67hn3v6bmqmfspbx6qka`.

### What your block gives the Go half

Your block gives `reportsender.Sender` two values of its own, and the request
supplies the rest. Its method `Render` builds the server's files, and the
request reaches it as its `ctx`. That must be the context of the lifecycle call
your block is serving, such as the subscribe that creates the server. It is
the context the handler passes your code, as [The request your code
receives](handler.md#the-request-your-code-receives) describes. The request
carries an events callback, the URL and token the platform puts in every
request, which [Reporting progress and reading the
platform](#reporting-progress-and-reading-the-platform) describes:

| Value | Where it comes from |
|---|---|
| `EnrolmentToken` | The token your block minted for this server |
| `ReadinessCheck` | A shell command of your block's own. The JSON object it prints becomes the report's `state` |
| The platform's origin | The request's events callback, read through `events.PlatformFrom`, so no block types an address |
| The subscription id | The request's envelope, the part of mitstack's request that names the subscription and resource, read through `events.EnvelopeFrom`. So the server enrols for the subscription that created it |

Two cloud-init lists carry the result. `write_files` writes files onto the
server at first boot, and `runcmd` runs commands once those files are written.
The server runs its program from a systemd timer, a unit that starts a service
on a schedule.

`Sender.Render(ctx)` returns the files as `reportsender.File` values, each a
path, a mode and its content. They are the program, `sign.sh`, the readiness
check, the program's config, the enrolment token, and the systemd service and
timer units. Your block writes each one as a `write_files`
entry. It then adds `reportsender.StartCommand` to `runcmd`. That command is
`chmod 0700 /etc/mitstack-report && systemctl enable --now mitstack-report.timer`.
It makes the directory holding the config and the enrolment token readable by
root alone, then starts the timer now and on every boot:

```go
files, err := reportsender.Sender{
	EnrolmentToken: token,
	ReadinessCheck: `printf '{"ready": %s}' "$(systemctl is-active -q app && echo true || echo false)"`,
}.Render(ctx)
```

`Render` refuses a request with no events callback or no subscription id,
and a platform origin that is not https. It also refuses an empty readiness
check, and an enrolment token that is not 32 to 512 letters, digits and
`._~+/=-`. Its error never holds the token.

### What the program on the server does

The timer starts the program at once, on every boot too, and then every
`reportsender.ReportInterval`, five minutes after each run began. systemd may
start a run up to a minute late, its default accuracy for a timer. A run that
fails leaves the timer running, so the next run comes on time. Each run takes
these steps:

1. It makes `/var/lib/mitstack-report` readable by root alone. On the first
   run it generates the server's own Ed25519 key there with openssl, as
   `report-key.pem` with mode 0600.
2. Until the server holds a report token, it makes one enrolment call,
   `POST /v1/cluster-enrolments`, with the enrolment token as its bearer and
   the subscription id in the body. It never waits inside a run and never
   calls twice in one run. It skips the call while a wait mitstack asked for
   is still running.
3. It keeps the report token mitstack answers as `report-token`, mode 0600,
   and only then removes the enrolment token's file.
4. It runs the readiness check and builds the report. The report carries
   `madeAt`, the time taken before the readiness check ran, the key set
   `sign.sh keyset` prints as `jwks`, and the readiness check's object as
   `state`. [Signing a node report](#signing-a-node-report) describes
   `sign.sh` and the `keyset` and `proof` modes the program uses.
5. It signs the report's exact bytes with `sign.sh proof`, and posts them
   through `POST /v1/cluster-reports` with the report token and the
   `Mitstack-Report-Proof` header, which carries that proof.

A report from a server whose readiness check printed `{"ready": true}` looks
like this:

```json
{"checks":{"contract":"node-report/v1","names":[]},"jwks":{"keys":[{"alg":"EdDSA","crv":"Ed25519","kid":"server","kty":"OKP","use":"sig","x":"..."}]},"madeAt":"2026-12-15T10:05:00Z","state":{"ready":true}}
```

The program copies the readiness check's object into `state` whole and reads
no member of it. mitstack judges a report by a fixed set of member names inside
`state`, the ones a Kubernetes cluster's report fills: `argocd`,
`repositorySecrets`, `appProjects`, `kubernetes`, `admission`,
`subscriptionResources`, `defaultDenyPolicies`, `securityScans`, `checks`,
`nodes` and `subscriptionResourceKinds`. Your readiness check prints none of
those names, and every other member, such as `ready`, is yours. Neither
`Render` nor the program checks this. A `nodes` member your check printed would
be judged by mitstack's rules for a cluster's nodes, not left to you.

The report's top-level `checks` is a different member from a `checks` inside
`state`, and the list above does not cover it. The program writes it, naming
the report's format, `node-report/v1`, and an empty list of cluster checks,
since a server runs no Kubernetes.

Outside that fixed set, mitstack itself reads none of your members, and your
block's observer reads them instead. Each report tells mitstack the server may
have changed, so mitstack calls that observer for the server again. The
observer reads the subscription's latest reports with
`observe.NodeReportsClient`, which calls
`GET /v1/subscriptions/{id}/node-reports` with the subscription's id and the
request's callback token. It counts only a report whose `madeAt` is after the
`VerbAt` of the call it answers, and decides from members such as `ready`
whether the server is ready. [Observing a resource the platform cannot
reach](observe.md#observing-a-resource-the-platform-cannot-reach) describes
that read.

The readiness check can fail in four ways, and each gives a `state` whose
`unreadable` member says why, such as
`{"unreadable": "the readiness check exited 3"}`:

| What the readiness check does | The `unreadable` reason |
|---|---|
| Exits non-zero | It exited with that status |
| Holds its output open past `reportsender.ReadinessCheckTimeout`, one minute, itself or through a process it started | It held its output open past that time |
| Prints more than 64 KiB | It printed more than 65536 bytes |
| Prints no JSON the sender can read, such as JSON nested deeper than its parser goes, or JSON that is not an object | It printed no JSON the sender could read, or JSON that is not an object |

Your observer reads a `state` holding `unreadable` as a server that is not
ready yet, and can pass the reason on in its `StatusDetail`.

The program runs the readiness check in a process group of its own. At the
timeout it stops reading, whoever still holds the output, and kills that whole
group. A process that left the group, such as one started with `setsid`, can
outlive the check, but it cannot keep the run waiting past the timeout.

systemd bounds the whole run as well. The service unit's `TimeoutStartSec` is
`reportsender.RunTimeout`, two minutes and 40 seconds, and systemd ends the
run at that time whatever it is doing. The sum allows the readiness check's
minute, 20 seconds of `reportsender.CallTimeout` for each of the two calls,
and a minute for the key and the signing. `CallTimeout` limits each wait for a
connection or for the next bytes of an answer, not a call as a whole. A
platform that answers a few bytes at a time could hold a call longer, and
`TimeoutStartSec` is then the bound. When a run ends, systemd ends every
process the run left behind, the ones that left the group included.

A reason holds none of the readiness check's output, so a repeated failure
reads the same each time.

### How a run ends on each enrolment answer

mitstack answers some enrolments with a refusal that time may change, and
others with one that no retry changes. A run ends at once either way. After
the first kind, the timer's next run asks again, and after the second, no run
asks again. A run left to the next one exits 75, `EX_TEMPFAIL` in
`sysexits.h`. A run that stops for good exits 1, and so does a run whose
report mitstack refuses, though the next run carries on as usual:

| Answer | What the run does |
|---|---|
| 200 | Keeps the report token, removes the enrolment token, posts the report and exits 0 |
| 401 | mitstack does not accept this token now. The run logs it and exits 75, and the next run asks again |
| 429 or 503 with a `Retry-After` | Records when the wait ends, as the next section describes, and exits 75 |
| 429 or 503 with no `Retry-After`, or one that is not a time | Logs the status and exits 75, and the next run asks again |
| Any other 5xx | Logs the status and exits 75, and the next run asks again |
| No answer, or one it cannot read, whether its status line, its headers, its length or its JSON, or one longer than 64 KiB | Logs why and exits 75, and the next run asks again |
| Any other status, such as 409 for a spent token, a redirect or a 404 | Writes the line it logs to `enrolment-stopped` in `/var/lib/mitstack-report` and exits 1 |
| Any refusal of a later `POST /v1/cluster-reports`, no answer to it, or one it cannot read | Logs the status or why and exits 1. That report is lost, and the next run builds and sends a fresh one |

Once `enrolment-stopped` exists, every later run logs its line and exits 1
without calling mitstack. Rebuilding the server is the only way back, since
that brings a fresh enrolment token and an empty state directory. Your block
sees a stopped server, and one that keeps getting 401, without logging in: no
report from it ever arrives, so its observer never finds one. An observer that
still finds no report well after the server booted can answer the resource as
standing but failing, as [A resource that stands but
fails](observe.md#a-resource-that-stands-but-fails) describes, so a person
sees why and rebuilds it.

A 401 is never expected while the type of the resource that stands for the
server declares `enrolmentTokenSha256` and the subscription stands. Before mitstack holds the
digest it answers 503, as the minting steps say. Once it holds the digest, it
answers a correct token 200, or 409 once spent. mitstack answers 401 when the
type declares no such output, when the subscription is being removed, and when
the token does not match the digest. So a 401 on a standing subscription is a
fault from the first run, and the usual one is a published digest that is not
the digest of the token in the server's cloud-init. The example digest above
lets you check your encoding. On the server, the journal line reads
`report-sender: enrol: the platform answered 401, so it does not admit this server yet; the timer's next run asks again`,
which `journalctl -u mitstack-report` shows.

### How a run honours `Retry-After`

A 429 or a 503 may carry a `Retry-After` header, which asks the server to wait
before it calls again. The program never waits inside a run. It records when
the wait ends and leaves the rest to the timer:

1. The run reads the header as a number of seconds or as an HTTP date. It caps
   the wait at `reportsender.LongestRetryAfter`, one hour, so a wrong header
   cannot hold a server back for days.
2. It writes the time the wait ends, as an RFC 3339 time in UTC such as
   `2026-12-15T10:07:00Z`, to `enrolment-not-before` in
   `/var/lib/mitstack-report`. The file has mode 0600 and replaces any earlier
   one in a single step.
3. A later run that starts before that time makes no call. It logs a line
   naming the time and exits 75.
4. The first run at or after that time removes the file and calls once.

A run that finds a recorded time more than `LongestRetryAfter` ahead, as a
clock set back leaves, moves it back to `LongestRetryAfter` from now. So a
clock that jumps holds a server back for at most an hour too.

A wait shorter than `ReportInterval` ends before the timer's next run, so that
run calls as usual. The file still counts when a reboot starts a run early.

The program checks mitstack's TLS certificate against the server's trusted
certificate authorities. It follows no redirect and ignores any proxy its
environment names, such as `https_proxy`, so its bearer never reaches another
host. Each line it logs goes to the journal, prefixed
`report-sender:`, and no line holds a token.

### Known limits

- A wrong enrolment token gets 401, the same answer as a server mitstack does
  not admit yet. The server therefore asks again on every timer run and never
  stops.
- An enrolment whose 200 answer is lost on the way, or carries no usable report
  token, has still spent the token. The next run gets 409, so the program stops
  for good and the server needs rebuilding.
- The same holds when the server cannot write the report token after a 200,
  such as on a full disk. The run ends with exit 1 and a Python traceback in
  the journal, keeps no report token, and the next run gets 409.

## Sending the state of your resources

This section is for the author of a block with a program on the user's own
machines, such as a server or a cluster. `helpers/statesender` lets that
program tell mitstack how each resource is doing as soon as it changes. The
program only says how the resources are. The sender decides when to send, and
sends again what mitstack did not take.

It comes in two forms that send the same bytes:

| Form | Use it when |
|---|---|
| The Go package `helpers/statesender` | Your program is written in Go |
| `statesender.Script()`, the program `send-states.py` as a Go string | The machine runs no Go. It needs `/usr/bin/python3` 3.9 or newer, `bash` and `openssl` |

Both sign as a sender that already enrolled, as [Sending a server's own
report](#sending-a-servers-own-report) describes. mitstack checks each request
against the sender's key set. It has one from the sender's first node report,
or from a request that [states the key set](#stating-the-key-set), and answers
503 until then. A sender may speak for the resources of its own subscription
and of the subscriptions bound to it, such as the apps on a host.

### Sending from a Go program

Give the sender the state of every resource it watches, each time in full. The
type is `contract.StateMessage`, and you leave its `At` empty, since the sender
sets it:

```go
sender, err := statesender.New(statesender.Config{
	Origin: "https://api.example.com",
	Token:  func() (string, error) { return readReportToken() },
	Prove: func(_ context.Context, body []byte) (string, error) {
		return reportproof.Sign(key, kid, body, "https://api.example.com", time.Now()), nil
	},
	TimeFile: "/var/lib/your-agent/newest-time",
})
if err != nil {
	return err
}
go sender.Run(ctx)

sender.Report([]contract.StateMessage{
	{Subscription: "sub_app", Resource: "web", State: contract.StateOK, JudgedAgainst: "sha256:4f1c"},
	{Subscription: "sub_app", Resource: "db", State: contract.StateDown, Reason: "The database container does not run"},
})
```

Call `Report` whenever you have read the states again, however often that is.
A list that says the same as the one before sends nothing.

`JudgedAgainst` is the order you compared the resource with, such as an image
digest. It lets mitstack tell a fault from an update that is still under way.

### Sending from a host without Go

Write `statesender.Script()` and `reportproof.SignScript` to the host, the
second one executable. Then start the script and write one JSON list per line
to its standard input:

```bash
your-watcher | /usr/bin/python3 -I send-states.py \
  --origin https://api.example.com \
  --token-file /etc/your-agent/report-token \
  --key-file /etc/your-agent/key.pem --kid your-host \
  --sign /etc/your-agent/sign.sh \
  --time-file /var/lib/your-agent/newest-time
```

Each line holds every resource, with the same fields as the Go type and no
`at`:

```json
[{"subscription":"sub_app","resource":"web","state":"ok","judgedAgainst":"sha256:4f1c"},{"subscription":"sub_app","resource":"db","state":"down","reason":"The database container does not run"}]
```

When its input ends, the script ends too. Its exit status says how that went:

| Exit | Meaning |
|---|---|
| 0 | The input ended, and nothing was left to send |
| 1 | The input ended with states, facts or a key set still to send, or the script cannot use the time file |
| 2 | A line of the input cannot be read, or an argument is wrong |

### Stating what your program read

A state says how a resource is doing. A fact is a thing your program read on
the machine, such as the room it has left, and other blocks read it through
mitstack. State a fact with its name, its value as JSON, and the time its
reading began.

In Go, hand over every fact each time you have read them again:

```go
sender.ReportFacts([]contract.Fact{
	{Name: contract.FactCapacity, Value: capacity, At: readAt},
	{Name: contract.ContainersFact("shop"), Value: containers, At: readAt},
})
```

The script takes them on a line that is an object. It holds at least one of the
members `states`, `facts` and `keySet`, and one that is missing stays as an
earlier line gave it:

```json
{"states":[{"subscription":"sub_app","resource":"web","state":"ok"}],"facts":[{"name":"capacity","value":{"allocatable":{"cpuMillis":3500,"memoryBytes":7516192768,"diskBytes":150323855360}},"at":"2027-01-10T09:00:00Z"}]}
```

`contract/facts.go` holds the names readers look for, so take a name from
there. Seven rules keep a reader from a wrong answer:

| Rule | Why |
|---|---|
| Hand over every fact on every round, even when nothing changed, and only after you read it again | The sender sends a changed fact at once. For the others its next sign of life says that they still hold, up to the time of your newest round. Skip the call when a reading hangs or fails to start, or readers trust a value nobody read |
| State a thing that is gone with an empty value, such as `[]`, unless its list has an index | mitstack keeps the last value of a name you leave out, so a reader would still see the old one until it is too old |
| Hand over an index with the facts of its things, from one reading and with one time, and name in it every thing that still has an entry | A reader takes a thing that a newer index leaves out for gone, and may then remove what belongs to it. [Stating a list thing by thing](#stating-a-list-thing-by-thing) shows how |
| State `{}` for a thing the machine never had, such as the `release/<app>` of an app without a release command or the `probe` of a host without one | A fact that was never stated makes its reader wait |
| State `null` for a thing you could not read | Its readers then wait. An empty value would tell them the thing is gone, and without the entry they go on with the last value |
| Hand over facts of one moment in one call with one time, such as a Docker host's `agent`, `containers/<app>` and `volumes` | A reader may compare them. A removal takes a volume for missing only when `volumes` was read no earlier than `agent` |
| Put no log, command output or usage figure in a fact | It would change on every round, and it may hold a secret |

A fact's value holds at most 256 KiB, and its name at most 200 characters. The
sender logs a fact it cannot send. When the name is at fault, it leaves the
fact out. When the value is no JSON or too large, it states `null`, so readers
wait and do not go on with the last value. The script does the same with a time
it cannot read.

A value that mitstack itself refuses goes the same way. The sender logs the
reason, states `null` at once, and tries the value again when it changes and
with each complete list. So a refusal that stays is logged about once an hour.

Facts go after the states, so those that do not fit the 1 MiB of a request go
in the next one. Nothing goes out before your program has handed over its first
list of states, which may be empty.

#### Stating a list thing by thing

A cluster states its labelled objects per subscription, its applied objects per
Argo CD Application, and its pods, storage claims and databases per namespace.
Beside those facts it states an index, a `contract.FactIndex` that names each
thing with an entry:

```go
sender.ReportFacts([]contract.Fact{
	{Name: contract.FactDatabases, Value: json.RawMessage(`{"names":["app-alpha","app-beta"],"complete":true}`), At: readAt},
	{Name: contract.DatabasesFact("app-alpha"), Value: alpha, At: readAt},
	{Name: contract.DatabasesFact("app-beta"), Value: beta, At: readAt},
})
```

| What happened | What you hand over |
|---|---|
| A thing lost its last entry | The index without its name, and no fact of its own any more. Its name comes free for another thing |
| You read every entry of the list | `"complete": true` |
| You read only some object kinds whole | `"complete": false`, and those kinds in `kinds` |
| You could not read the list | `null` for the index and for each of its things you stated before |
| The list holds nothing | `"names": []`. An index without `names` counts as unreadable |

Put the index ahead of its things. The two may arrive in different requests, and
a reader then waits for the thing's own fact.

#### How many facts one machine can state

mitstack keeps this much of each sender:

| Limit | How much |
|---|---|
| Names | 10,000. An app on a cluster with a namespace, an Argo CD Application and a database takes about seven |
| All values together | 64 MiB |

The sender counts along your list. It leaves out each fact that would pass a
limit, and logs how many and the first of them, once for as long as that stays
the same:

```text
state-sender: facts left out, since mitstack keeps 10000 names and 67108864 bytes of values of one sender: 12, from pods/shop on
```

Put the indexes and what a reader needs most first, in the same order each
round. The reader of a name left out waits, since the fact was never stated or
is too old. It never takes the thing for gone, because the index still names
it.

mitstack can still drop a fact, such as one left from a list you stated before.
Its answer says how many, and the sender logs that once until an answer drops
none:

```text
state-sender: mitstack dropped facts of this sender to hold its limits: 3
```

#### How a reader knows that an unchanged fact still holds

A sign of life says it in `factsHoldAt`, the time of the newest round that
mitstack holds in full. The time is that of the oldest reading in the round. A
reader then gets the same value with this later time, in `holdsAt`.

The sender leaves `factsHoldAt` out whenever a value may not have been read
again, or mitstack may hold another one:

| What happened | When the sender says it again |
|---|---|
| Your program handed over no new round, as when a reading hangs | After the next round |
| mitstack refused a fact | Once mitstack has taken that fact's newest value |
| A request got no answer, or an error | Once mitstack has taken a complete list with every fact |
| You left out a name you stated before | After the next complete list, which goes out within five minutes for this |
| A fact's time lies ahead of the machine's clock, as after the clock was set back | After a round whose times the clock has reached |
| The states were never taken as one complete list, since they do not fit one request or an entry was left out | After the next complete list |

One such fact holds the time back for all of them. For the last two rows and a
refused fact the sender logs why, once, and once more when mitstack is told
again:

```text
state-sender: mitstack is not told that the facts still hold, since it refused the fact pods/shop
state-sender: mitstack is told again that the facts still hold
```

The age of a reading is the greater one of the machine's two clocks. So a pause
of the machine makes its readings older, and a wall clock that is set back does
not make them younger.

When mitstack refuses the time itself, the sender logs why once and states the
newest time again on the next request. mitstack refuses it when the time would
count for no fact, for example while it holds no complete list of this sender.
A clock that was set back can be the reason too. mitstack then goes on with the
time it took last, and takes a newer one once the clock has passed that point.

### Stating the key set

mitstack checks each request against your sender's public keys, its key set.
A sender that sends node reports states it there. One that sends none hands it
over with `sender.ReportKeySet(keySet)`, or in the script's `keySet` member.
The sender states it when it changes and with each complete list.

mitstack takes a sender's first key set as it comes. It takes a changed one
only with a proof signed by a key it already holds. Without that, somebody with
a stolen report token could put their own keys in place of yours. How you give
the proof depends on your program:

| Your program | What you give |
|---|---|
| Go with its own key | `Config.ProveKeySet`, which calls `reportproof.SignKeySet` with the old key |
| Go on a Kubernetes cluster | `Config.ProveKeySet`, which asks the cluster for a token while it still signs with the old key. The token's audiences are mitstack's origin and what `reportproof.KeySetAudience(keySet)` returns |
| The script | `--old-key-file` and `--old-kid`, which name the key used until now. Delete the old key's file once mitstack holds the new set, and the script goes on without it |

The sender asks for the proof on each request that states the new set, until
mitstack takes it. When there is no proof, the states and facts still go out.

### When the sender sends

| Moment | What goes out |
|---|---|
| The first list after a start | One complete list, which tells mitstack these are all the resources you watch. Every fact and the key set go along |
| A state, its reason or its `JudgedAgainst` changes | The change at once, together with every other change still waiting, at most one request every two seconds |
| The value of a fact or the key set changes | The same |
| Five minutes without a request | The sign of life, a request without states or facts, which says until when the facts hold. Only a state or a key set mitstack refused before goes along again. Each request promises the next within 12 minutes |
| A fact name you stated before is missing from the newest round | A complete list with every fact, in place of the next sign of life |
| An hour since the last complete list | A complete list, with every fact and the key set |
| mitstack did not take a request | A complete list of the states of that moment, with every fact and the key set, after a wait |

The wait starts at 30 seconds and doubles to at most five minutes. A random
part takes up to a fifth off, so many senders do not come back at once. When
mitstack asks for a longer wait with `Retry-After`, the sender waits that long,
up to an hour, plus a random part of up to a fifth.

Stop the sender when your program can no longer read the states, by ending its
context or closing the script's input. Otherwise its signs of life keep telling
mitstack that the last states still hold. Leave a resource out of the list only
when you no longer watch it. Report one that should exist and does not as
`down`.

### What the sender does with a state mitstack would refuse

mitstack refuses some messages, so the sender corrects them first. It logs each
correction except the two that only tidy a reason:

| What you hand over | What mitstack gets |
|---|---|
| A reason over 256 characters | Its first 255 characters and `…` |
| A line break or another control character in a reason | A space |
| `degraded`, `down` or `changing` without a reason | The reason `no reason was given` |
| A `JudgedAgainst` over 256 characters or with a control character | The state without it |
| An unknown state, or a name that is empty, over 200 characters or holds a control character | Nothing for that entry |
| The same resource twice | The last of the two |

While the sender leaves an entry out, it marks no list complete, so mitstack
does not take that resource for one you no longer watch.

mitstack can still refuse one message, for example of a subscription that is not
bound to the sender yet. The others count as usual. The sender logs the refused
one with mitstack's reason and sends it again with each sign of life, until
mitstack takes it. While changing facts leave no quiet for a sign of life, it
goes along with one of their requests every five minutes.

One request holds at most 1 MiB and 10,000 messages. A complete list that does
not fit goes out in several requests, none of them marked complete, because
mitstack takes a complete list as everything you watch. So mitstack never drops
a resource that was only in the next part. The sender logs this once.

### What the sender logs

Every line starts with `state-sender: `. No line holds the report token, a
signature or the body of a request. A request mitstack does not take gives one
line with the status and the next wait:

```text
state-sender: mitstack answered 403, so all states go again in 27 seconds
```

A firewall before mitstack that refuses the machine's address gives this line
too, and the sender keeps trying at its normal waits. A fault in one state that
stays the same is logged once. At most 20 such lines come at one time, then one
that counts the rest, and the next list or answer logs 20 of those.

A fact or a key set mitstack refuses gives one line with mitstack's reason. A
refused fact goes again with the next complete list or once its value changes,
and a refused key set after five minutes:

```text
state-sender: mitstack refused the fact agent (the value is not valid UTF-8)
state-sender: mitstack refused the key set (it carries no jwksProof)
```

A sender that ends too early for its last states says so, and names facts or a
key set in place of the states when only those are left:

```text
state-sender: the sender ends with states mitstack did not take
```

### How the sender keeps its times in order

mitstack keeps the message with the newest time, so a sender's times only go
forward. When the machine's clock is set back, the sender counts on from its
newest time in steps of one microsecond until the clock has caught up. The time
file keeps that newest time over a restart, so give each sender a file of its
own on a disk that stays.

A request mitstack refused with a 4xx stored nothing, so its time does not
count. That matters when a clock ran far ahead and was then corrected: the
sender goes back to the newest time mitstack accepted. mitstack takes no request
from a clock that is more than a minute off, so keep the machine's clock
synchronised.

## Copying a tool out of an image by digest

This section is for the author of a block whose machines or workflows need a
tool while they run, such as age on a Docker host, k3s on a cluster node or a
scanner in a build. A tool fetched from a GitHub release page fails whenever
GitHub's release downloads do. A block therefore copies each tool out of a
container image named by digest, which fixes its bytes and comes from a
registry, and the kit's [runtime-download check](block-checks.md#where-ci-runs-it)
fails a block that still names a release download.

`helpers/tools` gives you three things:

1. `tools.CopyScript`, the script `copy-tool.sh`, which your block writes onto
   the machine or into the workflow that needs the tool.
2. `tools.Image`, the kit's tools image, `ghcr.io/mitstack-eu/block-kit-tools`
   named by tag and digest, which each kit release publishes and pins.
3. A `tools.File` for each file that image holds, naming its path in the image
   and the sha256 the file must have.

### What the tools image holds

The tools image holds each tool a block reads while it runs whose publisher
ships no image of its own. `helpers/tools/Dockerfile` fetches each one once,
when the image is built, and checks it against `helpers/tools/tools.sha256`.
An image is a stack of layers, one archive for each Dockerfile line that adds
files. Each tool sits in a layer of its own, so a machine reading the image
over the registry's HTTP API downloads only the layer it needs.

`copy-tool.sh` picks that layer by matching the path it copies against the
folder each Dockerfile `COPY` line names as its destination. So every layer is
copied into a folder of its own and none into the root folder `/`, which
matches every path and would be read before the right layer. The sign-in
companion, the program a Docker host runs from this image as its non-root user
65532, keeps its key in an empty `/data` folder. That folder has a layer of its
own, which makes user 65532 its owner, rather than a copy into `/` beside the
companion.

| Go name | Path in the image | What it is |
|---|---|---|
| `tools.Age`, `tools.AgeKeygen` | `/age/age`, `/age/age-keygen` | age v1.3.2, the encryption tool a Docker host seals its backups with |
| `tools.NSAFramework`, `tools.NSAConfigInputs` | `/kubescape/nsa`, `/kubescape/default_config_inputs` | The NSA hardening framework kubescape checks a cluster against, and its default inputs, from kubescape's rule library regolibrary v2.0.38 |
| `tools.K3sInstaller` | `/k3s/install.sh` | The k3s installer at k3s-io/k3s commit `2d0f82fa2f933cd227fe38e1482558ce4769f464` |
| `tools.KubeBenchConfig` | `/kube-bench/cfg/config.yaml` and `/kube-bench/cfg/k3s-cis-1.11/` with `config.yaml`, `master.yaml`, `etcd.yaml`, `controlplane.yaml`, `node.yaml` and `policies.yaml` | kube-bench's config at commit `e278a5915a982f2756026de6e2f9ca77077ef9f9`, since its releases stop at k3s-cis-1.9 |
| `tools.CopyScriptPath` | `/copy-tool/copy-tool.sh` | The helper itself, for an image build to copy with `COPY --from` |
| `tools.Probe`, at `tools.ProbePath` | `/mitstack-probe/mitstack-probe` | The health probe an app's container runs from a copy on its host, as [Checking an app's answer from inside its container](#checking-an-apps-answer-from-inside-its-container) says, built from `cmd/mitstack-probe` and checked against its pin |
| `tools.Cert`, at `tools.CertPath` | `/mitstack-cert/mitstack-cert` | The program a Docker host keeps its own certificate authority with, as [Reaching an app over TLS on the host's own network](#reaching-an-app-over-tls-on-the-hosts-own-network) says, built from `cmd/mitstack-cert` and checked against its pin |

A tool whose publisher ships an image comes from that image instead, named by
digest, such as k3s from `registry.rancher.com/rancher/k3s-upgrade` at
`/opt/k3s`, kubescape from `quay.io/kubescape/kubescape-cli` at
`/usr/bin/kubescape`, and kube-bench from `public.ecr.aws/aquasecurity/kube-bench` at
`/usr/local/bin/kube-bench`.
gitleaks, Trivy and golangci-lint ship images too. Describe such a file with a
`tools.File` of your own, giving its image, path and sha256.

### Running copy-tool.sh

The script takes four arguments:

```sh
copy-tool.sh <registry>/<repository>[:<tag>]@sha256:<digest> <path in the image> <sha256> <destination>
```

`File.Args(dest)` returns them for a file, so a block that copies age to its
host's state directory runs this, with `tools.Age.Args` giving everything
after the script's name:

```sh
bash copy-tool.sh ghcr.io/mitstack-eu/block-kit-tools:<tag>@sha256:<digest> /age/age \
  eb7dd1b518f0a307c99cd97782623c5321da049154b04acd2d98d21aa7bc9b2c /var/lib/mitstack-agent/age
```

The script picks one of two ways to read the image:

1. Where Docker runs, such as on a Docker host or a GitHub runner, it creates a
   container from the image, copies the file out and removes the container.
2. Elsewhere, such as on a k3s node before k3s is installed, it reads the
   image's manifest, the linux/amd64 entry of a multi-arch index, its config
   and the one layer holding the file over the registry's HTTP API. It asks
   for an anonymous pull token when the registry answers 401, and it checks
   the digest of everything it reads.

Either way it checks the file's sha256 against the one it was given, and it writes the
destination only once that matches. Any failure exits 1 and names the image
and the read that failed, such as
`copy-tool: ghcr.io/...@sha256:...: layer sha256:...: the registry answered HTTP 504`,
and a digest that differs is named beside the one asked for. The HTTP route
needs only bash, curl, Python 3, tar and coreutils, which a fresh Ubuntu 24.04
cloud image and GitHub's ubuntu-24.04 runner both hold. Compressed with
`gzip -9` and base64-encoded, the script stays under 4,000 bytes, so it fits
in a k3s node's user data, and a test in `helpers/tools` fails above that.

### Testing a block that copies a tool

`helpers/tools/toolstest` is a fake registry for your block's own tests. It
serves the images a test pushes over the registry's HTTP API, in plain HTTP,
behind the same anonymous token challenge ghcr.io answers with. Setting
`COPY_TOOL_REGISTRY_URL` to its address makes `copy-tool.sh` read every image
from it over the HTTP API, even where Docker runs:

```go
reg := toolstest.New(t)
img := reg.Push(t, "mitstack-eu/block-kit-tools", toolstest.File{Path: "/age/age", Body: "age binary"})
script, dest := filepath.Join(t.TempDir(), "copy-tool.sh"), filepath.Join(t.TempDir(), "age")
if err := os.WriteFile(script, []byte(tools.CopyScript), 0o755); err != nil {
	t.Fatal(err)
}
sum := sha256.Sum256([]byte("age binary"))
cmd := exec.Command("bash", script, img.Ref, "/age/age", hex.EncodeToString(sum[:]), dest)
cmd.Env = append(os.Environ(), reg.Env())
```

`reg.Reads()` lists each digest the script read. `reg.Fail(digest, status)`
answers a read with an error status, `reg.Swap(digest, body)` serves other
bytes under a digest, and `reg.RefuseTokens(status)` refuses the pull token as
a private package does, so a test can prove what your block does when a copy
fails.

## The continuity hooks

A block that keeps data declares it under `spec.continuity` and serves the
`snapshot` and `restore` operations, as [The state a block keeps](manifest.md#the-state-a-block-keeps)
and [Snapshotting and restoring state](handler.md#snapshotting-and-restoring-state)
explain. `helpers/continuity` holds the part every such block would write the
same way. This section is for a block writer who keeps a volume or an OpenBao
store. A hook is the code that takes one snapshot or restores it, and a
handover is the string a snapshot publishes for the restore to read.

A `continuity.Hook` joins three parts. A `State` knows how to read one kind of
data out and back in, and the two ready-made ones below are the ones to use.
`Links` hands out the presigned upload and download links, each an address
that carries its own signature and so needs no storage key. `Keys`, a
`continuity.Keys`, hands out the age keys: a public key the snapshot is
encrypted to, and the restore key, the private half that decrypts it. The
kit's own `Keys` is `continuity.OwnSecretKeys`, which
[Where the age keys are kept](#where-the-age-keys-are-kept) describes. The
`Hook` itself does the rest:

```go
hook := continuity.Hook{
	Links: continuity.LeasedLinks{ // asks the platform for each link
		Platform: lease.Platform{BaseURL: "https://api.mitstack.dev", Token: reportToken},
		Resource: "scaleway.snapshot-bucket",
	},
	Keys:  keys, // a continuity.Keys holding the unit's age keys
	State: continuity.Volume{Dir: "/var/lib/app"},
}

handover, err := hook.Snapshot(ctx, "app-data")

// Later, on the server that replaced the first:
err = hook.Restore(ctx, "app-data", handover)
```

`app-data` is the unit, the name of the manifest's `spec.continuity` entry.
`hook.Snapshot` returns the handover string, and `hook.Restore` takes the same
string back, which the restore request carries. A block with several units
picks the `State` by unit, since each unit keeps its own data.

### Where a hook runs

A hook runs in the process that calls it, and that process needs three things
within reach: the data, the unit's age keys and the links. The data is the
directory of a `Volume` or the address of an OpenBao store.
`continuity.LeasedLinks` gets the links from the platform with a node's report
token, as [Asking the platform for a lease](#asking-the-platform-for-a-lease)
explains. A hook built on it therefore runs in a program on the node, where
the data is. The snapshot is then encrypted before it leaves the node, as
[ADR 0125](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0125-a-confirmed-upgrade-replaces-a-stateful-server-through-a-recorded-handover-with-keys-from-a-per-subscription-escrow-and-two-drills-that-keep-it-working.md)
asks. An operator holds no report token, so a hook that an operator's
`Snapshot` calls in its own process cannot use `LeasedLinks`.

The kit ships the hook, the two states, `LeasedLinks` and the key helpers
below. It ships no program for the node, and it leaves two steps to your
block:

1. Your operator's `Snapshot` and `Restore`, which
   [Snapshotting and restoring state](handler.md#snapshotting-and-restoring-state)
   describes, start the program on the node and return its answer. The
   handover your `Snapshot` answers is the string that program's
   `hook.Snapshot` returned.
2. The unit's age keys reach the node. The platform hands a block's own
   secrets to its operator alone, so a key kept there is not on the node until
   your block puts it there.

The kit holds no helper for either step, and no decision record sets how a
block takes them.

### How a hook gets its links

`Links` is the one interface a hook needs from outside its own process. It
hands the hook a presigned link for one upload and one for each download:

```go
type Links interface {
	Upload(ctx context.Context, unit string) (Link, error)
	Download(ctx context.Context, unit, ref string) (Link, error)
}

type Link struct {
	URL string
	Ref string
}
```

`Upload` answers the link to upload to and, in `Ref`, the name of the object
that link writes. The handover carries that `Ref`, and `Download` receives it
back and answers a link to read the same object. `URL` is a complete address:
the hook sends one `PUT` with the ciphertext to an upload link and one `GET`
to a download link, and adds nothing to either.

`continuity.LeasedLinks` is the kit's own `Links`. `Platform` is the address
and the report token it asks with, and `Resource` is the reference your
manifest uses for the snapshot store your block requires or provides. Each
`Upload` and each `Download` is one lease. A snapshot asks for its upload link
once it has read the data out and encrypted it. It then asks for one download
link, to read the stored copy back and check it, as
[What a snapshot and a restore do](#what-a-snapshot-and-a-restore-do)
describes. A restore asks for one download link. `LeasedLinks` keeps no link between calls,
so a snapshot that follows a refused upload asks for a new link. When the
lease route refuses, the snapshot or the restore fails with the error
[Asking the platform for a lease](#asking-the-platform-for-a-lease) lists,
and the snapshot publishes no handover.

The want and the credential of a snapshot link are defined once, in
`helpers/continuity`, for the hook and for the block that provides the store.
`LeasedLinks` sends a `continuity.LinkWant`, as in these two requests:

```json
{"resource": "scaleway.snapshot-bucket", "want": {"use": "upload", "unit": "app-data"}}
```

```json
{"resource": "scaleway.snapshot-bucket", "want": {"use": "download", "unit": "app-data", "ref": "sub_a1b2c3d4e5/app-data/0001"}}
```

The block that provides the store mints the links in its `Lease`, which
[Leasing a short-lived credential](handler.md#leasing-a-short-lived-credential)
describes. It reads the want with `continuity.ParseLinkWant(l.Want)`, which
refuses a want no hook sends, and answers a `continuity.Link` as the lease's
credential:

```go
func (b *block) Lease(ctx context.Context, d contract.Desired, l contract.LeaseRequest) (contract.Lease, error) {
	want, err := continuity.ParseLinkWant(l.Want)
	if err != nil {
		return contract.Lease{}, err
	}
	link, expiresAt, err := b.sign(ctx, d, l.Caller.SubscriptionID, want) // yours
	if err != nil {
		return contract.Lease{}, err
	}
	credential, err := json.Marshal(link)
	return contract.Lease{Credential: credential, ExpiresAt: expiresAt}, err
}
```

That credential reads `{"url": "https://...", "ref": "sub_a1b2c3d4e5/app-data/0001"}`
for an upload link, and holds `url` alone for a download link. The provider
names the object of each upload itself: a new one for every ask, so a snapshot
never overwrites an earlier one, under the caller's subscription id from
`l.Caller`. It signs a download only for a `ref` under that same id, since the
platform fills `l.Caller` from its own records and the caller writes `want`.

### What a snapshot and a restore do

`hook.Snapshot` runs these steps in order, and fails at the first that does not
hold:

1. It reads the unit's data out of the `State` and encrypts it with age, using
   only the public key, into a temporary file that holds ciphertext alone. It
   refuses a `State` that exports nothing, before anything is uploaded.
2. It asks `Links` for the upload link only now, so a long export cannot
   outlive the link, and uploads the file with a `Content-Length`, since a
   presigned upload refuses a chunked body.
3. It downloads the stored object through a download link, decrypts it with
   the restore key and gives it to `State.Verify`, which restores it into a
   scratch copy, checks the copy and discards it.
4. Only after the check passes does it return the handover, a JSON string
   holding the object's reference, the ciphertext's SHA-256 and size, and the
   time of the snapshot.

`hook.Restore` parses the handover, downloads the object, refuses one whose
digest or size differs, decrypts it and gives the bytes to `State.Import`. A
hook holds no storage key, so the bucket's credentials never reach it. The
links come from the `Links` you pass, and an error from the hook never carries
a link or its query string, since the signature in a link is a credential. No
plain text of the data goes to the bucket: the upload sees ciphertext, and the
restore key stays outside the bucket. The scratch check does handle plain
data, in a scratch directory for a `Volume` and in the `Scratch` store for
OpenBao.

| State | What it keeps | How `Verify` checks it |
|---|---|---|
| `continuity.Volume{Dir}` | The directories and regular files under a directory, each with its mode and owner, as a tar archive that ends with each file's path and SHA-256 | Extracts the archive into a scratch directory, refusing a path that leaves it, rehashes every file, and gives each entry its mode and owner back |
| `continuity.OpenBao{Live, Scratch, Restart, Discard}` | An OpenBao store, through its raft snapshot routes | Force-restores the snapshot into the `Scratch` instance, requires its health route to read initialised, and calls `Discard` |

`Volume` refuses a `Dir` that is not a directory itself, such as a link to the
volume, since a walk of a link visits nothing. A restore gives each entry its
recorded owner back, which needs a process allowed to do so, such as one that
runs as root. A process that is not allowed fails the scratch check, so the
snapshot publishes no handover it could not restore. Two limits are yours to
handle. The snapshot records the entries under `Dir` and not `Dir` itself, so
a restore creates a missing `Dir` with mode 0755 and the restoring process as
its owner. Create `Dir` with the mode and owner it needs before your `Restore`
calls the hook. `Volume` also copies the files one by one while nothing stops
other writers, so your `Snapshot` stops what writes to the directory before it
calls the hook.

`Live` and `Scratch` are each a `continuity.Endpoint{Addr, Token, Client}`:
the address of an OpenBao server, a token allowed to read and restore its
snapshot, and an optional HTTP client. `Live` is the store the block keeps,
which on a restore is the store of the new server. `Scratch` is a second
OpenBao server your block provides only for the check. `Restart` and `Discard`
are each a `func(ctx context.Context) error` you supply. `Restart` restarts
every member of `Live` and returns once they are back, since nothing checks
the store after it. `Discard` removes what the check put into `Scratch`, such
as by deleting that server. With no `Client`, an endpoint follows no redirect,
so the token reaches no other host.

```go
State: continuity.OpenBao{
	Live:    continuity.Endpoint{Addr: liveAddr, Token: liveToken},
	Scratch: continuity.Endpoint{Addr: scratchAddr, Token: scratchToken},
	Restart: b.restartStore,   // yours
	Discard: b.deleteScratch,  // yours
},
```

`OpenBao.Verify` calls `Discard` whatever the check found, and refuses to
restore into a `Scratch` that has none, because the scratch copy holds every
secret of the live store. The check itself proves two things: the scratch
instance accepted the snapshot, and it still reports itself initialised. It
does not prove that the restored data unseals, which is OpenBao's step of
decrypting its storage with its seal key. `OpenBao.Import` calls `Restart`
after the force restore, since
[ADR 0125](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0125-a-confirmed-upgrade-replaces-a-stateful-server-through-a-recorded-handover-with-keys-from-a-per-subscription-escrow-and-two-drills-that-keep-it-working.md)
has a restored store unseal once every member restarts.

### Where the age keys are kept

`continuity.OwnSecretKeys` keeps each unit's key in the block's own secrets,
which [What the answer carries](handler.md#what-the-answer-carries) describes,
so the restore key never sits in the bucket. A hook on a node reads them only
once your block has brought them there, the second step under
[Where a hook runs](#where-a-hook-runs). `continuity.MintKeys` returns an
age identity for each unit that holds none yet, under the name
`continuity.KeyName(unit)`, and never replaces a held one. A block returns
them from its `EnsureResourcesOwning`, which runs on a subscribe and on an
upgrade, so the key exists before the first snapshot reads it. `MintKeys`
returns only the keys it minted, which is what the answer needs. The unit
named here is the one `Snapshot` and `Restore` are called with. A subscription
that has run neither a subscribe nor an upgrade since the block gained the
hooks holds no key, and a snapshot of it fails naming the own secret that is
missing. A replacement takes its snapshot before its own upgrade, so such a
subscription needs an ordinary upgrade first, which mints the key:

```go
func (b *block) EnsureResourcesOwning(ctx context.Context, d contract.Desired) ([]contract.CreatedResource, map[string]string, error) {
	keys, err := continuity.MintKeys(d.OwnSecrets, "app-data")
	if err != nil {
		return nil, nil, err
	}
	created, err := b.ensure(ctx, d) // your own ensure
	return created, keys, err
}
```

`helpers/age` is the encryption underneath. It writes and reads the age v1
format with an X25519 recipient, so the public `age` tool opens a snapshot with
the restore key. It seals with the ChaCha20-Poly1305 of `golang.org/x/crypto`,
the Go team's own cryptography module, and a test reads
files made by the reference age implementation.

## Removing a member of a redundant set

This section is for the author of a block whose step removes or replaces one
member of a redundant set. A redundant set is a group of members that serve
the same thing, so the cluster keeps working while one of them is gone:
gateways, control-plane nodes with their etcd members, OpenBao members,
database instances or workers. etcd is the database a Kubernetes control plane
keeps the cluster's state in, and OpenBao is a store of secrets; each runs as a
few members that agree by majority. A replacement that runs while a second member
is down can take the set below its quorum, the number of members it needs to
keep serving. `helpers/redundancy` holds the one guard every such step calls
first, so no block writes its own check.

The guard judges only readings taken since the step began. A member that no
read has seen counts as not serving, and so does a member whose latest reading
is older than the step. An old reading proves only that the member served
then, and a removal must rest on what serves now.

### Calling the guard

Build a `redundancy.Set` from the readings your block already observes, then
call `AllowRemoval` with the member to remove and the time the step began.
Return its error as it stands:

```go
set := redundancy.Set{
	Name: "etcd members",
	Members: []redundancy.Member{
		{Name: "cp-1", Reading: &redundancy.Reading{At: reportTime, Serving: true}},
		{Name: "cp-2", Reading: &redundancy.Reading{At: reportTime, Serving: false}},
		{Name: "cp-3", Reading: &redundancy.Reading{At: reportTime, Serving: true}},
	},
	Minimum: redundancy.Majority(),
}
if err := set.AllowRemoval("cp-3", stepStart); err != nil {
	return err
}
```

A `Reading` holds when the member was read and whether it served. Take `At`
from the source you read. For a node report, take the time the node began
its read, the body's `madeAt`. When the body carries none, take the time the
platform received the report, `observe.NodeReport.ReceivedAt`.
[Observing a resource the platform cannot reach](observe.md#observing-a-resource-the-platform-cannot-reach)
describes both fields, and `NodeReported.ObserveResource` in `observe/node_reported.go` picks
between them the same way. For a provider read, take the time your block ran
it. The guard trusts `At` as you
give it, so take it from the source and never from your own clock after the
fact. A member nothing has read gets a nil
`Reading`. `stepStart` is the moment your step began, such as the start of the
`upgrade` call, so a reading from an earlier call never counts.

### The minimum each set keeps

`Set.Minimum` is the number of members that must still serve once the member
goes. Its size comes from the whole set, the member being removed included,
while only the other members' readings count toward it. A `Minimum` left unset is an error, so no set falls back to keeping
none.

| Set | Minimum | Members that must still serve |
|---|---|---|
| etcd members, OpenBao members | `redundancy.Majority()` | More than half the set: 2 of 3, 3 of 4, or 3 of 5 |
| Gateways, database instances, workers | `redundancy.AllButOne()` | Every member but the one removed, and at least one |
| A set of one member with no redundancy | `redundancy.NoRedundancy()` | None, and only a set of one may declare it |

`AllButOne` keeps at least one member serving, so a set of one refuses its
own replacement. A block whose single gateway may go while its replacement
comes up declares `NoRedundancy` for that set.

### What a refusal says

A removal that would leave fewer serving members than the minimum returns a
`*handler.Refused` of class `redundancy-below-minimum`, the
`redundancy.ClassBelowMinimum` constant. Its detail names the member being
removed, the minimum and every other member with its reading:

```text
refused:redundancy-below-minimum: removing "cp-3" from the etcd members would leave 1 serving, below their minimum of 2 (a majority of 3), judged by readings since 2026-11-08T09:00:00Z: "cp-1" read serving at 2026-11-08T09:01:00Z; "cp-2" read not serving at 2026-11-08T09:01:00Z
```

A call the guard cannot judge returns a plain error, since the mistake is the
block's own. That covers a set with no minimum, a zero `stepStart`, a member
the set does not hold, a name listed twice, and `NoRedundancy` on a set of
more than one. `ExampleSet_AllowRemoval` in
`helpers/redundancy/redundancy_test.go` runs the call above.

## Getting AWS credentials from the request

A request for an org with a connected AWS account carries a cloud identity:
the role to assume and a short-lived web-identity token.
`capabilities/aws/cloudid` turns it into temporary AWS credentials, with no
stored key. `cloudid.Resolve(ctx, id)` assumes the role through the `aws`
CLI, so the operator's image needs it, and passes the token by file so it
never reaches a command line. On a copy behind the egress guard it runs the
CLI with the environment `egressforward.ChildEnv` builds, as
[Starting a program behind the guard](#starting-a-program-behind-the-guard)
describes. `cloudid.Env(creds)` returns an environment for
a subprocess, and a `cloudid.Refresher` holds the credentials across calls,
failing closed as `credrefresh` does. `Identity.Region` is required, because a
default region that shifts would strand what already runs in the real one.

## Pointing an app's hostname at its host

An app's hostname, such as `shop.apps.mitstack.dev`, lives in mitstack's own
apps zone in Route 53, in the platform's AWS account rather than the org's.
`capabilities/aws/apphostname` writes it with the operator's own credentials
through the `aws` CLI, so the operator's image needs the CLI and the operator
runs where the platform's instance role may change records in that zone.

Beside the A record it writes a TXT record, `mitstack-subscription=<id>`,
naming the one subscription that holds the hostname, so a second subscription
for the same name is refused rather than moving the first app's visitors.

1. `apphostname.ZoneID(domain)` reads `MITSTACK_APPS_ZONE` and
   `MITSTACK_APPS_ZONE_ID`. It refuses with `apps-zone-unset` when either is
   empty, and with `apps-zone-mismatch` when the zone is not `domain`, the zone
   your block's hostnames live in, such as `apps.mitstack.dev`.
2. `apphostname.NewRecord(zoneID, name, addresses...)` is the record you want.
   `zoneID` is what step 1 returns, `name` is the full hostname, such as
   `shop.apps.mitstack.dev`, and each address is a string.
3. `apphostname.ReadClaim(ctx, w, rec, subscriptionID)` returns a claim and an
   error, and reads the hostname before your block writes anything else. It
   refuses with `hostname-taken` when another subscription holds the name, or when an A record that names
   no subscription points somewhere else, and with `no-address` when the
   record has no address.
4. `claim.Apply(ctx)` writes the changes in one batch once your block's own
   writes have landed. A batch Route 53 rejects because a racing call changed
   the records is read again, and passes when the records are now this
   subscription's.
5. `apphostname.Release(ctx, w, rec, subscriptionID)`, called from your block's
   `Delete`, deletes only what the subscription holds, and counts records
   already gone as deleted.
6. `apphostname.Observe(ctx, w, rec, subscriptionID)`, called from the
   `ObserveResource` of the hostname's `Observer`, answers present while the
   A record holds the record's addresses and the TXT names this subscription or
   none, with the `appHostname`, `address` and `appUrl` outputs that a
   `mitstack.app-hostname` resource declares. It answers absent when the hostname has no
   record, points elsewhere or is held by another subscription.

In these steps `w` is `apphostname.Route53{}` in the operator, `rec` is the
record from step 2, and `claim` is what step 3 returns.

Record the resource's identity from your `EnsureResources`, the method and the
`Observer` interface that
[Serving lifecycle calls](handler.md#what-the-handler-calls-for-each-call)
shows. Return a `contract.CreatedResource` for the hostname with its `Identity`
set to `apphostname.Identity(rec)`. The platform stores it and sends it back as
the `Identity` of the `contract.ResourceRef` your observer receives, and
`apphostname.FromIdentity` reads the record from it.

Your observer can call `apphostname.ObserveRecorded(ctx, w, ref.Identity,
subscriptionID)` in place of `Observe`. It reads as `Observe` does when the
identity names a record, and answers absent with no read when it names none. A
new app has no identity yet, so its dry run, the check the platform makes before
it creates anything, spends no time on Route 53. That dry run also says nothing
about a taken hostname, which `ReadClaim` refuses at subscribe. If your block
must refuse a taken hostname on validate, call `Observe`, because only a read
can see another subscription's record.

Your tests pass an `apphostnametest.Zone` as `w` in place of Route 53. It
applies a batch whole or not at all, as Route 53 does. Its
`HeldBy(subscriptionID)` names what a subscription left in the zone, and its
`Lookups()` counts the reads it answered.

## Calling the GitHub API

`capabilities/github/ghapi` is a GitHub REST client whose host the operator
decides. `ghapi.Base(endpoint, extraHosts...)` resolves the API host a request
supplies against an allowlist of `api.github.com` and the hosts you add, and
refuses a private, loopback, bare-IP or metadata host even when you listed it.
`ghapi.BaseFromEnv(endpoint)` adds the hosts in `MITSTACK_GITHUB_API_HOSTS`.
`ghapi.NewClient(base.String(), token, httpClient)` then creates repositories,
commits files and sets Actions variables and secrets, each idempotently.

A block that works on the org's own GitHub connection needs none of those three
calls. `ghapi.Connector` makes the client from the request:

```go
var github = ghapi.Connector{Holds: ghapi.NewHolds(time.Now)}

client, err := github.Client(ctx, d)
```

`Client` refuses a request that carries no GitHub token with the class
`missing-github-access`, and one whose connection names a host the operator
does not trust with the class `untrusted-api-base`. The operator trusts
`api.github.com` and the hosts in `MITSTACK_GITHUB_API_HOSTS`. `Client` sends
nothing itself.
Keep one `Connector` for the whole process, so every request shares its
`Holds`, the record of the tokens GitHub has rate-limited. An observer built
with `landing.Observer` can use the same connector, because `github.Client`
fits its `Client` field. A test sets the connector's `NewClient` field to reach
its fake in place of GitHub.

`SetActionsSecrets(ctx, repo, secrets)` writes each secret in the map to the
repository's GitHub Actions, where `repo` is `owner/name`. The token needs
write access to the repository's secrets. The call reads the repository's
public key once and seals each value under it, so the value leaves your block
only in sealed form. Before the first write it refuses any set GitHub would
refuse part way: a name GitHub refuses, such as one starting `GITHUB_`, two
names that differ only in case, or a value over GitHub's 48 KB limit. Each
write replaces the secret's value. So when a set fails part way, its error
names the secrets already written, and running the set again with the current
values finishes it. No value reaches an error or a log line.

`DeleteActionsSecrets(ctx, repo, names...)` removes each named secret. GitHub
answers 404 alike for a missing secret and a missing repository. So on the
first 404 the call reads the repository's public key: when that read succeeds,
the secret counts as removed and a teardown can repeat. When the repository
answers 404 too, the call fails with `ghapi.ErrRepoNotFound`, which a block
that deleted the repository itself may count as done. The code is in
`capabilities/github/ghapi/secret.go`.

`ghapi.DeleteVariables(ctx, client, repo, names...)` removes Actions variables
in the same way, and lists the repository's variables on the first 404. It
removes a variable by its name, whoever made it. So pass only names your block
recorded as its own. The code is in `capabilities/github/ghapi/removal.go`.

```go
gh := ghapi.NewClient(base.String(), token, nil)
err := gh.SetActionsSecrets(ctx, "acme/widget-ci", map[string]string{
	"STORE_ACCESS_KEY": accessKeyID,
	"STORE_SECRET_KEY": secretAccessKey,
})
```

A request names the account the org's GitHub connection is installed on, and
the id of the mitstack GitHub App whose installation minted its token.
`ghapi.Owner(d)` and `ghapi.AppID(d)` read them from the `contract.Desired`
your block already holds, and answer `""` when the request carries none. Each
reads the connection's plain settings first, which a request carries in
`Instances["github"].Config`. It falls back to the connection's secrets in
`Secrets["github"]` only when the settings lack the value. Read both through
these two helpers and never from the request yourself, so your block keeps
working when the place a request carries them changes.

An empty owner means the org has no GitHub connection, so refuse the request
before you name a repository with it:

```go
owner := ghapi.Owner(d)
if owner == "" {
	return handler.Refuse("missing-github-access", "the request carries no GitHub owner; reconnect GitHub and retry")
}
repo := owner + "/" + d.Params["appName"]
```

Neither value is a credential. The kit's handler, which serves every request
your block receives, scrubs from each answer and each log line it writes every
value of four or more characters that a request's secrets hold. A message
naming such an owner therefore reads `[REDACTED]` in its place for as long as
the request carries the owner in `Secrets["github"]`.

`EnsureRepo(ctx, org, name, appID)` creates a private repository, or finds one,
and keeps a ruleset on its main branch. The ruleset refuses every update,
force-push and deletion of main, except those of the GitHub App that `appID`
names. Pass `ghapi.AppID(d)`, so the block's own commits still land. Each call
repairs the ruleset: it creates a missing one, puts back one whose rules,
branch or bypass list changed, and leaves a matching one alone. An empty
`appID` fails with `ghapi.ErrNoAppID` before any request. An org owner can
still delete the ruleset, and the next call restores it.

Two calls for one repository can run at the same moment, and both can find it
missing. When GitHub refuses to create the repository with a 422, the call
reads the repository again, and carries on if it is there now. If GitHub calls
the name taken but the repository still reads missing, the call fails with a
plain error, after which the engine sends the request again. It is not a
refusal, which the engine never sends again.

The ruleset works the same way. The call first looks for a ruleset of the kit's
name in GitHub's list, and creates one when there is none. When that create
fails, the call lists the rulesets again, and carries on with a ruleset of that
name that another call created. It lists up to four times, with waits of 1, 2
and 4 seconds between, and stops earlier when the next wait would pass the
call's deadline.

- If no list shows the ruleset, the call fails with GitHub's answer to the
  create. A create that GitHub refuses for good is therefore reported about
  seven seconds later.
- If a list fails, or the call ends during a wait, the call fails with that
  error. Its message names GitHub's answer to the create too.
- If GitHub turns the create away for a rate limit, the call returns that
  answer at once, without another list.

A block often creates a repository in one request, and marks it as its own in a
later one. When the block is stopped between the two, the repository stands
without a mark, and it looks like one a person made. A `ghapi.Creator` lets the
next subscribe recognise it and carry on. It takes your `Client` and the id of
the subscription it creates for.

`CreateRepo(ctx, org, name)` creates a private repository whose description
names the subscription. GitHub stores the description in the same request, so
there is no moment without it. When GitHub refuses the create and a repository
of that name then turns out to exist, the call returns a `handler.Waiting` with
GitHub's words in it, which has the engine send the subscribe again. Pass that
error on, because the next subscribe reads whose the repository is.

`CreateRepo` adds no ruleset. For one, call `EnsureRepo` as well, once you know
that the repository is your block's own.

`AsCreated(ctx, repo)` reads four things, and is true when all of them are still
as that create left them:

- The description names the subscription.
- No topic names another subscription.
- There is no second branch.
- The one branch holds no commit but the first one, which GitHub writes, signs
  and calls "Initial commit".

It reads nothing else, so a tag, an issue or a changed setting leaves it true. A
tag does so even when it holds commits that are on no branch.

It knows that first commit as github.com writes and signs it. A GitHub
Enterprise host may write it otherwise, and nobody has checked that. `AsCreated`
could then be false there for your own repository, and your block treats it as
it treats any other repository without a mark.

GitHub still answers under the old name of a repository that somebody renamed.
`AsCreated` returns `ErrRepoRenamed` then, for your own repository and for
anybody else's, so that your block does not make a second one under the old
name. The sample below shows what a subscribe answers then. Have a removal that
gets this error refuse too, since the repository still exists. Let it ask a
person to give the repository its old name back or to delete it.

Ask `AsCreated` first, and read
[whose the repository is](observe.md#telling-whose-a-github-repository-is)
after it. What `AsCreated` says matters only for a repository that nobody
marked:

```go
creator := ghapi.Creator{Client: client, SubscriptionID: d.SubscriptionID}
ours, err := creator.AsCreated(ctx, "acme/widget")
if errors.Is(err, ghapi.ErrRepoRenamed) {
	return handler.Refuse("repository-renamed", "%v; give it the name acme/widget again, or order under another name", err)
}
if errors.Is(err, ghapi.ErrRepoNotFound) {
	ours, err = true, creator.CreateRepo(ctx, "acme", "widget")
}
if err != nil {
	return err
}
marks, err := ghapi.ReadMarks(ctx, client, "acme/widget", observe.GitHubClaimOf(d), "seed: first files")
if err != nil {
	return err
}
switch marks.Ownership {
case observe.GitHubOwn, observe.GitHubShared, observe.GitHubTopicOnly:
	ours = true
case observe.GitHubUnmarked:
	// ours keeps what AsCreated said
default:
	ours = false
}
if !ours {
	return handler.Refuse("repository-not-ours", "acme/widget is not this subscription's repository")
}
// commit to main before any other commit or branch, with a message that opens
// with "seed: first files" and ends with the claim's trailers
// then add the claim's topics with ghapi.AddTopics
```

The first commit your block makes has to open with the subject you give
`ReadMarks`, and to carry
[the claim's trailers](observe.md#mark-what-you-write), the lines at the end of
the message that name the subscription. It also has to come before your block
makes a second branch. `AsCreated` turns false with that commit, and from then
on `ReadMarks` finds it and answers `GitHubOwn`. Another commit or a branch made
first would turn `AsCreated` false while no commit names the subscription yet,
and the next subscribe would then refuse your block's own repository.

The order of the two reads matters when two instances work on one subscription.
When the other instance commits between them, the marks read last show that
commit.

A removal may delete an unmarked repository for which `AsCreated` is true. To
keep such a repository, a person changes its description or commits to it. Taking
the subscription's topic off it is not enough, since `AsCreated` is true without
that topic too.

A block that reads a repository at one commit takes main's head with
`HeadCommit`, the commit's tree with `CommitTree`, and the path of every file
in that tree with `TreePaths`, which refuses a listing GitHub cut short because
the repository is too large for one answer. `TreeEntries` returns the same
listing, directories included, with each entry's mode, type and SHA, and with
the size of each file.
`ReadFileAt` then reads one file at that commit, and `CommitChanges` commits onto it, wrapping `ghapi.ErrNotFastForward` when main
has moved on since, or moves while GitHub handles the push. `CommitFiles` commits onto
main whatever it holds. After such a lost push it reads main again and lands on top,
and it gives up after three pushes. Both return any other refusal as an error.

A block that keeps a folder in a repository reads it with
`ReadFolder(ctx, repo, path)` and compares it with the files it wants there.
The comparison goes by each file's hash, so it makes no request per file. Every
path below starts inside the folder, except the one in `BlockedBy`, which
starts at the root of the repository. `ReadFolder` lists the whole repository,
so it fails on one too large for GitHub to list in one answer. It also fails on
a repository that has no commit yet.

| Of the `ghapi.Folder` | What it gives |
|---|---|
| `Head` | The commit that was read, empty when the repository has commits and no branch `main`. It is also empty for a deleted repository, or one the token cannot see. `landing.Propose` returns a failure for either of those two, and a wait for a repository that has no main yet |
| `BlockedBy` | A file, link or submodule that lies where the folder or one of its parents would |
| `Paths()` | Every file, link and submodule in the folder |
| `Holds(path)`, `Carries(path, content)` | Whether the folder holds the path, and whether a file there that is `Replaceable`, explained below, has that content |
| `Differing(files)` | The wanted files that the folder does not carry: it lacks the file, holds other content, or holds something that is not replaceable |
| `Beside(files)` | What the folder holds that `files` does not name |
| `InTheWay(files)` | The part of `Beside` that cannot stay when the wanted files land: a file where a wanted one needs a directory, and everything in a directory where a wanted file goes |
| `Replaceable(path)` | Whether it is a file that `landing.Propose` can compare. It is not one when it is a submodule, a link, or a file over `ghapi.MaxFile`, 1 MiB. GitHub answers a link to a file with the content of that file, so `Propose` can take the link for that file and leave it in place |
| `Read(ctx, path)` | The file's text at `Head`, and no text for a path that the folder lacks or that is not replaceable |

The kit does not say who owns a file in the folder. A person may have written
what `Beside` returns, and also a file at a wanted path, which `Differing`
returns like any other. A block decides that itself before it replaces or
removes one, since `landing.Propose` does not ask who wrote a file.

In this example, `gh` is the block's `*ghapi.Client`, `d` is the request it
answers, and `Name` names its pull request's branch. `files` holds what the
block wants under `ui`, and `ours` is the block's own rule for which files it
wrote. No wanted file is larger than `ghapi.MaxFile`, since the kit could not
read it back. The block refuses what it cannot replace and what is in its way,
leaves the other files of someone else alone, and hands the rest to
[`landing.Propose`](#keeping-files-on-main-through-a-pull-request):

```go
on, err := gh.ReadFolder(ctx, "acme/widget", "ui")
if err != nil {
	return ghapi.WaitOn(err, "acme/widget cannot be read")
}
if on.BlockedBy != "" {
	return handler.Refuse("folder-blocked", "%s lies where the folder ui goes; move it", on.BlockedBy)
}
p := landing.Proposal{Subscription: d.SubscriptionID, Repository: "acme/widget", Name: "ui", Title: "Update ui", Files: map[string]string{}}
for path, content := range on.Differing(files) {
	if on.Holds(path) && !(ours(path) && on.Replaceable(path)) {
		return handler.Refuse("file-blocked", "ui/%s is not a file this block can replace; move it", path)
	}
	p.Files["ui/"+path] = content
}
if inTheWay := on.InTheWay(files); len(inTheWay) > 0 {
	return handler.Refuse("file-blocked", "ui/%s is in the way of a file this block keeps; move it", inTheWay[0])
}
for _, path := range on.Beside(files) {
	if !ours(path) {
		continue
	}
	if !on.Replaceable(path) {
		return handler.Refuse("file-blocked", "ui/%s is not a file this block can remove; remove it", path)
	}
	p.Removes = append(p.Removes, "ui/"+path)
}
if len(p.Files)+len(p.Removes) == 0 {
	return nil
}
return landing.Propose(ctx, gh, p)
```

The example leaves these cases open:

- When nothing differs, it returns and leaves a pull request open that it opened
  for other files. Someone has to close that one.
- `Propose` reads main again. A file that someone else adds or changes on main
  between the two reads is not judged by the block's own rule, and the pull
  request can replace it. To wait instead, read what each path of `p` holds with
  `ReadFileAt`, and put that in the field `Replaces` of `p`.
  [Keeping files on main through a pull request](#keeping-files-on-main-through-a-pull-request)
  shows how.
- `Propose` can fail while the branch of the open pull request holds a directory
  with the name of a wanted file. `InTheWay` cannot see that, because it knows
  only main. It lasts until main moves or someone deletes the branch.
- `ghapi.WaitOn` waits on every error that is no refusal. So the block keeps
  waiting on a repository too large to list, and its wait names that reason.

`CommittedAt(ctx, repo, revision)` returns when a commit was committed, as a
`time.Time` in UTC, where `repo` is `owner/name`. It reads the committer's
date, the time the commit was written to the repository, such as when a pull
request merged. The author's date can be older, since a rebase keeps it. It refuses a revision that is not a full lowercase hex SHA
before any request. An observer uses it as the `Since` of
[a resource catching up with a change](observe.md#a-resource-catching-up-with-a-change).

A block that lands its commit on a ref of its own, such as a pull request's
branch, reads that branch's head with `BranchHead`, which answers `""` for a
branch that does not exist yet. It then builds the commit with `BuildCommit`,
which makes the tree and the commit on the parent you name and moves no ref.
Its `BuiltCommit` answer carries the commit and tree SHAs, and `Unchanged`
reports that the changes left the parent's tree as it was, so no commit was
made.

Two instances of a block can hold the same order at once, so a branch can move
between your read and your write. `ghapi.MoveBranch` points a branch at a
commit only while it still stands where you read it:

```go
head, err := client.BranchHead(ctx, repo, branch)
// Build the commit, then:
err = ghapi.MoveBranch(ctx, client, repo, ghapi.BranchMove{Branch: branch, From: head, To: built.SHA})
if errors.Is(err, ghapi.ErrBranchMoved) {
	return handler.WaitForSignal("%s moved while this call worked on it", branch)
}
```

With `From` empty it creates the branch, and with `From` set it moves the
branch to `To` whatever history `To` has. GitHub compares `From` with the commit
the branch stands at in the write itself, through its GraphQL mutation
[`updateRefs`](https://docs.github.com/en/graphql/reference/mutations#updaterefs),
because its REST route for a branch compares nothing. A branch that already
stands at `To` is no error, so sending the same move again is safe.

The error wraps `ErrBranchMoved` when somebody created, moved or deleted the
branch since you read it. End the call then, as above, and let the next one read
the branch again. Any other error means the branch was not moved or GitHub did
not say. GitHub's refusals are plain errors, which mitstack retries, so a
missing permission is retried too. A move that lost a race can also end as such
an error. GitHub refuses it without a reason, so `MoveBranch` reads the branch
again, and that read can still show the old commit.

`BuildCommit`, `CommitChanges`, `HeadCommit` and `BranchHead` are methods of
`*ghapi.Client`, and each takes the repository as `owner/name` first.
`BuildCommit` and `CommitChanges` then take the parent commit, the commit
message and the changes. You pass the changes as a `map[string]*string` from path to
content. A path whose value is `nil` is deleted. A map that is `nil` or holds
no path means there is nothing to change, and never deletes anything. GitHub
refuses to create a tree with no entries, so neither method sends GitHub a
tree or a commit for such a map.

For such a map and a parent, `BuildCommit` reads the parent's tree. It
answers a `BuiltCommit` whose `SHA` is the parent, whose `Tree` is the
parent's tree and whose `Unchanged` is set. For such a map, `CommitChanges`
moves no ref and answers the parent's SHA. Its caller tells a change that did
nothing from a real commit by comparing that answer with the parent it
passed. For a map that holds changes, `CommitChanges` answers the new commit
it landed on main.

The parent you pass is the commit the new one builds on. For a new branch in
a repository that has commits, pass main's head from `HeadCommit`, since the
`""` that `BranchHead` answers for a missing branch is not a parent. The
parent `""` means the repository has no commit yet. With a non-empty map it
makes a root commit. With an empty map, both methods fail before any request,
with the error below, where the repository you passed stands in place of
`<owner>/<name>`.

```text
ghapi: an empty change set has no tree to build on <owner>/<name>, which has no commit
```

Git stores each file's content as a blob, named by a hash of that content.
Both methods upload each changed file to GitHub as a blob of its own, so no
request carries more than one file's content. One request carrying many large
files, such as every manifest of a new cluster, can outlast an HTTP client's
timeout on a slow link, while one file at a time stays well inside it. With a
parent, they first list the parent's tree and skip each file it already holds
unchanged. The tree they then create names only blob hashes and deleted
paths. A change set the parent already holds sends no blob, tree or commit.
`BuildCommit` then marks its answer `Unchanged`, and `CommitChanges` answers
the parent itself. The code is `buildCommit` in
`capabilities/github/ghapi/revision.go`, and `BlobSHA` in `blob.go` beside it
computes the hash git names a blob by.

GitHub's [secondary rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits)
refuse more than 80 content-creating requests a minute from one access token.
So each blob, tree and commit request these two methods send waits its turn,
and they send at most 80 a minute for one token to one GitHub API address.
Other writes, such as `CommitFiles` or moving a branch, do not wait and are
not counted. A first commit of 104 files takes a little over a minute this
way. Every client in a process shares one count by default, kept by
`ContentPace` in `capabilities/github/ghapi/pace.go`. A test sets the
client's `Pace` to `ghapi.NewContentPace(now, sleep)` with a clock of its
own, so it never sleeps.

A request whose turn falls after its context's deadline gives its turn back
and returns at once, sending nothing. Its error unwraps to a
`handler.Waiting`, the error that makes the handler answer a call still
working. That wait names the turn as the time to look again and asks
mitstack to send the same call once more, which is a redrive. The error also
matches `context.DeadlineExceeded`. So a subscribe that commits through
these methods answers still pending, and mitstack sends it again, which runs
the commit again.

The process keeps in memory each blob it uploaded to a repository for a
commit not yet created. When mitstack sends the call again, that run uploads
only the rest. The memory lives until GitHub creates a commit in that
repository, answers with the parent's own tree, or refuses a tree and the
call answers with that refusal.

GitHub can accept a blob and moments later refuse the tree that names it, as
`tree.sha 80f2011dfc21e56f5de507151b89fb55c1928936 is not a valid blob`. The
call then answers a `handler.Waiting` that asks for a redrive a minute
later. That run sends the tree again, and while the memory lives it uploads
no blob a second time. Each commit gets two such waits, however many other
commits land on the repository in between. The process knows a commit by its
repository and the paths it changes, so new content on a later run is still
the same commit. The count starts again once GitHub creates that commit or
the call answers with the refusal.

Once a commit's waits are spent, or when GitHub refuses the tree for another
reason, what follows depends on which call uploaded the blobs. When the tree
names a blob from an earlier call, the method uploads the blobs once more
and sends the tree again. GitHub may no longer hold them, as after the
repository was deleted and created again. The blobs go up again only once
until the memory ends. When those uploads run past the deadline, the redrive
uploads the rest and sends the tree. If GitHub refuses that tree as well,
or this call had uploaded every blob, the call answers with the refusal. So
a tree GitHub refuses for good is reported rather than rebuilt on every run.

GitHub can still refuse a request, for example once a token has made 500
content-creating requests in an hour. The call then fails, and no branch
moves. When GitHub refuses a blob, the method sends no tree. When it refuses
a tree, the method sends no commit. When it refuses the commit request, the
tree it made stays in the repository with no branch pointing at it. A
client whose `Holds` is set answers `ghapi.ErrRateLimited`, as the part on
waiting out GitHub's rate limit below describes.

A block that follows a repository's releases reads them through five more
methods of `*ghapi.Client`, all in `capabilities/github/ghapi/release.go`.

- `Releases(ctx, repo, n)` returns the newest `n` releases, from 1 to 100, in
  GitHub's order, newest created first, drafts and prereleases among them.
  Each `Release` carries its tag and its attached files.
  `ghapi.TagVersion(tag)`, a plain function, returns the three numbers of a tag
  such as `v1.2.3`, which `slices.Compare` orders, and `nil` for any other tag.
- `ReleaseByTag(ctx, repo, tag)` returns the one published release at a tag. A
  404 fails with `ghapi.ErrReleaseNotFound`, never `ghapi.ErrRepoNotFound`.
  GitHub also answers 404 for a repository the token cannot see, so a block
  that must tell the two apart then calls `ReadRepository`.
- `ReadReleaseAsset(ctx, repo, id, limit)` downloads one of a release's files by its
  `ID` and refuses one longer than `limit` bytes. A file GitHub answers 404 for
  fails with `ghapi.ErrAssetNotFound`, never `ghapi.ErrRepoNotFound`, so a block
  does not read a deleted file as a deleted repository. GitHub redirects the
  download to the host that serves the file. Go's HTTP client drops the
  `Authorization` header on a redirect to another host, which the kit relies
  on and does not test itself.
- `ActionsAccess(ctx, repo)` reads which repositories outside a private one may
  call its workflows and actions, as GitHub names the level: `none`, `user`,
  or `organization`. A read answering no level of those three fails rather
  than returning an empty level.
- `SetActionsAccess(ctx, repo, level)` sets that level, and refuses any other
  level before a request.

In this example, `gh` is the block's `*ghapi.Client`, `unpack` is the block's
own reader of the file, and the limit `32<<20` is 32 MiB.

```go
releases, err := gh.Releases(ctx, "acme/widget", 30)
if err != nil {
	return err
}
if len(releases) == 0 || len(releases[0].Assets) == 0 {
	return errors.New("acme/widget has no release with a file")
}
archive, err := gh.ReadReleaseAsset(ctx, "acme/widget", releases[0].Assets[0].ID, 32<<20)
if err != nil {
	return err
}
return unpack(archive)
```

Every call reads GitHub's answer whole and refuses one longer than its bound,
naming the call and the bound, so a cut-off copy never decodes into an empty
SHA. An answer over 8 KiB is ordinary: a create-tree answer lists each root
entry, and a commit answer carries the whole message. Each bound is a constant
of package `ghapi` whose name starts with `max`, such as `maxCommitBody`.

A GitHub answer that a retry cannot change fails the subscription at once.
`ghapi.AnswerError(route, status, header, body, token)` turns a 422, or a 403
that is no rate limit, into a refusal of class `ghapi.ClassGitHubRefused`. The
refusal carries GitHub's own message, so the operator answers 400 and the
builder reads why. A 403 counts as a rate limit when it carries `Retry-After`,
an `X-RateLimit-Remaining` of `0`, or "rate limit" in its message. That kind of
403 stays a plain error, as do a 429 and a 5xx, and the platform retries them.
The client's own writes and its ruleset reads use it, and an operator passes
its own GitHub answers through it. A ruleset create refused with a 403 reads
like this, GitHub's message last:

```text
refused:github-refused: github POST /repos/acme/widget/rulesets returned 403: Upgrade to GitHub Pro or make this repository public to enable this feature.
```

A block that sets the client's `Holds` gets a step that waits out GitHub's
rate limit, rather than calling again at once and spending more of the limit. The block makes one
`ghapi.NewHolds(time.Now)` for its process and sets it on every client it
builds:

```go
var holds = ghapi.NewHolds(time.Now)

func client(base, token string) *ghapi.Client {
	c := ghapi.NewClient(base, token, nil)
	c.Holds = holds
	return c
}
```

Once GitHub refuses a token for its rate limit, every call on that
token returns a `*ghapi.RateLimited` unsent until the hold ends, and other
tokens keep calling. A hold lasts a minute, doubled by each refusal in a row
up to an hour, and ends sooner when GitHub names an earlier reset. The error
matches `ghapi.ErrRateLimited` and wraps a `*handler.Waiting` whose
`LookAgainAt` is that end, so the handler answers the step waiting until then.
GitHub's GraphQL API can refuse a call for its rate limit in a 200 answer, and
that refusal holds the token too.
A client with no `Holds` sends every call, and its rate limit stays a plain
error the platform retries, as the paragraph on `ghapi.AnswerError` describes.

`client.ReadRepository(ctx, "acme/widget")` answers the repository's full
name, whether it is private, and its default branch. A renamed repository
answers its new name. `client.RecentCommits(ctx, repo, branch, n)` lists the
`n` newest commits on a branch, newest first, up to the 100 one page holds,
and returns an error for an empty listing. Both wrap `ghapi.ErrRepoNotFound` when GitHub
answers 404, which a deleted repository and one the token cannot see both
do. `client.ReadJSON(ctx, path, limit, v)` is the read both go through, for a
route the client has no method for.

`client.CommitMessages(ctx, repo, branch)` lists the message of each commit on
a branch, newest first, so a block can find a commit it made. It reads 100
commits at a time, and the next 100 only when your loop gets there. Leave the
loop once you found the commit or looked far enough back, because each page
counts against the token's rate limit:

```go
read := 0
for message, err := range client.CommitMessages(ctx, "acme/widget", "main") {
	if err != nil {
		return err
	}
	if strings.HasPrefix(message, "seed: ") {
		return use(message)
	}
	if read++; read == 500 {
		return errSeedOutOfReach
	}
}
```

An empty `branch` lists the default branch, and a repository with no commit
lists none. An error ends the list. It wraps `ghapi.ErrRepoNotFound` when
GitHub answers 404, which here can also mean the branch is missing.

`client.NewestCommitMessage(ctx, repo, subject)` runs that search for you. It
returns the message of the newest commit that opens with `subject` on `main`,
or on the default branch once `main` is gone, and an empty text when there is
none. After 1,000 commits it stops with `ghapi.ErrCommitOutOfReach`, because the
commit may lie further back.

`client.Topics(ctx, repo)` lists a repository's topics, and
`client.ReplaceTopics(ctx, repo, topics)` writes the whole list, so a topic you
leave out is gone. To add some and keep the rest, call `ghapi.AddTopics`.
`ghapi.ReadMarks` reads the topics and the newest commit that opens with your
block's subject, and says whose the repository is.
[Telling whose a GitHub repository is](observe.md#telling-whose-a-github-repository-is)
shows `ghapi.ReadMarks` and `ghapi.AddTopics` in use. Both take a
`ghapi.MarksAPI`. The client is one, and your block's tests can pass a fake with
the three methods above: `Topics`, `ReplaceTopics` and `NewestCommitMessage`.

`ghapi.WaitOn(err, "%s cannot be read", repo)` turns a failed read into a
wait that names what it holds, so the step answers `pending:true` and the
engine asks again. It keeps a refusal the error already carries, such as the
`github-refused` 403 above, so a step a retry cannot fix still fails. It also
keeps a rate-limit hold's wait, so the step looks again at GitHub's reset.

blockverify holds a block that calls the GitHub API to this rule: it must
resolve the host through `ghapi.Base`, `ghapi.BaseFromEnv`, `ghapi.Connector`
or an allowlist of its own, as [Running the block checks](block-checks.md) describes.

## Offering a check to an app's CI pipeline

A block can add a check to an app's CI pipeline, on each pull request or on each
delivery of the app's new version. It offers the check in the output
`ciCheckContribution` of the resource it reports with the type
`github.workflow-file`. The block that runs the pipeline takes that output as an
input and calls the workflow the check names, or runs the script it brings.
`capabilities/github/cicheck` holds the JSON of the output, so both sides can
share one shape. This check calls a workflow:

```go
offered, err := json.Marshal(cicheck.Contribution{Checks: []cicheck.Check{{
	Name: "lint",
	Uses: "acme/checks/.github/workflows/lint.yml@main",
	When: cicheck.OnPullRequest,
	With: map[string]string{"folder": "ui"},
}}})
```

The block then sets `string(offered)` as the output's value. The type also
requires the output `workflowPath`, the path of the workflow that `Uses` names,
inside its own repository. The pipeline makes the key of its job from `Name`, in
lowercase and with a dash for any other character than a letter or a digit, so
no two checks of an app may give the same key.

`Uses` is the reusable workflow and `With` its inputs, without any `${{ }}`
expression. The pipeline writes each value of `With` into its YAML as it is, so
quote one that YAML would read as something else, such as `a: b`. `When` is
`OnPullRequest`, or `OnDelivery` for a job that runs after the app's new version
is deployed. `Secrets` names the secrets that the pipeline passes on from the
repository it runs in. `NeedsAppRepo` says that the check reads the code of the
app, and only a pull request check may set it.

The pipeline refuses a value of `With` that holds a line break. It also refuses
an input name with another character than letters, digits, dashes and
underscores, and a secret name with another character than letters, digits and
underscores or with a digit in front.

The pipeline adds inputs of its own, so the reusable workflow declares them
beside those in `With`:

| The check | The input | Its type |
|---|---|---|
| `OnPullRequest` | `prTitle`, the title of the pull request | JSON string |
| `OnPullRequest` | `baseRef`, the branch it merges into | string |
| `OnPullRequest` with `NeedsAppRepo` | `repo` and `headSha`, the app's repository and the commit to check | JSON string |
| `OnDelivery` | `appSha`, the commit being delivered | string |
| `OnDelivery` | `commitMessage`, the first line of its message | JSON string |
| `OnDelivery` | `skipLivenessProbe`, which the pipeline passes as true only when it checks an earlier version again. The app's address serves a newer version by then, so the check must not call it. Declare it with `required: false` | boolean |

A JSON string is declared as a string and arrives with double quotes around it,
so the workflow decodes it before use.

[Reporting a check on an app's commit](check-actions.md) shows how a check with
`NeedsAppRepo` gets a token to the app's repository and shows its result on the
pull request.

A check can bring its own script instead, so the app's pipeline needs no access
to a workflow in your block's repository. Here `pagesScript` holds the text of
the script:

```go
cicheck.Check{
	Name:     "pages",
	When:     cicheck.OnPullRequest,
	Script:   pagesScript,
	Runtime:  cicheck.RuntimeNode,
	MustPass: true,
}
```

`Runtime` is the program that runs the script, `RuntimeBash` or `RuntimeNode`.
`MustPass` asks the pipeline to hold back the merge until the script passes.
Leave `Uses` out, because a check either calls a workflow or brings a script.
The block that runs the pipeline judges each offer, and its README says which
other fields may stand beside a script and how large a script may be.

## Choosing the runner of a job that holds a credential

This section is for the author of a block that writes a CI workflow into a
repository. A job that holds a credential, such as the one that pushes an
image, may share a runner with other jobs only when none of them can read its
files. The bound runner is the one mitstack gave the app for the runner your
manifest requires. It says whether it keeps its jobs apart in its output
`isolatesJobs`, and `helpers/credentialrunner` turns that output into the
job's `runs-on` value. With a requirement the manifest names `runner`, whose
types are all of the kind `ci-runner`:

```go
runsOn := credentialrunner.For(d.Bindings["runner"])
```

| The bound runner's `isolatesJobs` | What `For` returns |
|---|---|
| Exactly `true` | The runner's output `runsOn`, such as `["pool-small"]` |
| Any other value, or none | `credentialrunner.Hosted`, which is `["ubuntu-latest"]`, GitHub's hosted runner |

A runner that isolates jobs and names no `runsOn` gives `Hosted` too. The value
is a JSON list, so the workflow reads it with `fromJSON`. Your block never asks
which type of runner is bound, so a new type needs no change in it.

The answer is what the runner said when your block wrote the workflow. No job
asks again when it starts, so a changed `isolatesJobs` takes effect once your
block writes the workflow again.

A block may pass the value on as the `credential-runs-on` input of the kit's
publish workflow, `publish-block.yml`. That workflow accepts a runner GitHub
does not host only once the Actions variable `CREDENTIAL_RUNS_ON` holds the same
value. An administrator sets it on the repository or its organisation, as
[Where CI runs it](block-checks.md#where-ci-runs-it) explains. Until then the
run fails before any credential is handed out, and your block never sets the
variable itself.

### The label of each size a runner offers

A job that holds no credential, such as an app's tests, may ask for a larger
runner. `credentialrunner.BySize` returns the bound runner's label for each size
it publishes one for:

```go
labels := credentialrunner.BySize(d.Bindings["runner"])
label, offered := labels["large"]
```

| Size | The runner's output that holds its label |
|---|---|
| `small` | `runsOn` |
| `medium` | `runsOnMedium` |
| `large` | `runsOnLarge` |

A size the runner publishes no label for is missing from the map. Refuse the
request then, before you write anything, because a job on a label no runner
carries waits in the queue and never starts. Keep using `For` for a job that
holds a credential, since `BySize` never looks at `isolatesJobs`.

## Following an open-source project

`capabilities/github/upstream` serves a block whose app follows a public
open-source project on GitHub, so the app builds from a commit that project
has proven. `upstream.NewestPassing(ctx, client, upstream.Follow{Project:
"acme/tracker", Branch: "main", Since: followed, Limit: 20})` reads the
branch's 20 newest commits through `client`, a `*ghapi.Client`. Here
`followed` is the full SHA of the commit the block follows now, or `""` before
its first. `Limit` is how many of the newest commits it judges, at most the
100 one page holds.

A check run is one result the project's own CI reports on a commit, such as
its test job. `NewestPassing` returns a `string` and an `error`. The string is
the newest commit that has at least one check run and whose every run
completed as success, neutral or skipped. A run still queued or in progress
has not completed, so its commit does not qualify yet. A commit with no check
run proves nothing, so it never qualifies. The function stops at `Since`, the
commit the block follows now, and returns `""` when no newer commit
qualifies. When `Since` is older than all 20, it judges all 20. A project
that answers 404 returns an error wrapping `ghapi.ErrRepoNotFound`.

That read is the kit's one read of another project's check runs, in
`capabilities/github/upstream/checkruns.go`. A block learns another block's
outcome only from what the platform reports to it, and never from GitHub's
check runs. No block writes an external project's checks and the platform
holds no record of them, so the kit allows this one read. A block reads them
through this one function and never on its own. The read takes every page of
a commit's runs and refuses an answer whose runs differ from the count GitHub
gives, so a run left unread never passes a commit.

One call to `NewestPassing` costs one GitHub call to list the commits, plus
one for each commit newer than `Since` it judges, and one more for each
further page of that commit's runs. When the followed commit is still the
newest, it costs that one call. When no recent commit has passed, a `Limit`
of 20 costs 21 calls or more. So a block calls it at most once in each call
the platform sends it, such as one `validate`, and keeps the answer for the
rest of that call.

GitHub sends a project's followers no event, so the block adds no timer of
its own, as
[Judging the waits a pull request adds](maintainers.md#judging-the-waits-a-pull-request-adds)
sets out. Instead, the platform calls the block's `validate` again after the
`subscribe` has finished, at the shortest freshness limit its resource types
declare, or every hour when they declare none. A freshness limit is the
longest the platform lets its last reading of a resource stand. The block's
observer calls `NewestPassing` there. On a newer passing commit it reports
`contract.Unknown` with `Redrive` set, the flag that asks the engine to send
the `subscribe` again, as
[Work that outlasts one call](handler.md#work-that-outlasts-one-call)
explains. Until that `subscribe` lands, the platform shows the resource the
observer reported on as failed. For app-source, that resource is the app's
source. Set `Holds` on the client, as
[Calling the GitHub API](#calling-the-github-api) shows, so a rate-limited
read answers its call `pending:true`, with GitHub's reset as the time to look
again.

## Keeping files on main through a pull request

`capabilities/github/landing` commits a block's files into an app's
repository. Its `Propose` keeps a file set on the app's main through one pull
request from the branch `mitstack/<subscription>/<name>`. It returns `nil`
once main carries the files, which is the first call when main requires no
check and no review. Until then it returns a `*handler.Waiting` naming what
the pull request waits on, so the platform calls again. In this example
`client` is the block's `*ghapi.Client`, and `commit` is the one
`NewestPassing` returned:

```go
err := landing.Propose(ctx, client, landing.Proposal{
	Subscription: d.SubscriptionID,
	Repository:   "acme/shop",
	Name:         "upstream",
	Title:        "Build acme/tracker at " + commit,
	Files:        map[string]string{"upstream.env": "UPSTREAM_COMMIT=" + commit + "\n"},
	Removes:      []string{"build/upstream.env"},
})
```

The proposal names its `Subscription`, its `Repository` as `owner/name`, its
`Name`, the pull request's `Title`, and its `Files`, a map from each path to
the content main carries once the pull request merges. A `Name` is lowercase letters,
digits and dashes. It is never `remove` or `withdrawal`, the branches
`landing.Remove` and `landing.Withdraw` open, which the next two sections
describe. One subscription may keep several proposals, one per name.

`Removes` is optional. It lists the paths main no longer holds once the pull
request merges, such as a file the block kept at an earlier path. The commit
that writes `Files` deletes each listed path main holds, and skips one main
does not hold. A path in `Removes` must not be empty or also appear in
`Files`, or `Propose` refuses the proposal before any request. `Files` may be
empty while `Removes` is not, for an upgrade that only drops files, and
`Propose` refuses a proposal where both are.

`Replaces` is optional too. It is for a block that reads main first and chooses
its `Files` from what it finds, such as the next version after the one main
holds. It maps a path to the content main held when the block read it, and to an
empty string for a path main did not hold. An empty file counts as a path main
does not hold. In this example the block read `COMMIT=1` before it chose
`COMMIT=2`:

```go
Files:    map[string]string{"upstream.env": "COMMIT=2\n"},
Replaces: map[string]string{"upstream.env": "COMMIT=1\n"},
```

When main holds anything else at one of those paths by the time `Propose` reads
it, such as the files of another order, `Propose` writes nothing. It returns a
`*handler.Waiting` that asks mitstack to send the call again, and the block then
chooses its files from what main holds. `ReadProposal`, which a block's `validate`
calls as shown further down, returns the same wait. A main that already carries
the proposal is done, whatever `Replaces` says. A proposal without `Replaces`
writes its files whatever main holds at their paths.

While main already carries the files and holds none of the paths in `Removes`,
`Propose` only closes the proposal's pull request where an earlier call left
one open, since a merge queue would still merge it. Otherwise it
moves the proposal's branch onto the new file set, reusing the open pull
request rather than opening another. A pull request someone closed unmerged
is not reopened, and the next call opens a new one. `Propose` merges the pull
request itself, on the first call that finds main's required checks passed on
it and the approving reviews main requires given. Where main has a merge
queue, that call adds the pull request to the queue instead, as
[Where main has a merge queue](#where-main-has-a-merge-queue) describes.

`Propose` keeps the commit of an open pull request while that commit sits on
main's head, carries the proposal and changes no other path. Otherwise it
builds the commit again and moves the branch onto it, so main's checks run once
more. A file that only an earlier proposal changed therefore never reaches main
with a later one. GitHub lists at most 3000 files of a commit, so a commit that
changes that many is always built again. Have one proposal change fewer files on
main than that, because on a main with a required check a larger change never
merges.

The merge's commit message ends with the line
`Mitstack-Subscription: <subscription>`, as the commit of a removal pull
request does. The app's build skips a commit carrying that line only while
that subscription is being removed, so a proposal's merge builds and deploys
the app like any other. While a required check or review holds the
pull request, or the repository cannot be read, `Propose` returns a
`*handler.Waiting`. The block's `subscribe` then answers `pending:true`, and
the engine asks again as it does for any pending answer, which
[Errors, refusals and panics](handler.md#errors-refusals-and-panics)
describes. A rate-limited read keeps the wait's `LookAgainAt` at GitHub's
reset. A repository with no main branch yet
waits for its first push. A repository gone or hidden from the token returns
an error wrapping `ghapi.ErrRepoNotFound` instead, since no later call brings
it back.

`ReadProposal` tells a block's `validate` what `Propose` would do with the
same proposal, and it writes nothing. Main here is the repository's main
branch.

```go
func ReadProposal(ctx context.Context, c *ghapi.Client, p Proposal) (ProposalState, error)
```

The validate sets `Redrive` on its `contract.Observation` only when the
answer is a change. `Redrive` asks the engine to send the `subscribe` again,
as [Work that outlasts one call](handler.md#work-that-outlasts-one-call)
explains.

| `ProposalState` member | What it means |
|---|---|
| `Carried bool` | Main's newest commit holds every file in `Files` and none of the paths in `Removes`, and no pull request of the proposal is open, so `Propose` writes nothing |
| `WaitsOn string` | The text of the wait `Propose` would return without asking GitHub for the merge, and empty otherwise |
| `CheckFailed bool` | True while `WaitsOn` names a required check that failed, so a block can tell that wait from one on a check still running |
| `Changes() bool` | True when `Carried` is false and `WaitsOn` is empty, so `Propose` would open, rebuild, merge, queue or close the pull request |

`WaitsOn` is set in four cases only. The first two need the proposal's pull
request open on main's head, which means its commit has main's newest commit
as its parent.

1. The pull request waits on a required check that is queued, running, failed
   or not yet reported.
2. Every required check passed, and the pull request waits on a review. Main
   requires approving reviews, and the pull request has too few of them or a
   reviewer requested changes.
3. A ruleset gives main a merge queue, and the pull request is in it, or was
   dropped by it and main has no newer commit yet.
4. The repository has no main branch yet.

A read that fails returns an error with `WaitsOn` empty. Where `Propose`
would wait on that same failure, such as a rate limit, the error is a
`handler.Waiting`.

This observer runs once a block has found a newer commit of the project it
follows, such as the commit `upstream.NewestPassing` returns:

```go
func observeMove(ctx context.Context, client *ghapi.Client, subscription, repo, commit string) (contract.Observation, error) {
	proposal := landing.Proposal{
		Subscription: subscription,
		Repository:   repo,
		Name:         "upstream",
		Title:        "Build commit " + commit,
		Files:        map[string]string{"upstream.env": "UPSTREAM_COMMIT=" + commit + "\n"},
	}
	state, err := landing.ReadProposal(ctx, client, proposal)
	if err != nil {
		return contract.Observation{}, err
	}
	return contract.Observation{State: contract.Unknown, Redrive: state.Changes(), StatusDetail: state.WaitsOn}, nil
}
```

Without this read, a validate that sees a newer commit sets `Redrive` on
every check while its pull request waits. The engine then sends `subscribe`
again every few seconds, and each `subscribe` only finds the same pull request
still waiting.

To read how many reviews main requires, the block's GitHub token needs the
permission `administration:read`. When GitHub refuses or hides that read on a
main with branch protection, `Propose` and `ReadProposal` both return a
`handler.Waiting` that names the refused GitHub call. They never take such an
answer to mean that no review is needed. When GitHub says main has no branch
protection, only a ruleset can require a review, and reading the rulesets
needs no such permission.

`Propose` and `ReadProposal` count each reviewer's latest decision. A person's
request for changes counts only while GitHub answers that the person has write
access, since anyone can review a public repository. That read needs
`metadata:read`, and a refused one is named in the wait. An App's request for
changes always counts, because GitHub does not answer an App's access there.
Three things they do not read, and the kit has no fix for these limits yet:

- Whether main asks for a code owner's review or for a review of the newest
  commit. While only such a rule holds the pull request, `ReadProposal`
  reports a change, `Propose` asks for the merge and GitHub refuses it. The
  engine then sends `subscribe` again every few seconds until the pull request
  can merge.
- Whether a reviewer who approved has write access, without which GitHub does
  not count the approval. The pull request then waits in the same way.
- Whether a rule lets the token's own App merge without the review. `Propose`
  then still waits for the review.

`Propose` merges at once when main requires no check and no review. A block
that must not merge an untested pull request asks first which checks main
requires:

```go
func RequiredChecks(ctx context.Context, c *ghapi.Client, repo, branch string) ([]string, error)
```

`RequiredChecks` returns the name of every check that the branch's protection
or a ruleset requires, sorted and without repeats. An empty list means a pull
request can merge into the branch untested.

### Where main has a merge queue

GitHub refuses a direct merge into a branch that has a
[merge queue](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue).
The queue tests each pull request on top of the ones before it, and then
merges it. `Propose`, `Withdraw` and `Remove` add their pull request to that
queue, through GitHub's `enqueuePullRequest` mutation, once main's required
checks and reviews stand. They merge directly where main has no queue. Your
block passes nothing for this.

Each of the three then returns a `*handler.Waiting` until the queue has merged
the pull request. A later call acts on where the pull request stands:

| The pull request | What the call does |
|---|---|
| Is in the queue | Waits, and leaves the branch alone even when main moved, since the kit expects a push to take the pull request out of the queue. When the files `Propose` is given have changed, it still builds and pushes a new commit, which joins the queue again once its checks pass |
| Was dropped by the queue, for example because the queue's checks failed | Waits, naming GitHub's reason, and does not queue the same commit again. The next commit on main makes the call build the pull request again and queue it |
| Is refused as `UNPROCESSABLE`. The kit expects GitHub to answer this for a pull request it cannot queue yet, which nobody has seen on a live queue so far | Waits, naming GitHub's reason, and tries again on the next call |
| Is refused for any other reason, such as a missing permission | Returns an error with GitHub's reason |

GitHub takes no commit message for a queued pull request. It builds one from
the repository's own settings, so the kit makes the description of the pull
request end with the line `Mitstack-Subscription: <subscription>`, as its
commit already does. Two settings would still drop that line. The call then
queues nothing and returns an error naming the setting to change:

- The queue squashes, and the default message of a squash is left blank.
- The queue makes merge commits, and their default message is not the
  description of the pull request.

A squash whose message GitHub builds can end with one more paragraph, of
`Co-authored-by:` lines alone, and with a `---------` line before it.
`observe.GitHubTrailers` and the kit's observers read past both. Read the line
through `observe.GitHubTrailers` in your own code too, rather than from the
last paragraph.

A pull request joins the queue only from main's newest commit. When main gets
another commit while the pull request's checks still run, the next call builds
the pull request again and its checks start over. On a main that gets commits
faster than those checks finish, the pull request may never join the queue.

A queue merges on its own, so a pull request left in it could land after your
block has moved on. Where a ruleset gives main a queue, `Remove` therefore
deletes the subscription's other branches before it waits on its own pull
request, and GitHub closes the pull requests open from them.

A queue required by classic branch protection, and not by a ruleset, is not in
the rules GitHub lists for main. The kit finds it when GitHub refuses the
direct merge, and then joins it. Four things differ there:

- `ReadProposal` reports a change while such a queue holds the pull request.
- `landing.Observer` does not report a removal waiting in it as under way.
- A commit on main makes the next call build the pull request again, which
  costs it its place. On a main that moves faster than its queue merges, the
  pull request may never land.
- `Remove` deletes the subscription's other branches only once its own pull
  request has merged, so a pull request queued earlier can still land before
  it.

Require the queue through a ruleset to avoid all four.

### When two calls overlap

`Propose`, `Withdraw` and `Remove` each write through a branch of their own and
one pull request from it. Two instances of your block can run the same one at the
same moment. Each moves its branch with `ghapi.MoveBranch`, which refuses when
another call has moved the branch in between. Each checks that main still stands
where it read it before it opens a pull request. When the branch, main or the
pull request changed under the call, it returns a `*handler.Waiting` that asks
mitstack to send the call again. Return that error as it is, and the next call
reads what stands and finishes the work.

An instance that stops between those steps leaves nothing the next call cannot
take over. In a rare overlap another instance, working on the same order, brings
the change to main after this call's last check of main and before this call opens
its pull request. That pull request then holds no change. This call finds that
main already holds the change. It deletes its branch, and GitHub closes the pull
request with it.

The other call can also bring the change to main and delete the branch before
this call writes it. If this call had found no branch, its write then brings the
branch back. It opens no pull request, and deletes the branch the same way.

A late call is one that finds, once it has written its branch, that main has moved
since it read it. It deletes that branch only once main holds the change. It also
leaves a branch that another call has moved, since that call then uses it.

A finished `Remove` or `Withdraw` leaves no late pull request open, as long as
GitHub shows the late call main as it stands. It deletes the branch itself after
its change is on main. That closes a late pull request that is
open by then, and GitHub opens none from a branch that is gone. When the late call
writes the branch again after that and then stops, the branch stays, without a pull
request.

`Propose` leaves its branch in place. So the pull request of a late `Propose` can
stay open when that call does not delete the branch:

- The call ends before that, because its instance stops, its caller drops the
  connection, or GitHub's answer to an earlier request gets lost.
- GitHub does not show the late call what main holds. The late call reads main's
  commit and its files first, and deletes nothing when one of those reads fails.
- GitHub refuses the deletion or does not answer it.
- Main does not hold the change when the late call looks. The order may not have
  landed yet, the app may have edited the same file, or a newer order may have
  landed. This pull request can hold a change.

When a read or the deletion fails, the late call's error names what failed.

The next `Propose` of the same proposal takes over or closes that pull request, and
an unsubscribe closes it. GitHub does not document whether it can open two pull
requests from one branch at the same moment. If it does, a call may also merge the
second one while it holds no change.

Two calls can also close the same pull request at the same moment. GitHub refuses
the second close with a 422 whose error says `This issue was closed by another
request. Reload it and try again.` The kit then reads the pull request, and goes
on only when GitHub shows it closed. When GitHub shows it open, cannot show it,
or refuses the close for another reason, the call returns an error.

Two calls can delete the same branch. The second finds it gone and goes on,
because GitHub says that the branch does not exist. When GitHub answers that it
does not find the repository, the call returns that as an error.

A block that does not call `Propose` when main already holds its files would
leave a late call's pull request open. Such a block asks GitHub first, with one
read:

```go
func ProposalOpen(ctx context.Context, c *ghapi.Client, p Proposal) (bool, error)
```

The answer is `true` while a pull request of the proposal is open. The block
then calls `Propose`, which closes it. When GitHub cannot be read, the error is a
`*handler.Waiting`, which your block returns as it is.

`Propose` cannot tell which of two different proposals is newer. When an older
order can still run after a newer one, your block compares the two before it
calls `Propose`.

## Removing the files a block landed

`capabilities/github/landing` serves a block that writes files into an app's
GitHub repository, such as a starter or a workflow file. It keeps the rule of
the platform's
[ADR 0107](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0107-unsubscribe-removes-every-file-a-block-landed-that-main-still-carries-unchanged.md):
at unsubscribe the block removes every file it wrote that the app has not
changed since, and keeps the rest. Here main is the repository's `main`
branch, and a landing is one commit of the block's files onto it.

`landing.Land(ctx, client, l)` takes a `*ghapi.Client` and a `landing.Landing`
of `Repository`, `Message`, `Files` (each path and its content), `Prior`,
`Subscription` and `Resource`. It commits the files straight onto main in one
commit and returns a `landing.Record`. For each path the record holds the git
blob hash of what was written and `created`, which is true only when main
lacked the path before the block's first landing. Pass the record of an earlier
landing as `Prior`, so a path the block created stays recorded created. Set
[`Subscription` and `Resource`](#landing-again-when-the-first-answer-was-lost)
for the case that no record reached you. `Record.Identity()` turns the record into the
identity of the resource that landed the files, with the files as one JSON
list:

```json
{"repository": "acme/weather",
 "files": "[{\"path\":\"Dockerfile\",\"blob\":\"c901703072104919a085c3bba881ebf634c4728c\",\"created\":true}]"}
```

The platform stores that identity and sends it back at unsubscribe, where
`landing.RecordFromIdentity` reads it. A file is unchanged when main carries
it at the recorded blob hash, and changed when main carries it with any other
content. `landing.Remove(ctx, client, landing.Removal{Subscription:
d.SubscriptionID, Records: records})` reads main and, per repository, opens
one pull request from the branch `mitstack/<subscription>/remove`. That pull
request deletes each unchanged file recorded `created`, and its description
names the changed files it keeps. The result's `Kept` lists those, each with
the reason `changed`, as `contract.Kept` values. Your block's `DeleteKeeping`
returns them under the resource's name, so the unsubscribe answer reports
them, as [Serving lifecycle calls](handler.md#what-the-handler-calls-for-each-call)
describes. A path main held before the landing is never removed.

mitstack can send an unsubscribe again after its removal has merged. Someone may
have added a file at one of the removed paths by then, with the content the
subscription's own file had. That file is theirs, so `Remove` leaves it, and does
not list it in `Kept`. To tell, `Remove` reads the newest 100 commits that changed
each unchanged file, one request per file. It leaves the file when the
subscription's newest commit among them is its own removal. It knows that removal
by its title, also when a person merged it without the trailer. It does not know
one that a person merged under another title, and then removes the added file.

A file the subscription landed again after its removal is still removed when that
landing set [`Subscription` and
`Resource`](#landing-again-when-the-first-answer-was-lost), which mark its commit
as the subscription's. A file it landed again without them stays, unless the
commit message carries the subscription's trailer. When GitHub cannot list the
commits, `Remove` returns a `*handler.Waiting` and removes nothing.

The pull request merges on the checks main requires, by branch protection or
by a ruleset, and never past them. Until each required check reports success
on it, `Remove` returns the `*handler.Waiting` that `handler.WaitOnRemoval`
builds, and while GitHub refuses the merge, the one `handler.Wait` builds.
Returned from `Delete`, either makes the unsubscribe answer `absent:false`,
and the platform sends the unsubscribe again, as
[Serving lifecycle calls](handler.md#what-the-handler-calls-for-each-call)
describes. A later call reuses the branch and pull request while main has not
moved, and rebuilds the removal onto main's new head when it has. A main with
a merge queue merges the pull request through it, and a removal waiting in a
queue a ruleset requires is not rebuilt when main moves, as
[Where main has a merge queue](#where-main-has-a-merge-queue) describes. Once the
merge lands, `Remove` deletes every branch whose name starts with
`landing.BranchPrefix(subscription)`, `mitstack/<subscription>/`. A block that
also opens pull requests of its own names their branches under that prefix,
so the removal clears them too.

The removal's own commit and the commit the merge puts on main both end with
the trailer `Mitstack-Subscription: <subscription>`, which only the co-author
lines GitHub can add in a merge queue follow. A direct merge passes its
own `commit_title` and `commit_message`, so the repository's squash setting
cannot drop the trailer. mitstack reads it to start no build from the merge, as the
README's section
[How mitstack reads a teardown's commits](../README.md#how-mitstack-reads-a-teardowns-commits)
describes.

An app's delete leaves its source repository as the builder has it, because
that repository outlives the app. Every request the platform sends while it
deletes the whole app carries `appDeleting: true`, and the handler marks the
context it hands your block with it, which `contract.AppDeleting(ctx)` reads.
Under that mark `Remove` leaves every landed file on main, changed or not, and
opens no pull request and commits nothing. It closes the subscription's
removal pull request when an earlier unsubscribe left one open, deletes every
branch under `mitstack/<subscription>/`, and returns no `Kept`, since the whole
repository stays. Your block passes nothing for this, because `Remove` reads
the mark from the context its `Delete` was handed.

`landing.Observer` reads such a resource from main. It is present while main
carries at least one file recorded `created` at its recorded blob, and absent
once main carries none. During an unsubscribe it does not count a file that
someone added after an earlier removal, just as `Remove` leaves that file. It also
reads a repository proven deleted absent: the repository answers 404, and the
installation the token belongs to lists its repositories as
`repository_selection: "all"`, which means every repository of the owner, with one
of the same owner. Any read that fails,
such as a 403, a 5xx, a rate limit or a missing token, reads unknown, and
`Remove` then waits with no write sent. During an unsubscribe marked
`appDeleting`, the observer does not read main. It reads the landing present
while a branch under `mitstack/<subscription>/` is left, and absent once none
is, so the teardown of an app's delete ends with the files still on main and
no branch or removal pull request of the subscription left.

During an unsubscribe, a present answer also reads the subscription's open
removal pull request. While a check main requires is queued, running or failed
on it, the answer carries `Removing`, whose `WaitsOn` names the pull request,
that check and its run, and says what ends the wait, such as
`removal pull request #4 of acme/weather
(https://github.com/acme/weather/pull/4), whose required check "managed-ci"
failed (run https://github.com/acme/weather/runs/812). The wait ends once
"managed-ci" passes, or once the pull request is merged or closed`.
The platform then waits on the removal without spending one of the
unsubscribe's attempts. A new result for that check moves the removal on, and
so does the pull request merging or closing.

Every wait the kit reports on an open removal pull request names it by its
number, its repository and its web address. That holds for the wait `Remove`
returns and for the observer's `WaitsOn` alike. The address is the `html_url`
GitHub answered for the pull request, which `openPullRequest` and
`pullRequest` in `capabilities/github/landing/remove.go` read, so it carries
the host that serves the repository.

Each wait also says what ends it. A wait on a required check ends once that
check passes. While no required check is queued, running or failed on the
pull request, a review main requires holds it when an approving review is
missing or a reviewer requested changes, which counts as it does for
`Propose`. The observer's answer carries `Removing` then as well, and that wait ends once an approving review is given
and no reviewer requests changes. Every wait ends once the pull request is
merged or closed.

`Remove` and the observer read one judgement of the required checks,
`requiredCheckWait` in `capabilities/github/landing/checks.go`. While a
required check is queued, running or failed, the wait `Remove` answers for
one repository is word for word the one the observer names. When several
required checks hold the pull request, the wait names a failed one before a
queued or running one. A pending commit status, and a check run that GitHub has
queued but not started, count as queued. For a check that a commit status
reports, the run is the status's `target_url` without its credentials, query or
fragment, and the wait names no run when that address is not http or https. Once the pull request closes
unmerged, or every required check has passed or not yet reported, the answer
carries no `Removing` for the checks, and the attempts count again. A read of
the pull request or its checks that fails reads unknown. Outside an
unsubscribe the observer reads no pull request.

A scaffold contribution is a resource of type `github.scaffold-contribution`.
Its block offers files for the app's repository through the resource's
`scaffoldContribution` output, a JSON object such as
`{"files": {"Dockerfile": "FROM nginx:alpine\n"}}`. The app-scaffold block
reads every such output and commits the files onto main in one commit of its
own, so the contributing block writes nothing to the repository itself.

The contributing block still records what it offered, so its unsubscribe can
remove the files. Its `EnsureResources` calls `landing.Offer(ctx, client, l)`
with the same `landing.Landing` that `Land` takes, leaving `Message` empty.
`Offer` reads main and returns the `landing.Record` that `Land` would, but
commits nothing. Set the landing's `Prior` to the record the resource's
identity already holds, so a path stays recorded created after app-scaffold
has committed it.

`landing.OfferObserver` observes a scaffold contribution. Before app-scaffold
commits the files, main carries none of them. The contribution must still read
present then, because the engine hands its `scaffoldContribution` output to
app-scaffold only once the contribution's subscription is active. So outside
an unsubscribe the observer reads it present while the repository can be read.
When the handler observes it after an unsubscribe's delete, where
`contract.ResourceRef.Unsubscribing` is true, the observer answers as
`landing.Observer` does. A record that lists no files reads absent then. A
repository proven deleted reads absent either way, and an unreadable one reads
unknown.

## Landing again when the first answer was lost

The answer to a subscribe can get lost after the block has committed its files.
The platform then sends the subscribe again with no record, perhaps to another
instance of the block. Main already holds the files, so from main alone they
look like files the app had before, and an unsubscribe would leave them there.

Set two fields of the `landing.Landing`, both or neither. `Subscription` is
`d.SubscriptionID`, where `d` is the `contract.Desired` the block was called
with. `Resource` is the resource's name in the manifest. `Land` then marks its
commit with two trailers, lines of the form `Name: value` that close a commit
message. The first names the subscription. The second names the resource and
lists, with its blob hash, each file the record holds as created, by this
landing or by an earlier one. For the resource `starter` they look like this:

```text
Mitstack-Subscription: sub_0a1b2c3d4e5f
Mitstack-Landing: {"resource":"starter","created":{"Dockerfile":"c901703072104919a085c3bba881ebf634c4728c"}}
```

Your `Message` may already close with trailers, such as those
[`claim.Trailers()`](observe.md#mark-what-you-write) gives. `Land` then adds its
own to that same paragraph and does not repeat the subscription's line, so the
line that names the holder is still read. A last paragraph of `Co-authored-by:`
lines alone stays last. When the trailers in `Message` name another
subscription, `Land` returns an error and sends no request.

When `Prior` is empty, `Land` asks GitHub for the commits that changed each
listed file main already holds, one request per file, and looks for the newest
one its own subscription and resource made:

| What `Land` finds | What it does |
|---|---|
| Its own commit created the file, and main still holds what it wrote | Records the file as created, and commits the content in `Files` when it differs from main's |
| Its own commit created the file, and main now holds something else | Leaves main's content alone, and records the file as created at the blob it had written. An unsubscribe then keeps the file and names it in `Kept` |
| No commit of its own, or one that did not create the file | Records the file as not created, and commits the content in `Files` over it, as a first landing does |
| A failed read, or a `Mitstack-Landing` line it cannot decode | Returns an error and commits nothing |

The search has these limits:

- `Land` reads the newest 100 commits of a file. After 100 later changes to it,
  it no longer finds its own.
- It compares content and not who wrote it. When somebody deletes the file and
  adds it again with exactly the content the block landed, it counts as the
  block's, and an unsubscribe removes it. A file that `Prior` records as created
  also counts as the block's then, whoever added it.
- It searches only when `Prior` is empty. When an upgrade adds a file and that
  answer is lost, the next call carries the record from before the upgrade, and
  the file is recorded as not created.
- `Offer` ignores `Subscription` and `Resource`, because the commit that lands
  its files is another block's. Called with an empty `Prior` after that commit,
  it records the files as not created.

### When your block commits the files itself

A block that makes its own commit, or lands its files through a pull request of
its own, can ask the same question with `landing.ReadBack`. Close the message of
that commit with the line `observe.GitHubSubscriptionTrailer(d.SubscriptionID)`
returns, `Mitstack-Subscription:` and the subscription's id. Close
the pull request's description with the same line too. When your block merges the
pull request directly, pass a `commit_message` that ends with it. A
[merge queue](#where-main-has-a-merge-queue) takes no message and builds one from
the repository's settings. A squash through it carries the line when the default
squash message is the pull request's description. A commit without the line
leaves `ReadBack` nothing to find.

When a subscribe arrives with no record and main already holds the file, read
the record back. `client` is the repository's `*ghapi.Client`:

```go
prior, err := landing.ReadBack(ctx, client, landing.Landing{
	Repository:   "acme/weather",
	Subscription: d.SubscriptionID,
	Resource:     "starter",
}, "main", "Dockerfile")
```

`ReadBack` changes nothing. It returns a
[`landing.Record`](#removing-the-files-a-block-landed) of the paths you name that
a commit of this subscription created on that branch, each at the blob hash the
newest commit that counts for this resource gave it. A path is left out when no commit of this
subscription created it, or when the subscription's newest commit to it deleted
it.

The record says what the block wrote, and the app may have changed a file since.
Use it with care when you write or delete:

- With that record as `Prior`, `Land` commits `Files` over whatever main holds,
  the app's change included, and a later `landing.Remove` then deletes the file.
  So ask `ReadBack` about every path in `Files` that main holds, and compare each
  file on main, through `landing.BlobHash`, with its recorded blob hash. Here and
  at every later landing, leave a path that differs from its hash in `Prior` out
  of `Files`, and append its entry from `Prior.Files` to the `Files` of the record
  `Land` returns. A later `landing.Remove` then keeps that file and names it as
  changed. A `Land` that marks its commits needs no
  `ReadBack`: with an empty `Prior` it keeps the app's change by itself.
- `landing.Remove` keeps a file whose content differs from the record. A block
  that deletes files itself compares the blob hashes first.

A commit is this subscription's when its trailers name the subscription. A commit
whose message holds the title of the subscription's removal also counts, with or
without a trailer. When a commit also carries a `Mitstack-Landing` line, that line
decides which files it created, and a line for another resource is passed over. A
commit without one created the file when the commit before it did not hold the
file.

A failed read is an error and never an empty record. A history with no commit in
it is an error too, so call `ReadBack` only for paths the branch holds.

`ReadBack` has these limits:

- It reads the newest 100 commits of each path, as `Land` does.
- A commit without a `Mitstack-Landing` line does not name its resource. When two
  resources of one subscription commit the same path, each of them gets it back.
  A block that drops one of the two must not delete a path the other still
  commits.
- It does not notice that a person or another subscription deleted the file and
  added it again after this subscription created it. The file still counts as
  created, also when this subscription rewrote it afterwards.
- A squash merge is one commit. What a person pushed to the pull request's branch
  counts as the block's, and the recorded blob hash includes it.

## Withdrawing a file an upgrade drops

A block's new version may stop landing a file its old version landed, such as
a workflow another repository now runs. `landing.Withdraw` takes that file off
the app's main, whether the block commits its files with `Land` or offers them
with `Offer`.

Call it with the same `landing.Landing`, and only once whatever replaces the
file is in place. When the same landing brings the replacement, that means
after its `Land`. Suppose main requires a check that only the replacement
workflow runs. A withdrawal pull request opened before that workflow exists
would wait for a check nothing ever runs.

This example is the end of the block's function that creates the resource
`build-files`. That function returns the resource's identity, the values the
platform stores for it, and an error. `client` is the repository's
`*ghapi.Client`, `d` is the `contract.Desired` the block was called with,
`files` is what the new version lands, and `logger` is a `*slog.Logger`. The
platform hands the stored identity back in `d.RecordedResources`, which holds
nothing for the resource on its first call:

```go
var prior landing.Record
if recorded, ok := d.RecordedResources["build-files"]; ok {
	var err error
	if prior, err = landing.RecordFromIdentity(recorded.Identity); err != nil {
		return nil, err
	}
}
l := landing.Landing{
	Repository: "acme/shop", Message: "Add the build files", Files: files, Prior: prior,
	Subscription: d.SubscriptionID, Resource: "build-files",
}
record, err := landing.Land(ctx, client, l)
if err != nil {
	return nil, err
}
withdrawn, err := landing.Withdraw(ctx, client, d.SubscriptionID, l)
if err != nil {
	return nil, err
}
for _, k := range withdrawn.Kept {
	logger.InfoContext(ctx, "the app changed a file this version no longer lands, so it stays", "path", k.Path)
}
return record.Identity()
```

A block with several landings in one repository passes all of them in one call,
as `landing.Withdraw(ctx, client, d.SubscriptionID, first, second)`, because
they share the subscription's one withdrawal pull request there. Each call
makes that pull request hold only the dropped files of the landings it was
given, so a landing left out of the call keeps its dropped files on main.
`Withdraw` also leaves alone a file that moved from one of those landings to
another.

`Withdraw` looks only at the files a landing's `Prior` records as `created` and
no landing's `Files` lists. When no file is dropped that way, it reads whether
its own branch still stands and sends nothing else. It returns a
`landing.Result`, whose `Kept` lists each file the app changed as a
`contract.Kept`, with its `Repository`, `Path` and `Reason`.

| What main holds at a dropped path | What `Withdraw` does |
|---|---|
| The content `Prior` recorded | Deletes it through one pull request from the branch `mitstack/<subscription>/withdrawal` |
| Any other content, which the app wrote | Keeps it, and lists it in `Kept` with the reason `changed` |
| Nothing | Leaves it out of the pull request |

A call that finds no file left to delete closes the pull request an earlier
call opened. When the block starts landing one of the files again while the
pull request waits, the next call rebuilds the pull request without that file.

`Withdraw` merges the pull request on the first call that finds main's required
checks passed on it and its required reviews given, and then deletes that one
branch. Until then it returns a `*handler.Waiting` naming the pull request and
the check or review, as `Propose` does.
It never returns the wait `handler.WaitOnRemoval` builds, because the platform
reads that one as an unsubscribe under way. The merge builds and deploys the
app like any other. When the app edits the file while the pull request waits,
the next call closes the pull request and keeps the edit.

The record that `Land` or `Offer` returns decides how long a dropped file
stays known:

1. While main holds the file unchanged, the record keeps it. An unsubscribe
   that comes before the withdrawal has merged can then still remove it, and it
   deletes the withdrawal's branch too, which closes the pull request.
2. Once main lacks the file, or holds the app's own content there, the record
   leaves it out.
3. `Withdraw` judges the files in `Prior`, the record before that one. So the
   first call after the app's edit still lists the file in `Kept`.
4. The next call gets the new record as its `Prior`, which no longer names the
   file. The file is then the app's own, and neither `Withdraw` nor an
   unsubscribe mentions it again.

After an upgrade that waits, the engine checks the subscription through the
block's `validate`, which writes nothing. `ReadWithdrawal` takes the same
arguments as `Withdraw` and tells the observer what a `Withdraw` would find, in
a `ProposalState`:

- `Carried` is true once the withdrawal is done: main holds no file left to
  delete, and no pull request or branch of the withdrawal is left to clear.
- `Changes()` is true when a `Withdraw` would write now, such as to merge the
  pull request once nothing holds it. Returned as `Redrive`, it makes the
  engine send `subscribe` again, which calls `Withdraw`.
- `WaitsOn` names what holds the withdrawal, such as the check that has not
  passed or the review that is missing.

An observer that skips this read answers the resource present, and the upgrade
then ends with the pull request still open. While no file is dropped, the read
asks GitHub once, whether its branch still stands. Use the state as this
observer does. `ref` is the `contract.ResourceRef` it was asked about, and
`client` and `files` are the same two values the creating function used:

```go
prior, err := landing.RecordFromIdentity(ref.Identity)
if err != nil {
	return contract.Observation{}, err
}
l := landing.Landing{Repository: "acme/shop", Message: "Add the build files", Files: files, Prior: prior}
state, err := landing.ReadWithdrawal(ctx, client, ref.Desired.SubscriptionID, l)
if err != nil {
	return contract.Observation{}, err
}
if !state.Carried {
	return contract.Observation{State: contract.Unknown, Redrive: state.Changes(), StatusDetail: state.WaitsOn}, nil
}
return contract.Observation{State: contract.Present}, nil
```

Returning the wait from the creating function, as the first example does, also
holds back every output of the new version. The kit asks no observer once that
function has returned a wait, and an observer is what answers an output. That
is a deadlock when a required check on the withdrawal pull request passes only
once the platform holds one of those outputs. Such a block drops the wait in
the creating function and leaves it to the observer above, which reads the same
state from GitHub:

```go
withdrawn, err := landing.Withdraw(ctx, client, d.SubscriptionID, l)
var waiting *handler.Waiting
if err != nil && !errors.As(err, &waiting) {
	return nil, err
}
```

The kit asks the observers in the order `manifest.yaml` lists the resources,
and stops at the first one that is not present. List the resource that answers
the output before the one that waits.

## Testing a block that lands files

`capabilities/github/landing/landingtest` is a fake of the GitHub routes the
package calls, holding one repository's main, branches, pull requests and
checks. A block's own tests use it too: `Seed` and `Remove` change main as
another writer would, `Head` names its commit, and `BeforeWrite` runs a hook
ahead of each write. A hook that returns an error refuses that write, and one
that seeds main moves it under the block's commit, so the block's retry can be
tested. A refused write is not listed by `Writes`. The hook runs once per
request, in parallel when the client sends requests in parallel, so a hook
that keeps state guards it.

The fake refuses the writes that GitHub refuses when two instances of a block
overlap: a second open pull request from one branch, a ref that already exists,
and an `updateRefs` whose `beforeOid`, the `From` of a `BranchMove`, the branch
has left. So a block's test can run two instances against one fake at once.
GitHub does not document whether it also refuses the second of two pull requests
opened at the same moment, so the fake's method `AcceptSecondPulls()` makes it
open both. The same holds for a branch created twice at the same moment. Its
method `AcceptSecondRefs()` makes it answer both creates as a success, and the
second one moves the branch.

GitHub refuses a push to main that another push beat, with a 422 in one of two
wordings, and the fake gives both. It says `Update is not a fast forward` when
main had moved before the push arrived, and `Reference cannot be updated` when
main moves while the fake handles the push. A close of a pull request that
another request closes meanwhile gets GitHub's 422, whose error says `This issue
was closed by another request. Reload it and try again.` A `BeforeWrite` hook that
seeds main brings about the second wording, and one that calls `ClosePull` brings
about that refused close. `GET /pulls/<number>` answers one pull request with its
state.

The fake answers 404 to the deletion of a branch that is already gone, with the
message `Reference does not exist`. GitHub has answered some of these deletions with
404 and others with 422, both with that message. To test the 422, use the fake's
method `Answer`. For a repository that is gone, the fake answers 404 with the
message `Not Found`.

A merge in the fake lands everything the branch changed since it left main, over
all its commits. It refuses with 405 when main has changed one of those paths
differently since, and when the pull request is merged or closed already. GitHub
also merges two edits of one file that do not touch, which the fake refuses.

The fake also holds the repository's releases, for a block that reads them.
In each call below, `f` is the fake a test makes with
`landingtest.New(t, "acme/widget")`.

- `Publish(landingtest.Release{Tag, Draft, Prerelease, Assets})` publishes a
  release of the commit main points at and tags that commit. `Assets` maps
  each file's name to its bytes.
- `Unpublish(tag)` deletes that release and its files and leaves the tag, as
  deleting a release on GitHub does.
- `AllowActionsFrom(level)` sets which other repositories may call the
  repository's workflows, as the owner does in its settings, and
  `ActionsAccess()` reads the level that the owner or the block set last. The
  level starts at `none`.
- `AnswerNext(method, path, status)` answers the next request with that method
  and path with `status`, whatever its query, and serves later ones as
  before. For example, `f.AnswerNext(http.MethodGet, "/repos/acme/widget",
  http.StatusNotFound)` loses the repository for one read.

`AnswerNext` serves a block that adopts a repository it never creates. The
kit's guards in `kittest.AssertBlock` call the test's `kittest.Provider` to
lose the resource, check that the block's observer no longer reads it present,
and then upgrade the block again. Such a block cannot delete what it adopted,
so its provider loses the repository for one read instead, and the upgrade
finds it again.


## Keeping a Hetzner Cloud server's public address

A server block whose hostnames resolve to its server's own public address keeps
that address for the life of the subscription. Hetzner calls such an address a
primary IP, and a primary IP with Hetzner's `auto_delete` setting on is deleted
with its server. A deleted address returns to Hetzner's pool, and another
customer can then draw it. That customer could obtain certificates for every
hostname still naming it, through a certificate authority's HTTP challenge, so
a replaced server has to come back on the same address.

`capabilities/hetzner/cloud` holds this rule. `cloud.New(token)` takes the
Cloud API token of the block's connection, which is the Hetzner Cloud project
the subscriber connected, and the request carries it in `d.Secrets`. Each call
finds the subscription's addresses by the Hetzner labels you pass, so those
labels must name the subscription. The constant
`observe.HetznerSubscriptionLabel` holds the key `mitstack.dev/subscription`
for that. No labels fail before any call, because an empty selector reaches
every address in the project.

The table names where each call belongs. The first two run inside your
`EnsureResources`, the method the handler calls on `subscribe` and `upgrade` to
make a subscription's resources stand, and the third in your `Delete`.

| Call | When to call it | What it does |
|---|---|---|
| `KeepPrimaryIPs(ctx, labels)` | First in `EnsureResources`, also while a server stands | Turns `auto_delete` off on each address that has it on, so an address made by an older release survives its server's next deletion |
| `PrimaryIPForNewServer(ctx, spec)` | Only when `EnsureResources` finds no server and creates one | Returns the address the last server left, or creates one with `auto_delete` off when the labels hold none |
| `DeletePrimaryIPs(ctx, labels)` | In `Delete`, after the servers are deleted | Deletes every address of the labels, and takes one Hetzner already removed as deleted |

Here is how a block calls them, as
[hcloud-docker-host](https://github.com/mitstack-eu/hcloud-docker-host) does.
`d` is the request's `contract.Desired`, and `name` and `location` are your
block's own:

```go
labels := map[string]string{observe.HetznerSubscriptionLabel: d.SubscriptionID}
ips := cloud.New(d.Secrets["hetzner"]["api_token"])
if err := ips.KeepPrimaryIPs(ctx, labels); err != nil {
	return nil, err
}
// With no server standing:
ip, err := ips.PrimaryIPForNewServer(ctx, cloud.PrimaryIPSpec{Name: name, Location: location, Labels: labels})

// In Delete, once the servers are gone:
err = ips.DeletePrimaryIPs(ctx, labels)
```

`PrimaryIPSpec` names the address to make: its `Name`, its `Location` and the
`Labels` every later call finds it by. The answer is a `PrimaryIP`, whose `IP`
is the address as text for your server's configuration. Your block creates its
server with its own Hetzner client and passes `ip.ID` as the server's
`public_net.ipv4`.

A `*cloud.Client`, the value `cloud.New(token)` returns, also makes servers
whose address dies with them, for a server no hostname names, such as a test's
scratch server. Its method `CreateServer(ctx, spec)` makes one, and returns it
as Hetzner first reports it, which may be before it has booted.
`Servers(ctx, labels)` lists the servers of the labels, and
`DeleteServers(ctx, labels)` asks Hetzner to delete them. A server is gone only
once Hetzner's delete action finishes. Both refuse no labels, as the address
calls do.

`ServerSpec` names the server to make:

| Field | What it holds |
|---|---|
| `Name` | The server's name in the project |
| `ServerType` | The Hetzner server type, such as `cx23` |
| `Image` | The image it boots, such as `ubuntu-24.04` |
| `Location` | The Hetzner location, such as `nbg1` |
| `UserData` | The cloud-init document it boots with |
| `SSHKeys` | The ids of keys in the project's SSH key store that root admits. Hetzner gives a server made with none a root password that must be changed at first login, so an SSH session that runs commands fails |
| `Labels` | The labels every later call finds it by, which must not be empty |

The client's `CreateSSHKey(ctx, spec)` registers a key in the project's SSH key
store and returns its `ID`, which `ServerSpec.SSHKeys` takes.
`DeleteSSHKeys(ctx, labels)` deletes the keys of the labels, and refuses no
labels too. `SSHKeySpec` names the key:

| Field | What it holds |
|---|---|
| `Name` | The key's name, which must be unique in the project |
| `PublicKey` | The public key in OpenSSH's one-line `authorized_keys` form |
| `Labels` | The labels `DeleteSSHKeys` finds it by, which must not be empty |

`PrimaryIPForNewServer` deletes nothing. An address still assigned to a server
answers an error naming both. The engine
[retries that error](handler.md#retries-and-the-idempotency-cache), and Hetzner
frees the address once its server is deleted. An address in another location
answers `handler.Refuse` with the class `primary-ip-elsewhere`, which the engine
reads as permanent, because Hetzner assigns an address only in its own location
and moving it would mean releasing it. Hetzner also refuses to delete an
assigned address with `must_be_unassigned`, so a `DeletePrimaryIPs` that runs
before its server is gone fails naming the address.

An address with `auto_delete` off stays in the subscriber's project until
something deletes it, so `Delete` must call `DeletePrimaryIPs`. A block that
serves through a load balancer, whose address no server holds, has no need for
this rule.

`capabilities/hetzner/cloud/cloudtest` holds a fake of the API's servers,
firewalls and primary IPs for your block's tests. `cloudtest.New(t, token)`
returns a `Fake` that keeps state and refuses what Hetzner refuses. That
includes a second server, firewall or primary IP under a name the project
already holds, which it answers with 409 `uniqueness_error`. `Fake.Drop`
deletes a server behind your block's back, so a test can watch the next
`EnsureResources` bring it back on the same address. `cloud.NewAt(fake.URL(),
token)` points the client at the fake. Set `Fake.Hook`, a
`func(http.ResponseWriter, *http.Request) bool`, to answer a request yourself,
as a fault does, and return true when it has answered.

Hetzner's API reference at
[docs.hetzner.cloud](https://docs.hetzner.cloud/reference/cloud#primary-ips)
describes each call.

## Waiting on a Hetzner Cloud action

Hetzner Cloud answers a call that changes a resource, such as creating a
server, with an action: Hetzner's record of that work, which runs until Hetzner
marks it a success or an error. Hetzner refuses a call on a resource with
`locked` while an action on it still runs, so a block waits for each action it
starts before its next call. Hetzner sends no signal when an action ends, so
the wait asks Hetzner again until it does.

`cloud.WaitForActions` is that wait for every Hetzner Cloud block. It takes the
request's context, your client's waiter, a few words naming what the actions
do, and the actions. The waiter is the function in your block's own Hetzner
Cloud client that asks Hetzner until the actions end, such as
`Client.Action.WaitFor` in hcloud-go, Hetzner's Go client. The waiter does the
asking, so the kit adds no timer of its own, as [the kit's wait
standard](maintainers.md#judging-the-waits-a-pull-request-adds) requires.
hcloud-go's waiter at v2.49.0 skips a nil action, so a call that may start
none needs no check of its own. Creating a primary IP is such a call, since
Hetzner may create an unassigned address with no action.

Here is how a block built on hcloud-go creates a server and waits on it, with
`client` the block's `*hcloud.Client`:

```go
res, _, err := client.Server.Create(ctx, opts)
if err != nil {
	return fmt.Errorf("creating server %s: %w", opts.Name, err)
}
return cloud.WaitForActions(ctx, client.Action.WaitFor, "server "+opts.Name+" to be created", res.Action)
```

The table gives what the call returns in each case.

| When | What `WaitForActions` returns |
|---|---|
| Every action succeeds | `nil` |
| Hetzner marks an action an error | `waiting for server web-1 to be created: server limit exceeded (server_limit_exceeded, 42)`, wrapping the client's error, so `errors.As` still reaches hcloud-go's `hcloud.ActionError` and its `Code` |
| The context ends while an action runs | An error that names what it waited for and wraps the context's error, so `errors.Is(err, context.DeadlineExceeded)` holds. hcloud-go words it `waiting for server web-1 to be created: context deadline exceeded: remaining running actions: [42]` when the context ends between asks, or with the error of the ask in flight, as `waiting for server web-1 to be created: Get "https://api.hetzner.cloud/v1/actions?id=42...": context deadline exceeded` |

In these errors, 42 is the id Hetzner gave the action. Test the context's end with `errors.Is`, since the wording depends on when the context ends.

The context bounds the wait, so it lasts no longer than the call it serves.
When the call's time runs out first, the call fails with that error, and the
engine retries it, as [Errors, refusals and
panics](handler.md#errors-refusals-and-panics) explains. How often the waiter
asks Hetzner is your client's own setting, such as hcloud-go's `WithPollOpts`,
and the kit gives one schedule for it.

### How often the waiter asks Hetzner

Each ask about an action is a call to Hetzner Cloud. It spends one call of
the budget that every operator on mitstack's address shares, as [Logging each
call a client makes](#logging-each-call-a-client-makes) explains. hcloud-go
v2.49.0 asks every half second by default, so an action that takes a minute
costs 120 calls. The kit's schedule, `cloud.PollBackoff`, waits longer the
longer an action runs. An action that ends within a second is seen at the
first ask, one that ends within three seconds at the second, and once an
action has run for fifteen seconds it costs four calls a minute.

The schedule waits one second before the first ask, then two, four and eight
seconds, and fifteen seconds before every later ask. An action that ends
after a minute is asked about at 1, 3, 7, 15, 30, 45 and 60 seconds, seven
asks in all.

A block hands the schedule to its hcloud-go client with one option, beside
the kit's HTTP client:

```go
client := hcloud.NewClient(
	hcloud.WithToken(token),
	hcloud.WithHTTPClient(cloud.HTTPClient()),
	hcloud.WithPollOpts(hcloud.PollOpts{BackoffFunc: cloud.PollBackoff}),
)
```

hcloud-go names each ask a poll, which gives `PollBackoff` its name. It calls
`PollBackoff` with the number of asks it has made so far, starting at zero,
and waits what it returns before the next ask.
`PollBackoff` has the shape of hcloud-go's `BackoffFunc`, a function from that
number to a wait, so the kit does not import hcloud-go. When an ask meets
a [rate-limit hold](#holding-calls-after-a-hetzner-cloud-rate-limit-refusal),
hcloud-go returns the hold's error at once and the wait ends.

The schedule lives beside the rate-limit hold in
`capabilities/hetzner/cloud/ratelimit.go`, and `poll_test.go` checks each
wait and the seven asks against hcloud-go's 120. The schedule and the hold
grow by one rule, `callhold.Grow` in `helpers/callhold`, which doubles a first
wait up to a ceiling: fifteen seconds for the schedule and an hour for the
hold.

## Telling a full location from another refused order

Hetzner Cloud refuses an order, such as a server create, when the location the
order names has no room for it. Asking again soon gives the same answer, so a
block that treats it as an ordinary failure has the engine repeat a create that
cannot succeed. The block refuses such an order instead, with
`handler.Refuse` and a message that names the location and tells the user to
choose another location or try again later. A refusal is final for that run,
so the engine does not retry it, and the user decides when to try again, as
[Errors, refusals and panics](handler.md#errors-refusals-and-panics) explains.

`cloud.NoCapacity` takes the error code of a refused order and reports whether
it means the location has no room. It holds for the two codes below and for
no other.

| Code | Why it counts |
|---|---|
| `resource_unavailable` | Hetzner gives it when a location has no capacity for the server type ordered |
| `placement_error` | hcloud-go v2.49.0 describes it only as "An error during the placement occurred", and blocks that create servers treat it as no capacity |

The check takes the code rather than the error, so the kit does not import
hcloud-go. A block built on hcloud-go reads the code from hcloud-go's
`hcloud.Error`:

```go
res, _, err := client.Server.Create(ctx, opts)
var apiErr hcloud.Error
if errors.As(err, &apiErr) && cloud.NoCapacity(string(apiErr.Code)) {
	return handler.Refuse("server-location-full", "%s has no room for a %s server; choose another location or try again later", opts.Location.Name, opts.ServerType.Name)
}
```

A block that calls Hetzner through the kit's own client, made with
`cloud.New(token)`, passes `cloud.ErrorCode(err)`. That function returns the
code of Hetzner's error answer as a string, or an empty string for any other
error, which `cloud.NoCapacity` reads as false. Each other code, such as `rate_limit_exceeded` or `server_error`, keeps the
handling the block gives it, and the check never moves an order to another
location. The check lives in `capabilities/hetzner/cloud/client.go`.

## Holding calls after a service refuses them for their rate

A service that refuses calls sent too fast expects the client to stop for a
while rather than send again at once. Hetzner Cloud refuses with HTTP `429`,
"too many requests", and an S3-compatible store with `503 SlowDown`.
`helpers/callhold` keeps that pause for every call made with one credential.
The pause covers every client of your block's operator, the program that
serves its lifecycle calls, as long as those clients share one
`*callhold.Holds`. The kit's Hetzner Cloud client is built on it, as the next
section describes, and so is the GitHub client's `Holds`.

`callhold.New(now, first, longest)` returns the holds. `now` is a
`func() time.Time`: `time.Now` in an operator, and a clock your test moves in
a test. A refusal holds the credential for `first`, and each refusal in a row
doubles the pause up to `longest`. A credential is named by
`callhold.KeyOf(credential)`, its SHA-256, so the holds never keep the
credential itself.

A service that takes its credential as a bearer token in the `Authorization`
header needs no transport of its own. `callhold.Transport` is an
`http.RoundTripper` that holds each token for you, given these fields:

| Field | Type | What it does |
|---|---|---|
| `Holds` | `*callhold.Holds` | The holds every client of your operator shares |
| `Next` | `http.RoundTripper` | Sends a call the hold admits, such as `http.DefaultTransport` or the call log's transport |
| `IsRefusal` | `func(*http.Response) (bool, error)` | Reads whether an answer below `500` is the service's rate-limit refusal. It closes the body of a refusal and leaves any other answer readable |
| `ResetAt` | `func(http.Header, time.Time) (time.Time, bool)` | Reads from a refusal's headers, given the time now, when calls may resume, and answers `false` when the headers name no time. A reset sooner than the doubled pause ends the hold early |
| `Limited` | `func(time.Time) error` | Turns the hold's end into your client's own error. The end is zero once a hold has ended and no call has yet shown the limit passed |

A held call returns the `Limited` error unsent. A call lost on the way, or
answered `500` or above, leaves the hold for the next call to test. For a
service that refuses with `429` and names its reset in a `RateLimit-Reset`
header as Unix seconds, the three functions read like this. The Hetzner Cloud
client in `capabilities/hetzner/cloud/ratelimit.go` is built the same way.

Make `Limited` return a `*callhold.Held`, or an error type of your own whose
`Unwrap` returns one. A `callhold.Held` names the `Service` and the hold's end
as `Until`. A zero `Until` means the hold has ended and no call has tested it
yet, and its message says so. It unwraps to a `*handler.Waiting` whose
`LookAgainAt` is the hold's end, so the handler answers the held step
`pending:true` with that time to look again. An error that wraps no
`*handler.Waiting` reads as a failure the platform retries at once, which
spends the limit again. The GitHub and Hetzner Cloud clients each return their
own `RateLimited`. It unwraps to a `callhold.Held`, and its own `Is` method
matches its package's `ErrRateLimited`.

```go
func isRefusal(resp *http.Response) (bool, error) {
	if resp.StatusCode != http.StatusTooManyRequests {
		return false, nil
	}
	return true, resp.Body.Close()
}

func resetAt(header http.Header, _ time.Time) (time.Time, bool) {
	secs, err := strconv.ParseInt(header.Get("RateLimit-Reset"), 10, 64)
	return time.Unix(secs, 0), err == nil && secs > 0
}

func limited(until time.Time) error { return &callhold.Held{Service: "Example", Until: until} }

var holds = callhold.New(time.Now, time.Minute, time.Hour)

var client = &http.Client{Transport: &callhold.Transport{
	Holds: holds, Next: http.DefaultTransport,
	IsRefusal: isRefusal, ResetAt: resetAt, Limited: limited,
}}
```

A service whose credential sits elsewhere, such as an S3-compatible store's
key pair, writes the transport itself. Your client's `http.RoundTripper` then
asks before each call and reports its answer. It asks with `holds.Admit`,
which returns a `call` when the hold lets the call out. It then reports what
the service answered with one of three methods of that `call`: `Answered` when
the service took it, `Refused` when it refused for the rate, and
`Inconclusive` when the answer says nothing of the limit. The numbered list
after the code says what each one does. The code below is the body of
its `RoundTrip(req *http.Request)` method, for a service that refuses with
`429`. The transport type holds the
`*callhold.Holds` as `holds`, the credential as `token`, and the transport
that sends the call as `next`. A held call returns a `*callhold.Held`, as
above:

```go
call, until, ok := holds.Admit(callhold.KeyOf(token))
if !ok {
	return nil, &callhold.Held{Service: "Example", Until: until}
}
defer call.Inconclusive()
resp, err := next.RoundTrip(req)
switch {
case err != nil || resp.StatusCode >= 500:
	return resp, err
case resp.StatusCode != http.StatusTooManyRequests:
	call.Answered()
	return resp, nil
}
_ = resp.Body.Close()
until = call.Refused(func(now, until time.Time) time.Time { return until })
return nil, &callhold.Held{Service: "Example", Until: until}
```

The refused answer is closed and dropped, so your client's caller sees only
the held error.

1. `Admit` lets a call out, or answers `ok` false with the time the pause
   ends, so your client returns at once and sends nothing.
2. Once the pause ends, `Admit` lets one call out alone to test it. Every
   other call is refused at once with a zero `until` until that call is
   answered. A zero `until` names no end, and a `callhold.Held` built with
   it says the pause is over but untested.
3. `Answered` ends the pause, since the service took the call.
4. `Inconclusive` keeps the pause for the next call to test. A lost call or a
   server failure says nothing of the limit. Deferred, it does nothing once
   `Answered` or `Refused` has run.
5. `Refused` starts the next pause and returns its end. Its function receives
   the current time and the end the doubling gives, and returns the end to
   keep, so a client can move it to a time the service names, such as a
   `Retry-After` header. The function runs while the holds are locked, so it
   must not call them. An end at or before the current time lets the next
   call out at once to test the limit.
6. Two calls sent close together can both be refused, when the second left
   before the first refusal arrived. The second refusal then starts no new
   pause. Its `Refused` keeps the pause the first one set and returns that
   pause's end, or the zero time once that end has passed.

A client for another service changes which answers count as what. An
S3-compatible store's client reads the body of each `503` and calls `Refused`
only when its code is `SlowDown`. Its function turns a `Retry-After` header's
seconds into `now.Add(time.Duration(secs) * time.Second)` and returns that as
the end. A `408` or a `429`, which some stores send while they still
throttle, is neither `Answered` nor `Refused`, so the deferred `Inconclusive`
keeps the pause.

`callhold.Grow(first, ceiling, n)` is the doubling on its own: `first` doubled
`n` times, never past `ceiling`, so an `n` of 0 gives `first`. The Hetzner
client's `PollBackoff`, the wait between its asks about a running action,
uses it.

The holds live in the operator's memory, so a restarted operator learns of a
limit again from its first refused call.

## Holding calls after a Hetzner Cloud rate-limit refusal

Hetzner Cloud answers `429 rate_limit_exceeded` once a token's budget of calls
is spent, and its API reference says the budget refills by one call a second.
[Logging each call a client makes](#logging-each-call-a-client-makes) explains
the token, its budget and Hetzner's two limits. A client that keeps calling
spends each call the moment it refills, so every block on that token keeps
meeting refusals. The kit's Hetzner Cloud client, the
`capabilities/hetzner/cloud` package this section calls `cloud`, therefore
holds a refused token's calls, so the budget refills before the next call goes
out.

The hold works in four steps:

1. The first refusal holds the token for one minute.
2. While the hold stands, a call on that token answers at once with a
   `*cloud.RateLimited` error and sends nothing. The call does not sleep.
3. When the hold ends, the next call goes out alone. Any answer but a refusal
   or a server failure ends the hold, and another refusal holds the token for
   twice as long, up to an hour. If that one call gets no answer, or a server
   failure of 500 or above, nothing is known of the limit, so the token stays
   held: the next call after it again goes out alone, and a refusal of that
   call still doubles the hold.
4. No hold ends later than the `RateLimit-Reset` time Hetzner sends with the
   refusal, a Unix time in seconds that names the second its whole budget is
   back. A refusal without that header,
   or with a time the operator's clock has already passed, takes the growing
   hold alone.

The hold covers one token. It keeps a SHA-256 hash of the token rather than the
token itself, and a refusal on one token never holds a call on another. The
limit per IP address spans every token whose calls come from that address, yet
a refusal for it holds only the token whose call met it. A call on another
token from the same address still goes out. Holds live in the operator's
memory, so a restarted operator learns of the limit again from its first
refused call.

`cloud.RateLimited` wraps a
[`handler.Waiting`](handler.md#errors-refusals-and-panics), so the handler
answers the lifecycle call as it answers `handler.Wait`. The status detail
names when the hold ends, in UTC:

```text
Hetzner Cloud refused this token's calls for its rate limit, so none is sent until 2026-11-19T20:01:00Z
```

The answer also names that time as `lookAgainAt`, as
[When a wait names its end](handler.md#when-a-wait-names-its-end) describes.
Once the hold has ended and no call has yet shown the limit passed, the error
names no end. That happens to a call made while the one call sent after the
hold has no answer yet, and to a call refused after another call's hold has
ended. Its status detail then reads:

```text
Hetzner Cloud refused this token's calls for its rate limit, and no call has shown the limit passed since its hold ended
```

| Where the held call was made | What the handler answers |
|---|---|
| `EnsureResources` or `Ensure`, on `subscribe` or `upgrade` | `pending: true`, with the hold's text as its status detail and each resource `EnsureResources` returned beside the error |
| `Delete`, on `unsubscribe` | `absent: false`, with the hold's text |
| An observer, on `subscribe`, `upgrade` or `validate` | `pending: true`, with that resource unknown and the secret outputs of each provided resource already observed present |
| An observer, on `unsubscribe`, including the observe a [removal wait](handler.md#errors-refusals-and-panics) makes | `absent: false`, with that resource unknown |
| [`PlanReplacements`](handler.md#what-the-handler-calls-for-each-call) or [`Converging`](handler.md#work-that-outlasts-one-call), on `validate` | `pending: true`, with every resource unknown |

When your code joins a held call's error with another failure, as
`errors.Join` does, the handler answers the failure, so the hold never hides
it.

Your code tells a held call apart with `errors.Is(err, cloud.ErrRateLimited)`.
`errors.As` into a `*cloud.RateLimited` gives its `Until`, the time the hold
ends, or the zero time when the error names no end.

`cloud.New` holds its calls already. A block whose own client is hcloud-go,
Hetzner's Go client, hands it the kit's HTTP client, so both clients meet one
hold per token:

```go
client := hcloud.NewClient(hcloud.WithToken(token), hcloud.WithHTTPClient(cloud.HTTPClient()))
```

hcloud-go sends a call again on its own when it reads Hetzner's
`rate_limit_exceeded` refusal. Through `cloud.HTTPClient` it never reads that
refusal, because the kit's client turns it into a `*cloud.RateLimited` error
before hcloud-go sees an answer. hcloud-go v2.49.0 sends a call again after an
error from its HTTP client only when that error reports a timeout. A
`cloud.RateLimited` reports none, so hcloud-go returns a held call's error at
once. `cloud.HTTPClient` gives up on a call after 60 seconds, the time limit
`cloud.New`'s client also sets, where the HTTP client hcloud-go builds by
default sets none.

A block that calls Hetzner Cloud through an HTTP client of its own sends those
calls through `cloud.HTTPClient()` as well, since a call that does not pass
through it is never held.

In a test, `cloud.NewHolds(now)` takes a `func() time.Time` your test controls
and returns a `*cloud.Holds` whose holds read the time from it. Its
`Client(fake.URL(), token)` and `HTTPClient()` call through those holds. A
`cloudtest.Fake` whose `Hook` sets a `RateLimit-Reset` header, a Unix time in
seconds, and answers `cloudtest.Refuse(w, http.StatusTooManyRequests,
"rate_limit_exceeded", message)` stands in for Hetzner's refusal, where
`message` is any text for the error body's `message` field. The hold
lives in `capabilities/hetzner/cloud/ratelimit.go`, built on
[`helpers/callhold`](#holding-calls-after-a-service-refuses-them-for-their-rate),
and `ratelimit_test.go` beside it proves each step above.

## Adopting a Hetzner dedicated server

`capabilities/hetzner/robot` calls Robot, Hetzner's webservice for dedicated
servers. `robot.New(user, password)` takes the Robot login as its two
arguments, which the block reads from its own connection, and stores it
nowhere else. The login reaches every
server of the Robot account, so a block's README names that reach as a limit.
The calls follow the shapes and timings Robot answered on a live trial,
recorded in the workspace note
[Talos on a Hetzner Robot server behind a vSwitch gateway](https://github.com/mitstack-eu/mitstack-workspace/blob/main/product/knowledge/2026-10-28-talos-on-a-hetzner-robot-server-behind-a-vswitch-gateway.md).

| Call | What it does |
|---|---|
| `Name(subscriptionID)` | Gives the name a block adopts a server under: `robot.NamePrefix` and the whole subscription id, lowered, with any character outside a-z and 0-9 written as a hyphen, such as `mitstack-sub-0123456789ab` |
| `Adopt(ctx, number, name)` | Names a ready server, whose name begins with `robot.NamePrefix`, and refuses one that is cancelled, absent, without a firewall or named by another subscription, before any write |
| `Adoptable(ctx, number, name)` | Makes every refusal `Adopt` makes before its write and writes nothing, so a caller can refuse a server before its first write of another kind |
| `Release(ctx, number, name)` | Acts only while the server carries `name`. It clears the rescue activation and deletes the Robot keys whose names start with `name` and a hyphen, opens the firewall to all traffic, and then clears the server's name. It waits on no firewall change. While Robot still applies one, and right after it writes the open firewall, it keeps the name and returns a `*robot.Settling`. That error means Robot is still applying a change, and a later call will find it done. The kept name lets that later call still find the server as this subscription's own. A later call that reads the open firewall applied clears the name and returns nil |
| `Couple(ctx, name, number)` | Finds or creates the vSwitch `name` on the lowest free VLAN and waits until Robot reads the server ready on it, which took under three minutes on the trial. Two instances of an operator that create it at the same moment may leave two vSwitches of that name, so every call uses the one with the lowest id, the oldest. When Robot refuses one of the two creates, both calls use the vSwitch of the other. The block itself puts its Cloud network on the oldest. A call after that cancels each younger one, unless it is in use: it holds a server, a Cloud network, or a subnet of public addresses booked at Hetzner. The call then ends in a refusal of the class `ambiguous-vswitch` and leaves it for a person to judge. A younger one stays when no later `Couple` or `Begin` of the rescue helper runs |
| `VSwitchesNamed(name, all)` | Picks from `all`, which `ListVSwitches(ctx)` answers with every vSwitch of the account, those named `name` that are not cancelled, the oldest first. A block puts its Cloud network on the oldest, and at a removal calls `CancelVSwitch` on every one |
| `Uncouple(ctx, id, number)` and `CancelVSwitch(ctx, id)` | `Uncouple` takes the server off once, whether Robot reads it `ready` or `failed`, and returns a `*robot.Settling` until Robot stops listing it, which took 152 seconds. While Robot refuses the change with `VSWITCH_IN_PROCESS`, because it still applies another update of the vSwitch, it returns a `*robot.Settling` too. The block calls it again on a later request until it returns nil. `CancelVSwitch` then cancels the vSwitch, and answers nil for one that is already cancelled or gone |
| `WriteFirewall(ctx, number, fw)` | Waits out an earlier change, writes the firewall and waits until Robot reads it settled, which took 62 to 131 seconds. Each of the two waits gives up after five minutes, so a call under `context.WithoutCancel` still ends. The call then fails naming each field Robot reads back otherwise than written: the status, `filter_ipv6`, `whitelist_hos`, the input rules and the output rules. It never sends Robot's two internal mail-port rules back, since Robot keeps them ahead of every write |
| `OpenRescueWindow(ctx, number, installer)` | Adds one rule admitting SSH from the installer's address alone and admits Hetzner's own services. The function it returns writes back the firewall it found, under the context you give it. Take that context from [`claim.CleanUp`](#cleaning-up-after-a-call-ended), so that a copy that lost its claim writes nothing back |
| `NewRescueKey()` and `BootRescue(ctx, number, keyName, key)` | Mints a one-time ed25519 key, registers it and resets the server into a rescue system that admits that key alone |
| `ArmRescue(ctx, number, keyName, key)` | Registers the key and activates the rescue system for it, as `BootRescue` does, but resets nothing, so the server boots that system only at its next reset |
| `LeaveRescue(ctx, session)` | Clears any activation Robot still holds and deletes the key, so the next reset boots the disk |

A rescue boot answers the host keys Robot names in `RescueSession.HostKeys`.
On the trial Robot named none, so a client cannot tell the rescue system from
an impersonator on the path to it. A block therefore sends that session no
secret, and its secrets reach the disk by a channel an on-path attacker cannot
impersonate.

`Installer.Install(ctx, target, handOff)` runs the whole install of one
dedicated server, from adoption to the reset that boots the written disk. It
refuses a server outside `robot.Locations`, fsn1, nbg1 and hel1, where a
vSwitch reaches a Cloud network. It then adopts the server, couples its
vSwitch, writes the target's firewall and boots the rescue system.

Over the rescue session the install runs the block's own rescue script twice,
each time as `bash -s -- <step> <arguments>` with the script on its standard
input. The first argument names the step, and the script handles two:

- `read` takes no other argument and prints the hardware, one fact a line:
  `efi yes` or `efi no`, `mac <address>` for the network card the default
  route leaves by, and `disk <name> <serial> <size>` for each disk. The
  install chooses the disk whose serial sorts first, and refuses a server
  where no disk has a serial.
- `write` takes, in this order, the VLAN, the server's vSwitch address with
  its prefix, the vSwitch gateway, the short-lived server's address, its port,
  the `sha256//` hash of its TLS key and the chosen disk's serial. The
  install matches each against a pattern before it sends them. The script
  fetches the secret from the short-lived server over the vSwitch, checks
  the hash and writes the disk.

Either step fails by exiting non-zero. The install's error then ends with the
end of what the step printed, if it printed anything. Between the two steps,
`handOff` renders the short-lived Cloud server for the hardware `read`
reported, and the installer's `Cloud`, the Hetzner Cloud calls the block
supplies, creates it on the vSwitch. Whether the hand-off succeeds or fails,
the install deletes the short-lived server and the rescue key, restores the
firewall and resets the server into its disk.

An install takes longer than a subscribe waits, so a block runs it in the
background. Give it the context of
[`claim.CleanUp(ctx, limit)`](#cleaning-up-after-a-call-ended), where `ctx` is
the handler's context and `limit` is longer than an install. A copy that loses
its claim on the job in the middle of such an install sends Robot and the Cloud
nothing more, since another copy may already work on the same server. Under a
plain `context.WithoutCancel(ctx)` the install itself would go on, and only its
clean-up would end with the claim. A copy that lost its claim leaves what stood
at that moment:

- The dedicated server may still run the rescue system, with SSH open to the
  installer's address. The next `Install` call deletes the old rescue key,
  writes the target's firewall and boots the rescue system again.
- The short-lived server may still run, and it holds the secret. No kit code
  finds it again. Give it a name your block can work out from the
  subscription, and delete a server of that name before `handOff` returns a
  new one, and when the subscription is deleted.

Sometimes the block's own process must never hold the secret the short-lived
server serves. A cluster's join keys are one such secret, since they stay on
the cluster's control-plane nodes once it is installed. The block then has
the short-lived server created by something that holds the secret, such as a
Kubernetes Job running inside the cluster, and the install takes two rescue
boots:

1. `Installer.Read(ctx, target)` runs the install's steps up to the hardware
   `read`. It then cleans up as `Install` does: it deletes the rescue key,
   restores the firewall and resets the server into its disk, writing
   nothing to it. It returns a `robot.Reading` with the hardware, the vSwitch
   VLAN and the location. None of them is secret, so the block passes them to
   whatever creates the short-lived server.
2. The block learns that the server is running however it chooses, for
   example by finding it in a Cloud server list, and calls `Install` again.
   This second call boots the rescue system and reads the hardware again.
   The block keeps the `Reading` the first call returned, and its `handOff`
   compares the `hw.MAC` it is given with that reading's MAC, since the
   server's secret was rendered for that card. On a mismatch, `handOff`
   returns the server's Cloud ID in `Standing` together with an error.
   In a one-boot install, `handOff` puts the server it renders in the
   `Server` field of its `robot.HandOff`. Here it sets `Standing` to the
   running server's Cloud ID instead, with the port the server serves on and
   the `sha256//` hash of its TLS key, and `Server` is then ignored. The
   `Install` call creates no server. It reads the running server's address
   through the installer's `Cloud`, writes the disk from it, and deletes it
   whether the write succeeds or fails.

The block answers for the running server, which something else made on its
behalf, until `handOff` returns the server's ID in `Standing`. From that
moment the `Install` call deletes the server, whether `handOff` returned a
nil error or an error beside it. When the `Install` call fails before
`handOff` returns, at the rescue boot or the read, it leaves the running
server alone, for the block to delete or to hand to its next `Install` call.

`Install` refuses a nil `handOff` before any Robot call.

The kit's module holds no SSH client. `Installer.Dial` opens the session, and the module
`github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/rescuessh`
provides one: `rescuessh.Config{Script: script}.Dial` accepts only a host key
Robot named, and any key when Robot named none, and it runs nothing but the
script. The session's `Run` returns the end of the script's output, the last
whole lines that fit 64 KiB, even when the script fails or the context ends
first. `Run`'s error quotes none of that output, so scrub the output before
you report it if your script can print a secret. A last line longer than
64 KiB leaves no output at all, since a line cut at its start could lose the
words your scrub looks for. `rescuesshtest.New(t, admit)` is a fake rescue
system for a block's tests, which runs each command with bash and admits a
client key while `admit` returns true for it.

Robot's documentation at
[robot.hetzner.com/doc/webservice](https://robot.hetzner.com/doc/webservice/en.html)
limits each call per hour. It allows `GET /server/{number}` 200 times an hour,
and `GET /firewall/{number}`, `GET /vswitch` and `GET /vswitch/{id}` 500 times.
Past a limit Robot answers `403 RATE_LIMIT_EXCEEDED`, and after three failed
logins it blocks the calling address for ten minutes. While a subscription
settles, the platform calls the block again every few seconds, as
[Work that outlasts one call](handler.md#work-that-outlasts-one-call)
describes. The client therefore answers a repeat read from its last answer. A
read of a server, the vSwitch list, a vSwitch or a firewall answers the same
read for `robot.ReadWindow`, one minute, which keeps each at 60 reads an hour.
Every client of the same login in the process shares those answers, and no
other login reads them. A write drops the answers it changes.

`Adopt`, `Release`, `Couple`, `Uncouple`, `WriteFirewall` and
`OpenRescueWindow` read Robot afresh, so they never act on an earlier answer.
Each of them writes, so call it only when a write is due rather than on every
call the platform sends. A client's `ReadWindow` field set to zero sends every
read to Robot, and its `Now` field is the clock the window is judged by, which
a test sets to move time.

A `403 RATE_LIMIT_EXCEEDED` answer matches `errors.Is(err,
robot.ErrRateLimited)`, and no other answer does. It passes once Robot's
hourly allowance refills, so a block waits it out instead of failing, for
example by returning `handler.Wait` from `EnsureResources` or `Ensure`, as
[Errors, refusals and panics](handler.md#errors-refusals-and-panics)
describes. The client keeps that answer for the read window too, so it does not
ask Robot again in the meantime.

`robottest.New(t)` is a fake of the webservice for a block's tests. It lists
the internal rules ahead of the rules a write sent, reads a firewall `in
process` once after each write, clears a rescue activation once it boots it,
and lists a server joining or leaving a vSwitch as `in process`.
`fake.Client()` returns a client logged in to it that sends every read to the
fake, so a test that changes the fake reads the change at once.
`fake.ClientAt(base)` returns the same client sent to `base` instead, such as
a proxy the test puts in front of the fake. `fake.Calls(method, path)` counts the requests sent, and
`fake.SetRateLimited(true)` answers every request `403 RATE_LIMIT_EXCEEDED`
until it is set false.

A test can also prove that no call waits on Robot, by counting polls. Here a
call means one call of the code under test, such as one call of the helper's
`Begin`, described below. A poll is
a second read, within one call, of a firewall or a vSwitch that an earlier
read of that call found in process. `fake.NewCall()` marks the start of a
call, and `fake.Polls()` returns every poll counted since the fake was made,
so a test compares it before and after a call. `fake.Settle()` applies every
firewall and vSwitch change still in process, as the minutes between two
calls do. The fake's fields `SettleReads` and `JoinReads` set how many reads a
firewall write and a vSwitch join stay in process. Left at zero, each stays in
process for one read.
`fake.PutVSwitchServer(id, number, status)` lists a server on a vSwitch as
`ready`, `in process` or `failed`. While a server of a vSwitch is in process,
the fake refuses any join or leave on it with `VSWITCH_IN_PROCESS`, as
Robot's documentation says it does.
`fake.CoupleVSwitch(id, network)` lists a Cloud network on a vSwitch, which is
what Robot does once your block gives that network a subnet for the vSwitch.
`fake.BookVSwitchSubnet(id, ip)` lists a booked subnet on it, and
`fake.ForgetVSwitch(id)` drops it, as if Robot no longer held it. The fake
lists the youngest vSwitch first, since Robot documents no order. A test with
two vSwitches of one name therefore catches a block that takes the first one
listed instead of the oldest.

The fake accepts a second vSwitch on a VLAN that another one holds. Robot
documents the refusal `VSWITCH_VLAN_NOT_UNIQUE` for a change to a vSwitch and
for a server added to one, and says nothing about a create. What Robot really
answers to such a create is unknown, so test your block both ways:
`fake.RefuseTakenVLAN = true` makes the fake refuse the second one.

### Running the rescue script from a helper server

A dedicated server's rescue system is the small Linux system Robot boots it
into over the network, from which a block reads the hardware and writes a
disk. `Installer` logs in to it over SSH from the block's own process, so the
operator must be able to reach every customer's server. `robot.Helper` runs
the same kind of step without that. A helper, a small Cloud server in the
customer's project and the server's location, logs in for the operator. It
runs one step of the block's rescue script and deposits what the step printed
in a mailbox on the platform, a slot that takes one upload and is read once.
The operator takes the deposit on a later call. It never opens a connection
to the server or to the helper.

A `robot.Helper` holds four things:

- `Robot` is the Robot client, as for `Installer`.
- `Cloud` is the block's own implementation of `robot.HelperCloud`, which
  creates and deletes helpers in the customer's project. Its `CreateHelper`
  gets a `robot.HelperServer`: the helper's name, location and start-up
  script, and in `Outbound` the exact IPv4 addresses and TCP ports the helper
  may reach. It gives the helper a Cloud firewall that admits nothing inbound
  and only those outbound, and returns the server's id and its public IPv4
  address. When it fails after the server exists, it deletes the server
  before it returns. Its `DeleteHelper` deletes the server by id, and returns
  nil for one already gone.
- `Mailboxes` is a `mailbox.Platform` from `helpers/mailbox`. Each request
  the platform sends carries the platform's address and the operator's
  short-lived callback token for this subscription, and
  `events.PlatformFrom(ctx)` returns both as `base` and `token`.
- `Script` is the block's rescue script, which the helper runs as
  `bash -s -- <args>` on the rescue system. Whatever it prints to its
  standard output and error is the step's output, and its exit status is the
  step's status.

```go
base, token, err := events.PlatformFrom(ctx)
if err != nil {
    return err
}
h := robot.Helper{
    Robot:     client,
    Cloud:     helperCloud,
    Mailboxes: mailbox.Platform{BaseURL: base, Subscription: subscriptionID, Token: token},
    Script:    rescueScript,
}
```

Here `client` is the block's Robot client, `helperCloud` its `HelperCloud`
and `rescueScript` the bytes of its rescue script.

A step spans two or more requests, since one request ends long before the
step does:

1. `Begin(ctx, target, args...)` starts the step and returns a
   `robot.Pending`, the ids of the helper and the mailbox. `target` is a
   `robot.Target`: the server's number in `Server`, the name Robot shows for
   it in `Name`, the vSwitch it joins in `VSwitch`, its address on the
   vSwitch subnet in `Address`, and in `Firewall` the Robot firewall it keeps
   once the step ends. `args` go to the script, the first naming the step,
   such as `read`. Before any write, `Begin` refuses a
   server outside fsn1, nbg1 and hel1, the `robot.Locations`, and every
   server `Adopt` refuses, such as one another subscription named. It also
   refuses an argument holding anything beyond letters, digits and
   `._:/+=@-`.

   `Begin` then works in stages, since one request ends long before Robot
   applies a change: it adopts the server, couples its vSwitch and writes
   the target's firewall. Each stage reads Robot afresh, so a stage whose
   change already landed writes nothing again. When a stage writes a change
   Robot still has to apply, or finds one still applying, `Begin` returns an
   error that `errors.As` reads as a `*robot.Settling`, and an empty
   `Pending`. Robot refusing the vSwitch change with `VSWITCH_IN_PROCESS`
   counts as a change still applying. The block treats that as a wait and
   calls `Begin` again on a later request, such as after returning
   `handler.Wait`, which asks the platform to call the block again later.
   No call waits on Robot, and each writes at most one change Robot
   applies, so every call ends within seconds. Nothing in the `robot`
   package bounds how many calls answer `*robot.Settling`, so a block that
   needs a limit keeps the time of the first one and gives up past it. A
   server Robot reads `failed` on its vSwitch is an error naming that
   status, since no later call would find it ready.

   The first call that finds the target's firewall already applied goes on
   to launch the step in that same call. It registers
   a one-time key and activates the rescue system for it, which the server
   boots only at its next reset. Next it opens a mailbox and creates the
   helper, whose outbound rules admit the rescue system's SSH port and the
   port of the mailbox's upload address. It reads the server's name once
   more and refuses with the class `server-taken`, resetting nothing, when
   another subscription named it since. Then it resets the server into the rescue
   system and writes a firewall admitting SSH from the helper's address
   alone. It does not wait for Robot to apply that firewall, which took up
   to 131 seconds on the trial, because the helper's login tries up to sixty
   times. Those tries span ten minutes only when each one times out, so only
   the live Update shows the login outlasts a 131-second wait.

   A helper the Cloud refuses, such as one past the project's server limit,
   resets nothing, and the error `Begin` returns wraps the Cloud's own. The
   server then stays adopted, coupled and behind the target's firewall.

   `Begin` returns a filled `Pending` in two cases. A launch that succeeds
   returns it with no error. A launch that fails and whose clean-up also
   fails returns it beside an error holding a `*robot.CleanUpFailed`, and
   then the `Pending` says what the clean-up left. Every other error comes
   with an empty `Pending`. The block keeps a filled `Pending` somewhere a
   later request reads, such as a label on its own resources. Its
   `Prepared` field says whether this
   subscription adopted the server, so its clean-up restores the target's
   firewall. Its `Booted` field says whether the server was reset into the
   rescue system and so still needs a reset back into its disk.
2. `Finish(ctx, target, pending)` returns `(output string, done bool, err
   error)`. While the mailbox waits, it returns `done` false and changes
   nothing, and the block calls it again on a later request, such as after
   returning `handler.Wait`. Once the helper has deposited, it returns `done` true and what
   the step printed, or a `*robot.StepFailed` holding the exit status and
   output. Status 255 means the helper itself failed, such as a login that
   was refused, or a rescue system whose key differs from every one Robot
   named. When the platform holds no deposit, because the mailbox expired
   empty, it returns `done` true with an error. Whenever `done` is true it
   has already cleaned up.

Cleaning up deletes the helper and the mailbox and clears the rescue boot
and its key. For a `Prepared` step it also writes the target's firewall back
without waiting for Robot to apply it, and for a `Booted` one it resets the
server into its disk. While Robot reads the firewall `in process`, the
clean-up writes nothing and fails with `Left` still `Prepared`, so a later
`Abandon` writes the firewall back. The clean-up holds back even when that read
already lists the target's own rules. Robot's documentation does not say
whether a read during a change lists the rules from before the change or after
it.

`Abandon(ctx, target, pending)` does the same for a step the block gives up
on, and a repeat call once Robot applied the restored firewall returns nil.
A block that lost its `Pending` passes
one with `Prepared` and `Booted` set, since the lost step may have left the
server in rescue. A `Pending` with no `Helper` or `Mailbox` deletes no
helper and closes no mailbox, so the block deletes a helper it lost track of
itself. A `Begin` whose launch fails cleans up before it returns. A `Begin`
whose stage fails returns the error alone. The name, the vSwitch and the
firewall that earlier calls wrote stay, so `Release` and `Uncouple` undo them
when the block lets the server go.
When a clean-up fails, `Begin`, `Finish` and `Abandon` return a
`*robot.CleanUpFailed`, whose `Left` is the step as the clean-up left it.
The block records `Left` and calls `Abandon` with it again. `Left` owes no
reset once the clean-up's own reset landed, so the retry never resets a
server that already booted its disk, such as one whose new system was just
written. A clean-up that cannot clear the rescue boot resets nothing, since
the reset would boot the rescue system again, and `Left` still owes it.

Every clean-up reads the server's name straight from Robot before it touches
the boot or the firewall. What it does next depends on that name:

| The name now | The clean-up |
|---|---|
| `target.Name`, or empty as `Release` leaves it | Cleans up in full, as above |
| Another name, given by the owner to a `Prepared` or `Booted` server | Closes what the step opened, and never resets |
| Any name but another subscription's, on a `Pending` the block marked `Taken` | Closes what the step opened, and never resets |
| Another subscription's name, which begins with `mitstack-` | Leaves the server alone |

Closing what the step opened means two writes. The clean-up clears the rescue
boot, so the owner's next restart boots the disk. That also clears a rescue
boot the owner armed in the meantime. It then takes the `rescue ssh` rule out
of the firewall, so the helper's old address no longer reaches port 22, and
leaves every other setting there as it is. The step also let Hetzner's own
services through the firewall, and that stays on.

An owner can also take a server back by clearing its name, which looks the same
as a release. A block that can tell the two apart, for example because the
server also left its vSwitch, sets `Taken` on the `Pending` it hands to
`Abandon`.

When a `Booted` server was taken, the clean-up fails with a refusal of the
class `server-taken`, and `Left` still owes the reset. The server may still
run the rescue system, and the refusal tells its owner to reset it in Robot. A
block should stop retrying on that class.

When Robot does not answer the read, nothing is reset and `Left` still owes
the rest. When the account no longer holds the server, nothing is left to
clean there. A rename in the moment between the read and the reset is not seen.

A `Begin` whose clean-up failed returns `Left` as its `Pending`, and `Finish`
still returns what the step printed.

A copy that loses its claim on the job in the middle of a step sends Robot and
the Cloud nothing more, so that it never disturbs the copy that gets the job
next. That clean-up is then left to the next call. The same holds for a step
that runs into its call limit. What the next call does depends on where the
step was cut off:

- During `Begin`, the block has no `Pending` of the step. It first deletes the
  helper that `Begin` left, which it finds by the labels it gave its helpers.
  Then it calls `Begin` again, which needs nothing from the cut-off one.
  `Begin` deletes the old key, clears the old rescue activation, writes the
  target's firewall and starts the step again. If this `Begin` fails before its
  own reset, a server that the first one had reset stays in the rescue system.
  `Abandon` with `Prepared` and `Booted` set puts it back on its disk.
- During the clean-up of `Finish` or `Abandon`, the block still has the
  `Pending` it recorded, and calls `Abandon` with it. `Finish` has taken the
  step's output out of the mailbox by then, and no answer of the copy carried
  it, so that output is lost. A block that needs it begins the step again.

The list below says what the user finds until that next call. It comes from
reading the kit's code and Hetzner's documentation. The tests show the calls
the kit sends to a fake of Robot and the Cloud. No install on a real server was
cut off to try it.

- A server that was already reset stays in the rescue system, so what runs on
  its disk is down. Hetzner's documentation says an activation counts for one
  boot, so a reset by hand starts the disk again. A server that was not reset
  yet runs on, and a restart within 60 minutes boots the rescue system.
- The helper powers itself off after 20 minutes at most, and is not deleted.
  Hetzner charges for it until it is.
- The server's firewall holds the target's rules, and Hetzner's own services
  are admitted if the target admits them. A step cut off after its last write
  also left a rule that admits port 22 from the helper's IPv4 address alone,
  and admits Hetzner's own services whatever the target says. Both stay until
  the next call writes the firewall. Apart from those services, no other
  address reaches the login if the target's own rules admit no port 22 and it
  filters IPv6. The kit does not check either.
- The rescue system takes a login with the step's one-time key, whose private
  half exists only on the helper and in the start-up script the Cloud keeps
  for it. Robot also names a root password for the rescue system, which the
  kit neither reads nor keeps. Hetzner's documentation does not say whether
  it works beside a key.
- Once the helper is deleted, Hetzner may give its address to somebody else.
  From then until Robot has applied the next firewall, that person could
  reach the login, and would still need the key or the password. A clean-up
  that runs to its end has the same short gap, since it deletes the helper
  before it writes the firewall back.

The helper holds the one-time key for at most 20 minutes, since it powers
itself off then whatever its script does. The platform issues the mailbox's
upload token when `Begin` opens it, and `Begin` hands it to the helper in its
start-up script. The token works for the mailbox's 15 minutes, and for one
deposit only. The helper hands a refused deposit to curl's own retries,
whose wait doubles after each refusal, from one second. curl starts no new
wait once half a minute before the mailbox's expiry has passed, though the
try after its last wait can land after the expiry and be refused. A
refusal lasting about eight minutes can therefore lose the deposit. `Finish`
then finds the mailbox expired empty, cleans up and returns an error, and the
block can begin the step again. The helper powers off after its last try.

It checks the rescue system's host key against the MD5 or SHA256
fingerprints Robot named. When Robot named none, it accepts the first key
the rescue system presents, so another machine could pose as it. A block
therefore sends such a session no secret, and checks the deposit before it
acts on it, as `robot.ParseHardware` refuses a `read` output that lacks a
line it needs.

A deposit keeps the end of the step's output, within the mailbox's 4096
bytes. The helper passes the upload token to curl on standard input, so the
token never shows in its process list. `robot.ParseHardware` reads a `read`
step's output into a `robot.Hardware`.

`helpers/mailbox` works on its own too, for any helper that hands its
operator one result. `Platform.Open` returns a `mailbox.Box`: its `ID`, the
`UploadURL` and `UploadToken` the helper deposits with, its `ExpiresAt`, and
in `Addresses` the upload host's IPv4 addresses, which the helper's firewall
admits. `Take` returns the deposit and whether one arrived, and deletes the
mailbox once it has. `Close` deletes a mailbox early, so its upload token
dies at once, and returns nil for one already gone. `Take` of a mailbox that
has expired, was taken or was closed returns `mailbox.ErrMissing`.

`helpers/mailbox/mailboxtest` fakes the platform's mailbox routes for tests.
`New(t, subscription)` serves them on a test server. `NewHandler` returns
them as an `http.Handler`, for a stand-in of the platform that serves other
routes too.

## Listing what an S3-compatible bucket holds

A block that reads backups or other files from an S3-compatible store, such as
Scaleway Object Storage or Hetzner Object Storage, lists them through
`capabilities/s3store`. Its client only lists. It has no call that writes,
deletes or presigns, and a test in the package fails if one is added.

The package is the Go module
`github.com/mitstack-eu/block-kit/capabilities/s3store`, released by its own
tags such as `capabilities/s3store/v0.1.0`. It is a module of its own because
it builds on the AWS SDK for Go, whose S3 client signs each call, and the kit's
main module takes no such dependency. A block requires it beside whatever kit
release it builds on.

This program lists every object under one prefix and the folders at the
bucket's top. It reads the bucket's name from `BUCKET`, the key pair from
`ACCESS_KEY` and `SECRET_KEY`, and the prefix to list from `PREFIX`. It is set
for Scaleway's Paris region, and another store needs its own `Endpoint` and
`Region` in place of those two lines:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/mitstack-eu/block-kit/capabilities/s3store"
)

func main() {
	store, err := s3store.New(s3store.Config{
		Endpoint:  "https://s3.fr-par.scw.cloud",
		Region:    "fr-par",
		Bucket:    os.Getenv("BUCKET"),
		AccessKey: os.Getenv("ACCESS_KEY"),
		SecretKey: os.Getenv("SECRET_KEY"),
	})
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()

	objects, err := store.List(ctx, s3store.Query{Prefix: os.Getenv("PREFIX")})
	if err != nil {
		log.Fatal(err)
	}
	for _, o := range objects {
		fmt.Println(o.Key, o.Size, o.LastModified)
	}

	folders, err := store.ListFolders(ctx, "", "/")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(folders)
}
```

The client addresses the bucket by path, as in
`https://s3.fr-par.scw.cloud/backups`, so a bucket name holding a dot still
matches the store's certificate. `New` refuses an endpoint that is not https,
or that carries a user, a path or a query, and its refusal names neither the
endpoint nor a key.

### What each call returns

`List` returns every object under `Query.Prefix`, each with its key, its size
in bytes and the time it was last written. It follows the store's pages, which
hold at most 1,000 objects each, until the last one. `Query.StartAfter` starts
the listing after that key, so a block that knows its newest backup reads only
the ones written after it. A prefix holding no object returns an empty list
and no error. A page the store marks as cut short, but with no continuation
token or with a token the listing already sent, fails the listing rather than
returning part of it or asking for the same pages forever.

The client sends each call only to the endpoint it was given. A store that
answers with a redirect fails the listing, so a signed call never reaches
another host.

`ListFolders(ctx, prefix, delimiter)` returns the folders directly under
`prefix`, each ending in `delimiter`, and no object. Over a bucket holding
`db-1/base/2026-11-26/data.tar` and `db-1/base/2026-11-27/data.tar`, the call
`ListFolders(ctx, "db-1/base/", "/")` returns `db-1/base/2026-11-26/` and
`db-1/base/2026-11-27/`.

`ListUpTo(ctx, query, pages)` returns `(objects, more, err)`, and
`ListFoldersUpTo(ctx, prefix, delimiter, pages)` returns `(folders, more, err)`.
Each reads at most `pages` pages, one call each, and `more` is `true` when the
store holds more past the last page read. A block with a call budget for each
health check uses them, so a folder of any size costs it a known number of
calls. Over a prefix holding 2,500 objects, `ListUpTo(ctx, query, 2)` returns
the first 2,000 in key order and `true`. A `pages` below 1 returns an error,
and no call is sent.

Within one pass of the handler's observers, each listing is read once. All four calls read
through `reqcache.Viewed`, as [Reading each thing once in a
request](#reading-each-thing-once-in-a-request) describes. A second `List` of
the same prefix and start key, with the same access key at the same endpoint
and bucket, returns the first one's answer and sends nothing. `ListUpTo` and
`ListFoldersUpTo` are cached under their page limit as well, so a listing of
one page never answers a listing of two, nor the whole listing of its prefix.
Outside a pass, a call lists afresh each time, as does any call whose context
carries no request cache.

### What a call logs and what a refusal says

Each call the store answers writes one `calllog` line, as [Logging each call a
client makes](#logging-each-call-a-client-makes) describes, naming the
subscription the call serves:

```text
calllog: subscription=sub_0123456789ab resource=- check=- method=GET host=s3.fr-par.scw.cloud route=/backups answer=200 ms=84
```

When the store refuses a listing, the error is an `*s3store.Error` holding the
answer's status, the store's code, such as `AccessDenied`, and its message.
The access key and the secret key are scrubbed from the message, even when the
store's answer quotes them, and no key ever reaches a log line.

### When the store asks the client to slow down

A store answers `503 SlowDown` when an access key sends calls faster than it
allows. The client then pauses every call made with that access key, in every
client the operator holds, through the kit's shared hold described in [Holding
calls after a service refuses them for their
rate](#holding-calls-after-a-service-refuses-them-for-their-rate):

1. The first SlowDown pauses the key for 30 seconds.
2. While the pause stands, a call with that key answers at once with an
   `*s3store.SlowDown` error and sends nothing.
3. When the pause ends, the next call goes out alone. Any answer below 500
   ends the pause, except `408` and `429`, which some stores send while they
   still throttle. Another SlowDown pauses the key for twice as long as the
   pause before it, up to 15 minutes. A call that gets no answer, a server
   failure, a `408` or a `429` keeps the key paused for the next call to
   test.
4. A `Retry-After` header in seconds on the SlowDown sets the pause to that
   long instead, shorter or longer than steps 1 and 3 would set it, up to 15
   minutes.

A call with another access key still goes out during the pause. The SDK never sends
a call again on its own, so a paused call is told when to come back instead
of adding to the load the store asked to shed.

`s3store.SlowDown` carries one field, `Until`, the time the pause ends. It
wraps a [`handler.Waiting`](handler.md#errors-refusals-and-panics), so the
handler answers the lifecycle call as pending, with `lookAgainAt` set to
`Until`. `lookAgainAt` is the field of a pending answer that tells the
platform when to call the block again. A call that another call's SlowDown
refused just as that pause ended carries an `Until` holding Go's zero time,
and its answer then has no `lookAgainAt`, so the platform calls again on its
usual schedule. Your code tells a paused call apart with
`errors.Is(err, s3store.ErrSlowDown)`, and `errors.As` into a
`*s3store.SlowDown` gives its `Until`. The pause itself lives in
`helpers/callhold`, the kit's shared hold for calls a service refuses for
their rate. `capabilities/s3store/slowdown.go` decides which answers
are a SlowDown and how a `Retry-After` moves the pause's end, and
`slowdown_test.go` beside it proves each step above.
