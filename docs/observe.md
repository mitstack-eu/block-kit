# Observing resources with the observe package

This page is for a block author choosing how each of a block's resources is
observed. An observer is the code that asks the provider whether one resource
stands, and the handler calls one for each declared resource on every
lifecycle call. The kit's `observe` package ships observers for common
resource types and the listers that find everything a subscription holds at a
provider, and this page covers both.

## What an observer answers

An observer is a `handler.Observer`, with one method,
`ObserveResource(ctx, ref)`. It asks the provider what stands right now and
never answers from what an ensure remembered, because a resource can vanish
behind the block's back. It returns a `contract.Observation`:

| Field | What it holds |
|---|---|
| `State` | `contract.Present`, `contract.Absent`, or `contract.Unknown` when this observation cannot tell, such as while a server is still booting |
| `Outputs` | The values the resource's type declares, such as a host's `publicIp`, which other blocks of the app may read |
| `SecretOutputs` | The outputs the type marks secret, which the handler keeps out of the engine's records |
| `StatusDetail` | A short reason, shown to people, for a state other than present |
| `Identity` | The values the observer read the resource by. Nil keeps the identity it was handed, and one holding a request secret is refused |
| `Redrive` | Read only beside `Unknown`, as [Serving lifecycle calls](handler.md#work-that-outlasts-one-call) explains |
| `Unhealthy` | Read only beside `Present`: the failure a resource that stands still meets, as [the next section](#a-resource-that-stands-but-fails) explains |
| `Degraded` | Read only beside `Present`: what needs attention about a resource that works, as [A resource that works but needs attention](#a-resource-that-works-but-needs-attention) explains |
| `Removing` | Read only beside `Present`: what a removal under way waits on, as [A resource being removed](#a-resource-being-removed) explains |
| `WaitingOnPerson` | Read only beside `Unknown`: what a person must do before the resource can move on, as [A resource waiting on a person](#a-resource-waiting-on-a-person) explains |
| `CatchingUp` | Read only beside `Unknown`: when a change the resource is moving to was made, and when it should be done, as [A resource catching up with a change](#a-resource-catching-up-with-a-change) explains |
| `OperatorMessage` | Read only beside `Present`: one message for the user about a resource that works, as [A message for the user](#a-message-for-the-user) explains |
| `Findings` | Read only on a `validate`: what the block will do for the app and what stops it, as [the README](../README.md#what-a-validate-tells-a-builder) explains |

The `contract.ResourceRef` an observer receives carries the resource's name,
its type, its identity and the call's `contract.Desired`. Its `Unsubscribing`
field is true only when the handler observes the resource to prove it absent
after an unsubscribe's delete. Its `StateMessage` field holds what a program on
a user's machine last reported about the resource, as [A resource with a state
message](#a-resource-with-a-state-message) explains. A resource's identity
is the set of values that address it at the provider, such as
`{"instanceId": "i-0abc"}`, which `EnsureResources` reported when it created
the resource. Every shared observer answers `Unknown` without calling the
provider when the identity lacks the key it needs, and reports that identity
on a present answer.

An identity lacks its key after a create that failed before it reported one.
While `Unsubscribing` is true, the observers for `aws.s3-bucket`, `aws.vpc`,
`aws.security-group`, `aws.ec2-instance`, `aws.ebs-volume`, `aws.iam-role`,
`hetzner.server`, `hetzner.primary-ip`, `hetzner.network`, `hetzner.firewall`
and `github.repository` then list what carries the subscription's id, when the
observer's API also implements `AWSTaggingAPI`, `HetznerLabelAPI` or every
`GitHubTagAPI` method but `MainFile`. A list that finds an object of the type
answers `Present` with that object's identity, a list that finds none answers
`Absent`, and a failed list returns its error.

These observers read a convention the block sets on the objects it creates, and `EC2Instance` shares it so it can leave out the egress proxy.

| Observer | Convention | Extra API it needs |
|---|---|---|
| `EC2Instance`, `EgressProxy` | The block tags the egress proxy instance `mitstack:role=egress-proxy` (`AWSRoleTag`, `AWSRoleEgressProxy`). `EC2Instance` never resolves to that instance. | `AWSRoleTaggingAPI` beside `AWSTaggingAPI` |
| `SSMAssociation` | The observer lists the associations that run each SSM document the subscription tagged. One row reads `Present` while any of them remains, so it can wait on a sibling's association. | `SSMAssociationsAPI` beside `AWSTaggingAPI` |
| `EC2Container` | The container carries the label `mitstack:subscription` (`ContainerSubscriptionLabel`). The observer reads the labelled containers, stopped ones included, on the instance the subscription's `aws.ec2-instance` requirement is bound to, which `Desired.Bindings` records. | None, and no binding means `Unknown` |
| `GitHubCommit` | The last paragraph of the commit message holds the trailer line `Mitstack-Subscription: <subscription id>` (`GitHubSubscriptionTrailer`), not counting a paragraph of `Co-authored-by:` lines, or the `---------` line before one, that GitHub adds after it. The observer takes the newest such commit of the first repository carrying it, topic-tagged repositories before bound ones. | Every `GitHubTagAPI` method but `MainFile`, with `Commits` setting `SHA` |

The role read and the association read run with every tag listing, so a failing association read also fails the lookup of an unrelated type, with an error and never an absent answer.
Without the extra API, or without a bound instance, these observers answer
`Unknown` as before. `Route53Record` and `NodeReported` answer `Unknown` for an
identity without its key, since the provider has no list that names their
objects by subscription: a block derives the record name from its own zone, and
the name and type of the cluster object from its own app.

## A resource that stands but fails

A resource can stand and still fail, such as a volume stuck attaching. Its
observer answers `Present` and sets `Unhealthy` to a `contract.Unhealthy`.
Write its `Cause` as one sentence in your block's own words, saying what is
wrong. Put the values the observer saw, such as a time or a count, in its
`Detail`. The cause then reads the same for as long as the failure lasts:

```go
return contract.Observation{State: contract.Present, Outputs: outputs,
	Unhealthy: &contract.Unhealthy{
		Cause:  "the volume is still creating, attaching or detaching",
		Detail: "the volume has been attaching for two hours",
	}}, nil
```

The engine still reads the resource present, and the platform shows the cause
and the detail. When a health check finds the resource unhealthy, the platform
can send the block's subscribe again, so your `Ensure` gets the chance to
repair it.

A new cause needs no change to the resource's catalogue type. The handler
scrubs the request's secrets, and the secret outputs and own secrets of the
same observation, from every `Detail` and from every `Cause` but one: a cause
the type lists under `failures` in the snapshot you pass as `Config.Types`.
That cause stays whole, so an app secret such as `container` cannot rewrite
the cause `container-not-running`.

`kittest.AssertBlock` fails any cause beside a state other than present. It
passes a cause the type lists in every other respect, and fails an unlisted
one that:

- is blank;
- is longer than 256 characters;
- holds a line break or another control character;
- holds a secret, which it finds by the `[REDACTED]` the handler put in its
  place.

## A resource that works but needs attention

A resource can do its work while something about it needs a person. Its
observer then answers `Present` and sets `Degraded` to a `contract.Degraded`,
with the cause and one sentence on what the observer saw:

```go
return contract.Observation{State: contract.Present, Outputs: outputs,
	Degraded: &contract.Degraded{
		Cause:  "the newest change to the files did not merge",
		Detail: "pull request 4 has waited on a failed check for two days",
	}}, nil
```

`Unhealthy` and `Degraded` give the resource its colour on mitstack:

| Colour | Field | Meaning | Example |
|---|---|---|---|
| Red | `Unhealthy` | The resource cannot be used | An app's container has stopped, so its address answers nothing |
| Orange | `Degraded` | The resource works, and something needs attention | The files of a repository are in place, but the newest change to them did not merge |

The platform starts no repair for an orange resource. So when your block's
next subscribe would fix the cause, set `Unhealthy`, even if the resource
still works. Keep `Degraded` for a cause that a subscribe cannot fix. When an
observation sets both, the handler passes both on and the platform shows red.

Write the cause and the detail of a `Degraded` by the same rules. The handler
scrubs both as it does those of `Unhealthy`, and `kittest.AssertBlock` fails
the same causes. It also fails a `Degraded` whose `Detail` is blank.

## A message for the user

A block can work while its user should still know something about it. Your
observer then puts one message beside its answer with `observe.WithMessage`,
which every operator uses, so no operator builds the message's JSON itself:

```go
return observe.WithMessage(contract.Observation{State: contract.Present, Outputs: outputs},
	contract.OperatorMessage{
		Title:   "A new pipeline version waits for your review",
		Text:    "Your pipeline runs as before. Merge the pull request to get the new version.",
		Link:    &contract.MessageLink{URL: "https://github.com/acme/weather/pull/4", Label: "Open the pull request"},
		WhoActs: contract.UserActs,
	})
```

The message has four fields:

| Field | What it holds |
|---|---|
| `Title` | What is going on, in one line of at most 256 characters |
| `Text` | What it means for the user and what happens next, in plain sentences |
| `Link` | Where the user looks or acts, as an `https` address and the words the link shows. Leave it nil when there is nowhere to go |
| `WhoActs` | `contract.MitstackActs` when your operator does the rest itself, or `contract.UserActs` when the user has to do something |

Three fields of an observation can name something a person must do. Pick one by
what the resource is doing:

| The resource | Field | State |
|---|---|---|
| Works, nothing is wrong, and the user should know or do something | `OperatorMessage` | `Present` |
| Works, but something about it is wrong | `Degraded` | `Present` |
| Cannot move on until a person acts | `WaitingOnPerson` | `Unknown` |

A message changes no state. The platform shows it until a check answers without
it, so send it on every check for as long as it is true. With
`contract.UserActs` the platform shows that the block needs the user, and
starts no repair. When the resource is also `Unhealthy`, the platform shows the
failure.

`observe.WithMessage` leaves an observation that is not present without the
message. It returns an error when the title, the text or the link's label is
blank, when `WhoActs` is neither value, or when the link is not an `https`
address. The handler refuses the same messages beside a present resource, and
cuts the secrets named in
[A resource that stands but fails](#a-resource-that-stands-but-fails) from the
title, the text and the link, in the forms an address writes them too. A link
that the cut breaks is left out, and the message goes without it.
`kittest.AssertBlock` fails a message that held such a secret, one beside any
state but `Present`, and a title that is too long or not one line.

## A resource with a state message

A program on a user's machine can tell mitstack how a resource is doing the
moment that changes, such as "the container `web` exited with code 1". mitstack
keeps the newest of these state messages for each resource, and its next check,
a validate, can carry it to your operator. Your observer finds it in the
`StateMessage` field of its `contract.ResourceRef`. The field is nil when the
check carries no message for that resource.

A message is a hint about what to look at, and your observer still decides the
answer. The message can be older than what your observer read, and it can be
about an image that an Update has since replaced. So read it with
`NewerMessage`, and compare the order it was judged against:

```go
func (b *block) ObserveResource(ctx context.Context, r contract.ResourceRef) (contract.Observation, error) {
	obs, readAt := b.lastRead(r.Identity["container"])
	m, ok := r.NewerMessage(readAt)
	if ok && obs.State == contract.Present && m.State == contract.StateDown && m.JudgedAgainst == r.Desired.Params["image"] {
		obs.Unhealthy = &contract.Unhealthy{Cause: "the container has stopped", Detail: m.Reason}
	}
	return obs, nil
}
```

Here `lastRead` is your own code. It answers what your operator last read of
the container, which is `Unknown` before its first read, and when it read that.
Say it read the container at 12:00 and the message is from 12:05.
`NewerMessage` then answers the message, and the resource reads unhealthy with
the message's reason. For a message from 11:55 it answers false, because your
operator's own read is newer.

A check that settles a subscribe or an upgrade can carry a message from before
that call. `r.Desired.ReadOnly` is false on such a check. Then pass
`NewerMessage` the later of your read's time and `r.Desired.VerbAt`, the time
the call began, so what the program saw before the call never counts against
its result.

A `contract.StateMessage` has these fields:

| Field | What it holds |
|---|---|
| `Subscription`, `Resource` | The subscription's id and the resource's name in your manifest, or `<name>/<key>` for one member of an entry marked `many` |
| `State` | `StateOK`, `StateDegraded`, `StateDown` or `StateChanging`. Treat any other word as no message |
| `Reason` | What the program saw, in one short sentence. It can be empty when the state is `StateOK` |
| `At` | When the program saw it, by the clock of its own machine |
| `JudgedAgainst` | The order the program compared the resource with, such as an image digest, in the form your operator gave the program. When the program names none it is empty, and only the time tells you whether the message still counts |

The handler gives an observer only a message that names its own resource and
its own subscription. It leaves out a message that it cannot read, or that
names no subscription, resource, state or time. Your operator's log then says
how many were left out, and the check runs as if they were never sent. An
observer that runs after a subscribe, an upgrade or an unsubscribe never gets a
message, and neither does one that is asked whether a removed resource is gone.

## A resource being removed

A removal can outlast one call. A block that removes its files from an app's
repository, for example, opens a pull request that deletes them, and the files
are gone only once that pull request's checks pass and it merges. While the
resource still stands, its observer answers `Present` and sets `Removing` to a
`contract.Removing`, whose `WaitsOn` says in plain words what the removal
waits on:

```go
return contract.Observation{State: contract.Present,
	Removing: &contract.Removing{
		WaitsOn: "pull request https://github.com/acme/weather/pull/4 to pass its managed-ci check",
	}}, nil
```

Without `Removing`, a resource that still stands after an unsubscribe looks
the same whether its removal is moving or stuck. With it, the answer says the
removal is moving and names what it waits on, so the platform can keep
waiting rather than give up on the removal. A resource that answers `Absent`
is gone and carries no `Removing`, and an answer without it reads as before.
The handler scrubs request secrets from `WaitsOn`, and `kittest.AssertBlock`
fails a `Removing` beside any state but `Present`, or one whose `WaitsOn` is
blank.

## A resource waiting on a person

A resource can wait on someone for as long as they take. A pull request the
repository's own rule keeps open until a reviewer approves it is one example.
Its observer answers `Unknown` and sets `WaitingOnPerson` to a
`contract.WaitingOnPerson`, whose `Action` says in plain words what the person
does and where:

```go
return contract.Observation{State: contract.Unknown,
	WaitingOnPerson: &contract.WaitingOnPerson{
		Action: "approve pull request #4 at https://github.com/acme/weather/pull/4",
	}}, nil
```

While any resource answers this, the subscription keeps the status
`provisioning`, the platform's word for a subscription still being set up. Its
[`settleBudget`](manifest.md#the-lifecycle-keys), how long the platform keeps
waiting after a call, does not run out. The platform shows `Action` as the
status of the resource and of the subscription, in place of `StatusDetail`, so
`Action` alone is enough.

Stop setting the field when the person has acted, or can no longer act because
they closed the pull request, for example. Then answer the state the resource is
in, which is `Unknown` with a `StatusDetail` while the work goes on. The budget
starts again at that answer, so a block that then hangs still fails on its
budget. When the wait can never end well, return a `handler.Refuse` error from
the observer, which fails the subscription with your words.

The handler scrubs request secrets from `Action`, and `kittest.AssertBlock`
fails a `WaitingOnPerson` beside any state but `Unknown`, or one whose `Action`
is blank.

## A resource catching up with a change

Some resources take a known time to follow a change already made. An app's
container on a Docker host is one. A Docker host is a server the
hcloud-docker-host block sets up to run apps in Docker containers. That block
keeps a Git repository for the host, with each app's compose files in a folder
named for the app.

The host runs an agent that pulls the main branch of that repository every
minute. After a commit to its main changes an app's files, the container keeps
running the commit before until the agent has pulled the new one and started
it. The host's node report, the signed status it sends the platform every five
minutes, names the commit the agent last synced.

While the resource catches up, the observer answers `Unknown` and sets
`CatchingUp` to a `contract.CatchingUp`, whose two fields are each a
`time.Time`. `Since` is when the change was committed. `By` is when the
resource should have caught up, and it must be later than `Since`.

docker-app-slice, the block that places one app on a Docker host, sets the
field this way. It reads `head`, the commit main points at, with
`ghapi.Client.HeadCommit`, and `synced` from the host's newest node report.
When the two differ and the app's own files differ between them, the app is
catching up. `ghapi.Client.CommittedAt` then returns when `head` was
committed, and the bound comes from the kit's `helpers/dockerhost` package:

```go
if synced == head || !appFilesDiffer {
	return contract.Observation{State: contract.Present}, nil
}
committed, err := client.CommittedAt(ctx, "acme/acme-docker-host", head)
if err != nil {
	return contract.Observation{State: contract.Unknown, StatusDetail: "when main's head was committed cannot be read"}, nil
}
return contract.Observation{State: contract.Unknown,
	StatusDetail: "the host has not yet synced main's head " + head,
	CatchingUp:   &contract.CatchingUp{Since: committed, By: committed.Add(dockerhost.CatchUpBound)},
}, nil
```

Only the platform's scheduled health check reads the field. A part is one
block an app subscribes to, and a running part is one whose subscribe has
finished. The health check runs every resource's observer for each running
part. A subscribe or an upgrade, including its wait after the call for the
resource to be in place, reads the answer as any other `Unknown`. Its
[`settleBudget`](manifest.md#the-lifecycle-keys), how long the platform keeps
waiting after a call, runs as before.

The platform sets both readings below by comparing the time its check runs
with `By`. The console, the platform's web pages for an app, shows them on the
part:

| When the check runs | The resource's check reads | The part's health reads |
|---|---|---|
| Before `By` | `pending`, still catching up | `deploying`, a change on its way while the one before keeps serving, and the console shows the time `By` names |
| At `By` or after | `failed` | `unhealthy`, broken until someone acts, with a reason naming `Since`, such as `resource "container" stalled since 2026-11-18T00:23:41Z` |

A pending check beside a failed one reads `unhealthy`, naming the failed check.

Take `By` from the provider's documented timings, never from a guess. For a
Docker host that is `dockerhost.CatchUpBound`, which
[How long a host takes to run a commit](helpers.md#how-long-a-host-takes-to-run-a-commit)
explains. An observer that never sets the field is read as before. One that
sees the resource fail while it catches up, such as a container that exited,
answers `Present` with `Unhealthy` instead, and the platform reads that
failure.

## The observers the kit ships

Each shared observer is a struct whose `API` field holds a small interface you
implement over your own provider client. `observe.HetznerFirewall`, for
example, needs only `FirewallExists(ctx, d, firewallID)`, which the example
block's Hetzner client implements in a few lines.

| Observer | Type it observes | Identity keys | What it reports |
|---|---|---|---|
| `EC2Instance` | `aws.ec2-instance` | `instanceId` | Present when running, absent when terminated or missing, with `hostId`, `execKind`, `execTarget`, `publicIp` and `cloud.region` |
| `EgressProxy` | `aws.egress-proxy` | `instanceId` | As `EC2Instance`, with no outputs |
| `S3Bucket`, `VPC`, `SecurityGroup`, `SSMAssociation` | `aws.s3-bucket`, `aws.vpc`, `aws.security-group`, `aws.ssm-association` | `bucket`, `vpcId`, `groupId`, `associationId` | Whether it exists |
| `EBSVolume` | `aws.ebs-volume` | `volumeId` | Present when available or in use, absent when deleted or missing |
| `IAMRole` | `aws.iam-role` | `roleName` | `roleArn`, as a secret output, because the type marks it secret |
| `Route53Record` | `aws.route53-record` | `hostedZoneId`, `recordName` | `appHostname` and its `https` `appUrl` |
| `EC2Container` | `aws.ec2-container` | `instanceId`, `container` | The container's state, read from the instance's Docker |
| `EC2PostgresDatabase` | `aws.ec2-postgres-database` | `instanceId`, `container` | Present once the container's `pg_isready` answers, with `dbName` when the identity holds `database` |
| `HetznerServer` | `hetzner.server` | `serverId` | Present when running, with `hostId`, `execKind`, `execTarget` and `cloud.region` |
| `HetznerPrimaryIP` | `hetzner.primary-ip` | `primaryIpId` | `publicIp` |
| `HetznerFirewall`, `HetznerNetwork` | `hetzner.firewall`, `hetzner.network` | `firewallId`, `networkId` | Whether it exists |
| `GitHubRepository` | `github.repository` | `repo` | `repo`, the repository's full name |
| `GitHubCommit` | `github.commit` | `repo`, `sha` | `sourceSha`, and `sourceBranch` when the identity holds a `branch` |
| `NodeReported` | A resource the platform cannot reach, such as `kubernetes.namespace` | `kind`, `name`, and `argocdApplication` for an object Argo CD applied | Presence from the cluster's node reports, and Argo CD's health of an object it applied through `ObserveHealth`, as below |
| `FactReported` | The same resources as `NodeReported` | The same | What `NodeReported` answers, from the cluster's facts, as [Reading one fact of a cluster or a host](#reading-one-fact-of-a-cluster-or-a-host) describes |

`EC2Container` runs a short probe script on the instance through a
`HostCommander`, the interface you implement to run a script on an EC2
instance and return its output, such as one built on `helpers/hostexec`. It
reports a container absent only when Docker answers that no such container
exists, and empty output is unknown. A script that exits nonzero is an error.

`EC2PostgresDatabase` runs its probe the same way. The probe prints
`PRESENT=1`, `PRESENT=0` when Docker answers without the container, or
`PRESENT=unknown` when Docker does not answer, and for a present container it
then prints `READY=` and the exit status of `pg_isready`. The database is
present once `READY=0`, absent on `PRESENT=0`, and otherwise unknown. It
reports presence, identity and `dbName` only, so a block that provides the type
reports the type's other outputs from its own observer.

## Observing a type that carries an observe spec

The type snapshot is the list of resource types the platform serves, which a
block commits as `type-snapshot.json` and hands the handler as `Config.Types`.
Some types in it carry an `observeSpec`, the catalogue's machine-readable
account of how to find and read a resource of the type. For
such a type you write no observer. `observe.KitObserver` runs the spec, and the
handler hands it every resource of the type. It reads three things only: the
type, the identity the block recorded and the subscription's id. A bucket made
by Go code, by an OpenTofu module or by hand gets the same answer.

`aws.s3-bucket` carries this spec, which the kit observer runs:

```json
{"find": {"tag": "mitstack:subscription", "identity": "bucket"},
 "probe": {"reads": ["tags", "existence"], "maxReads": 4},
 "usable": ["existence"],
 "fullRead": {"cloudControl": "AWS::S3::Bucket"}}
```

You set `Config.KitObserver` to an `observe.KitObserver` holding the provider
interface the spec needs, which `handler.New` refuses to go without:

| Field | Serves a spec whose `fullRead` names | Methods you implement, one provider request each |
|---|---|---|
| `AWS` | `cloudControl`, an AWS Cloud Control type | `Exists` and `Tags` for the probe, `GetResource` for the full read and for a probe that reads outputs, and `ResourceARNs` to list by tag, with `SSMOnline` too when a type names the usable read `ssmOnline` |
| `Hetzner` | `collection`, a Hetzner API path such as `/servers/{id}` | `Get` for the path with the identity in place of `{id}`, and `ListByLabel` to list by label |

A health check is a probe, which reads the resource the recorded identity names
and the tag on it, within the type's `maxReads`. When that resource's last full
read is six hours old, or the handler holds no time for it, the check is a full
read instead. The handler keeps those times in memory, so a restarted operator
reads each resource fully at its next check.

Each read the kit observer makes writes one line to the operator's log, so you
can count a day's probes and full reads from the log alone. The line names the
subscription, the resource, its type, whether it was a probe or a full read,
and the state it read:

```
observe: subscription sub-1 resource "data" aws.s3-bucket probe: present
```

A read that errors logs `failed` in place of the state. The line carries no
output or identity value, and the handler scrubs the request's secrets from it
in `logRead` in `handler/declared.go`.

To check attributes the probe cannot see, such as a bucket's versioning, give
the `Resource` you pass as `Config.Resource` a method
`CheckFullRead(ctx, ref, read)`, which makes it a `handler.FullReadChecker`.
The handler calls it with each full read that found the resource, holding the
provider's whole document in `read.Properties`. A non-empty problem it returns
answers the resource unhealthy.

The answer follows from whether the tag and the recorded identity agree, and
whether the resource is usable:

| What the observer finds | Answer |
|---|---|
| The recorded identity exists, carries the subscription's tag, and every usable read passes | Present |
| It exists and carries the tag, but a usable read fails or errors | Unknown, with a status detail that names the usable read |
| It exists but lacks the tag, or carries another subscription's | Unknown, with a status detail that names the tag and says the resource is unhealthy |
| It does not exist, and nothing else carries the tag | Absent |
| It does not exist, but an object no recorded identity names carries the tag | Unknown, naming that object as unrecorded. An unsubscribe then cannot finish, and the platform keeps asking until a person removes the object |
| The block recorded no identity | Unknown, with no provider call |
| The block recorded no identity, during an unsubscribe | Absent when a recorded identity names every object carrying the tag, and otherwise unknown, naming each object it does not name as unrecorded |

An unsubscribe after a first apply that failed can leave a resource with no
recorded identity. During an unsubscribe the tag listing decides for such a
resource, so a subscription whose block made nothing can still end.

To find unrecorded objects, the observer lists what carries the tag, which is
one more provider call. It lists on every full read, and on any check that
finds the recorded identity gone, a probe included, because only the listing
can keep an absent answer from ending the subscription. A check finds a
resource gone mostly during an unsubscribe. ADR 0108 leaves this listing out of
a probe's reads, so it does not count against `maxReads`. A full read names
each unrecorded object in the status detail beside a present answer. The kit
observer only reads, so it never deletes an object it found by tag.

### Proving a resource usable

A resource reads present only once the blocks that rely on it can use it, such
as a database block that runs its commands on another block's host. The
platform lets those blocks start on the first present answer, so a present
that means only "exists" lets them start too early. The platform's
[ADR 0109](https://github.com/mitstack-eu/mitstack/blob/main/docs/adr/0109-a-resource-reads-present-only-once-its-types-consumers-can-use-it.md)
records this rule.

Every spec that carries `find` therefore carries `usable`, a list of named
reads. The kit observer runs them in order once the tag agrees, and it answers
unknown, naming the read, until every one passes. During a subscribe the
platform keeps asking while the answer is unknown, until the manifest's
`spec.lifecycle.settleBudget` runs out, as [the manifest
guide](manifest.md) explains.

| Name | What the kit observer reads | Extra provider reads |
|---|---|---|
| `existence` | Nothing more, since the probe or full read that found the resource proves it exists | None |
| `ssmOnline` | Whether AWS Systems Manager (SSM), which runs commands on an EC2 instance, lists the instance's agent as `Online`. Your AWS API answers this with a method `SSMOnline(ctx, d, instanceID)` over SSM's `DescribeInstanceInformation` | One, counted within the probe's `maxReads` |

`aws.s3-bucket` and `aws.ecr-repository` name `usable: [existence]`, because a
block can use either as soon as it exists. `KitObserver.Serves` refuses a
spec with no `usable` part, a name outside this list, and `ssmOnline` on a type
not read through AWS or with an AWS API that has no `SSMOnline` method.
`handler.New` and the `kit-observer` guard of `kittest.AssertBlock` then refuse
the block.

A block that moves to this kit release replaces its committed
`type-snapshot.json` entries with the ones the platform serves now, from the
snapshot request in [the manifest guide](manifest.md), so that its specs carry
`usable`.

### Reading a type's outputs

A type whose resource reports outputs lists them under `outputs`, in the same
`observeSpec` as `find`, `probe` and `fullRead`. Each entry names one plain
output the type declares and the property of the provider's document that
holds it. The document is what `GetResource` answers for an AWS type and what
`Get` answers for a Hetzner one. A property is one of its top-level keys,
holding text. `aws.ecr-repository` reads `registryHost` this way:

```json
{"find": {"tag": "mitstack:subscription", "identity": "repositoryName"},
 "probe": {"reads": ["existence", "tags"], "maxReads": 2},
 "usable": ["existence"],
 "fullRead": {"cloudControl": "AWS::ECR::Repository"},
 "outputs": [{"name": "registryHost", "property": "RepositoryUri", "part": "host"}]}
```

`part` takes one value, `host`, which keeps the text before the first slash.
From `123456789012.dkr.ecr.eu-central-1.amazonaws.com/app` it keeps
`123456789012.dkr.ecr.eu-central-1.amazonaws.com`. An entry without `part`
keeps the whole value. `ParseTypeSnapshot` refuses an entry that names a secret
output or an output the type does not declare.

The kit observer reports these outputs on every present answer, from a probe
and a full read alike. An AWS probe makes the `existence` entry of its reads
with `GetResource` in place of `Exists`, since that document holds the outputs,
so they cost no extra request. `KitObserver.Serves` refuses an AWS spec that
names outputs but whose probe has no `existence` entry. A Hetzner probe already
reads the whole object with its one `Get`.

### Adding what the spec cannot read

Some blocks make a second object beside a kit-observed resource, which the
spec does not read. aws-app-infra, the block that provisions an app's AWS
runtime, makes an IAM role that pushes
images to its `aws.ecr-repository`, and hands the role on as `pushRoleArn`, a
secret output the type's catalogue entry declares. The spec reads the
repository alone. It can neither report the role, nor see that the role is
missing while the repository stands, nor see that the role still stands once
the repository is gone.

For such a block, give the `Resource` you pass as `Config.Resource` a method
`AmendKitRead(ctx, ref, obs)`, which makes it a `handler.KitReadAmender`. Its
`ref` is the `contract.ResourceRef` the kit observer read, and `obs` is the
`contract.Observation` it answered. The handler calls the method for every
kit-observed resource the block declares, so the method tells them apart by
`ref.Name` or `ref.Type`. It runs after each probe and each full read, but not
after a read that returned an error.

The method reads the linked object itself and returns a
`handler.KitReadAmendment` and an `error`. The amendment's `Outputs` and
`SecretOutputs` are each a `map[string]string` from output name to value, and
its `Hold` is one phrase saying why the resource is not yet settled. The
handler hands the method a copy of the answer, so writing into `obs` changes
nothing.

The fields you set depend on the kit observer's answer:

| The kit observer's answer | Field you set | What the resource answers |
|---|---|---|
| Present | `Outputs` or `SecretOutputs`, each holding outputs the type declares | Present, with those outputs beside the ones the spec read |
| Present or absent | `Hold` | Unknown, with the detail `resource "<name>" reads <answer>, but <Hold>` |
| Unknown | `Hold` | Unknown, with `resource "<name>" is held: <Hold>` joined to the kit observer's own detail |

A full read that a full read checker judges unhealthy reaches the method as an
unknown answer, already carrying the checker's detail.

aws-app-infra returns `pushRoleArn` in `SecretOutputs` when the repository
reads present and its role stands. When the role is missing, it returns
`Hold: "its push role does not stand, so it has no pushRoleArn yet"`, so the
blocks that push images wait until the role is made. When the repository reads
absent while its role still stands, it returns
`Hold: "its push role still stands"`. An unsubscribe then keeps waiting until
the role is gone, as it waits on an object that carries the subscription's tag
but that no recorded identity names. A method that returns an error fails the
call, so an unsubscribe cannot end on a failed read of the linked object.

An unsubscribe does not observe a resource that the engine already recorded
absent, or one whose type carries the `endsWithSubscription` mark that
[the type snapshot](manifest.md#the-type-snapshot) describes, so the method is
not called for either.

An amendment can only add to an answer or hold it, and it can never make one
absent. The handler fails the call, naming the resource, when an amendment
does any of these:

- adds an output the type does not declare;
- adds a secret output as plain, or a plain one as secret;
- adds an output the spec already reads;
- adds outputs beside an answer that is not present, or beside a hold.

An empty amendment leaves the answer as the kit observer gave it, and a block
whose `Resource` has no such method gets the kit observer's answer unchanged.

## Observing a resource the platform cannot reach

`NodeReported` serves a resource that lives inside a cluster the platform has
no route to, such as a `kubernetes.namespace`. A node report is the report a
node of the cluster sends the platform, which the platform serves at
`GET /v1/subscriptions/{id}/node-reports`. The resource's identity names the
object's `kind`, `name` and optional `namespace`, and `clusterSubscription`,
the subscription of the cluster whose reports to read. Without it,
`NodeReported` reads the observing subscription's own reports.

An object matches only when it also carries the observing subscription's id,
since the subscription that creates an object labels it. A report's body lists
those objects under `subscriptionResources`. It may also carry `madeAt`, when
the node began reading, and one of two ways to say what it read in full:
`subscriptionResourcesComplete: true` for the whole list, or
`subscriptionResourceKinds` for the kinds whose read finished. A kind is the
object's type, written as the report lists it, such as `Namespace`, and the
identity's `kind` must match it exactly. A node that may not read every kind,
such as one with no right to read a Secret, names the kinds it did read:

```json
{
  "madeAt": "2026-10-23T09:00:00Z",
  "subscriptionResources": [
    {"kind": "Namespace", "name": "app-alpha", "namespace": null, "subscription": "sub-1"}
  ],
  "subscriptionResourceKinds": ["Namespace", "ServiceAccount"]
}
```

A report counts when its `madeAt`, or its receipt time when it has none, is
after `Desired.VerbAt`, and the newest counting report decides:

- An object the report lists is present.
- An object it does not list is absent only when the report carries a `madeAt`
  after `VerbAt` and either marks its whole list complete or names the
  object's kind in `subscriptionResourceKinds`.
- Anything else is unknown, so an object of a kind the node never read stays
  unknown rather than reading absent.

### An object Argo CD applied

A node may have no right to read an object, such as a Secret, that Argo CD
applied from Git. Argo CD is the controller that applies a cluster's Git
repositories, and each of its Applications lists the objects it applied, with
no contents. When the resource's identity also holds `argocdApplication`, the
name of the Application that applies the object, `NodeReported` reads that
Application's list instead of `subscriptionResources`. The report carries it
under `argocd.applications`, each entry with its `sync` status and
`resources`:

```json
{
  "madeAt": "2026-10-23T09:00:00Z",
  "argocd": {"applications": [
    {"name": "repository-credentials", "health": "Degraded", "sync": "Synced", "resources": [
      {"group": "", "kind": "Secret", "namespace": "argocd", "name": "app-repository-alpha", "sync": "Synced", "health": null},
      {"group": "bitnami.com", "kind": "SealedSecret", "namespace": "argocd", "name": "app-repository-alpha", "sync": "Synced",
        "health": "Degraded", "message": "no key could decrypt secret (url)"}
    ]}
  ]}
}
```

The identity's `kind` names the object as `kubectl` does, its kind in lower
case followed by a dot and its API group when it has one, such as `secret` or
`role.rbac.authorization.k8s.io`. The newest counting report decides, as
above:

- An object the Application's `resources` lists, by kind, API group,
  namespace and name, is present.
- An object it does not list is absent only when the report carries a
  `madeAt` after `VerbAt` and shows the Application `Synced`, since a synced
  Application that prunes holds nothing its Git no longer names.
- Anything else is unknown, including a report that names no such Application
  or carries no `resources` for it.

Each object in that list also carries Argo CD's `health` of it. The node
report is written by talos-cluster-kit, the Go module that cluster blocks use
to set up Kubernetes on Talos Linux. The talos-cluster-kit report adds Argo
CD's `message` beside any `health` but `Healthy`. Reports from earlier
talos-cluster-kit releases carry neither `health` nor `message`.

`NodeReported.ObserveHealth(ctx, ref)` takes the same `ctx` and `ref` as
`ObserveResource`, where `ref` is the `contract.ResourceRef` naming the
object. It returns the observation `ObserveResource` gives together with an
`observe.Health`, a struct holding Argo CD's `Status` and `Message` of the
object, so a block's deploy can be judged by its own objects rather than by
its whole Application. `Status` reads `observe.HealthUnknown`, the string
`Unknown`, when the report carries no health. `Message` is whatever message
the report carries beside the health. Each object decodes as follows:

| The object in the report | `Status` | `Message` |
|---|---|---|
| `"health": "Degraded", "message": "..."`, or any other status Argo CD gives, such as `Progressing` | that status, such as `Degraded` | Argo CD's message |
| `"health": "Healthy"` | `Healthy` | Argo CD's message, if the report carries one |
| `"health": null`, a kind Argo CD runs no health check for, such as a Secret | empty | empty |
| No `health` member, as from an earlier talos-cluster-kit release | `observe.HealthUnknown` | empty |

An absent or unknown observation reads `observe.HealthUnknown` too. A block
reads both from one call:

```go
obs, health, err := observe.NodeReported{API: observe.NodeReportsClient{}}.ObserveHealth(ctx, ref)
```

`observe.NodeReportsClient` reads the reports from the platform the request's
events callback names, with the callback's token, so a block writes no client
of its own. Each `NodeReport` keeps in `Verdict`, as raw JSON, the verdict the
platform stored beside it, such as `{"reportSignature":{"status":"signed"}}`.
A block that trusts only a signed report reads `reportSignature.status` and
counts any other status as no report:

```go
observe.NodeReported{API: observe.NodeReportsClient{}}
```

`NodeReported` reports presence, identity and, through `ObserveHealth`, Argo
CD's health only, so a block that provides such a resource reports the type's
other required outputs from an observer of its own.

### A whole Argo CD Application

`NodeReported.ArgoCDApplication(ctx, d, cluster, app)` reads one Application
from the newest report of `cluster` made since `d.VerbAt`. `gitops.Check`
reads it to judge a block's deploy by the block's own objects, as
[How a GitOps block judges its deploy](gitops.md#how-a-gitops-block-judges-its-deploy)
describes. Each entry of `argocd.applications` in a report of
talos-cluster-kit 0.50.0 or later carries the revision Argo CD last compared
the Application against:

```json
{"name": "app-alpha", "health": "Degraded", "sync": "Synced", "revision": "9ee9b7e28c000b16a89b7b717e5f3b9fa6fcf611", "resources": [
  {"group": "apps", "kind": "Deployment", "namespace": "app-alpha", "name": "api", "sync": "Synced", "health": "Healthy"}
]}
```

The call returns an `observe.Application`, a reason and an error. The reason
is empty when the report shows the Application, and otherwise says why it
does not:

```go
app, why, err := observe.NodeReported{API: observe.NodeReportsClient{}}.ArgoCDApplication(ctx, d, cluster, "app-alpha")
```

| `observe.Application` field | What it holds |
|---|---|
| `Name` and `Sync` | The entry's `name` and `sync` |
| `Revision` | The entry's `revision`, empty when it is `null`, as before Argo CD first compares the Application and for an Application with several sources |
| `RevisionUnread` | True when the entry carries no `revision`, as from a talos-cluster-kit release before 0.50.0 |
| `Objects` | Each entry of `resources` as an `observe.AppliedObject`, with its group, kind, namespace, name, `Sync` and `Health`, and nil when the report carries no `resources` |

A reason reads like the unknown answers on this page, such as
`no node report made since the verb has arrived` or
`the newest node report names no Argo CD Application "app-alpha"`.

### A cluster that has sent no report

A node's enrolment is the one call that registers it with the platform. The node
spends its cluster's single-use enrolment token on it before it can send any
report, so the enrolment reaches the platform first. The platform serves when
that happened as `enrolledAt` beside the reports, or `null` while no node has
enrolled. When no report counts, `NodeReported` answers unknown and adds what
the enrolment shows, so the subscription's events say whether to look at the
node's boot and enrolment or at its reporting:

| `enrolledAt` in the platform's answer | The unknown answer reads |
|---|---|
| A time | `resource "kubernetes.namespace": no node report made since the verb has arrived, though cluster subscription "sub-1" enrolled a node at 2026-10-07T11:00:00Z` |
| `null` | `resource "kubernetes.namespace": no node report made since the verb has arrived, and cluster subscription "sub-1" has enrolled no node with the platform` |
| Missing, as from a platform that does not serve it | `resource "kubernetes.namespace": no node report made since the verb has arrived` |

`observe.NodeReportsClient` reads the enrolment in the same request as the
reports. A block that passes an API of its own reads it only when that API
also implements `observe.ClusterReportsAPI`, and otherwise keeps the last
row's answer.

The platform keeps up to 50 reports of a subscription, and on a large cluster
reading them all takes seconds. Set `Newest` to a number from 1 to 50 to read
only that many of the newest reports. The check still reads the enrolment
beside them:

```go
observe.NodeReported{API: observe.NodeReportsClient{}, Newest: 2}
```

The platform picks the newest by when it received them, and the check judges by
when they were made. With `Newest` at 2 or more, the check compares the two
times. If the newest report it got was made before the oldest one it got had
arrived, a report the platform left out may have been made later. The check
then reads every report, and it does the same when it got fewer than it asked
for. The result is the same as with every report, as long as the cluster's
clock does not run ahead of the platform's.

With `Newest: 1` there is no second report to compare with. One report is
enough only while a cluster's reports arrive in the order it makes them.

`Newest` needs an API that implements `observe.NewestClusterReportsAPI`, as
`NodeReportsClient` does, and any other API is asked for every report it holds.
A block that judges the reports itself calls
`NodeReportsClient.NewestClusterReports(ctx, d, subscriptionID, limit)`, which
returns those newest reports and the enrolment as an `observe.ClusterReports`.

An API that embeds `NodeReportsClient` to leave out some reports, such as
unsigned ones, must do so in both its own `NewestClusterReports` and its own
`ClusterReports`. With `Newest` set, the check calls the first, and it calls
the second when it reads every report. The embedded methods leave nothing out.

### Reading one fact of a cluster or a host

A cluster or a Docker host can also state each thing it reads as a fact: one
name, one JSON value and the time the reading began. The nodes of a cluster are
one fact, and the pods of each namespace are another. A changed fact reaches
the platform at once, and your block reads that one value where a node report
holds everything. `contract/facts.go` lists the names, such as
`contract.FactNodes` and `contract.PodsFact("app-alpha")`.

`observe.ReadFact` decodes a fact into your own type and returns the time it
was last read at. While a value stays the same, the sender says about every five
minutes until when it still holds, and the platform answers that as `holdsAt`.
The time you get is the later of `at` and `holdsAt`, and `NotBefore` is judged
against it too. A platform that does not answer `holdsAt` leaves you `at` alone.

The sender gives that later time in `factsHoldAt`. The guide to the kit's
helpers says [when it leaves the time
out](helpers.md#how-a-reader-knows-that-an-unchanged-fact-still-holds), and
[how many facts one machine can
state](helpers.md#how-many-facts-one-machine-can-state) and how large they may
be.

This reads what each node of a cluster can give its pods, such as
`{"cpu": "3950m", "memory": "7712Mi"}`. It takes no value older than 72
minutes, the longest a running sender leaves a fact unsent:

```go
type node struct {
	Name        string            `json:"name"`
	Allocatable map[string]string `json:"allocatable"`
}

nodes, readAt, err := observe.ReadFact[[]node](ctx, observe.FactsClient{}, observe.FactAsk{
	Source: cluster, Name: contract.FactNodes, NotBefore: time.Now().Add(-statesender.FactsFreshFor),
})
```

A fact that tells your block nothing is an `*observe.FactNotReadError`, and
its `Reason` says why:

| `Reason` | When |
|---|---|
| `observe.FactNeverStated` | The cluster never stated a fact of this name, as before its first one or on a release that sends node reports alone |
| `observe.FactAwaited` | Only from `observe.ReadIndexed`: the index names the thing, and its own fact has not arrived yet |
| `observe.FactTooOld` | Its newest value was last read before `NotBefore`. `At` holds that time |
| `observe.FactUnreadable` | The value is `null`, the output of a command that failed on the machine, or of another shape than your type |

None of them says that the thing is gone. An observer answers
`contract.Unknown` on them, and a removal waits, since taking a thing for gone
would delete something that stands. Only a fact that was read, and whose value
is empty, says there is nothing. Any other error, such as a platform that does
not answer, comes back as a plain error.

To prove that a change arrived, ask with the call's `VerbAt` as `NotBefore`.
A changed value arrives at once. One that stays the same counts from the next
sign of life, at most five minutes after the machine read it again. It takes up
to an hour when the machine cannot say that its values hold, as after a fact
mitstack refused.

#### Reading a thing that may be gone

A cluster states five lists thing by thing. Each has an index, a fact named
like the list alone that names every thing with an entry in it:

| Index | A thing's own fact |
|---|---|
| `subscription-objects` | `subscription-objects/<subscription>` |
| `applied-objects` | `applied-objects/<application>` |
| `pods` | `pods/<namespace>` |
| `storage-claims` | `storage-claims/<namespace>` |
| `databases` | `databases/<namespace>` |

`observe.ReadIndexed` reads the index and the thing's own fact, and the newer
of the two decides. This asks which databases a namespace holds:

```go
read, err := observe.ReadIndexed[[]database](ctx, observe.FactsClient{}, observe.IndexedAsk{
	Source: cluster, Index: contract.FactDatabases, Name: "app-alpha", NotBefore: r.Desired.VerbAt,
})
```

Both readings must be from `NotBefore` or later to count:

| Index | The thing's own fact | Answer |
|---|---|---|
| Names the thing, whether it is newer or older | Counts | Its value |
| Leaves the thing out, and is newer | Any | `read.Gone` is true |
| Leaves the thing out, and is no newer | Counts | Its value |
| Missing, too old or unreadable | Counts | Its value |
| Names the thing, or leaves it out and is no newer | Missing, too old or unreadable | An error, so your block waits |
| Missing, too old or unreadable | Missing, too old or unreadable | An error, so your block waits |

So an index that only names the thing never overrules the thing's own fact. An
Update that takes one of two databases away changes the namespace's own fact,
while the index stays as it was.

An index says in `complete` whether its list was read whole. When it was not,
`kinds` names the object kinds that were, and the index proves a thing gone only
for a `Kind` it names there. Without that proof the answer is an error.

To judge every thing of a list, such as every pod on a server before the server
goes, read the index first and then the fact of each name in it. Wait when the
index or one of those facts cannot be read. Without the index you could not tell
that a namespace is missing.

`ingresses` is one fact with every Ingress of the cluster, because a block
refuses a hostname that an app in any other namespace serves. A missing, old,
`null` or unreadable `ingresses` never means that no other app serves the name,
so the block waits.

`backup-windows/<namespace>` has no index. A missing one is unknown, and never a
database without backups.

#### Observing an object by its facts

`observe.FactReported` answers what `NodeReported` answers, from the cluster's
facts. It reads `subscription-objects/<subscription>` with its index for an
object the block made itself, and `applied-objects/<application>` for one
Argo CD applied:

```go
observe.FactReported{
	API:      observe.FactsClient{},
	Fallback: observe.NodeReported{API: observe.NodeReportsClient{}, Newest: 2},
}
```

It asks `Fallback` only about a cluster that never stated the facts, so your
block works on clusters of both kinds. The code is in `observe/facts.go`.

Each subscription has a fact of its own, and the observer reads only the one of
the subscription it is asked about. Once an index read since the verb no longer
names the subscription, the answer is `contract.Absent`. An Argo CD Application
that states no fact is `contract.Unknown`, whatever the index says, as in a node
report that does not list it.

After a verb it takes only facts read since then. When the verb changed
nothing on the cluster, the answer stays `contract.Unknown` until the cluster
says that its facts still hold, at most five minutes after it read them again.
The sender's log names a fact that holds this back, as [How a reader knows that
an unchanged fact still
holds](helpers.md#how-a-reader-knows-that-an-unchanged-fact-still-holds) lists.

### The state member of a report

A node report may carry a `state` member, an object holding every member a
health judgement reads. A health judgement is the check of a resource that a
new report starts. The sender is the cluster or Docker host that writes the
report, and a reader is a kit function that decodes it. The member keeps what
a judgement reads apart from what changes on every run, such as a log line,
so two reports from a sender where nothing changed can carry the same
`state`. Every reader on this page takes its judged members from `state` when
the report carries one, and so does every reader of a Docker host's report in
the kit's `helpers/dockerhost` package. A report without `state` is read
whole, as the sections above describe. The name matches exactly, so a
top-level `State` is an ordinary member of a report without `state`.

A sender that writes `state` follows four rules:

| Rule | What it means for the sender |
|---|---|
| `state` holds every member a judgement reads | A cluster puts `subscriptionResources`, `subscriptionResourcesComplete`, `subscriptionResourceKinds` and `argocd` inside it. A Docker host puts its `host` member inside it, without the output the next paragraphs keep beside it. Each member keeps the name and shape it has in a report without `state` |
| `state` holds nothing that changes while the sender stands still | It carries no log, command output, generated name, temporary path or time of one run |
| No judged member is written both inside and outside `state` | A reader takes a judged member from `state` alone and never reads a copy beside it. Only a Docker host's container and release output sits beside `state` under the same `host` path |
| What says when the report was made stays outside `state` | `madeAt` sits at the top level, beside `state`, and a reader never reads a `madeAt` inside it |

The namespace report from
[Observing a resource the platform cannot reach](#observing-a-resource-the-platform-cannot-reach),
written with `state`, reads:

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

A Docker host's report keeps each container's output beside `state`, because
a log line changes on every run. A container's `logs` and `healthCheck` sit in
the list under `host.apps.<app>` at the top level of the report. Each entry
there belongs to the container at the same place in the list under
`state.host.apps.<app>`. A release command's `output` sits under
`host.releases.<app>` at the top level, and belongs to the release command
under `state.host.releases.<app>`. `Report.AppContainers`, `SubscriptionLogs`
and the database's observer, `Database.ObserveResource`, join each one to its
container or release command, so they quote a log as they do from a report
without `state`. A container entry inside `state` has a `state` field of its
own, which is Docker's state of that container and has nothing to do with the
report's `state` member.

A host that writes `state` writes a list under `host.apps.<app>` for every
app under `state.host.apps`, with one entry for each of that app's containers,
in the same order. A reader checks only the length of each list:

- A list of any other length fails every container read of the report, for
  every app on the host, with an error naming the state member, since the
  reader could no longer tell whose output is whose. The report is refused
  whole, as a report without `state` is when one of its container entries
  cannot be decoded.
- An app whose list is left out reads with no logs, as from an
  hcloud-docker-host version that sends no container output. Every
  subscription on the host then reads from `SubscriptionLogs` that the host
  must be upgraded, which is wrong advice for a host that writes `state`.
- A list in another order cannot be caught, because its entries carry no
  container name, so a container would quote another container's log.

A report whose one container and one release command keep their output beside
`state` reads:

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

A `state` member that is not an object, such as `[]` or `null`, fails the
read with an error naming the member, and the reader never falls back to the
top level. `observe.ReportState` in `observe/report_state.go` is the one
function that picks the members a reader judges, so every reader applies one
rule to both forms of a report.

### Reading a report in your block

A block that judges a list of its own from a cluster's report reads it
through `observe.DecodeReport`, beside `ReportState` in the same file. The
function decodes the members `ReportState` picks into the value you pass. It
returns the report's top-level `madeAt`, which is nil when the report carries
none, and never a `madeAt` from inside `state`. `observe.NodeReported` reads
its own members through it, so your block dates a report by the same rule as
the kit, in both forms of a report.

`DecodeReport` decodes only what `ReportState` picks. A cluster keeps every
member a judgement reads there, so `DecodeReport` gives a block all of them. A Docker host
keeps its judged members in `state.host`, and its container and release output
in the top-level `host`, which `DecodeReport` never reads. A block on a Docker
host reads that output through `dockerhost.NewestReport` and methods such as
`report.AppContainers`, which join each container to its output, as
[Reading what the host last synced](helpers.md#reading-what-the-host-last-synced)
describes.

The function below reads a report's `subscriptionResources` list and says
whether the report was made after the verb. The verb is the platform's
lifecycle call that the block is answering, such as a deploy or a removal, and
`verbAt` is the `VerbAt` of the `contract.Desired` that call hands the block,
the time the verb began. The function takes one `observe.NodeReport`, as
`observe.NodeReportsClient{}.NodeReports(ctx, d, cluster)` lists a cluster
subscription's reports, which
[Observing a resource the platform cannot reach](#observing-a-resource-the-platform-cannot-reach)
describes. It compiles in a block that imports `encoding/json`, `fmt`, `time`
and the kit's `observe` package:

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

The function's `false` covers two cases: a report made before the verb, and a
report that carries no top-level `madeAt`. The kit's own reader tells them
apart. `observe.NodeReported` counts a report with no `madeAt` when its
`receivedAt`, the time the platform received it, is after the verb, and an
object such a report lists reads present. Such a report never proves an object
is gone, so for an object it does not list, `NodeReported` answers unknown
instead of absent. A block's own reader follows the same rule.

A value that keeps the date beside its members tags that field `json:"-"`.
When the report carries `state`, `DecodeReport` decodes the contents of
`state` into your value, so a field named for `madeAt` would take one from
inside `state`, and the rules above say a reader never reads one there. The
right date is the one `DecodeReport` returns, which your block sets on that
field itself.

`DecodeReport` fails a `state` that is not an object, as `ReportState` does.
It also fails a top-level `madeAt` that is not a time, such as
`"madeAt": "yesterday"`, since then no reader can tell when the report was
made. Both failures return no `madeAt` beside the error. The decode into your
value can also fail on its own, when a member does not fit its field, such as
a list where your field is a string. Then `DecodeReport` returns the top-level
`madeAt` beside the error, and Go's `json.Unmarshal` still fills the fields
that fit.

## Listing what a subscription holds

Every object a block creates carries the subscription's id as a tag, or the
provider's equivalent, so that the platform can find and tear down whatever a
subscription left. A lister finds every object carrying one subscription's
id, and `kittest.AssertBlock` uses one to prove each resource is tagged and
nothing else is, as [Testing a block](testing.md) describes. Each lister is an
`observe.TaggedLister` and returns each object as an `observe.Tagged`, its
type and the id that names it.

| Lister | What it lists |
|---|---|
| `observe.AWSTagged` | Every AWS resource carrying the tag `mitstack:subscription` (`observe.AWSSubscriptionTag`), typed from its ARN, such as `aws.iam-instance-profile`, `aws.elastic-ip`, `aws.security-group-rule`, `aws.dlm-lifecycle-policy`, `aws.ssm-document` or `aws.ssm-parameter`. A parameter's id is its name, with the leading slash its ARN leaves out of a name in a hierarchy |
| `observe.HetznerLabelled` | Every Hetzner Cloud object carrying the label `mitstack.dev/subscription` (`observe.HetznerSubscriptionLabel`) |
| `observe.GitHubTagged` | What a subscription holds on GitHub, as the next paragraphs describe |

`observe.GitHubTagged` works over `observe.GitHubTagAPI`, which your GitHub
client or your fake GitHub implements. A repository belongs to the
subscription when it carries the topic `observe.GitHubSubscriptionTopic`
gives, which for `sub_9e8d7c6b5a40` is `mitstack-sub-9e8d7c6b5a40`. On such a
repository the lister also reports:

- Every webhook.
- Each Actions secret and variable whose name the block lists in the lister's
  `Secrets` or `Variables` fields, so another block's secret on the same
  repository is not counted.
- Each path written by a commit whose message closes with the trailer
  `observe.GitHubSubscriptionTrailer` gives, as the type in the lister's
  `WorkflowFileType`, or as a `github.workflow-file` when that is empty.

A block may also write to a repository it did not create, the one its
`github.repository` or `github.gitops-repository` requirement binds. On that
repository the lister reports the same objects, except that a webhook counts
only when it points at the lister's `ProcessorURL`, and the repository itself
counts only when it carries the topic. When the lister's `CommitType` is set,
a repository's trailer commits count once, as that type, while the branch
still holds a path they wrote.

Another block commits the files of a scaffold contribution, under no trailer
of this subscription's. So the lister finds a recorded
`github.scaffold-contribution` through its landing record instead. It lists
the contribution once, by the repository the record names, while main of that
repository holds a file the record created at its recorded blob. Before the
other block commits the files, or once the app has changed every one, it
lists nothing. It reads main through `GitHubTagAPI`'s `MainFile`, which
returns a file's content on the default branch, and false when the branch
holds no such path. `MainFile` is part of the interface, so a GitHub client
that cannot read main fails to compile as a `GitHubTagAPI`. Without the
method it would compile and then fail its listing in production. The listing
also fails, rather than leave the contribution out, when the record does not
decode. The `observe.GitHubRepository` and `observe.GitHubCommit` observers
read no contribution, so they need every method but `MainFile`.

A resource whose type carries no tag of its own still needs a listed object,
so its lister finds it by whatever stands in for the tag.
`mitstack.app-hostname` is one such type: a Route 53 record carries no tag, so
the lister finds the record by its name, which no other app holds.

## Telling whose a GitHub repository is

A block that names a GitHub repository after the stack can meet one that is
already there. Another stack may have the same name, so its repository would be
overwritten, or deleted on a removal. An `observe.GitHubClaim` marks what your
block creates and tells whose an existing repository is. It holds the
subscription's id and the id of [the stack's holder](handler.md#the-holder-of-a-stack),
which is whatever the stack belongs to, such as an app.

### Ask before you write or delete

Two things on the repository say whose it is: its topics, and the message of the
newest commit your block made on it. `ghapi.ReadMarks` reads both and asks the
claim. It finds the commit by the subject your block gives its commits, so a
newer commit a person made does not count.

Here `ghapi.ReadMarks` runs before a write. `d` is the request your block's
`Ensure` receives, and `client` is a
[`ghapi` client](helpers.md#calling-the-github-api):

```go
marks, err := ghapi.ReadMarks(ctx, client, "acme/widget", observe.GitHubClaimOf(d), "seed: first files")
if err != nil {
	return err
}
switch marks.Ownership {
case observe.GitHubOwn, observe.GitHubShared, observe.GitHubTopicOnly:
	// write to it, and mark it as the next section shows
case observe.GitHubUnmarked:
	// nobody marked it, so take it or refuse, as your block's docs promise
	// when marks.OutOfReach is true, refuse it unless your block recorded that this subscription created it
default:
	// refuse, naming the repository
}
```

The answer is the first row of this table that fits, read from the top. In it,
"the commit" is the one whose message `marks.Message` holds, and one that names
nobody counts as no commit. "This claim" is `marks.Claim`, the claim that was
judged, and "another" holder or subscription is one that is not its own.

| Answer | What the marks say | What is safe |
|---|---|---|
| `GitHubOthers` | The commit names another holder | Nothing |
| `GitHubContradictory` | A topic names another holder, and this claim is named too: its holder or subscription by the commit, or its holder by a second topic | Nothing, until a person removes the wrong topic |
| `GitHubOthers` | A topic names another holder | Nothing |
| `GitHubOthers` | The commit or a topic names another subscription, while the commit names no holder and no topic names this claim's subscription | Nothing |
| `GitHubShared` | A topic names another subscription | Write. Never delete. On a removal, take the topics `marks.Claim.Topics()` lists off the repository and leave it standing |
| `GitHubOwn` | The commit names this claim's holder or subscription. Or there is no commit, and the topics name both | Write and delete |
| `GitHubTopicOnly` | The commit names another subscription, and a topic names this claim's | Write. Refuse a delete and ask a person, because someone may have removed the other subscription's topic by hand |
| `GitHubUnmarked` | No commit names anyone, and at most one of this claim's two topics is there, which a person can add by mistake. A repository a person made looks like this | Your block decides whether to take it. Refuse a delete, unless your block recorded that it created the repository or [`AsCreated`](helpers.md#calling-the-github-api) is true for it |

An unmarked repository can also be one your block created right before it was
stopped. If it created it with the `CreateRepo` of a
[`ghapi.Creator`](helpers.md#calling-the-github-api), then that creator's
`AsCreated` recognises it, and your block may mark it or delete it.

Your own commit changes the answer. Once a claim has marked a `GitHubTopicOnly`
or `GitHubUnmarked` repository, it reads `GitHubOwn`, which allows a delete. If
your block must still ask a person before that delete, record the first answer
before you write, for example in the block's outputs, and decide from the
record.

A `GitHubShared` repository stays shared while the other subscription's topic
is there. Your block may have let two stacks with different holders mark one
repository before it wrote the holder on it, so only their subscriptions show.
The first of them to commit its holder keeps the repository. The other then
gets `GitHubOthers`, and a person decides what happens to the repository.

To take this claim's topics off a shared repository, call
`client.ReplaceTopics` with `marks.Topics` minus the ones
`marks.Claim.Topics()` lists. It writes the whole list, so pass every topic that
must stay.

When the repository is gone, `ghapi.ReadMarks` returns an error that wraps
`ghapi.ErrRepoNotFound`. A removal that returns this error fails on every retry
once the repository is deleted, so a removal has to handle it. GitHub gives the
same answer for a repository your token may not see. A removal that counts the
answer as removed therefore leaves a hidden repository standing, so say that in
your block's docs.

The search for your block's commit reads at most the newest 1,000 commits. When
it has read that many without finding it, `marks.OutOfReach` is true and the
topics alone decide. A commit further back may name another holder, so the
answer proves less:

- When no topic names anyone, or the claim has no holder, the answer is
  `GitHubUntold`, which the table does not list. Nothing is safe then until a
  person says whose the repository is.
- In every other case the answer is the one the table gives when there is no
  commit. `GitHubUnmarked` can then still be another holder's repository, whose
  topics someone removed. Take it only when your block recorded that this
  subscription created it, and refuse it otherwise.

### Mark what you write

Mark the repository with the claim that was judged, in a commit and in its
topics:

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

`ghapi.AddTopics` keeps every topic in the list you pass, here `marks.Topics`,
and returns the list the repository then has. It sends nothing when no topic is
missing. GitHub takes only a whole list, so a topic somebody added after
`ghapi.ReadMarks` read the list is lost.

For the subscription `sub_9e8d7c6b5a40` of the holder `app_webapp01`, the
commit message then closes with these lines:

```text
Mitstack-Holder: app_webapp01
Mitstack-Subscription: sub_9e8d7c6b5a40
```

Write both marks. The commit carries the exact ids, and a person who edits the
topics leaves it standing. One topic alone does not prove whose a repository
is. The holder's topic is `mitstack-holder-` and a hash of its id, because
GitHub allows a topic 50 characters and no underscore.

### When the request names no holder

A request can come without a holder, and its claim then has none.
`marks.Claim` takes the holder that the commit names, when that commit is from
the same subscription. So use `marks.Claim` for every write and removal, and not
the claim you passed. That one would drop the holder from the next commit while
its topic stays, and your block would be refused on its own repository.

When no commit of its subscription names a holder, the claim stays without one.
Its marks name the subscription alone, and a holder's topic on the repository
always counts as another's.
