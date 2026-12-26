# Creating servers on Hetzner Cloud

This page is for a block author whose operator creates servers in a user's Hetzner
Cloud project. It shows how `capabilities/hetzner/cloud` keeps a server's address,
creates servers and firewalls, and handles Hetzner's limits. For rented hardware, read
[Installing a Hetzner dedicated server](hetzner-robot.md).

`cloud.New(token)` takes the project's API token from the block's connection. Every call
that finds things does so by labels, so give all you create the subscription's label. A
call with no labels fails, because it would reach the whole project.

```go
labels := map[string]string{observe.HetznerSubscriptionLabel: d.SubscriptionID}
client := cloud.New(d.Secrets["hetzner"]["api_token"])
```

## Keeping a server's public address

Normally Hetzner deletes a server's address with the server and gives it to another
customer later. While your hostname still names it, that customer could receive your
visitors and obtain a certificate for the hostname. If your hostnames point straight at
the server, keep the address for as long as the subscription lives:

| Call | When |
|---|---|
| `KeepPrimaryIPs(ctx, labels)` | First in every `EnsureResources`, also while the server runs |
| `PrimaryIPForNewServer(ctx, cloud.PrimaryIPSpec{Name, Location, Labels})` | Only when there is no server and you create one. It returns the kept address, or makes one |
| `DeletePrimaryIPs(ctx, labels)` | In `Delete`, after the servers are gone |

Give the new server the returned `ID` as its public IPv4 address. The kit's own
`CreateServer` cannot do that, so create this server with
[Hetzner's own Go client](#using-hetzners-own-go-client). While the old server
still holds the address, the call returns an error and the platform tries again. When
the address is in another location, the call refuses as `primary-ip-elsewhere`. The user
then goes back to the address's location or removes the subscription.

A kept address stays in the user's project until `DeletePrimaryIPs` runs. It fails while
a server still holds the address. A block that serves through a load balancer does not
need any of this.

## Creating servers, keys and firewalls

| Call | What to know |
|---|---|
| `CreateServer` | Takes a `cloud.ServerSpec{Name, ServerType, Image, Location, UserData, SSHKeys, Labels}`. The server's address is deleted with it, and it has no firewall. Use it for a server no hostname names. It may return before the server has started |
| `Servers`, `DeleteServers` | They work by labels. A server is gone only when Hetzner finishes the deletion |
| `CreateSSHKey`, `DeleteSSHKeys` | Creating takes a `cloud.SSHKeySpec{Name, PublicKey, Labels}`, with a name the project does not use yet. Pass the key's id in `ServerSpec.SSHKeys`. Without a key, Hetzner sets a root password that must be changed first, so commands over SSH fail |
| `CreateFirewall`, `DeleteFirewalls` | Creating returns once the firewall works on every server you name. Deleting first takes it off its servers |
| `cloud.ServerTypes{Allowed, Max, Default}.Read(d)` | Reads the setting `serverType`, and refuses as `invalid-param` a type outside `Allowed`, one given twice and one too many. An empty setting reads `Default`, and is refused when that is empty too |

## Using Hetzner's own Go client

For other calls, use `hcloud-go` with the kit's settings:

```go
client := hcloud.NewClient(
	hcloud.WithToken(token),
	hcloud.WithHTTPClient(cloud.HTTPClient()),
	hcloud.WithPollOpts(hcloud.PollOpts{BackoffFunc: cloud.PollBackoff}),
)
```

`cloud.HTTPClient` shares the pause described below and gives up on a call after 60
seconds. Send every Hetzner call you make through it. `cloud.PollBackoff` asks about a
running action after 1, 2, 4 and 8 seconds, then every 15. That is seven calls in the
first minute, where the client's own setting makes 120.

Hetzner does most work as an action that runs on after the call, and refuses the next
change to the same resource as `locked` until it ends. So wait for each one:

```go
err := cloud.WaitForActions(ctx, client.Action.WaitFor, "server web-1 to be created", res.Action)
```

It waits as long as `ctx` allows. The error wraps the cause, so `errors.As` finds an
`hcloud.ActionError` and `errors.Is` finds `context.DeadlineExceeded`.

## Refusing a full location

When a location has no room for a server, trying again soon does not help. Refuse, so
the user can choose another:

```go
var apiErr hcloud.Error
if errors.As(err, &apiErr) && cloud.NoCapacity(string(apiErr.Code)) {
	return handler.Refuse("server-location-full", "%s has no room; choose another location or try later", location)
}
```

With the kit's own client, pass `cloud.ErrorCode(err)` to `NoCapacity`. It is true for
the codes `resource_unavailable` and `placement_error` only.

## Waiting out a rate limit

Hetzner allows a project 3,600 calls an hour and gives one back every second. It also
limits calls from one address. After a refusal for either, the kit pauses that token for
a minute, doubling to an hour at most, and never past the time Hetzner gives for its own
reset. After the pause one call goes out alone to test.

A call during the pause returns `cloud.ErrRateLimited` unsent. Return the error, and the
handler answers that the step is waiting and when to ask again. If you join it with
another failure, the failure is what the platform sees. The pause is kept in memory, so a
restarted operator starts without it.

## Testing

`cloudtest.New(t, token)` is a fake project that refuses what Hetzner refuses, such as a
name already in use. Point the client at it with `cloud.NewAt(fake.URL(), token)`.
`fake.Drop` deletes a server behind your block's back. `fake.Hook` answers a request
itself, for example with `cloudtest.Refuse` for a rate limit. To control the time, use
`cloud.NewHolds(now).Client(fake.URL(), token)`.
