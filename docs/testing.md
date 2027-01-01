# Testing a block with kittest

This page is for a block author writing the tests blockverify requires, and
any others that prove the block behaves. The kit's `verify/kittest` package
holds the checks: each serves your block through `handler.New`, as the engine
reaches it, with signed requests, and fails your test with one error per
problem. The example block's
[`block_test.go`](../examples/hetzner-firewall/block_test.go) uses the three
checks below against a fake Hetzner API.

## The tests blockverify requires

| Test name | Check it calls | What it proves |
|---|---|---|
| `TestDeclaredResources` | `kittest.AssertBlock` | Each declared resource is created, tagged, observed from the provider and gone after unsubscribe |
| `TestReplacementDrill`, for a block whose manifest hands state over by snapshot, as [Proving a replacement](#proving-a-replacement) explains | `kittest.AssertReplacement` | Replacing the block's server loses no datum, and every resource reads present and healthy after the restore |
| A name starting `TestUnsubscribeDeletes` | `kittest.AssertTeardownAfterBrokenSetup`, or your own test code | An unsubscribe deletes what a subscribe made |
| A name starting `TestNoSecretLeak`. It must be `TestNoSecretLeak_LogsEndpoint` for an operator that serves `/logs`, as every operator started through `operator.Main` does | `kittest.AssertNoSecretLeak` | No secret reaches an answer, a log line or `/logs` |
| `TestNoSecretLeak_VerifyConnection`, for a capability operator that answers `verify-connection` | `kittest.AssertNoSecretLeak` with a `verify-connection` request | The entered credential reaches no answer, log line or `/logs` |
| `TestGuardedClient`, for the same operator | `kittest.AssertGuardedClient` | The client the operator calls its vendor with refuses plain http, a redirect, an undeclared host and a loopback, private, link-local or unspecified address, each before a connection opens |

blockverify finds each test by name, runs it, and fails the block when the
test is missing or fails, as [Running the block checks](block-checks.md)
describes. A test file holding one of the last two must not build
`kittest.FakeResource`, the kit's own stand-in block, because a test over the
kit's fake judges the fake instead of your block.

`kittest.AssertGuardedClient(t, newClient)` takes the function your operator
builds its vendor client with, a `func(hosts []string) *http.Client`, where
`hosts` are the vendor hosts the client may call. The check calls that function
with hosts of its own and sends requests that must be refused. The client that
`guardedhttp.New` in the kit's `helpers/guardedhttp` package returns for
`guardedhttp.Config{Hosts: hosts}` refuses each of them.

## Proving the guards with AssertBlock

`kittest.AssertBlock` takes a `kittest.Block` and runs your block through
subscribe, upgrade, validate and unsubscribe. The example's test passes the
same config `main` serves, the fake provider, and a subscription:

```go
func TestDeclaredResources(t *testing.T) {
	fake := newFakeHetzner(t, nil)

	kittest.AssertBlock(t, kittest.Block{
		Config:   testConfig(t, fake.url, nil),
		Provider: kittest.ListerProvider{Lister: observe.HetznerLabelled{API: newHetzner(fake.url)}, Loser: fake},
		Desired:  subscription,
	})
}
```

| Field | What you supply |
|---|---|
| `Config` | The `handler.Config` your `main` hands `handler.New`, of which the check replaces only the signing key and the JWKS address |
| `Provider` | Your fake provider, which lists everything carrying the subscription's id and can lose one resource behind the block's back. A block declaring a file-landing type, one whose resource commits files to an app's main or offers them for another block to commit, passes a `kittest.RepositoryProvider`, whose `Repository` method hands the check the [`landingtest` fake](helpers.md#testing-a-block-that-lands-files) its config lands on, built with `landingtest.New(t, "owner/name")`. A block landing files in more than one repository passes a `kittest.RepositoriesProvider` instead, whose `Repositories` method hands one fake per repository, keyed by `owner/name` |
| `Desired` | The subscription, with a `SubscriptionID`, a `BlockID`, an `OrgID` and the secrets your code reads |
| `Upgrade` | The `Desired` of an upgrade, the call that brings a subscription to a new version of the block, which the check sends after subscribe. It is required when a declared type is stateful |
| `Requirements` | For each requirement and each type that may meet it, the outputs the check binds, keyed by requirement and then type |
| `UnboundRefusals` | Optional, a `map[string]string` such as `{"registry": "missing-registry"}`. Each key is an optional requirement's reference: its `name` in the manifest, or its type when it has no name. Each value is the refusal class the block answers when that requirement is unbound and the inputs are those `Desired` carries. `AssertBlock` runs the block once more for each optional requirement with that requirement unbound, and the field changes only that run. Leave it unset unless the block refuses on purpose there, as [Writing a block's manifest](manifest.md) explains |
| `Fresh` | A `func() (handler.Config, kittest.Provider)` that builds the same `Config` and `Provider` over a new fake. When it is set, each run of the block takes a fresh pair, so no run sees what an earlier run left in the fake. `Config` and `Provider` are still required beside it. A manifest with a requirement that is needed only for some input values, through [`when`](manifest.md#requirements-resources-and-what-a-block-provides), needs `Fresh`, since those runs set the input to different values. The check fails such a block without it |
| `Overlap` | Optional, a `bool`. When it is true, the check also sends one subscribe to two instances of the block at once, ten times over, as [Proving a block that runs as several instances](#proving-a-block-that-runs-as-several-instances) explains. It needs `Fresh` |
| `IdentityMayChange` | Optional, a `map[string]string` such as `{"manifests": "a new key seals the same content again"}`. Each key is a resource's name in the manifest whose identity changes when a subscribe is sent again. Each value is the reason that is no defect, which the log prints. [Proving a block that runs as several instances](#proving-a-block-that-runs-as-several-instances) says when to set it |

A `kittest.Provider` has two methods:

```go
ListTagged(ctx context.Context, subscriptionID string) ([]observe.Tagged, error)
Lose(ctx context.Context, r contract.CreatedResource) error
```

`ListTagged` lists what carries the subscription's id, each as an
`observe.Tagged` with the object's `Type` and `ID`. `Lose` removes the resource
with the `Name`, `Type` and `Identity` it is given from the provider, without
telling the block. `kittest.ListerProvider` builds one from a lister in the
`observe` package and your fake's `Lose`, and hands the lister the
subscription's `Desired`, which carries the requirement bindings.

The handler observes each resource once per call and never waits, so a
subscribe whose resources are still on their way answers pending. The check
settles that answer the way the engine settles it: it sends
`validate` calls, and a fresh subscribe when one answers `redrive`, until every
declared resource reads present or ten seconds pass. Those validates carry
`"settling": true`, as the engine's do, and every other validate the check
sends reaches the block with `Desired.ReadOnly` set. The check fails a block
that writes on one of those, as
[A validate that must write nothing](handler.md#a-validate-that-must-write-nothing)
explains, so a block that commits on a dry run fails it. Every declared resource
must then report present with an identity, from its ensure or its observer, as
[Running the block checks](block-checks.md#how-a-block-reports-each-resources-identity)
explains. The check then
holds the block to the guards below and logs the name of every guard that ran:

| Guard | What the block must do |
|---|---|
| `required-outputs` | After subscribe and after an upgrade, each resource `spec.provides` names reports every output its type marks required |
| `tagging` | Everything the provider lists under the subscription's id belongs to a recorded resource, and every recorded resource is listed. A resource whose type `Config.Types` marks `providerHoldsNothing` needs no listed object, and an object listed as such a type fails |
| `replacement` | With `Upgrade` set, a resource the upgrade replaces is named in `replaces` by the validate before it |
| `observe-asks-the-provider` | Each resource the check loses through `Provider.Lose` then reports not present |
| `absence-after-unsubscribe` | After unsubscribe every declared resource reports absent, except one whose type `Config.Types` marks `endsWithSubscription` |
| `kit-observer` | A resource whose type carries an observe spec has no observer of the block's own in `Config.Observers` or `Config.TypeObservers`, since `Config.KitObserver` reads it. The kit observer must also be able to run that spec, which needs at least one usable read, the read that proves the resource ready for use. A failure here names the resource and type, and [Observing resources](observe.md#proving-a-resource-usable) shows how to fix it |
| `probe-reads` | A probe of such a resource makes no more provider reads than its type's `maxReads`, counted by a `Provider` that implements `kittest.ReadCounter` |
| `empty-identity-unsubscribe` | A resource whose identity is empty, as a failed create leaves it, still gets a true answer when the engine tears it down. The check sends each recorded resource a `validate` that names it, carries no identity and sets `ResourceUnsubscribing`, so its observer sees an empty `r.Identity` and `r.Unsubscribing` true. It sends it twice: while `Provider` still holds the resource, and after the check has lost every resource through `Provider.Lose`. With nothing held the observer must answer absent. While `Provider` holds one it must answer present, and absent fails. An unknown answer passes only if it sets `WaitingOnPerson`, the response asks for a redrive, or its status detail names an object `Provider` holds. A resource whose type `Config.Types` marks `providerHoldsNothing` must answer absent both times, since the provider holds none of it. A resource whose type [lands files](#proving-a-block-that-lands-files) is left out, because its landing record, the identity that names the files and repository it landed, is the only way to find what it landed |
| `unbound-refusal` | Runs only for a requirement `UnboundRefusals` names, and takes the place of every other guard on the run that leaves that requirement unbound, since no resource is meant to exist there. The check sends one subscribe, which must be refused with the class the field gives. The refusal's detail must hold the requirement's reference as a whole word, in which a hyphen or an underscore counts as part of the word. The subscribe must leave nothing new carrying the subscription's id and, when `Provider` hands the check a fake repository, write nothing to it. [Writing a block's manifest](manifest.md) explains when a block sets the field |
| `conditional-requirement` | Runs for a requirement carrying `when`. The check runs the block once more with the input set in `Desired.Params` to the first value `when` lists and the requirement bound from `Requirements`. When the input allows a value `when` leaves out, it runs once more at the first such value, with the requirement absent from `Desired.Bindings`, `Desired.BindingsAll` and `Desired.RequirementTypes`. Every other guard except `overlapping-subscribe` runs on these runs too, each over a fresh fake from `Fresh`. Each of these runs upgrades at its own value of the input, and takes its other inputs from `Upgrade`. Every other run upgrades with the inputs of `Upgrade` alone |
| `repeated-subscribe` | A subscribe whose answer was lost, sent again to a second instance, creates nothing twice and reports each resource under the same identity, except an API token it replaced |
| `overlapping-subscribe` | Runs only when `Overlap` is set. Two instances sent the same subscribe at once end with one of each resource, and both answers name it |

An observer that answers unknown only because `r.Identity` is empty leaves the
engine's unsubscribe check repeating without an answer. When `r.Unsubscribing` is true and
the identity is empty, look the resource up by what the provider holds under
the subscription, such as a tag or a label, and answer absent when nothing is
found. `examples/hetzner-firewall/config.go` does this with a label selector.

On every answer, the check also reads each observe that names a resource
`Unhealthy` or `Degraded`. A cause the resource's catalogue type does not list
must not be blank, run past 256 characters, or hold a line break or a secret, as
[A resource that stands but fails](observe.md#a-resource-that-stands-but-fails)
explains. Any cause beside a state other than present fails too, because the
engine reads one only beside present. A `Degraded` with a blank `Detail` fails
as well. Each problem names the resource and what is wrong with its answer.

The check fails an observe that sends `Removing` beside any state but
present, or with a blank `WaitsOn`, and names the resource, as
[A resource being removed](observe.md#a-resource-being-removed) explains. It
also fails an observe that sends `WaitingOnPerson` beside any state but
unknown, or with a blank `Action`, as
[A resource waiting on a person](observe.md#a-resource-waiting-on-a-person)
explains. It fails an observe that sends `CatchingUp` beside any state but
unknown, or with no `Since`, or with a `By` no later than its `Since`, as
[A resource catching up with a change](observe.md#a-resource-catching-up-with-a-change)
explains. It fails an observe that sends an `OperatorMessage` beside any state
but present, or with a `Title` of more than 256 characters or more than one
line, as [A message for the user](observe.md#a-message-for-the-user) explains.

The tagging guard checks both directions. Everything the provider lists must
match, by type and count, a recorded resource or one of its parts, the objects
the snapshot says exist only to serve one resource of a type. The guard adds
up the parts of each type across every recorded resource, and it does not tie
a part to the resource that owns it. In the other direction, each recorded
resource needs a listed object of its type, so a resource the block forgot to
tag fails, named as `untagged`. A resource claims first the listed object
whose id equals one of its identity values, and only then any other object of
its type, so the guard names exactly the resource left untagged.

Each member of an entry marked many is a recorded resource of its own, so two
members of one entry account for two listed objects. When an upgrade stops
reporting a member, the check drops it from the record, as the engine does. It
then sends a validate naming that member, which must read absent, and runs the
tagging guard again, so a server the block left behind fails by its id.

A resource entry with `when` is held to the same standard. On a subscribe, an
upgrade and a validate, the check reads only the entries the request's inputs
include, as the handler serves them, and on an unsubscribe it reads every
entry. When an upgrade's inputs leave out an entry that was created, the check
drops it from the record, sends a validate naming it, which must read absent,
and runs the tagging guard again. A block that leaves the resource standing
fails the validate. It fails again by the listed object's id when no other
recorded resource or part of its type accounts for that object.

A requirement listing more than one type runs the check once per listed type,
with `Requirements` giving each type's outputs, and each problem names the
type. `kittest.CheckBlock` does the same work and returns the problems as
strings.

## Proving a block that runs as several instances

A block can run as several instances of one program, so that it keeps answering
when one of them stops. Any instance may then receive any call. An instance can
also stop after it created a server and before its answer arrived. The engine
sends the subscribe again, to another instance and with no record of that
server, and a block that creates without looking first makes a second one.

`kittest.AssertBlock` proves this for every block, in the
`repeated-subscribe` guard. Once the subscribe has settled, the check throws
its answer away. It builds a second instance from the same `Config` and sends
it the same subscribe, with the recorded resources that call carried. A block
that settles in one call therefore gets no record of what it created. The rest
of the check then runs on that instance and its answer. `repeatOnSecondInstance`
and `overlapProblems` in
[`twoinstances.go`](../verify/kittest/twoinstances.go) hold the two guards this
section describes, and `askAnotherInstance` in
[`block.go`](../verify/kittest/block.go) loses the answers that ask for
`redrive`. The guard fails a block whose second subscribe never settles, and in
these five cases:

| What the second subscribe did | Why it fails |
|---|---|
| It answered an error, even once | The check does not send this call again. A block that refuses what already exists cannot finish what it started |
| It left more objects of a type than the first one did | The extra object is a duplicate. Look for what already carries the subscription's id before you create |
| It removed an object the first subscribe made, or replaced one other than an API token | What that object held is lost, or it stops answering for a while. Find the object and keep it |
| It left out an output the resource's type marks required, though the first answer had it | The lost answer was the only one with the value, so nobody receives it. When a provider shows a value only once, keep it where a second instance can read it |
| It left the object standing and reported another identity for it, or left the resource out of its answer | The engine records the second answer, and an unsubscribe that goes by it can miss what the first call made |

A subscribe can also answer `pending`, report an identity beside it and ask to
be sent again with `redrive`. The engine records that identity before it sends
the next subscribe, and the check does the same. Use this for an object that
carries neither a name nor a tag, by reporting which one it will be before you
create it. On the first subscribe the check also loses each answer that asks for
`redrive` once: it sends the same call with the same record to another instance,
and logs that it did. A block that creates the object first, reports it only
then and does not look for it on the next call leaves a duplicate, and the
`tagging` guard fails.

A block that reports a commit's `sha` as an identity fails by the last row when
the repeat commits again, even though each file still exists once. That second
commit can also start a second deploy. Read what main holds and commit only
what differs. When nothing differs, report the commit that last changed the
files, and not main's newest commit, which may be somebody else's.
`LastCommitChanging` of the client in `capabilities/github/ghapi` finds it for
one path. When the content comes from a random value, such as a key, keep
that value where a second instance can read it, since a new one changes the
files each time.

Some blocks cannot keep such a value, and the second answer is still right. An
example is a key that only the lost answer carried: the block seals the same
content under a new key, commits again and reports the new `sha`. Name that
resource in `IdentityMayChange` with the reason. The check then passes its
changed identity and logs both identities and the reason. It still fails an
object that was created twice, removed or replaced, and a resource left out of
the second answer. The overlap guard ignores this field.

An API token is the one object a block may replace. A provider can show a
token's value only once, so a second instance that cannot read the value
anywhere has to create another. The check passes a replaced object when
`Config.Types` gives its type the kind `api-token`, and logs the replacement.
The identity you report must hold the token's id exactly as `ListTagged` gives
it. Otherwise the check cannot match the two and fails the changed identity.

Set `Overlap` for a block that must also hold when two instances receive the
same subscribe at the same moment. The check then builds ten fakes through
`Fresh`, one after the other. For each one it starts two instances and sends
both the same subscribe. A call answered with a status of 500 or above is sent
again for up to ten seconds, so the slower instance may fail and then find what
the other one made. Any other refusal, such as a status of 400, fails the
block. Your fake must be safe for concurrent use, or Go can stop the whole test
with `concurrent map writes`.

A token that one instance replaced fails under `Overlap`, because the other
instance's answer then names a token that is gone. A block that creates a token
passes only if the slower instance finds the token the other one made and
reports that one. When the token's value is a required output, that instance
must answer the value too. The faster one therefore has to store the value
where the other can read it, and the kit has no helper for that.

Set `Overlap` unless you know that calls for one subscription reach your block
one at a time. The check cannot tell whether they do. While `Overlap` is unset,
it logs a line that starts
`kittest.AssertBlock guard not run: overlapping-subscribe`.

The guards have limits you should know:

- Both instances live in one test process and share the `Config`. A block that
  keeps what it created in memory looks as if both instances know it, so
  neither guard catches it. Keep nothing in memory that a later call needs. A
  lock in memory, such as a `sync.Mutex`, has the same flaw. It makes the
  overlap guard pass, and it does nothing between two instances that run apart.
- Both guards see what `Provider.ListTagged` lists. An extra object it leaves
  out goes unseen, and so does an object deleted and created again under the
  same id.
- Both guards check that a required output is there and do not compare its value
  between the two answers. A block that sets a new password on every subscribe
  passes, although the password in the other answer no longer works.
- When a subscribe answers pending without `redrive`, and a later validate asks
  for it, the check does not lose that subscribe's answer. It loses only the
  answer of the last subscribe, so a duplicate the earlier one could cause goes
  unseen.
- The overlap guard sees a duplicate only when both calls look before either
  creates, which ten rounds make likelier and do not ensure. It sends the
  subscribe with the inputs `Desired` carries and the first type each
  requirement lists, though the other guards also run with other inputs and
  types. It proves nothing about two upgrades or two unsubscribes at once.

A block that lands files with `landing.Land` passes `repeated-subscribe` when
its landing names a `Subscription` and a `Resource`, as
[Landing again when the first answer was lost](helpers.md#landing-again-when-the-first-answer-was-lost)
explains. Without them the second instance records the files as not created, and
the guard fails the block.

### Stopping one instance in the middle of its work

`AssertBlock` cannot choose at which point of one instance's work another one
starts. When a start at the wrong point could delete or double a resource, try
every point with `kittest.StopAtEachCall`. It repeats your test, and in each
later run the first instance stops at another of its provider calls. The second
instance then works to its end, and after that the first one goes on.

```go
func TestSubscribe_LeavesOneBucketWhereverAnInstanceStops(t *testing.T) {
	for stop := range kittest.StopAtEachCall(kittest.EgressTransport()) {
		provider := newFakeProvider(t)
		first := newInstance(provider, stop)
		second := newInstance(provider, kittest.EgressTransport())

		stop.Between(first.subscribe, second.subscribe)

		second.subscribe()
		if got := provider.buckets(); got != 1 {
			t.Errorf("%s: %d buckets, want 1", stop, got)
		}
	}
}
```

`newFakeProvider`, `newInstance` and `subscribe` stand for your own test code.
A `Stop` is an `http.RoundTripper` around the transport you hand
`StopAtEachCall`. Give it to the first instance, and give the second one that
transport itself, which stops nothing. Here that is
`kittest.EgressTransport()`. The last `second.subscribe()` is mitstack sending
the call again.

`newFakeProvider` can start a plain `httptest.Server` and hand the client that
server's own `http://` address. When your client only calls the provider's
https address, let an `EgressRecorder` send those calls to that server, as
[Recording the hosts your tests call](#recording-the-hosts-your-tests-call)
shows. Over https the transport trusts nothing else, so such a call never
reaches a real provider.

`Between` runs its first function until that instance stops, then its second
function to the end, and then lets the first one finish. Call it once for each
`Stop`. Calls the first instance sends outside `Between` are not counted, so a
client may fetch its token while you create it. They are carried out, except
after `Between` when the instance was cut off.

The first run stops nothing. It shows how many calls the first instance sends,
and the second instance then sends the same request again after the first one has
finished it. Four runs follow for each of those calls:

| The provider | The first instance |
|---|---|
| has not carried out the call yet | goes on later |
| has not carried out the call yet | is cut off |
| has carried it out, and its answer is on the way | goes on later |
| has carried it out, and its answer is on the way | is cut off |

A cut-off instance gets an error for that call and each one after it, and the
provider sees none of the later calls. To the provider that looks the same as an
instance that was killed. An instance that goes on later still sends its call,
even when the call's deadline or its client's `Timeout` has passed by then. It
then gets that deadline as an error in place of the provider's answer, as it
would from a real provider. A call whose context had ended before the instance
made it is never sent and not counted.

Print the `Stop` in a failure, since its text names the call and which of the
four stops of the table it was.
`stop.CutOff()` is true when the first instance is lost. The sample does not need
it, since the second instance gets the last request in every run. A test that
sends its last request to the first instance checks `CutOff` before it does, and
sends it to the second one when that is true.

`StopAtEachCall` panics in two cases, because the runs would then prove nothing:

- The first instance sends no call through its `Stop` inside `Between`.
- A later run ends before the call it should stop at, for example because it
  found the work of an earlier run.

It cannot see every mistake, so four things are up to your test:

- Build a new provider and new instances in each run. An instance that finds
  its work done can send as many calls as before, and then nothing panics.
- Give the `Stop` to every client the first instance uses. A client without it
  keeps calling after the instance was cut off.
- Never give the `Stop` to the second instance. It would wait for itself, and
  the test would hang.
- Let the stand-in answer every call by itself, and to its end. One that holds
  an answer back until the client gives up hangs the run in which the first
  instance goes on later. The `Stop` sends that late call without its deadline,
  so the client never gives up.
  An answer without an end hangs too, since a stop after a call reads the whole
  answer first.

`StopAtEachCall` is for an instance that sends its provider calls one at a
time. Only the call named stops. A call already under way beside it goes on,
and so does each new one unless the instance is cut off.

Give each instance its own locks and its own memory. Two instances that share a
`sync.Mutex` in the test never meet, and the second waits forever for the
stopped one. The kit's own GitHub client remembers two things for the whole
process: the pace of its writes, and which file contents it has uploaded. It
remembers both by the address it calls, `Client.Base`. So give each instance an
address of its own in each run, such as an `httptest.Server` per instance in
front of the one stand-in they share. Otherwise an instance waits for the
other's writes, or skips an upload the other made.

In `Between`, report failures with `t.Errorf` from the first instance, since
`t.Fatal` works only in the test's own goroutine.

An operator that waits between its calls makes these runs slow. Go's
`testing/synctest` package gives a test a clock that skips such waits, but only
when the stand-in answers in memory: an `http.RoundTripper` of your own that
opens no connection. With a server from `httptest.NewServer` that clock stands
still and the test hangs. For a stand-in without connections, call
`synctest.Test` inside the loop for each run, or once around the whole loop.

## Proving a block that lands files

A file-landing type is one whose resource lands files on an app's main, so it
keeps a landing record in its identity, the record
`capabilities/github/landing` writes. The types are `github.commit`,
`github.deploy-workflow-file`, `github.scaffold-commit`,
`github.scaffold-contribution` and `github.workflow-file`, as
`landing.LandsFiles` lists them. A type's
`endsWithSubscription` mark in the catalogue does not change whether the check
runs. Unsubscribe must
remove every file such a block created that main still carries unchanged, keep
each file the app changed, and report the kept files.

For a block declaring one of these types, `kittest.AssertBlock` reads main
after unsubscribe, in the fake repository each landing record names. Before the
unsubscribe it changes, in each repository, the first file a landing record
created there, as an app editing a landed file would. A record naming a
repository the Provider hands no fake for fails the block.

A repository the block deletes whole holds nothing to remove, as ADR 0107 of
the platform says. So the check reads nothing from a fake the block deleted
through `DeleteRepository`, and that repository's records pass. A block that
lands workflows in a CI repository of its own and deletes that repository at
unsubscribe passes a `kittest.RepositoriesProvider` naming both the app's
repository and the CI repository.

A `github.scaffold-contribution` lands nothing itself, because the app-scaffold
block commits its files, as
[Removing the files a block landed](helpers.md#removing-the-files-a-block-landed)
describes. So for such a resource the check first writes each file its
`scaffoldContribution` output offers onto the fake main. It fails an offered
file whose content's git blob hash the resource's landing record does not
name, since unsubscribe could not recognise the file to remove it.

The tagging guard reads the block's lister after these writes, so the lister
must list each contribution whose files the check wrote, as
`observe.GitHubTagged` does. Sometimes the check writes no file for a
contribution, because it offers none or main already held each one, and main
holds no file the contribution's record created. GitHub then holds nothing of
it, and the guard needs no listed object for it.

The guard runs the fake GitHub API the test hands it, so passing it says
nothing about your real client. Both implement `observe.GitHubTagAPI`,
`MainFile` included, and the compiler holds the real client to it wherever
it serves an `observe.GitHubTagged`.

After the unsubscribe, the check fails the block on each of these, naming the
path or branch:

| What the check finds | The problem it reports |
|---|---|
| A created file still at its landed blob | `main of acme/weather still carries Dockerfile unchanged after unsubscribe, want it removed` |
| The changed file gone or rewritten | `unsubscribe deleted or rewrote CLAUDE.md, which the app changed after the landing, want it kept` |
| The changed file kept, with no delete outcome naming it kept | `unsubscribe kept CLAUDE.md, which the app changed, but no delete outcome answers it kept with reason changed` |
| A branch under `mitstack/<subscription>/` | `branch mitstack/sub-block/land under the subscription's prefix remains on acme/weather after unsubscribe, want it deleted` |

A block holds all four when its `DeleteKeeping` calls `landing.Remove` and
returns the `Result.Kept` it gets back under the resource's name, as
[Serving lifecycle calls](handler.md#what-the-handler-calls-for-each-call)
describes. The check lives in `verify/kittest/block.go`, in
`commitContributions`, `changeALandedFile` and `readMain`.

## Proving teardown after a broken setup

A subscribe can fail part-way, after it has already written something to the
provider. The engine then sends an unsubscribe, which may reach a restarted
operator with no record of what that subscribe did.
`kittest.AssertTeardownAfterBrokenSetup` proves such a teardown still finds
everything:

1. It runs one subscribe with nothing broken and counts the side effects the
   block's fakes report.
2. It runs one subscribe per side effect, breaking the first, then the second,
   and so on through the last.
3. After each broken subscribe, it starts a fresh process of the block and
   sends an unsubscribe carrying no recorded resources and no prior outputs.
4. It fails the test when the fake provider still holds anything for the
   subscription, naming the broken side effect and what was left.

You pass it a `kittest.BrokenSetup` holding your `Manifest`, your type
snapshot as `Types`, the subscription as `Desired`, and `NewProvider`, which
returns an empty fake provider for each run. The fake is a
`kittest.FaultProvider`, which has two methods:

```go
Process() (handler.Resource, map[string]handler.Observer)
Holds(subscriptionID string) []string
```

`Process` returns your block's `handler.Resource` and its observers, keyed as in
`Config.Observers`, as a newly started operator builds them. `Holds` names
everything the fake holds for a subscription. Each fake calls
`faults.SideEffect("<what>")` before every change it makes and returns the
error it gets back. A fake that makes several changes in one call reports
each, so the check can break the call between them. The example's test:

```go
func TestUnsubscribeDeletes_AfterASetupBrokenAtAnySideEffect(t *testing.T) {
	cfg := testConfig(t, "", nil)

	kittest.AssertTeardownAfterBrokenSetup(t, kittest.BrokenSetup{
		Manifest:    cfg.Manifest,
		Types:       cfg.Types,
		Desired:     subscription,
		NewProvider: func(faults *kittest.Faults) kittest.FaultProvider { return newFakeHetzner(t, faults) },
	})
}
```

The check counts side effects by position, so the block must make them in the
same order on every run. A block that recovers from a broken side effect, say
by retrying it, may answer the subscribe with 200, and the check still checks
the teardown that follows. `kittest.CheckTeardownAfterBrokenSetup` returns the
problems as strings.

## Proving no secret leaks

`kittest.AssertNoSecretLeak` drives your own handler with signed requests that
carry seeded secrets. It fails the test for each place a secret or an OBO
token shows up: an answer from `/hook`, the standard logger's output, or a
line `GET /logs` serves. A problem names the place and shows the secret only
in redacted form.

Seed each secret where your operator reads it: under `secrets`, the
connection secrets, under `secretInputs`, or under `appSecrets`. Mark a request
`Fails` when your code answers it with an error, so the error path runs and
its text is checked too. The check adds a fresh `nonce`, `createdAt` and
`idempotencyKey` to each body, and an OBO token minted for its `blockId`,
`orgId`, `appId` and `subscriptionId`. A body's `blockId` must therefore be
your manifest's `metadata.id`. The example's test seeds the Hetzner token and
fails one subscribe on a firewall name another firewall holds:

```go
kittest.AssertNoSecretLeak(t, kittest.SecretLeak{
	Secrets: []string{apiToken},
	Serve: func(logs *webhook.LogBuffer) (http.Handler, *kittest.Signer) {
		signer := kittest.NewSigner(t, "example", 1)
		cfg := testConfig(t, fake.url, logs)
		cfg.JWKSURL = signer.JWKSServer(t)
		h, err := handler.New(cfg)
		if err != nil {
			t.Fatalf("handler.New: %v", err)
		}
		return h, signer
	},
	Requests: []kittest.LeakRequest{
		{Name: "subscribe", Body: subscribe("sub_1")},
		{Name: "subscribe whose firewall name another firewall holds", Body: subscribe("sub_taken"), Fails: true},
	},
})
```

`kittest.RequestBody(t, operation, desired)` builds a request's `Body` from a
`contract.Desired`, as `kittest.AssertBlock` sends it. It leaves out the
`nonce`, `createdAt`, `idempotencyKey` and OBO token, the platform's signed
on-behalf-of token, that `kittest.AssertNoSecretLeak` adds itself. A block whose declared-resources test
already describes its subscription sends that same subscription here, with no
body of its own.

The check also reports a fixture whose passing would prove nothing: a seeded
secret that is empty or in no request body, no request marked `Fails`, a
`Fails` request that answers below 400, a body the kit's decoder refuses, an
answer of 401, a `Serve` that replaces the standard logger's writer, and a
`GET /logs` that answers other than 200 or serves no lines. While it runs, the
check sends the standard logger to its own capture as well as to `/logs` and
the earlier writer, so the test must not run in parallel with a test that
logs. `kittest.CheckNoSecretLeak` returns the problems as strings.

## Proving a replacement

A block that keeps data declares it under `spec.continuity`, as [The state a
block keeps](manifest.md#the-state-a-block-keeps) explains, and carries it
across a replacement of its server with the `snapshot` and `restore`
operations. A replacement is an upgrade the user confirms in which the block
creates a resource that holds data again, such as its server, on the same
subscription. A unit is one entry under `spec.continuity`, and a handover is
the string a snapshot answers for the restore to read. A block whose manifest
gives a unit `handover: snapshot` proves the whole sequence with
`kittest.AssertReplacement` in a test named `TestReplacementDrill`, which
blockverify's `replacement` suite requires. A block that declares no state, or
only state handed over by `none`, writes no such test.

```go
func TestReplacementDrill(t *testing.T) {
	dir := t.TempDir()
	kittest.AssertReplacement(t, kittest.Replacement{
		Block: testBlock(t, dir), // your own helper, described below
		Unit:  "app-data",
		Data:  &volumeData{dir: dir},
	})
}
```

The drill and the block must look at the same data. Here `testBlock` is a
helper of your own that builds the `kittest.Block` that `TestDeclaredResources`
passes, with the block under test keeping the unit `app-data` under `dir`. The
block's `Snapshot` then copies that directory out and its `Restore` writes it
back, while the drill writes, destroys and reads the same directory through
`volumeData`.

| Field | What you supply |
|---|---|
| `Block` | The same `kittest.Block` `AssertBlock` takes, so the drill serves your block through `handler.New` as the engine reaches it |
| `Unit` | The name of a `spec.continuity` entry whose handover is `snapshot` |
| `Data` | Your view of the data the unit keeps, a `kittest.DrillData`, shown below. `Replace` destroys the live state as a lost server would and leaves it empty. The drill reads the state after `Replace` and fails when a known value is still there, since a value that was never lost proves no restore |

`kittest.DrillData` is three methods over the unit's live data, which the
drill calls and your test implements:

```go
type DrillData interface {
	Write(ctx context.Context, data map[string]string) error
	Read(ctx context.Context) (map[string]string, error)
	Replace(ctx context.Context) error
}
```

For a unit kept as files in one directory, the `volumeData` of the example
above writes each value as a file, reads the files back, and empties the
directory. The drill's values are named `alpha`, `beta` and `gamma`, which are
safe as file names, and the code needs the `context`, `os` and `path/filepath`
packages:

```go
type volumeData struct{ dir string }

func (v *volumeData) Write(_ context.Context, data map[string]string) error {
	for name, value := range data {
		if err := os.WriteFile(filepath.Join(v.dir, name), []byte(value), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (v *volumeData) Read(context.Context) (map[string]string, error) {
	entries, err := os.ReadDir(v.dir)
	if err != nil {
		return nil, err
	}
	data := map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(v.dir, e.Name()))
		if err != nil {
			return nil, err
		}
		data[e.Name()] = string(raw)
	}
	return data, nil
}

func (v *volumeData) Replace(context.Context) error {
	if err := os.RemoveAll(v.dir); err != nil {
		return err
	}
	return os.Mkdir(v.dir, 0o700)
}
```

The drill subscribes the block and writes three known values through
`Data.Write`. It sends a `snapshot` and keeps the handover the answer
publishes under `contract.HandoverOutputKey`. While the snapshot answers
pending, the drill sends it again within the same ten seconds `AssertBlock`
allows a pending answer, each resend carrying the first send's `createdAt` as
`settlesAt`. It then calls `Data.Replace`, loses each
stateful resource from the provider, and sends an `upgrade` so the block
creates them again. It then sends a `restore` carrying the handover and
validates every declared resource until it reads present and healthy. Every
request from the snapshot on carries `replacing: true`, which the block reads
as `d.Replacing`, as
[Snapshotting and restoring state](handler.md#snapshotting-and-restoring-state)
explains. The drill reads the data back through
`Data.Read` and fails with one message per problem, as in these two:

```text
replacement lost datum "beta"
resource "aws.ebs-volume": reads unhealthy after the restore: the volume is still creating, attaching or detaching (the restored volume reports no attachment)
```

A snapshot still pending after those ten seconds fails as `the snapshot of
"app-data" still answered pending after 10s`, followed by the block's last
detail. A value that comes back changed fails as `replacement changed datum`. A
resource that reads unhealthy passes only if it turns healthy within the same
ten seconds `AssertBlock` allows. The drill logs one line that
names its unit and the stages it ran, as in `kittest.AssertReplacement drill
of "app-data" ran: subscribe, write, snapshot, replace, upgrade, restore,
observe, read-back`. A block that hands several units over by snapshot calls
`AssertReplacement` once for each, since blockverify reads those lines and
fails a block that left one undrilled. `kittest.CheckReplacement` returns the
problems as strings. A block whose `Snapshot` and `Restore` call the kit's
shared hooks, which [The continuity hooks](helpers.md#the-continuity-hooks)
describes, writes the same `TestReplacementDrill`, and the kit's own fixture
built on those hooks passes it.

## Proving a re-driven subscribe resumes the work

A block with work that outlasts one call, as [Serving lifecycle
calls](handler.md#work-that-outlasts-one-call) describes, proves its re-drive,
the fresh subscribe the engine sends once the long work is done, with
`kittest.AssertVerbSemantics`. It takes a `kittest.VerbSeams`, a struct of
functions your test supplies, each driving one property against your own
handler. Only a block with such work sets `Redrive`. Every other function in
the table is required:

| Function | What it does, and what the check expects |
|---|---|
| `Subscribe func() (resourceCount int, err error)` | Subscribes and counts the resources that exist. A second call must return the same count |
| `Unsubscribe func() (remaining int, err error)` | Unsubscribes and counts the resources left, which must be zero |
| `UnsubscribeWhenAbsent func() error` | Unsubscribes when nothing exists, which must return no error |
| `Upgrade func() (preservedExistingState bool, err error)` | Upgrades and reports whether what existed before is still there, which must be true |
| `ValidateWhileConverging func() (pending bool, isError bool)` | Validates a resource still coming up, which must be pending and no error |
| `ValidateWhenDead func() (pending bool, isError bool)` | Validates a resource that will not recover, which must not be pending |
| `Redrive func() (RedriveRun, error)` | Runs the long work across its calls and returns what each answered |

A `kittest.RedriveRun` has these fields:

| Field | What the run reports |
|---|---|
| `FirstPending` | The first subscribe answered `pending:true`, leaving the work in flight |
| `Redrive` | The validate after the work finished answered `redrive` beside `pending` |
| `Settled` | The re-driven subscribe answered without `pending` |
| `Changed` | How many resources the first subscribe made that the re-driven one changed |

The check fails a run that misses any of the first three, and one whose
`Changed` is above zero, since a re-drive must resume from what it observes
instead of redoing work. `kittest.CheckVerbSemantics` returns the problems as
strings.

`kittest.VerbSeamsOverHandler(t, manifest, fake)` checks what the kit's
handler does with your manifest before your own code is involved. It returns a
`kittest.VerbSeams` with every function but `Redrive` filled in, each driving
a handler that serves your manifest through `handler.New` with `fake`, a
`kittest.FakeResource`, as the block's code and as the observer of every
resource the manifest declares. Each request is signed for your manifest's
block. The zero `FakeResource` behaves correctly, so this test passes when the
handler serves every verb property for the resources your manifest declares:

```go
func TestManifestServesEachVerb(t *testing.T) {
	kittest.AssertVerbSemantics(t, kittest.VerbSeamsOverHandler(t, manifestYAML, &kittest.FakeResource{}))
}
```

The fake replaces your block's code, so this proves nothing about it. The
functions you write against your own handler, described above, are the ones
that judge your code.

## Proving the hosts your block reaches

A block's manifest lists under `spec.reaches` every outside host its operator
calls, such as `api.example.com`, as
[The hosts an operator calls](manifest.md#the-hosts-an-operator-calls)
explains. On a hosting cluster, the operator reaches the outside only through
the egress guard, a proxy that admits each block to the hosts its `reaches`
names and refuses every other. A host missing from the list therefore fails
on the cluster, and a host listed but never called widens what the guard lets
through. The guard also admits the platform's own origin for every block, so
a call to the platform, such as the fetch of its signing keys, needs no entry.
[Calling out through the egress guard](helpers.md#calling-out-through-the-egress-guard)
explains the guard and the forwarder your `main` starts to reach it.

Two checks prove the list from your tests. The first records every host your
tests call and holds that record against `reaches`. The second runs your
block's own `main` and checks that it starts the forwarder before it calls
out. blockverify requires neither yet. Add both when your operator calls any
outside host.

### Recording the hosts your tests call

`kittest.RunRecordingEgress` wraps your package's test run. It starts an
egress recorder, a proxy that notes each host a call asks it for, and points
`HTTPS_PROXY` at it, clearing `NO_PROXY` so no call goes past it. Each call your
code makes through Go's default proxy setting then reaches the recorder under
the real host name, such as `api.example.com:443`. When every test has run,
the check fails the package for each of these:

- a host your tests called that no `reaches` entry admits;
- an entry no test called, judged only after a whole run that passed, since a
  run filtered by `-run`, `-skip` or `-short` leaves calls out.

When [`test-shards`](ci-template.md#splitting-slow-tests-across-runners) splits
your tests across several runners, each runner still fails on a host no entry
admits. It cannot judge an entry its own tests left unreached, since a test on
another runner may call that host, so it reports the entry instead. The
`coverage` job joins the reports and fails on each entry that every runner left
unreached. For this, require the same block-kit release in `go.mod` as your
workflow's `uses:` line names.

Call it from your package's `TestMain`, passing the manifest your operator
embeds:

```go
//go:embed manifest.yaml
var manifestYAML []byte

func TestMain(m *testing.M) {
	kittest.RunMainWhenAsked(main)
	os.Exit(kittest.RunRecordingEgress(m, manifestYAML, answerAsTheVendor))
}

var fakeVendor = httptest.NewServer(vendorRoutes())

// answerAsTheVendor sends every call to fakeVendor, whatever host it names, so the reaches check judges the host.
func answerAsTheVendor(target string) (string, error) {
	return fakeVendor.Listener.Addr().String(), nil
}
```

`vendorRoutes` stands for your own handler that answers as the vendor's API.

`kittest.RunMainWhenAsked` belongs to the second check, described below, and
returns at once in an ordinary test run.

The third argument, the answer function, decides who answers each call. It
receives the `host:port` the call asked for and returns the `host:port` of a
plain HTTP test server, such as an `httptest.Server` your test started. To
refuse a call, it returns an error. The recorder answers the call as the host
it named, with a certificate only `kittest.EgressTransport` trusts, then
relays it to your server. Your code therefore keeps its real base address and
host name, and the test builds its HTTP client on `kittest.EgressTransport()`
instead of Go's default transport. A call the function refuses, or any call
when the function is nil, is still recorded and answers 502.

The recorder calls the function again for each request, even over a
connection the client keeps open. A test can therefore start a new server
between two calls and point the function at it, and the next call reaches
the new server.

Pass the bytes of your `manifest.yaml`, not a list typed in the test, so the
file the cluster reads is the one judged. `kittest.CheckReaches` runs the same
comparison on any list of hosts, and `contract.ReachTemplate.Admits` judges
one host against one entry. An entry that is one whole-name placeholder, such
as `{appHost:name}`, admits every host on its port, so the check never reports
a host as unlisted while such an entry is on that port.

The recorder sees only HTTPS calls that follow `HTTPS_PROXY`. A plain HTTP
call, or one through a transport that sets no proxy, never reaches it. The
second check catches such a call in your `main` only when `main` looks the
host's name up itself, as the next section explains.

### Proving main starts the forwarder first

`kittest.AssertCallsOutThroughTheGuard` starts your test binary twice as a
separate process that runs your `main`, then sends it a request that makes it
call out. It stands in for the guard with a second recorder, and both
recorders note each call and then refuse it with a 502, so `main` sees its
call out fail and answers as it does when a vendor is down:

1. With the guard's two settings named, every call the check can see must
   reach the stand-in guard carrying the token the settings point to, and
   none may go out past it. The settings are
   `egressnames.GuardAddressSetting` and `egressnames.TokenFileSetting`.
2. With no guard named, every call the check can see must go out through
   `HTTPS_PROXY`, carrying no token.

A call reaches the stand-in guard only when `main` called
`egressforward.Start` before it, since Go reads `HTTPS_PROXY` once, so the
first run proves the order.

In both runs the check also fails for each of these:

- a host name `main` looked up through Go's default resolver, which shows a
  call that went past every proxy, such as a plain HTTP call or one through a
  transport with no proxy;
- a host `main` called that no `reaches` entry admits;
- the stand-in guard's token in `main`'s output.

The check sees only what reaches its recorders and what `main` looks up
through Go's default resolver. It cannot see a call `main` dials to an address
literal, such as `http://203.0.113.9/`, or a name `main` looks up through a
`net.Resolver` of its own, set directly or as a `net.Dialer`'s `Resolver`.
Such a call leaves the test process unseen, and the check passes. On a
cluster, the network rule of a namespace labelled
`mitstack.dev/egress-guard-only` is what stops it. The check logs this limit
each time it runs, and a passing run shows that line only under `go test -v`.

A call that a package-level initializer makes before `main` runs reads the
proxy setting before `egressforward.Start` sets it. Go keeps that first
reading, so every later call skips the guard and the first run fails. The
initializer's own call is not seen.

The check prints everything `main` writes to its output, and `main` inherits
the test process's settings. It holds back the stand-in guard's token
wherever it prints that output, a failed start included, but any other
secret `main` logs reaches the test log.

Your `TestMain` must call `kittest.RunMainWhenAsked(main)` before anything
else. When the check starts the binary, that call runs `main` in place of the
tests. Fill `OperatorProcess` with:

- `ListenSetting`, the setting `main` reads its listen address from. The check
  sets it to a free loopback address, such as `127.0.0.1:41234`, and waits
  until that exact text appears on `main`'s standard output or standard
  error, so `main` must log the address once it listens there, as
  `log.Printf("listening on %s", addr)` after `net.Listen` does;
- `Manifest`, the same manifest bytes;
- `Env`, each further setting `main` needs, as `NAME=value`;
- `CallOut`, which sends a request to `base`, the address `main` serves on,
  such as `http://127.0.0.1:41234`, and returns once `main` has answered.

```go
kittest.AssertCallsOutThroughTheGuard(t, kittest.OperatorProcess{
	ListenSetting: "LISTEN_ADDR",
	Manifest:      manifestYAML,
	Env:           []string{"VENDOR_TOKEN=test"},
	CallOut: func(tb testing.TB, base string) {
		resp, err := http.Post(base+"/sync", "application/json", strings.NewReader(`{}`))
		if err != nil {
			tb.Fatalf("POST %s/sync = %v", base, err)
		}
		_ = resp.Body.Close()
	},
})
```

The check judges the calls `main` makes before `CallOut` returns, then stops
the process. A call `main` starts later, such as a retry in the background, is
not judged, so make `CallOut` wait for the answer that follows the call out.

### Proving main fetches its jobs only once enrolled

The sender is the part of `helpers/sender` that enrols a copy and fetches its
jobs. `kittest.AssertFetchesJobsOnlyOnceEnrolled` proves your `main` starts
the sender in the same process as its server, and answers each fetched job
through the same routes that answer the platform's calls. Your `main` starts it
by calling `sender.Serve` with a `sender.Serving`, whose `Server` is the
`http.Server` with your routes, `Listener` its listener, `Config` the result of
`sender.ConfigFromEnv(os.Getenv)`, `StopLimit` how long a stop waits for work in
flight, and `Release` the handler from `handler.New`.
The helpers guide's section on
[starting the sender](helpers.md#starting-the-sender) shows the whole call. A [copy](https://github.com/mitstack-eu/mitstack-workspace/blob/main/docs/glossary.md#copy)
is one running instance of an operator release, an
[enrolment](https://github.com/mitstack-eu/mitstack-workspace/blob/main/docs/glossary.md#enrolment)
is the platform's record that a copy may fetch its block's requests, and each
request it fetches is a
[job](https://github.com/mitstack-eu/mitstack-workspace/blob/main/docs/glossary.md#job).
The sender reaches the platform on three agent routes: `/v1/agent/enrol` to
enrol, `/v1/agent/fetch` to fetch a job and `/v1/agent/send` to send back its
result. The check stands in for those routes with a test server of its own,
and starts your test binary three times as a separate process that runs your
`main`:

1. With no enrolment code and no token file, it signs your call with the key you name as
   `Signer` and posts it to `/hook`, the route your `main` serves the
   platform's calls on, and keeps the answer.
   `main` must write the sender's line `sender: no enrolment` and open no
   connection to the agent routes, a failed one included.
2. With an enrolment code, the stand-in hands your call out as a job. `main`
   must enrol with that code, fetch the job with a bearer token, and send back
   the answer `/hook` gave in the first run, naming the job it fetched.
3. Once the second run passes, the check gives `main` a token file, as a
   cluster would, and no code. `main` must enrol with that token, naming a
   block id and a version, and then pass as in the second run. The kit
   handler is what `handler.New` returns, and the sender reads that block id
   and version from it, through its `Release` method. Your routes are a plain
   mux with no such method, so `main` must hand the sender the kit handler as
   well. A `main` that calls `sender.Run` with its routes fails only this run,
   and the check quotes the sender's refusal. A `main` that calls
   `sender.Serve` with its routes as `Server.Handler` and no `Release` is
   refused at its first start, so it fails the first run. To pass, set
   `Release` to the kit handler, as
   [Starting the sender](helpers.md#starting-the-sender) shows.

The check fails when `/hook` answers 401 or 403, since `main` then does not
trust `Signer` and the later runs prove nothing. It returns the first run's
status and body, so your test can compare them with what your handler answers
the same call. Your `TestMain` must call `kittest.RunMainWhenAsked(main)`
first, as "Proving main starts the forwarder first" above sets out. Fill
`FetchingProcess` with:

- `ListenSetting`, the setting `main` reads its listen address from, which
  `main` must log once it listens there;
- `Env`, each further setting `main` needs, as `NAME=value`;
- `Signer`, the `kittest.Signer` that signs the call and the job, whose key
  set `main` must trust through `Env`;
- `Operation` and `Body`, the call's verb and its signed body.

In this example, `MITSTACK_JWKS_URL` is the setting your `main` reads the
platform's key set from, and `signer.JWKSServer(t)` serves the key set
holding `signer`'s key. Set it even when your `main` reads the address through
`sender.JWKSURLFromEnv`. That function prefers a set `MITSTACK_JWKS_URL` over
the origin, and the check's stand-in for the platform serves no key set beneath
its origin:

```go
signer := kittest.NewSigner(t, "kid-example", 7)
body := []byte(`{"operation":"subscribe","subscriptionId":"sub-example"}`)
status, answer := kittest.AssertFetchesJobsOnlyOnceEnrolled(t, kittest.FetchingProcess{
	ListenSetting: "LISTEN_ADDR",
	Env:           []string{"MITSTACK_JWKS_URL=" + signer.JWKSServer(t)},
	Signer:        signer,
	Operation:     "subscribe",
	Body:          body,
})
if status != http.StatusOK || !strings.Contains(string(answer), `"subscriptionId":"sub-example"`) {
	t.Errorf("main answered the subscribe %d %s; want 200 naming the subscription", status, answer)
}
```

The check sets `MITSTACK_API_ORIGIN`, `MITSTACK_ENROLMENT_CODE`,
`MITSTACK_SENDER_KEY_FILE` and `MITSTACK_PLATFORM_TOKEN_FILE` itself, and
`SSL_CERT_FILE` so that `main` trusts the stand-in's certificate, so `Env` must
leave those five out. `main` must read the four `MITSTACK_*` settings through
`sender.ConfigFromEnv`, as the helpers guide's example does.

## Reading a manifest in a test

`kittest.ReadManifest` parses a manifest file through `contract.ParseManifest`
and fails the test, naming the path, when the file cannot be read or the
parser refuses it. The `kittest.Manifest` it returns embeds the parsed
`contract.Manifest`, so `ID()`, `Version()` and `Block` stay reachable.

`Section` reads a value by dotted key path, such as `spec.lifecycle`, and
returns its typed Go value, so `spec.resources` is a
`[]contract.ManifestResource`. It returns false for a key the manifest leaves
unset, and fails the test for a key the types do not name. `SpecScalar` reads
`spec.<key>` as trimmed text:

```go
m := kittest.ReadManifest(t, "manifest.yaml")
lifecycle, ok := m.Section("spec.lifecycle")
description, ok := m.SpecScalar("description")
```

## Running a workflow script in a test

A test that matches text in a rendered GitHub Actions workflow passes over a
shell error inside a `run:` block, so `kittest` runs the script instead.
`kittest.ReadWorkflowScript` takes the rendered YAML, a job key and the
`name:` of one entry in that job, and returns the entry's `run:` body and `env`.
`kittest.RunWorkflowScript` runs that body under `bash -euo pipefail`, which is
stricter than GitHub's default, and returns its exit code, stdout and stderr.

The body sees no environment from the test process. Its `PATH` holds only the
fakes the test writes and the real tools it names, so a command the test did
not supply exits 127. The reader evaluates no `if:` and no `${{ }}`
expression, and it returns an error naming the line for a YAML shape it does
not read, such as a folded `>` body or an alias.

```go
script, err := kittest.ReadWorkflowScript(rendered, "release", "Cut the tag")
if err != nil {
	t.Fatal(err)
}
res := kittest.RunWorkflowScript(t, script, kittest.ScriptRun{
	Fakes: map[string]string{"gh": `echo "gh $*"`},
	Tools: []string{"git"},
	Env:   map[string]string{"VERSION": "1.2.3"},
})
if res.ExitCode != 0 {
	t.Fatalf("script exited %d: %s", res.ExitCode, res.Stderr)
}
```

## Running a Kubernetes cluster in a test

A block that installs something in Kubernetes is proven only by a real API
server. `helpers/k3stest` gives your test one: k3s, a small Kubernetes, running
as one node in a privileged Docker container.

```go
//go:build cluster

package yourblock

import (
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/k3stest"
)

const manifest = `
apiVersion: batch/v1
kind: Job
metadata:
  name: greeting
spec:
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: greeting
          image: busybox:1.37.0
          command: ["echo", "hello"]
`

func TestCluster_TheJobRuns(t *testing.T) {
	cluster := k3stest.Start(t)

	cluster.Kubectl([]byte(manifest), "apply", "-f", "-")
	cluster.Kubectl(nil, "wait", "--for=condition=Complete", "job/greeting", "--timeout=3m")

	if got := string(cluster.Kubectl(nil, "logs", "job/greeting")); got != "hello\n" {
		t.Errorf("the job logged %q", got)
	}
}
```

`Start` returns once the cluster can take a pod. When k3s stops first, or the
cluster is not ready three minutes after its container started, the test fails
with the cause and the last 40 lines k3s logged. The container and its volumes
are removed when the test ends, whether it passed or failed.

`Kubectl` hands its first argument to kubectl as input, returns what kubectl
wrote to its output, and fails the test with kubectl's own message. `TryKubectl`
returns the message and the error instead, for a call you expect to be refused.
Check the message for that refusal, since a stopped container is an error too.
`cluster.Name` names both the container and the node, for a `docker` command of
your own. `k3stest.Image` is the k3s image every cluster runs, pinned by digest.

The cluster starts without the parts most blocks do not use: the traefik
ingress controller and metrics-server. It also never evicts a pod or deletes a
finished container because the machine's disk is nearly full, as Kubernetes
does by default.

The same call works on an ordinary Docker engine and on one inside a user
namespace, which some CI runners use to keep a job away from the machine. A
user namespace is a Linux feature that gives a process root rights inside its
own container only. The kernel still refuses that root anything that touches
the whole machine.

Either engine must allow privileged containers. Keep such a test behind a build
tag, as above, so `go test ./...` passes on a machine without Docker, and run it
in a CI step of its own with `-tags cluster`.

## Proving enrolment and signed reports on a scratch server

Some blocks make a server that enrols with the platform: at first boot it
trades a one-use enrolment token for a report token, the bearer token it then
sends its [node reports](helpers.md#signing-a-node-report) under. Each report
is signed, and carries the [key set](helpers.md#signing-a-node-report),
meaning the public keys its signatures check against. A block like that proves
the path end to end only against a platform the server can reach.

`verify/platformstandin` gives your scratch test one: a stand-in, meaning a
small program that answers the platform's enrolment, report and node-reports
routes the way the platform does. It runs on a server in a scratch Hetzner
project, a Hetzner Cloud project kept for tests that serves no user. So your
test never calls the real platform. The stand-in judges each report's proof
with block-kit's own `reportproof.Verify`, which the platform calls too.

The scratch project is a Hetzner Cloud project of your own. In the Hetzner
Cloud console, open the project, then Security, then API tokens, and make a
token with read and write rights. The stand-in makes and deletes servers, SSH
keys and firewalls with it, so keep the project for tests alone.

### How a run starts and ends

A run is one start of the stand-in under the name your test gives it in
`Config.Run`. The name labels everything the run makes, so the run deletes its
own servers and keys and nothing else. It must be 1 to 32 lowercase letters,
digits and hyphens, starting and ending with a letter or digit, since it is
part of the server's name. `Start` refuses any other name. Give each test its
own name: two tests that share one replace and delete each other's servers.

1. `platformstandin.Config.Start` reads that API token from the process
   environment variable `HCLOUD_SCRATCH_TOKEN`. When it is unset, `Start`
   fails naming the variable before it calls Hetzner.
2. It deletes any firewall, server and SSH key labelled
   `platform-standin-run=<run>`, which an earlier start of the same run left.
   It first removes such a firewall from the servers it applies to, since
   Hetzner refuses to delete a firewall that still applies to one.
3. It registers a new SSH key with that label in the project's key store, and
   makes a new server carrying the label, whose root account admits that key.
   The server is of Hetzner's server type `cx23`, the size and price plan
   `Start` asks Hetzner for. It is the stand-in's own server, and a different
   one from the server your block makes, which your test makes later.
4. The server boots with an SSH host key `Start` made, so the first
   connection checks the key instead of trusting whatever answers.
5. `Start` builds the kit's `cmd/platform-standin` for Linux from your test's
   own module, so the program comes from the block-kit version your `go.mod`
   requires. It copies the program to the server with a fresh token, and
   starts it.
6. On the server, the program gets a short-lived Let's Encrypt certificate for
   its own IPv4 address and then serves. `Start` returns once a call from your
   machine reaches it over that certificate, which takes a few minutes. When
   building, copying and starting the program and getting the certificate
   take more than ten minutes together, `Start` gives up, deletes the server
   and key it made, and fails.
7. `Close` asks Hetzner to delete the firewalls, servers and SSH keys labelled
   with the run, and nothing else, removing each firewall from its servers
   first.

A failed `Start` deletes the server and key it made, so only a test that never
calls `Close` leaves them behind, and the next start of the same run deletes
them. `Close` gives each of its three steps a minute: removing the run's
firewalls, then deleting its server, then deleting its SSH key. A step that
runs out of time still leaves the next step its own minute, so a hung firewall
removal does not leave the server running. A deadline on your test's context
that comes sooner still applies. The error says what `Close` could not delete.

### What the stand-in answers

The routes your test calls answer only under the stand-in's token, which is
`standIn.Token`. `Start` makes it fresh for each run, and your test sends it as
the bearer token, in the `Authorization: Bearer` header.

`POST /v1/state-messages` is called by a program that uses the kit's
`helpers/statesender`, as [Sending the state of your
resources](helpers.md#sending-the-state-of-your-resources) describes.

The other two routes are called by the sender, the program `send-report.py`
that the kit's `helpers/reportsender` puts on your block's server. Its timer
is a systemd timer, a unit of the server's service manager that starts a
program on a schedule. This one runs the sender once at first boot and then
every five minutes. Both reach the server through cloud-init, the tool that
sets a new server up at its first boot from the files and commands its maker
hands it. Your block's server has neither until your block's own server code
puts `reportsender`'s files and start command into that cloud-init, as
[Sending a server's own report](helpers.md#sending-a-servers-own-report)
describes and the example below shows.

| Route | Who calls it | What it answers |
|---|---|---|
| `PUT /stand-in/v1/subscriptions/{id}/enrolment-digest` | Your test, through `standIn.Publish` | Records the enrolment token digest the block would publish, which your test publishes for it, under `standIn.Token`. The digest is the unpadded lowercase base32 SHA-256 of the token |
| `POST /v1/cluster-enrolments` | The sender on your block's server, on its first timer run, and again each run until the stand-in accepts it or refuses it for good | A report token for the published digest, once. A token of another digest gets 401 `enrolment refused`, a spent one gets 409, and a body over 4 KiB gets 413 |
| `POST /v1/cluster-reports` | The sender on your block's server, on its timer | 204 for a report under an issued report token, judged and kept. An unknown token gets 401 `report token not recognised`, and a report whose sender address the stand-in cannot read gets 500 and is not kept |
| `GET /v1/subscriptions/{id}/node-reports` | Your test | The newest reports first, up to `?limit`, each with `verdict.reportSignature`, under `standIn.Token`. This route answers 404 `subscription not found` for a subscription with no published digest |
| `GET /stand-in/v1/subscriptions/{id}/next-node-report` | Your test, through `standIn.AwaitNodeReport` | The first report after the sequence `?after` names, a whole number of 0 or more, from the IP address `?from` names when given, written as dotted IPv4 or as IPv6, held until it lands or the request ends, under `standIn.Token`. A request that ends first gets 503, a malformed `after` or `from` gets 400, and this route too answers 404 `subscription not found` for a subscription with no published digest |
| `POST /v1/state-messages` | The state sender of your block's program | 200 with how many messages were `stored` and `unchanged` and a list of those `refused`, each with the platform's reason. The request needs an issued report token and a proof signed by the pinned key. A request may also hold `facts` and a `keySet`, which is pinned when the subscription has none, and later only with a valid `jwksProof`. The answer then lists refused facts under `refusedFacts` and says under `keySetRefused` why a key set was not taken. It names a `factsHoldAt` it cannot use in `factsHoldAtRefused`, and counts the facts it dropped for the platform's limits in `factsDropped`. A request without a `keySet` gets 503 with a `Retry-After` of 30 seconds while none is pinned |
| `GET /v1/subscriptions/{id}/source-facts?name=<fact>` | Your test, or a block's `observe.FactsClient` | The fact's `name`, `value`, `at` and `holdsAt`, the later of `at` and the time its sender vouched for, under `standIn.Token`. A fact the subscription never stated gets 404 with the code `fact_not_found`. One whose `holdsAt` is older than the time `&notBefore=` gives gets 409 with the code `fact_too_old` and both times. A name or time that cannot be read gets 400, and a subscription with no published digest gets 403 |
| `PUT /stand-in/v1/subscriptions/{id}/bound/{bound}` | Your test, at `platformstandin.BindPath` | 204, and from then on the sender of `{id}` may also send states of `{bound}`, as if an app were bound to it, under `standIn.Token` |
| `GET /stand-in/v1/subscriptions/{id}/next-state-request` | Your test, at `platformstandin.NextStateRequestPath` | The first request of state messages after the sequence `?after` names that the stand-in answered with 200, held until it lands or the read ends, under `standIn.Token`. The answer is a `platformstandin.ReceivedStateRequest`, whose `Refused` lists the messages that do not count, so check that it is empty |

The report judgement follows the platform, which
[Signing a node report](helpers.md#signing-a-node-report) describes. The first
key set a report carries is pinned, meaning recorded as the set every later
report must be signed by. Each report carries a proof in its
`Mitstack-Report-Proof` header. When a pinned key signed that proof, the report
is listed `signed` in `verdict.reportSignature`. A proof signed by another key
is listed `refused` with the reason `reportproof.Verify` gives. A report with
no proof is `unsigned` until the server first signs one, and `refused` after
that.

The stand-in differs from the platform in eight ways:

1. It keeps a pinned key set against any other set a node report carries. Such
   a report is still kept, but its new set is ignored and its proof is
   checked against the pinned set, so a report signed only by a new key is
   listed `refused`. The platform takes a new set when the report's
   `jwksProof` member, a signature over the new set by a pinned key, checks
   out. The stand-in takes a new set that way only from a request of state
   messages.
2. Its enrolment route, `POST /v1/cluster-enrolments`, answers 401
   `enrolment refused` for a subscription with no published digest, where
   the platform answers 503. That route checks the sender's token against
   the subscription's digest, and with no digest there is nothing to match,
   so it refuses the token as it would a wrong one. The `GET` routes your
   test calls already hold the stand-in's token, so they answer 404
   `subscription not found` for that subscription rather than 401.
3. Its verdict holds `reportSignature` alone.
4. `Close` returns once Hetzner accepts the deletes, not once the server is
   gone, so the server may still be listed as `deleting` for a short while.
5. It keeps a report whose JSON holds `\u0000`, where the platform answers 400.
6. It takes a state message of any resource name, where the platform refuses one
   the subscription does not have. It also limits no sender's rate, so it never
   answers 429.
7. It counts every change of one resource within one request as stored, where
   the platform stores only the newest of them.
8. It answers `source-facts` for every published subscription, where the
   platform answers a block only for a subscription bound to the block's own.

### Starting the stand-in from a test

Put the test behind the `scratch` build tag, so CI never runs it:

```go
//go:build scratch

package yourblock_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reportsender"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

// makeServer and deleteServer stand for your block's own code that makes its server in the scratch Hetzner project,
// with writeFiles as cloud-init's write_files entries and runcmd as its runcmd lines, and deletes it.
var (
	makeServer   func(ctx context.Context, writeFiles []reportsender.File, runcmd []string) (serverID int64, err error)
	deleteServer func(ctx context.Context, serverID int64) error
)

func TestScratch_ServerEnrolsAndSignsItsReports(t *testing.T) {
	ctx := t.Context()
	standIn, err := platformstandin.Config{Run: "myblock-enrol"}.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := standIn.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})

	subscriptionID := "sub_" + rand.Text()
	enrolmentToken := rand.Text() + rand.Text()
	sum := sha256.Sum256([]byte(enrolmentToken))
	enrolmentDigest := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
	if err := standIn.Publish(ctx, subscriptionID, enrolmentDigest); err != nil {
		t.Fatal(err)
	}

	ctx = events.WithEnvelope(ctx, events.Envelope{SubscriptionID: subscriptionID, Callback: &events.Callback{
		URL: standIn.Origin + "/v1/webhooks/operator-events", Token: standIn.Token,
	}})
	files, err := reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: `echo '{"ready": true}'`}.Render(ctx)
	if err != nil {
		t.Fatal(err)
	}
	serverID, err := makeServer(ctx, files, []string{reportsender.StartCommand})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := deleteServer(context.Background(), serverID); err != nil {
			t.Error(err)
		}
	})
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	report, err := standIn.AwaitNodeReport(waitCtx, platformstandin.ReportWait{SubscriptionID: subscriptionID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report.Verdict), `"signed"`) {
		t.Errorf("the server's first report has the verdict %s; want it signed", report.Verdict)
	}
}
```

Block-kit does every step of the example except making and deleting the
server, which are your test's. Put the same code your block's subscribe calls
to make its server in place of `makeServer`, and its delete code in place of
`deleteServer`.

`makeServer` hands the server's cloud-init two lists. `files` holds the
sender and everything it needs on the server, the systemd timer included, and
each one becomes a `write_files` entry, a file cloud-init writes at first
boot. `reportsender.StartCommand` is the one shell command that starts the
timer, and it goes in `runcmd`, the commands cloud-init runs once the files
are written. Without that command nothing starts the timer, so the server
sends no report and the wait below runs out with no other sign of why.
[Sending a server's own report](helpers.md#sending-a-servers-own-report)
shows both lists.

`makeServer` must make the server in the scratch Hetzner project, with that
project's token, the one `Start` reads from `platformstandin.TokenVariable`,
which is `HCLOUD_SCRATCH_TOKEN`. `CutOutbound`, the cut described below,
makes its firewall in that project, and a Hetzner token reaches only its own
project's servers, so it cannot cut a server in any other. When your block's server code takes the
kit's Hetzner Cloud client, build it as
`cloud.New(os.Getenv(platformstandin.TokenVariable))`, from
`capabilities/hetzner/cloud`, and use the same client in `deleteServer`.

`ReadinessCheck` is a shell command of your block's that says whether its
server is ready. The JSON object it prints becomes the report's `state`. The
example's `echo` prints `{"ready": true}` every time, so its server always
reports ready. A check that fails, by exiting non-zero or printing no JSON
object, still sends a report, whose `state` holds only an `unreadable` member
saying why, as in `{"unreadable": "the readiness check exited 3"}`.

Your block's server carries your block's labels, not the run's, so `Close`
does not delete it. The example's own `t.Cleanup` deletes it through
`deleteServer`.

`AwaitNodeReport` returns when the report lands, since the stand-in holds the
request open until then rather than your test asking again and again. It
sets no limit of its own, so bound the wait with a context that has a
deadline, as the example's `context.WithTimeout` does: `t.Context()` has none.
When that context ends first, `AwaitNodeReport` returns an error that wraps
the context's own, `context.DeadlineExceeded` for a timeout, so
`errors.Is` tells it apart from a refusal, which names the status the
stand-in answered.

The sender's timer starts when cloud-init runs `reportsender.StartCommand`,
once it has written the files at the server's first boot. The first report
comes about a second later, then one every `reportsender.ReportInterval`,
five minutes.

The report it returns carries a `Sequence`, which counts the subscription's
reports from 1, and `From`, the address the server sent it from. To wait for
the next report, pass the last one's `Sequence` as `ReportWait.After`. A
report that landed before the call is returned at once, so your test misses
none. When two servers report under one subscription, set `ReportWait.From`
to one server's public address to wait for that server's report alone. The
stand-in serves with nothing in front of it, so the address it sees is the
server's own.

`ReportWait.From` is a `netip.Addr`, such as
`netip.MustParseAddr("203.0.113.5")`, and its zero value waits for a report
from any address. On the route it is the `?from` query value, the address as
text, IPv4 in dotted form or IPv6. An IPv4 address written in IPv6 form, as
`::ffff:203.0.113.5`, matches the same server as `203.0.113.5`.

`subscriptionID` is any id your test makes up, since the stand-in serves only
your test. `enrolmentDigest` is the unpadded lowercase base32 SHA-256 of the
enrolment token, the form the platform publishes. The events envelope makes
`standIn.Origin` the platform's origin for `reportsender`, which
[Sending a server's own report](helpers.md#sending-a-servers-own-report)
describes, so the server's sender enrols and reports there. The stand-in
answers no events route, so make the server through your block's own server
code rather than a whole lifecycle handler that reports progress.

Run it with the scratch project's token in the environment:

```bash
HCLOUD_SCRATCH_TOKEN=<scratch project token> go test -tags scratch -run TestScratch_ -count=1 -timeout 60m ./...
```

The limits in this guide's examples add up to about 41 minutes at worst. `Start`
first clears what an earlier start left, a minute for each of `Close`'s three
steps, then gets ten minutes to build the stand-in, copy it to its server and
have it serve. Then come ten for the first report, five for the cut below, ten
for the quiet wait after it, and three more for the final `Close`. No limit
covers making the stand-in's server and SSH key through Hetzner, or your
block's own make and delete, and an hour leaves room for those. Go's default
of ten minutes would stop the test part way.

### Cutting a server's outbound traffic

A test of what a server does when it cannot reach the platform calls
`CutOutbound`:

```go
func (s *Scratch) CutOutbound(ctx context.Context, serverID int64) error
```

It applies a firewall labelled with the run to that server, and returns once
Hetzner has applied it. The firewall's one rule admits outbound ICMP, and
Hetzner drops every outbound packet a firewall with an outbound rule does not
admit, so every connection the server opens fails. `CutOutbound` gives up
after five minutes, or sooner when your test's context has an earlier
deadline, and its error names the server. `Close` removes the firewall from
the server and deletes it, and leaves the server, which is your block's.

To prove the server stops reporting, cut it straight after a report, then
wait for the next with `After` set to that report's `Sequence` and expect
none. Continuing the example above, with `errors` imported:

```go
if err := standIn.CutOutbound(ctx, serverID); err != nil {
	t.Fatal(err)
}
quiet, cancelQuiet := context.WithTimeout(ctx, 2*reportsender.ReportInterval)
defer cancelQuiet()
late, err := standIn.AwaitNodeReport(quiet, platformstandin.ReportWait{SubscriptionID: subscriptionID, After: report.Sequence})
if !errors.Is(err, context.DeadlineExceeded) {
	t.Errorf("after the cut, AwaitNodeReport = report %d, %v; want no report", late.Sequence, err)
}
```

Two report intervals cover the sender's next run, even when systemd starts it
up to a minute late.

### Recording the connections your test opens

`platformstandin.CaptureConnects` runs a function, `during`, with `strace`
attached to your test's process:

```go
func CaptureConnects(during func()) ([]netip.AddrPort, error)
```

`during` takes no arguments and returns nothing. The slice holds the address
and port of every connection your test's process, its threads and the
children it starts opened while `during` ran, whether or not each succeeded.
An address mapped from IPv4 into IPv6 comes back as plain IPv4. A test checks
with it that the code it calls reaches only the hosts it should. This example
checks that the code reaches only the stand-in:

```go
standInAddr := netip.MustParseAddr(strings.TrimPrefix(standIn.Origin, "https://"))
connects, err := platformstandin.CaptureConnects(func() {
	callYourBlock(ctx)
})
if err != nil {
	t.Fatal(err)
}
for _, c := range connects {
	if c.Addr() != standInAddr {
		t.Errorf("the block connected to %s; want only the stand-in at %s", c, standInAddr)
	}
}
```

`callYourBlock` stands for the code whose connections you check. `Start` sets
`standIn.Origin` to `https://` followed by the stand-in server's IPv4
address, so trimming the scheme leaves that address. The check suits code
that dials IP addresses only. Code that looks a name up also connects to the
DNS name server, as the list below says, and this loop would report that as
a stray connection.

`CaptureConnects` is built on Linux alone, so a test that calls it does not
build on any other system. Put such a test behind the `linux` build
constraint as well as `scratch`.

What the slice holds, and what it never holds:

- It records only what your test's process opens, never the connections your
  block's server opens. `strace` traces the process it attached to and no
  other machine.
- Only a connection to an IPv4 or IPv6 address and port appears, so a Unix
  socket never does.
- A UDP socket appears when the code connects it. Go's own DNS resolver
  connects one to the name server it asks, such as `127.0.0.53:53`. When a
  name resolves to two or more addresses, it also connects one to each of them
  at port 53, which sends nothing, to learn which local address would reach
  each and so order the answers. So an address in the slice does not by
  itself mean your test sent it anything.
- A hostname never appears, only the address it resolved to.

It needs `strace` on the machine. It also needs Yama, a Linux security module
that limits which process may trace another, to let `strace` trace your test.
Check Yama's setting with `cat /proc/sys/kernel/yama/ptrace_scope`:

| Setting | Who may trace a process | What the capture does |
|---|---|---|
| 0 | Any process of the same user | Works as is |
| 1, the usual default | Only the process's ancestors, and `strace` is your test's child | Calls `prctl(PR_SET_PTRACER)` to name that one `strace` as allowed, and works |
| 2 | Only a tracer holding `CAP_SYS_PTRACE`, which root holds | Works only when the test runs as root |
| 3 | No process | Cannot work |

A container's own security settings may refuse tracing too.

The capture fails without running `during` when `strace` has not attached 30
seconds after the capture started it, naming what `strace` said. It fails
when `strace` exits before `during` returns, since a part of `during` then
went unrecorded. That holds for an interrupt another process sends while
`during` runs, too.

When `during` returns, the capture checks that `strace` is still running,
then sends it an interrupt, on which `strace` stops tracing and exits.

One case slips through. Suppose another process interrupts `strace` just
before `during` returns. `strace` then stops tracing and exits, which takes a
moment. If the capture checks within that moment, `strace` still looks alive,
so the capture takes the exit for one its own interrupt caused and passes.
The connections made after `strace` stopped tracing and before `during` ended
are then missing from the slice.

Only another process interrupting `strace` causes this, and nothing in the
kit sends `strace` an interrupt except the capture itself. So you need do
nothing unless something else on the machine signals processes while your
test runs.

A `strace` still running 30 seconds after the capture's interrupt is killed,
and the capture fails naming what it said. When the system refuses the
interrupt, the capture kills `strace` and fails naming the refusal. When the
system refuses a kill, at any point, the capture fails at once naming that
refusal, rather than wait on a `strace` that may never exit.

The capture also fails when `strace` recorded a connection to an IP address
that the capture could not read, and when it recorded a line in a form the
capture does not recognise. A changed `strace` format would otherwise read as
a `during` that opened no connection. When `during` ends its goroutine, as
`t.Fatal` does, the capture still detaches `strace`.

The code is in `verify/platformstandin`: `platform.go` holds the routes,
`scratch.go` the start, close, report wait and outbound cut, `capture_linux.go`
the connect capture, and `serve.go` the certificate.
