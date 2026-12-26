# Telling whose a GitHub repository is

This page is for a block author whose block names a GitHub repository after the
app or stack. A repository of that name may already exist and belong to someone
else. It says how to ask whose it is before you write or delete, and how to mark
what you create.

A claim, `observe.GitHubClaim`, holds the subscription's id and the id of
[the holder](request-and-answer.md#the-holder-of-a-stack): what the stack belongs
to, such as an app. Two marks on a repository name a claim: its topics, and the
message of the newest commit that your block made.

The drawing shows who reads and who writes those marks. It was read from
`capabilities/github/ghapi` and `observe/github_claim.go`.

```mermaid
flowchart TD
    block{{Your block}}
    marks[ghapi.ReadMarks]
    github(GitHub repository)
    person([A person])
    block -- asks before<br/>it writes --> marks
    marks -- reads topics and<br/>commits from --> github
    marks -- names the<br/>owner to --> block
    block -- writes files, with both<br/>marks, to --> github
    block -- refuses, and asks<br/>to decide --> person
    person -- can edit the<br/>topics of --> github
```

## Asking before you write or delete

`client` is [a `ghapi` client](github.md#making-a-client), and the last argument
is the subject that your block gives its commits:

```go
marks, err := ghapi.ReadMarks(ctx, client, "acme/widget", observe.GitHubClaimOf(d), "seed: first files")
if err != nil {
	return err
}
switch marks.Ownership {
case observe.GitHubOwn, observe.GitHubShared, observe.GitHubTopicOnly:
	// write to it, and mark it
case observe.GitHubUnmarked:
	// take it or refuse, as your block's docs promise
	// when marks.OutOfReach is true, refuse unless your block recorded that this subscription created it
default:
	// refuse, naming the repository
}
```

The first row that fits is the answer. "This claim" is `marks.Claim`, and "the
commit" is your block's newest one. A commit that names nobody counts as none.

| Answer | What the marks say | Write | Delete |
|---|---|---|---|
| `GitHubOthers` | The commit names another holder | No | No |
| `GitHubContradictory` | A topic names another holder, and the commit names this claim too, or a second topic names this holder | No, until a person removes the wrong topic | No |
| `GitHubOthers` | A topic names another holder | No | No |
| `GitHubOthers` | The commit or a topic names another subscription, the commit names no holder, and no topic names this subscription | No | No |
| `GitHubShared` | A topic names another subscription | Yes | No. [Take your topics off](#leaving-a-shared-repository) |
| `GitHubOwn` | The commit names this holder or subscription. Or there is no commit, and the topics name both | Yes | Yes |
| `GitHubTopicOnly` | The commit names another subscription, and a topic names this one | Yes | No. Ask a person, since someone may have removed the other topic by hand |
| `GitHubUnmarked` | No commit names anyone, and at most one of your two topics is there | Your block decides | No, unless your block recorded that it created it |

**Your own commit changes the answer.** A `GitHubTopicOnly` or `GitHubUnmarked`
repository reads `GitHubOwn` once you have marked it, and that allows a delete. If
a person must still agree, record the first answer before you write, for example
in an output, and decide from the record.

Two stacks with different holders may share a repository from before your block
wrote the holder. The first to commit its holder keeps it, and the other then
gets `GitHubOthers`.

### Limits of the answer

| Case | What to do |
|---|---|
| The repository is gone. `ReadMarks` returns an error that wraps `ghapi.ErrRepoNotFound` | Count it as removed in a removal, or every retry fails. GitHub answers the same for a repository your token may not see, so say in your docs that such a one is left standing |
| `marks.OutOfReach` is true: your commit is not among the newest 1,000 | The topics alone decide, and the answer proves less. Take a `GitHubUnmarked` repository only when your block recorded that this subscription created it |
| `GitHubUntold`: the same, and no topic names anyone or the claim has no holder | Do nothing until a person says whose it is |

## Marking what you write

Write both marks, with the claim that was judged:

```go
trailers, err := marks.Claim.Trailers()
if err != nil {
	return err
}
commitMessage := "seed: first files\n\n" + trailers
// commit your block's files with commitMessage, then add the topics
if _, err := ghapi.AddTopics(ctx, client, "acme/widget", marks.Topics, marks.Claim.Topics()...); err != nil {
	return err
}
```

The commit message then ends with the exact ids:

```text
Mitstack-Holder: app_webapp01
Mitstack-Subscription: sub_9e8d7c6b5a40
```

A person can remove a topic but not the commit, so one topic alone proves little.
The holder's topic is `mitstack-holder-` and a hash, because GitHub allows 50
characters and no underscore.

**`AddTopics` can lose a topic.** GitHub takes only a whole list, so one that
somebody added after `ReadMarks` is gone. When none is missing, it sends nothing.

### Leaving a shared repository

Call `client.ReplaceTopics` with `marks.Topics` without those that
`marks.Claim.Topics()` lists. It writes the whole list, so pass every topic that
must stay.

### A request without a holder

Use `marks.Claim` for every write and removal, never the claim you passed in. When
the request names no holder, it takes the one that your own subscription's commit
names. Your own claim would drop the holder from the next commit while its topic
stays, and your block would then be refused on its own repository. When no commit
names one either, any holder's topic counts as another's.
