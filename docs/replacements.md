# Replacing a resource that holds data

This page is for a block author whose block keeps data on a server or a volume.
Some upgrades must delete such a resource and make a new one. It says how your
block announces that, and how the data moves across.
[Keeping data safe](keep-data-safe.md) describes the kit's ready-made snapshot of
a directory or an OpenBao store.

## How a replacement goes

An upgrade that replaces a resource with data runs only after the user confirms
it. mitstack then takes four steps, and stops at the first that fails. The
drawing was read from `handler/snapshot.go`, `handler/block.go` and the
platform's `internal/lifecycle/replacement.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    actor U as User
    participant M as mitstack
    participant B as Your operator
    participant R as Your resource
    participant S as Storage elsewhere
    M->>B: validate, before the upgrade
    B-->>M: the names it would replace
    M->>U: ask to confirm
    U->>M: confirm
    M->>B: 1. snapshot, one unit at a time
    B->>R: read the data
    B->>S: store it, and test the copy
    alt the copy works
        B-->>M: handover
    else it fails
        B-->>M: error, and the old resource stays
    end
    M->>B: 2. upgrade, naming what to replace
    B->>R: delete the old one, make the new one
    M->>B: 3. restore, with the handover
    B->>S: fetch the data
    B->>R: write it back
    B-->>M: done, or an error that stops here
    M->>B: 4. validate, until present and healthy
```

A unit is one entry of [the state your block keeps](manifest.md#the-state-a-block-keeps).
A handover is the text your snapshot returns, by which the restore finds the
data.

## When you may replace without asking

Replace a resource that holds data only when `d.NeverActive` is `true`, or when
[the user confirmed it](#replacing-what-the-user-confirmed). mitstack sets
`NeverActive` when the subscription was never active and was not made to take
over another subscription's data. A request without it reads as `false`.

## Saying what an upgrade replaces

Implement `handler.ReplacementPlanner`, which the handler asks on a `validate`
of the whole block:

```go
PlanReplacements(ctx context.Context, d contract.Desired) ([]string, error)
```

| Return | What the answer says |
|---|---|
| Names from `spec.resources` | `replaces` lists them, and mitstack asks the user to confirm those that hold data |
| An empty list | `plannedReplacements` is `true` with nothing listed, so the upgrade replaces nothing |
| `handler.Wait` with a reason, because you cannot tell yet | `replacesUnknown` holds the reason, and mitstack refuses the upgrade with it |
| A name the manifest does not declare | 400 |
| Any other error | That error |

Return a wait rather than an empty list when, for example, another call holds a
lock on what you need to read. Without the interface, mitstack reads your block
as one that did not plan.

## Replacing what the user confirmed

The upgrade that carries out a confirmed replacement has `d.Replacing` set to
`true`, and `d.Replace` names the resources, such as `["node-fsn1"]`. The
`validate` before it carries `d.Replace` too, so your plan lists the same ones.

- **Replace exactly those** and no other.
- **Do not start an install twice.** A block that installs a server again when
  the first attempt did not finish must not do so while `d.Replacing` is `true`.

## Moving the data

List `snapshot` and `restore` under `spec.lifecycle.operations` and implement
`handler.Snapshotter`:

```go
Snapshot(ctx context.Context, d contract.Desired, unit string) (handover string, err error)
Restore(ctx context.Context, d contract.Desired, unit, handover string) error
```

1. **`Snapshot` copies the unit** to a place outside the resource that goes.
2. **It then proves the copy.** Restore it somewhere temporary and check it, for
   example with a query whose answer you know. The kit does not check this for
   you: any handover returned without an error counts.
3. **It returns the handover.** Name where the data is, such as an object with its
   digest, so that `Restore` can find it from that text alone. Put no secret in
   it, because it travels as the plain output `handover.<unit>`.
4. **`Restore` gets that text unchanged** and writes the data back.

mitstack also asks for a snapshot of each unit about once a day outside any
replacement, to know that it still works. Such a call must change nothing on the
resource.

### When the check takes longer than one call

Return `handler.Wait` from `Snapshot`. mitstack sends the same snapshot again
until it gets a handover or an error, within the block's
[`settleBudget`](manifest.md#the-lifecycle-keys). Every one of those calls reaches
your code, with the time of the first in `d.VerbAt`, so you can tell the copy you
started from a new request.

`Restore` cannot wait. The handler answers 500 for a wait from it, and mitstack
stops the replacement on any error there.

| What goes wrong | Answer |
|---|---|
| The manifest does not list the two operations | 400, class `snapshot-not-listed` |
| The unit is unknown, or its entry does not say `handover: snapshot` | 400, class `unknown-unit` |
| A restore carries no handover | 400, class `no-handover` |
| Your code refuses with `handler.Refuse` | 400 with your class |
| Any other error, or a handover that is empty or equals a secret of the request | 500 |

No failed answer carries a handover, so the old resource stays. `handler.New`
refuses a manifest that lists the operations when your code does not implement
them. [The replacement drill](testing-replacements.md#the-replacement-drill)
tests all four steps.
