# Serving lifecycle calls with the handler

This page is for a block author wiring an operator with the kit's `handler`
package. It shows how you build a handler, what the handler checks before your
code runs, what it calls for each lifecycle call, how it answers errors and
retries, and what its answer carries. The README's diagram shows one call's
path in brief, and this page fills in each part. House terms such as resource
type and kind are defined in
[the workspace glossary](https://github.com/mitstack-eu/mitstack-workspace/blob/main/docs/glossary.md).

## Building a handler

`handler.New` takes a `handler.Config` and returns a `*handler.Handler`. That
is an `http.Handler` serving `POST /hook`, where the engine sends lifecycle
calls, and `/logs`, where the platform reads recent log lines, as
[Serving a subscription's logs](#serving-a-subscriptions-logs) describes. The
example block builds its config in `newConfig` and hands it to `operator.Main`,
which calls `handler.New` and serves the handler:

```go
func main() {
	operator.Main(func(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
		cfg, err := newConfig(newHetzner(hetznerAPI), logs)
		cfg.JWKSURL = jwksURL
		return cfg, err
	})
}
```

[Starting an operator in one line](helpers.md#starting-an-operator-in-one-line)
describes everything `operator.Main` does. An operator with a route of its own
calls `handler.New` itself and reads the address of the platform's public keys
from its settings, as `operator.Main` does for the others.

`sender.JWKSURLFromEnv(getenv func(string) string) (string, error)`, from
`helpers/sender`, takes `os.Getenv` and returns the address of the platform's
public keys. It needs no running sender, so any operator can call it. It works
through three cases in order:

1. When `MITSTACK_JWKS_URL` is set and not blank, it returns that value as is,
   with a nil error.
2. Otherwise, when `MITSTACK_API_ORIGIN` is set, it returns that origin, the
   `https://host` of the platform, followed by `sender.JWKSPath`,
   `/.well-known/jwks.json`. It returns an error instead for an origin that is
   not https or carries a user, a path or a query, the origins `sender.Run`
   refuses too.
3. With neither setting it returns an empty string and a nil error, and
   `handler.New` then refuses the config.

The second case serves an operator whose copies, its running processes, fetch
their jobs from the platform, as
[Starting the sender](helpers.md#starting-the-sender) describes. The
deployment that runs such copies may set only `MITSTACK_API_ORIGIN`, because
that origin already names the platform.

| Field | Required | What it holds |
|---|---|---|
| `Resource` | Yes | Your block's code, a `handler.Resource` |
| `Manifest` | Yes | The bytes of your `manifest.yaml`, whose `metadata.id` the signed token in every call, the OBO token the next section describes, must name. Without it `handler.New` refuses a config that sets any observer, and `kittest.AssertBlock`, which blockverify requires, fails |
| `JWKSURL` | Yes | Where mitstack publishes its public keys, `https://api.mitstack.dev/.well-known/jwks.json` in production, as `sender.JWKSURLFromEnv` answers it |
| `Observers` | One per declared resource | A `handler.Observer` for each resource your manifest declares, keyed by the resource's name |
| `Types` | Yes, for the checks | The type snapshot your manifest names its types from, which `kittest.AssertBlock` and the unsubscribe of an `endsWithSubscription` type read |
| `TypeObservers` | No | Observers keyed by type id, for a resource an earlier version of the block declared |
| `Logs` | No | The `*webhook.LogBuffer` that `GET /logs` serves, which answers 404 without one |
| `SubscriptionLogs` | When the manifest lists `logs` | The function that answers `POST /logs` with one subscription's lines |
| `SubscriptionLogValues` | When the manifest lists `log-values` | The function that lists the nodes or services a subscription's lines name, as [reading a node's own lines](#reading-a-nodes-own-lines-and-the-values-a-filter-takes) explains |
| `PublicKey`, `Replay`, `Now` | No | Replacements a test supplies for the key lookup, the nonce store and the clock |

`handler.New` returns an error for a configuration it cannot serve safely: no
`Resource`, no `Manifest`, no `JWKSURL`, a manifest the parser refuses, a
declared resource with no observer, and an observer under a name the manifest
does not declare. A `Config` without a `Manifest` is refused naming
`Config.Manifest`, because the manifest's `metadata.id` is the block every
call's token must name.
It also refuses a `TypeObservers` key that is not a type id, and a nil
observer under any key. Nothing in `Config` turns a trust check off.

## What the handler checks before your code runs

Every lifecycle call carries two signatures from mitstack's platform key, so
the operator holds no shared secret. The checks run in this order, and each
failure answers 401 without reaching your code, unless the step names
another status:

1. The `X-Mitstack-Key-Id` header names the signing key, and
   `X-Mitstack-Signature-Ed25519` carries the Ed25519 signature of the body.
   The handler looks the key up in the JWKS at `Config.JWKSURL`. When it
   holds no key for that id and its last fetch of the JWKS failed, it
   answers 503 instead, which the engine retries.
2. The body's `createdAt` must lie within five minutes of the operator's
   clock (`webhook.ReplaySkew`), and its `nonce` must be one the operator has
   not seen in that window, so a captured call cannot be replayed.
3. The handler decodes the body with `contract.DecodeRequest`, which refuses
   a missing required field or an unknown `operation` with a 400 naming the
   field. The operations are `subscribe`, `upgrade`, `validate`,
   `unsubscribe`, `issue`, the last only for a capability, and `lease`, only for
   a block that lists it, as [Leasing a short-lived credential](#leasing-a-short-lived-credential)
   explains.
4. The body's `obo` field must hold an OBO token, the platform's signed
   statement of the block, org, app and subscription the call is for. Its
   block must be your manifest's `metadata.id`, and its org, app and
   subscription must be the request's `orgId`, `appId` and `subscriptionId`.

The fourth check refuses a call signed for one block and replayed to another,
and a token naming another subscription. An operator serving several
manifests builds one handler for each, so each route checks its calls against
its own block.

The handler fetches the JWKS again once `webhook.JWKSRefreshInterval`, five
minutes, has passed, so a key the platform removes stops verifying within
that time. A key id the handler does not hold causes at most one extra fetch
in each interval, so a caller without a valid signature cannot make the
operator fetch at will. A failed fetch leaves the keys already held in place
until the next interval. The 503 of step 1 covers only a key id the handler
does not hold, because a failed fetch says nothing about the call.

Each refusal before your code runs is a 4xx whose `error` and `statusDetail`
both read `refused:<class>: <detail>`, so the engine reads every 4xx as a
refusal. The class follows the status, as this table shows.

| Status | Class | When |
|---|---|---|
| 400 | `malformed-request` | The body cannot be read, is too large, or fails `contract.DecodeRequest` |
| 401 | `untrusted-request` | A signature, replay or OBO token check fails |
| 404 | `unknown-path` | The path is neither `/hook` nor `/logs`, or `/logs` on a handler with no `Config.Logs` |
| 405 | `method-not-allowed` | `/hook` is called with anything but POST, or `/logs` with anything but GET or, on a handler with a `Config.SubscriptionLogs`, POST |

## The request your code receives

`Ensure`, `Delete` and each observer receive a `contract.Desired`, built from
the decoded request. It embeds a `contract.Identity`, the fields that say which
subscription a call is for and where its resources live, so `d.SubscriptionID`
and `d.Instances` read the same on every call.

| Field | What it holds |
|---|---|
| `SubscriptionID`, `BlockID`, `BlockVersion`, `OrgID`, `AppID` | Which subscription, block version, org and app the call is for |
| `Holder` | Whom the subscription's stack belongs to, as a `contract.Holder` with an `ID`, a `Name` and a `Purpose`, nil when the platform sent none. [The holder of a stack](#the-holder-of-a-stack) explains it |
| `Instances` | Each connection's settings and endpoint, keyed by the connection's name, such as the AWS region a block works in |
| `Secrets` | Each connection's secrets, keyed by the connection's name, as in `d.Secrets["hetzner"]["api_token"]` |
| `SecretInputs`, `AppSecrets` | The values of the secret inputs the block's types declare, and every secret the app holds when the manifest sets `receivesAppSecrets` |
| `OwnSecrets` | The secrets this subscription's block returned as its own on earlier calls, under the names it chose, as in `d.OwnSecrets["gatewayCaKey"]`, which [What the answer carries](#what-the-answer-carries) explains |
| `Params` | The subscription's values for the inputs the block's types declare, keyed by input name, as in `d.Params["location"]` and as [Writing the manifest](manifest.md) explains |
| `Bindings`, `BindingsAll`, `RequirementTypes` | The outputs of the resources that met the block's requirements, and which type met each, as [Writing the manifest](manifest.md) explains |
| `RecordedResources` | What the engine recorded for each resource: its type, its identity and, on an unsubscribe, `absent` when the engine already knows it is gone |
| `Absences` | The platform's record that a bound resource is gone, as a `contract.Absence` under the same requirement key `Bindings` uses. Read it through `d.AttestedAbsent`, which the paragraph below describes |
| `PriorOutputs`, `CloudIdentity` | The outputs the last call recorded, and the short-lived AWS web identity of the org's cloud account, nil when it has none |
| `VerbAt` | The time an observer reads after, which the next section explains |
| `NeverActive` | `true` only when the engine has proved the subscription holds no user data |
| `ReadOnly` | `true` on a validate that must write nothing, as [A validate that must write nothing](#a-validate-that-must-write-nothing) explains |
| `Replacing` | `true` on a request that carries `"replacing": true`, the marker of a replacement, as [Snapshotting and restoring state](#snapshotting-and-restoring-state) explains |
| `Replace` | The declared resources the user asked a confirmed replacement to replace, on its validate and its upgrade, as [Snapshotting and restoring state](#snapshotting-and-restoring-state) explains |

The platform runs an observer of its own, outside your block, which asks a
provider whether a resource still exists. When it reads a resource absent, the
platform records that on an unsubscribe as a `contract.Absence`: `Observer` names
the platform's observer, `Resource` the resource type (such as `hetzner.server`) it read, `ReadAbsentAt`
when it read it absent, and `ProvesAbsence` is true when the platform stands
behind the reading. This observer differs from the observers your block
registers. `d.AttestedAbsent(subscriptionID)` returns `(Absence, bool)` for the
binding, in `Bindings` or `BindingsAll`, whose `subscriptionId` is
`subscriptionID`. The boolean is true only when `ProvesAbsence` is true, `Observer`
and `Resource` are non-empty and `ReadAbsentAt` is set, and a request without
`absences` always gives false. Never infer absence from anything else.

A connection is an account the org connected at a provider, such as a Hetzner
Cloud project. The secrets reach your code only for the one call they arrive
with, and the handler stores them nowhere, its retry cache included.

The engine sets `neverActive` only when the subscription never reached active
and the platform did not create it to take over another subscription's data.
The platform does that when it moves an app to another stack and restores a
snapshot into the new subscription. A block may replace a stateful resource,
one that holds data, only when `NeverActive` is `true`, and anything else,
including a request without the field, reads as `false`.

### The holder of a stack

A subscription can sit in a stack, a set of blocks subscribed to together, and
a stack belongs to a holder, such as an app. `d.Holder` names that holder, so
you can file what you make under its `ID`. The request carries it like this:

```json
"holder": {"id": "app_webapp01", "name": "myapp", "purpose": "app"}
```

`Purpose` is the platform's own word for what the holder is for. The kit checks
only that it is not empty, hands it on as sent and keeps no list of such words,
so accept one you do not know. Before you put it in a label, clean it to what
your provider's labels allow, and strip its line breaks before you log it. A
holder lacking any of the three is refused as `malformed-request`.

The platform may send no holder, and an older platform never does. Check
`d.Holder` for nil before you read it.

### A validate that must write nothing

The platform sends a validate for several reasons, among them a dry run, the
check before a subscribe or an upgrade, a health probe and a teardown probe.
One more is the settle probe of a subscribe or an upgrade, which names no
resource. Only that one may finish work the call started, and its request
carries `"settling": true`. Every other validate, including every validate that
names a resource, must write nothing.

The handler marks the context it hands your block for such a request. The kit
refuses a write in its HTTP clients for GitHub and for Hetzner, and in nothing
else. Each of them reads the mark from the context it is called with and
refuses a write with an error wrapping `contract.ErrReadOnly`, so a client you
build once and reuse refuses or writes by the request it is called for. Reads
go through:

- the clients in `capabilities/github/ghapi`, which also covers
  `capabilities/github/gitops` and `helpers/dockerhost`, since they send
  through it
- `capabilities/github/landing`
- `capabilities/hetzner/cloud` and `capabilities/hetzner/robot`

`contract.RefuseWrite` refuses every method but GET and HEAD, so a read that a
future client sends by POST needs its own exemption. Only a validate is ever
read-only: every other operation reaches your block with a context that may
write.

Your block's own code reads the same decision from `d.ReadOnly`, which is
`true` on every such validate and `false` on every other call. A block that
reverts a failed deploy while it settles therefore reads the field first:

```go
if d.ReadOnly {
	return failedDeploy(verdict), nil
}
reverted, err := gitops.Revert(ctx, b.repo, b.notes, revert)
```

A dry run of a server whose deploy failed then answers the block's verdict, the
failed deploy, and the validate that settles the call does the revert.

Everything else that can change something outside the process is unguarded,
and your block guards it with `d.ReadOnly`:

- a call through your own HTTP client, and any client you call with a context
  that did not come from the handler
- `capabilities/aws/handover` (`Snapshot` creates an EC2 snapshot through the
  API you pass it)
- `capabilities/aws/apphostname` (the `aws route53` command)
- `capabilities/aws/cloudid` (the `aws` command that exports credentials, and
  a temporary file for the web-identity token)
- `helpers/hostexec` (`ssh` and `aws ssm send-command` run a command on a host)
- `capabilities/hetzner/robot/rescuessh` (a command on a host over SSH)
- `helpers/continuity` (a snapshot restore into OpenBao, an upload by PUT to a
  signed link, and a volume directory it creates and removes)

Three helpers call the platform and not a resource, so a read-only request does
not stop them: `helpers/events` posts the events callback, `helpers/lease`
posts a lease request and `helpers/signin` posts the token exchange.

The block check fails a block that writes on such a validate. After each
validate it sends without `settling`, it counts the writes the fake
repositories your `Provider` hands it took, and reads the answer for the kit's
refusal. It fails with the block's name, "wrote on a validate that settles no
verb" and what it wrote. A write to anything the check does not fake, such as
your own client talking to a service the check never sees, stays invisible to
it. A block that swallows the kit's refusal and then writes to a fake other
than those repositories passes unseen.

A write the kit refuses reaches the platform as an error with no class, since a
class would make a dry run fail the change as invalid. The platform reads that
answer as follows:

- A dry run reports the block's validate as giving no answer. The check before
  a subscribe lists it as not checked, and an upgrade's dry run fails and says
  to try again once the block's operator answers.
- A health probe reads it as unknown. The subscription keeps the last healthy or
  unhealthy verdict it had, so a block that writes on a health probe and has not
  been fixed keeps its old verdict instead of showing the failure.
- A teardown probe leaves the resource not proven absent, so the unsubscribe is
  driven again and the removal waits until a probe answers.

### The requests of one health check

In a health check, the platform asks at intervals whether what a subscription
built still works. One check of one subscription can arrive as several health
probes, each a validate naming one resource. Those validates may carry a
`checkId`, which is the same on every request of one check and new on the next
check. Your block can then list its provider's servers once for the whole check
instead of once for each resource.

`helpers/reqcache` keeps such a list for you. Hold one `reqcache.Checks` in your
block for as long as the operator runs, and list through `reqcache.PerCheck`:

```go
type block struct {
	checks reqcache.Checks
}

func (b *block) servers(ctx context.Context, cloud Cloud, project string) ([]Server, error) {
	return reqcache.PerCheck(ctx, &b.checks, "servers of "+project, func() ([]Server, error) {
		return cloud.ListServers(ctx, project)
	})
}
```

`Cloud`, `Server` and `ListServers` are your own code. Say a host has five
resources. The check's first validate lists the servers, and the other four get
the same list. `PerCheck` reads the subscription and the check id from the
context the handler gives your code, and keeps to these rules:

| A request | What it gets |
|---|---|
| Of the same check | The list the check already read. Requests that arrive together wait for one list |
| Of the next check | A new list, and the old one is dropped |
| Of the same check, more than five minutes after the check first listed | A new list, since the store drops a check's lists after five minutes |
| Of the same check, after a list that failed | A new list, since a failure is never kept |
| Of another subscription | A list of its own |
| Of no check, such as a subscribe | A fresh list on each call, or one list for each pass over the resources, as [Reading each thing once in a request](helpers.md#reading-each-thing-once-in-a-request) describes |

A request of no check may change what the provider holds, so its call also drops
what the subscription's check kept. List through `PerCheck` again after a write.
A check that runs at the same moment then sees what you wrote.

That holds within one instance of your operator, because each instance keeps its
own lists. Say you run two, and one creates a server while the other answers a
check. The check can then still answer from the list it read before, and only
the next check sees the server. Call the provider directly, without `PerCheck`,
for a resource that cannot wait that long.

Two things are yours to get right:

- Put everything the list depends on in the key, such as the project or the
  filter. Two lists under one key would answer for each other.
- Never change a list you got, for example by sorting it in place, because other
  requests hold the same one. Copy it first.

A platform may send no check id. Every request then follows the last row of the
table.

Your code can also read the id itself. `events.EnvelopeFrom` in `helpers/events`
returns a struct whose `CheckID` holds the check id, `SubscriptionID` the
subscription, and `Resource` the name your manifest gives the one resource the
request names.

The log names the id too. An HTTP client wrapped by `helpers/calllog` writes one
line for each call it makes, and that line holds the check id. The kit's own
clients are already wrapped, and you wrap a client you build yourself, as
[Logging each call a client
makes](helpers.md#logging-each-call-a-client-makes) describes.

## What the handler calls for each call

Your block's code is a `handler.Resource`. It also implements
`handler.ResourceReporter`, and the kit's checks need it, because it reports
each resource's identity:

```go
type Resource interface {
	Ensure(ctx context.Context, d contract.Desired) error
	Delete(ctx context.Context, d contract.Desired) (outputs map[string]string, err error)
}

type ResourceReporter interface {
	EnsureResources(ctx context.Context, d contract.Desired) ([]contract.CreatedResource, error)
}

type Observer interface {
	ObserveResource(ctx context.Context, r contract.ResourceRef) (contract.Observation, error)
}
```

`EnsureResources` returns one `contract.CreatedResource` for each resource it
created or found already standing. The type has three fields:

| Field | What your block puts in it |
|---|---|
| `Name` | The resource's name in the manifest's `spec.resources`, such as `hetzner.firewall`, or `<name>/<key>` for one member of an entry marked `many` |
| `Type` | The type it was created as, one of those the manifest lists for that resource |
| `Identity` | What addresses it at the provider, such as `{"firewallId": "38"}`, and never a secret |

The handler refuses a resource the manifest does not declare, a name reported
twice, a type the manifest does not list, and an identity that holds a secret
of the org's connection.

The handler calls `EnsureResources` in place of `Ensure`, so a block keeps
`Ensure` only to complete the interface, as the example does. It observes each
resource your manifest declares through that resource's observer. An observer
asks the provider what stands right now, and never answers from what an ensure
remembered. Its `contract.ResourceRef` carries the resource's name, the type it
was created as, the identity that addresses it, such as
`{"firewallId": "38"}`, and the call's `Desired`. Its `Unsubscribing` field is
true only in the observe that follows an unsubscribe's `Delete`, so an observer
whose answer depends on the verb can tell that pass apart. Its `StateMessage`
field holds what a program on a user's machine last reported about the
resource, when a validate carries that, as [A resource with a state
message](observe.md#a-resource-with-a-state-message) explains.

When `EnsureResources` fails after it made some resources, return those
resources beside the error. The failed answer carries each one's type and
identity, so the platform records them and a later unsubscribe observes each by
its real identity.

| Call | What the handler does |
|---|---|
| `subscribe`, `upgrade` | Runs one `EnsureResources`, or `EnsureResourcesOwning` for a block that implements `handler.OwnSecretsReporter`, then observes each declared resource once, in manifest order, and stops at the first not yet `present` |
| `unsubscribe` | Runs one `Delete`, or `DeleteKeeping` for a block that implements `handler.KeptReporter`, then observes each declared resource once, in reverse order, stops at the first not yet `absent`, and adds the outputs `Delete` returned to the answer once all are absent |
| `validate` | Asks a block that implements `handler.Converger` whether its work still runs, and while it does or until a subscribe reports it, answers without observing; otherwise observes each declared resource once. For a block that implements `handler.ReplacementPlanner` it names the resources an upgrade would replace. An observation carrying a blocker finding answers a refusal of class `handler.ClassBlocker` |

The handler never waits inside a call. A resource short of the state the call
asked for answers `pending:true` on a subscribe or upgrade and `absent:false`
on an unsubscribe, with a detail such as
`resource "hetzner.firewall" observed absent, not yet present`. The engine's settle
check (its polling of a pending subscription until the state is reached) then
carries on. It sends `validate` until every resource reads present, and sends
the call again when a validate answers `redrive`, the flag a block sets once
work left in flight has finished. It stops when the block's settle budget, the
total time its manifest allows, runs out. A teardown answered `absent:false`
is sent again in the same way.

On an unsubscribe the handler skips a resource whose recorded state is
`absent`, such as a database whose host's own teardown was already verified,
and your `Delete` reads the same record to leave it alone. It also skips the
observation of a resource whose type `Config.Types` marks
`endsWithSubscription`, and counts it absent once `Delete` succeeds.

A block that lands files in an app's repository reports the files its
unsubscribe left because the app changed them. It implements
`handler.KeptReporter`, whose `DeleteKeeping` replaces `Delete` and returns,
beside the outputs, those kept files keyed by the declared resource that landed
them. The handler answers them on that resource's delete outcome, and the
platform reads them from `resources.<name>.delete.kept`:

```json
{"absent": true,
 "resources": {"github.scaffold-contribution": {"delete": {"kept": [
   {"repository": "acme/weather", "path": "CLAUDE.md", "reason": "changed"}]}}}}
```

A kept file never carries its content. The handler answers 400 when
`DeleteKeeping` names a resource the manifest does not declare, and a block
implementing only `Delete` is served as before. The code is `deleteBlock` in
`handler/block.go`, and `landing.Remove` returns the list in its `Result.Kept`.

A block whose teardown leaves something alone on purpose names it by
implementing `handler.TeardownReporter`:

```go
type TeardownReporter interface {
	TeardownDetail(ctx context.Context, d contract.Desired) (string, error)
}
```

Once an unsubscribe or a validate proves every resource absent, the handler
calls `TeardownDetail`. The engine settles a teardown on a validate it sends
after the unsubscribe answer, so both answers carry the detail. A non-empty
detail answers as the absent answer's `statusDetail`, the answer's free-text
field, and an error answers the call as any other error from your block does.
opentofu-operator, for example, reads every object tagged with the app's id
after its teardown, and its detail names each one whose tags give another
subscription as its owner, which it left alone on purpose. The handler asks
nothing while a resource still stands.

It also asks nothing on the check before a subscribe, one of the validates
[A validate that must write nothing](#a-validate-that-must-write-nothing)
lists. The engine sends that check under a subscription id it never stores, so
nothing was ever created under it and there is no teardown to report. The
handler knows the check by what it lacks: it names no resource, carries no
`settling`, and carries neither `settlesAt`, the time of the call a validate
settles, nor `recordedResources`, the resources the engine recorded for the
subscription. A validate that has any one of these still asks.

Each observer is handed the identity and type `EnsureResources` reported for
its resource. When nothing was reported, it gets what the engine recorded,
and failing that, no identity and the one type its manifest entry lists. A
reported resource the manifest does not declare, or of a type its entry does
not list, answers 400, and so does a name reported twice. The answer carries
each reported type and identity as that resource's `ensure` outcome, so the
engine records them even when the call stops pending before it observes that
resource.

A member of an entry marked many, named `<entry>/<key>` as
[Writing a block's manifest](manifest.md#requirements-resources-and-what-a-block-provides)
describes, is observed as a resource of its own through its entry's observer.
The members take their entry's place in manifest order, in name order among
themselves. A subscribe or upgrade observes each member `EnsureResources`
reported, and an unsubscribe or validate each member the engine recorded. A
validate naming one member asks the entry's observer about that member alone.

An observer that reads the identity at the provider returns it in
`Observation.Identity`, and the `observe` outcome carries that identity. This
serves an ensure that answers before its work finishes and reports none. An
observer that reports no identity leaves the one it was handed on the outcome.
The handler refuses an identity holding one of the request's secrets, as it
refuses such an output.

An observer may read records the provider writes over time, such as
`observe.NodeReported`, which reads node reports: the state a Docker host or a
cluster node pushes to mitstack on its own. Such an observer counts only
records made after `Desired.VerbAt`, the time of the call a record must
answer, so a record older than the call cannot settle it. After
`EnsureResources` or `Delete`, the handler sets `VerbAt` to its clock once the
call returned. On a `validate` and on a `snapshot` sent again it is the
request's `settlesAt`, the time of the call the validate settles or of the
snapshot's first send, and otherwise the request's `createdAt`.

A block that implements `handler.ReplacementPlanner` names, on a `validate`,
the resources an upgrade would replace, and the answer carries them under
`replaces`. Its one method returns the manifest names of those resources, and
a name the manifest does not declare answers 400:

```go
type ReplacementPlanner interface {
	PlanReplacements(ctx context.Context, d contract.Desired) ([]string, error)
}
```

The engine replaces a stateful resource only with an explicit confirmation,
and this list is how it learns that one is needed.

The handler also sets `plannedReplacements` to true on that answer, for every
block that implements `handler.ReplacementPlanner`, including one whose list
comes back empty. You write no code for it. The engine needs it because an
empty `replaces` alone cannot tell an upgrade that replaces nothing from a
block that never looked.

Four answers leave the field out, and the engine reads each as "not planned":
the answer of a block without the interface, the answer of a block built on a
kit release older than the field, the answer to a `validate` naming one
resource, which runs no planner, and the pending answer of a planner that had
to wait, which carries `replacesUnknown` instead, as described below.

An empty list from `PlanReplacements` therefore tells the engine that the
upgrade replaces nothing. When your planner cannot tell yet, for example
because another call of your block holds a lock on what it reads, return
`handler.Wait(format, args...)` with the reason in words:

```go
return nil, handler.Wait("another apply holds the work directory, so what the upgrade replaces is planned once it ends")
```

The validate then answers pending, carries no `plannedReplacements`, and sets
`replacesUnknown` to that reason with every request secret scrubbed. A wait
with no reason gets one that says the block cannot plan yet. Such an answer
reads as follows, with its `resources` left out here:

```json
{"outputs": null, "pending": true,
 "statusDetail": "another apply holds the work directory, so what the upgrade replaces is planned once it ends",
 "replacesUnknown": "another apply holds the work directory, so what the upgrade replaces is planned once it ends"}
```

An engine that reads `replacesUnknown` takes it as "cannot say yet" and
refuses the upgrade, naming your block and the reason, rather than reading
the pending answer as replacing nothing. An engine older than the field reads
only the pending answer. Any other error answers as that error.

An empty list goes out with no `replaces` key at all, so a validate answer
from a planning block that replaces nothing reads:

```json
{"outputs": null, "absent": false, "plannedReplacements": true,
 "resources": {"server": {"observe": {"state": "present", "type": "hetzner.server", "identity": {"serverId": "4711"}}}}}
```

A `validate` may name one resource in `resource`, `resourceIdentity` and
`resourceType`, and the handler observes only that one. When the name is one
an earlier version declared and the manifest no longer does, the handler hands
the request to the observer `Config.TypeObservers` holds for its type. A name
neither the manifest nor a type observer covers answers 400, and so does a
`subscribe`, `upgrade` or `unsubscribe` naming one resource.

The engine sets `resourceUnsubscribing` when it probes a dropped resource
during a teardown. The handler then hands the resource's observer a
`ResourceRef` with `Unsubscribing` set, so the observer answers as it does
during an unsubscribe.

The engine sets `appDeleting` on every request it sends while it deletes the
whole app. The handler carries it into `Desired.AppDeleting` and marks the
context it calls the block and each observer with, which
`contract.AppDeleting(ctx)` reads. `landing.Remove` and `landing.Observer`
read that mark, as
[Removing the files a block landed](helpers.md#removing-the-files-a-block-landed)
describes, so a block that lands files changes nothing to honour it.

The handler checks the request's context before each resource. Once the
context is done, the call stops before that resource, names it in
`statusDetail`, and answers `pending:true`, or `absent:false` on an
unsubscribe.

### A validate that cannot read one resource

A validate of the whole block reads each of its resources, also when it cannot
read one of them:

| What happens to one resource | Its own entry in `resources` | The answer as a whole |
|---|---|---|
| Its observer returns an error, or panics | The error | The status and error of the first failure, once every other resource is read |
| Its observer returns a wait, such as `handler.Wait` | State unknown, with the wait's detail | `pending:true` with the first wait's detail, unless another resource failed |
| The time runs out before the handler reaches it | None, which the platform records as not reached | `pending:true`, unless a resource read before that failed |

So one failed read hides no other answer, and a resource nobody read is
answered neither present nor absent. The handler reads the resources one after
the other, so an observer that hangs uses up the time of those behind it. Give
the client that calls your provider a timeout.

A wait does not hold back the work of another resource. When one observer waits
and another answers `Redrive`, the validate answers `redrive` with the wait's
detail, and the engine sends the next subscribe. For example, a cluster's
runners wait for a report that only the cluster's next step can bring. That step
is then still taken. When several resources wait, the answer keeps the first
wait's detail, asks for `redrive` when any of them does, and then carries the
latest of their `LookAgainAt` times. The next subscribe therefore meets no
provider's pause that still runs. A failed resource does hold it back, since the
answer is then an error.

The check before a subscribe is the exception. It stops at the first resource
it cannot read and answers that at once, because the platform waits only a few
seconds for it, as [the next section](#the-line-of-a-validate-whose-request-ended)
says.

### The line of a validate whose request ended

A request ends when the platform stops waiting for the answer. The platform's
dry run, for example, gives each block's validate 5 seconds by default. The
platform then knows only that its deadline passed, so the handler writes one
line through Go's standard `log` package for a validate whose request ended. The
line names the request's subscription, how long the validate ran, and the
resource from your manifest it had reached. It ends with the one resource the
request itself named and its [check id](#the-requests-of-one-health-check), each
`-` when the request carries none:

```
validate: subscription sub-1: the request ended after 5.001s at resource "hostname" resource=- check=-
```

The resource reached and the resource named can differ, as they do here. The
validate had reached `hostname` when its request ended, so `at resource` names
it. The request itself named no resource and carried no check id, so `resource=`
and `check=` both read `-`.

The line reads `before any resource` when the request ended sooner, in
`PlanReplacements` or in the `Converging` check that
[work outlasting one call](#work-that-outlasts-one-call) describes. It carries
no output or identity value, and `logEnded` in `handler/declared.go` scrubs the
request's secrets from it.

## Errors, refusals and panics

The handler answers an error your code returns by its type. A
`*handler.Refused`, which you build with `handler.Refuse(class, format,
args...)`, answers 400 with a `statusDetail` of `refused:<class>: <detail>`.
The handler masks each secret the request carries in the detail and in any
text your code wraps around the refusal. It leaves the class as your code wrote
it, because the platform reads the class back, so keep a class a fixed word
and never format a value into it. When a secret reads across the edge of the
class, or across the edge between the refusal and the text wrapped around it,
the handler masks the whole text, the class included, and logs the class it
could not keep. It looks for such a secret in the text as your code wrote it,
so a second secret that overlaps the first cannot hide it.
The engine reads a refusal as permanent and stops retrying. Any other error
answers 500, and the engine retries the call under the same idempotency key.

A `*handler.Waiting`, which you build with `handler.Wait(format, args...)`,
holds a call back until something outside the block passes, such as a
provider's request limit. A `subscribe` or `upgrade` whose `EnsureResources`,
or `Ensure` for a block without it, returns one answers 200 with
`pending:true`. An `unsubscribe` whose `Delete` returns one answers 200 with
`absent:false`. Either answer carries the detail as `statusDetail`, which the
call's `progress` event repeats, as [Lifecycle events](#lifecycle-events)
describes. The handler observes nothing on that call. The engine asks again,
as it does for any pending answer, and the wait counts against the block's
settle budget. A resource `EnsureResources` returns beside the wait is
recorded in the answer's `resources`, as it is beside a failure. A wait joined
with another error, as `errors.Join` builds it, is no wait: the handler
answers that error as it answers any other. A join of waits alone is a wait,
as [When a wait names its end](#when-a-wait-names-its-end) describes.

An observer that returns a `*handler.Waiting` answers 200 as well, with that
resource's observe `unknown` and the detail as its `statusDetail`. The call
answers `pending:true`, or `absent:false` on an `unsubscribe`. A pending
answer still carries the secret outputs of each provided resource observed present
before the wait, as [What the answer carries](#what-the-answer-carries)
describes. On a `validate`, a `PlanReplacements` or a `Converging` that returns
one answers `pending:true` with every resource `unknown`. The kit's Hetzner
Cloud client returns such a wait for each call it holds after Hetzner answers
`429` for its rate limit, as [Holding calls after a Hetzner Cloud rate-limit
refusal](helpers.md#holding-calls-after-a-hetzner-cloud-rate-limit-refusal)
describes. That `429` is Hetzner's own answer, which the client turns into a
wait. It never reaches the handler as a `*handler.Refused`, so the engine
never reads it as a permanent refusal. A wait that knows when it ends can say
so in the answer, as [When a wait names its end](#when-a-wait-names-its-end)
describes.

`handler.WaitForSignal(format, args...)` builds the same wait for a call that
must run again from its start. Most often it waits on what another subscription
reports, such as a Docker host that has sent no node report yet. A node report
is the state a host pushes to mitstack on its own. A call that another call
overtook returns it too, as [When two calls
overlap](helpers.md#when-two-calls-overlap) describes. The answer carries
`redrive:true` beside `pending:true`, which asks the engine to send the
`subscribe` again. For an example app named `shop`, the answer reads
`{"pending": true, "redrive": true, "statusDetail": "the host has sent no node report giving its allocatable capacity yet, so shop waits for that capacity report before it is sized"}`.

This wait is an exception to the settle check described above, which
polls a pending answer with `validate`. The engine handles it on a
`subscribe` in these steps:

1. The engine sends no `validate`, since the block has not finished what a
   `validate` would check. It sets the `subscribe` aside and sends it again
   after a pause that starts at 15 seconds and doubles each time, up to two
   minutes, until step 2 or step 3 happens.
2. When the host's next node report reaches mitstack, the engine sends the
   `subscribe` again at once. Your block registers nothing for this, because
   the engine itself links the report to each subscription bound to the host.
3. If no report has ended the wait when the settle budget runs out, the
   subscription fails, naming the wait. The settle budget is the time the
   block's manifest, or else the engine's default, gives a subscription to
   finish.

On an `upgrade`, the handler still answers `pending:true` with `redrive:true`,
and the engine ignores the `redrive`. Every pending upgrade, waiting or not,
is followed by a `subscribe` before any `validate`, so that subscribe's own
answer starts the steps above.

On an `unsubscribe`, a `Delete` that returns this wait answers `absent:false`
with no `redrive`, as a plain wait does.

Your `EnsureResources` runs again from the start on each `subscribe`. It may
have written something before it returns this wait, such as a commit on a
branch, as long as the next run finds that and carries on from it. Where the
next run could not, write nothing before the wait.

`handler.WaitOnRemoval(format, args...)` builds the same wait for a `Delete`
whose removal has started and now moves outside the block, such as a pull
request waiting on its checks. The `unsubscribe` still answers `absent:false`
with the detail. The answer also carries the observe of each resource the
engine has not recorded absent and whose type `Config.Types` does not mark
`endsWithSubscription`, the marker
[What the handler calls for each call](#what-the-handler-calls-for-each-call)
describes. The handler makes that observe with `Unsubscribing` set, so an observer
can report the removal under way, as
[A resource being removed](observe.md#a-resource-being-removed) describes. An
observe that fails is recorded as that resource's error, and the answer still
waits. An observe that returns a `*handler.Waiting`, such as a Hetzner Cloud
call the kit holds after a rate-limit refusal, records that resource `unknown`
with the wait's detail instead, and no error. That held observe adds no
`lookAgainAt` to the answer, since only the `Delete`'s own wait decides when
the removal can change, as
[When a wait names its end](#when-a-wait-names-its-end) sets out.
`landing.Remove` returns this wait while its pull request waits on a
required check.

When `Delete` returns any other error, the handler answers that error at once and
observes nothing. Whatever `Delete` already removed stays removed, and the
engine's retry calls `Delete` again. `Delete` must therefore be idempotent: a
second call after the resource is gone reports it gone instead of failing.

A block whose resource sits on a host that cannot run its workload, such as a
server whose Docker does not answer, refuses with the class
`handler.ClassHostCannotRun`. The class tells the platform that a fresh
subscribe on the same host cannot repair the resource.

A validate whose check reads something only a created app has, such as a record
keyed by the app's id, answers `handler.NeedsApp` when the request names no
app. Its class is `handler.ClassNeedsApp`. The platform counts it as checked at
create for an app not yet created, and as a refusal once the app exists, as
the README's "A check that needs a created app" describes.
`handler.NeedsAppName` gives that answer for a request naming neither an app
nor `handler.ParamAppName`, and nil for any other.

A validate that cannot run because a requirement the block declares is not bound
in the request answers `handler.UnboundRequirement`, of class
`handler.ClassUnboundRequirement`. The platform counts it as checked at create
when only a sibling member not yet provisioned meets that requirement, and as a
refusal otherwise. `handler.RequireBound` gives that answer when the request's
`Bindings` and `BindingsAll` hold nothing for a requirement's reference. A
requirement bound to a resource that publishes no outputs also leaves them
empty, so call it only for a requirement the validate reads outputs of.

A panic in your code answers 500 with a fixed error naming the call, such as
`handler: the block panicked during subscribe`, and the answer never carries
the panic value. The handler logs the panic with the block, subscription and
call, after scrubbing every request secret from a string or error value. It
logs any other panic value only as its type, because printing it could show a
secret in a form a scrub cannot find.

## When a wait names its end

A wait can tell the engine the earliest time its answer can change. The
`LookAgainAt` field of a `handler.Waiting` is a `time.Time`, and the answer
carries it as `lookAgainAt`. `contract.Response` in `contract/types.go`
declares that field as a `*time.Time` with `omitempty`, so a wait whose
`LookAgainAt` is the zero time leaves it out. `handler.Wait`,
`handler.WaitForSignal` and `handler.WaitOnRemoval` each return an `error`
holding a `*handler.Waiting` with no time. A wait of your own that knows its end
builds the `handler.Waiting` itself, as this `Ensure` does for a provider that
names when it takes calls again:

```go
func (b *recordBlock) Ensure(ctx context.Context, d contract.Desired) error {
	retryAt, err := b.provider.CreateRecord(ctx, d)
	if errors.Is(err, errProviderBusy) {
		return &handler.Waiting{
			Detail:      "the DNS provider takes no call before " + retryAt.UTC().Format(time.RFC3339),
			LookAgainAt: retryAt,
		}
	}
	return err
}
```

The answer writes the time in UTC whatever zone your code gave it, in RFC 3339
form to the nanosecond with trailing zeros dropped. A whole second reads
`2026-11-19T20:01:00Z`, and any other time shows its fraction of a second.

The kit's Hetzner Cloud client sets the field for each call it holds. A hold is
the client keeping a token's calls unsent for a time after Hetzner refuses one
of them for its rate limit. A held call returns a `*cloud.RateLimited` error,
whose `Until` field is when the hold ends, and that time becomes the wait's
`LookAgainAt`. A held `subscribe` answers like this:

```json
{"outputs": null, "pending": true, "statusDetail": "Hetzner Cloud refused this token's calls for its rate limit, so none is sent until 2026-11-19T20:01:00Z", "lookAgainAt": "2026-11-19T20:01:00Z"}
```

A hold's time is never in the past. Once a hold has ended and no call has yet
shown the limit passed, `Until` is the zero time and the answer carries no
`lookAgainAt`. That happens while the one call sent after the hold has no
answer yet. It also happens to a call that went out before another call's
refusal started the hold, when its own refusal arrives after that hold has
ended. [Holding calls after a Hetzner Cloud rate-limit
refusal](helpers.md#holding-calls-after-a-hetzner-cloud-rate-limit-refusal)
describes the hold.

The time is a lower bound, not a promise. The answer may stay the same after
it, as when the call sent after a hold is refused again. The engine may also
ask before it, so your block must answer an early call correctly, as it
answers any other. A held Hetzner call asked early gives the same waiting
answer and sends nothing. By the time the engine reads an answer, its time may
already have passed, and the time then says only that the answer may already
have changed.

The engine acts on a time that is still ahead when it reads the answer. It asks
again once that time comes, or after an hour when the time is further off. The
settle budget's clock keeps running meanwhile. The engine only puts off judging
the budget until that time. When the budget has run out by then, the first
answer that is still pending and names no time ahead fails the subscription at
once. On a `validate` that also asks for a re-drive, the engine does not send the
`subscribe` again before that time either.

So name a time only when the wait has a fixed end that you know. A wait that
names now plus 30 seconds in every answer always has its time ahead, so it never
fails when the settle budget runs out, and a repair its `validate` asks for is
never sent. To look again soon, name no time. The engine then asks on the
schedule it keeps for every pending answer, which [What brings a parked job
forward](https://github.com/mitstack-eu/mitstack/blob/main/docs/reference/operator-settle-and-recovery.md#what-brings-a-parked-job-forward)
in the platform repository sets out.

One wait answers a call, unless your code joins several. Which wait that is
depends on the call:

| Call | The wait whose time the answer carries |
|---|---|
| `subscribe` or `upgrade` | The wait `EnsureResources`, or `Ensure`, returns. Without one, the wait of the first observer that returns one, since the handler observes no further resource after it |
| `unsubscribe` | The wait `Delete` returns. When `Delete` succeeds, the wait of the first observer that returns one |
| `validate` | The wait `PlanReplacements` or `Converging` returns. Without one, the wait of the first observer that returns one, or the latest time any observer's wait names when the answer asks for `redrive` |
| `snapshot` | The wait `Snapshot` returns |

An observer's time therefore reaches the answer of every call but `snapshot`.
A `WaitOnRemoval` wait is the exception on an `unsubscribe`: the observes it
makes add no time, so the answer carries the `Delete`'s own time alone.

When your code joins waits with `errors.Join`, the answer carries the earliest
of their times, since the answer can change once any of them ends. It carries
none when any joined wait names none, since that wait could end at any moment.
A join holding any error other than a wait is answered as that failure, as
[Errors, refusals and panics](#errors-refusals-and-panics) describes, and
carries no `lookAgainAt`.

A wait that asks for `redrive`, or one that carries a removal's observes, may
name its end too. Build it as `&handler.Waiting{Detail: detail, Redrive: true,
LookAgainAt: at}`, or with `Removal: true` in place of `Redrive`. The answer
then carries `lookAgainAt` beside what `handler.WaitForSignal` or
`handler.WaitOnRemoval` would give it. The engine reads the `redrive` as
[Errors, refusals and panics](#errors-refusals-and-panics) describes, and the
time adds the same advice it adds to any wait.

## Retries and the idempotency cache

The engine sets `idempotencyKey` once per call and keeps it across every retry
of that call. The handler keeps a settled answer for an hour, keyed by
subscription and idempotency key, and replays it to a later delivery of the
same key. A delivery that arrives while the same key is still running waits
for it and receives the same answer. A `snapshot` or a `restore`, which
[Snapshotting and restoring state](#snapshotting-and-restoring-state)
explains, is also keyed by its unit, the `spec.continuity` entry it names. Two
units sent under one key therefore each reach your code.

The cache stores only a settled answer: a 2xx or a 400 refusal. It never
stores a 500, so a retry reaches your code again. It never stores a
`pending:true` answer or an unsubscribe's `absent:false`, because the engine
asks again to learn when the resources settle. A `validate`, an `issue` and a
request with no idempotency key bypass the cache, since a replayed probe could
report a state the resource has left.

## Lifecycle events

The request's events callback is a URL and token the platform includes so the
operator can report back. A `subscribe`, `upgrade` or `unsubscribe` sends
`progress` with its status detail while it is pending or still present,
`completed` once it settles, and `failed` on an error answer. A `snapshot`
sends `progress` with its status detail while it is pending, and `completed`
once it answers its handover. A `restore` sends `completed` on a 2xx answer.
A `snapshot` and a `restore` send `failed` on a refusal or an error. A
`validate` and an `issue` send none. An unsubscribe therefore completes only
after its teardown is observed absent.

## Work that outlasts one call

Some provider work runs longer than one call can wait, such as a builder that
images a disk for half an hour. Your `EnsureResources` starts the work and
returns, and the subscribe answers `pending:true`. The engine then polls with
`validate` until the work settles or the settle budget runs out.

While the work runs, the resource's observer reports `contract.Unknown`. Once
the provider shows the work done, such as the builder having powered itself
off, the observation also sets `Redrive`, and the validate answers:

```json
{"outputs": null, "pending": true, "statusDetail": "resources observed \"image-builder\" unknown", "redrive": true,
 "resources": {"image-builder": {"observe": {"state": "unknown", "type": "hetzner.server"}}}}
```

The engine then sends a fresh subscribe, which reaches your `EnsureResources`
again because the cache never stores a pending answer. `EnsureResources` takes
the next piece of work from what it observes at the provider, and running it
against finished work changes nothing. Report `Redrive` from the provider's
state alone, never from a clock or a count of calls. The handler reads it only
beside `Unknown`. A subscribe's own pending answer carries `redrive` only when
the block returns `handler.WaitForSignal`, or when the handler cut the call
short, as the next section sets out. That `redrive` comes from the handler,
never from your code.

A resource the kit observer reads has no observer of yours to report this. Give
your `Resource` this method instead, which makes it a `handler.Converger`:

```go
Converging(ctx context.Context, d contract.Desired) (detail string, finished bool, err error)
```

The handler asks it at the start of every validate. While your work runs, return
a detail such as `converging: the apply is running`, and the validate answers
every resource unknown with that detail and reads no provider. Once the work has
finished and no subscribe has reported what it made, return `finished` as true,
and the validate answers `redrive` beside `pending`. The subscribe that follows
reports the identities the work produced, which the kit observer needs before it
can read a resource. Return an error once the work failed, and the validate
answers it as the block's error, with no resource outcomes. While nothing is in
flight, return an empty detail, false and no error, and the validate observes as
usual. An OpenTofu module's apply is such work, since the bucket it makes is
named only once the apply has run.

### When a call's time runs out

The platform waits a fixed time for each call's answer and counts a call it
stops waiting for as failed. The engine is the part of the platform that
sends these calls and reads their answers. Each request names that time as
`answerWithin`, in whole seconds. A request from an older platform leaves the
field out, and the handler then takes the contract's limit for the verb: ten
minutes for an `unsubscribe`, in `contract.UnsubscribeTimeout`, and two
minutes for the rest, in `contract.VerbTimeout`. `Request.CallLimit` in `contract/types.go` reads the limit
either way.

On a `subscribe`, `upgrade`, `validate` or `unsubscribe`, the handler gives
your code a context that ends `contract.AnswerMargin` before that limit. The
steps below show one subscribe whose server takes three minutes to create,
sent with `"answerWithin": 120` and today's margin of 15 seconds:

1. Your `EnsureResources` starts the server and waits on it with the context
   it was handed.
2. At 105 seconds the context ends, and your code returns its error.
3. The handler answers 200 with `pending:true`, `redrive:true` and a
   `statusDetail` opening `still working`, well inside the 120 seconds.
4. The engine handles that answer as it handles `handler.WaitForSignal`, as
   [Errors, refusals and panics](#errors-refusals-and-panics) sets out. It
   sends the subscribe again after a pause of at most two minutes, with no
   signal needed, and your code carries on from what it observes at the
   provider. The subscription fails only if its settle budget runs out first.

The answer waits for your code to return, so the next call never runs beside
a step still writing. Code that ignores its context runs past the limit, and
the platform counts that call as failed, so pass the context to every
provider call.

The still-working answer takes the form each verb's wait takes:

- A `subscribe` or an `upgrade` answers `pending:true` with `redrive:true`,
  and the engine sends the subscribe again. It ignores an upgrade's
  `redrive`, but it follows every pending `upgrade` with a `subscribe`.
- A `validate` answers `pending:true` with no `redrive`, because a validate's
  `redrive` would send the subscribe again, and a check that only ran out of
  time has nothing new to report.
- An `unsubscribe` answers `absent:false`, and the engine sends it again.

When your code gave a pending answer, the still-working answer keeps its
outputs, and its `statusDetail` reads `still working: ` followed by the
detail your code gave. An error your code returned once the time ran out is
dropped, since a step fails once its context ends, and the handler logs it.
Either way the answer keeps what a resource reported making, its identity
included, and any secret the answer carried, so the engine still records them.
A verb that finishes in time answers as it always does.

Every other verb keeps the request's own context and is never answered still
working: `lease`, `issue`, `snapshot`, `restore` and the rest.
`dispatchVerbWithinLimit` in `handler/dispatch.go` holds this rule.

## Handing over a value your provider just made

An egress guard is the proxy every outside call of an operator passes through
where mitstack runs one. It lets your operator reach only the hosts its
manifest lists under `reaches`, as
[the hosts an operator calls](manifest.md#the-hosts-an-operator-calls) sets
out. A template there, such as `{logsSourceId}.logs.example.cloud`, holds a
placeholder in curly braces that yields a host only once the platform stores a
value for `logsSourceId`. Some providers name a resource only as they create
it, so your code learns the id from the provider's answer and must call the
host built from it in the same operation, such as a `subscribe` or an
`upgrade`. Until the operation ends, nothing stores that value, and the guard
refuses the call. A host on a provider's shared domain, one the Public Suffix
List's private section names, is refused for a stronger reason: the guard
serves it only as stored values yield it.

`handler.HandOver` closes that gap. Call it after the provider answers and
before your first call to the new host. In this sample from an
`EnsureResources`, `c.createLogsSource` and `project` stand for your own
client and value:

```go
source, err := c.createLogsSource(ctx, project)
if err != nil {
	return nil, err
}
host := source.ID + ".logs.example.cloud"
if err := handler.HandOver(ctx, contract.Handover{
	Host:    host,
	Port:    443,
	Outputs: map[string]string{"logsSourceId": source.ID},
}); err != nil {
	return nil, err
}
```

It sends one `POST /v1/subscriptions/{id}/reach-admissions` to the platform,
with the events-callback token of the call your code serves as its bearer. The
body is the `contract.Handover` above, encoded as
`{"host": "a1b2c3.logs.example.cloud", "port": 443, "outputs": {"logsSourceId": "a1b2c3"}}`.
The platform stores each value as the subscription's output at once and admits
the host, and the answer returns once a guard serving your block holds it.

Each value must be one lowercase DNS label, the one shape a placeholder takes,
and each name must be an output your block's types declare and none marks
secret. `HandOver` sends nothing and returns an error when the hand-over names
no output, when a value is no single label, when the call is a validate that
settles no verb, or when the request carries no events callback or names no
subscription.

| The platform answers | `HandOver` returns |
|---|---|
| 200 | `nil`, and the guard admits the host |
| 503, while no guard holds the host yet | Nothing yet: it sends the admission again after the `Retry-After` seconds, five tries at most |
| 403 with a code, such as `secret-output`, `undeclared-output` or `operation-ended` | A `*handler.Refused` whose class is the code. Return it as it is, and the call answers it as a refusal, as [Errors, refusals and panics](#errors-refusals-and-panics) describes |
| Any other status | An error naming the status. Return it as it is, and the call answers it as the block's error, which the engine may send again |

The operation's final outputs replace the stored outputs whole when it
succeeds. So return each value you handed over among your outputs too. Otherwise the
stored value is gone once the operation ends, and with it the guard's reason to
serve a host on a shared domain. A failed
operation keeps the handed-over values, so a retry or a removal still reaches
what the provider made.

Use a plain output in `reaches` instead when your code knows the value before
it calls, such as a param or a value an earlier operation returned. A
hand-over is for a value your provider makes while the operation runs.

## What the answer carries

An answer's `resources` map holds, for each resource the call reached, the
outcome of each of its calls, `ensure`, `observe` or `delete`, with the state,
outputs, identity and type observed. Each entry's `error` and `statusDetail`
are scrubbed of the request's secrets. A validate request and its answer look
like this:

```json
{"operation": "validate", "settlesAt": "2026-10-07T12:00:00Z",
 "recordedResources": {"aws.ebs-volume": {"type": "aws.ebs-volume", "identity": {"volumeId": "vol-0abc"}}}}
```

```json
{"outputs": null, "absent": false, "replaces": ["aws.ebs-volume"], "plannedReplacements": true,
 "resources": {"aws.ebs-volume": {"observe": {"state": "present", "type": "aws.ebs-volume", "identity": {"volumeId": "vol-0abc"}}}}}
```

In every validate's answer, each resource the handler observed present whose
type declares a health freshness limit also carries `nextReadAt`. It is the
latest time the platform should read the resource again with another validate,
so a deadline, where `lookAgainAt` is the earliest time to ask again. It is
the moment the handler read the resource, plus the freshness limit, as [The type
snapshot](manifest.md#the-type-snapshot) describes. A resource observed absent
or unknown, or whose type declares no limit, carries none, and the platform
then applies its own default of one hour. In this example the handler read
`deploy-role` at 12:00 UTC on 7 October 2026, and its type declares a limit of
`"6h"`:

```json
{"resources": {"deploy-role": {"nextReadAt": "2026-10-07T18:00:00Z",
 "observe": {"state": "present", "type": "aws.iam-role", "identity": {"roleName": "deploy"}}}}}
```

The answer's top-level `outputs` and `secretOutputs` merge the outputs of the
resources `spec.provides` names, and a later resource wins a key two share.
An observer returns a secret value, such as a cluster's credential, in
`Observation.SecretOutputs`, because the type snapshot marks that output
secret. No secret output appears in `resources`, which the engine records. The
answer also carries `resourceSecretOutputs`, each provided resource's own
secret outputs under its name, so two `aws.iam-role` resources, whose type
marks `roleArn` secret, keep both ARNs:

```json
{"resourceSecretOutputs": {
  "deploy-role": {"roleArn": "arn:aws:iam::111111111111:role/deploy"},
  "ecr-push-role": {"roleArn": "arn:aws:iam::111111111111:role/ecr-push"}}}
```

A pending answer still carries the secret outputs of each provided resource
already observed present, and the platform stores them once the remaining
resources are confirmed.

A block keeps a secret for its own later calls, such as the key of a
certificate authority it made, as an own secret. Any observer returns one in
`Observation.OwnSecrets`:

```go
return contract.Observation{State: contract.Present,
	OwnSecrets: map[string]string{"gatewayCaKey": keyPEM}}, nil
```

A block whose ensure makes the secret, such as a key it mints on the first
subscribe, implements `handler.OwnSecretsReporter`, and the handler calls its
`EnsureResourcesOwning` in place of `EnsureResources`:

```go
type OwnSecretsReporter interface {
	EnsureResourcesOwning(ctx context.Context, d contract.Desired) (created []contract.CreatedResource, ownSecrets map[string]string, err error)
}
```

The answer to a subscribe or an upgrade carries under `ownSecrets` the own
secrets of its ensure and of every observation, and a validate's answer those
of every observation, pending or not. An ensure's own secrets reach the answer
even beside `handler.Wait`. The later step wins a name two return: an observer
overrides the value your ensure returned, and a later resource overrides an
earlier one. A refused or failed answer carries none, because the platform
keeps nothing from it, and so does a validate a `handler.Converger` answers
without observing. The platform keeps the set for the subscription and sends
it back on each later request of that subscription:

```json
{"operation": "upgrade", "subscriptionId": "sub_a1b2", "ownSecrets": {"gatewayCaKey": "<the key's PEM>"}}
```

Your code reads it as `d.OwnSecrets["gatewayCaKey"]`. A name an answer leaves
out keeps its value, so a block returns a key once and may omit it afterwards.
No request of another subscription carries the set, and neither the app's
secrets nor its secret listing holds it. The whole set, encoded as JSON, is at
most 8 KiB. The kit does not check that, but the platform fails a call whose
answer would take the set past it. Unsubscribe deletes the set. The handler scrubs each own secret from
every error and log line, as it does each other secret a request carries.

The handler refuses to report an output whose value equals one of the
request's `secrets` values. It checks every output an observer reports, every
identity `EnsureResources` reports and the outputs `Delete` returns. The
refusal is a `*handler.Refused` of class `secret-in-output` whose message names
the output's key and never its value, so the refusal cannot leak it. The check
compares whole values only, so an output that merely contains a secret passes
it, and your code must keep secrets out of plain outputs. The handler never
inspects `SecretOutputs`, where a secret belongs, and it ignores an empty
secret value, which names an unset optional secret. An output equal to an app
secret, a secret input or an own secret is reported, because an output such as
an app's address may rightly equal an app secret such as `APP_URL`. The handler
scrubs those values from text alone.

## Serving a capability and issuing an app's credential

A manifest whose `type` is `capability` describes a service that serves more
than one app, such as a shared cluster or an org's payment provider. This
sense of capability is a manifest type, and it differs from a capability
folder such as `capabilities/aws`, which groups helpers by provider. The
handler serves a capability's four lifecycle calls as it serves a block's.

A capability may also give each app a credential narrowed to that app, such as
a one-hour access token. Its code then implements `handler.CredentialIssuer`:

```go
type CredentialIssuer interface {
	IssueCredential(ctx context.Context, d contract.Desired, appID string) (contract.Credential, error)
}
```

The platform asks for one app's credential with the `issue` operation, a
signed request to `/hook` that names the app under `issueAppId`. The handler
calls `IssueCredential` and answers 200 with the credential under
`credential`, as in
`{"outputs":null,"credential":{"values":{"accessToken":"tok-1"},"expiresAt":"2026-10-14T13:00:00Z"}}`.
It answers every issue afresh, because a replayed credential may have expired,
and it sends no lifecycle event for one.

| Case | Answer |
|---|---|
| The manifest's type is `block` | 400, refusal class `not-a-capability` |
| The capability implements no `CredentialIssuer` | 400, refusal class `issues-no-credential` |
| The request names no app under `issueAppId` | 400 |
| The credential holds no value or has no expiry | 500 |
| A credential value equals a secret the request carried | 500, naming the key and never the value |

The last row compares the credential with every secret the request carried:
each connection secret, each secret input, each app secret, each own secret
and the call's tokens. It compares whole values only, so a value derived from a secret
passes, and the capability's own code keeps such a credential from an app.

## Checking an org's credential with verify-connection

When a person connects their org to a capability, the platform asks the
capability's operator whether the credential they typed works, before any
subscription exists. The `verify-connection` operation carries the capability's
slug under `capabilitySlug`, the connecting org under `orgId` and the entered
fields under `enteredCredential`, keyed by the manifest's token field names.
It carries no subscription, no block id and no OBO token, and the request is
signed like every other call.

An operator whose manifest lists `verify-connection` as its only operation
sets `Config.Verifier` and no `Config.Resource`. The verifier answers with the
vendor's verdict:

```go
type ConnectionVerifier interface {
	VerifyConnection(ctx context.Context, c handler.ConnectionCheck) (handler.Verification, error)
}
```

The two types hold plain values, and your code reads the first and fills in the
second:

| Field | What it holds |
|---|---|
| `ConnectionCheck.CapabilitySlug` | The slug of the capability the org connects to, which the handler has already matched to your manifest |
| `ConnectionCheck.OrgID` | The connecting org |
| `ConnectionCheck.Credential` | The entered fields, a map from the manifest's token field name to the value typed |
| `Verification.Verdict` | `contract.VerdictVerified`, `contract.VerdictRejected` or `contract.VerdictUnreachable` |
| `Verification.Detail` | One sentence for the person connecting, saying why |

The handler answers 200 with `verdict` set to `verified`, `rejected` or
`unreachable`, and `statusDetail` set to the verifier's `Detail` with every
entered value scrubbed out. A verifier reports `unreachable` when the vendor
said nothing about the credential, as on a transport error or an unexpected
status, and returns an error only for a fault in the operator itself.

| Case | Answer |
|---|---|
| The request names another capability than the manifest's id | 400, refusal class `wrong-capability` |
| The manifest does not list `verify-connection` | 400, refusal class `no-connection-check` |
| A verify-only operator receives any other verb | 400, refusal class `undeclared-operation` |
| The verifier answers a verdict other than the three | 500 |

The handler never replays a `verify-connection` from the idempotency cache,
because the credential may have been revoked since. The vendor call goes
through [`guardedhttp`](helpers.md#calling-a-vendor-with-an-orgs-credential).

## Leasing a short-lived credential

A block, or a Docker host (the server an `hcloud-docker-host` subscription
runs), sometimes needs a credential that only the owner of a resource can mint,
such as a signed upload link for a backup bucket or a write-only token for a
telemetry backend. This section calls the block or host that needs the
credential the caller. It calls the subscription whose operator manages the
resource the provider. A subscription is one customer's running copy of a
block.

The caller asks the platform, which a program on a node does through
`helpers/lease`, as
[Asking the platform for a lease](helpers.md#asking-the-platform-for-a-lease)
describes. The platform asks the provider's operator for
the credential with the `lease` operation, a signed call to the operator's
`/hook` like any other lifecycle call. The call goes to the provider, so the
request's `subscriptionId`, and the subscription its OBO token names, are the
provider's, and the caller appears only in `Caller`. The platform never needs
to know how a provider signs a credential, so the provider's key format stays in
the provider's block. A block that provides a resource and mints these
credentials lists `lease` under `spec.lifecycle.operations` and implements
`handler.Leaser`. The platform sends the operation only to a block that lists
it:

```yaml
lifecycle:
  endpoint: https://hcloud-docker-host.example.com/hook
  operations: [subscribe, unsubscribe, upgrade, validate, lease]
  contract: kit/v1
```

```go
type Leaser interface {
	Lease(ctx context.Context, d contract.Desired, l contract.LeaseRequest) (contract.Lease, error)
}
```

`handler.New` refuses a manifest that lists `lease` when `Config.Resource` is
not a `Leaser`, so a lease never reaches a block that cannot answer it.
`Desired` carries the provider's own connection secrets, which the block signs
with. `contract.LeaseRequest` holds what the caller asked, and `contract.Lease`
is what the block answers:

```go
type LeaseRequest struct {
	ID       string          // the lease id
	Resource string          // the resource to lease from
	Want     json.RawMessage // a JSON object the platform never reads, or nil
	Retire   []string        // handles of earlier credentials to delete
	Caller   LeaseCaller
	Purpose  string          // empty, or "logs" when the platform itself asks to read logs
}

type LeaseCaller struct {
	SubscriptionID string
	Placed         []Placed
}

type Placed struct {
	App            string
	BlockID        string
	SubscriptionID string
}

type Lease struct {
	Credential json.RawMessage // a non-empty JSON object, passed on unread
	ExpiresAt  time.Time
	ID         string // the block's handle for deleting the credential, empty if none is needed
}
```

| Field | Meaning |
|---|---|
| `ID` | The lease id, which the platform chooses and keeps the same on every attempt of one lease. It is empty on a request that only retires |
| `Resource` | The reference the caller's manifest uses for the resource: its exact type, such as `hetzner.backup-bucket`, or its name where two resources share a type. The block answers for the resource of its own that this reference names |
| `Want` | An object the platform forwards and never reads, such as `{"signals":"metrics,logs"}` |
| `Retire` | The handles of earlier credentials to delete. Each is a `Lease.ID` this block answered before |
| `Caller` | The calling subscription in `Caller.SubscriptionID`, and in `Caller.Placed` the apps and blocks the platform records as running on the caller |
| `Purpose` | Empty on a lease a caller asked for. `contract.LeasePurposeLogs`, the string `logs`, on a lease the platform asks for itself to read one subscription's logs for one request. The platform sets it outside `Want` and never copies it from a caller, so a block may grant access for that purpose alone, such as a read token. The kit answers 400 to any other value, as the table below shows |

A `Placed` entry looks like
`{"app":"shop","blockId":"docker-mariadb","subscriptionId":"sub_db"}`, one for
each block of an app that the platform records as running on the caller. The
platform builds the list from its own records and not from the caller's
request, so the block can trust it. A block mints only for what `Caller.Placed`
lists, and a caller cannot name an app in `Want`, which keeps a host to its own
apps. A block reads `Want` for the shape of what it mints, such as the signals
of a token, and never for which apps.

The platform sends `Retire` when a credential that has a handle is no longer
wanted. Its expiry may have passed with no newer lease, or the caller may have
been unsubscribed. One request can both mint and retire, in which case the
block deletes the listed handles and then mints. A request with an empty lease
id only retires: the block deletes what `Retire` lists, and the handler answers
200 with no `lease`.

The handler answers 200 with the credential under `lease`, as in
`{"outputs":null,"lease":{"credential":{"token":"..."},"expiresAt":"2026-10-14T13:00:00Z","id":"tok_1"}}`.
The platform passes `credential` on unread and records only `id` and
`expiresAt`, and it records nothing when `id` is left out, as for a link that
expires on its own.

The table below names one request secret by its role. The narrowed GitHub
token is the value a lease request carries under `secrets.github.token`. The
platform sends it only when the leased resource's type declares GitHub
permissions, as a one-hour token narrowed to those permissions for this lease
alone.

| Case | Answer |
|---|---|
| The manifest does not list `lease` | 400, refusal class `lease-not-listed`, and the block is never called |
| The request names no resource, mints without a caller, neither mints nor retires, or names a `purpose` other than `logs` | 400 |
| The lease holds no credential, a credential that is not a non-empty JSON object, or one whose strings are all empty | 500 |
| The lease has no expiry, an expiry already passed, or one more than `contract.MaxLeaseLife`, 24 hours, ahead | 500 |
| A string in the credential equals a secret the request carried, other than the narrowed GitHub token | 500, naming where in the credential it sits, such as `credential.nested.key`, and never the value |
| The `id` equals a secret the request carried, the narrowed GitHub token included | 500 |
| A string in the credential equals the narrowed GitHub token | 200, since this is the one request secret a credential may hold |

A 500 carries no `lease`, so the platform records nothing for it. When the
handler refuses a lease whose answer carried a handle (the `ID` of the
`Lease` the block returned), it calls the block once more to retire that
handle, since the platform records only what a 200 carries and could never find
the credential. A retire that fails joins its error to the refusal, and a
refusal the retire itself returns never changes the status of the refusal
being answered.

The secret check compares whole values only, so a signed link that names the key
id that signed it passes.

A credential may hold the narrowed GitHub token so that a block such as a
runner capability can pass it on to register its runners. Every other secret
the request carried still refuses the lease, the App id and owner sent beside
the token included. The handler lets through only the one copy of the value
under `secrets.github.token`. So when the request carries the same value a
second time, say as one of the block's own secrets (see "What the answer carries"),
a credential holding it is refused.
`checkLeased` in `handler/lease.go` runs the credential check and the `id`
check.

For example, a lease request carrying
`{"secrets":{"github":{"token":"ghs_...","appId":"1234","owner":"acme"}}}` is
answered 200 when the block answers `{"credential":{"token":"ghs_..."}}`, and
500 naming `credential.appId` when it answers `{"credential":{"appId":"1234"}}`.

The handler never replays a lease from the idempotency
cache, because a replayed credential may have expired, and it sends no
lifecycle event for one.

## Snapshotting and restoring state

A block that keeps data carries it across a replacement with two operations,
`snapshot` and `restore`. A replacement is an upgrade the user confirms in
which the block creates a resource that holds data again, such as a
`hetzner.server`, on the same subscription. This section is for a block writer
whose manifest declares state under `spec.continuity`, as
[The state a block keeps](manifest.md#the-state-a-block-keeps) explains. A
unit is one entry of that declaration. A handover is the string a snapshot
answers, which names where the snapshot is so that the restore can find it.

[ADR 0125](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0125-a-confirmed-upgrade-replaces-a-stateful-server-through-a-recorded-handover-with-keys-from-a-per-subscription-escrow-and-two-drills-that-keep-it-working.md)
names four stages of a replacement: snapshot, reinstall, restore and observe.
This is what a block does at each:

1. Snapshot: the block copies a unit's data out of the old resource. The kit's
   `snapshot` operation serves this stage, with one unit per request.
2. Reinstall: the block creates the new resource. ADR 0125 makes a replacement
   an ordinary upgrade the user confirms, and an upgrade reaches your
   `EnsureResources`.
3. Restore: the block puts the unit's data back. The kit's `restore` operation
   serves this stage, with one unit per request.
4. Observe: the block's observers report each replaced resource. ADR 0125
   ends the replacement when each reads present and healthy, which an
   observation shows as `Present` with no `Unhealthy` cause.

A block lists both operations under `spec.lifecycle.operations` and implements
`handler.Snapshotter`, and `handler.New` refuses a manifest that lists them
over a `Resource` that does not:

```go
type Snapshotter interface {
	Snapshot(ctx context.Context, d contract.Desired, unit string) (handover string, err error)
	Restore(ctx context.Context, d contract.Desired, unit, handover string) error
}
```

Both calls name one unit in the request's `unit`. The handler refuses a unit
whose manifest entry does not say `handover: snapshot`, before the block runs.

Your `Snapshot` copies the unit's data to a place outside the resource that is
about to be replaced. It then restores that copy into a throwaway place, such
as a temporary database or directory, and checks it there, for example that a
known query answers. It returns the handover when the check passes and an
error when it does not. That check is the block's own work: the handler
publishes whatever handover the block returns without an error, and answers a
snapshot that returns an error with that error and no handover.

A check that outlasts one request, such as a scratch database that takes
minutes to read healthy, returns `handler.Wait` with a detail naming what it
waits on. These steps then follow:

1. The handler answers 200 with `pending:true` and `redrive:true`, the wait's
   detail as `statusDetail` and no handover. `redrive` asks the caller, the
   engine in production or the kit's replacement drill under test, to send the
   same snapshot again rather than settle it through `validate`.
2. The caller sends the same snapshot again until the answer carries a
   handover or an error, within the block's settle budget, the time
   `spec.lifecycle.settleBudget` gives pending work to finish.
3. Each resend carries `settlesAt`, set to the first send's `createdAt`. Your
   `Snapshot` reads it as `d.VerbAt`, which is the same on every send, so it
   can tell the scratch copy it already started from a new snapshot.
4. The handler never keeps a pending answer in the idempotency cache, so every
   resend reaches your code.

A pending answer looks like this:

```json
{"outputs": null, "pending": true, "redrive": true, "statusDetail": "the scratch copy of app-data is restoring"}
```

A resend of that snapshot carries the first send's time:

```json
{"operation": "snapshot", "subscriptionId": "sub_a1b2c3d4e5", "unit": "app-data", "replacing": true,
 "createdAt": "2026-11-14T09:01:00Z", "settlesAt": "2026-11-14T09:00:00Z"}
```

The handover is a string your block chooses. The handler publishes it as the
answer's output `contract.HandoverOutputKey(unit)`, which is `handover.`
followed by the unit's name. On a restore it reads the string the request
carries in `priorOutputs` under the same key, and passes it to `Restore`
unchanged. The string names where the snapshot is, such as an object's
reference with its digest, so that your `Restore` alone can find the data
again. It holds no secret, since it travels as an output.

This request asks for a snapshot of the unit `app-data`, cut to the fields a
snapshot adds, and the answer carries the handover:

```json
{"operation": "snapshot", "subscriptionId": "sub_a1b2c3d4e5", "unit": "app-data", "replacing": true}
```

```json
{"outputs": {"handover.app-data": "hnd_0001"}}
```

`"replacing": true` on a request tells the block that the request belongs to
a replacement, and the block reads it as `d.Replacing`. The marker is for a
block whose `EnsureResources` starts a server's install a second time when the
first attempt has not finished. Such a block skips that second install while
`d.Replacing` is true, since ADR 0125 rules out an install retry during a
replacement.

A confirmed replacement also names the resources the user asked to replace,
under `"replace"`, which the block reads as `d.Replace`. The validate that
judges the replacement carries it, so the block's `PlanReplacements` reports
them, and so does the upgrade that reinstalls them. The block replaces exactly
those resources and no other. This upgrade names the node in `fsn1`:

```json
{"operation": "upgrade", "subscriptionId": "sub_a1b2c3d4e5", "replacing": true, "replace": ["node-fsn1"]}
```

| What goes wrong | Status |
|---|---|
| The manifest does not list `snapshot` and `restore` | 400, `refused:snapshot-not-listed` |
| The unit's manifest entry does not say `handover: snapshot`, or the manifest has no such unit | 400, `refused:unknown-unit` |
| A restore carries no handover under the unit's output key | 400, `refused:no-handover` |
| The block returns a `handler.Refuse` | 400, with the block's own refusal class and no handover |
| The block returns any other error, or a handover that is empty or repeats a secret the request carried | 500, with no handover |

The kit's shared hooks take the snapshot, check it and restore it for a volume
and an OpenBao store, as [The continuity hooks](helpers.md#the-continuity-hooks)
explains.

## Serving a subscription's logs

The console's Troubleshoot panel and MCP's `get_app_logs` show a part's recent
lines. The platform reads them from the block in one of two ways, and the
block's manifest decides which.

A block that keeps one operator-wide buffer sets `Config.Logs`. The platform
reads it with a bodyless signed `GET /logs`, which names no subscription, so
every subscription sees the same lines. One operator serves the subscriptions
of every org, so those lines can name another org's subscriptions.

A block that serves each subscription's own lines lists `logs` under
`spec.lifecycle.operations` and names a function in `Config.SubscriptionLogs`:

```yaml
lifecycle:
  endpoint: https://app-slice.example.com/hook
  operations: [subscribe, unsubscribe, upgrade, validate, logs]
  contract: kit/v1
```

```go
cfg.SubscriptionLogs = func(ctx context.Context, d contract.Desired) ([]string, error) {
	host := d.Bindings["docker-host"]
	return dockerhost.SubscriptionLogs(ctx, observe.NodeReportsClient{}, d, host["subscriptionId"])
}
```

A block that runs an app's containers on a Docker host, a server an
hcloud-docker-host subscription runs, uses `dockerhost.SubscriptionLogs`, as
above. It reads the host's newest node report, the signed status the host
sends mitstack on a timer and on each container change, and keeps the last release command's output and the lines of each container
whose `mitstack.dev/subscription` label is the request's subscription, each
led by its container's name:

```text
app-shop-release | the release command exited 1 on ghcr.io/acme/shop@sha256:ab12
shop-web | GET / 500
```

When it has no lines, it answers one line saying why: the host has sent no
report yet, the host's release sends no container output, or no container of
the subscription runs on the host yet. A block whose app runs anywhere other than a
Docker host writes its own function that reads its subscription's lines.

The platform then sends a signed `POST /logs` whose body is a request with the
operation `logs`. It carries what a hook carries for that subscription: its
params, connections, secrets and bindings, and the events callback through
which `ctx` reaches the platform's routes, such as the host's node reports.
The handler trusts it as it trusts a hook, checking the signature, the replay
window and the OBO token. It then calls your function with the request's
`contract.Desired` and answers `{"lines": [...]}`, with each secret the
request carried scrubbed from every line.

| Case | Answer |
|---|---|
| A signature, replay or OBO token check fails | 401, before your function runs |
| The request's operation is neither `logs` nor `log-values` | 400 |
| A `log-values` request to a block whose manifest does not list `log-values`, as [reading a node's own lines](#reading-a-nodes-own-lines-and-the-values-a-filter-takes) explains | 400 |
| A `logs` or `log-values` request sent to `/hook` | 400 |
| The request's `filters`, described in the next section, hold a value the handler refuses | 400, naming the filter, before your function runs |
| Your function returns a `handler.Refuse` error | 400, carrying its class |
| Your function returns any other error, or panics | 500 |
| Your function returns an error wrapped in `handler.StoreFailed`, as [a failure of the log store](#reading-a-nodes-own-lines-and-the-values-a-filter-takes) explains | 400 when it wraps a `handler.Refuse` error and 500 otherwise, with `"failedAt": "store"` beside its cause |
| A `POST /logs` to a handler with no `Config.SubscriptionLogs` | 405 |

### Reading only the lines a person asked for

A logs request may carry a `filters` object, so a block can answer with the
lines a person asked for instead of every line it holds. Each filter is
optional, and a block that reads none answers as it always has. The platform
sends filters such as these, here to a block whose manifest declares filters
called `namespace` and `pod`:

```json
"filters": {
  "namespace": "app-shop",
  "pod": "web-7d9",
  "since": "2026-07-15T21:10:06Z",
  "until": "2026-07-15T21:15:00Z",
  "contains": "timeout \"db\"",
  "limit": 200
}
```

Six filters are common to every block. The handler checks each before your
function runs, with `contract.LogsFilters.Check`, and refuses the request with
a 400 that names the filter and never repeats its value. Your function receives
the request as `d`, a `contract.Desired`, and reads the filters from
`d.LogsFilters`, which only a `logs` or `log-values` request carries.

| Filter | What the handler accepts | When left out |
|---|---|---|
| `node` | A Kubernetes node name of at most 253 characters, which may also hold dots, read only by a block whose manifest lists `log-values`, as [reading a node's own lines](#reading-a-nodes-own-lines-and-the-values-a-filter-takes) explains | Every node |
| `service` | A name of at most 63 lowercase letters, digits and hyphens, such as `etcd` or `kernel`, which a node runs outside any pod, read only by a block whose manifest lists `log-values` | Pod lines and the lines of every service a node runs |
| `since` | An RFC 3339 time before `until`, at most 24 hours before it, or 24 hours and the five-minute drift when `until` is left out, since the sender read its own clock | 15 minutes before `until` |
| `until` | An RFC 3339 time no later than the block's clock, give or take the five minutes a signed request may drift | Now |
| `contains` | Text of at most 256 characters holding no line break or other control character, and no zero-width or direction-changing character | No text match |
| `limit` | A whole number from 1 to 1,000 | 1,000 |

A block may declare filters of its own in its manifest, as
[the manifest guide](manifest.md#the-blocks-own-log-filters) describes. Each
arrives under its name in the same `filters` object, as text, and your
function reads it from `d.LogsFilters.Own()`, a map from the filter's name to
its value. Here `query` is the log store query your function builds, as in the
example further down:

```go
if container := d.LogsFilters.Own()["container"]; container != "" {
	query += " | container = " + strconv.Quote(container)
}
```

For such a block the handler also runs `contract.LogsFilters.CheckOwn` before
your function. It refuses a value outside the declaration's `pattern` or
`maxLength`. It also refuses a filter that is neither declared nor common, and
the common ones are `node`, `service`, `since`, `until`, `contains` and
`limit`. Each refusal is a 400 that names the filter and never repeats its
value. For a block that declares none, the handler passes any other filter
through unchecked instead of refusing it, so read no value from `Own()` in such
a block.

A filter only narrows what the subscription may already read. The handler
checks that a value of `namespace` or `pod` has the shape your manifest
declares, not that the subscription owns that namespace or pod. So your
function reads only from the subscription's own namespaces and pods, and
answers no lines for a name outside them. Otherwise one subscription reads
another's lines.

`d.LogsFilters.Window(now)` returns the window to read, `since` and then
`until`, with the defaults filled in. `now` is your block's clock, the same
clock the handler checked the filters against. `d.LogsFilters.Lines()` returns
the most lines to answer.

Honour every filter you can. A block that cannot apply `since`, `until` or
`contains`, such as a store that cannot match text, may ignore it and answer
the wider set, but it never answers more than `Lines()` lines. A filter your
manifest declares is different, and so are `node` and `service`: apply it, or
refuse the request with `handler.Refuse`, since the person who set it takes the
lines you answer as narrowed.

The handler checks the shape of `contains`, not how your store reads it. So a
block that builds a query from it writes `contains` as quoted text in the
store's own query language and never pastes it in raw. In LogQL, for example,
`contains` becomes a double-quoted string with each backslash and double quote
escaped, as Go's `strconv.Quote` writes it.

The example below is from a block that declares `namespace` and `pod`, and
`ownSelector` and `readStore` stand for that block's own code. `ownSelector`
builds the LogQL selector for every pod the subscription owns, narrowed to
those two filters when they are set. It returns false when a filter names a
namespace or pod the subscription does not own. `readStore` reads the lines
from wherever your block keeps them:

```go
cfg.SubscriptionLogs = func(ctx context.Context, d contract.Desired) ([]string, error) {
	query, ok := ownSelector(d)
	if !ok {
		return nil, nil
	}
	if d.LogsFilters.Contains != "" {
		query += " |= " + strconv.Quote(d.LogsFilters.Contains)
	}
	since, until := d.LogsFilters.Window(time.Now())
	return readStore(ctx, query, since, until, d.LogsFilters.Lines())
}
```

`handler.New` refuses a manifest that lists `logs` without a
`Config.SubscriptionLogs`, and a `Config.SubscriptionLogs` on a manifest that
does not list `logs`, since the platform would then never call it. A handler
may set both fields, and the `GET /logs` keeps answering from the buffer.

### Reading a node's own lines and the values a filter takes

A cluster's nodes write lines outside any pod, such as etcd's or the kernel's.
A block whose log store keeps those lines lists `log-values` beside `logs` in
its manifest's `spec.lifecycle.operations`, as
[the manifest guide](manifest.md#what-each-key-means) shows. That tells the
platform the block reads the `node` and `service` filters. The log store is
wherever the block keeps its lines, such as a Loki or Cockpit instance.

Such a block sets two functions, each of the type
`func(ctx context.Context, d contract.Desired) ([]string, error)`.
`Config.SubscriptionLogs` answers a `logs` request with lines, as in the
section above, and also applies `node` and `service`. It reads them as
`d.LogsFilters.Node` and `d.LogsFilters.Service`, each empty when the request
sets none, and `Own()` never holds them.
`Config.SubscriptionLogValues` answers a `log-values` request with the values
one filter takes.

Each filter narrows the lines of the filters beside it, so the answer holds
only lines meeting all of them, and never a line outside the subscription's
own, as the section above requires. The table shows what `node` and `service`
add, in a block that also declares `namespace` and `pod`.

| Filters set | Lines the block answers |
|---|---|
| `node` alone | The lines that node wrote: its services' lines and its pods' lines |
| `node` with `namespace` or `pod` | That node's lines of that namespace or pod |
| `service` alone | That service's lines from every node, and no pod's line |
| `node` and `service` | That service's lines from that one node |
| `service` with `namespace` or `pod`, with or without `node` | None, so the function returns no line and no error, since a node runs its services outside any pod |

The handler refuses either filter with a 400 naming it when the manifest does
not list `log-values`, because such a block would answer every node's lines as
if no filter were set.

A block that lists `log-values` applies `node` and `service`, or returns a
[`handler.Refuse` error](#errors-refusals-and-panics) naming the one it cannot
apply. It never ignores one, since a wider answer would show other nodes' lines
to a person who asked for one node's. A block may ignore `contains` when its
store cannot apply it.

A `log-values` request is a signed `POST /logs` whose body holds, beside the
fields every request carries, these three:

```json
"operation": "log-values",
"logValues": "node",
"filters": {"since": "2026-07-15T20:15:00Z", "until": "2026-07-15T21:15:00Z"}
```

The function reads `logValues` as `d.LogValues`, the string
`contract.LogValuesNode` or `contract.LogValuesService`, and the window as
`d.LogsFilters.Window(now)`. The platform sends no filter but `since` and
`until` on a `log-values` request, so a block may refuse any other. The
function returns the node names, or the service names, that the
subscription's lines within the window hold. The handler sorts them, drops
repeats and empty values, keeps the first 1,000, whatever `limit` says, and answers
`{"values": ["cp-1", "cp-2"]}`, each request secret scrubbed.

Either function wraps an error its log store caused in `handler.StoreFailed`.
The JSON answer then holds `"failedAt": "store"` beside its `error` field,
which carries the cause, so the platform tells the person the store failed
the read rather than the block. The status stays what the wrapped error gives:
400 for a `handler.Refuse` error, such as a store refusing the read token
the platform leased for this request and passed among its secrets, and 500
for any other.

In this example, `nodesIn` and `servicesIn` stand for your block's own reads
of its log store:

```go
cfg.SubscriptionLogValues = func(ctx context.Context, d contract.Desired) ([]string, error) {
	since, until := d.LogsFilters.Window(time.Now())
	read := servicesIn
	if d.LogValues == contract.LogValuesNode {
		read = nodesIn
	}
	values, err := read(ctx, d.SubscriptionID, since, until)
	if err != nil {
		return nil, handler.StoreFailed(fmt.Errorf("listing the %s values in the log store: %w", d.LogValues, err))
	}
	return values, nil
}
```

`handler.New` refuses a manifest listing `log-values` without a
`Config.SubscriptionLogValues`, and the reverse, as it does for `logs`. It
also refuses one listing `log-values` without `logs`, which the platform's
manifest check refuses too.
