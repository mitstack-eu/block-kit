# Deploying through GitOps with the gitops package

This page is for the author of a block that runs on a Kubernetes cluster where
Argo CD applies whatever a GitOps repository on GitHub holds. The package
`capabilities/github/gitops` commits the files your block renders and tells you
whether the deploy worked.
[Testing a GitOps block](gitops-testing.md) covers its fakes, and
[the README](../README.md#what-a-block-and-its-operator-are) explains what a
block and its operator are.

## How a deploy works

Your operator never calls the cluster. It commits files, and then reads from
mitstack's platform what the cluster reported about them.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant B as Your operator
    participant G as GitOps repository
    participant C as Cluster with Argo CD
    participant P as mitstack platform
    B->>G: commit every rendered file
    G-->>B: the commit, or an error
    C->>G: read the newest commit
    G-->>C: the files
    C->>C: apply the objects
    C->>P: node report with each applied object
    C->>P: Argo CD's notification of the sync
    loop until the verdict is no longer pending
        B->>P: read the notification and newest reports
        P-->>B: what the cluster sent, or none yet
        B->>G: ask which commit last changed my files
        G-->>B: the commit
        B->>B: judge my own objects
    end
```

The drawing shows `gitops.Deploy`. Call it from `EnsureResources`, the handler
method that creates or updates your resources:

```go
func (b *block) deploy(ctx context.Context, d contract.Desired, deployment gitops.Deployment) error {
	out, err := gitops.Deploy(ctx, deployment, gitops.BlockDeploy{
		Files:   render(d),
		Message: "deploy " + d.AppID,
		Secrets: gitops.SecretValues(d),
		Poll:    5 * time.Second,
	})
	if err != nil {
		return err
	}
	if out.Outcome.Verdict == gitops.VerdictFailed {
		return handler.Refuse("deploy-failed", "the deploy of %s failed: %s", out.Revision, out.Outcome.Detail)
	}
	return nil
}
```

A failed deploy is a verdict in `Outcome`. An error means that a source could not
be read, a file was refused or the time ran out. When no file changed, `Deploy`
commits nothing and waits for the verdict on the last commit that changed one.

**To remove the resources**, call `Deploy` from `Delete` with each path and `nil`
as its content. It succeeds once Argo CD no longer lists the objects, or at once
when no commit ever held the files.

## How a GitOps block judges its deploy

Several blocks can deploy into one Argo CD Application, the set of objects Argo
CD applies together. Its notification speaks for the whole Application, so
another block's broken object would fail yours. `gitops.Check` therefore judges
only the objects that your own files declare, as the cluster's
[node reports](observe.md#observing-a-resource-the-platform-cannot-reach) list
them. `gitops.Wait` repeats `Check` until the verdict is no longer pending.

Your observer calls `Check` with the commit to judge:

```go
notes, err := gitops.NotificationsFromContext(ctx)
if err != nil {
	return gitops.Outcome{}, err
}
out, err := gitops.Check(ctx, gitops.Deployment{
	Repository:    repo,
	Notifications: notes,
	NodeReports:   observe.NodeReportsClient{},
	Desired:       d,
	Application:   "app-" + d.AppID,
	Cluster:       d.Bindings["cluster"]["subscriptionId"],
	Paths:         []string{"apps/" + d.AppID + "/deployment.json", "apps/" + d.AppID + "/service.json"},
}, revision)
```

| Field | What to give |
|---|---|
| `Repository` | The GitOps repository, from `gitops.NewGitHubRepository` |
| `Notifications` | Argo CD's notifications, which the platform passes on |
| `NodeReports` | The source of the node reports |
| `Desired` | The request. Only a report made after its `VerbAt`, the time the platform's call began, counts |
| `Application` | The Application that applies your files, which you also record as `argocdApplication` in a resource's identity |
| `Cluster` | The cluster's subscription, which you also record as `clusterSubscription` |
| `Paths` | Your files. `Deploy` sets them from the files it commits |

`Check` refuses a `Deployment` that misses any field but `Desired`.

### What each verdict means

`out.Detail` gives the reason in words you can pass on as they stand.
`out.Judged` is the commit the report showed, and is empty until a report counts.

| What the report shows | `out.Verdict` |
|---|---|
| One of your objects reads `Degraded` | `VerdictFailed`, with Argo CD's message |
| One of your objects is not `Synced`, and Argo CD notified a sync in phase `Error` or `Failed` at a commit that holds your files | `VerdictFailed`, with the sync's message |
| All your objects are listed and `Synced`, each is `Healthy` or has no health check, and none that you removed is still listed | `VerdictSucceeded` |
| Anything else | `VerdictPending`, with the first object that is not ready |

The verdict also stays pending in these cases:

- **No usable report.** None has arrived since the call began, it names no such
  Application, or it was cut to size and lists no objects.
- **No commit in the report.** Argo CD has not compared the Application yet, the
  Application has several sources, or the cluster runs a talos-cluster-kit
  release before 0.50.0.
- **Another commit.** The report shows an earlier commit, or a later one after
  somebody changed one of your files. `Detail` names that commit and file.
- **Nothing to judge.** Your files declare no object and removed none, for
  example because a path is mistyped.

`Check` works without any notification, since Argo CD may send none when a
commit lands while the Application is already `Degraded`.

### How an object is matched

`Check` finds an object by its API group, `kind`, namespace and name, and all four
must match. **Write `metadata.namespace` on every object that lives in a
namespace.** A file without it is read as a cluster-wide object, and its verdict
stays pending.

A file may hold one JSON object, a JSON array, or YAML documents separated by
`---`. A document with neither `apiVersion` nor `kind` is passed over. One with
only one of them, or without `metadata.name`, gives an error.

## Reverting a failed deploy

`gitops.Revert` puts your files back, in one commit, as they stood at the last
commit that Argo CD reported healthy:

```go
reverted, err := gitops.Revert(ctx, b.repo, b.notes, gitops.BlockRevert{
	App:    "app-" + d.AppID,
	Failed: failed,
	Owned: func(ctx context.Context, revision string) ([]string, error) {
		return ownedPaths(ctx, b.repo, revision)
	},
	Message: "revert the failed deploy " + failed,
})
```

`Owned` names every path your block owns at a commit, also one it no longer
renders. No other path is touched. `reverted.Healthy` names the healthy commit.

**Call it only when the request's `ReadOnly` is `false`.** A dry run and a health
probe must change nothing, as
[When a validate may write](answer-a-validate.md#when-a-validate-may-write)
explains.

- **What counts as healthy.** The newest notification at a commit must read
  `Succeeded` and `Healthy`, for the whole Application. A commit that ran well and
  degraded later is passed over for an older one.
- **When it removes your files.** Only when the failed commit is your block's
  first. `reverted.Healthy` is then empty.
- **When it fails and changes nothing.** It found no healthy commit within 50
  commits of the failed one, or reached your first commit without one, since a
  working app might then be removed. It also fails with `gitops.ErrHeadMoved`
  when a later commit changed one of your files. Refuse with the failed verdict,
  and leave the later deploy to its own check.

## Changing files that you read first

Two instances of your operator can plan from the same commit, and the slower one
would then overwrite the other. If your new files depend on what the repository
holds, commit with `gitops.CommitPlanned`:

| Field | What it holds |
|---|---|
| `From` | The commit you read, or `""` for an empty repository |
| `Read` | The files your plan depends on and does not write, also when they were absent |
| `Files` | The files to commit. `nil` content removes one |
| `Message` | The commit message |
| `Secrets` | The values no file may hold, from `gitops.SecretValues(d)` |

When one of the files in `Read` or `Files` changed since `From`, it commits
nothing and returns `gitops.ErrPlanOutdated`. Read again and make a new plan:

```go
func (b *block) place(ctx context.Context, d contract.Desired) (revision string, err error) {
	for range 3 {
		var plan gitops.PlannedCommit
		if plan, err = b.plan(ctx, d); err != nil {
			return "", err
		}
		revision, _, err = gitops.CommitPlanned(ctx, b.repo, plan)
		if !errors.Is(err, gitops.ErrPlanOutdated) {
			return revision, err
		}
	}
	return "", err
}
```

It also commits nothing when the files already stand as planned.
`gitops.MovedPath` tells you which path differs between two commits, without a
commit.

To read many files, use `gitops.ReadFiles`. It reads four at a time, because a dry
run [waits 5 seconds by default](answer-a-validate.md#when-a-validate-takes-too-long)
for your `validate`. Files arrive in the order you asked, and `Held` is `false`
for one the commit does not hold.

## Keeping secrets out of the repository

**Never render a secret into a file you commit.** Let the External Secrets
Operator on the cluster copy it from the cluster's secret store.

As a last guard, `CommitManifests`, `Deploy` and `CommitPlanned` refuse a file
that holds one of the values you pass as `Secrets`, with
`gitops.ErrSecretInManifest`, before anything is written.
`gitops.SecretValues(d)` lists the request's secret inputs, app secrets and
connection secrets, except the GitHub owner's name. The guard misses:

- a secret inside a larger encoded value, such as the token in a
  `.dockerconfigjson`
- a secret in any encoding other than standard base64
- a secret shorter than four characters, which looks like ordinary text

## What the GitHub repository accepts

`gitops.NewGitHubRepository` commits to `main`, with the request's `github`
secret.

- A commit is named by its full SHA, 40 or 64 lowercase hex digits. Anything else
  is refused before a request goes out.
- A file must be UTF-8 text.
- When `main` moved in between, the commit is tried again on the new head, five
  times at most.
- In a read-only request it still reads, and a commit returns
  `contract.ErrReadOnly`.

Many blocks can share one repository. A later commit by another block counts for
yours as long as it left your files alone, however many commits lie between.
The number of requests to GitHub grows with your number of files, and
[each answer is kept for one request](calling-services.md#reading-each-thing-once-in-a-request).

When your observer has no recorded commit to judge, `gitops.LastChanged` finds the
newest one that changed any of your files.

If you write a `Repository` of your own, it must allow several `ReadFile` calls at
once, and several `LastChange` calls when it has that method. Without the two methods of `gitops.History` the kit looks back 50 commits
at most: past that, `Check` stays pending, a removal waits until its time runs
out, and `Revert` refuses. A type that embeds the `gitops.Repository` interface
hides them, so embed `*gitops.GitHubRepository` instead.

## Which notifications a block reads

The platform gives your block only the notifications of the cluster bound to its
cluster requirement, within its own organisation. A block bound to no cluster, or
to several, gets none, and `Check` judges from the node reports alone. A cluster
that hosts apps of several organisations needs a rule of its own for this, which
the platform does not have.

## Where each part lives

All files are in `capabilities/github/gitops`.

| Part | File |
|---|---|
| `Deploy` | `deploy.go` |
| `Check` and `Wait` | `verdict.go` |
| Reading objects from files | `objects.go` |
| `ReadFiles`, `CommitManifests`, `Revert` and `SecretValues` | `repository.go` |
| `CommitPlanned` and `MovedPath` | `planned.go` |
| Finding the commit that last changed a file | `history.go` |
| `NewGitHubRepository` | `github.go` |
