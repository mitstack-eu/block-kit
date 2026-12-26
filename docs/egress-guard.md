# Calling out through the egress guard

This page is for a block author whose operator may run on a cluster with an egress
guard, and for the person who runs that guard. The guard is a small proxy that lets
each operator reach only the hosts its manifest lists under `reaches`. An operator
meets it through `helpers/egressforward`. The names both sides share are in
`helpers/egressnames`.

Read the drawing from the top: the guard first learns from the platform what each block
may reach, and then judges each call twice, once by its token and host and once by its
TLS greeting.

```mermaid
sequenceDiagram
    participant O as Your operator's code
    participant F as Forwarder beside it
    participant G as Egress guard
    participant P as mitstack platform
    participant H as Host outside
    loop until the guard stops
        G->>P: ask for each block's hosts
        P-->>G: the hosts and the token signing keys
    end
    O->>F: open a tunnel to the host
    F->>F: read the token file
    F->>G: open the tunnel, with the token
    alt the guard refuses
        G-->>F: a refusal with its reason
        F-->>O: 502 with the host and that reason
    else the guard admits the call
        G->>H: connect to the address it checked
        G-->>F: tunnel open
        F-->>O: tunnel open
        O->>G: TLS greeting, through the forwarder
        alt the greeting names the same host in time
            G->>H: pass the greeting and all that follows
            H-->>O: answer, through the guard
        else another host, an encrypted name or no greeting
            G-->>O: close the tunnel
        end
    end
```

The drawing was read from `cmd/egress-guard/internal/guard` and
`helpers/egressforward`.

## Sending your operator's calls through it

`operator.Main` does this for you. An operator that starts itself calls `Start`
once, at the top of `main`, before any other call out. Go's HTTP client reads the
proxy settings only once, so a later start has no effect.

```go
if _, err := egressforward.Start(ctx, log.Default()); err != nil {
	log.Fatal(err)
}
```

The cluster sets two variables on the operator's instance:

| Setting | What it holds |
|---|---|
| `MITSTACK_EGRESS_GUARD` | The guard's address as `host:port`. Empty means there is no guard, and calls go out directly |
| `MITSTACK_EGRESS_TOKEN_FILE` | The path of the token this instance shows the guard. The cluster renews the file, and the forwarder reads it again for each tunnel |

`Start` fails when the address is not `host:port`, or when it names a guard without
a token file. Otherwise it starts a forwarder on the instance itself and points
`HTTPS_PROXY` at it. It removes `NO_PROXY` and `ALL_PROXY`, which would let a call
skip the guard.

- Only HTTPS goes through. A plain HTTP call from your operator never reaches the
  forwarder.
- An HTTPS call to a service inside the cluster goes through the guard too.
- A refused call gets a 502 that names the host and the guard's answer. The usual
  remedy is to add the exact host and port to `reaches`.
- A missing token file, or no answer from the guard within ten seconds, fails the
  call with an error that says so.

[Proving the hosts your block reaches](testing.md#proving-the-hosts-your-block-reaches)
tests that `main` starts the forwarder first and that `reaches` is complete.

## Starting another program

A program your operator starts, such as `tofu` or `aws`, may read other proxy names.
Build its environment after `Start`:

```go
env, err := egressforward.ChildEnv(os.Environ())
if err != nil {
	return err
}
cmd.Env = append(env, "AWS_REGION="+region)
```

Without a guard the list comes back unchanged. With one, every proxy setting in it
points at the forwarder, and all other settings stay. When a guard is named and
`Start` has not run, the call returns `egressforward.ErrNoForwarder`. Plain HTTP
from the program is then refused. `cloudid.Resolve` does this for its own call, but
pass the result of `cloudid.Env` through `ChildEnv` yourself.

## What the guard checks

It admits a call when all of this holds:

1. The request opens a tunnel with `CONNECT` and names no further proxy.
2. The token is signed by the cluster, is meant for the guard, has not expired and
   belongs to an account of one block.
3. That block's `reaches` holds the exact host name and port. No wildcard or part of a
   name matches.
4. The name resolves to a public address outside the ranges `-deny` lists.
5. The first TLS message arrives within ten seconds, names the same host and does not
   encrypt that name. The host receives no byte before this check.

The guard fetches the hosts of each block from the platform and refuses everything
until the first list arrives. When a new list drops a host, it closes the open
tunnels to it. The counter of refused calls and its reasons stand in
[the index of helpers](helpers.md#why-the-guard-refuses-a-tunnel).

## Running the guard

The image is `ghcr.io/mitstack-eu/egress-guard`, built from `cmd/egress-guard`, a Go
module of its own.

| Flag | What it sets |
|---|---|
| `-origin`, `-subscription`, `-token-file` | Required. The platform's origin, the cluster's subscription and the file with its report token |
| `-deny` | Required. The address ranges no operator may reach, such as the cluster's own |
| `-caller` | The name the guard gives itself when it fetches |
| `-listen` | The address for operators, `:4750` by default |
| `-metrics-listen` | The address for its metrics, `:4751` by default |
| `-max-set-age` | How old the list may be, 10 minutes by default. It must be longer than 65 seconds |

It refuses to start when `HTTPS_PROXY` or `https_proxy` is set, because its own tunnels
would then pass its checks by. It also stops when it cannot listen on one of its two
addresses.

What to expect while it runs:

- It reads the token file again for each fetch.
- When the platform answers 401, 403, 404 or 410, the guard stops. Let your cluster
  restart it: it then refuses every call until a list arrives.
- On another failure it keeps its list and tries again after one second, doubling to
  30. A `Retry-After` in whole seconds replaces that wait, up to 30 seconds.
- Past the maximum age it refuses new tunnels, because the list may miss a removed
  host. Open tunnels stay.
- A list whose signing keys fail their check adds nothing, but it still removes the
  hosts and accounts it leaves out. It does not make the held list younger, so when
  this goes on, the guard refuses new tunnels past the maximum age.
- It drops and logs an entry it cannot accept, such as one for port 22, and applies
  the rest. It also logs a block that lists hosts but has no account.
- An account that two blocks name is admitted for neither, and the log says so.
- When it cannot close a tunnel, it logs an error and tries again at the next list. The
  field `tunnels_still_open` counts them.
- It writes JSON lines to its standard output, also when it cannot start.

## The names a cluster writes

| Constant in `egressnames` | Value | What it marks |
|---|---|---|
| `CopyBlockLabel` | `mitstack.dev/copy-of-block` | A service account, with the id of the block it serves |
| `CopyAccountPrefix` | `mitstack-copy-` | The start of that account's name |
| `GuardOnlyNamespaceLabel` | `mitstack.dev/egress-guard-only` | With the value `true`, a namespace that reaches the outside only through the guard |
| `GuardAudience` | `mitstack-egress-guard` | The audience of a token meant for the guard |
| `GuardAuthorizationPrefix` | `Bearer ` | What stands before the token in the `Proxy-Authorization` header |

Check a block id with `egressnames.CheckBlockID` before you write it in a label or an
account name. It accepts small letters, digits and inner hyphens, up to 63
characters. An id that an organisation owns, such as `@acme/shop`, does not fit.
