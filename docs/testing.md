# Testing a block

This page is for a block author who writes a block's tests. It lists the tests
that every block needs, and explains the one that runs your block through its
whole life. The checks are in `verify/kittest`. Each serves your block through
`handler.New`, sends it signed requests as mitstack does, and fails your test
with one error for each problem.

| To test this | Read |
|---|---|
| Two instances that get the same call | [Testing several instances](testing-several-instances.md) |
| A removal after a failed setup, and that no secret leaks | [Testing removal and secrets](testing-removal-and-secrets.md) |
| Data that survives a replacement, and work that outlasts a call | [Testing replacements and long work](testing-replacements.md) |
| The outside hosts your operator calls | [Testing your outside calls](testing-outside-calls.md) |
| A real server that enrols and reports | [Testing on a scratch server](testing-on-a-scratch-server.md) |

## The tests your block needs

`blockverify` finds each test by its name, runs it, and fails a block without it.

| Test name | Needed when | The check it calls |
|---|---|---|
| `TestDeclaredResources` | Always | `kittest.AssertBlock` |
| Starts with `TestUnsubscribeDeletes` | Always | `kittest.AssertTeardownAfterBrokenSetup`, or code of your own |
| Starts with `TestNoSecretLeak` | Always | `kittest.AssertNoSecretLeak` |
| `TestReplacementDrill` | The manifest hands state over by `snapshot` | `kittest.AssertReplacement` |
| `TestNoSecretLeak_VerifyConnection` | The operator answers `verify-connection` | `kittest.AssertNoSecretLeak`, with such a request |
| `TestGuardedClient` | The operator answers `verify-connection` | `kittest.AssertGuardedClient` |

The example block's
[`block_test.go`](../examples/hetzner-firewall/block_test.go) holds the first three
against a fake Hetzner API.
[What blockverify judges](block-checks.md#what-blockverify-judges) adds one rule: the
file with a removal or secret test may not use `kittest.FakeResource`.

Each check in the table has a second form whose name starts with `Check`, such as
`kittest.CheckBlock`. It returns the problems as strings instead of failing the test.

### The client for a typed credential

`kittest.AssertGuardedClient(t, newClient)` takes the function that builds your
client, a `func(hosts []string) *http.Client`. It proves that the client refuses
plain HTTP, a redirect, an undeclared host and a loopback, private, link-local or
unspecified address, each before a connection opens. The client of
`guardedhttp.New(guardedhttp.Config{Hosts: hosts})` passes.

## Running the whole life of a block

`kittest.AssertBlock` plays mitstack. The drawing shows the calls it sends, and
that it asks your fake provider, never your block, what is really there. It was read
from `verify/kittest/block.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant T as AssertBlock
    participant B as Your block
    participant F as Your fake provider
    loop until settled, 10 seconds at most
        T->>B: subscribe, then validate
        B->>F: create and read
        B-->>T: state of each resource
    end
    T->>B: the same subscribe, to a second instance
    T->>F: list what carries the subscription's id
    F-->>T: objects, compared with your answer
    opt Upgrade is set
        T->>B: validate, then upgrade
        B-->>T: what it replaced
    end
    T->>F: lose every resource
    T->>B: validate
    B-->>T: no longer present
    T->>B: upgrade, to make them again
    loop until absent, 10 seconds at most
        T->>B: unsubscribe
        B->>F: delete and read
        B-->>T: absent, or not yet
    end
```

The check sends the `subscribe` or `upgrade` again when an answer asks for
`redrive`. A `validate` that follows such a call until it is done may write. Every
other one is [read-only](answer-a-validate.md#when-a-validate-may-write), and a block
that commits or writes on it fails.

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

### What you pass

| Field | What it holds |
|---|---|
| `Config` | The `handler.Config` that `main` uses. The check replaces only the signing key and the key set address |
| `Provider` | Your fake provider, described below |
| `Desired` | The subscription, with a `SubscriptionID`, a `BlockID`, an `OrgID` and the secrets your code reads |
| `Upgrade` | The `Desired` of an upgrade. Required when a declared type is stateful |
| `Requirements` | For each requirement, and each type that may meet it, the outputs to bind. The check runs once for each listed type |
| `UnboundRefusals` | Optional requirements that [your block refuses to run without](#a-block-that-refuses-without-a-requirement) |
| `Fresh` | A `func() (handler.Config, kittest.Provider)` over a new fake, so that no run sees what an earlier one left. Set `Config` and `Provider` as well. Required when a requirement [depends on a setting](requirements-and-resources.md#depending-on-a-setting) |
| `Overlap`, `IdentityMayChange` | [Settings for several instances](testing-several-instances.md) |

`kittest.ListerProvider` is the provider for most blocks. Its `Lister` is
[a lister of the `observe` package](list-tagged.md), and its `Loser` is your fake.
A provider of your own has two methods:

```go
ListTagged(ctx context.Context, subscriptionID string) ([]observe.Tagged, error)
Lose(ctx context.Context, r contract.CreatedResource) error
```

`ListTagged` lists what carries the subscription's id. `Lose` removes one resource
from the fake without telling your block.

### The guards

The check logs the name of each guard that ran.

| Guard | What your block must do |
|---|---|
| `required-outputs` | Report every required output of what it provides, after a subscribe and an upgrade |
| `tagging` | Tag exactly what it recorded, as the next section explains |
| `replacement` | Name in the `validate` before an upgrade each resource that the upgrade replaces |
| `observe-asks-the-provider` | Stop reporting a resource as present once the provider has lost it |
| `absence-after-unsubscribe` | Report every resource absent after an unsubscribe, except a type marked `endsWithSubscription` |
| `kit-observer` | Bring no observer of its own for a type with [an observe spec](observe-spec.md), and use a spec that the kit can run |
| `probe-reads` | Read the provider no more often than the type's `maxReads` in one health check. It runs when your `Provider` implements `kittest.ReadCounter` |
| `empty-identity-unsubscribe` | Find a resource whose [identity is empty](observe.md#when-the-identity-is-empty) while it is removed |
| `unbound-refusal` | [Refuse as it promises](#a-block-that-refuses-without-a-requirement) |
| `conditional-requirement` | Pass every guard except `overlapping-subscribe` at the first value of `when`, and at the first value it leaves out |
| `repeated-subscribe`, `overlapping-subscribe` | [Create nothing twice](testing-several-instances.md) |

For `empty-identity-unsubscribe` your observer gets a read with an empty
`r.Identity` and with `r.Unsubscribing` true, once while the fake holds the resource
and once after it lost it. It answers present first, then absent. An `Unknown` passes
the first time only with a `WaitingOnPerson`, a `redrive` or a detail that names the
object. A type marked `providerHoldsNothing` answers absent both times. File-landing
types are left out.

The check also reads each answer for fields
[beside the wrong state](observe.md#in-between-states), a cause that the type does
not list, a blank text, and a `CatchingUp` whose `By` is not after its `Since`. It
fails a present resource [without an identity](block-checks.md#how-a-block-reports-each-resources-identity).

### How tags are counted

- Everything the provider lists must match a recorded resource or one of its parts,
  by type and number. Parts are objects that serve one resource. The guard adds them
  up for each type and does not check which resource a part belongs to.
- Every recorded resource needs a listed object. One you forgot to tag fails as
  `untagged`. A type marked `providerHoldsNothing` needs none, and fails when the
  provider lists one.
- Each member of [an entry with many resources](requirements-and-resources.md#a-varying-number-of-one-resource)
  counts by itself.
- When an upgrade drops a member, or its settings leave an entry out, the check
  sends a `validate` that names it. It must read absent, and the guard then counts
  again, so an object left standing fails by its id.

## A block that refuses without a requirement

Set `UnboundRefusals` only when your block refuses on purpose while an optional
requirement is missing. The value `{"registry": "missing-registry"}` names the
requirement, by its `name` or else its type, and the class of the refusal. The check
then runs once more without it. The `subscribe` must be refused with that class, and
its detail must hold the requirement's name as a whole word. It must leave nothing
new with the subscription's id and write nothing to a fake repository.

## Proving a block that lands files

A block [lands files](landing-files.md) when it declares a `github.commit`,
`github.scaffold-commit`, `github.scaffold-contribution` or `github.workflow-file`.
Its `Provider` must also hand over the fake repositories:

| Your block lands in | `Provider` also implements | Which returns |
|---|---|---|
| One repository | `kittest.RepositoryProvider` | Its `landingtest.New(t, "owner/name")` fake |
| Several | `kittest.RepositoriesProvider` | One fake for each `owner/name`, also for one that your block deletes at the end |

Before the unsubscribe the check changes the first file your block created in each
repository, as the app might. Afterwards it reads main and fails on each of these:

- a created file that is still there unchanged;
- the changed file, when it is gone or rewritten;
- the changed file, when no answer says that it was kept as `changed`;
- a branch left under `landing.BranchPrefix(subscription)`.

You pass when `DeleteKeeping` calls `landing.Remove` and returns its `Result.Kept`
under the resource's name. A repository that your block deleted whole passes.

For a `github.scaffold-contribution` the check writes the offered files to main
itself, as the block that writes the starter files would. It fails a file that the landing record does
not name with the same content. Your lister must list each contribution whose files
it wrote.

Your real client is not tested here. The compiler holds it to
`observe.GitHubTagAPI` where it serves an `observe.GitHubTagged`.

## Proving the hosts your block reaches

Two checks prove that `reaches` in your manifest is complete and that `main` starts
the egress forwarder first. `blockverify` requires neither, so add both when your
operator calls any outside host.
[Testing your outside calls](testing-outside-calls.md) shows them.

## Reading a manifest in a test

`kittest.ReadManifest` parses a manifest and fails the test when it cannot.
`Section` returns the typed value of a dotted key, such as a
`[]contract.ManifestResource` for `spec.resources`. It returns `false` for a key that is not set,
and fails the test for a key that does not exist. `SpecScalar` reads `spec.<key>` as text.

```go
m := kittest.ReadManifest(t, "manifest.yaml")
lifecycle, ok := m.Section("spec.lifecycle")
description, ok := m.SpecScalar("description")
```

## Running a workflow script in a test

A test that only looks for text in a GitHub Actions workflow misses a shell error.
`kittest` runs the script of one step instead:

```go
script, err := kittest.ReadWorkflowScript(rendered, "release", "Cut the tag") // job key, step name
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

It runs under `bash -euo pipefail`, which is stricter than GitHub's default. The
script sees none of your environment and finds only the `Fakes` and `Tools` you name,
so any other command exits 127. `if:` and `${{ }}` are not evaluated. YAML it cannot
read, such as a folded `>` text or an alias, is an error that names the line.

## Running a Kubernetes cluster in a test

`helpers/k3stest` starts k3s, a small Kubernetes, as one node in a privileged Docker
container, and removes it when the test ends.

```go
//go:build cluster

func TestCluster_TheJobRuns(t *testing.T) {
	cluster := k3stest.Start(t)
	cluster.Kubectl([]byte(manifest), "apply", "-f", "-")
	cluster.Kubectl(nil, "wait", "--for=condition=Complete", "job/greeting", "--timeout=3m")
}
```

- Keep such a test behind a build tag, and run it in a CI step of its own with
  `-tags cluster`. It needs a Docker engine that allows privileged containers, also
  one inside a user namespace.
- `Start` fails the test when k3s stops, or is not ready after three minutes, with
  the last 40 lines of its log.
- `Kubectl` sends its first argument as input and fails the test on an error.
  `TryKubectl` returns the error, for a call that should be refused. Check its
  message, because a stopped container is an error too.
- `cluster.Name` is the name of the container and of the node. `k3stest.Image` is the
  image.
- The cluster has no traefik and no metrics-server, and it never evicts a pod because
  the disk is full.
