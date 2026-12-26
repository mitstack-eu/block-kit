# The request and the answer

This page is for a block author who reads a request in their code or decides what
to put in an answer. It lists what `contract.Desired` holds, and says where
outputs, secrets and a resource's identity go.
[Serving lifecycle calls](handler.md) says when the handler calls your code.

## The request your code receives

`EnsureResources`, `Delete` and each observer get a `contract.Desired`, which
the handler builds from the request.

| Field | What it holds |
|---|---|
| `SubscriptionID`, `BlockID`, `BlockVersion`, `OrgID`, `AppID` | Whom and what the call is for |
| `Holder` | Whom the subscription's stack belongs to, or nil |
| `Params` | The settings the user chose, by input name, as in `d.Params["location"]` |
| `Instances` | The settings and endpoint of each connection, by the connection's name |
| `Secrets` | The secrets of each connection, as in `d.Secrets["hetzner"]["api_token"]` |
| `SecretInputs` | The values of the secret inputs that the block's types declare |
| `AppSecrets` | Every secret of the app, when the manifest sets `receivesAppSecrets` |
| `OwnSecrets` | [The secrets your block returned](#keeping-a-secret-of-your-own) on earlier calls |
| `Bindings`, `BindingsAll`, `RequirementTypes` | The outputs of what met each [requirement](requirements-and-resources.md#what-a-block-requires), and its type |
| `RecordedResources` | The type and identity mitstack recorded for each resource, and on an unsubscribe `absent` when it already knows it is gone |
| `Absences` | mitstack's own record that a bound resource is gone. Read it through `d.AttestedAbsent` |
| `PriorOutputs` | The outputs that the last call recorded |
| `CloudIdentity` | The short-lived AWS web identity of the org's cloud account, or nil |
| `VerbAt` | [The time from which a report counts](observe.md#counting-only-fresh-reports) |
| `NeverActive` | `true` only when [the subscription holds no user data](replacements.md#when-you-may-replace-without-asking) |
| `ReadOnly` | `true` on [a validate that must write nothing](answer-a-validate.md#when-a-validate-may-write) |
| `Replacing`, `Replace` | [The confirmed replacement](replacements.md#replacing-what-the-user-confirmed) this call belongs to |

A connection is an account that the org connected at a provider, such as a
Hetzner Cloud project. Its secrets are there for one call only. The handler
stores them nowhere, its cache included.

### The holder of a stack

`d.Holder` has an `ID`, a `Name` and a `Purpose`, such as
`{"id": "app_webapp01", "name": "myapp", "purpose": "app"}`. File what you make
under the `ID`.

- Check it for nil first, because mitstack may send none.
- Accept a `Purpose` you do not know. The kit checks only that it is not empty.
- Clean the values to what your provider's labels allow, and strip line breaks
  before you log them.

A holder that lacks one of the three is refused as `malformed-request`.

### Knowing that a bound resource is gone

mitstack asks some providers itself whether a resource still exists, apart from
your observers. On an unsubscribe it can tell you that a resource you are bound
to is gone. `d.AttestedAbsent(subscriptionID)` returns that record and `true`,
for the binding whose `subscriptionId` you pass. It returns `false` when the
record is missing or incomplete. Never conclude from anything else that a bound
resource is gone.

While mitstack deletes the whole app, `contract.AppDeleting(ctx)` is `true`.
[Landing files](landing-files.md#removing-what-the-block-landed) uses it already.

## What the answer carries

You return values, and the handler builds the answer from them. The drawing
shows which part of the answer each value reaches, and was read from
`handler/declared.go`.

```mermaid
flowchart TD
    ensure[EnsureResources]
    observers[Observers]
    delete[Delete]
    handler{{handler: builds<br/>the answer}}
    recorded[resources:<br/>recorded as they are]
    merged[outputs and secretOutputs:<br/>given to other blocks]
    own[ownSecrets: sent back to<br/>this block alone]
    refused[400<br/>secret-in-output]
    ensure -- returns types,<br/>identities and own<br/>secrets to --> handler
    observers -- return state, outputs<br/>and own secrets to --> handler
    delete -- returns<br/>outputs to --> handler
    handler -- writes what each<br/>call found to --> recorded
    handler -- merges provided<br/>resources into --> merged
    handler -- adds --> own
    handler -- refuses a connection's<br/>secret in an output with --> refused
```

| Part of the answer | What it holds |
|---|---|
| `resources` | For each resource, what `ensure`, `observe` and `delete` found: its state, type, identity, outputs and error. No secret output appears here |
| `outputs`, `secretOutputs` | The outputs of the resources under `spec.provides`, merged. A later resource wins a name that two share |
| `resourceSecretOutputs` | The secret outputs of each provided resource under its own name, so two roles keep both ARNs |
| `ownSecrets` | The secrets your block keeps for itself |
| `pending`, `absent`, `statusDetail` | How far the call got, and why |
| `redrive`, `lookAgainAt` | [What a wait asks of mitstack](waits.md) |
| `nextReadAt`, under a resource | [When mitstack reads it again](answer-a-validate.md#when-mitstack-reads-again) at the latest |
| `replaces`, `plannedReplacements`, `replacesUnknown` | [What an upgrade would replace](replacements.md#saying-what-an-upgrade-replaces) |

A pending answer already carries the secret outputs of each provided resource
that is present. mitstack stores them once the rest is confirmed. On an
unsubscribe, the outputs that `Delete` returns are added once every resource is
absent.

## Where a secret goes

| The value | Where you return it |
|---|---|
| A secret that another block reads, and that the type snapshot marks secret | `Observation.SecretOutputs` |
| A secret that only your block needs again, such as a key it made | `OwnSecrets` |
| Anything else | `Observation.Outputs`, which holds no secret |

The handler refuses a plain output or an identity that equals one of the
request's connection secrets, with 400 `secret-in-output`. The text names the
output and never the value.

The check compares whole values. It misses an output that only contains a
secret, and it passes one that equals an app secret, a secret input or an own
secret, because an address can rightly equal an app secret such as `APP_URL`. So
keep secrets out of plain outputs yourself.

### Keeping a secret of your own

An observer returns such a secret in `Observation.OwnSecrets`. Code that makes
it on the first subscribe implements `handler.OwnSecretsReporter`, which the
handler calls in place of `EnsureResources`:

```go
EnsureResourcesOwning(ctx context.Context, d contract.Desired) (created []contract.CreatedResource, ownSecrets map[string]string, err error)
```

mitstack keeps the set for the subscription and sends it on each later request,
where you read it as `d.OwnSecrets["gatewayCaKey"]`. No other subscription gets
it, and the app's list of secrets does not show it.

- **A name you leave out keeps its value,** so return a key once.
- **When two steps return one name,** the later step wins: an observer over your
  ensure, and a later resource over an earlier one.
- **A wait keeps them.** Own secrets returned beside `handler.Wait` reach the
  answer. A failed or refused answer carries none, and neither does a `validate`
  that a [Converger](waits.md#work-that-outlasts-one-call) answered.
- **The whole set is at most 8 KiB as JSON.** mitstack fails a call that goes
  past it. The kit does not check it for you.
- **An unsubscribe deletes the set.**
