# The hosts an operator calls

This page is for a block author whose operator calls a provider, a customer's own
address or any other host outside the machine it runs on. It says how to list
those hosts under `spec.reaches` in the manifest, how mitstack turns the list
into exact hosts, and what to do when a provider names a host only while your
call runs.

On a cluster with an [egress guard](egress-guard.md), an operator reaches only
the hosts its manifest lists, and mitstack itself. With no list it reaches
mitstack alone. [Testing your outside calls](testing-outside-calls.md) proves
that your list is complete.

## How an entry becomes an exact host

Each entry is one exact host, or a template that mitstack fills once for each
subscription of your block. The drawing was read from
`contract/manifest_reaches.go` and the platform's `internal/reach/reach.go` and
`internal/repo/reach_fills.go`.

```mermaid
flowchart TD
    author([Block author])
    parser[Manifest parser]
    mitstack{{mitstack: fills each<br/>template}}
    values[Values of each<br/>subscription]
    operator[Your operator]
    guard[Egress guard]
    host(Host outside)
    author -- lists hosts for --> parser
    parser -- refuses a wrong<br/>entry to --> author
    parser -- hands exact hosts<br/>and templates to --> mitstack
    mitstack -- reads --> values
    guard -- asks each block's<br/>hosts of --> mitstack
    operator -- hands a new value<br/>over to --> mitstack
    operator -- calls through --> guard
    guard -- refuses any host not<br/>on the list to --> operator
    guard -- connects to --> host
```

```yaml
spec:
  reaches:
    - api.example.com
    - "{queue}.queues.{region}.example.com"
    - "{bucket}.s3.example.com:8443"
    - "{appHost:name}"
```

| Form | What fills it |
|---|---|
| `api.example.com` | Nothing. Without a port, the entry means port 443 |
| `{region}` in a longer name | One part of the name, between two dots |
| `{appHost:name}`, alone | A whole host name that a person typed |

mitstack fills `{region}` from the first of these that has a value of that name:

1. an input of the subscription
2. an output of the block's resources, where a JSON list of texts gives one host
   for each
3. a value of a connection the subscription uses
4. an output of a resource the subscription is bound to

It never puts a value into one part of a name when the value holds a dot, a `*`
or an address. Until a value exists, the entry gives no host.

It fills `{appHost:name}` only from an input, or from an `https` address that a
person typed on a connection. An output never fills it, so an operator cannot
widen its own list. No placeholder stands for the subscription's id.

## What the parser refuses

An error names the entry, as in `spec.reaches[1]: "*.example.com" holds a wildcard`.

| Entry | Why it is refused |
|---|---|
| An empty entry, or `:443` | It names no host |
| `*.example.com` | It has a wildcard |
| `.example.com`, `api.example.com.` | A part of the name is empty |
| `api-[0-9].example.com`, or a capital letter | A name holds only small letters, digits and hyphens |
| `10.0.0.1`, `2001:db8::1`, `10.0.0.0/8` | It is an address or a range |
| `127.1`, `0x7f.1` | Its last part starts with a digit, so it can be read as an address |
| `https://api.example.com`, `api.example.com/v1` | It has a scheme or a path |
| `localhost` | It has only one part |
| `api.example.com:22` | An operator opens no SSH connection |
| `api.example.com:0443`, `:+443`, or a port outside 1 to 65535 | The port is no plain number in range |
| `api-{region}.example.com` | A placeholder shares its part with text |
| `api.{zone:name}` | A whole-name placeholder stands alone |
| `{shop}.co.uk`, `api.example.{tld}` | What follows the last placeholder is not one owner's domain |
| `api.example.com` beside `api.example.com:443` | Both name the same host and port |

- **Lengths.** A part of a name has at most 63 characters, and a name at most 253.
- **A placeholder's name** is a letter and then up to 62 letters, digits,
  underscores and hyphens.
- **One owner's domain** is judged by the Public Suffix List, the public record of
  names such as `com` and `co.uk` under which anyone can register. Put a
  registered domain after the last placeholder, as in `{shop}.example.co.uk`.
  `{bucket}.s3.amazonaws.com` passes, since the provider owns that domain.
- **An editor that checks `contract/manifest.schema.json`** does not know these
  rules and accepts entries that the parser refuses.

Leaving `reaches` out and writing `reaches: []` mean the same.

## Handing over a value your provider just made

Some providers choose a host name only when they create the resource, such as
`a1b2c3.logs.example.cloud`. Your code must then call that host in the same
operation, before mitstack stored the value. Call `handler.HandOver` between the
two:

```go
source, err := c.createLogsSource(ctx, project)
if err != nil {
	return nil, err
}
host := source.ID + ".logs.example.cloud"
if err := handler.HandOver(ctx, contract.Handover{
	Host:    host,
	Port:    443,
	Outputs: map[string]string{"logsSourceId": source.ID},
}); err != nil {
	return nil, err
}
```

The manifest lists `{logsSourceId}.logs.example.cloud`. mitstack stores the value
as an output of the subscription, and answers once every guard that serves your
block has the host.

- **Return the same value among your outputs.** When the operation succeeds, its
  outputs replace what was stored, and the host goes with a value you leave out.
  When it fails, the value stays, so a retry or a removal still reaches the host.
- **Use it only for a value made during the call.** An input or an earlier output
  fills the template by itself.
- **Hand over the value itself on a shared domain.** Where many customers of a
  provider have names under one domain, such as `s3.amazonaws.com`, mitstack
  admits a host only when a stored value fills the template.

| What happens | What `HandOver` does |
|---|---|
| The guards have the host | Returns `nil` |
| No guard has it yet (503) | Asks again after the pause mitstack names, at most five seconds, and gives up after five tries |
| mitstack refuses (403) | Returns a refusal with one of the classes below. Return it as it is |
| Any other status, or no answer within ten seconds | Returns an error, which mitstack may answer with a new call |
| No output is given, or a value is not one part of a name | Returns an error and sends nothing |
| The call is a [read-only validate](answer-a-validate.md#when-a-validate-may-write), or has no callback or subscription | Returns an error and sends nothing |

| Class | What to change |
|---|---|
| `undeclared-output` | Name an output that your block's types declare |
| `secret-output` | Hand over no output that a type marks secret |
| `host-not-fitting` | Add a template to `reaches` that the host fills |
| `shared-provider-domain` | Name the value under `Outputs`, so that it is stored |
| `admission-limit` | A subscription holds at most eight such hosts at once |
| `operation-ended`, `no-operation`, `subscription-removed` | Nothing. The call it belonged to is over |

## Judging a host in your own code

Your block needs none of these, because the parser and the guard do the work.
The kit exports them for tools of your own:

| Function in `contract` | What it tells |
|---|---|
| `ParseReachTemplate` | The parts, placeholders and port of one entry |
| `ReachTemplate.Admits` | Whether an entry names a host and port |
| `IsReachLabel`, `IsReachHost` | Whether a filled value or host is allowed |
| `OnSharedProviderDomain` | Whether a host lies on a domain that a provider shares between its customers |

`OnSharedProviderDomain` is only as complete as the Public Suffix List. Pass a
name in its ASCII form, such as `x.xn--gnstigbestellen-zvb.de`. It calls a name
with any other character shared, so that you refuse it. An address, an empty
text and a name under an unlisted top-level domain are never shared.
