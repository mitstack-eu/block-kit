# Answering a validate

This page is for a block author whose observers are written. mitstack sends a
`validate` to ask whether a block's resources still stand. The page says what
the handler does with it, when your code may write, and what mitstack reads from
an answer. [Observing resources](observe.md) is about the observers themselves,
and [What a validate can tell a builder](validate-answers.md) about plans,
blockers and settings.

## The path of one validate

The handler asks your code two questions before it observes anything, and each
can end the call early. The drawing was read from `handler/block.go` and
`handler/declared.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant H as handler
    participant B as Your code
    participant O as Your observers
    M->>H: validate
    opt your code can plan a replacement
        H->>B: PlanReplacements
        B-->>H: names, or a wait
    end
    opt your code can run for long
        H->>B: Converging
        B-->>H: still working, finished or idle
    end
    loop each resource
        H->>O: ObserveResource
        O-->>H: present, absent or unknown
    end
    alt an observer reports a blocker
        H-->>M: 400, refused
    else an observer fails
        H-->>M: 500, health stays as it was
    else observed
        H-->>M: present, absent or pending
    end
```

| What the observers found | Answer |
|---|---|
| Every resource present | 200 with the outputs |
| Every resource absent | 200 with `absent: true` |
| Anything else | 200 with `pending: true`, naming the state of each resource |

A `validate` can name one resource. The handler then observes that one alone and
plans nothing. A resource that only an earlier version declared goes to the
observer that `Config.TypeObservers` holds for its type, and one with no observer
answers 400. Any other lifecycle call that names one resource answers 400.

[Work that outlasts one call](waits.md#work-that-outlasts-one-call) explains
`Converging`, and
[Replacing a resource that holds data](replacements.md#saying-what-an-upgrade-replaces)
explains `PlanReplacements`.

## When a validate may write

mitstack sends a `validate` as a dry run, before a subscribe or upgrade, as a
health check, and to follow a call until its resources are ready. Only the last of
these may finish work that the call started. It carries `"settling": true` and names
no resource. On every other `validate`, `d.ReadOnly` is `true` and your block must
write nothing:

```go
if d.ReadOnly {
	return failedDeploy(verdict), nil
}
reverted, err := gitops.Revert(ctx, b.repo, b.notes, revert)
```

The kit refuses the write for you in some of its clients, with an error that
wraps `contract.ErrReadOnly`. They let every GET and HEAD through. The mark is
in the context the handler gives you, so pass that context on.

| Guarded by the kit | Guard it yourself with `d.ReadOnly` |
|---|---|
| `capabilities/github/ghapi`, and with it `gitops` and `helpers/dockerhost` | Your own HTTP clients |
| `capabilities/github/landing` | `capabilities/aws/handover`, `apphostname` and `cloudid` |
| `capabilities/hetzner/cloud` | `helpers/hostexec` and `capabilities/hetzner/robot/rescuessh`, which run commands on a server |
| `capabilities/hetzner/robot` | `helpers/continuity`, which restores snapshots and uploads files |

For your own client, `contract.RefuseWrite(ctx, method)` returns that same error for
every method but GET and HEAD. Call it before each request.

`helpers/events`, `helpers/lease` and `helpers/signin` still call mitstack on
such a request, because they change no resource.

The block checks fail a block that writes on a read-only `validate`. They see
only writes to the kit's fake repositories, and refusals by the kit's clients.
A write by your own client goes unseen.

In production, mitstack reads a refused write as no answer:

| Why the `validate` was sent | What follows |
|---|---|
| Dry run before a subscribe | The block is listed as not checked |
| Dry run of an upgrade | The dry run fails and says to try again later |
| Health check | The subscription keeps its last verdict, so a new failure stays hidden |
| Check of a removal | The resource counts as not proven absent, and the removal is sent again |

## One health check, several requests

mitstack can send one health check as several `validate` calls, each naming one
resource. They share a `checkId`, so your block can list its provider's servers
once for all of them:

```go
env, _ := events.EnvelopeFrom(ctx)
if env.CheckID == "" {
	return b.listServers(ctx)
}
return b.listOnce(ctx, env.SubscriptionID, env.CheckID)
```

Both methods are yours. `listOnce` keeps the list under the subscription and the
check id. Three rules keep it correct:

- Drop a subscription's old list when a new check id arrives, or the store grows
  for as long as the operator runs.
- Do not store a failed listing, or one failed call fails the whole check.
- Guard the store with a lock, because the calls can arrive at the same time.

A call outside a health check has an empty id, and then works alone.

## When mitstack reads again

For a present resource whose type sets
[a freshness limit](manifest.md#the-type-snapshot), the answer has a
`nextReadAt`: the time of reading plus that limit. mitstack asks again by then.
It uses one hour for a type that sets no limit.

## When a validate takes too long

mitstack may stop waiting before your code answers. A dry run gives each block
five seconds by default. The handler then writes one line to the log:

```text
validate: subscription sub-1: the request ended after 5.001s at resource "hostname" resource=- check=-
```

The validate had reached `hostname`. `resource=` and `check=` show the resource
and check id that the request named, or `-` for none. The line reads
`before any resource` when the call ended in `PlanReplacements` or `Converging`.
No output, identity or secret is in it.
