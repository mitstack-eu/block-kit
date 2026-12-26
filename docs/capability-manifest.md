# Writing a capability's manifest

This page is for the author of a capability: a provider, such as a parcel
service, that an org connects to once and its apps then use. It says what the
manifest of a capability has beyond [a block's manifest](manifest.md).

The drawing shows what a person's connection does with those sections. It was
read from `contract/manifest_capability.go`, `contract/manifest_check.go` and
`handler/verify_connection.go`.

```mermaid
flowchart LR
    manifest{{Capability manifest}}
    mitstack[mitstack]
    admin([Org admin])
    operator[Your operator]
    provider(Provider)
    manifest -- tells what to show<br/>and ask --> mitstack
    admin -- enters a key in --> mitstack
    mitstack -- asks to check<br/>the key --> operator
    operator -- tries the key at --> provider
    operator -- accepts or<br/>refuses it --> mitstack
```

## An example

This capability only checks a key when an org connects, so it has no resources:

```yaml
apiVersion: mitstack/v1beta
type: capability
metadata:
  id: parcel-service
  name: Parcel service
  owner: acme
spec:
  version: 1.0.0
  description: Parcels an app ships through the parcel service.
  presentation:
    vendor: Parcel service
    category: Delivery
    mark:
      - rect: { x: 3.5, y: 9, width: 17, height: 11, rx: 1 }
      - path: { d: "M3.5 9L6 5h12l2.5 4" }
  connection:
    mechanism: stored-token
    tokenSchema:
      - { name: public_key, secret: true, description: "The public key" }
      - { name: private_key, secret: true, description: "The secret key" }
  lifecycle:
    endpoint: https://operators.acme.example/parcel-service/hook
    operations: [verify-connection]
    contract: kit/v1
```

`spec.resources` may be absent in a capability. A capability that lists
`verify-connection` lists no other operation, and its connection must be a
`stored-token`. [Checking a credential](credentials.md) shows how the operator
answers.

## The sections of its own

| Section under `spec` | What it says |
|---|---|
| `presentation` | The `vendor`, the `category` it is grouped under on the Capabilities page, and an optional `mark`, its picture |
| `connection` | [How an org connects](#ways-to-connect) |
| `kinds` | The kinds of resource that decide the capability's scope, each once, in lowercase words joined by hyphens |
| `reach` | The `capability` whose connection reaches this one |
| `docs` | Where the connect guide lives in git: a `source` with `git`, `ref` and `path`, an `index`, and optional `pages` and `links` |

A block may declare `docs` too. Any other section of this table is refused on a
block, and so is `verify-connection`.

A `mark` is a list of shapes. Each item holds one of `path`, `circle`, `rect`,
`line`, `polyline`, `polygon` or `ellipse`. Its attributes are numbers, except a
path's `d`.

## Ways to connect

| `mechanism` | Keys that only it may set |
|---|---|
| `stored-token`, a key the org types in | `tokenSchema`, with at least one field |
| `oidc`, a short-lived signed identity | `audience` |
| `oauth-app`, an app the org installs at the provider | `installHint`, and `heldOnlyByGrant` when a stored token for it is worth nothing |

Each `tokenSchema` field has a unique `name` and `secret`. It may add a
`description`, `allowedValues` and an `optionalGroup`: the fields of one group are
optional, and are given together or not at all.

Any mechanism may set two more keys:

- `driver` names code in mitstack that serves the connection instead of an
  operator.
- `objectStorage` names an S3 key pair inside the credential. It has an
  `accessKeyField`, a `secretKeyField` and an `endpointTemplate`, in which
  `{location}` stands for the location.
