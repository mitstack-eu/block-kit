# Writing a block's manifest

This page is for a block author who writes `manifest.yaml`, the file that tells
mitstack what a block is, what it needs and what it creates. It shows a complete
manifest, says what each key means, and lists what is refused.

| Your question | Page |
|---|---|
| How do I say what my block needs, creates and offers, also when it depends on a setting? | [Requirements and resources](requirements-and-resources.md) |
| Which hosts may my operator call? | [The hosts an operator calls](outside-hosts.md) |
| How do I declare filters for the logs? | [Adding filters of your own](logs.md#adding-filters-of-your-own) |
| How do I describe a provider that an org connects to? | [Writing a capability's manifest](capability-manifest.md) |

## Who reads a manifest

One parser and one set of rules judge your manifest everywhere, so a manifest
that passes on your machine is not refused later for its form. The drawing was
read from `contract/manifest_check.go`, `contract/manifest_decode.go`,
`handler/manifest.go` and `verify/`.

```mermaid
flowchart TD
    author([Block author])
    manifest{{manifest.yaml}}
    snapshot[type-snapshot.json]
    checks[blockverify]
    handler[handler]
    mitstack[mitstack's catalogue]
    user([User])
    author -- writes --> manifest
    author -- copies the types<br/>into --> snapshot
    checks -- judges --> manifest
    checks -- looks types<br/>up in --> snapshot
    checks -- compares your copy<br/>with --> mitstack
    handler -- reads the operations<br/>and resources of --> manifest
    mitstack -- judges at<br/>publishing --> manifest
    user -- subscribes an<br/>app from --> mitstack
```

## A complete manifest

The [example block](../examples/hetzner-firewall/manifest.yaml) has the smallest
one. This manifest uses most keys. Its block runs a container on a host that the
app already has, and writes a deploy key into the app's repository:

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
  releaseNote: 1.2.0 serves the API over HTTP/2.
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
```

## What each key means

| Key | Required | What it says |
|---|---|---|
| `apiVersion` | Yes | Always `mitstack/v1beta` |
| `type` | Yes | `block` for one app, or `capability` for something that serves several |
| `metadata.id` | Yes | [The block's id](#block-ids) |
| `metadata.name` | Yes | The name people see, 2 to 40 characters |
| `metadata.owner` | To publish | The slug of the org that publishes the block |
| `spec.version` | Yes | A strict version such as `1.2.0`, without a `v` |
| `spec.releaseClass` | No | `correctness-fix`, `feature` or `breaking` |
| `spec.releaseNote` | With `correctness-fix` | One paragraph on what the version changes |
| `spec.description` | To publish | One sentence, 10 to 240 characters |
| `spec.requires` | No | [What the block needs](requirements-and-resources.md#what-a-block-requires) from other blocks |
| `spec.resources` | Yes, for a block | [What it creates](requirements-and-resources.md#what-a-block-creates) |
| `spec.provides` | No | [What it offers](requirements-and-resources.md#what-a-block-provides) to other blocks |
| `spec.receivesAppSecrets` | No | `true` sends the block every secret of the app |
| `spec.continuity` | No | [The data the block keeps](#the-state-a-block-keeps) |
| `spec.reaches` | No | [The outside hosts](outside-hosts.md) its operator calls |
| `spec.docs` | No | [Where the block's guide lives](capability-manifest.md#the-sections-of-its-own) |
| `spec.lifecycle.endpoint` | No | The `https` address of the operator's `/hook`. Without it, only operators that [fetch their jobs](run-an-operator.md#fetching-jobs-instead-of-being-called) serve the block |
| `spec.lifecycle.operations` | Yes | [The calls the operator answers](#the-operations) |
| `spec.lifecycle.contract` | Yes | Always `kit/v1` |
| `spec.lifecycle.needsCredentialRefresh`, `settleBudget`, `verbConnections` | No | [The lifecycle keys](#the-lifecycle-keys) |
| `spec.lifecycle.logFilters` | No | [Filters of your own](logs.md#adding-filters-of-your-own) for the logs |

On a pull request, blockverify compares `spec.version` with the base branch. A
changed version needs both `releaseClass` and `releaseNote`.
[When you must raise it](block-checks.md#when-you-must-raise-the-version) is
part of the block checks.

### The operations

| List | When |
|---|---|
| `subscribe`, `unsubscribe`, `upgrade`, `validate` | Always, for a block that creates something. `subscribe` needs `unsubscribe` |
| `logs`, and `log-values` beside it | [The operator serves log lines](logs.md) |
| `lease`, `verify-connection` | [It hands out or checks a credential](credentials.md) |
| `snapshot` and `restore` | [It hands data over](replacements.md) |
| `rotate` | The check accepts the word, and the kit's handler does not serve it |

An operation listed twice or outside this table is refused.

## The lifecycle keys

- **`needsCredentialRefresh: true`** asks for a `validate` on a schedule while a
  subscription is active, every 45 minutes by default. It suits an operator that
  [holds a short-lived cloud credential](aws-and-s3.md) and must renew it.
- **`settleBudget`** says how long mitstack waits until the block's resources are
  as the call asked, such as `75m`. Without it, mitstack waits 30 minutes by
  default. It must be a positive duration.
- **`verbConnections`** names the connections whose secrets a `validate` and an
  `unsubscribe` need. A connection is an account the org connected at a
  provider, such as `hetzner`.

List every connection that your observers and your `Delete` use. mitstack leaves
out the secrets of a required connection you did not list, on an `unsubscribe`
and on each `validate` that [must write nothing](answer-a-validate.md#when-a-validate-may-write).
Other calls carry them all. Only `validate` and `unsubscribe` may stand here,
each with a list of names.

## Block ids

| Form | Example | Who gives it |
|---|---|---|
| Community id | `billing-db` | mitstack assigns it |
| Private id | `"@acme/billing-db"` | You, under your org's slug, which must equal `metadata.owner` |

Each part has 1 to 40 lowercase letters, digits and dashes, and starts and ends
with a letter or digit. Write a private id in quotes, because YAML does not allow
`@` at the start of a plain value.

## What is refused

`contract.ParseManifest` refuses a missing required key, any key it does not
know, and any other `apiVersion`. It names the key's path, so a typing error
fails at once.

`contract.CheckManifest` holds the limits in the table above, for blockverify and
for mitstack alike. It also refuses a type that mitstack does not serve, and
`spec.observability`, because each type brings its own metrics. mitstack alone
checks what needs its records, such as whether the version was published before.

**A manifest declares no settings.** A resource type is an entry in mitstack's
catalogue, and each setting, called an input, belongs to one, as `location` belongs
to `hetzner.server`. mitstack asks the user
for the inputs of each type your block creates, and your code reads them in
`d.Params` or `d.SecretInputs`. A setting that no type has must be added to a
type in mitstack's catalogue.
`GET https://api.mitstack.dev/v1/resource-types` lists the types with their
inputs.

An editor can check a manifest against `contract/manifest.schema.json`.

## The type snapshot

Resource types live in mitstack's catalogue. The type snapshot is one numbered
version of it as JSON. Your block keeps a copy in `type-snapshot.json`, which the
checks and the handler read. Anyone can fetch the newest, without a token:

```sh
curl -fsS https://api.mitstack.dev/v1/resource-types/snapshots/latest -o type-snapshot.json
```

blockverify compares your copy with the served one, for each type that your
manifest names, and leaves out only `version`. When it reports a difference, run
the command again. A copy may hold just the types you name.

| Field of a type | What it means |
|---|---|
| `id` | The type's id, such as `aws.s3-bucket` |
| `version` | The number of this version of the type |
| `outputs` | Each value a resource reports. `required` means always, `secret` means a secret value, and `schema` describes its form. No check of the kit judges a value by `schema` yet |
| `inputs` | Each setting, with its `name`, `default` and `allowedValues` |
| `stateful` | A resource of the type can hold data, which replacing it loses |
| `parts` | Objects that exist only for one such resource, such as the role of a repository, each with a `type` and the most (`count`) one resource has |
| `endsWithSubscription` | Nobody can observe that the resource is gone, such as files in a repository's history. It counts as gone when the `unsubscribe` succeeds |
| `providerHoldsNothing` | No provider has an object for it, such as a runner label |
| `health` | How old a reading may be, as in `{"freshness": "6h"}`. mitstack uses one hour for a type without it |
| `observeSpec` | [How the kit reads the resource](observe.md#observing-a-type-that-carries-an-observe-spec) without code of yours |

`contract.ParseTypeSnapshot` reads a snapshot. It refuses a part whose type is
missing or unknown, a `count` below one, and a `freshness` that is no positive
duration.

## The state a block keeps

A block that keeps a database, a secrets store or a volume declares it, so that
[a replacement](replacements.md) can carry the data over:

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
```

Each entry needs all four keys:

| Key | What it says |
|---|---|
| `name` | A unique name in lowercase words joined by single hyphens |
| `kind` | A word of your own for what it is, such as `postgres` |
| `stateful` | `true` when a user would miss the contents. It has no effect in the kit |
| `handover` | `snapshot` when the block's snapshot carries it over, or `none` when nothing does |

**Data with `stateful: true` and `handover: none` is lost in a replacement,** and
the kit accepts that. An entry with `snapshot` needs both operations listed, and
the operations need such an entry. Leaving the key out and `continuity: []` mean
the same.

## Reading a manifest in Go

`contract.ParseManifest` returns a `contract.Manifest`. `m.ID()` and
`m.Version()` read it, and `m.Block.Spec.Resources` holds the resources, each
with its `Types`. `Type` is set when an entry lists one type. A test uses
[`kittest.ReadManifest`](testing.md#reading-a-manifest-in-a-test).
`contract.ParseBlockID`, `ParseCapabilityID` and `ParseResourceTypeID` read the
ids.
