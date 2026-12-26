# Landing files in a repository

This page is for the author of a block that writes files into an app's GitHub
repository, such as a starter or a workflow. It shows how
`capabilities/github/landing` commits them, keeps them current, and takes them out
again without touching what the app changed. To land a file is to bring it onto the
repository's `main` branch. For the client these calls take, read
[Calling the GitHub API](github.md).

## Choosing a call

| You want | Call |
|---|---|
| Commit files straight onto main | `landing.Land` |
| Keep files on main through a pull request | `landing.Propose` |
| Offer files that another block commits | `landing.Offer` |
| Drop a file a new version no longer has | `landing.Withdraw` |
| Take everything out when the block is removed | `landing.Remove` |

`Propose`, `Withdraw` and `Remove` work through a pull request and return a
`*handler.Waiting` until it has merged. Return that error as it is, and the platform
asks again.

## Committing straight onto main

```go
record, err := landing.Land(ctx, client, landing.Landing{
	Repository: "acme/weather", Message: "Add the build files", Files: files,
	Prior: prior, Subscription: d.SubscriptionID, Resource: "build-files",
})
if err != nil {
	return nil, err
}
return record.Identity()
```

`Files` maps each path to its content. The record keeps the hash of each file and
whether your block created it. Store it as the resource's identity. On the next call,
read it with `landing.RecordFromIdentity` from `d.RecordedResources` and pass it as
`Prior`. Without it, a file you created earlier can count as the app's.

> With a `Prior`, `Land` writes every path in `Files` over what main holds, also where
> the app has changed it. To keep such a change, compare first, as
> [Committing the files yourself](#committing-the-files-yourself) shows.

Set `Subscription` and `Resource`, both or neither. `Land` then marks its commit, so
it finds its own files again when the platform never received your first answer. With
an empty `Prior` and that mark:

- A file the app has changed since keeps the app's content.
- A file main held before your block is overwritten, but never counts as yours.
- `Land` looks at the newest 100 commits of each file, and no further.

One gap remains: when an upgrade adds a file and the platform never receives that
answer, the file counts as the app's.

`landing.Observer` reads such a resource. It is present while main holds at least one
file your block created, unchanged, and absent once main holds none or the repository
is proven deleted. A read that fails makes it unknown.

## Keeping files through a pull request

```go
err := landing.Propose(ctx, client, landing.Proposal{
	Subscription: d.SubscriptionID,
	Repository:   "acme/shop",
	Name:         "upstream",
	Title:        "Build acme/tracker at " + commit,
	Files:        map[string]string{"upstream.env": "UPSTREAM_COMMIT=" + commit + "\n"},
	Removes:      []string{"build/upstream.env"},
})
```

The drawing shows how the files reach main over several calls. The operator opens the
pull request, the platform keeps asking, and a later `subscribe` merges it.

```mermaid
sequenceDiagram
    participant P as mitstack platform
    participant O as Your operator
    participant G as App's repository on GitHub
    loop until main holds the files
        P->>O: subscribe
        O->>G: Propose reads main and the pull request
        opt no pull request is open, or main has a newer commit
            O->>G: commit on a branch of its own, open or update the pull request
        end
        O->>G: read the required checks and reviews
        alt all are given
            O->>G: merge
            G-->>O: merged, or refused for now
            O-->>P: done, or waiting
        else one is missing or failed
            O-->>P: waiting, with the reason
        end
        loop while the pull request waits
            P->>O: validate
            O->>G: ReadProposal reads the same state
            O-->>P: still waiting, or send subscribe again
        end
    end
```

> `Propose` merges by itself, as soon as main's required checks and reviews are
> given. When main requires none, it merges at once, untested. Ask
> `landing.RequiredChecks(ctx, client, repo, "main")` first when that must not happen.

- `Name` is small letters, digits and dashes, and not `remove` or `withdrawal`. One
  subscription can keep several proposals.
- `Removes` lists paths to delete. A path cannot also be in `Files`, and one of the
  two must hold something.
- `Propose` replaces a file whoever wrote it, so check that first.
- Change fewer than 3,000 files at once. A larger change never merges where main
  requires a check.
- A pull request that someone closed is not reopened. The next call opens a new one.
- A missing repository gives `ghapi.ErrRepoNotFound`, not a wait.

In your observer, call `landing.ReadProposal` with the same proposal. It writes
nothing. Set `Redrive` to `state.Changes()` and the detail to `state.WaitsOn`:

```go
state, err := landing.ReadProposal(ctx, client, proposal)
if err != nil {
	return contract.Observation{}, err
}
if !state.Carried {
	return contract.Observation{State: contract.Unknown, Redrive: state.Changes(), StatusDetail: state.WaitsOn}, nil
}
```

If you set `Redrive` always, the platform sends `subscribe` every few seconds while
the pull request waits. `state.CheckFailed` says that a required check failed.

## Reviews and merge queues

The token needs `administration:read` to see how many reviews main requires, and
`metadata:read` to see who may give one. When GitHub refuses either, the call waits
and names the refused read.

The kit does not read three things: whether a code owner must review or a review must
be of the newest commit, whether a reviewer who approved has write access, and whether
mitstack's app may merge without a review. In the first two cases GitHub refuses the merge and
the platform keeps trying. In the third the call still waits for the review.

Where main has a merge queue, the calls join it instead of merging:

- A pull request the queue drops is not queued again until main has a new commit.
- The repository's settings must keep the pull request's description in the merge
  message. Otherwise the call queues nothing and names the setting to change.
- When main moves faster than the checks finish, a pull request may never join.
- Require the queue through a ruleset, not through classic branch protection. With the
  latter, `ReadProposal` reports a change all the time, each commit on main costs the pull
  request its place, `landing.Observer` does not report a removal in the queue as under
  way, and an earlier queued pull request can still merge before a removal.

## Offering files to another block

Your block can leave the commit to the block that writes the app's starter files. Put
yours in the output `scaffoldContribution` of a `github.scaffold-contribution` resource,
as JSON such as `{"files": {"Dockerfile": "FROM nginx:alpine\n"}}`. That block commits
the files of every such output together.

Call `landing.Offer` with the same `Landing`, without a `Message`. It commits nothing
and returns the record, which you store as the resource's identity. The removal needs
it. Observe the resource with `landing.OfferObserver`, which reads it as present before
the files have landed. Always pass the stored record as `Prior`. `Offer` cannot find
its files again without it.

## Dropping a file in an upgrade

When a new version no longer lands a file, call `Withdraw` after `Land`, once the
replacement is in place:

```go
withdrawn, err := landing.Withdraw(ctx, client, d.SubscriptionID, first, second)
```

Here `first` and `second` are your landings, with the new `Files` and the stored
`Prior`. Pass every landing of one repository in one call, because they share one pull
request. A landing you leave out keeps its dropped files.

`Withdraw` deletes a file your block created and the app has not changed. It keeps a
changed one and lists it in `withdrawn.Kept` once. After that the file is the app's. In your observer, `landing.ReadWithdrawal`
answers as `ReadProposal` does. Without it, the upgrade ends while the pull
request is still open.

Returning the wait from `Withdraw` holds back every output of the new version. If a
required check on that pull request needs one of those outputs, neither can go on.
Then ignore the `*handler.Waiting` in the creating function and let the observer
report it. List the resource that answers the output first in the manifest.

## Removing what the block landed

```go
result, err := landing.Remove(ctx, client, landing.Removal{
	Subscription: d.SubscriptionID, Records: records,
})
```

`Remove` opens one pull request in each repository and reads main again on every call.

| The file on main | What happens |
|---|---|
| Created by your block, unchanged | It is deleted |
| Created by your block, changed by the app | It stays, and `result.Kept` lists it with the reason `changed` |
| There before your block's first landing | It stays |

Return `Kept` from `DeleteKeeping`, so the user sees what stays. The pull request
merges only when main's required checks and reviews are given. While one holds it, `landing.Observer`
names it, and that wait does not use up the unsubscribe's attempts. When main cannot be read, `Remove` waits
and writes nothing. After the merge it deletes every branch under
`landing.BranchPrefix(subscription)`. Name branches of your own under that prefix, so
they go too.

When the whole app is deleted, its repository stays with its owner. `Remove` then
leaves every file, closes its open pull request and deletes only the branches. It
knows this from the context your `Delete` receives, so pass that context on.

## Committing the files yourself

A block that makes its own commits ends each commit message, and the description of
its pull request, with `observe.GitHubSubscriptionTrailer(d.SubscriptionID)`. When it
merges that pull request itself, the `commit_message` it sends ends with that line too.
When a subscribe then arrives without a record, `landing.ReadBack` finds what the
subscription created on a branch, in the newest 100 commits of each path:

```go
prior, err := landing.ReadBack(ctx, client, landing.Landing{
	Repository: "acme/weather", Subscription: d.SubscriptionID, Resource: "starter",
}, "main", "Dockerfile")
```

Ask only for paths the branch holds. A path without a commit is an error.

> A record from `ReadBack` says what your block wrote, not what main holds now. If you
> pass it to `Land` as `Prior`, `Land` overwrites the app's change, and a later
> `Remove` deletes the file. Compare each file on main with its recorded hash through
> `landing.BlobHash`. Leave a changed file out of `Files`, here and at every later
> landing, and append its entry from `Prior.Files` to the new record.

Two resources that commit the same path both get it back. A person's commits that were
squashed into your pull request count as your block's.

## Testing

`landingtest.New(t, "acme/widget")` is a fake repository.

- `Seed`, `Edit` and `Remove` change main as somebody else would.
- `RequireCheck`, `RequireReviews` and `RequireMergeQueue` set its rules, and
  `ReportCheck` and `RunQueue` move a pull request on.
- `BeforeWrite` runs a function before each write. An error there refuses the write. It
  can run several times at once, so guard what it remembers.
- `Publish` and `Unpublish` change its releases.
- `AnswerNext(method, path, status)` answers one request with an error, such as a 404
  that loses the repository for one read.
