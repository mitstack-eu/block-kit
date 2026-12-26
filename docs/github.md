# Calling the GitHub API

This page is for a block author whose operator reads or writes GitHub repositories.
It covers the client in `capabilities/github/ghapi`, a check you offer to an app's CI
pipeline, and following an open-source project. To keep files in an app's repository,
read [Landing files in a repository](landing-files.md). For a repository a cluster
reads its configuration from, read [the GitOps guide](gitops.md).

## Making a client

```go
var github = ghapi.Connector{Holds: ghapi.NewHolds(time.Now)} // one for the whole process

client, err := github.Client(ctx, d)
```

`Client` uses the organisation's GitHub connection. It refuses a request without a
token as `missing-github-access`. It refuses a GitHub address the operator does not
trust as `untrusted-api-base`. Trusted are `api.github.com` and the hosts in
`MITSTACK_GITHUB_API_HOSTS`, never a private address, even when you list it. A call
gives up after 30 seconds.

For another token, resolve the address with `ghapi.Base` or `ghapi.BaseFromEnv` and
pass it to `ghapi.NewClient(base.String(), token, nil)`. The block checks fail a
client whose address was not resolved in one of these ways or against an allowlist
of your own.

`ghapi.Owner(d)` gives the account the connection belongs to, and `ghapi.AppID(d)`
the id of mitstack's GitHub App. Both return an empty text when the request carries
none, so refuse before you build a repository's name from it. An owner's name can read
`[REDACTED]` in your messages, because some requests carry it among their secrets. A
repository is always written as `owner/name`.

In a test, set the connector's `NewClient` field to reach your fake.

## What happens on an error

- **A lasting refusal**, a 422 or a 403 that is no rate limit, becomes a refusal of
  class `github-refused` with GitHub's own message. The subscription fails and the
  user reads why. Pass your own calls' answers through `ghapi.AnswerError` for the
  same result.
- **A rate limit** pauses that token when the client has `Holds`. Each call then
  returns `ghapi.ErrRateLimited` unsent, for a minute, doubling to an hour, or until
  GitHub's own reset. The handler answers that the step is waiting. Without `Holds`
  every call is sent.
- **Another failure** is a plain error, and the platform sends the request again.
  `ghapi.WaitOn(err, "%s cannot be read", repo)` turns it into a wait instead, and
  keeps a refusal as it is.

GitHub answers 404 for a repository that is gone and for one the token cannot see.
Most calls give `ghapi.ErrRepoNotFound` for both. `ReleaseByTag` gives
`ghapi.ErrReleaseNotFound` and `ReadReleaseAsset` gives `ghapi.ErrAssetNotFound`, so
do not read either as a deleted repository. Call `ReadRepository` to tell them apart.

## Creating a repository

`EnsureRepo(ctx, org, name, appID)` finds or creates a private repository and keeps a
rule on its main branch: only the app named by `appID` may update it. Pass
`ghapi.AppID(d)`, or your own commits are refused. An empty id gives
`ghapi.ErrNoAppID`. Each call repairs a changed rule. An owner of the organisation can
delete the rule, and the next call puts it back. GitHub refuses the rule on a private
repository when the organisation's plan does not include it, which fails the
subscription as `github-refused`. `DeleteRepo` counts a missing repository as deleted.

`SetActionsSecrets(ctx, repo, secrets)` and `SetVariable` write values for GitHub
Actions. Secrets are encrypted before they leave your operator. The whole set is
checked first: a name that starts with `GITHUB_`, two names that differ only in case,
or a value over 48 KB is refused. If a later write fails, the error names what was
written, and you run the set again. `DeleteActionsSecrets` counts a missing secret as
removed, and returns `ErrRepoNotFound` when the repository itself is missing.

## Reading a repository

| You want | Call |
|---|---|
| Main's newest commit, or another branch's | `HeadCommit`, or `BranchHead`, which is empty for a missing branch |
| One file at a commit | `ReadFileAt`. A missing file is no error |
| Every path of a commit | `CommitTree`, then `TreePaths` or `TreeEntries`. Both fail when GitHub cuts the list short |
| One folder, compared with the files you want there | `ReadFolder`, below |
| When a commit was written to the repository | `CommittedAt`, which needs the full SHA |
| The commit that last changed a path | `LastCommitChanging`, which is empty when none did |
| Whether a revision contains a commit | `HoldsCommit`. A revision GitHub does not know gives `ghapi.ErrRevisionNotFound` |
| A commit's parent and the paths it touched | `CommitParentAndPaths` |
| The newest commits, or their messages | `RecentCommits`, up to 100, or `CommitMessages`. Leave its loop yourself |
| The commit your block made | `NewestCommitMessage`, by the start of its message. It stops after 1,000 with `ErrCommitOutOfReach` |
| Name, visibility and default branch | `ReadRepository` |
| Releases and their files | `Releases`, `ReleaseByTag`, and `ReadReleaseAsset` with a size limit. `TagVersion` orders tags such as `v1.2.3` |
| The topics | `Topics`. `ReplaceTopics` writes the whole list, so use `ghapi.AddTopics` to add some |
| Whose the repository is | `ghapi.ReadMarks`, in [Telling whose a GitHub repository is](observe.md#telling-whose-a-github-repository-is) |
| Who may use the repository's workflows | `ActionsAccess` and `SetActionsAccess`: `none`, `user` or `organization` |
| A route without a method | `ReadJSON` |

`ReadFolder` compares by hash, so it reads no file. `Differing(files)` gives the
wanted files that are missing or different, `Beside(files)` what else lies in the
folder, and `InTheWay(files)` what must go before the wanted files fit. `BlockedBy`
names a file that lies where the folder itself would. Refuse when it is set, and tell
the user to move that file.

`ReadFolder` fails on a repository without a commit and on one too large to list.
`Head` is empty when there is no `main`, and also when the repository is deleted or the
token cannot see it. The kit does not know who wrote a file, so check that before you
replace or remove one. A file over 1 MiB, a link and a submodule are not
`Replaceable`.

## Writing commits

`CommitChanges` commits onto main and returns `ghapi.ErrNotFastForward` when main has
moved since the parent you name. `BuildCommit` makes a commit and moves no branch.
Both take a `map[string]*string` from path to content:

- A path with the value `nil` is deleted. An empty map changes nothing, and is an
  error when the parent is `""`.
- The parent `""` means a repository without a commit. For a new branch in another
  repository, pass main's newest commit, not the empty answer of `BranchHead`.
- `BuildCommit` sets `Unchanged`, and `CommitChanges` returns the parent, when nothing
  differs.

`CommitFiles` writes files on main and tries up to three times when another commit came
first. It sends every file in one request and does not keep to the limit below.

GitHub allows 80 requests a minute that create content. `CommitChanges` and
`BuildCommit` keep to that across your process, so a first commit of 104 files takes
just over a minute. When the turn comes too late for the call, they return a wait, and
the platform sends the request again. While the process runs, files already uploaded
are not sent twice. Make your step safe to run again. The kit does not count GitHub's
second limit, 500 such requests an hour. Past it GitHub refuses the call, and no branch
moves.

## Offering a check to an app's CI pipeline

A block can add a check to each pull request, or to each delivery, of an app. Put the
offer in the output `ciCheckContribution` of a resource of type
`github.workflow-file`:

```go
offered, err := json.Marshal(cicheck.Contribution{Checks: []cicheck.Check{{
	Name: "lint",
	Uses: "acme/checks/.github/workflows/lint.yml@main",
	When: cicheck.OnPullRequest,
	With: map[string]string{"folder": "ui"},
}}})
```

The type also requires `workflowPath`, the workflow's path in its own repository.

- `Uses` names a reusable workflow. Put no `${{ }}` in `Uses` or `With`, and no line
  break in a value. Quote a value YAML would read otherwise, such as `a: b`.
- `Name` becomes the job's name in small letters and dashes. No two checks of an app
  may give the same one.
- An input's name holds letters, digits, dashes and underscores. A secret's name holds
  letters, digits and underscores, and does not start with a digit.
- `Secrets` names secrets the pipeline passes on from its own repository.
- `NeedsAppRepo` is for a pull request check that reads the app's code. The guide on
  [reporting a check](check-actions.md) shows the rest.

The workflow must declare the inputs the pipeline adds. A JSON string is declared as
a string and arrives in double quotes, so decode it.

| When | Input | Type |
|---|---|---|
| `OnPullRequest` | `prTitle` | JSON string |
| `OnPullRequest` | `baseRef` | string |
| with `NeedsAppRepo` | `repo`, `headSha` | JSON string |
| `OnDelivery` | `appSha` | string |
| `OnDelivery` | `commitMessage`, its first line | JSON string |
| `OnDelivery` | `skipLivenessProbe`. When true, an older version is being checked, so do not call the app's address | boolean, `required: false` |

## Following an open-source project

`upstream.NewestPassing` finds the newest commit of a public project that its own CI
has passed:

```go
commit, err := upstream.NewestPassing(ctx, client, upstream.Follow{
	Project: "acme/tracker", Branch: "main", Since: followed, Limit: 20,
})
```

`Since` is the commit you follow now, or empty. A commit passes when it has at least
one check and every check ended as success, neutral or skipped. The answer is empty
when no newer commit passes. `Limit` is at most 100.

It costs one GitHub call, and one or more for each commit it judges, so call it once
in each request and set `Holds`. Do not add a timer. Call it in the observer. The
platform asks that every hour, or at the shortest `freshness` your resource types
declare. When it finds a newer commit, answer `contract.Unknown` with `Redrive`, and
move in the `subscribe` that follows. Until that `subscribe` is done, the platform
shows the resource as failed.
