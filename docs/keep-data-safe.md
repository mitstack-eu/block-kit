# Keeping data and members safe during a replacement

This page is for the author of a block that keeps data on a server, or that runs
several members of one service. `helpers/continuity` takes an encrypted snapshot and
restores it on the next server. `helpers/redundancy` refuses to remove a member
while too few others work.

## Taking and restoring a snapshot

Declare the data under `spec.continuity` in your manifest, as
[The state a block keeps](manifest.md#the-state-a-block-keeps) shows. Then serve the
two calls that [Moving the data](replacements.md#moving-the-data) describes. A hook
does the work of both:

```go
hook := continuity.Hook{
	Links: continuity.LeasedLinks{
		Platform: lease.Platform{BaseURL: "https://api.mitstack.dev", Token: reportToken},
		Resource: "scaleway.snapshot-bucket",
	},
	Keys:  keys, // see "Where the keys are kept"
	State: continuity.Volume{Dir: "/var/lib/app"},
}
handover, err := hook.Snapshot(ctx, "app-data")

// later, on the new server
err = hook.Restore(ctx, "app-data", handover)
```

`app-data` is the name of the entry in the manifest. The handover is a string that
names the snapshot, its size and its digest. The platform keeps it between the two
calls.

`Snapshot` encrypts the data, uploads it, downloads it again and restores it into a
scratch place to prove it. It returns a handover only when all of that worked, so
never replace a server without one. It refuses an empty export. `Restore` refuses
an object with another digest or size before it writes anything. An error never holds a
link, because a link gives access to the object.

The drawing shows a replacement of one server. Your operator never touches the data, and
the bucket only ever holds the encrypted snapshot.

```mermaid
sequenceDiagram
    participant P as mitstack platform
    participant O as Your operator
    participant S as Hook on the server
    participant B as Storage's block
    participant K as Bucket
    P->>O: snapshot
    O->>S: start the hook on the old server
    S->>S: export and encrypt the data
    S->>P: ask for an upload link
    P->>B: lease
    B-->>P: signed link
    P-->>S: signed link
    S->>K: upload the encrypted snapshot
    Note over S,K: the hook asks for a download link the same way
    S->>K: download it again
    S->>S: check the digest, decrypt, restore in a scratch place
    alt every step worked
        S-->>O: handover
        O-->>P: handover
        P->>O: upgrade, which replaces the server
        P->>O: restore, with the handover
        O->>S: start the hook on the new server
        Note over S,K: the hook asks for a download link the same way
        S->>K: download the snapshot
        S->>S: check the digest, decrypt, write the data back
        S-->>O: done, or an error
        O-->>P: done, or an error
    else a step failed
        S-->>O: an error and no handover
        O-->>P: the error, and the old server stays
    end
```

The drawing was read from `helpers/continuity`, `helpers/lease` and the
`snapshot` and `restore` operations in `handler`.

### Where the hook runs

`LeasedLinks` needs the server's report token, so this hook runs in a program on the
server, not in your operator. The kit ships no such program. Your block does two
things itself:

1. From its `Snapshot` and `Restore`, start the program on the server and return its
   answer.
2. Bring the keys to the server. The platform gives a block's own secrets to the
   operator only.

### Choosing the state

| State | What it keeps | What you must do |
|---|---|---|
| `continuity.Volume{Dir}` | The directories and regular files under `Dir`, with mode and owner | Stop everything that writes there before the snapshot. Before the restore, create `Dir` with its mode and owner, because the snapshot does not record them. Run as a user who may set owners, such as root |
| `continuity.OpenBao{Live, Scratch, Restart, Discard}` | An OpenBao store of secrets | Provide a second OpenBao as `Scratch`. `Restart` must restart every member of `Live`. `Discard` must remove what the check put in `Scratch`, because that holds every secret |

`Volume` refuses a `Dir` that is a link, and a link, socket or device inside `Dir` makes
the snapshot fail. `Live` and `Scratch` are each a
`continuity.Endpoint{Addr, Token, Client}`, whose token may read and restore that
store's snapshot. A missing `Restart` or `Discard` is an error.

During the check the data stands unencrypted in the scratch place, which is a temporary
directory for a `Volume`. The hook removes that directory afterwards. The check of OpenBao proves that a second
store accepts the snapshot and reads as initialised. It does not prove that the data
unseals, which is the step in which OpenBao decrypts its storage.

### Where the keys are kept

`continuity.OwnSecretKeys` reads a unit's key from your block's own secrets, so the
key never lies in the bucket. Make the keys where your resources are made:

```go
keys, err := continuity.MintKeys(d.OwnSecrets, "app-data")
if err != nil {
	return nil, nil, err
}
created, err := b.ensure(ctx, d) // your own function
return created, keys, err // the answer of EnsureResourcesOwning
```

`MintKeys` returns only new keys and never replaces one. A subscription that existed
before your block had these hooks has no key, and its snapshot fails. Upgrade it once
in the ordinary way, and then replace the server.

The encryption is `helpers/age`, which reads and writes the format of the public
`age` tool. You can open a snapshot with that tool and the unit's key.

### Providing the links

A block that offers the storage answers a lease with a signed link. In its `Lease`,
read the request with `continuity.ParseLinkWant(l.Want)` and return a
`continuity.Link` as JSON in the credential.

- For an upload, name a new object each time, under `l.Caller.SubscriptionID`, so no
  snapshot overwrites another. Put its name in `Ref`.
- For a download, sign only a `ref` under that same subscription id. The caller
  writes the `ref`, so check it.
- The hook sends one plain `PUT` with a `Content-Length`, or one plain `GET`. It adds no
  other header, follows no redirect and may take up to 30 minutes, so sign for that.

`continuity.Links` is an interface with `Upload` and `Download`. A hook that gets its
links elsewhere implements it in place of `LeasedLinks`.

## Removing a member of a redundant set

A redundant set is a group of members that do the same work, such as three gateways, or
the members of etcd, the database in which Kubernetes keeps a cluster's state.
Before a step removes or replaces one, ask the guard, and return its error as it is:

```go
set := redundancy.Set{
	Name: "etcd members",
	Members: []redundancy.Member{
		{Name: "cp-1", Reading: &redundancy.Reading{At: reportTime, Serving: true}},
		{Name: "cp-2", Reading: &redundancy.Reading{At: reportTime, Serving: false}},
		{Name: "cp-3", Reading: &redundancy.Reading{At: reportTime, Serving: true}},
	},
	Minimum: redundancy.Majority(),
}
if err := set.AllowRemoval("cp-3", stepStart); err != nil {
	return err
}
```

This example is refused, because only `cp-1` would still serve.

| `Minimum` | Use it for | Who must still serve |
|---|---|---|
| `redundancy.Majority()` | etcd, OpenBao | More than half of the whole set: 2 of 3, 3 of 4, 3 of 5 |
| `redundancy.AllButOne()` | Gateways, databases, workers | Every other member, and at least one |
| `redundancy.NoRedundancy()` | A set of one that may go down | Nobody |

`stepStart` is the moment your step began. A member without a reading, or with one
from before that moment, counts as not serving. Take `At` from the source and not
from your clock: a node report's `madeAt`, or its `ReceivedAt` when it has none.

A refusal has the class `redundancy-below-minimum` and lists each member with its
reading. A set without a minimum, an unknown or repeated member, an empty
`stepStart`, and `NoRedundancy` on more than one member give a plain error, because
the block itself is wrong.
