# Writing a block's manifest

This page is for a block author writing `manifest.yaml`, the file that tells
mitstack what a block is and what it creates. It shows a complete manifest,
says what each key means, lists the keys the parser refuses, and explains
block ids, resource types and the type snapshot. The kit's `contract` package
reads every manifest, through `contract.ParseManifest`, and blockverify, the
handler and the platform all judge a manifest by that one parser.

## A complete manifest

The example block's manifest in
[`examples/hetzner-firewall`](../examples/hetzner-firewall/manifest.yaml) is
the smallest a block needs. The manifest below uses every key a block is
likely to need. It runs an API container on a host the app already has, and
it writes a deploy key into the app's GitHub repository:

```yaml
apiVersion: mitstack/v1beta
type: block
metadata:
  id: "@acme/shop-api"
  name: Shop API
  owner: acme
spec:
  version: 1.2.0
  releaseClass: feature
  releaseNote: Your API now answers over HTTP/2. You do not have to do anything.
  description: Runs the shop's API container on the host the app provides.
  requires:
    - github.repository
    - { name: host, type: [aws.ec2-instance, hetzner.server] }
  resources:
    - { name: api, type: [aws.ec2-container, hetzner.server-container] }
    - { name: deploy-key, type: github.actions-secret }
  provides: [api]
  receivesAppSecrets: true
  lifecycle:
    endpoint: https://operators.acme.example/shop-api/hook
    operations: [subscribe, unsubscribe, upgrade, validate, logs]
    contract: kit/v1
    needsCredentialRefresh: true
    settleBudget: 20m
    verbConnections:
      validate: [github]
      unsubscribe: [github, hetzner]
    logFilters:
      - name: container
        description: The container whose lines to read.
        pattern: "[a-z0-9][a-z0-9-]*"
        maxLength: 63
```

## What each key means

A key marked required must be present, and the parser refuses the manifest
without it, naming the key's path.

| Key | Required | What it says |
|---|---|---|
| `apiVersion` | Yes | Always `mitstack/v1beta`, the one manifest version the kit reads |
| `type` | Yes | `block` for a service one app uses, or `capability` for one that serves several apps, such as a shared cluster |
| `metadata.id` | Yes | The block's id, which the signed token in every call for the block, the OBO token, names, as [Block ids](#block-ids) describes |
| `metadata.name` | Yes | The name people see |
| `metadata.owner` | No | The slug of the org that publishes the block, which the platform requires |
| `spec.version` | Yes | The block's version, such as `1.2.0` |
| `spec.releaseClass` | No | What a new version changes, which the platform reads as `correctness-fix`, `feature` or `breaking` |
| `spec.releaseNote` | No | What this version changes for the user, in at most 300 characters, as [The text of a new version](#the-text-of-a-new-version) explains |
| `spec.description` | No | One sentence on what the block does |
| `spec.requires` | No | The resources the block needs from other blocks of the app, by exact type |
| `spec.resources` | Yes | The resources the block creates, by exact type |
| `spec.provides` | No | The names of the resources the block offers the rest of the app |
| `spec.receivesAppSecrets` | No | `true` sends the block every secret the app holds, under `Desired.AppSecrets`, for a block that hands them to the app's own runtime |
| `spec.continuity` | No | The state the block keeps, each entry with a `name`, a `kind`, a `stateful` flag and a `handover`, as [The state a block keeps](#the-state-a-block-keeps) explains |
| `spec.reaches` | No | Every outside host the block's operator calls, each an exact host or a template, as [The hosts an operator calls](#the-hosts-an-operator-calls) explains. The operator is the program you write with this kit, which answers the platform's lifecycle calls |
| `spec.observability` | No | Refused by the platform, which takes the metric series of each resource from its type |
| `spec.lifecycle.endpoint` | No | The HTTPS address of the operator's `/hook` route. The kit accepts a manifest without it, and the platform then calls no address, so only enrolled copies that fetch their jobs serve the release, as [Fetching a copy's jobs from the platform](helpers.md#fetching-a-copys-jobs-from-the-platform) explains |
| `spec.lifecycle.operations` | Yes | The lifecycle calls the operator answers, usually all four, plus `logs` for a block that serves each subscription's own lines, as [Serving a subscription's logs](handler.md#serving-a-subscriptions-logs) explains, `log-values` beside `logs` for a block whose logs read takes the node and service filters, as [the handler guide](handler.md#reading-a-nodes-own-lines-and-the-values-a-filter-takes) explains, and `lease`, an operation the platform sends only to a block that lists it, for a block that mints a short-lived credential of a resource it provides, as [Leasing a short-lived credential](handler.md#leasing-a-short-lived-credential) explains, and `snapshot` with `restore`, the two operations of a block that keeps state it hands over by snapshot, as [Snapshotting and restoring state](handler.md#snapshotting-and-restoring-state) explains |
| `spec.lifecycle.contract` | Yes | `kit/v1`, the lifecycle contract this kit serves and blockverify judges |
| `spec.lifecycle.needsCredentialRefresh` | No | `true` asks the platform for a periodic `validate`, as [The lifecycle keys](#the-lifecycle-keys) explains |
| `spec.lifecycle.settleBudget` | No | How long the platform waits for the block's resources to settle (reach the state a call asked for) |
| `spec.lifecycle.verbConnections` | No | The connections whose secrets a `validate` and an `unsubscribe` need |
| `spec.lifecycle.logFilters` | No | The block's own filters a person may narrow a logs read by, each with a `name`, a `description`, a `pattern` and a `maxLength`, as [The block's own log filters](#the-blocks-own-log-filters) explains |

The platform refuses more than the parser does when you publish a block, and
`contract.CheckManifest` holds those rules once, for the platform and for
blockverify's manifest suite alike. It refuses a `metadata.owner` that is not
an org slug, and a private id under another org's namespace. It refuses a
`metadata.name` outside 2 to 40 characters and a `spec.description` outside 10
to 240. It refuses a `spec.version` that is not strict semver, such as
`v1.2.0`, a `spec.releaseClass` outside the three above, and a
`correctness-fix` with no `spec.releaseNote`. It refuses an endpoint, when
the manifest names one, that is not HTTPS, an operation outside `subscribe`,
`unsubscribe`, `upgrade`, `validate`, `rotate`, `logs`, `log-values`,
`verify-connection`, `lease`, `snapshot` and `restore`, an operation listed twice, `subscribe` without
`unsubscribe`, `log-values` without `logs`, any `spec.observability`, and a
type the platform does not serve. It also refuses a log filter outside the
rules in [The block's own log filters](#the-blocks-own-log-filters). blockverify judges the types against the
block's `type-snapshot.json`, and compares that copy with the snapshot the
platform serves, as [the type snapshot](#the-type-snapshot) explains. The platform alone runs the
checks that need its records, such as whether the version is already
published, and the dry-run apply reaches them.

blockverify compares `spec.version` with the base branch's manifest on a pull
request. A changed version needs both `spec.releaseClass` and
`spec.releaseNote`, as [Running the block checks](block-checks.md) describes.

## The text of a new version

The user reads `spec.releaseNote` when mitstack offers them the version. The
same rule holds for every block:

- It holds at most 300 characters.
- It covers this version alone, and names no earlier version of the block.
- It says what changes for the user, then what the user must do, if anything.
- It leaves out how the operator works inside.

This is a good one:

```yaml
releaseNote: Your pipeline now checks pull requests in half the time. Merge the pull request that mitstack opens to get it.
```

blockverify fails a new version that breaks the first two, and gives the
length it found or the earlier versions the text names. A text may name the
version of another product, such as `Postgres 16.1.0`. So blockverify takes an
earlier number for your block's own only in these places:

- It is the version on the base branch.
- It opens a line or a sentence and a colon follows it, as in a list of changes.
- It follows `since`, `replaces`, or the id or name of your block.

A version that is already on the base branch keeps its text, however long it
is.

## Requirements, resources and what a block provides

A block names what it needs and what it creates by exact resource type (a
type id from mitstack's type catalogue, such as `hetzner.firewall`). Each
entry under `requires` or `resources` is a type id on its own, as in
`github.repository`, or a mapping of `type` and `name`. Either mapping may
also set `many`. The `type` is one id or a list of ids, and an entry that
lists more than one type needs a `name`.

An entry without a name is named by its type id, and the block's code reads it
under that name. Two entries that would share a name are refused, and so is a
resource name holding a slash. A resource's name stays the same across
versions, because the platform records each resource under it.

A type id is a community type, such as `aws.s3-bucket`, or a private type that
an org keeps in the catalogue under its own name, such as
`@acme/aws.special-bucket`. The org part follows the rules for a private block
id, which [Block ids](#block-ids) gives. Write a private type id in quotes,
because YAML does not allow `@` at the start of an unquoted value. A private
type id holds a slash, so a resource of a private type needs its own `name`.

A requirement listing several types is met by whichever of them the app
offers. The request's `requirementTypes` says which type met each
requirement, so the block's code reads `requires.host` the same way whether
an `aws.ec2-instance` or a `hetzner.server` met it. A resource listing several
types is created as one of them, and the block reports which one when it
creates it.

With `many: true`, a requirement collects every resource of its types that the
app offers, as a list, and the block subscribes even when the list is empty.

With `optional: true`, a requirement takes the one resource of its types the
app offers, or none. It suits a block that serves apps with and without a
provider, such as a web app that reads a database only when the app has one:

```yaml
requires:
  - { name: database, type: hetzner.server-postgres-database, optional: true }
```

When the app offers none, the request binds nothing under the requirement's
name, so `Desired.Bindings` and `Desired.RequirementTypes` hold no entry for
it and the block's code runs without it. Two offers are refused, as for any
requirement. A requirement is never both `optional` and `many`, since
`many` already accepts an empty list. It is never both `optional` and `when`
either, since `when` already says for which values it is needed. A resource
entry takes no `optional`.
`kittest.AssertBlock`, the block test that
[Testing a block with kittest](testing.md) describes, runs the block once more
with each optional requirement unbound. So a block that cannot run without its
provider fails there.

A block may also refuse on purpose when an optional requirement is unbound,
for a reason its inputs cannot say. When one input alone decides whether the
block needs the requirement, give it `when` instead, as the section on `when`
below shows. A block that refuses on purpose names the requirement in its
test, in the `UnboundRefusals` field of the `kittest.Block` it hands
`kittest.AssertBlock`. The key is the requirement's reference: its `name` in
the manifest, such as `registry`, or its type when it has no name. The value
is the class of the refusal the block answers. The block's code refuses with
`handler.Refuse(class, format, args...)`, which answers
`refused:<class>: <detail>`, as
[Errors, refusals and panics](handler.md#errors-refusals-and-panics)
explains. Pick a class of the block's own, such as `missing-registry`, and
not `handler.ClassUnboundRequirement`, whose meaning that page gives.

On the run that leaves that requirement unbound, `kittest.AssertBlock` sends
one subscribe in place of
[its usual guards](testing.md#proving-the-guards-with-assertblock). The run
passes only when that subscribe is refused with that class, and the
refusal's detail holds the reference as a whole word. A hyphen or an
underscore counts as part of the word. The subscribe must leave nothing new
carrying the subscription's id. When the test's `Provider` is a
`kittest.RepositoryProvider`, which hands the check a fake repository, the
subscribe must also write nothing there. The check fails the run when the
block subscribes, refuses with another class, fails any other way, or
leaves anything behind.

A resource entry with `many: true` stands for zero or more members of its
type. It suits a resource the block creates a varying number of times, such as
the servers of a node pool. Here the block keeps one gateway and any number of
Cloud workers:

```yaml
resources:
  - { name: gateway, type: hetzner.server }
  - { name: cloud-worker, type: hetzner.server, many: true }
```

The block's `EnsureResources` reports each member under `<entry>/<key>`, such
as `cloud-worker/fsn1-1`, and reports none while the pool is empty. The key is
1 to 40 lowercase letters, digits and hyphens, and it names the member for its
whole life. The handler answers each member under its own name, observes it
through the entry's observer, here `Config.Observers["cloud-worker"]`, and
refuses a report under the entry's own name. A block marking an entry many
must implement `handler.ResourceReporter` or `handler.OwnSecretsReporter`,
because only a report names the members. `ManifestResource.IsMember` tells
whether a name is one of an entry's members, and `ManifestResource.Names` lists
the names an entry stands for among the names a request or a report holds, in
the order the handler observes them.

A resource entry with `when` is created only for some values of one input. It
suits a resource that only some locations need, such as a spare volume kept in
`hel1` alone:

```yaml
resources:
  - { name: server, type: hetzner.server }
  - name: spare-volume
    type: hetzner.volume
    when: { input: location, values: [hel1] }
```

`when.input` names an input that the block's resource types declare, and
`when.values` lists the values that include the entry. The block's inputs are
merged across its entries not marked many. An input's allowed values are the
values every declaring type allows, and its default stands only when every
declaring type gives the same one. A request that leaves the input empty reads
that default. `contract.CheckManifest` refuses an input none of the types
declares, and for a condition listing values it also refuses an input that
declares no allowed values and a listed value the input does not allow, naming
the entry and the input. `handler.New` refuses the
same through `Config.Types`. In a block carrying `when`, it also refuses an
entry not marked many that lists a type `Config.Types` does not hold, since the
condition could not read that type's inputs.

A resource entry may carry `set: true` in place of `values`, so it is created
while its input holds a value and left out while the input is empty. A default
that every declaring type gives counts as a value, so an input with such a
default always includes the entry. `set` suits an input with no allowed values
to list. One case is a dedicated server the user already rents from Hetzner,
which Hetzner's Robot service names by a number: the block creates an entry for
that server only once the user gives its number. Here the type
`hetzner.dedicated-server` declares the input `robotServerNumber`:

```yaml
resources:
  - { name: cluster, type: hetzner.network }
  - name: dedicated-server
    type: hetzner.dedicated-server
    when: { input: robotServerNumber, set: true }
```

The input must still be one the block's resource types declare, but it needs no
allowed values. When it has some, the handler still refuses a value outside
them with class `input-value`. The parser refuses `set: false`, which would
condition nothing. It also refuses `set` beside `values`, even an empty list,
which would say two things. A requirement's condition, described below, takes
no `set`, so the parser and `contract.CheckManifest` refuse it there.

A subscribe, an upgrade and a validate of the block reach only the entries the
request's inputs include, and `contract.IncludedResources` lists them. The
handler refuses the request with class `input-value` when it gives a
condition's input a value the input does not allow. For a condition listing
values, the handler also refuses the request when the input is empty and its
types do not all give the same default. For a `set` condition, an empty input
is no error: the entry is left out. The handler refuses with class
`undeclared-resource` a block that reports a resource of an entry the inputs
leave out. An unsubscribe reaches every entry,
since a resource an earlier input created may still stand. When an upgrade's
inputs leave out an entry that was created, the block's Ensure removes it, and
`kittest.CheckBlock` fails a block that leaves it standing.

A requirement may carry `when` too, so it is needed for some values of one
input and absent for the rest. It suits a block that needs a registry to build
an image in one mode and needs none in another. Here a type among the block's
own `resources` declares the `mode` input:

```yaml
requires:
  - name: registry
    type: [aws.ecr-repository, github.container-package]
    when: { input: mode, values: [build] }
```

A requirement's `when` reads the block's inputs from its resource types, as a
resource's does. A requirement may carry `many` beside `when`, and where the
inputs leave it out it collects nothing. `contract.CheckManifest` and `handler.New` refuse the same
faults, naming the requirement, such as
`spec.requires[0].when: requirement "registry" names input "mode", which none
of the block's resource types declares`. `contract.IncludedRequirements`
lists the requirements a request's inputs include. Where the inputs include
the requirement, it is needed as any requirement without `optional` is. Where
they leave it out, the requirement is absent, and the request binds nothing
under it. `kittest.AssertBlock` runs the block both ways, as the
`conditional-requirement` guard in [Testing a block with kittest](testing.md)
describes.

`provides` names resources from the block's own `resources`, and never an
entry marked many, because a binding names one resource. The outputs of a
provided resource, such as a host's address, reach the other blocks of the app
that require its type.

A provided entry may carry `when`, so the block offers the resource only for
the values that create it. The `spare-volume` example above, providing its
volume, offers it only while `location` is `hel1`:

```yaml
resources:
  - { name: server, type: hetzner.server }
  - name: spare-volume
    type: hetzner.volume
    when: { input: location, values: [hel1] }
provides: [server, spare-volume]
```

The platform hands such an offer to another block only while the providing
subscription's inputs include the entry. While they leave it out, a block
that requires the type gets nothing from that provider, so its requirement
stays unmet unless another provider meets it or the requirement is
`optional`. The platform refuses a change to the providing subscription's
inputs or release that would leave the entry out while another block uses it,
and the refusal names each of those blocks.

A binding is one value the engine hands the block from a resource. It is
written `requires.<reference>.outputs.<output>` for an output of the resource
that met a requirement, and `resources.<name>.outputs.<output>` for an output
of one of the block's own resources. Your code reads a requirement's bindings
in `Desired.Bindings`, keyed by the requirement's name, and those of a `many`
requirement in `Desired.BindingsAll`. `contract.CheckBinding` refuses a
binding that names a requirement or resource the manifest lacks, or an output
that a listed type does not declare.

## The lifecycle keys

`needsCredentialRefresh: true` asks the platform to send the block a
`validate` on a schedule while a subscription is active. An operator that
turns the request's short-lived cloud identity into AWS credentials can then
renew them before the identity's token expires. Inside the operator,
`helpers/credrefresh` or the `cloudid` package holds such a credential between
calls, as [The optional helpers](helpers.md) describes. A manifest without the
key reads as `false`.

To settle means the platform observes the state a call asked for, such as
every resource present after a subscribe. `settleBudget` says how long the
platform keeps waiting after a call, for a block whose install outlasts the
platform's default wait. It takes a positive Go duration such as `75m`, and
the parser refuses zero, a negative value or anything that is not a duration.

A connection is an account the org connected at a provider, such as its
Hetzner Cloud project or its GitHub organisation. A request carries each
connection's secrets in `Desired.Secrets`, under the connection's name, as in
`Desired.Secrets["hetzner"]["api_token"]`. `verbConnections` names, for
`validate` and `unsubscribe`, the connections that call needs. A probe and a
teardown often need less than an install, and the platform stores the
declaration so that it can send each call only what it needs. Until it does,
a `validate` and an `unsubscribe` carry the same secrets as a `subscribe`. The
parser refuses a
verb other than `validate` or `unsubscribe`, and a value that is not a list of
names.

## The block's own log filters

A person who reads a subscription's lines can narrow them by the common
filters `since`, `until`, `contains`, `limit`, `node` and `service`, as
[the handler guide](handler.md#reading-only-the-lines-a-person-asked-for)
describes. Those are built in, and no manifest declares them. A block whose
lines carry something more to narrow by, such as a container, declares it under
`spec.lifecycle.logFilters`:

```yaml
lifecycle:
  operations: [subscribe, unsubscribe, upgrade, validate, logs]
  contract: kit/v1
  logFilters:
    - name: namespace
      description: The Kubernetes namespace whose lines to read.
      pattern: "[a-z0-9]([-a-z0-9]*[a-z0-9])?"
      maxLength: 63
    - name: pod
      description: The Kubernetes pod whose lines to read.
      pattern: "[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*"
      maxLength: 253
```

Each entry needs all four keys, and `contract.CheckManifest` holds them to
these rules:

| Key | What it says | What it may hold |
|---|---|---|
| `name` | The name the filter travels under in a request | At most 40 lowercase letters, digits and single hyphens, unique in the list and not one of the common filters |
| `description` | What a person who reads the block's logs is told the filter does | 10 to 240 characters |
| `pattern` | A Go regular expression a value must match from its first character to its last | At most 256 characters, which must compile |
| `maxLength` | The most characters a value may hold | 1 to 256 |

A manifest lists at most ten filters, and only a manifest that lists `logs`
in `spec.lifecycle.operations` may list any. With or without `logFilters`, only
a block that also lists `log-values` takes `node` and `service`.

Declare every filter your block reads. Once a manifest declares any, the
block's handler refuses each filter that is neither declared nor common. While
it declares none, the handler checks the common filters alone and passes any
other on unchecked.

This holds for `namespace` and `pod` too. In releases up to v0.117.0, block-kit
checks those two itself, declared or not. It holds them to the Kubernetes name
rules and refuses one sent as anything but text. A later release checks them
only against your manifest. So if your block reads them, raise block-kit to
v0.117.0 and declare both in your manifest, before you take a later release.
The two entries above keep the Kubernetes rules.

If your block takes a later release without declaring them, a `namespace` or
`pod` sent as anything but text is not refused. Your block never sees that
value, so it answers more lines than the person asked for.

block-kit reads this key from v0.117.0 on, and an older release refuses the
whole manifest, as it does for every key it does not know. So the platform must
run v0.117.0 or later before a block declares a filter. In the change that adds
the key, raise block-kit in the block's `go.mod`, and in the `uses:` line and
the `kit-ref` input of its workflow, which
[the block checks guide](block-checks.md) describes.

## The state a block keeps

A block that keeps data declares it under `spec.continuity`, so that a
replacement of its server can carry the data across. This section is for a
block writer whose block keeps a database, a secrets store or a volume. A
replacement is an upgrade the user confirms in which the block creates a
resource that holds data again, such as its server, on the same subscription.
A unit is one entry under `spec.continuity`. A snapshot copies a unit's data
out before the old server goes, a restore puts it onto the new one, and a
handover is the output a snapshot publishes for the restore to read. A block
that keeps no state leaves the key out, and its manifest parses as it always
did. An empty list, `continuity: []`, parses the same way as no key.

```yaml
spec:
  continuity:
    - name: app-data
      kind: postgres
      stateful: true
      handover: snapshot
    - name: gateway
      kind: server
      stateful: false
      handover: none
  lifecycle:
    operations: [subscribe, unsubscribe, upgrade, validate, snapshot, restore]
    # the other lifecycle keys are left out here
```

Each entry holds four keys, and the parser refuses an entry that leaves one
out, naming its path, as in `spec.continuity[0].handover is required`.

| Key | What it says |
|---|---|
| `name` | The unit a snapshot and a restore name, unique in the block and in lowercase kebab case, such as `app-data` |
| `kind` | A free label for what the state is, such as `postgres`, `openbao` or `volume`. The parser requires it and holds it to no list |
| `stateful` | `true` when the user would miss the contents, `false` for state that can be rebuilt. The kit requires the key and gives it no effect of its own, so the parser accepts `stateful: true` with `handover: none`, which declares data that nothing carries across a replacement |
| `handover` | `snapshot` when the snapshot and restore operations carry the state across, or `none` when nothing does. The key is required either way, so a block says which it is |

The parser also refuses a `handover` other than `none` and `snapshot`, a
`name` used twice, and a `name` that is not lowercase letters and digits in
groups joined by single hyphens. `contract.CheckManifest` refuses an entry whose handover is
`snapshot` while the operations leave out `snapshot` or `restore`, and refuses
either operation when no entry hands over by snapshot. A block answers the two
operations through `handler.Snapshotter`, as
[Snapshotting and restoring state](handler.md#snapshotting-and-restoring-state)
explains.

## The hosts an operator calls

A block lists under `spec.reaches` every outside host its operator calls. The
operator is the program you write with this kit, which answers the platform's
lifecycle calls. The key `reaches` is a different key from the `reach` of a
[capability manifest](#the-sections-of-a-capability-manifest), which names the
capability whose connection reaches this one. This section is for a block
writer whose operator calls a provider's API, a customer's own address or any
other host outside the machine it runs on.

The kit's parser, `contract.ParseManifest`, reads the key and checks every
entry. The kit's test checks in
[Proving the hosts your block reaches](testing.md#proving-the-hosts-your-block-reaches)
hold a block's calls against it. A platform built on an
earlier kit refuses a manifest that carries it, as it refuses any key it does
not know. A platform built on the kit release that carries the key accepts
such a manifest. The rest of this section says what the platform release that
takes it is to do.

The platform is to let each operator reach the hosts its block lists and no
others. It runs each operator on a Kubernetes cluster or a Docker host that an
org, a team's account on mitstack, holds for running operators. It may run
several copies of one operator there, each a running instance of the same
program. That cluster or host is to run an egress guard, a proxy that stands
in front of every copy and opens a connection only to a host on its block's
list. So every entry is to yield exact hosts and never a pattern. An operator
whose block lists no host is to reach only the platform itself.

An entry is a fixed host, such as `api.example.com`, or a template that the
platform is to fill into exact hosts. A placeholder in curly braces stands for
exactly one label, the part of a name between two dots. A port follows a
colon and is 443 when the entry names none. The platform is to fill each
template once for every subscription of the block, a subscription being one
app's use of it, with that subscription's own values.

A placeholder's name is a letter, then up to 62 letters, digits, underscores
and hyphens, and the parser checks that shape alone. The platform is to fill
it from the value of that name for the subscription, which is one of two
kinds:

- an [input](#keys-the-parser-refuses), a setting the subscriber gives a
  resource type the block creates, such as `{location}`;
- or an [output](#requirements-resources-and-what-a-block-provides), a value
  the block's resources report once they exist, such as `{bucket}`.

An output your provider names only while an operation runs reaches the
platform early through `handler.HandOver`, as
[the handler guide](handler.md#handing-over-a-value-your-provider-just-made)
explains.

A placeholder whose name matches neither is to fill no host until a value of
that name exists. The subscription's own id is planned as a source too, but no
placeholder name stands for it yet, so write templates from inputs and outputs
only.

```yaml
spec:
  reaches:
    - api.example.com
    - "{queue}.queues.{region}.example.com"
    - "{bucket}.s3.example.com:8443"
    - "{appHost:name}"
```

In this sample, `{queue}` and `{bucket}` are outputs, the names of a queue and
a bucket the block creates. `{region}` is an input the subscriber sets.
`{appHost:name}` stands for the subscriber's own host name, as the next
paragraph explains.

A placeholder marked `:name`, as `{appHost:name}`, is a whole-name
placeholder. It stands alone as the host, and the one-label rule does not
apply to it. The platform is to fill it only from a value a person types, such
as an input naming the subscriber's own shop, and never from an output, so an
operator cannot widen its own list. The value must itself be one exact host.

A list output, a JSON array of strings, is to yield one host for each item. A
value for a one-label placeholder is to be refused when it holds a dot, a `*`
or an address, so such a placeholder never widens a template into many hosts.

The parser refuses each entry below, naming its path. A list whose second
entry is `*.example.com` fails with
`spec.reaches[1]: "*.example.com" holds a wildcard`.

| Entry | Why the parser refuses it |
|---|---|
| `*.example.com` | It holds a wildcard |
| `.example.com` or `api.example.com.` | It holds an empty label, so it names a suffix |
| `api-[0-9].example.com` | A label holds a character no DNS label holds, so it is a pattern |
| `10.0.0.1` or `2001:db8::1` | It is an IP address |
| `127.1` or `0x7f.1` | Its last label starts with a digit, so a resolver could read it as an IPv4 address |
| `10.0.0.0/8` | It is an IP range |
| `https://api.example.com` | It carries a scheme |
| `api.example.com/v1` | It carries a path |
| an empty entry, or `:443` | It names no host |
| `localhost` | It is a name of one label |
| `api.example.com:22` | Port 22 is never admitted, since an operator opens no SSH connection |
| `api.example.com:0443` or `api.example.com:+443` | The port is not written in plain digits without a leading zero |
| `api-{region}.example.com` | A placeholder shares a label with text |
| `{tenant}.com`, `api.{region}.com` or `{shop}.co.uk` | Only a public suffix follows the last placeholder, so the template would name hosts of many owners |
| `api.example.{tld}` | It ends in a placeholder, so the template would name hosts under any domain |
| `api.{zone:name}` | A whole-name placeholder shares the host with other labels |

The parser also refuses a capital letter in a fixed label, a label over 63
characters, a name over 253 characters and a port outside 1 to 65535. It
refuses an entry naming the host and port of an earlier one, so
`api.example.com` and `api.example.com:443` cannot both appear. The kit's
JSON Schema, `contract/manifest.schema.json`, which an editor can check a
manifest against, cannot state these rules. So an editor that checks the
schema alone accepts entries the parser refuses.

The fixed labels after a template's last placeholder must hold a registered
domain, so the template names hosts of one owner. A public suffix is a name
under which anyone may register a domain, such as `com` or `co.uk`. The parser
refuses a template whose fixed labels after its last placeholder are no longer
than their public suffix. So it refuses `{shop}.co.uk` and accepts
`{shop}.example.co.uk`, and its message names the suffix and a form it would
accept:

```text
"{shop}.co.uk" keeps only "co.uk" after its last placeholder, a public suffix under which anyone may register a name, so it would name hosts of many owners; put a registered domain such as "example.co.uk" after the last placeholder
```

The parser reads the suffixes from the Public Suffix List, through the Go
team's `golang.org/x/net/publicsuffix`. It counts only the suffixes ICANN
manages, the body that runs top-level domains. A provider also lists its own
tenant suffix there, such as `s3.amazonaws.com`, and the parser treats that
suffix as the provider's registered domain. So `{bucket}.s3.amazonaws.com`
passes, since each of its hosts is a name the provider serves. A top-level
domain the list does not hold, such as `internal`, counts as a suffix of its
own.

The key is optional. A manifest without it parses as it always did, and
`reaches: []` parses the same way.

A block's own code needs none of the functions below, since the parser
already checks every entry when it reads the manifest. They are exported for
the platform, which is to fill and admit hosts with them.
`contract.ParseReachTemplate` reads one entry into its
labels, placeholders and port. `contract.IsReachLabel` and
`contract.IsReachHost` judge a filled value and a filled host by the same
rules the parser holds. `ReachTemplate.Admits` reports whether one entry
names a given host and port. The test check in
[Proving the hosts your block reaches](testing.md#proving-the-hosts-your-block-reaches)
uses it to judge each host a block's tests call.

`contract.OnSharedProviderDomain` reports whether a host is or lies under a
suffix a provider lists in the list's private section, such as
`s3.amazonaws.com` or `github.io`. Each of that provider's customers may hold
a name there, so a name an operator learns there may be another customer's.
The platform is to let a host on such a domain join a block's hosts only when
a value the subscription already holds fills it, such as a bucket's name the
block reports as an output. An IPv4 or IPv6 address written without a zone,
the empty string, and a name in the label form below under a top-level domain
the list lacks are never on a shared domain.

The function compares a host in its ASCII form, the one the list holds its
suffixes in, so pass a name written in Unicode in its punycode form, such as
`x.xn--gnstigbestellen-zvb.de`. It lowercases the letters A to Z alone and
then holds each label to lowercase ASCII letters, digits and inner hyphens. A
name with any other character, such as one in Unicode, one holding `_` or
`%`, or one ending in two dots, reads as shared, so a caller refuses it rather
than misjudge its spelling. The answer is only as complete as the list: a
domain a provider shares between its customers without listing it reads as not
shared.

## The sections of a capability manifest

A manifest whose `type` is `capability` and that connects an org to a vendor
holds four more sections under `spec`, which the platform reads to draw the
capability and to connect an org to it. A `block` manifest that holds one is
refused by `contract.CheckManifest`. This manifest is `sendcloud`, whose only
operation is `verify-connection`, so it declares no resource:

```yaml
apiVersion: mitstack/v1beta
type: capability
metadata:
  id: sendcloud
  name: Sendcloud
  owner: mitstack
spec:
  version: 1.0.0
  description: Parcels an app ships through Sendcloud.
  presentation:
    vendor: Sendcloud
    category: Delivery
    mark:
      - rect: { x: 3.5, y: 9, width: 17, height: 11, rx: 1 }
      - path: { d: "M3.5 9L6 5h12l2.5 4" }
  connection:
    mechanism: stored-token
    tokenSchema:
      - { name: public_key, secret: true, description: "Sendcloud public key" }
      - { name: private_key, secret: true, description: "Sendcloud secret key" }
  lifecycle:
    endpoint: https://api.mitstack.dev/operators/capabilities/sendcloud/hook
    operations: [verify-connection]
    contract: kit/v1
```

| Section | What it says |
|---|---|
| `presentation` | The `vendor`, the `category` the Capabilities page groups it under, and an optional `mark`: a list of shapes, each a `path`, `circle`, `rect`, `line`, `polyline`, `polygon` or `ellipse` whose attributes are numbers, or for a `path` its `d` string. Each list item holds exactly one shape |
| `connection` | The `mechanism`, one of `oidc`, `oauth-app` and `stored-token`. A `stored-token` connection lists its `tokenSchema` fields, each with a `name`, `secret`, optional `description`, optional `allowedValues` and an optional `optionalGroup` that makes the field optional but given with its group. An `oidc` connection may set `audience`, an `oauth-app` connection `installHint` and `heldOnlyByGrant`, and any connection a `driver` and an `objectStorage` key pair |
| `kinds` | The resource kinds, in lowercase kebab case, that decide the capability's scope |
| `reach` | The `capability` whose connection reaches this one |
| `docs` | Where the connect guide lives in git: `source` with `git`, `ref` and `path`, an `index`, and optional `pages` and `links`. A block may declare it too |

A manifest that lists `verify-connection` lists nothing else, and holds a
`stored-token` connection, since only a stored credential is checked.
[Serving a capability](handler.md#checking-an-orgs-credential-with-verify-connection)
shows how the operator answers it. A capability creates no resources of its
own, so `spec.resources` may be absent, while a `block` that lists none is
refused.

## Keys the parser refuses

`contract.ParseManifest` reads strictly. It refuses any key the
`mitstack/v1beta` types do not name, naming the key's path, so a typo fails at
parse time instead of being ignored. It also refuses any other `apiVersion`.

The retired version, `mitstack/v1alpha`, had keys such as `spec.dependsOn`. A
v1beta manifest that carries one is refused like any other unknown key. So is a top-level `kind`, a
`spec.layer`, a `spec.params`, and `kind`, `in`, `on` or `inputs` on an entry.
The parser judges the grammar of type ids only, so it needs no type snapshot.

A manifest declares no inputs of its own. An input is a setting a resource
type declares in the platform's catalogue, such as the `location` and
`serverType` of `hetzner.server`. When someone subscribes an app to your
block, the platform asks them for the inputs of each type the block creates,
and `GET https://api.mitstack.dev/v1/resource-types` lists each type with its
inputs. Your block reads a value under the input's name, as in
`d.Params["location"]`, or a secret one from `Desired.SecretInputs`. A
setting none of your types declares belongs in a type's file in the
catalogue, as a new input.

The kit ships the JSON Schema for `mitstack/v1beta` as
`contract/manifest.schema.json`, generated from the same Go types, and an
editor can validate a manifest against it. A kit test fails when the
committed file differs from what the types generate.

## Block ids

`metadata.id` is a community id or a private id. A community id is a bare
slug, such as `billing-db`, and mitstack assigns it. A private id sits under
its org's name, as in `@acme/billing-db`, so two orgs can each hold a private
block named `api`. Each part is a slug of 1 to 40 lowercase letters, digits
and dashes that starts and ends with a letter or digit.

Write a private id in quotes, as in `id: "@acme/billing-db"`, because YAML
does not allow `@` at the start of an unquoted value. blockverify's manifest
suite refuses an id that `contract.ParseBlockID` refuses.
`contract.ParseCapabilityID` reads a capability's id the same way, and
`contract.ParseResourceTypeID` reads a type id such as `aws.ebs-volume` or
`@acme/aws.special-bucket`.

## The type snapshot

Resource types live in mitstack's type catalogue, not in the kit. The type
snapshot is one numbered version of that catalogue as JSON. It lists each type
with the outputs it declares, whether it is stateful, and the other facts the
kit's checks read, such as how an observer finds a resource of the type. The
platform serves the newest version to anyone, with no token, at
`GET https://api.mitstack.dev/v1/resource-types/snapshots/latest`. A block
keeps a copy in its `type-snapshot.json`. blockverify compares that copy with
the served snapshot in each type the manifest requires or declares. It
compares every field of the type's entry and each of its outputs, and leaves
out only the entry's `version`. So a copy needs those types' entries and may
hold the whole snapshot. One command writes the whole snapshot:

```sh
curl -fsS https://api.mitstack.dev/v1/resource-types/snapshots/latest -o type-snapshot.json
```

`contract.ParseTypeSnapshot` reads a snapshot, and
`contract.CheckManifestTypes` refuses a manifest entry listing a type the
snapshot does not hold. `contract.CheckManifest` also judges each resource's
`when` against the inputs the snapshot lists for its types. A block passes the
snapshot to `handler.New` as `Config.Types`.

| Snapshot field | What it means |
|---|---|
| `id` | The type's id, such as `aws.s3-bucket`, which a manifest names |
| `version` | The number of this version of the type in the platform's store. blockverify leaves it out when it compares a block's copy with the served snapshot |
| `outputs` | Each output a resource of the type reports, with `required` when every such resource must report it and `secret` when its value is secret, such as a role's ARN or a cluster's credential. `outputs` is a list, and one entry reads `{"name": "bucketName", "secret": false, "required": true, "schema": {"type": "string", "pattern": "^[a-z0-9-]+$"}}`. An output's `schema` holds the JSON Schema its type declares for the value, and is absent when the type declares none. The kit reads `schema` from v0.48.0 on and holds it in `contract.SnapshotOutput`. blockverify compares it between a block's copy and the served snapshot, and no check of the kit judges a value against it yet. An earlier kit reads the snapshot and ignores the field |
| `inputs` | Each input the platform asks for when an app subscribes to a block creating the type, such as `{"name": "location", "default": "nbg1", "allowedValues": ["fsn1", "nbg1", "hel1"]}`. The kit holds each input's `name`, `default` and `allowedValues` in `contract.SnapshotInput`, and reads them to judge a resource's `when`. The served snapshot carries more fields for each input, such as its `label`, which the kit leaves out. blockverify compares the three the kit holds, so a copy that leaves out a type's inputs fails until the command above writes it again |
| `stateful` | A resource of the type can hold data, so replacing it loses the data |
| `parts` | The objects that exist only to serve one resource of the type, such as the push role of an ECR repository, each with its `type` and `count`, the most one resource holds |
| `endsWithSubscription` | The resource's absence cannot be observed, so it ends when the block's unsubscribe succeeds |
| `providerHoldsNothing` | The resource is a record its block hands out, such as a runner label, and no provider holds an object of it, so no lister lists one |
| `health` | How fresh the platform keeps its reading of a resource of the type: it reads the resource again within that time. Written as `"health": {"freshness": "6h"}`. Its `freshness` is a Go duration, such as `"90m"` or `"6h"`, which `SnapshotType.FreshnessLimit` reads, and a validate's answer sets each present resource's `nextReadAt` that long after the handler read it, as [What the answer carries](handler.md#what-the-answer-carries) explains. `ParseTypeSnapshot` refuses a `freshness` that is no positive duration. A type with no `health` takes the platform's default of one hour |

`endsWithSubscription` marks a type such as `github.scaffold-contribution`,
the starter files a block commits into the app's repository. They stay in the
repository's history after unsubscribe, so no observer can prove them gone.
`providerHoldsNothing` marks a type whose resource stands for no provider
object, such as a runner label an app writes into its workflow. The checks in
[Testing a block](testing.md) then want no listed object for it and an absent
answer when it is torn down.
`contract.ParseTypeSnapshot` refuses a part with no type, a part whose type
the snapshot does not hold, and a count below one.

```json
{"id": "aws.ec2-instance", "parts": [{"type": "aws.iam-role", "count": 2}, {"type": "aws.iam-instance-profile", "count": 1}, {"type": "aws.elastic-ip", "count": 1}]}
```

## Reading a manifest in Go

`contract.ParseManifest` returns a `contract.Manifest`, which holds the
`apiVersion` and a `*contract.BlockManifest`, the parsed document itself.
`m.ID()` and `m.Version()` read through it, and
`m.Block.Spec.Resources` holds each resource as a
`contract.ManifestResource`. Its `Types` holds the listed ids, and its `Type`
holds the one id of an entry that lists one. A test reads a manifest through
`kittest.ReadManifest`, as [Testing a block](testing.md) describes.
