# Using AWS and S3 storage

This page is for a block author whose operator creates things in AWS, or lists files
in S3-compatible storage. It covers credentials, a hostname in mitstack's own zone,
finding resources you created before, names, a snapshot before a teardown, and the
storage client.

## Getting credentials for the user's account

When an organisation has connected its AWS account, the request carries a role and a
short-lived token. `capabilities/aws/cloudid` exchanges them for temporary
credentials, so you store no key:

```go
if d.CloudIdentity == nil {
	return handler.Refuse("missing-aws-access", "connect the organisation's AWS account and retry")
}
creds, err := cloudid.Resolve(ctx, cloudid.Identity{
	RoleARN: d.CloudIdentity.RoleARN, WebIdentityToken: d.CloudIdentity.WebIdentityToken,
	Region: region, SessionSuffix: d.SubscriptionID,
})
```

- The operator's image needs the `aws` command line tool.
- `RoleARN`, `WebIdentityToken` and `Region` are required. Pass the region the
  subscription was created in, since another one would leave the running resources
  behind.
- `SessionSuffix` makes AWS's own log, CloudTrail, name the subscription.

`cloudid.Env(creds)` gives the environment for a program you start. For work that
outlasts one request, give `cloudid.NewRefresher` a function that resolves again with a
fresh token, and call its `Get`. It renews ten minutes before the credentials end, and
returns an error rather than old ones. `cloudid.Classify` recognises four common
failures: `ErrQuotaExceeded`, `ErrNoDefaultVPC`,
`ErrInstanceTypeUnavailable` and `ErrNoSubnet`.

## Pointing a hostname at a host

mitstack gives an app a hostname in a domain of its own, which it keeps in AWS's DNS
service, Route 53. `capabilities/aws/apphostname` writes that hostname. It works only
where mitstack runs the operator with rights on that zone, and it needs the `aws`
tool in the image.

Beside the address it writes a TXT record that names the subscription, so a second
subscription cannot take the hostname. Call it in this order:

1. `apphostname.ZoneID(domain)` reads `MITSTACK_APPS_ZONE` and
   `MITSTACK_APPS_ZONE_ID`. It refuses as `apps-zone-unset` when one is empty, and as
   `apps-zone-mismatch` when the zone is not `domain`.
2. `apphostname.NewRecord(zoneID, name, addresses...)` describes the record.
3. `apphostname.ReadClaim(ctx, w, rec, d.SubscriptionID)` checks it before your block
   writes anything. It refuses as `hostname-taken` when another subscription holds the
   name, or when the name points elsewhere and no subscription is named. It refuses as
   `no-address` when you gave none.
4. `claim.Apply(ctx)` writes the records, after your other writes. If another call
   changed them meanwhile, it reads again and succeeds when they are yours.
5. `apphostname.Release(ctx, w, rec, d.SubscriptionID)` belongs in `Delete`. It
   deletes only records this subscription holds.

Here `w` is `apphostname.Route53{}`. Store `apphostname.Identity(rec)` as the
resource's identity.

In your observer, `apphostname.Observe` answers the outputs of the type
`mitstack.app-hostname`: `appHostname`, `address` and `appUrl`.
`ObserveRecorded` takes the stored identity instead, and skips the read for a new
app. The check before a subscribe then says nothing about a taken hostname. Use
`Observe` when it must.

In tests, `apphostnametest.Zone` stands in for Route 53.

## Finding a resource your block created before

`capabilities/aws/adopt` decides from tags whether a resource you found is this
subscription's.

`adopt.Decide(id, candidates)` answers `Create`, `Adopt` or `Refuse`. It refuses a
resource without a tag, one of another subscription, and two that both claim yours.
`adopt.Plan` decides for a set, and refuses the whole set when it refuses one. Put
`id.Tags()` on everything you create. When `Retag` is true, only an older tag names the
resource, so write the tags on your next change.

`adopt.IsAlreadyExists(output)` tells from a tool's output that a resource already
exists, so you can import it instead of failing. It does not say whose the resource is,
so let `Decide` answer `Adopt` first.

## Names for an app's resources

`awsnames.For(prefix, app)` gives the names of an app's image repository, instance role
and deploy role, so that blocks which replace each other agree on them. `Colliding()`
lists the names that must be free before a new stack creates its own.
`awsnames.StackName(prefix, id)` gives a CloudFormation stack name and refuses a prefix
that does not start with a letter.

## Keeping data before you delete a volume

`handover.Snapshot` takes a snapshot of an app's data volume and returns its id only
when AWS has completed it. You supply the three AWS calls it makes, as a
`handover.API`.

> On any error except `handover.ErrNoVolume`, do not delete the volume. The data was
> not captured, or nobody knows whether it was. `ErrNoVolume` means there was no
> volume to keep.

It waits 15 minutes at most and asks every 5 seconds, unless `Options` says otherwise.
It refuses an empty app id and a `Marker` without a prefix. Return the id as the output
`dataSnapshotId`, and the block that takes over receives it as the setting of the same
name. If you clean up old snapshots, keep each one for which `Marker.IsHandover` is
true.

## Listing files in S3-compatible storage

`capabilities/s3store` lists what a bucket holds, at AWS or at another provider with the
same API. It cannot write or delete. It is a Go module of its own, so require
`github.com/mitstack-eu/block-kit/capabilities/s3store` beside the kit.

```go
store, err := s3store.New(s3store.Config{
	Endpoint: "https://s3.fr-par.scw.cloud", Region: "fr-par",
	Bucket: bucket, AccessKey: accessKey, SecretKey: secretKey,
})
objects, err := store.List(ctx, s3store.Query{Prefix: "db-1/base/"})
```

`New` refuses an endpoint that is not `https` or that holds a user, a path or a query.

| Call | What it returns |
|---|---|
| `List` | Every object under `Prefix`, with key, size and time. `StartAfter` skips keys up to that one |
| `ListFolders(ctx, prefix, "/")` | The folders directly under `prefix` |
| `ListUpTo`, `ListFoldersUpTo` | The same, from a number of pages you set, at least one, and whether there is more. A page is at most 1,000 entries and one call |

Use the last two in an observer, so a large bucket costs a known number of calls. During
one pass of your observers the same listing is asked once. A listing the store cuts off
wrongly, or answers with a redirect, fails.

A refusal is an `*s3store.Error` with the store's code, such as `AccessDenied`, and both
keys are removed from its message.

When the store answers `SlowDown`, all calls with that access key pause for 30 seconds,
doubling to 15 minutes, or for as long as the store asks, up to 15 minutes. A call during
the pause returns `s3store.ErrSlowDown` unsent. Return the error, and the platform asks
again when the pause ends.
