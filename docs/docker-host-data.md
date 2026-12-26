# Running a database or a web container on a Docker host

This page is for the author of a block that runs one app's database, or one web
container for a whole organisation, on a Docker host. `helpers/dockerhost` does
the shared work for both: it checks the room, writes the files, reads the result
and takes a last backup before a removal. Read
[Landing an app on a Docker host](docker-host-apps.md) first. It explains the
host's repository, the node report and the waits.

## A database for one app

A `dockerhost.Database` is your block's `handler.Resource`, its observer and its
log reader. You describe only the engine, the database program such as PostgreSQL.

```go
db := dockerhost.Database{
	Block:   "my-postgres",
	Type:    "hetzner.docker-postgres-database",
	Engine:  postgres(), // your function, which returns a dockerhost.Engine
	Reports: observe.NodeReportsClient{},
}
h, err := handler.New(handler.Config{
	Resource: db, Observers: db.Observers(), SubscriptionLogs: db.SubscriptionLogs,
	Manifest: manifestYAML, JWKSURL: jwksURL, Logs: logs,
})
```

The manifest declares one resource named `dockerhost.DatabaseResource`, which is
`database`. It requires `host`, the Docker host, whose `subscriptionId` and
`clusterRepoUrl` the package reads, and a `github` connection.

### The inputs of a database

| Input | What it holds | Default |
|---|---|---|
| `appName` | The app's directory on the host | none |
| `dbCpu`, `dbMemory`, `dbDisk` | What the database reserves | `0.5`, `512Mi`, `1Gi` |
| `groups` | JSON list of groups and their rights, such as `[{"name":"shop_owner","rights":"connect,create-schema"}]` | none |
| `logins` | JSON list of extra logins, such as `[{"name":"shop_api","groups":"shop_owner"}]` | none |

A name is a small letter or underscore and up to 62 small letters, digits and
underscores. Use each name once across both lists. `app` and the names in
`Roles.Reserved` are taken. A login also cannot be `db`, or the name the database's
own password is kept under. Once a subscription has asked for a group or login, one
that a later request leaves out is dropped when the engine next starts.

### What lands in the app's directory

One commit writes four files:

| File | What it holds |
|---|---|
| `<block>.compose.yaml` | The container `<app>-<Service>` on the app's own network, with no port published on the host |
| `<block>.env.names` | `DB_PASSWORD=generated:<block>:password`, and one such line for each login |
| `<block>.backup` | The dump and restore commands, to run every 24 hours |
| `reservations/<block>.json` | The CPU, memory and disk |

The host makes each password itself, and it never leaves the host. The outputs
give the app's other blocks `host`, `port`, `dbName`, `username`, `passwordSecret`
and, with logins, `loginSecrets`. The last two name a password and never hold one.
The block that runs the app writes that name in the app's `env.names`, for example
`DB_PASSWORD=generated:my-postgres:password`. `loginSecrets` is a list with commas,
such as `shop_api=generated:my-postgres:shop_api`.

The host makes the database's volume at the size of `dbDisk`, so a full database
cannot fill the host's own disk.

Set `PasswordSecret` when your databases already keep their password under another
name, so the host goes on using it.

### What the engine describes

| Field of `Engine` | What to give |
|---|---|
| `Service`, `Image`, `Port`, `DataDir` | The service's name, an image pinned by digest, its port and where its data lives |
| `Entrypoint` | The container's entrypoint, which reads the password from `$DB_PASSWORD`. Write plain `$` signs, because the kit escapes them for Compose |
| `Command`, `Environment`, `Healthcheck` | As Compose takes them. The kit does not escape these, so write `$$` for a dollar sign |
| `Dump` | One command that writes the backup to its output. The host runs it without a shell, so call `sh -c` yourself when it reads a variable |
| `Restore` | One command that reads a backup on its input. A new host runs it through `sh -c` |
| `Trouble` | A regular expression for the log line worth quoting while the database starts |
| `Roles` | `Rights`, `Reserved`, and the `Entrypoint`, `Dump` and `Restore` to use with groups and logins. Nil when the engine has none |
| `Versions` | The versions a subscription may choose. Nil when there is one |

`Dump` and `Restore` connect to the database `dockerhost.DatabaseName` as the user
`dockerhost.DatabaseUser`, both `app`, with the password in `$DB_PASSWORD`.

With groups or logins, the entrypoint in `Roles` makes them each time the container
starts, from these variables:

| Variable | What it holds |
|---|---|
| `DB_GROUPS`, `DB_LOGINS` | Entries such as `shop_api=shop_owner,shop_reader`, sorted by name with a space between them |
| `DB_PASSWORD_<LOGIN>` | The password of one login, whose name is in capitals here |

The entrypoint must also drop each group and login it made before that is no longer
listed. After a request takes the last one out, the three commands in `Roles` stay in
use, with `DB_GROUPS` and `DB_LOGINS` empty. `Roles.Dump` and `Roles.Restore` must
keep the owner and the rights of everything in the database.

### Changing the version

`Versions.Input` names the input, `Default` the version of the engine's own fields,
and `Each` the others with their own image, data directory and environment.
`Tables` is a health check that prints how many tables the app's database holds. No
version reads another's data, so a change starts empty:

1. A database whose version was never set does not count its tables. A change is
   refused as `version-unchecked`. Name the version it already runs first, and the
   new one once the database is active again.
2. The change waits for a report at most six minutes old, from a healthy container
   on the newest commit.
3. With a table in the database, the change is refused as `version-holds-data`.

The count can be some minutes old. What the app writes in those minutes stays in the
old version's directory and is missing from the new one. No version change deletes
data.

### Removal and health

An unsubscribe waits until a [final backup](docker-host-apps.md#waiting-for-the-final-backup)
is uploaded, and only then removes the files. The host then removes the container
and its volume. No backup is deleted.

> [!WARNING]
> A database's removal accepts that backup whatever its age. When the removal is tried
> again much later, what the app wrote after the backup started is lost. Stop the app
> before you remove its database.

The database is present once the host has applied its files and its container runs.
A database that was active before reads unhealthy when its container stops or fails
its check, with the causes `dockerhost.DatabaseNotRunning` and
`dockerhost.DatabaseUnhealthy`. A new one waits instead, because it may restart
while it sets itself up. `container.DatabaseHealth` holds this rule for a block that
reads its own container.

### Testing a database block

`dockerhosttest.AssertDatabase(t, db)` proves what every database block must hold,
such as no published port, no password in an output, a kept volume and no removal
before the backup. Test only your engine beside it. `dockerhosttest.NewDatabase`
serves your block from a fake host, and `dockerhosttest.Create` runs one rendered
service under your local Docker.

## A web container for the whole organisation

`dockerhost.WebContainer` runs one container with a web address and one kept
folder, such as a wiki. A host runs at most one of your block.

```go
wiki := dockerhost.WebContainer{
	Block: "org-wiki", Resource: "wiki", Kind: "wiki",
	Image: image, Port: 8080, DataDir: "/srv/pages", DiskBytes: 5 << 30,
	Reports: observe.NodeReportsClient{},
}
identity, err := wiki.Land(ctx, d, dockerhost.WebContainerAsk{
	Hostname: "notes.example.org", CPUMillis: 500, MemoryBytes: 512 << 20,
	Environment: map[string]string{"WIKI_THEME": "plain"},
})
```

The request must carry an `appName`, a GitHub connection, and a requirement named
`host` of type `hetzner.docker-host`. Know these things before you fill it in:

- `Block` is your block's id, because the host names the backups by it. `Resource`
  is the resource's name in your manifest, because a removal looks it up there.
- `CPUMillis` and `MemoryBytes` must be above zero. The kit has no default for them.
- `Environment` is committed as plain text, so put no secret in it. The package has
  no way to pass one.
- `DiskBytes` never changes after the first subscribe.
- Name the image's user by number. The host looks up a named user by running `id`
  in the image, and does not start the container when that command is missing.
- The container is healthy while `/` answers below 400.

| Method | What it does |
|---|---|
| `Check(ctx, d, ask)` | Runs every check and writes nothing, for a dry run |
| `Land(ctx, d, ask)` | Runs the checks, commits the files and returns the identity to record |
| `Observe(ctx, d, causes)` | Reads the container as absent, unknown or present |
| `Remove(ctx, d)` | Waits for a final backup and then removes the files |

`Land` commits the compose file, the route, the backup command and the reservation.
The host backs the folder up every 24 hours. `causes` holds the two failures of your
catalogue type, word for word, as
[Judging a container](docker-host-apps.md#judging-a-container) shows.

`Land` writes no DNS record. In mitstack's own apps zone, call
[`apphostname.ReadClaim`](aws-and-s3.md#pointing-a-hostname-at-a-host) first, then
`Land`, then `Apply` on the claim. A person then hears at once that a hostname is
taken.

`Remove` asks for a new backup when the last one started more than three hours ago.
It keeps a directory that another subscription holds, and a route that now serves
another container. It deletes no backup. It ends when the files have left the
repository. The host deletes the folder at its next pull, which `Remove` does not
wait for.

`Observe` judges the newest report whatever its age, and does not see that another
container took over the route. The next `Land` or `Check` refuses that as `app-taken`.
While the `host` requirement names another host, `Observe` answers unknown. All four methods fail when the compose file names no
subscription. Restore that file in the host's repository to go on.

## Refusals of both

A refusal writes nothing. Return a wait or a refusal as it is.

| Class | When | For |
|---|---|---|
| `invalid-subscription`, `invalid-param` | The subscription id or an input cannot be used | both |
| `missing-github-access` | The request holds no GitHub token or owner | both |
| `host-binding` | The binding names no host, or a repository outside the connection's account | both |
| `app-taken` | Another subscription holds the directory, or for a web container its route | both |
| `host-absent`, `host-full`, `host-takes-no-backups` | The host is gone, is full, or says its backups fail | both |
| `disk-fixed` | The request asks for another disk size | both |
| `version-unchecked`, `version-holds-data` | See [Changing the version](#changing-the-version) | database |
| `untrusted-api-base` | The GitHub address is not one the kit trusts | both |
| `one-per-host` | The host already runs a container of your block | web container |
| `host-fixed` | The `host` requirement names another host than the one with the folder. Give the old host again | web container |
| `name-fixed` | `appName` differs from the name the folder is kept under | web container |
| `hostname-taken` | Another route on the host serves the hostname | web container |
| `host-release`, `host-probe` | The host holds no health probe | web container |
