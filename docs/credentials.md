# Handing out credentials

This page is for a block author whose operator makes a credential for someone
else, or checks one that a person typed. Each of the three cases is an operation
of its own, which mitstack sends to `/hook` as a signed call.

| Case | Operation | Implement | List it in the manifest |
|---|---|---|---|
| Another block or a server needs a credential for a resource you provide | `lease` | `handler.Leaser` | Yes |
| Each app that uses your capability needs its own | `issue` | `handler.CredentialIssuer` | No |
| A person connects their org to a provider and types a credential | `verify-connection` | `handler.ConnectionVerifier`, in `Config.Verifier` | Yes |

The handler answers each of these calls afresh and sends no event for them, since
an old answer may hold a credential that expired or was revoked.

## Leasing to another block or server

A lease is a short-lived credential for one of your resources, such as a signed
upload link for a bucket. The caller never gets your provider's key: mitstack
asks your operator, and passes the answer on unread. The drawing was read from
`handler/lease.go`, `helpers/lease` and the platform's
`internal/lifecycle/lease.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant C as Caller
    participant M as mitstack
    participant H as handler
    participant B as Your code
    participant P as Provider
    C->>M: ask for a lease of a resource
    alt the caller neither requires nor provides it
        M-->>C: refused
    else it may ask
        M->>H: lease, with the apps on the caller
        H->>B: Lease
        B->>P: make the credential
        P-->>B: credential
        B-->>H: credential, expiry and handle
        alt the answer breaks a rule
            H->>B: retire the handle
            H-->>M: 500, no credential
            M-->>C: 502
        else it is sound
            H-->>M: the lease
            M-->>C: credential and expiry
        end
    end
    opt the credential is no longer wanted
        M->>H: lease that only retires
        H->>B: delete these handles
    end
```

[Asking for a lease](run-an-operator.md#asking-for-a-lease-from-your-server)
describes the caller's side. To answer one, list `lease` under
`spec.lifecycle.operations` and implement:

```go
Lease(ctx context.Context, d contract.Desired, l contract.LeaseRequest) (contract.Lease, error)
```

`d` is about your own subscription and holds your connection's secrets. `l`
holds what was asked:

| `LeaseRequest` field | What it holds |
|---|---|
| `ID` | The id of this lease, the same on every attempt. Empty on a request that only retires |
| `Resource` | The exact type, such as `hetzner.backup-bucket`, or the name where two resources share a type |
| `Want` | A JSON object that the caller wrote and mitstack never reads, or nil |
| `Retire` | The handles of earlier credentials to delete |
| `Caller.SubscriptionID` | The subscription that asks |
| `Caller.Placed` | Each `App`, `BlockID` and `SubscriptionID` that mitstack recorded as running on the caller |
| `Purpose` | Empty, or `contract.LeasePurposeLogs` when mitstack itself asks, to read one subscription's logs |

- **Take the apps only from `Caller.Placed`,** which mitstack builds from its own
  records. The caller writes `Want`, so read it only for the shape of the
  credential, such as which signals a token covers.
- **Delete the handles in `Retire` first,** and then mint if `ID` is set. mitstack
  retires a credential when it expired with no newer lease, or when the caller
  unsubscribed.
- **`Purpose` can be trusted.** mitstack never copies it from a caller, so you may
  allow something for that purpose alone.

Return a `contract.Lease` with three fields. `Credential` is a JSON object with
at least one value. `ExpiresAt` is at most 24 hours ahead. `ID` is your handle
for deleting the credential, and stays empty for one that expires by itself.
mitstack records only the handle and the expiry.

| What goes wrong | Answer |
|---|---|
| The manifest does not list `lease` | 400, class `lease-not-listed` |
| The request names no resource, has an id without a caller, neither mints nor retires, or has another `purpose` | 400 |
| The credential is missing, is no JSON object, or has only empty strings | 500 |
| The expiry is missing, passed, or more than 24 hours ahead | 500 |
| A string in the credential equals a secret of the request | 500, naming the place and never the value |
| The handle equals a secret of the request | 500 |

After a 500, the handler calls your code once more to retire the handle, because
mitstack recorded nothing. The secret check compares whole values, so a signed
link that contains a key's id passes.

One secret may pass on: the value in `secrets.github.token`. mitstack sends that
token when the leased type declares GitHub permissions. It lasts an hour and
holds only those permissions, so a block for CI runners can hand it over. It is
still refused when the request holds the same value in a second place.

## Issuing a credential to each app

A capability is a block that serves several apps, such as a shared cluster, and
its manifest has `type: capability`. To give each app a credential narrowed to
that app, implement:

```go
IssueCredential(ctx context.Context, d contract.Desired, appID string) (contract.Credential, error)
```

`contract.Credential` holds `Values`, a map of names to values, and `ExpiresAt`.

| What goes wrong | Answer |
|---|---|
| The manifest's type is `block` | 400, class `not-a-capability` |
| Your code has no `IssueCredential` | 400, class `issues-no-credential` |
| The request has no `issueAppId` | 400 |
| The credential has no value or no expiry | 500 |
| A value equals a secret of the request | 500, naming the key and never the value |

The last check compares whole values too. A value derived from a secret passes,
so keep such a value from an app yourself.

## Checking a credential a person typed

When a person connects their org to your provider, mitstack asks your operator
whether the typed credential works. No subscription exists yet, so the call
carries no `obo` token. Only a capability may list `verify-connection`. An
operator whose manifest lists nothing else sets `Config.Verifier` and leaves
`Config.Resource` out.

```go
VerifyConnection(ctx context.Context, c handler.ConnectionCheck) (handler.Verification, error)
```

| Field | What it holds |
|---|---|
| `ConnectionCheck.CapabilitySlug` | Your capability's id, which the handler already checked |
| `ConnectionCheck.OrgID` | The org that connects |
| `ConnectionCheck.Credential` | The typed values, by the manifest's token field names |
| `Verification.Verdict` | `contract.VerdictVerified`, `contract.VerdictRejected` or `contract.VerdictUnreachable` |
| `Verification.Detail` | One sentence for the person, saying why. The handler removes the typed values from it |

Answer `unreachable` when the provider said nothing about the credential, such as
on a failed connection or an unexpected status. Return an error only when your
own operator is at fault. Make the call with
[`guardedhttp`](calling-services.md#a-credential-a-person-just-typed).

| What goes wrong | Answer |
|---|---|
| The request names another capability | 400, class `wrong-capability` |
| The manifest does not list `verify-connection` | 400, class `no-connection-check` |
| An operator with only this operation gets another call | 400, class `undeclared-operation` |
| The verdict is none of the three | 500 |
