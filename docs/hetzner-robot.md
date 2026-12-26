# Installing a Hetzner dedicated server

This page is for a block author whose operator installs a system on a rented Hetzner
server. Hetzner manages those through Robot, a separate service with its own login.
`capabilities/hetzner/robot` takes a server for a subscription, installs it and gives it
back. For virtual servers, read [Creating servers on Hetzner Cloud](hetzner-cloud.md).

> A Robot login reaches every server of the account, not only the one your block
> installs. Say so in your block's README. The kit does not check whether a server is in
> use. It takes any ready server with a Robot firewall, unless its contract is cancelled or
> its name in Robot starts with `mitstack-` for another subscription. A server that runs the
> user's own work under another name is taken too. Its firewall and network change first,
> and your script then overwrites its disk. A wrong server number therefore destroys a
> running server, so let the user confirm the number and the name before you begin.

## Taking a server and giving it back

`robot.New(user, password)` makes the client. A subscription marks its server by naming
it `robot.Name(d.SubscriptionID)`, which starts with `mitstack-`. The kit never orders a
server and never cancels one.

| Call | What it does |
|---|---|
| `Adoptable`, `Adopt` | Check the server, and `Adopt` then names it. Both refuse before any write: `server-not-found`, `server-cancelled`, `server-taken`, `firewall-unavailable`. A server that Robot does not call ready gives a plain error, so the platform tries again |
| `Couple` | Puts the server on the subscription's vSwitch, Hetzner's private network for these servers, and waits until it is ready. Only the time limit of `ctx` ends that wait |
| `WriteFirewall` | Writes the firewall and waits until Robot has applied it. It can wait twice for five minutes, and fails when Robot reads back something else. Robot's firewall does not remember connections, so add `robot.ReplyRules()`, which let the answers to the server's own TCP, DNS and time requests in |
| `Uncouple`, then `CancelVSwitch` | Take the server off the vSwitch, then delete that network |
| `Release` | Clears the rescue boot and the keys, opens the firewall to all traffic, and then clears the name. It does nothing to a server with another name |

`Uncouple` and `Release` return a `*robot.Settling` while Robot is still applying a
change. Treat it as a wait and call again on the next request, until the answer is nil.

`Couple` refuses as `vlan-exhausted` when the account has no free network number from
4000 to 4091. It refuses as `ambiguous-vswitch` when two networks have the name. The user
then cancels the extra one in Robot and tries again.

## Choosing how to install

The rescue system is a small Linux that the server starts over the network. Your script
runs there, reads the hardware and writes the disk. Both ways below work only in the
locations fsn1, nbg1 and hel1, and refuse another as `location-unsupported`.

| | `robot.Helper` | `robot.Installer` |
|---|---|---|
| Who logs in to the server | A small, temporary Cloud server in the user's project | Your operator, over SSH |
| Fits in a request | Yes, as several short calls | No. Run it in the background |

> When Robot names no host key for the rescue system, nobody can prove which machine
> answers. Never send that session a secret. Let the script fetch it over a connection it
> can check.

## Installing through a helper server

```go
h := robot.Helper{Robot: client, Cloud: helperCloud, Script: script,
	Mailboxes: mailbox.Platform{BaseURL: base, Subscription: d.SubscriptionID, Token: token}}
pending, err := h.Begin(ctx, target, "read")
```

`events.PlatformFrom(ctx)` gives `base` and `token`. `helperCloud` is your code that
creates and deletes the helper. Give it a firewall with no inbound traffic, and outbound
only what `Outbound` lists. If creating fails halfway, delete the server before you
return. `target` names the server, its subscription name, its vSwitch, its address there
and the firewall it keeps afterwards.

1. **Begin the step.** `Begin` takes the server, joins the network and writes the
   firewall, at most one change for each call. While it returns a `*robot.Settling`,
   answer with a wait and call it again. The kit sets no limit to that, so set your own.
   Then it creates the helper and restarts the server into the rescue system.
2. **Store the `robot.Pending`** it returns, which names the helper and the mailbox for
   the next steps. It is filled when the step has started, and also when a failed start
   could not be cleaned up. With any other error it is empty.
3. **Finish the step.** `Finish` returns `done` as false until the helper has reported.
   Then it returns what the script printed and cleans up. A failed script gives a
   `*robot.StepFailed` with its exit status. Status 255 means that the helper itself or its login
   failed.
4. **Give up** with `Abandon`, which only cleans up. If you lost the `Pending`, pass one
   with `Prepared` and `Booted` set, and delete the helper yourself.

Cleaning up deletes the helper, the mailbox and the key, restores the firewall and
restarts the server from its disk. When a part fails, you get a `*robot.CleanUpFailed`.
Store its `Left` in place of the old `Pending` and call `Abandon` with it, or the server can
restart a second time. A `Begin` that fails before the launch leaves the name, network and firewall in
place, for `Release` and `Uncouple` to undo.

An argument may hold up to 128 letters, digits and `._:/+=@-`. The helper turns itself off within 20
minutes, and its report must arrive within 15. The report keeps the end of the
output, about 4 KB. If it never arrives, `Finish` cleans up and returns an error, and you
can begin again.

## Installing from your operator

`Installer.Install(ctx, target, handOff)` does everything from taking the server to
starting it from the written disk. It runs your script twice:

- `read` prints `efi yes` or `efi no`, `mac <address>`, and `disk <name> <serial> <size>`
  for each disk. The install takes the disk whose serial sorts first, and refuses as
  `no-disk` when none has a serial.
- `write` receives the VLAN, the server's address, the gateway, the address, port and key
  hash of a temporary server, and the disk's serial. It fetches the secret configuration
  from the temporary server over the vSwitch, checks the hash and writes the disk.

Between the two, `handOff` receives the hardware and returns a `robot.HandOff`: the
temporary `Server` to create, the `Port` it serves on and the `Pin` of its TLS key, written
as `sha256//` and the hash in base64. The install deletes that server afterwards, whether it worked or not, restores the
firewall and restarts the server.

If your operator must not see the secret, let something else create the temporary server.
Call `Installer.Read` first, which reads the hardware and writes no disk. It does take the
server, change its network and firewall, and restart it twice. Later call `Install`, with a
`handOff` that returns the running server's id as `Standing`, beside its port and pin. Compare the network
card's address with the first reading, and return an error with `Standing` set when it
differs. From the moment `handOff` returns, the install deletes that server. If it fails
earlier, you must.

Set `Installer.From` to the public IPv4 address your operator calls from, because the
firewall lets SSH in from that address alone. For `Installer.Dial`, use the Go module
`github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/rescuessh`:

```go
Dial: func(ctx context.Context, addr string, key robot.RescueKey, s robot.RescueSession) (robot.RescueShell, error) {
	session, err := rescuessh.Config{Script: script}.Dial(ctx, addr, key.PrivateKey(), s.Server, s.HostKeys)
	if err != nil {
		return nil, err
	}
	return session, nil
},
```

A session returns the last 64 KiB of the script's output. Remove secrets from it before you
show it.

## Staying within Robot's limits

Robot allows 200 reads of a server an hour, and 500 of a firewall or a vSwitch. After
three failed logins it blocks the calling address for ten minutes. The client therefore
answers a repeated read from memory for one minute. The calls that write always read
afresh, so make them only when a change is due.

Past a limit, a call returns `robot.ErrRateLimited`. It passes within the hour, so answer
with `handler.Wait`.

## Testing

`robottest.New(t)` is a fake Robot. `fake.Settle()` finishes the changes under way,
`fake.SetRateLimited(true)` refuses every call. Call `fake.NewCall()` before each call of your
operator, and `fake.Polls()` then counts the reads repeated within one. `rescuesshtest.New` is a fake rescue system, and `mailboxtest.New` a fake
mailbox.
