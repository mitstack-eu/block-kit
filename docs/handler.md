# Serving lifecycle calls with the handler

This page is for a block author who connects their code to the kit's `handler`
package. It says how to build a handler, what it checks before your code runs,
what it calls for each lifecycle call, and how it answers errors and retries.
[The README](../README.md) introduces blocks, operators and the four calls.

| Your question | Page |
|---|---|
| What does a request hold, and what does the answer? | [The request and the answer](request-and-answer.md) |
| What must a `validate` do and not do? | [Answering a validate](answer-a-validate.md) |
| How do I wait, or do work longer than one call? | [Waiting and long work](waits.md) |
| How do I hand out a credential, or check one? | [Handing out credentials](credentials.md) |
| How do I keep data when a server is replaced? | [Replacing a resource that holds data](replacements.md) |
| How do I show an app's log lines? | [Serving logs](logs.md) |
| How do I call a host that my provider names only at creation? | [The hosts an operator calls](outside-hosts.md) |

## The path of one call

Every call passes the same checks, and only a trusted one reaches your code. The
drawing was read from `handler/handler.go`, `handler/dispatch.go` and
`webhook/authenticate.go`.

```mermaid
flowchart TD
    mitstack[mitstack]
    trust[Trust checks:<br/>signature, age, nonce,<br/>fields and token]
    cache[Answers of the<br/>last hour]
    handler{{handler: runs<br/>the call}}
    code[Your block's code]
    observers[Your observers and<br/>the kit's]
    provider(The provider)
    mitstack -- posts a<br/>signed call to --> trust
    trust -- refuses<br/>with 400, 401<br/>or 503 --> mitstack
    trust -- looks the call<br/>up in --> cache
    cache -- replays an<br/>answer to --> mitstack
    cache -- passes a new<br/>call to --> handler
    handler -- asks to create<br/>or delete --> code
    handler -- asks what<br/>stands --> observers
    code -- changes --> provider
    observers -- read --> provider
    handler -- answers and<br/>reports events to --> mitstack
```

## Building a handler

Most blocks return a `handler.Config` to `operator.Main`, which calls
`handler.New` and serves the result, as the example block does:

```go
func main() {
	operator.Main(func(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
		cfg, err := newConfig(newHetzner(hetznerAPI), logs)
		cfg.JWKSURL = jwksURL
		return cfg, err
	})
}
```

[Running an operator](run-an-operator.md#starting-in-one-line) says what else
`operator.Main` does. An operator with routes of its own calls `handler.New`
itself and serves the returned `http.Handler`, which answers `POST /hook` and
`/logs`. It gets the address of mitstack's public keys from
`sender.JWKSURLFromEnv(os.Getenv)`, which reads two settings in this order:

1. `MITSTACK_JWKS_URL`, returned as it is.
2. `MITSTACK_API_ORIGIN`, followed by `/.well-known/jwks.json`. An origin that
   is not https, or has a user, a path or a query, is an error.

With neither setting it returns an empty address, which `handler.New` refuses.

| `Config` field | Needed | What it holds |
|---|---|---|
| `Manifest` | Always | The bytes of your `manifest.yaml` |
| `JWKSURL` | Always | Where mitstack publishes its public keys, in production `https://api.mitstack.dev/.well-known/jwks.json` |
| `Resource` | Unless `verify-connection` is the only operation | Your block's code |
| `Observers` | One for each declared resource, except one that [the kit reads](observe.md#observing-a-type-that-carries-an-observe-spec) | An observer under the resource's name in the manifest |
| `Types` | For the block checks, and for a type marked `endsWithSubscription` | [The type snapshot](manifest.md#the-type-snapshot) |
| `TypeObservers` | No | Observers under a type's id, for a resource that an earlier version of the block declared |
| `KitObserver` | When the kit reads a resource | The kit's own observer and its provider clients |
| `Logs` | No | The log buffer that `GET /logs` answers from |
| `SubscriptionLogs`, `SubscriptionLogValues` | When the manifest lists `logs`, `log-values` | [The functions that read an app's lines](logs.md) |
| `Verifier` | When the manifest lists `verify-connection` | [The check of a typed credential](credentials.md#checking-a-credential-a-person-typed) |
| `PublicKey`, `Replay`, `Now` | No | Replacements that a test supplies |

`handler.New` returns an error for a configuration it cannot serve safely:

- a missing `Manifest`, `JWKSURL` or `Resource`, or a manifest the kit refuses
- a declared resource with no observer, or an observer for an undeclared name
- a nil observer, or a `TypeObservers` key that is not a type id
- an entry marked `many` when your code does not report its members
- an operation the manifest lists and your code does not implement, such as
  `lease`, `snapshot` or `logs`
- a `Verifier`, `SubscriptionLogs` or `SubscriptionLogValues` whose operation
  the manifest does not list

No field turns a trust check off. An operator that serves several manifests
builds one handler for each.

## What the handler checks before your code runs

The checks run in this order. Each one answers 401 unless the step names
another status.

1. The body is at most 1 MiB, or the answer is 400.
2. `X-Mitstack-Signature-Ed25519` is a valid signature of the body, by the key
   that `X-Mitstack-Key-Id` names. The answer is 503, which mitstack retries,
   when the handler does not hold that key and could not fetch the key set.
3. `createdAt` is within five minutes of the operator's clock, and the `nonce`
   was not used before in that time.
4. The body has every required field and a known `operation`, or the answer is
   400 naming the field.
5. `obo`, a token signed by mitstack, names your manifest's `metadata.id` and
   the request's org, app and subscription. A
   [`verify-connection`](credentials.md#checking-a-credential-a-person-typed)
   carries none.

The key set is fetched again after five minutes, so a key that mitstack removes
stops working within that time. An unknown key causes at most one extra fetch
in that time. When a fetch fails, the keys already held stay valid until the
next one.

A refusal here has one of four classes, in the form
`refused:<class>: <detail>`:

| Status | Class | When |
|---|---|---|
| 400 | `malformed-request` | The body is unreadable, too large or lacks a field |
| 401 | `untrusted-request` | A signature, age, nonce or token check fails |
| 404 | `unknown-path` | The path is not `/hook` or `/logs`, or is `GET /logs` with no `Config.Logs` |
| 405 | `method-not-allowed` | The path does not serve this method |

## What the handler calls for each call

Your code implements `handler.Resource`, with `Ensure` and `Delete`. It also
implements `handler.ResourceReporter`, because the block checks need each
resource's identity. The handler then calls `EnsureResources` and never
`Ensure`. [The README](../README.md#use-it) shows both in a whole block.

| Call | What the handler does |
|---|---|
| `subscribe`, `upgrade` | Calls `EnsureResources` once. Then observes each resource in manifest order, and stops at the first that is not present |
| `validate` | Observes each resource once and creates nothing, as [Answering a validate](answer-a-validate.md) says |
| `unsubscribe` | Calls `Delete` once. Then observes each resource in reverse order, and stops at the first that is not absent |

The handler never waits inside a call for a resource to change. mitstack asks
again instead, until the time in the manifest's `settleBudget` is over. The
drawing follows a `subscribe`. An `upgrade` starts in the same way, and when it
answers pending, mitstack follows it with a `subscribe`. The drawing was read
from `handler/block.go`, `handler/declared.go` and the platform's
`internal/lifecycle/`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant H as handler
    participant B as Your code
    participant O as Your observers
    M->>H: subscribe
    H->>B: EnsureResources
    alt your code refuses
        H-->>M: 400, and mitstack stops
    else your code fails
        H-->>M: 500, and mitstack retries
    else resources returned
        H->>O: what stands?
        O-->>H: state of each
        H-->>M: present, or pending
    end
    loop while pending, within the settle budget
        M->>H: validate
        H->>O: what stands?
        O-->>H: state of each
        H-->>M: present, pending or redrive
    end
    opt an answer was redrive
        M->>H: subscribe again
    end
```

An `unsubscribe` settles in the same way, except that mitstack sends the
`unsubscribe` itself again while a resource stands.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant H as handler
    participant B as Your code
    participant O as Your observers
    loop until every resource is absent
        M->>H: unsubscribe
        H->>B: Delete
        alt Delete fails
            H-->>M: 400 or 500, nothing observed
        else Delete succeeds
            H->>O: what stands, last one first?
            O-->>H: state of each
            H-->>M: absent true or false
        end
    end
```

### What you return from EnsureResources

Return one `contract.CreatedResource` for each resource you made or found:

| Field | What it holds |
|---|---|
| `Name` | The resource's name in `spec.resources`, or `<name>/<key>` for a member of an entry marked `many` |
| `Type` | One of the types the manifest lists for it |
| `Identity` | What finds it at the provider, such as `{"firewallId": "38"}`, and never a secret |

- **When it fails halfway,** return what was made beside the error. mitstack
  records it, so a later removal finds it.
- **The handler answers 400** for a name or type the manifest does not list, a
  name returned twice, a resource that the request's inputs leave out, and an
  identity that equals a connection's secret.

### What an unsubscribe expects

- **`Delete` must be safe to repeat.** After a failure mitstack calls it again,
  so a resource that is already gone is no error.
- **Skipped resources.** The handler does not observe a resource that mitstack
  already recorded as absent, in `d.RecordedResources`. It counts a resource of
  a type marked `endsWithSubscription` as absent once `Delete` succeeds.
- **Files left in an app's repository.** Implement `handler.KeptReporter`, whose
  `DeleteKeeping` the handler calls in place of `Delete`. It returns the files
  you kept because the app changed them, under the name of the resource that
  landed them, with repository, path and reason. `landing.Remove` returns that
  list in `Result.Kept`. A name the manifest does not declare answers 400.
- **Anything else left on purpose.** Implement `handler.TeardownReporter`. The
  handler asks it once every resource is absent, and its text becomes the
  answer's `statusDetail`. It is not asked on the check before a first
  subscribe.

## Errors, refusals and panics

| Your code returns | Answer | What mitstack does |
|---|---|---|
| `handler.Refuse(class, format, args...)` | 400, `refused:<class>: <detail>` | Stops, since a retry would change nothing |
| `handler.Wait(...)` or [another wait](waits.md) | 200, pending or not yet absent | Asks again |
| Any other error | 500 | Sends the call again with the same key |
| A panic | 500 with a fixed text that names the call | The same |

Keep a class one fixed word with no value in it, because mitstack reads it back.
The handler removes the request's secrets from every detail and log line. When a
secret overlaps the class, it hides the whole text and logs that it did. It logs
a panic value that is no string or error by its type alone.

The kit has classes that mitstack understands:

| Return | When |
|---|---|
| `handler.Refuse(handler.ClassHostCannotRun, ...)` | The host of the resource cannot run it, such as a server whose Docker does not answer. A new subscribe on that host would not help |
| `handler.NeedsApp`, `handler.NeedsAppName` | A `validate` needs [an app that does not exist yet](validate-answers.md#a-check-that-needs-a-created-app) |
| `handler.UnboundRequirement`, `handler.RequireBound(d, reference)` | A `validate` needs outputs of a requirement that the request does not bind. mitstack counts it as checked at create when a block that is not yet built will meet it, and as a refusal otherwise |

`RequireBound` also refuses when the bound resource publishes no outputs, so
call it only for a requirement whose outputs you read.

## Retries and the idempotency cache

mitstack gives each call an `idempotencyKey` and keeps it on every retry. The
handler keeps a finished answer for one hour, for that key, subscription, named
resource and unit, and answers a repeat from it. A repeat that arrives while the
first still runs waits for the same answer.

| Answer or call | Kept |
|---|---|
| A 2xx, or a 400 refusal | Yes |
| A 500, a pending answer, or an unsubscribe that is not yet absent | No, so the next call reaches your code |
| A `validate`, `issue`, `lease` or `verify-connection`, or a call with no key | Never, since the answer may have changed or expired |

## Lifecycle events

The handler reports each change to the callback address in the request, so you
write no code for it. `helpers/events` lets you
[report progress of your own](run-an-operator.md#reporting-progress-and-commits).

| Call | `progress` | `completed` | `failed` |
|---|---|---|---|
| `subscribe`, `upgrade` | While pending | When every resource is present | On a 400 or 500 |
| `unsubscribe` | While a resource stands | When every resource is absent | On a 400 or 500 |
| `snapshot` | While pending | With the snapshot's answer | On a 400 or 500 |
| `restore` | Never | On success | On a 400 or 500 |

A `validate`, `issue`, `lease` and `verify-connection` send no event.
