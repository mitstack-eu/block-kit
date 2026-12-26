# Listing what a subscription holds

This page is for a block author who tags what the block creates and proves it in
a test. It says which tag each provider needs and how a lister finds every object
of one subscription.

Every object that a block creates carries its subscription's id, so that whatever
a subscription left can be found and removed. The drawing was read from
`observe/tagged.go` and `verify/kittest`.

```mermaid
flowchart LR
    block[Your block]
    provider(Provider)
    lister{{Lister}}
    test[kittest.AssertBlock]
    block -- creates and<br/>tags objects at --> provider
    test -- asks for one<br/>subscription's objects --> lister
    lister -- lists by<br/>tag at --> provider
    lister -- returns each type<br/>and id to --> test
    test -- fails on an untagged<br/>or unknown object of --> block
```

| Lister | What it lists | The mark |
|---|---|---|
| `observe.AWSTagged` | Every AWS resource, with its type read from its ARN, such as `aws.elastic-ip` or `aws.ssm-parameter`. The id of a parameter is its name, with its leading slash | The tag `mitstack:subscription`, in `observe.AWSSubscriptionTag` |
| `observe.HetznerLabelled` | Every Hetzner Cloud object | The label `mitstack.dev/subscription`, in `observe.HetznerSubscriptionLabel` |
| `observe.GitHubTagged` | [What it holds on GitHub](#on-github) | A topic, or a line in a commit message |

Each is an `observe.TaggedLister` and returns an `observe.Tagged`, with the type
and the id of each object. [The test](testing.md#the-guards) fails when a
resource has no listed object, or an object has no resource.

A type whose object can carry no tag needs a lister that finds it by something
else. A Route 53 record, for example, is found by its name, which no other app
has.

## On GitHub

`observe.GitHubTagged` works over `observe.GitHubTagAPI`, which your client or
your fake implements. The repository's topic is what
`observe.GitHubSubscriptionTopic` gives, such as `mitstack-sub-9e8d7c6b5a40` for
`sub_9e8d7c6b5a40`.

| Object | On a repository with the topic | On one that a requirement binds |
|---|---|---|
| The repository | Listed | Only when it has the topic |
| Webhooks | All | Only those that point at the lister's `ProcessorURL` |
| Actions secrets and variables | Those named in the lister's `Secrets` and `Variables` | The same |
| Files, as `github.workflow-file` | Each path from a commit whose message ends with the trailer of `observe.GitHubSubscriptionTrailer` | The same |

With the lister's `CommitType` set, a repository's commits count once, as that
type, while the branch still has a path they wrote.

A `github.scaffold-contribution` is files that another block commits for yours, so
no trailer names your subscription. The lister finds it through its
[landing record](landing-files.md) instead: once, while the main branch still has
a file as the record created it. It lists nothing before the other block commits,
or after the app has changed every file. A record that cannot be read fails the
listing.

That check reads main through `MainFile`, a method of `GitHubTagAPI` that returns a
file's content on the default branch, or false when there is none.
