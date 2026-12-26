# Reading node reports

This page is for a block author whose resource is inside a cluster that mitstack
cannot reach, such as a Kubernetes namespace. Each node sends mitstack a signed
report, and `observe.NodeReported` finds your resource in the newest one.
[Signing and sending a server's report](node-reports.md) is about the sending
side.

## How a report proves a resource

The drawing was read from `observe/node_reported.go` and the platform's
`internal/http/cluster_enrolments.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant N as Cluster node
    participant M as mitstack
    participant O as observe.NodeReported
    N->>M: enrol once
    loop every few minutes
        N->>M: signed report of what it finds
    end
    M->>O: observe the resource
    O->>M: read the cluster's reports
    alt mitstack answers
        M-->>O: up to 50 reports, and when the first node enrolled
        O-->>M: present or absent by the newest that counts, or unknown when none does
    else the request fails or takes over ten seconds
        M--xO: an error
        O-->>M: an error
    end
```

A report counts when it was made after [the call](observe.md#counting-only-fresh-reports).
Its `madeAt` tells when, or the time mitstack received it when it has none.

## Observing an object

```go
observe.NodeReported{API: observe.NodeReportsClient{}}
```

`NodeReportsClient` reads the reports from mitstack with the token of the request,
so you write no client. The resource's identity says what to look for:

| Identity key | What it holds |
|---|---|
| `kind`, `name` | The object, with `kind` exactly as the report writes it, such as `Namespace` |
| `namespace` | Its namespace, when it has one |
| `clusterSubscription` | The subscription whose cluster reports. Without it, the observing subscription's own |
| `argocdApplication` | [The Application that applies it](#an-object-that-argo-cd-applied), for an object the node may not read |

An object counts only when it carries the observing subscription's id, which your
block puts on it as a label. A report lists such objects:

```json
{
  "madeAt": "2026-10-23T09:00:00Z",
  "subscriptionResources": [
    {"kind": "Namespace", "name": "app-alpha", "namespace": null, "subscription": "sub-1"}
  ],
  "subscriptionResourceKinds": ["Namespace", "ServiceAccount"]
}
```

| The newest report that counts | Answer |
|---|---|
| Lists the object | Present |
| Has a `madeAt`, read every object of that `kind`, and does not list this one | Absent |
| Anything else | Unknown |

A node says what it read in full with `subscriptionResourceKinds`, or with
`"subscriptionResourcesComplete": true` for everything. So an object that the node
may not read never seems absent.

`NodeReported` reports presence, identity and Argo CD's health. Other outputs that
the type requires come from an observer of your own.

## An object that Argo CD applied

Argo CD is the program that applies a cluster's Git repositories. A node may not
read a Secret, but Argo CD lists what each of its Applications applied. Set
`argocdApplication` in the identity to read that list. `kind` is then written as
`kubectl` does, in lowercase with the API group behind it, such as `secret` or
`role.rbac.authorization.k8s.io`.

The report has the list under `argocd.applications`:

```json
{"name": "repository-credentials", "health": "Degraded", "sync": "Synced", "revision": "9ee9b7e2", "resources": [
  {"group": "", "kind": "Secret", "namespace": "argocd", "name": "app-repository-alpha", "sync": "Synced", "health": null},
  {"group": "bitnami.com", "kind": "SealedSecret", "namespace": "argocd", "name": "app-repository-alpha", "sync": "Synced",
    "health": "Degraded", "message": "no key could decrypt secret (url)"}
]}
```

An object in the list is present. One that is not in it is absent only when the
report has a `madeAt` and the Application reads `Synced`. Anything else is
unknown.

### Its health

`ObserveHealth` gives the observation together with Argo CD's own verdict on that
one object:

```go
obs, health, err := observe.NodeReported{API: observe.NodeReportsClient{}}.ObserveHealth(ctx, ref)
```

| In the report | `health.Status` | `health.Message` |
|---|---|---|
| A status, such as `Degraded` | That status | Argo CD's message, if any |
| `"health": null`, since Argo CD does not judge such an object | Empty | Empty |
| No `health`, or the object is absent or unknown | `observe.HealthUnknown` | Empty |

### A whole Application

```go
app, why, err := observe.NodeReported{API: observe.NodeReportsClient{}}.ArgoCDApplication(ctx, d, cluster, "app-alpha")
```

`why` is empty when the report shows the Application, and else says why not.
[The kit's GitOps check](gitops.md#how-a-gitops-block-judges-its-deploy) uses
this call.

| Field | What it holds |
|---|---|
| `Name`, `Sync` | The Application's own |
| `Revision` | The commit Argo CD last compared with. Empty before the first comparison, and with several sources |
| `RevisionUnread` | `true` when the report says nothing about a revision |
| `Objects` | Each applied object with its `Group`, `Kind`, `Namespace`, `Name`, `Sync` and `Health`, or nil when the report has no list |

## When no report counts

The answer is unknown, and its text helps you look in the right place:

| The text ends with | Look at |
|---|---|
| `no node report made since the verb has arrived, and cluster subscription "sub-1" has enrolled no node with the platform` | The node's boot, and the call by which it registers with mitstack |
| `…, though cluster subscription "sub-1" enrolled a node at 2026-10-07T11:00:00Z` | The node's reporting |
| `no node report made since the verb has arrived` alone | Either. The API that you passed does not read enrolments |

## Reading only the newest reports

mitstack keeps up to 50 reports of a subscription, and reading all of a large
cluster's takes seconds. Ask for fewer:

```go
observe.NodeReported{API: observe.NodeReportsClient{}, Newest: 2}
```

- **From 2 to 50**, the answer is the same as with every report, as long as the
  cluster's clock does not run ahead. The kit reads all of them when an older
  arrival could have been made later.
- **With 1** it cannot tell, so use it only when reports arrive in the order they
  were made.
- **An API of your own** needs `observe.NewestClusterReportsAPI`, or it is asked
  for everything.

To judge reports yourself, call `NodeReportsClient.NewestClusterReports`, and read
each with [`observe.DecodeReport`](report-state.md#reading-a-report-in-your-block).

### Counting only signed reports

Each report has a `Verdict` from mitstack, such as
`{"reportSignature":{"status":"signed"}}`. `NodeReported` does not look at it. To
count only signed ones, embed `NodeReportsClient` in an API of your own that
leaves the others out. Do so in both `NewestClusterReports` and `ClusterReports`,
because the kit calls the second when it reads every report.
