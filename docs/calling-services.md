# Calling other services safely

This page is for a block author whose operator calls a provider's API. It says
which helper keeps a credential out of a log, which client to call with, how to
stop when a service asks you to slow down, and how to read each thing once. The
[README](../README.md) explains the words operator, subscription and resource,
and the [index of helpers](helpers.md) lists every other package.

## Secrets in logs, and hosts in requests

The handler already scrubs the request's secrets from the answers and log lines
it writes. Use `helpers/safe` for what your own code logs or calls.

- `safe.Scrub(s, secrets...)` replaces each secret of four or more characters
  with `[REDACTED]`. A shorter secret stays in the text.
- `safe.LogValue(s)` removes line breaks and control characters, so a crafted
  value cannot forge a log line.
- `safe.LogSafe(s, secrets...)` does both.

`d.SecretValues().All()` gives every secret a request carries.

```go
log.Printf("creating the firewall for %s", safe.LogSafe(name, d.SecretValues().All()...))
```

A request may name an endpoint, such as the address of a GitHub server. Never
build a URL from it, because a forged request could then send your token
anywhere. `safe.TrustedBase(endpoint, allow)` compares the endpoint with a
`safe.Allowlist` you make from constants or operator settings. It refuses an
endpoint that is not `https` or not on the list, and returns a base built from
the list's own entry. `base.URL(path)` joins a path onto it.

## A credential a person just typed

An operator that answers `verify-connection`, the call that tests a new
credential, uses `helpers/guardedhttp` alone. The `guarded-client` suite of
`blockverify` requires it.

```go
client, err := guardedhttp.New(guardedhttp.Config{Hosts: []string{"api.example.com"}})
```

The client sends only `https` requests to the exact hosts you list. It refuses a
host that resolves to a loopback, private, link-local or unspecified address,
and it connects to the address it checked. It follows no redirect and ignores
proxy settings in the environment. A call gives up after `Timeout`, 30 seconds
when you leave it at zero. Every refusal wraps `guardedhttp.ErrRefused`. In a
test, `Resolve`, `Dial` and `RootCAs` put a local server in the vendor's place,
and the address checks still apply.

## An answer of unknown length

`bounded.Read(resp, call, limit)`, from `helpers/bounded`, reads an answer in
limited memory. It returns an error for a 2xx answer longer than `limit`, naming
the call and the limit, so you never parse a cut answer. For any other status it
cuts the text to `limit`.

`archive.Read(packed, fn)`, from `helpers/archive`, reads a gzipped tar from
memory and calls `fn` for each entry, links and directories included. Know three
things before you call it:

- It stops with `archive.ErrTooLarge` past `archive.MaxUnpacked`, 64 MiB. It
  sets no limit on `packed`, so limit the download yourself to
  `archive.MaxPacked`, 32 MiB.
- It writes nothing to disk and does not judge names. Check each name before you
  use it as a path.
- The checksum comes last, so use nothing you collected when it returns an
  error.

## One log line for each call

`helpers/calllog` writes one line for every call a client makes. The kit's own
clients do this already: `guardedhttp`, `ghapi`, `lease`, `events`, `mailbox`,
`s3store` and both Hetzner clients. Wrap a client you build yourself. Wrapping it
twice does no harm.

```go
var client = calllog.Client(&http.Client{Timeout: 10 * time.Second},
	calllog.FixedSegments("repos", "git", "ref", "heads"))
```

```text
calllog: subscription=sub_0123456789ab resource=server check=chk_5d1e88a0 method=GET host=api.hetzner.cloud route=/v1/primary_ips answer=200 ms=95 RateLimit-Remaining=3597
```

The line never holds the query, a body or another header. An id in the host or
the route reads `{id}`. An id made only of lowercase letters looks like a word
and stays visible, so pass `calllog.FixedSegments` with every fixed word your
routes hold, and all other parts then read `{id}`. `answer` is the status, or
`canceled`, `timeout` or `error`. `ms` counts until the status arrives, not until the
body is read. `RateLimit-Remaining` appears only when the service sends that header with
a whole number. A call that a [pause](#a-service-that-asks-you-to-slow-down) held back
was never sent, so it has no line.

The subscription, resource and check come from the request's context, so pass
that context to every call. A call under `context.Background()` reads `-` there
and is missing from the `calls:` line, in which the handler counts one
request's calls per host. When the platform ends a `validate` before your
block answers, the handler logs which resource it was working on.

## A service that asks you to slow down

`helpers/callhold` pauses every call made with one credential after the service
refuses one for its rate. The Hetzner Cloud, S3 and GitHub clients build on it.
For another service that takes a bearer token, give your client this transport:

```go
var holds = callhold.New(time.Now, time.Minute, time.Hour)

var client = &http.Client{Transport: &callhold.Transport{
	Holds: holds, Next: http.DefaultTransport,
	IsRefusal: isRefusal, // is this answer below 500 a rate-limit refusal? Close its body if so
	ResetAt:   resetAt,   // the time the service names for calls to resume, if any
	Limited:   func(until time.Time) error { return &callhold.Held{Service: "Example", Until: until} },
}}
```

The first refusal pauses the credential for a minute here, and each further one
doubles the pause up to an hour. A held call returns at once and sends nothing.
After the pause one call goes out alone. An answer ends the pause, a refusal
starts a longer one, and a lost call or an answer of 500 or above leaves the
test to the next call. A reset time sooner than the doubled pause ends it early.

Return `callhold.Held`, or an error that unwraps to it. The handler then answers
that the step is waiting and names when to look again. The platform retries any
other error at once, which spends the limit again. `Until` is zero when the
pause has ended but no call has tested it.

Share one `Holds` across your operator. It keeps a hash of the credential, lives
in memory, and is empty after a restart. When the credential is not a bearer
token, write your own transport with `holds.Admit`, and report each answer with
`Answered`, `Refused` or a deferred `Inconclusive`. The function you pass to
`Refused` must not call the holds, because they are locked while it runs.

## Reading each thing once in a request

The handler gives each request a cache, `helpers/reqcache`. When it observes
your resources it also opens a snapshot, one fixed view of data that changes.
The kit's readers of GitOps repositories, node reports, notifications and S3
listings use both already. For a source of your own:

| Your data | Call | What it keeps |
|---|---|---|
| Never changes, such as a file of a commit | `reqcache.Immutable(ctx, key, read)` | The answer, for the whole request |
| Changes, but one pass may read it once | `reqcache.Viewed(ctx, key, read)` | The answer, inside one snapshot only |

A failed read is not kept. Without a cache in the context, both read every time.
A `read` must not ask for its own key, because it would wait for itself.

Your `Ensure` and `Delete` run outside a snapshot, so each `Viewed` read there
is fresh.
`reqcache.Snapshot` opens one, or joins the one already open. Never wait for a
change inside a snapshot or an observer: every repeat gives the first answer.

## A credential that expires

`credrefresh.New(resolve)`, from `helpers/credrefresh`, keeps a credential and
renews it before it expires. `resolve` returns the credential and its expiry.
`Get(ctx)` renews within ten minutes of the expiry, or within the `RenewMargin`
you set before the first `Get`. It returns an error rather than an expired
credential when renewal fails, and it never keeps one whose expiry is zero.

## Whether an app answers

A `reach.Checker`, from `helpers/reach`, probes the `appUrl` in a resource's
outputs. `Evaluate(ctx, outputs)` returns the result, and
`reach.Apply(outputs, result)` returns a copy of the outputs with `reachable`,
`certTrusted` and the related keys written in.

- A status below 500 counts as serving, and so does a failure of certificate
  trust alone. Outputs without an `appUrl` count as reachable.
- Each request waits at most 5 seconds for its answer.
- While the hostname does not resolve, it probes the `publicIp` output.
- It connects only to a host under mitstack's public apps domain,
  `apps.mitstack.dev`, a custom domain that `reach.VerifiedCustomDomain`
  confirmed, or a public address.
- `reach.ValidateCustomDomain` refuses anything but a bare hostname. It accepts
  an empty one, so test for that yourself.

## The health check

The platform and the cluster ask each operator for `/healthz`. Mount
`mux.Handle(healthz.Path, healthz.Handler())`, which answers 200 with `ok`.
`helpers/healthz` is a Go module of its own,
`github.com/mitstack-eu/block-kit/helpers/healthz`, so you can add it without moving
your kit version. An operator that starts through `operator.Main` has the route
already.
