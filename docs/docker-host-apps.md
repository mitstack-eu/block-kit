# Landing an app on a Docker host

This page is for the author of a block that runs one app's container, or a part
of it, on an organisation's Docker host. It covers the room an app needs, what
the host reports back, how to judge a release and a container, and the backup you
wait for before you remove data. All names are in `helpers/dockerhost`.

The host has a private Git repository with one directory per app. An agent on the
host pulls that repository each minute and starts what it holds. The host answers
with a node report: a signed JSON status, sent every five minutes and at each
change of a container. Another block builds the host, as
[Setting up a Docker host](docker-host.md) shows.

## Checking that an app fits

Each block records what its app reserves in `<app>/reservations/<block>.json`:

```json
{"cpuMillis": 250, "memoryBytes": 268435456, "diskBytes": 10737418240}
```

`cpuMillis` counts thousandths of a core. Leave out `diskBytes` when the app keeps
no data. A top directory whose name starts with a dot does not count. Check the room
before you write anything:

```go
others, err := dockerhost.SumReservations(files, "shop/reservations/my-block.json")
if err != nil {
	return nil, err
}
ask := dockerhost.Ask{Part: "shop", Kind: "app", Size: want}
if err := dockerhost.CheckRoom(report, found, ask, others); err != nil {
	return nil, err // a refusal or a wait: return it as it is
}
```

`files` maps each path in the repository to its content. The second argument is
your own record, which the sum leaves out. `SumReservations` returns an error for
a record it cannot read whole, such as one with an unknown field or an amount
below zero, and names its path. `report` and `found` come from
[`NewestReport`](#reading-the-hosts-report).

| The host | `CheckRoom` answers |
|---|---|
| Sent no report, or one without a capacity it can read | A wait. The platform asks again when the host reports |
| Is gone, as the platform itself saw | A refusal of class `host-absent` |
| Has too little left | A refusal of class `host-full`, with the free and the asked amounts |

`dockerhost.Capacity` gives the capacity alone, with the same wait and refusal.
Read the user's inputs with `ParseCPU`, which takes `0.5` or `500m`, and
`ParseSize`, which takes whole `Mi` or `Gi`. `Free`, `Fits` and `Describe` compare
and print amounts the way mitstack's console does.

If your block builds the host itself, its report must carry the capacity. All three
keys are needed, each a whole number of zero or more. When the host cannot measure
itself, it sends its reason as text in `host.capacity.error` instead:

```json
{"host": {"capacity": {"allocatable": {
  "cpuMillis": 3500, "memoryBytes": 7516192768, "diskBytes": 150323855360}}}}
```

## Reading the host's report

```go
report, found, err := dockerhost.NewestReport(ctx, observe.NodeReportsClient{}, d, d.Bindings["host"]["subscriptionId"])
if err != nil {
	return contract.Observation{}, err
}
if !found {
	return contract.Observation{State: contract.Unknown, StatusDetail: "the host has sent no node report yet"}, nil
}
commit, err := report.SyncedCommit()
if err != nil {
	return contract.Observation{State: contract.Unknown, StatusDetail: err.Error()}, nil
}
```

An empty host subscription is refused with class `host-binding`. For a host the
platform saw disappear, `NewestReport` returns an empty report and asks nothing.

| Method of the report | What it gives |
|---|---|
| `SyncedCommit()` | The commit the agent last applied. Answer that your resource is present only once this commit holds your files |
| `Allocatable()`, `CapacityError()` | What the host can give its apps, or why it cannot say |
| `AppRelease(app, sub)`, `ReleaseAgainst(app, sub, asked)` | The app's newest release command |
| `AppContainers(app)`, `AppHealth(app, sub, causes)` | The app's containers and their health |
| `ProbeDir()` | Where the host keeps the health probe |
| `Decode(&v)` | The whole report in a struct of your own |

`sub` is your own `d.SubscriptionID`, never the host's. `SyncedCommit` reads
`host.agent.syncedCommit`. It returns an error for a host whose block is older than
`dockerhost.SyncedCommitSince`, 0.8.0, and between a restart of the agent and its
next pull, when the host sends `null` there. To show the app's log lines, call
[`dockerhost.SubscriptionLogs`](logs.md#returning-a-subscriptions-lines). `ProbeDir` refuses with
`host-release` when the host is too old to keep a probe, and with `host-probe`
when the host failed to copy it. Before the first copy it answers a wait. Use
`dockerhost.ReadReport(body)` for a report you already hold.

`dockerhost.CatchUpBound`, 26 minutes, is the longest a host may take from a
commit to the report that it runs. That is 1 minute to pull, 15 for the release
command, 5 for the containers to turn healthy and 5 for the next report. Use it as
the `By` of [a resource catching up](observe.md#a-resource-catching-up-with-a-change).

## Judging a release

A release command, such as `php artisan migrate --force`, runs once on each new
image before that image replaces the app's container. If it fails, the app stays
on its earlier image, and the failure stays in the report until the next release
command runs. After a builder goes back to an earlier image, the report therefore
still names a failure of the newer one. `ReleaseAgainst` judges the failure
against the image the newest deploy asked for:

```go
text, _, err := client.ReadFileAt(ctx, repository, commit, app+"/image.env")
if err != nil {
	return contract.Observation{}, err
}
release, err := report.ReleaseAgainst(app, d.SubscriptionID, dockerhost.ParseImageFile(string(text)).Asked())
```

Read `image.env` at the commit `SyncedCommit` names. `APP_IMAGE=` there is the
image the host runs. After a rollback, `APP_ROLLED_BACK_FROM=` names the failed
image, and `Asked()` returns that one.

- While `release.FailedOnAsked()` holds, the release failed. Keep the resource
  present and set `Unhealthy`. `FailedDigest`, `ServingDigest` and `ExitCode` give
  the detail, and `Serves()` says whether any image runs.
- While `release.AskedAbsent()` holds, no container runs the asked image. Report
  that under a cause of its own, never as a failed release.

Each cause must match, word for word, a failure that your resource's catalogue
type lists. The catalogue type is the platform's description of what your block
creates.

## Judging a container

`container.Read()` is the one rule for every reader:

| The report shows | `Read()` answers |
|---|---|
| `restarting`, `exited`, `dead` or `paused` | `ContainerNotRunning` |
| `running` and `unhealthy` | `ContainerUnhealthy` |
| `running` and `healthy`, or without a health check | `ContainerHealthy` |
| `running` and `starting`, or another state such as `created` | `ContainerStarting` |

`AppHealth` applies the rule to all containers of your subscription:

```go
unhealthy, waits, err := report.AppHealth(app, d.SubscriptionID, dockerhost.ContainerCauses{
	NotRunning: "the app's container is not running on the host",
	Unhealthy:  "the app's container reads unhealthy on the host",
})
```

When `waits` is not empty, answer unknown with that text. The platform then keeps
its last verdict, so a deploy does not read as a failure. `AppHealth` also waits
while Compose replaces a container, which `container.Replacement` finds.

For one container, `container.Unhealthy(causes)` gives the same answer, and nil when
it has not failed. The detail names the container and its state. For an unhealthy
one it adds the last 160 bytes its health check printed, so let that check print no
secret. It never quotes the container's log.

The platform sends the subscribe again by itself, once for each cause until the part
is healthy again, so your subscribe must be safe to repeat.

Two failures stay hidden. A container that could not start stays `created` and
waits. A container without a health check that crashes again and again can read
healthy between two crashes, so give every container a health check.

## Checking an app from inside its container

An image may hold no shell and no `curl`. The kit's `mitstack-probe` checks such
an app. It fetches one URL and exits 0 below status 400, judging a redirect by its
own status. It exits 1 for 400 and above, for a refused connection and after four
seconds without an answer. Wrong use exits 2.

```json
"volumes": [{"type": "bind", "source": "<dir>", "target": "/mitstack-probe", "read_only": true}],
"healthcheck": {"test": ["CMD", "/mitstack-probe/mitstack-probe", "http://127.0.0.1:8080/"]}
```

For an app that serves TLS, put `-ca /mitstack-tls/ca.crt -min-days 21` before an
`https` URL, each word as its own item. The probe then trusts only that authority
and fails once fewer than 21 days are left. A probe older than `-min-days` exits 2
on it.

- `<dir>` is what `ProbeDir()` returns. A block that builds the host copies the
  probe there with `tools.Probe`, as
  [Copying a tool out of an image](work-on-a-server.md) shows.
- Mount the directory, not the file. A mounted file keeps the old probe after an
  update.
- Give the directory and the probe mode `0755`. Under userns-remap the app's user
  is a stranger to the host and otherwise gets `permission denied`.
- Do not use a Compose image mount. Docker 29.1.3 cannot create one for an image
  named by digest, which 29.1.4 repairs, and an image mount with a subpath can fail after the Docker
  daemon restarts, as [moby issue 50999](https://github.com/moby/moby/issues/50999)
  reports.

## Waiting for the final backup

Before you remove an app's data, wait until the host has uploaded a last backup:

```go
done, err := dockerhost.FinalBackup{
	App: "shop", Block: "my-block", Kept: "shop's files", Now: time.Now(),
	Held: readRequest, Ask: commitRequest, // read and commit <block>.backup-request
	MaxAge: dockerhost.LongestBackup + time.Hour,
}.Done(ctx, observe.NodeReportsClient{}, d, hostSubscription)
if err != nil || !done {
	return err
}
```

Remove data only when `done` is true. That means the backup was uploaded, or the
report lists no volume of your block, or the platform saw the host itself
disappear. A backup under way answers a wait, and so does a host that has sent no
report yet. A failed backup, or a host that takes no backups, answers an error, and
then nothing may be removed. The host tries a failed backup again, and a later
unsubscribe removes the data once it is uploaded.

> [!WARNING]
> A report from before the host made your volume lists no volume either, and `Done`
> then answers true without a backup. Call it only once `SyncedCommit()` names a commit
> that holds your files.

`MaxAge` decides how old an accepted backup may be. Whatever the app writes after
that backup started is lost, so set it. It must be more than
`dockerhost.LongestBackup`, two hours, or a slow backup is always too old and the
removal never ends. Those two hours are an hour to write the backup, which the host
enforces, and an hour to upload it, which it does not. Left out, `Done` accepts a
backup of any age.
