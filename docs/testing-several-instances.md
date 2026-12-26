# Testing several instances

This page is for a block author. An operator can run as several instances, so that it
keeps answering when one stops. Any instance may then get any call. This page says how
`kittest.AssertBlock` proves that two of them never make the same thing twice, and how
to fix a block that fails.

## What can go wrong

An instance can create a server and stop before its answer arrives. mitstack then sends
the `subscribe` again, with no record of that server, and another instance answers it.
The drawing shows that the second one must look before it creates. It was read from
`verify/kittest/twoinstances.go`, which plays this out.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant M as mitstack
    participant A as First instance
    participant B as Second instance
    participant P as Provider
    M->>A: subscribe
    A->>P: look for the subscription's id
    P-->>A: nothing
    A->>P: create the server
    A--xM: the answer is lost
    M->>B: the same subscribe, with no record of the server
    alt it looks first
        B->>P: look for the subscription's id
        P-->>B: the server
        B-->>M: the same server
    else it does not look
        B->>P: create a second server
        B-->>M: another server, so the test fails
    end
```

## The repeated subscribe

The guard `repeated-subscribe` runs for every block. Once the `subscribe` has settled, the
check throws its answer away, and sends the same call with the same record to a second
instance built from the same `Config`. The rest of the check runs on that instance.

| What the second `subscribe` did | What to change |
|---|---|
| It answered an error, even once | Accept what already exists. The check does not send this call again |
| It never settled | Finish from what stands at the provider |
| It left more objects of a type | Look for what carries the subscription's id before you create |
| It removed or replaced an object | Find the object and keep it, since its data is lost otherwise. Only an API token may be replaced |
| It left out a required output that the first answer had | The first answer was lost, so nobody has the value. Keep a value that a provider shows only once where a second instance can read it |
| It reported another identity for the same object, or left the resource out | Report the same one. An unsubscribe that goes by the second answer can miss what the first call made |

### An object without a name or a tag

Decide which one it will be before you create it. Report that identity with a pending
answer that asks for `redrive`, and create it on the next `subscribe`. mitstack records
the identity first. The check also loses each such answer once, so a block that creates
first and reports later leaves a duplicate, and the `tagging` guard fails.

### A commit

A block that reports a commit's `sha` fails when the repeat commits again, which can
also start a second deploy.

- Read what main holds, and commit only what differs.
- When nothing differs, report the commit that last changed the files. For one path,
  `LastCommitChanging` of [the GitHub client](github.md) finds it. Main's newest commit
  may be somebody else's.
- When the content comes from a random value, such as a key, keep that value where a
  second instance can read it.
- With [`landing.Land`](landing-files.md), name a `Subscription` and a `Resource`.
  Without them the second instance records the files as not created, and the guard
  fails.

When you cannot keep the value, the second answer can still be right. A key that only
the lost answer carried is an example: the block seals the content again under a new
key. Name the resource in `IdentityMayChange` with the reason:

```go
IdentityMayChange: map[string]string{"manifests": "a new key seals the same content again"},
```

The check then accepts the changed identity and logs both, with your reason. It still
fails a duplicate, a removed or replaced object and a resource left out.

### An API token

A provider can show a token's value only once, so a second instance may have to make
another. The check accepts and logs that when `Config.Types` marks the type as an
`api-token`. The identity you report must hold the token's id exactly as `ListTagged`
gives it.

## Two calls at the same moment

Set `Overlap: true`, together with `Fresh`, when two instances may get the same
`subscribe` at once. Set it unless you know that calls for one subscription reach your
block one at a time. The check cannot tell, and logs a line that the guard
`overlapping-subscribe` did not run.

The guard builds ten fakes, one after the other, and sends the same `subscribe` to two
instances of each. Both answers must name the same single object of each resource.

- A status of 500 or above is sent again for up to ten seconds, so the slower instance
  may fail once and then find what the other made. Any other refusal fails.
- Your fake must be safe for concurrent use, or Go can stop the test with
  `concurrent map writes`.
- `IdentityMayChange` does not count here, and neither does a replaced token. The
  slower instance must find the token that the other one made, and report it. When its
  value is a required output, the faster one must store the value where the other can
  read it. The kit has no helper for that.

## What the guards cannot see

- **Memory.** Both instances live in one test process, so a value or a lock in memory,
  such as a `sync.Mutex`, looks shared. It is not shared in production. Keep nothing in
  memory that a later call needs.
- **What your lister leaves out.** An extra object that `ListTagged` does not return
  goes unseen. So does one that was deleted and made again under the same id.
- **Changed values.** The guards check that a required output is there and do not
  compare it. A block that sets a new password at each `subscribe` passes, although the
  first password no longer works.
- **An earlier lost answer.** When a `subscribe` answers pending without `redrive` and
  a later `validate` asks for it, only the answer of the last `subscribe` is lost.
- **Timing and other calls.** Ten rounds make a clash likely, not certain. The overlap
  guard uses only the inputs of `Desired` and the first type of each requirement, and
  says nothing about two upgrades or two unsubscribes at once.
