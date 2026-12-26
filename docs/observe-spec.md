# Letting the kit read a resource

This page is for a block author. A resource type is an entry in mitstack's catalogue,
such as `aws.s3-bucket`. When the type has an `observeSpec` in the
[type snapshot](manifest.md#the-type-snapshot), the kit reads the resource, and you
write no observer. The page says how to turn that on, what each answer means and
how to add what the kit cannot see.

An observe spec tells a program how to find and read a resource of the type. The
kit uses only the type, the identity your block recorded and the subscription's
id. So a bucket gets the same answer, whether Go code, OpenTofu or a person made
it.

## How a check runs

The drawing was read from `observe/spec.go`, `handler/fullread.go` and
`handler/kit_read_amendment.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant H as handler
    participant K as Kit observer
    participant P as Provider
    participant B as Your code
    M->>H: validate
    H->>K: read this resource
    alt last full read under six hours ago
        K->>P: probe: the object and its tag
    else older or not known
        K->>P: full read: the whole object and all that has the tag
    end
    P-->>K: what stands, or an error
    K-->>H: present, absent, unknown or an error
    opt a full read found it and you wrote CheckFullRead
        H->>B: the provider's whole document
        B-->>H: a problem, or nothing
    end
    opt the read gave no error and you wrote AmendKitRead
        H->>B: the answer so far
        B-->>H: more outputs, or a reason to hold
    end
    H-->>M: the answer for the resource
```

A `subscribe`, an `upgrade` and an `unsubscribe` only probe. The time of the last
full read is kept in memory, so a restarted operator reads each resource in full
at its next `validate`. Every read writes one line to the operator's log,
without outputs or identities, and `failed` stands there for an error:

```text
observe: subscription sub-1 resource "data" aws.s3-bucket probe: present
```

## Turning it on

Set `Config.KitObserver` to an `observe.KitObserver` with the provider client
that the spec needs. Each method is one request to the provider.

| Field | For a spec whose `fullRead` names | Methods you implement |
|---|---|---|
| `AWS` | `cloudControl`, such as `AWS::S3::Bucket` | `Exists`, `Tags`, `GetResource` and `ResourceARNs`, and `SSMOnline` when the spec's `usable` names `ssmOnline` |
| `Hetzner` | `collection`, such as `/servers/{id}` | `Get` for the path with the identity in it, and `ListByLabel` |

| Refused | By | What to do |
|---|---|---|
| The client that the spec needs is missing | `handler.New` and `kittest.AssertBlock` | Set it |
| This release cannot run the spec: no `usable` read, an unknown read, or more reads than `maxReads` | The same | Raise block-kit, or fetch the [type snapshot](manifest.md#the-type-snapshot) again |
| Your block has its own observer for the resource | `kittest.AssertBlock`, since the kit would never call it | Remove that observer |

This is the spec of `aws.s3-bucket`:

```json
{"find": {"tag": "mitstack:subscription", "identity": "bucket"},
 "probe": {"reads": ["tags", "existence"], "maxReads": 4},
 "usable": ["existence"],
 "fullRead": {"cloudControl": "AWS::S3::Bucket"}}
```

## What each answer means

| What the kit finds | Answer |
|---|---|
| The recorded object exists, has the subscription's tag and is usable | Present |
| It has the tag and is not usable yet | Unknown, naming the read that did not pass |
| It has no tag, or another subscription's | Unknown, naming the tag. A teardown never deletes it |
| It does not exist, and nothing else has the tag | Absent |
| It does not exist, but an object that nobody recorded has the tag | Unknown, naming that object |
| No identity is recorded | Unknown, without a call. During an `unsubscribe` the tag decides: absent when every object with the tag is recorded, else unknown |

**An unrecorded object blocks the end of an `unsubscribe` until a person removes
it.** The kit only reads and never deletes. A full read also names such objects
beside a present answer.

Looking for unrecorded objects costs one more request. It happens at every full
read and when the recorded object is gone, and does not count against
`maxReads`.

### Usable reads

A usable read proves that other blocks can work with the resource. While one
fails, mitstack keeps asking until the
[`settleBudget`](manifest.md#the-lifecycle-keys) ends.

| Name | What it proves | Extra requests |
|---|---|---|
| `existence` | The object was found | None |
| `ssmOnline` | AWS Systems Manager, which runs commands on an EC2 instance, lists the instance as `Online` | One, within `maxReads` |

### Outputs

A spec can name outputs and where they are in the provider's document. The kit
reports them on every present answer:

```json
"outputs": [{"name": "registryHost", "property": "RepositoryUri", "part": "host"}]
```

`property` is a top-level key that holds text. `part: host` keeps what stands
before the first slash, and without it the whole text is kept.
`ParseTypeSnapshot` refuses a secret output and one that the type does not
declare. On AWS, a spec with outputs must have `existence` among its probe's
reads, and `GetResource` then replaces `Exists` at no extra cost.

## Checking more in a full read

Give the `Resource` in `Config.Resource` a method `CheckFullRead(ctx, ref, read)`
to judge what a probe cannot see, such as a bucket's versioning.
`read.Properties` has the provider's whole document. A problem you return makes
the resource unknown, with your text in the detail.

## Adding what the kit cannot read

Your block may make a second object beside the resource, such as the IAM role
that pushes to an image registry. The kit does not see it. Give your `Resource` a
method `AmendKitRead(ctx, ref, obs)` that reads the second object and returns a
`handler.KitReadAmendment`:

| The kit's answer | Set | The resource answers |
|---|---|---|
| Present, and the role stands | `Outputs` or `SecretOutputs` | Present, with those outputs added |
| Present or absent, and the role does not fit that | `Hold`, a phrase such as `its push role still stands` | Unknown, with `resource "<name>" reads <answer>, but <Hold>` |
| Unknown | `Hold` | Unknown, with your phrase added to the detail |

Return an empty amendment to change nothing. The handler calls the method for
every resource that the kit reads, so look at `ref.Name` or `ref.Type` first. An
error fails the call, so an `unsubscribe` cannot end on a failed read.

An amendment can never make a resource absent. The handler fails a call whose
amendment does one of these:

- adds an output that the type does not declare, or that the kit already read
- adds a secret output as plain, or a plain one as secret
- adds outputs beside a hold, or beside an answer that is not present

The method is not called on an `unsubscribe` for a resource that mitstack already
knows is absent, or whose type has `endsWithSubscription`.
