# Deploying through GitOps with the gitops package

This page is for the author of a
[block](../README.md#what-a-block-and-its-operator-are), one of mitstack's
managed services, whose resources run on a Kubernetes cluster that Argo CD
manages. Argo CD is the controller on the cluster that applies whatever a
GitOps repository holds, so a block deploys by committing files there instead
of calling the cluster. block-kit's `capabilities/github/gitops` package
commits the Kubernetes files a block renders to that repository on GitHub. It
then judges the deploy by the objects those files declare, as the cluster's
node reports show Argo CD applied them. That judgement is the verdict, which
reads succeeded, failed or pending.

## How a GitOps block judges its deploy

Several blocks can deploy into one Argo CD Application, as an app's
deployment and its database do. An Application is the set of objects Argo CD
applies from one place in the repository. Argo CD's notification of a sync
speaks for the whole Application, so a sibling's broken object would fail
every block in it. Argo CD sends a notification when one of its triggers, the
rules that name the changes worth sending, fires, and the trigger for a
`Degraded` Application fires only once. A commit that lands while the
Application stays `Degraded` can therefore get no notification at all.

The verdict therefore reads the cluster's node reports. A node report is what
a node of the cluster sends the platform, and
[Observing a resource the platform cannot reach](observe.md#observing-a-resource-the-platform-cannot-reach)
describes it. Each report lists every object an Application applied, with
Argo CD's sync status and health of each. `gitops.Check` reads the objects
the block's own files declare, finds each one in that list, and judges the
commit by those objects alone.

`Check` is the one call every GitOps block makes, whatever kinds of object it
deploys. It takes a `gitops.Deployment` and the revision to judge, which is
the id of a commit in the repository, and returns a `gitops.Outcome`. The `Deployment` names where each input comes from:

| Field | What it holds | Where a block gets it |
|---|---|---|
| `Repository` | The GitOps repository | `gitops.NewGitHubRepository` |
| `Notifications` | Argo CD's notifications, which the platform relays | `gitops.NotificationsFromContext(ctx)` |
| `NodeReports` | The cluster's node reports | `observe.NodeReportsClient{}` in production, `gitopstest.NewNodeReports()` in a test |
| `Facts` | The cluster's facts, each one named thing it read. When set, `Check` reads the Application's fact, `applied-objects/<application>`, in place of the reports. It asks `NodeReports` only about a cluster that never stated that fact, so `NodeReports` may then be nil | `observe.FactsClient{}` in production, and the same `gitopstest.NewNodeReports()` in a test. Leave it out to read the reports alone |
| `Desired` | The request, a `contract.Desired`, and only a report made after its `VerbAt`, the time the request's verb began, counts. The verb is the platform's call to the block, such as a deploy or a removal | The request the kit's handler hands the block |
| `Application` | The Argo CD Application that applies the block's files | The name the block also records as `argocdApplication` in a resource's identity |
| `Cluster` | The cluster subscription whose reports to read | The cluster binding's `subscriptionId`, which the block also records as `clusterSubscription` |
| `Paths` | The files the block owns, whose objects are judged | A block hands `Check` the paths its render writes, and `Deploy` sets them from the files it commits |

`Check` refuses a `Deployment` missing any field but `Facts` and `Desired` with
an error. A block's observe calls it like this:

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

`out.Verdict` is `gitops.VerdictSucceeded`, `gitops.VerdictFailed` or
`gitops.VerdictPending`. Whenever `Check` returns no error, `out.Detail` says
what the verdict rests on. A block can put it in a refusal or an unknown
observation as it stands.
`gitops.Wait` calls `Check` every poll interval until the verdict is no longer
pending. A failed deploy is an outcome there, and an error means a source
could not be read.

### How a block tests its verdict

A block's own tests run `Check` against the fakes in
`capabilities/github/gitops/gitopstest`, so they need no cluster and no
GitHub. `gitopstest.NewRepository` gives a fake GitOps repository, and a test
commits the block's files to it with `Commit`. `gitopstest.NewNodeReports`
gives a fake source of the cluster's node reports, which also answers what the
newest report shows of an Application as that Application's fact.

A node report's body is a JSON object, and each of its top-level fields is a
section. The `madeAt` section is the time the node made the report, and the
`argocd` section lists each Application with its objects, which `Check`
reads. A block can read sections of its own from the same report, such as one
listing the objects that carry the block's label. A test of such a block needs
a fake report holding the block's sections beside the `argocd` section. These
helpers build it:

1. `gitopstest.Applied` describes one Application a report shows. It names
   the Application in `Name`, the fake repository in `Repo` and the commit
   shown in `Revision`. It lists the files whose objects the Application
   shows in `Paths`, and the states a test chooses in `Set`. An empty
   `Revision` shows the repository's head, its newest commit, each time a
   report is read. An empty `Paths` lists the objects of every file, and a
   file the revision does not hold lists nothing, as after a removal deleted
   it.
2. Every object the files declare reads `Synced` and `Healthy`, Argo CD's
   sync status and health for an object applied as its file says, unless
   `Set` names it. `Set` also lists an object that no file declares, after
   the declared ones. A test uses that for a sibling's object, or for an
   object a removal deleted that Argo CD has yet to prune, that is, delete
   from the cluster.
3. `NodeReports.Applies` makes every read of a cluster's reports answer a
   report showing that Application. The fake dates that report a minute after
   the request's `VerbAt`, the time the platform's call to the block began, so
   `Check` always counts it. A later call for the same name takes its place,
   so a test can change the states between two checks. `AppliesHead` is the
   same call at head, listing the objects of every file.
4. `NodeReports.AddTo` takes the reports a block's own fake builds and copies
   the fake's `argocd` section into each one. The section comes from the
   newest report the fake answers. Each report keeps its own sections and its
   own `madeAt`, so a report the block dates before the verb still does not
   count. A report that already carries an `argocd` section keeps it.

`Applied.Application` returns the same Application as a value. A test hands it
to `NodeReports.Report`, which adds a report made at a time the test chooses,
or lists it beside an Application read from somewhere else.

A block's own fake source of node reports builds the block's report and ends
in `AddTo`. In this example the block's own section is `labelled`, an empty
list standing in for whatever the block reads:

```go
type world struct{ argo *gitopstest.NodeReports }

func (w world) NodeReports(ctx context.Context, d contract.Desired, cluster string) ([]observe.NodeReport, error) {
	madeAt := d.VerbAt.Add(30 * time.Second)
	body, err := json.Marshal(map[string]any{"madeAt": madeAt, "labelled": []any{}})
	if err != nil {
		return nil, err
	}
	return w.argo.AddTo(ctx, d, cluster, []observe.NodeReport{{ReceivedAt: madeAt, Body: body}})
}
```

A test commits the block's file, has the block's Deployment read `Degraded`,
and hands `world` to `Check` as its `NodeReports`.
`gitopstest.NewNotifications` gives a fake source of Argo CD's notifications,
which answers none until a test sets one:

```go
ctx := context.Background()
path := "apps/app-alpha/deployment.json"
manifest := `{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web", "namespace": "app-alpha"}}`
repo := gitopstest.NewRepository()
revision, err := repo.Commit(ctx, "", map[string][]byte{path: []byte(manifest)}, "deploy app-alpha")
if err != nil {
	t.Fatal(err)
}
argo := gitopstest.NewNodeReports()
argo.Applies("sub-cluster", gitopstest.Applied{
	Name:  "app-alpha",
	Repo:  repo,
	Paths: []string{path},
	Set: []gitopstest.Object{{
		Object: gitops.Object{Group: "apps", Kind: "Deployment", Namespace: "app-alpha", Name: "web"},
		Sync:   "Synced", Health: "Degraded", Message: "back-off pulling the image",
	}},
})

out, err := gitops.Check(ctx, gitops.Deployment{
	Repository:    repo,
	Notifications: gitopstest.NewNotifications(),
	NodeReports:   world{argo: argo},
	Desired:       contract.Desired{VerbAt: time.Now()},
	Application:   "app-alpha",
	Cluster:       "sub-cluster",
	Paths:         []string{path},
}, revision)
```

`out.Verdict` reads `gitops.VerdictFailed`, and `out.Detail` names the
Deployment and Argo CD's message.

A block that reads its repository through GitHub's API tests against a fake
GitHub server, which the test starts with `net/http/httptest`. `Check` makes
three kinds of request about the repository's history, and the fake repository
answers each one:

| `Check` asks GitHub | Handler that answers |
|---|---|
| What one commit changed | `Repository.ServeGitHubCommit` |
| Which commit last changed a path | `Repository.ServeGitHubList` |
| Whether one commit holds another | `Repository.ServeGitHubCompare` |

For a commit the repository never held, the first answers 422 and the other two
404, as GitHub does. `gitops.NewGitHubRepository` refuses a
loopback host, so that a request can never point a block at its own machine,
and the test therefore builds the `gitops.GitHubRepository` itself. Here
`ghapi` is the kit's `capabilities/github/ghapi` package:

```go
mux := http.NewServeMux()
mux.HandleFunc("GET /repos/{owner}/{repo}/commits/{sha}", repo.ServeGitHubCommit)
mux.HandleFunc("GET /repos/{owner}/{repo}/commits", repo.ServeGitHubList)
mux.HandleFunc("GET /repos/{owner}/{repo}/compare/{basehead}", repo.ServeGitHubCompare)
srv := httptest.NewServer(mux)
t.Cleanup(srv.Close)
github := &gitops.GitHubRepository{Client: ghapi.NewClient(srv.URL, "token", srv.Client()), Repo: "acme/gitops"}
```

The test's own handlers on `mux` answer the other requests the block makes,
such as reading a file.

The code is `NodeReports` in
`capabilities/github/gitops/gitopstest/nodereports.go` and the three handlers in
`capabilities/github/gitops/gitopstest/github.go`.

### Which node report counts

`Check` reads the newest node report of `Cluster` made since the request's
`VerbAt`. The report counts only when its Application's `revision` is the
block's own commit, or a later one with no commit since the block's own that
changed one of `Paths`. The block's own commit is the newest one at or before
the revision handed to `Check` that changed one of `Paths`.

In every other case the verdict is pending, and `Detail` says which case it
is:

- No report has arrived since the verb, with what the cluster's enrolment (the
  call that registers a node with the platform) shows, as in
  `no node report made since the verb has arrived`.
- The report carries no revision, as a report from a talos-cluster-kit
  release before 0.50.0 does. Talos-cluster-kit is the Go module that
  cluster blocks use to set up Kubernetes, and it writes the report.
- The report's revision is `null`, which gives no revision to judge. The
  report holds `null` before Argo CD first compares the Application, and for
  an Application with several sources, whose status lists their revisions
  instead.
- The revision is an earlier one, or a later one after a commit that changed
  the block's files. `Detail` names that commit and the file.
- The report names no such Application, or carries no list of its objects, as
  a report cut to fit its size does.

`Check` asks the platform for the two newest reports. It reads every report
only when it got fewer than two, or when a report left out may have been made
later than those two, as
[`Newest` in observe.md](observe.md#a-cluster-that-has-sent-no-report)
describes. For this, `Deployment.NodeReports` must implement
`observe.NewestClusterReportsAPI`, as `observe.NodeReportsClient` does. Any
other one is asked for every report. A type of your own that embeds
`NodeReportsClient` to leave out some reports must leave them out in both its
`NewestClusterReports` and its `ClusterReports`, since `Check` calls either.

With `Deployment.Facts` set, `Check` reads the Application from its fact by the
same rules, and the verdict stays pending while the fact is missing, too old or
unreadable. [Reading one fact of a cluster or a
host](observe.md#reading-one-fact-of-a-cluster-or-a-host) describes facts.

### What each verdict means

| What the counting report shows | Verdict | What `Detail` names |
|---|---|---|
| An object the block's files declare reads `Degraded` | Failed | The object and Argo CD's message |
| Argo CD notified a sync in phase `Error` or `Failed` at a revision holding the block's files, and one of the block's objects is not `Synced` | Failed | The sync's phase and message, and the object |
| Every object is listed and `Synced`, and reads `Healthy` or has no health check, and no object the commit removed is still listed | Succeeded | How many objects it judged |
| Anything else, such as an object reading `Progressing` or missing from the list | Pending | The first object that is not ready, and why |

A sibling's objects decide nothing, whatever their health. An object Argo CD
runs no health check for, such as a Secret, counts as healthy once it is
`Synced`. A commit that deletes the block's files succeeds once the
Application no longer lists the objects those files declared. A commit whose
files declare no object and that removed none stays pending, since no report
can show its deploy. A mistyped path therefore never reads as a deploy that
succeeded.

### How an object is matched

`gitops.Objects` reads the objects a file declares, from one JSON object, a
JSON array of objects, or YAML documents separated by `---`. Each object is
named by its API group, its kind, which is the object's Kubernetes type such
as `Deployment`, its namespace and its name. The group comes from
`apiVersion`. `Check` finds an object in the report only when all four match.

A document that names neither `apiVersion` nor `kind` declares no object, so
a workflow file among the block's paths is passed over. A document that names
only one of them, or no `metadata.name`, fails the read with an error that
names the document.

A manifest that names no namespace stands for a cluster-scoped object, such
as a Namespace, which the report lists with a `null` namespace. Argo CD lists
a namespaced object under the namespace it applied it in, even when the
manifest leaves that to the Application. Write `metadata.namespace` on every
namespaced object, since the report carries no Application namespace to match
against. When a manifest leaves it out, the pending `Detail` names the
namespace Argo CD applied the object in.

### What Argo CD's notification decides

A notification only prompts a fresh look, and it decides the verdict in one
case alone. That case is a failed sync at a revision holding the block's
files while one of the block's objects is not `Synced`, as the table above
shows.

When Argo CD's newest notification is at an earlier revision, or it has sent
none, `Check` judges from the node report all the same. `Detail` then ends by
naming that notification, or by saying that none exists. This is the case of
a commit that lands while the Application already reads `Degraded`.

The `Outcome` also carries these fields:

- `Revision` is the block's own commit, or the revision handed to `Check` when
  Argo CD notified exactly that one.
- `Judged` is the revision the counting report shows, and is empty until a
  report counts.
- `Notification` is the newest notification at a revision holding the block's
  files, and the zero value when there is none.

The code is `Check` in `capabilities/github/gitops/verdict.go`, `Objects` in
`capabilities/github/gitops/objects.go`, and
`observe.NodeReported.ArgoCDApplication` in `observe/node_reported.go`.

## How a deploy works

A block's `EnsureResources`, the handler method that creates or updates its
resources, ships its whole desired state with `gitops.Deploy` before it
reports the resources it rendered. `Deploy` takes
the block's `gitops.Deployment` and a `gitops.BlockDeploy` holding every file,
the commit message, the request's secret values and the poll interval. It
commits every file once, sets the deployment's `Paths` to those files, and
waits on that revision.

When nothing changed, `Deploy` waits on the block's own last commit, the
newest one that changed one of its files. The `gitops.Deployed` it returns
carries the revision, whether it committed, and the verdict. A failed deploy
comes back in `Deployed.Outcome` for the block to refuse:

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

The block's `Delete`, the handler method that removes its resources, ships
the removal the same way, handing `Deploy` each rendered path with no content.
Paths already gone commit nothing. `Deploy` then asks the repository which
commit last changed each of the block's files:

- When no commit ever changed any of them, the removal has nothing to remove,
  and `Deploy` returns a succeeded verdict at once.
- When a commit did, `Deploy` waits for the verdict on the newest such commit,
  which succeeds once none of the objects it removed is still applied.

A `Repository` with [no `History`](#a-repository-with-no-history) reads back
at most 50 commits instead. When none of them changed the files and the history
goes on past them, `Deploy` cannot tell whether an older commit held them. The
verdict then stays pending until the context ends, and `Deploy` returns the
context's error.

## Reading several files at one revision

The platform's dry run stops waiting for a block's `validate`
[after 5 seconds by default](handler.md#the-line-of-a-validate-whose-request-ended),
and the dry run then has no answer from that block. A block that reads its
files one after another waits for GitHub once per file. The first file that is
not there costs one more wait, in which `GitHubRepository` asks whether the
revision itself exists. `gitops.ReadFiles` reads the files in groups of four, and
the files of a group at the same moment, so a group takes about as long as its
slowest file:

```go
head, err := repo.Head(ctx)
if err != nil {
	return nil, err
}
held := map[string][]byte{}
for file, err := range gitops.ReadFiles(ctx, repo, head, paths) {
	if err != nil {
		return nil, fmt.Errorf("reading %s at %s: %w", file.Path, head, err)
	}
	if file.Held {
		held[file.Path] = file.Content
	}
}
```

- The files arrive in the order of `paths`, whichever read ends first.
- `Held` is `false` for a file the revision does not hold. With the revision
  `""`, which `Head` returns for an empty repository, every path still arrives,
  with `Held` false, and nothing is read.
- A failed read arrives with its `Path` and the repository's own error, so you
  word the message yourself. The other files still arrive if you stay in the
  loop. When you leave it, the rest of that file's group was already read, and
  no further group is.

A `Repository` of your own must take several `ReadFile` calls at once, as
`GitHubRepository` and `gitopstest.Repository` do. The code is in
`capabilities/github/gitops/repository.go`.

## Comparing files with a revision

A health check mostly asks whether the repository still holds the files your
block renders, and needs no content for that. `gitops.CompareFiles` answers it
with one call to GitHub for any number of files. Use it wherever you would
otherwise read a file only to compare it:

```go
for got, err := range gitops.CompareFiles(ctx, repo, head, rendered) {
	if err != nil {
		return nil, fmt.Errorf("reading %s at %s: %w", got.Path, head, err)
	}
	if !got.Same {
		drifted = append(drifted, got.Path)
	}
}
```

`rendered` maps each path to its content, or to `nil` for a file that should
not exist. The answers arrive in the order of the paths. `Held` says whether
the revision holds the file, and `Same` whether it holds it as given.

The kit asks GitHub for the tree of the commit, which lists each file with the
SHA-1 hash git gives its content. The kit computes the same hash from your
content and compares the two. A path the listing lacks does not exist. The kit
reads the file itself where the listing leaves doubt:

- GitHub cut the listing short, or it holds more than 20,000 entries.
- The path, or a folder above it, is a symbolic link or a submodule.
- The path is a folder.
- The repository names its content by SHA-256.
- The listing failed. Each file then reports its own error.

With one or two files the kit reads them, unless the request already listed the
revision. The code is in
`capabilities/github/gitops/listing.go`.

## Committing files planned from an earlier read

Some blocks read their files from the repository first and work out the new
ones from what they find. An example is a block that keeps the number of
instances the repository holds. The platform may send one call to two instances
of such a block, and both then plan from the same revision.
`gitops.CommitManifests` looks only at the newest revision when it commits, so
the slower instance would write its outdated files over those of the faster one.

`gitops.CommitPlanned` refuses that. You hand it a `gitops.PlannedCommit`,
whose fields are:

| Field | What it holds |
|---|---|
| `From` | The revision you read, or `""` when the repository was empty |
| `Read` | The files your plan depends on and does not write, whether they were there or not |
| `Files` | The files to commit, where a `nil` content removes the file |
| `Message` | The commit message |
| `Secrets` | The values no file may carry, from `gitops.SecretValues(d)` |

The answer depends on what the newest revision holds:

- When it already holds every file in `Files` as planned, nothing is committed.
  You get the commit that last changed them, as `CommitManifests` returns it.
- When it holds every file in `Read` and `Files` as `From` does, the files are
  committed on it. Another block's commit in between stays as it is. A file
  that was changed and put back since `From` counts as unchanged.
- When it holds one of them otherwise, nothing is committed. The error wraps
  `gitops.ErrPlanOutdated` and names the first such file.

After `ErrPlanOutdated`, read the repository again and plan from the new
revision:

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

`gitops.MovedPath` answers the same question without a commit. It returns the
first of the paths you name that two revisions hold differently, or `""`. For
three paths or more it compares the listings of the two revisions, as
[`CompareFiles`](#comparing-files-with-a-revision) does. The code is in
`capabilities/github/gitops/planned.go`.

## Reverting a failed deploy

When a revision fails, `gitops.Revert` puts the block's files back as they
stood at the last revision Argo CD reported healthy. Argo CD on the cluster
posts a notification of each sync and health change to the platform, which
keeps it for the block to read through the same `gitops.Notifications` source
`Check` reads.

You hand `Revert` a `gitops.BlockRevert` holding four things:

- `App`, the Argo CD Application the notifications name.
- `Failed`, the failed revision, as `Deployed.Revision` or a validate's check
  of the recorded revision gives it.
- `Owned`, a function naming every path the block owns at a revision, such as
  the files its render writes and any it wrote before and has since dropped.
- `Message`, the revert commit's message.

The revert leaves every other path alone, and it brings back a file the block
owned at the healthy revision but no longer renders:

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

`Reverted.Revision` is the revert commit, or head itself when the block's files
already stood as they did at the healthy revision. `Reverted.Healthy` names the
healthy revision, and is empty when the revert removed the block's files.

The revert walks back from the failed revision one parent at a time and reads
the newest notification of each. The first revision whose notification has
phase `Succeeded` and health `Healthy` is the last healthy one. Argo CD posts
such a notification when it syncs a revision and the whole Application turns
healthy. The walk reads notifications, which speak for the whole Application,
so it takes a revision as healthy only when the whole Application was. Every
owned file that a commit since then changed goes back to its content
there, in one commit. A deploy that landed two commits before the verdict is
therefore reverted whole.

The platform answers only the newest notification at a revision. A revision
that ran healthy and later turned degraded therefore reads as unhealthy, and
the walk passes it for an older healthy revision.

The block's first commit is the one whose parent holds none of the files the
block owns. When the walk reaches it without a healthy revision, the revert
removes the block's files only if the failed revision is that first commit,
since then no revision of the block came before it. An earlier revision of the
block may have run healthy before its newest notification read otherwise, or
had a healthy notification the platform has since pruned, so the revert would
remove a working app. In that case it fails and changes nothing. It fails the
same way when 50 commits back from the failed revision hold neither a healthy
revision nor the block's first commit.

The revert lands only when no commit after the failed revision changed a file
the block owns there or at head. A later deploy of the same block waits for its
own verdict, so the revert fails with `gitops.ErrHeadMoved` and changes
nothing. The block then refuses with the failed verdict and leaves the later
deploy to its own check. A later commit that changed only other paths lets the
revert land on top of it.

Call `Revert` only on a request whose `ReadOnly` is `false`, as
[A validate that must write nothing](handler.md#a-validate-that-must-write-nothing)
shows. A dry run and a health probe are read-only, so there the block answers
the failed verdict and leaves the revert to the validate that settles the call.

## Judging a commit in a repository other blocks share

Several blocks can commit to one GitOps repository. Argo CD compares only the
newest revision, so a sibling's later commit can be the only revision a report
or a notification ever names.

`Check` finds the block's own commit, the newest at or before the revision you
hand it that changed one of `Paths`. A revision a block
recorded from a sibling's head therefore leads back to its own commit. A later
revision counts for the block when every commit between its own commit and
that revision left `Paths` alone. That revision then holds the block's files
as its own commit does. When a commit in between changed one of them, the
verdict stays pending, and `Detail` names that commit and the path.

With a `GitHubRepository`, `Check` works however many commits other blocks
landed since. That repository is also a `gitops.History`, which asks GitHub two
things:

- `LastChange` asks which commit last changed a path, counting back from a
  revision. `Check` asks it once from the block's own commit and once from the
  later revision. When the two answers differ, the file changed in between and
  the verdict is pending, even if a later commit took the change back. `Detail`
  names the later answer, or the later revision itself when GitHub lists no
  commit there, as can happen after a merge that dropped the file.
- `Holds` asks whether a revision is a commit or a later one. It reads only how
  the two stand to each other. GitHub's comparison also lists changed files, but
  it stops at 300 of them, so the kit never decides anything by that list.

That rule is for the verdict on a deploy. A health check only needs to know
whether the files are the same now, and the kit knows one by
`Desired.ReadOnly`. For a block with three paths or more it then lists both
revisions and compares the files by their hashes, so a change that a later
commit took back counts as unchanged. The kit asks `LastChange` only for a file
whose hashes differ, to name the commit, or for one the listings say too little
about, such as a link.

One `Check` therefore makes a number of requests that depends on how many paths
the block has and never on the distance. `CommitManifests` finds the block's own
last commit the same way when nothing differs. The function `LastChanged` gives
you that commit for all the block's paths together, from any revision, such as
when an observe has no recorded commit and must name the one head still holds.
When no commit up to the revision changed the paths, `CommitManifests` and
`LastChanged` answer the revision itself. The code is in
`capabilities/github/gitops/history.go`.

To find the block's own commit, or a later one that changed its files, the kit
asks for the last changes of four files at a time. It waits for all four answers
and then judges them in the order of the paths, so the verdict and the path it
names are the same whichever answer arrives first. Once the files judged so far
decide the result, or one of their reads has failed, the kit asks about no
further file. A removal that commits nothing also asks whether any commit ever
changed its files, one file at a time.

A `History` of your own must take several `LastChange` calls at once. Within one
call to the kit, all of them have ended before it calls `Holds`.

### A repository with no `History`

`History` is optional, so a `Repository` of your own needs only `Head`,
`ReadFile`, `Commit` and `Changed`. For one without `History`, such as
`gitopstest.Repository`, the kit walks back one commit at a time through
`Changed`, and at most 50 commits. The walk is a supported fallback with a
limit. When the block's own commit lies further back, `Check` stays pending on a
later revision, because the walk stopped before it found the commit. `Revert`
refuses a failed revision that far behind head.

A type that embeds the `gitops.Repository` interface hides the `History` of the
repository inside it. Embed `*gitops.GitHubRepository`, or add both methods, to
keep it. The walk is `walkLineage` in
`capabilities/github/gitops/repository.go`.

### How often the kit asks GitHub

`GitHubRepository` reads each file of a revision, each revision's changed paths
and each answer about its history once per request the platform sends the block.
A function of the kit that takes three paths or more lists the revision first,
in one call. For the rest of the request, a path the listing lacks then costs
no call, and files with the same content cost one read between them. Without a
listing, a block's passes over its files cost one call to GitHub per
distinct path, and one more per revision that lacks a path, to confirm that
GitHub knows the revision.

A health check that compares its files with `CompareFiles` and then calls
`Check` makes three calls while head is the block's own commit: the head, its
listing and what the commit changed. No file is read while the files stand as
rendered. Once other blocks have committed since, it makes five, however many
those commits are: it also compares the two revisions and lists the block's own
commit. A file that differs adds the calls that read it and name its commit.

These shortcuts ask GitHub directly. A type that embeds
`*gitops.GitHubRepository` and answers `ReadFile`, `Changed`, `LastChange` or
`Holds` itself is therefore passed over by them. Embed the `gitops.Repository`
interface instead when your type changes an answer, and the kit asks your
methods alone.

The repository reads the head once in a read-only
`validate`, where the kit's GitHub client refuses every write, and on every call
in any other request. That way a commit retried after the branch moved sees the
new head.
[The optional helpers](helpers.md#reading-each-thing-once-in-a-request) say
what a read-only `validate` is and what else is kept.

## Which notifications a block reads

The platform relays Argo CD's notifications and answers a block only those of
the cluster that met its cluster requirement, within the block's own org. That
requirement is the block's one requirement whose type's snapshot `kind` is
`kubernetes-cluster`, such as `hetzner.k3s-cluster`. A block whose requirement
binds no cluster, or several, reads none, so `Check` judges from the node
report alone and says that Argo CD has sent no notification. A cluster that
hosts apps of several orgs needs a scoping rule of its own, which the platform
does not provide. A notification looks like this:

```json
{"app":"app-alpha","project":"app-alpha","sync":"Synced","revision":"9ee9b7e28c000b16a89b7b717e5f3b9fa6fcf611","health":"Healthy","phase":"Succeeded","message":"successfully synced (all tasks run)","images":null,"reconciledAt":"2026-09-28T10:47:23Z"}
```

## Keeping secrets out of the repository

`gitops.CommitManifests`, `gitops.Deploy` through it, and `gitops.CommitPlanned`
refuse a file that carries any of the request's secrets, verbatim or
base64-encoded on its own, with `gitops.ErrSecretInManifest` before anything is
written. That check is a backstop. A secret encoded inside a larger value, such as the token in a
`.dockerconfigjson` auth field, passes it, and so does a secret in raw or
URL-safe base64 or any other encoding. A block therefore never renders secret
material into a file it commits. A secret reaches the app's workloads through
the External Secrets Operator on the cluster, which copies it from the
cluster's secret store into a Kubernetes Secret.

`gitops.SecretValues(d)` lists the secrets the check looks for: the request's
secret inputs, its app secrets and its connections' secrets, which it reads
from `Desired.SecretValues` in `contract/secrets.go`. It leaves out the
`github` connection's `owner`, because a repository address in a manifest
names the owner.

The check skips any secret shorter than four characters, so such a secret is
not guarded in a manifest. One to three characters cannot be told from
ordinary text, and an app secret `WORKERS=1` would otherwise refuse every
manifest holding `apiVersion: apps/v1`. The kit's log scrubbing skips the same
short secrets, and both read the length from `safe.ShortestSecretScrubbed` in
`helpers/safe/safe.go`. The check is `SecretValues` and `CommitManifests` in
`capabilities/github/gitops/repository.go`.

## The GitHub repository and the test fakes

`gitops.NewGitHubRepository` is the kit's `gitops.Repository` over GitHub, and
it commits to the repository's `main`. It takes the API host from the request's
`github` instance, resolved through `ghapi.BaseFromEnv`, and the token from the
request's `github` secret. Apart from the empty revision `""`, every revision
it reads at or commits on must be a full lowercase hex SHA of 40 or 64 digits,
and anything else is refused before a request goes out. A SHA read from
GitHub's answer must have the same form, so a call whose answer does not
decode or carries any other SHA fails and names the request it sent. File
content must be UTF-8, because the Git Data API carries it as a JSON string. A
commit whose parent is no longer the tip lands nothing, so `CommitManifests`,
`CommitPlanned` and `Revert` retry it on a fresh head a bounded number of times.

Called with a context the handler marked read-only, the repository still
reads, and its `Commit` lands nothing and returns an error wrapping
`contract.ErrReadOnly`. `CommitManifests`, which `Deploy` commits through,
`CommitPlanned` and `Revert` return that error when they reach a commit.
`CommitManifests` and `CommitPlanned` return none when the files already stand
as asked. [A validate that must write nothing](handler.md#a-validate-that-must-write-nothing)
says which requests are read-only and what your block checks itself.

In tests, `gitopstest.NewRepository` and `gitopstest.NewNotifications` give
in-memory fakes of the repository and the notification source.
`gitopstest.NewNodeReports` gives a fake of the cluster's node reports, and
its `Report` adds a report of a cluster made at a given time, holding the
Applications you list.
[How a block tests its verdict](#how-a-block-tests-its-verdict) describes the
rest of that fake, and how the repository's three handlers answer a fake
GitHub's requests about its history.
