# Observing resources

This page is for a block author who chooses how each resource of a block is
observed. An observer is the code that asks the provider whether one resource
stands. It says what an observer may answer and lists those the kit ships.

| Your question | Page |
|---|---|
| How does the kit read a resource without an observer of mine? | [Letting the kit read a resource](observe-spec.md) |
| How do I observe something inside a cluster or on a server? | [Reading node reports](observe-node-reports.md) |
| Whose is a GitHub repository that already exists? | [Telling whose a GitHub repository is](github-ownership.md) |
| How do I find everything that a subscription holds? | [Listing what a subscription holds](list-tagged.md) |
| What does mitstack do with the answers? | [Answering a validate](answer-a-validate.md) |

## How a resource is observed

mitstack never logs in to a provider to learn how your block is doing. Its health
check is a `validate`, and your observers find the answer. A machine that nobody
can reach reports by itself. The drawing was read from `handler/declared.go`,
`observe/node_reported.go` and `internal/lifecycle/resource_drive.go` in the
platform.

```mermaid
flowchart TD
    user([User])
    mitstack[mitstack]
    handler[handler]
    observer{{Observer}}
    provider(Provider)
    machine[Server or<br/>cluster node]
    mitstack -- shows health and<br/>its cause to --> user
    machine -- sends its<br/>reports to --> mitstack
    mitstack -- checks health<br/>with a validate --> handler
    handler -- answers for<br/>each resource --> mitstack
    handler -- asks for<br/>one resource --> observer
    observer -- answers present, absent<br/>or unknown to --> handler
    observer -- reads what stands at --> provider
    observer -- reads the newest<br/>reports from --> mitstack
```

## What an observer answers

An observer is a `handler.Observer` with one method, `ObserveResource(ctx, ref)`.
It asks the provider each time and never answers from memory, because a resource
can vanish behind your block's back.

`ref` is a `contract.ResourceRef`:

| Field | What it holds |
|---|---|
| Name and type | The resource's own. A [member of a `many` entry](requirements-and-resources.md#a-varying-number-of-one-resource) has its full name, such as `cloud-worker/fsn1-1`, and is read by the entry's observer |
| `Identity` | The values that address it at the provider, such as `{"instanceId": "i-0abc"}`: those `EnsureResources` just reported, else those mitstack recorded, else none |
| `Desired` | [The request](request-and-answer.md) |
| `Unsubscribing` | `true` when the read must prove the resource gone, after `Delete` or for a resource an upgrade dropped |

It returns a `contract.Observation`:

| Field | Read beside | What it holds |
|---|---|---|
| `State` | Always | `Present`, `Absent`, or `Unknown` when you cannot tell, such as while a server boots |
| `Outputs`, `SecretOutputs` | `Present` | The values the type declares. The secret ones stay out of mitstack's records |
| `Identity` | Any state | The identity you read it by. Without one, the handler keeps the one it gave you. One that holds a secret of the request is refused |
| `StatusDetail` | Any other state | A short reason for people |
| `Unhealthy` | `Present` | [It stands but fails](#a-resource-that-stands-but-fails) |
| `Removing` | `Present` | [What a removal waits on](#a-resource-being-removed) |
| `WaitingOnPerson` | `Unknown` | [What a person must do](#a-resource-waiting-on-a-person) |
| `CatchingUp` | `Unknown` | [When a change should be done](#a-resource-catching-up-with-a-change) |
| `Redrive` | `Unknown` | [Asks for another subscribe](waits.md#work-that-outlasts-one-call) |
| `Findings` | A `validate` | [What the block will do for the app, and what stops it](validate-answers.md) |

**Answer `Present` only when another block can use the resource.** mitstack starts
the blocks that need it on the first `Present`.

The handler removes the request's secrets from every text above.
`kittest.AssertBlock` fails a field beside the wrong state, or one whose text is
blank.

## In-between states

### A resource that stands but fails

Set `Unhealthy` for a volume that is stuck, for example:

```go
return contract.Observation{State: contract.Present, Outputs: outputs,
	Unhealthy: &contract.Unhealthy{
		Cause:  "the volume is still creating, attaching or detaching",
		Detail: "the volume has been attaching for two hours",
	}}, nil
```

`Cause` is copied word for word from the type's `failures` in your
[type snapshot](manifest.md#the-type-snapshot), and `Detail` is one sentence on
what you saw. When a cause is not in the snapshot, or your block sets no
`Config.Types`, the handler removes secrets from it too, which can change its
words.

mitstack shows the failure and still counts the resource as present. A health
check that finds it on an active subscription also makes mitstack send the
`subscribe` again, once for each new cause. It sends no further one until the
cause changes or a later check reads healthy. So keep a time or a count that
changes in `Detail`, never in `Cause`. A subscription that runs an older version
than the catalog waits for the user's Update instead.

### A resource being removed

Some removals outlast a call, such as a pull request that deletes files. Until it
is merged, answer `Present` with what the removal waits on:

```go
return contract.Observation{State: contract.Present,
	Removing: &contract.Removing{
		WaitsOn: "pull request https://github.com/acme/weather/pull/4 to pass its checks",
	}}, nil
```

mitstack then knows that the removal is moving and keeps waiting. Without it, a
stuck removal looks the same.

### A resource waiting on a person

When only a person can move it on, say what they do and where:

```go
return contract.Observation{State: contract.Unknown,
	WaitingOnPerson: &contract.WaitingOnPerson{
		Action: "approve pull request #4 at https://github.com/acme/weather/pull/4",
	}}, nil
```

mitstack shows `Action` as the status of the resource and the subscription. The
subscription stays `provisioning`, and its
[`settleBudget`](manifest.md#the-lifecycle-keys) does not run out meanwhile. Stop
setting the field once the person has acted or no longer can. The budget then
starts again. When the wait can never end well, return `handler.Refuse`.

### A resource catching up with a change

Some resources follow a change after a known time. A container on a Docker host,
for example, runs the old commit until the host has pulled the new one:

```go
return contract.Observation{State: contract.Unknown,
	StatusDetail: "the host has not yet synced main's head " + head,
	CatchingUp:   &contract.CatchingUp{Since: committed, By: committed.Add(dockerhost.CatchUpBound)},
}, nil
```

`Since` is when the change was made. `By` is when it should be done, and must be
later. Take it from the provider's documented times, never from a guess.

| The health check runs | The resource reads | The app's part reads |
|---|---|---|
| Before `By` | `pending` | `deploying`, with the time in `By` |
| At `By` or later | `failed` | `unhealthy`, stalled since `Since` |

Only a health check reads the field. A `subscribe` or an `upgrade` treats the
answer as any `Unknown`, and its `settleBudget` runs on. A resource that fails
while it catches up answers `Present` with `Unhealthy`.
[Reading the host's report](docker-host-apps.md#reading-the-hosts-report) shows
the complete case.

## The observers the kit ships

Each is a struct whose `API` field takes a small interface that you implement
over your own provider client. `observe.HetznerFirewall`, for example, needs only
`FirewallExists`.

| Observer | Type | Identity keys | What it reports |
|---|---|---|---|
| `EC2Instance` | `aws.ec2-instance` | `instanceId` | Present when running, absent when terminated or missing. Gives `hostId`, `execKind`, `execTarget`, `publicIp` and `cloud.region` |
| `EgressProxy` | `aws.egress-proxy` | `instanceId` | The same, without outputs |
| `S3Bucket`, `VPC`, `SecurityGroup`, `SSMAssociation` | `aws.s3-bucket`, `aws.vpc`, `aws.security-group`, `aws.ssm-association` | `bucket`, `vpcId`, `groupId`, `associationId` | Whether it exists |
| `EBSVolume` | `aws.ebs-volume` | `volumeId` | Present when available or in use |
| `IAMRole` | `aws.iam-role` | `roleName` | `roleArn`, as a secret output |
| `Route53Record` | `aws.route53-record` | `hostedZoneId`, `recordName` | `appHostname`, and `appUrl` with `https` |
| `EC2Container` | `aws.ec2-container` | `instanceId`, `container` | The container's state, read from the instance's Docker |
| `EC2PostgresDatabase` | `aws.ec2-postgres-database` | `instanceId`, `container` | Present once `pg_isready` answers. Gives `dbName` when the identity has `database` |
| `HetznerServer` | `hetzner.server` | `serverId` | Present when running. Gives `hostId`, `execKind`, `execTarget` and `cloud.region` |
| `HetznerPrimaryIP` | `hetzner.primary-ip` | `primaryIpId` | `publicIp` |
| `HetznerFirewall`, `HetznerNetwork` | `hetzner.firewall`, `hetzner.network` | `firewallId`, `networkId` | Whether it exists |
| `GitHubRepository` | `github.repository` | `repo` | `repo`, the full name |
| `GitHubCommit` | `github.commit` | `repo`, `sha` | `sourceSha`, and `sourceBranch` when the identity has `branch` |
| `NodeReported` | Something inside a cluster, such as `kubernetes.namespace` | `kind`, `name` | [What the node reports say](observe-node-reports.md) |

`EC2Container` and `EC2PostgresDatabase` run a short script on the instance
through a `HostCommander`, which you implement, for example over
`helpers/hostexec`. They answer absent only when Docker itself says there is no
such container. A script that exits with an error is an error. A block that
provides a database reports the type's other outputs from an observer of its own.

### When the identity is empty

A create that failed may never have reported an identity. Every shared observer
then answers `Unknown` without a call to the provider. An `unsubscribe` must still
learn what stands. So while `Unsubscribing` is true, the observers below look for
an object with the subscription's tag. They answer `Present` with its identity,
`Absent` when nothing has the tag, or an error when the listing fails.

| Observers | What your API must also implement |
|---|---|
| `S3Bucket`, `VPC`, `SecurityGroup`, `EBSVolume`, `IAMRole` | `AWSTaggingAPI` |
| `EC2Instance`, `EgressProxy` | `AWSTaggingAPI` and `AWSRoleTaggingAPI`. Your block tags its egress proxy `mitstack:role=egress-proxy`, so that neither is taken for the other |
| `SSMAssociation` | `AWSTaggingAPI` and `SSMAssociationsAPI`. It reads the associations of each tagged document, and stays present while one remains |
| `EC2Container` | Nothing. Your block labels the container `mitstack:subscription`, and the observer reads the instance bound to the `aws.ec2-instance` requirement. No binding means `Unknown` |
| `HetznerServer`, `HetznerPrimaryIP`, `HetznerNetwork`, `HetznerFirewall` | `HetznerLabelAPI` |
| `GitHubRepository` | Every `GitHubTagAPI` method except `MainFile` |
| `GitHubCommit` | The same, with `Commits` setting `SHA`. It takes the newest commit whose message ends with the trailer `Mitstack-Subscription: <subscription id>`, and ignores the co-author lines that GitHub may add below it. It reads repositories with the subscription's topic before bound ones |

Without the extra API they stay `Unknown`. So do `Route53Record` and
`NodeReported`, because no provider can list their objects by subscription. The
role and association reads run with every AWS tag listing, so an error in one also
fails the lookup of another type.

Do the same in an observer of your own: with `Unsubscribing` true and no
identity, search by tag, and answer absent when nothing is found.

### Observing a type that carries an observe spec

Some types in the snapshot have an `observeSpec`. You write no observer for them:
set `Config.KitObserver`, and
[the kit reads the resource](observe-spec.md).

### Observing a resource the platform cannot reach

A resource inside a cluster is read from the reports that its nodes send.
[Reading node reports](observe-node-reports.md) shows how, with
`observe.NodeReported`.

## Counting only fresh reports

A report made before a call says nothing about what that call did. `d.VerbAt` is
the time from which a report counts, and every reader of the kit uses it.

| The call | What `VerbAt` holds |
|---|---|
| `subscribe`, `upgrade`, `unsubscribe` | The moment your `EnsureResources` or `Delete` returned |
| A `validate`, or a snapshot sent again | The time that mitstack sends as `settlesAt`, which belongs to the call being checked |
| No such time | When the request was made |

## Telling whose a GitHub repository is

A block that creates a repository can meet one with the same name.
[Telling whose a GitHub repository is](github-ownership.md) says how
`ghapi.ReadMarks` decides whether you may write to it or delete it.
