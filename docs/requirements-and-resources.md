# Requirements and resources

This page is for a block author who fills in `requires`, `resources` and
`provides` in the [manifest](manifest.md). It says how to name an entry, how
often it may occur, and how it can depend on a setting the user chose.

The drawing shows how blocks of one app meet: a value that one block's resource
reports becomes an input of another block. It was read from
`contract/blockmanifest.go`, `contract/manifest_v1beta.go` and
`contract/resource_condition.go`.

```mermaid
flowchart LR
    host[Another block of the app]
    mitstack[mitstack]
    block{{Your block}}
    later[A third block]
    host -- provides a<br/>server's outputs --> mitstack
    mitstack -- binds them under your<br/>requirement's name --> block
    block -- reports its own<br/>resources' outputs --> mitstack
    mitstack -- binds those you<br/>provide --> later
```

## Naming an entry

An entry is a type id, such as `github.repository`, or a mapping:

```yaml
requires:
  - github.repository
  - { name: host, type: [aws.ec2-instance, hetzner.server] }
```

| Rule | Why |
|---|---|
| An entry without a `name` is named by its type id | Your code reads it under that name |
| Two entries may not share a name | A request could not tell them apart |
| An entry that lists several types needs a `name` | No single type can name it |
| A resource's name holds no slash and stays the same in every version | mitstack records the resource under it |
| A private type, such as `"@acme/aws.special-bucket"`, is written in quotes. A resource of one needs its own `name` | YAML does not allow a leading `@`, and the id holds a slash |

## What a block requires

mitstack looks in the app for a resource of a listed type and hands your code its
outputs in `d.Bindings["host"]`. `d.RequirementTypes["host"]` says which type met
it.

| You write | How many are bound | When the app offers none |
|---|---|---|
| Nothing more | Exactly one. Two offers are refused | The requirement stays unmet |
| `optional: true` | One or none. Two offers are refused | `d.Bindings` has no entry for it, and the block runs without it |
| `many: true` | All of them, as a list in `d.BindingsAll` | The list is empty, and the block subscribes |
| `when: …` | One, for some values of an input | [Only needed for those values](#depending-on-a-setting) |

`optional` cannot stand beside `many` or `when`. A `many` requirement may carry
`when`, and collects nothing where the inputs leave it out.

An app with a database and an app without one can then share a block:

```yaml
requires:
  - { name: database, type: hetzner.server-postgres-database, optional: true }
```

`kittest.AssertBlock` runs your block once more without each optional
requirement. If your block must refuse there, for a reason no input can tell,
call `handler.Refuse` with a class of your own, such as `missing-registry`, and
[tell the test](testing.md#a-block-that-refuses-without-a-requirement).

## What a block creates

A resource that lists several types is created as one of them, and your block
reports which. A resource takes no `optional`.

### A varying number of one resource

`many: true` lets one entry stand for any number of members, also none:

```yaml
resources:
  - { name: gateway, type: hetzner.server }
  - { name: cloud-worker, type: hetzner.server, many: true }
```

- Report each member as `<entry>/<key>`, such as `cloud-worker/fsn1-1`. The key
  has 1 to 40 lowercase letters, digits and hyphens, and stays the member's for
  its whole life. A report under `cloud-worker` alone is refused.
- Your block must implement `handler.ResourceReporter` or
  `handler.OwnSecretsReporter`, since only a report names the members.
- The entry's one observer, `Config.Observers["cloud-worker"]`, reads each
  member.

`ManifestResource.IsMember` tells whether a name belongs to an entry, and
`ManifestResource.Names` lists an entry's names among those of a request.

## What a block provides

`provides` lists names from your own `resources`. Their outputs, such as a host's
address, reach the blocks that require their type. A `many` entry cannot be
provided, because a binding names one resource.

A provided entry may carry `when`. It is then offered only while the inputs
include it. mitstack refuses a change of your block's inputs or release that
would leave it out while another block uses it, and names those blocks.

## Depending on a setting

`when` makes an entry depend on one input. The input must belong to a type among
your own `resources`, also when a requirement carries the `when`:

```yaml
requires:
  - name: registry
    type: [aws.ecr-repository, github.container-package]
    when: { input: mode, values: [build] }
resources:
  - { name: server, type: hetzner.server }
  - name: spare-volume
    type: hetzner.volume
    when: { input: location, values: [hel1] }
  - name: dedicated-server
    type: hetzner.dedicated-server
    when: { input: robotServerNumber, set: true }
```

| Form | The entry is included when | Allowed on |
|---|---|---|
| `values: [hel1]` | The input holds one of the values | Requirements and resources |
| `set: true` | The input holds any value, also a default | Resources only |

An empty input reads its default. When several of your types declare the input,
its allowed values are those that every type allows, and its default counts only
if every type gives the same one. Entries marked `many` do not count as declaring
an input.

### Which calls see the entry

- A `subscribe`, an `upgrade` and a `validate` reach only the included entries.
  `contract.IncludedResources` and `contract.IncludedRequirements` list them.
- An `unsubscribe` reaches every entry, because a resource that an earlier value
  created may still stand.
- When an upgrade leaves out an entry that exists, your `EnsureResources` must
  remove it. `kittest.CheckBlock` fails a block that leaves it standing.

### Refusals

| When | What is refused | What to do |
|---|---|---|
| The manifest is checked, and in `handler.New` | An input that none of your resource types declares | Name an input of one of your types |
| The same | With `values`: an input without allowed values, or a listed value the input does not allow | Use `set`, or a value from its list |
| The same | `set: false`, `set` beside `values`, or `set` on a requirement | Keep one form |
| `handler.New` | A type that `Config.Types` does not hold, in a block that uses `when` | Add it to your [type snapshot](manifest.md#the-type-snapshot) |
| A request, class `input-value` | A value the input does not allow, or with `values` an empty input without one common default | The user picks an allowed value |
| Your block's report, class `undeclared-resource` | A resource of an entry that the inputs leave out | Report only included entries |

## Naming one value

A binding is one value of a resource. Text that names one, such as a
[template of an outside host](outside-hosts.md), writes it in one of two forms:

| Form | Whose value |
|---|---|
| `requires.<reference>.outputs.<output>` | The resource that met a requirement |
| `resources.<name>.outputs.<output>` | One of the block's own resources |

`contract.CheckBinding` refuses a requirement, resource or output that the
manifest and its types do not have.
