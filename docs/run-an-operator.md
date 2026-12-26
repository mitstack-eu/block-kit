# Starting an operator and talking to the platform

This page is for a block author who writes the `main` of an operator, the
program that answers the platform's calls for a block. It says how to start one,
how an instance fetches its own work, how to report progress, and how a program
on your server asks for a short-lived credential. The [README](../README.md)
explains the lifecycle calls, and the [index of helpers](helpers.md) lists every
other package.

## Starting in one line

Use `operator.Main`, from `helpers/operator`, when your operator serves only
`/hook`, `/logs` and `/healthz`:

```go
func main() { operator.Main(newConfig) }

func newConfig(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error) {
	return handler.Config{Resource: block{}, Manifest: manifestYAML, JWKSURL: jwksURL, Logs: logs}, nil
}
```

A block with resources also fills `Observers` and `Types`, as
[Building a handler](handler.md#building-a-handler) shows. `Main` listens on
`LISTEN_ADDR`, or on port 8080 when that is empty. It keeps the last 500 log
lines for `/logs`, and it starts the
[egress forwarder](egress-guard.md) before it calls `newConfig`. On SIGTERM it
gives calls under way 25 seconds to finish, which fits in the 30 seconds that
Kubernetes waits. A setting it cannot use ends the
process with status 1 and a line that names the reason.

## Starting an operator with its own routes

An operator with another route starts itself. Call
[`egressforward.Start`](egress-guard.md) before your first call out, then serve
through `sender.Serve`, from `helpers/sender`. It answers the platform's calls
and fetches jobs beside them.

```go
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
defer stop()
err := sender.Serve(ctx, sender.Serving{
	Server:    &http.Server{Handler: routes, ReadHeaderTimeout: 10 * time.Second},
	Listener:  ln,
	Config:    sender.ConfigFromEnv(os.Getenv),
	StopLimit: 25 * time.Second,
	Release:   h, // the kit's handler, which names your block and version
})
```

`Serve` runs the server itself, so do not call `Server.Serve` as well. It
refuses to start without a server, a handler, a listener or a `StopLimit` above
zero, or when nothing names your release. A router or a middleware does not name
it, so pass the kit's handler as `Release`.

When `ctx` ends, `Serve` fetches nothing new and lets the work in flight finish
for up to `StopLimit`. Then it cancels what is left, and the platform gives those
jobs to another instance. If you run your own server, start
`sender.Run(ctx, h, cfg)` in a goroutine of its own. It cancels jobs at once when
`ctx` ends.

## Fetching jobs instead of being called

A job is one signed lifecycle call that waits at the platform until an instance
of your operator fetches it, so the platform needs no route to your operator. An
instance must first enrol, which registers its key with the platform.

> Once one instance of a release has enrolled, the platform sends that release's
> jobs only to its enrolled instances, for good. Try it first on a block with an
> id of its own that only a test app uses, never on a release in use.

A release whose manifest names no `spec.lifecycle.endpoint` can only be served
this way, so enrol its instances before an app subscribes to it.

| Setting | Constant in `sender` | What it holds |
|---|---|---|
| `MITSTACK_API_ORIGIN` | `OriginSetting` | The platform's `https` origin, with no user, path or query |
| `MITSTACK_ENROLMENT_CODE` | `EnrolmentCodeSetting` | A code for one block and version, valid for one hour |
| `MITSTACK_PLATFORM_TOKEN_FILE` | `TokenFileSetting` | The path of a Kubernetes service-account token whose audience is the platform's origin |
| `MITSTACK_SENDER_KEY_FILE` | `KeyFileSetting` | Where the instance keeps its key, on a volume that outlives a restart |
| `MITSTACK_JWKS_URL` | `JWKSURLSetting` | The platform's signing keys. Empty means `/.well-known/jwks.json` beneath the origin |

An instance enrols in one of two ways, and the code wins when both are set:

- **By code.** An owner or admin of the organisation that owns the block asks for
  it, with the tool `create_agent_enrolment_code` of mitstack's MCP server at
  `https://api.mitstack.dev/v1/mcp` or with `POST /v1/blocks/{id}/versions/{version}/agent-enrolment-codes`. The route
  refuses an organisation's own token, because it records which person asked. A
  code needs a key file.
- **By token.** The cluster writes and renews the token file. The platform enrols
  only a release it has admitted and that an app uses. Without a key file, the
  instance keeps its key in memory and enrols again after each restart.

With neither, the operator logs a line that begins `sender: no enrolment` and
goes on answering calls.

The key file must be a regular file that only its owner can read. The sender
writes it with mode 0600 and never writes the token to it. What makes an instance enrol
again differs. By code only a different code does, so give each new release a code of its
own. An instance that keeps the old code goes on fetching the old release's jobs. By token a new
release enrols by itself.

The sender stops before its first request when the origin, the key file or the token file
cannot be used. A code without a key file stops it too, and so does a token without a release to name. The
release is the one `Config.BlockID` and `Config.Version` name, or otherwise the handler's.

## What a job may cost

- An instance runs at most eight jobs at once (`sender.MaxJobs`).
- A job has the time its request names, or 10 seconds for a log read. After that
  the platform gets a 504, whatever your handler returns.
- The sender renews its claim on a job every 20 seconds, and a claim lasts 60. If
  no renewal succeeds, the job stops after 55 seconds and sends no result. The
  platform then gives it to another instance. It fails the job instead after the
  third lapsed claim, or when the job hands out a credential.
- Pass the handler's context to every call. A call without it runs on after its
  job was stopped.

Your progress events and the readable texts of a result are cut of every secret
the request carries. Outputs, secret outputs, credentials and leases are sent as
you wrote them, and the platform seals the secret ones. A body that is not a JSON
object is not cut.

## When fetching stops

| What happened | What the sender does | What you do |
|---|---|---|
| The network failed, or a 5xx answer | It tries again after a second, doubling to a minute | Nothing |
| 429 | It waits as `Retry-After` says, at most 15 minutes | Nothing |
| The code was refused | `Run` ends with `sender.ErrEnrolmentRefused` | Give it a new code |
| The token was refused with 401 | It reads the token file again and retries | Read the platform's reason in the log |
| The token was refused for another reason, such as 422 | `Run` ends with the platform's answer | Have the release admitted, and an app use it |
| 403 on a fetch | `Run` ends with `sender.ErrReleaseNotAdmitted` | Start it again once the platform accepts the release |
| 401 on a fetch: the instance's registration was removed, or unused for seven days | By token it enrols again. By code `Run` ends | By code: delete the key file and give a new code |
| Any other answer, such as a redirect, which the sender never follows | `Run` ends with the platform's answer | Check `MITSTACK_API_ORIGIN` |

A stopped sender logs why, and `Serve` goes on answering the platform's calls. An
event the platform refuses is logged and not sent again. When the platform answers any
message about a job with 409, the instance no longer holds that job and stops it.

## Reporting progress and commits

The handler reports the start and end of each call. During long work, add
`events.EmitProgress(ctx, "Applied 3 of 7 resources")` from `helpers/events`. An
event is only shown to people, and nothing waits for it. Without a callback in
the request it does nothing.

The helper removes the request's secrets of four characters or more, and texts
shaped like a secret, such as a private key or `password=`. A bearer token of
fewer than 20 small letters looks like a word and stays, so never put one in an
event. `events.CutSecrets(text, secrets...)` runs the same filter over a text of your own.

The platform also accepts an `unhealthy` message, and named facts beside a text, but no
function of the kit sends either yet.

`events.ReportCommit(ctx, "acme/gitops", commit)` tells the platform that a
commit landed, so the cluster or host that reads the repository pulls it at once.
It asks once. If it returns an error, log it and carry on. Never undo the commit,
because the reader also pulls on its own timer.

`events.PlatformFrom(ctx)` returns the platform's address and the request's
token, for another platform route you call on behalf of this request.

## Asking for a lease from your server

A lease is a short-lived credential that another block mints for a resource, such
as a signed upload link. `helpers/lease` asks for one. It runs in a program on
your server or cluster, because it needs the report token that only that machine
holds. Your operator never has that token.

```go
platform := lease.Platform{BaseURL: "https://api.mitstack.dev", Token: reportToken}
answer, err := platform.Ask(ctx, "scaleway.cockpit", map[string]string{"signals": "metrics,logs"})
```

The resource is the name or type your manifest requires or provides. The second
value goes to the other block unread. It must become a JSON object, or be nil.
`answer.Credential` is raw JSON, and `answer.ExpiresAt` its expiry. `Ask` sends one
request, gives up after ten seconds and follows no redirect. An `HTTPClient` of your own
brings its own limits in place of these. A lease without an expiry, or one that has already
passed, is a plain error. A refusal is a `*lease.Refusal`:

| `Status` | Meaning |
|---|---|
| 401 | The token is unknown, or the subscription is being removed |
| 404 | Your block neither requires nor provides the resource |
| 409 | The other block offers no lease |
| 502 | The other block refused, or failed to mint one |
| 503 | It is not ready yet, or the platform is paused. Ask again after `RetryAfter` |

[Leasing to another block or server](credentials.md#leasing-to-another-block-or-server)
describes the side that mints one.

## Reading what happened to an app's commit

`helpers/delivery` holds the Go type `delivery.Record`, the platform's answer
about one commit of an app. `BuildResult.Conclusion` is `success`, `failure` or
`mitstack-failure`. The last means that a call to mitstack itself failed, so do
not blame the commit. `Phase` is one of `building`, `build-failed`,
`gates-failed`, `deploying`, `healthy` and `rolled-back`. The package only
decodes the answer and makes no call.
