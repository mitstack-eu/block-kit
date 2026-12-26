# Splitting a report into state and the rest

This page is for the author of a block whose machines write their own
[reports](node-reports.md), or that reads such reports itself. It says how a
report keeps what is judged apart from what changes at every run, and how to read
both forms.

A report can hold a `state` member with everything a health check reads. Log
lines and times stay outside it. Two reports of a machine on which nothing
happened then have the same `state`.

The drawing was read from `observe/report_state.go` and `helpers/dockerhost`.

```mermaid
flowchart LR
    machine[Cluster node or<br/>Docker host]
    state{{state}}
    rest[Everything beside it]
    judge[The kit's observers and<br/>observe.DecodeReport]
    logs[helpers/dockerhost]
    machine -- writes what<br/>is judged in --> state
    machine -- writes logs and<br/>madeAt in --> rest
    judge -- reads --> state
    judge -- reads only<br/>madeAt from --> rest
    logs -- reads --> state
    logs -- joins a container's<br/>output from --> rest
```

## Writing a report with state

```json
{
  "madeAt": "2026-10-23T09:00:00Z",
  "state": {
    "subscriptionResources": [
      {"kind": "Namespace", "name": "app-alpha", "namespace": null, "subscription": "sub-1"}
    ],
    "subscriptionResourceKinds": ["Namespace", "ServiceAccount"]
  }
}
```

1. Put every judged member in `state`, with the name and form it has without
   `state`. A cluster moves `subscriptionResources`,
   `subscriptionResourcesComplete`, `subscriptionResourceKinds` and `argocd`. A
   Docker host moves `host`.
2. Put nothing in it that changes while the machine stands still: no log, command
   output, generated name, temporary path or time.
3. Write no judged member in both places. A reader never looks at the one outside.
4. Keep `madeAt` at the top level. One inside `state` is never read.

A report without `state` is read whole. A `state` that is not an object, such as
`null`, fails the read. The name must match exactly.

## A Docker host's output

A container's `logs` and `healthCheck`, and a release command's `output`, change
at every run. They stay under `host` at the top level, in the same places:

```json
{
  "state": {"host": {
    "apps": {"shop": [
      {"container": "shop-web", "subscription": "sub_shop", "image": "ghcr.io/acme/shop@sha256:9f00", "state": "running", "health": "unhealthy"}
    ]},
    "releases": {"shop": {"subscription": "sub_shop", "container": "app-shop-release", "image": "ghcr.io/acme/shop@sha256:9f00", "exitCode": 0}}
  }},
  "host": {
    "apps": {"shop": [
      {"logs": "PHP Fatal error: Uncaught PDOException\n", "healthCheck": {"output": "curl: (7) Failed to connect to localhost port 8080"}}
    ]},
    "releases": {"shop": {"output": "Nothing to migrate.\n"}}
  }
}
```

An entry in the lower list belongs to the container at the same place in the
upper one. So write a list for every app, with one entry for each container, in
the same order:

| Mistake | What happens |
|---|---|
| A list has another length | Every read of a container fails, for every app on the host |
| An app has no list | It reads without logs, and every subscription on the host is told that the host must be upgraded, which is wrong advice |
| The order differs | **Nothing catches it.** A container is shown with another one's log |

The `state` field inside a container's entry is Docker's own word for that
container, and has nothing to do with the report's `state`.

## Reading a report in your block

`observe.DecodeReport` picks the right members in both forms and returns when the
report was made:

```go
func listMadeAfter(report observe.NodeReport, verbAt time.Time) (json.RawMessage, bool, error) {
	var body struct {
		SubscriptionResources json.RawMessage `json:"subscriptionResources"`
	}
	madeAt, err := observe.DecodeReport(report.Body, &body)
	if err != nil {
		return nil, false, fmt.Errorf("reading the node report received at %s: %w", report.ReceivedAt, err)
	}
	return body.SubscriptionResources, madeAt != nil && madeAt.After(verbAt), nil
}
```

- **The time is nil** when the report has no `madeAt`. Such a report may prove an
  object present, counted from `ReceivedAt`. It never proves one absent.
- **To keep the time in your own struct,** tag that field `json:"-"` and set it
  from the returned value. Otherwise it could take a `madeAt` from inside `state`.
- **An error** comes with no time when `state` is not an object or `madeAt` is no
  time. When only one of your fields does not fit, the time is returned beside the
  error, and the fields that fit are filled.

`DecodeReport` does not return the output beside `state`. On a Docker host, read
that with [`dockerhost.NewestReport`](docker-host-apps.md#reading-the-hosts-report)
and `report.AppContainers`.
