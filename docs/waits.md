# Waiting and long work

This page is for a block author whose provider makes them wait, for a rate limit,
another resource or a slow server. It says how your code answers "not yet", when
mitstack asks again, and what happens when a call's time runs out.
[Serving lifecycle calls](handler.md) covers calls that finish in one go.

## Choosing a wait

Return one of these from your code instead of waiting inside the call. Each
takes a format and arguments, and the text becomes the answer's `statusDetail`.

| What you wait for | Return | What mitstack does |
|---|---|---|
| Something outside the block, such as a rate limit | `handler.Wait` | Checks a `subscribe` or `upgrade` with `validate`, and sends an `unsubscribe` again |
| Something another subscription reports, such as a host's first [report](node-reports.md) | `handler.WaitForSignal` | Sends the `subscribe` itself again when the report arrives, or after a pause |
| A removal that has started and goes on elsewhere, such as a pull request | `handler.WaitOnRemoval`, from `Delete` | Sends the `unsubscribe` again, and reads [how far each resource is](observe.md#a-resource-being-removed) from this answer |

The drawing shows how each answer brings the next call. It was read from
`handler/block.go` and from `internal/lifecycle/worker.go` in the platform.

```mermaid
flowchart TD
    code{{Your code}}
    handler[handler]
    parked[mitstack holds the<br/>call back]
    signal(A host's report or<br/>another event)
    failed[mitstack fails the<br/>subscription]
    code -- returns a<br/>wait to --> handler
    handler -- answers pending or<br/>not yet absent to --> parked
    signal -- wakes at once --> parked
    parked -- asks again after<br/>its pause --> handler
    handler -- calls again --> code
    parked -- gives up when the<br/>settle budget ends --> failed
```

- **The pause** is 15 seconds at first and doubles to two minutes. While a new
  subscription settles, it doubles to 15 minutes.
- **The settle budget** is the time that the manifest's
  [`settleBudget`](manifest.md#the-lifecycle-keys) gives, or mitstack's default.
  Waits count against it.
- **An `unsubscribe` fails after an hour** in which a resource still stands and
  no observer answers [`Removing`](observe.md#a-resource-being-removed) for it.
  Each such answer starts the hour again. For a removal that goes on elsewhere,
  return `WaitOnRemoval` from `Delete`, since the handler asks no observer after
  a plain wait.
- **Before `WaitForSignal`, write nothing.** `EnsureResources` runs again from
  the start on each `subscribe`. You register nothing for the report: mitstack
  knows which subscriptions are bound to the host.
- **Resources you made before a wait** go beside it, and are recorded as they are
  beside an error.

`Delete` that returns `WaitForSignal` answers as a plain wait. On an `upgrade`
the handler answers in the same way, and mitstack follows with a `subscribe`.

An observer can return a wait too. That resource is then `unknown`, and the
handler observes no further one. A wait from `PlanReplacements` or `Converging`
makes every resource `unknown`. With `WaitOnRemoval` the handler still observes
every standing resource, and an observer that fails or waits there changes
nothing about the answer.

The kit's Hetzner Cloud client
[returns such a wait](hetzner-cloud.md#waiting-out-a-rate-limit) by itself.

## Naming when a wait ends

When you know the time, build the wait yourself. The answer carries it as
`lookAgainAt`, in UTC:

```go
return &handler.Waiting{
	Detail:      "the DNS provider takes no call before " + retryAt.UTC().Format(time.RFC3339),
	LookAgainAt: retryAt,
}
```

mitstack then asks no earlier on its own account, waits at most an hour at a
time, and does not let the settle budget end the subscription before that time.
A report or another event does not end such a wait. Name no time when a signal
should. An Update or a removal can still send a call earlier, so answer an early
call correctly. The time is a lower bound: the next answer may be a wait again.

Set `Redrive: true` for a `WaitForSignal` with a time, and `Removal: true` for a
`WaitOnRemoval` with one.

| Your code returns | Which time the answer carries |
|---|---|
| A wait from `EnsureResources`, `Delete`, `PlanReplacements`, `Converging` or `Snapshot` | That one |
| No wait there, and one or more from observers | The first observer's |
| A `WaitOnRemoval` from `Delete` | That one, and never an observer's |
| Several waits joined with `errors.Join` | The earliest, or none when one of them names no time |
| A wait joined with another error | None, since the handler answers the error |

## Work that outlasts one call

Some work runs for half an hour, such as building a server image. Start it in
`EnsureResources` and return. Then report on it from the provider's own state,
never from a clock or a count of calls:

1. While it runs, the resource's observer returns `contract.Unknown`.
2. Once the provider shows it done, the observer returns `contract.Unknown` with
   `Redrive: true`.
3. mitstack sends the `subscribe` again. `EnsureResources` finds the finished
   work and starts the next piece, or returns the resource.

The handler reads `Redrive` only beside `Unknown`.

For a resource that
[the kit observes](observe.md#observing-a-type-that-carries-an-observe-spec),
you have no observer to do this. Implement `handler.Converger` instead, which
the handler asks at the start of every `validate`:

```go
Converging(ctx context.Context, d contract.Desired) (detail string, finished bool, err error)
```

| State of the work | Return | The validate answers |
|---|---|---|
| Running | A detail, such as `the apply is running` | Pending, with every resource `unknown` |
| Finished, and no `subscribe` has reported it | `finished` true | `redrive`, so the next `subscribe` reports the identities |
| Failed | An error | That error |
| None | Nothing | What the observers find |

## When a call's time runs out

mitstack counts a call it stops waiting for as failed. The request names the
limit in seconds as `answerWithin`. Without it, the limit is ten minutes for an
`unsubscribe` and two minutes for the rest.

On the four lifecycle calls, the context your code gets ends 15 seconds before
the limit. When your code then returns, the handler answers `still working`
instead of failing:

| Call | Answer | What mitstack does |
|---|---|---|
| `subscribe`, `upgrade` | Pending, with `redrive` | Sends a `subscribe`, and your code goes on from what stands at the provider |
| `validate` | Pending | Asks again |
| `unsubscribe` | Not yet absent | Sends it again |

- **Pass the context to every provider call.** The handler waits for your code to
  return, so two calls never overlap. Code that ignores the context runs past
  the limit, and the call counts as failed.
- **An error after the time ran out** is logged and not answered.
- **What was made is kept:** the resources, identities and secrets your code
  returned.

Other operations, such as `lease` or `snapshot`, get no early end.
