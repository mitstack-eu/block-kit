# Signing and sending a server's report

This page is for the author of a block whose servers or cluster nodes report to
mitstack. A node report is a JSON body that a machine posts to
`/v1/cluster-reports` to say what it finds. It shows how to sign one with
`helpers/reportproof`, and how to let a plain server send its own with
`helpers/reportsender`.

A machine sends its report with a report token, a secret for one subscription. A
token can leak, so each report also carries a proof: a signature made with a key
that only the machine holds, or that only its cluster's API server holds.

## Signing a report

Send the proof in the header `Mitstack-Report-Proof`, and the public keys in the
report's `jwks` member. A proof covers the exact bytes you post and holds for ten
minutes.

| The machine | How it signs | What goes in `jwks` |
|---|---|---|
| A Kubernetes node | Runs `reportproof.TokenRequestScript`. The API server signs, so the node holds no key | The answer of `/openid/v1/jwks` |
| A server that runs Go | Calls `reportproof.Sign(key, kid, body, origin, time.Now())` with an Ed25519 key it made itself | `reportproof.KeySet(kid, publicKey)` |
| Another server | Runs `reportproof.SignScript`, which needs only bash and openssl | What its `keyset` mode prints |

`kid` is a name you choose for the key. The Kubernetes script needs `kubectl`. Give the
report's service account a role that allows `create` on `serviceaccounts/token` for its
own name alone. Then run:

```bash
bash token-request.sh /tmp/body.json https://api.mitstack.dev/v1/cluster-reports my-namespace my-report-account
```

On another server, make the key once and keep it there:

```bash
openssl genpkey -algorithm ed25519 -out /var/lib/my-agent/report.key
bash sign.sh keyset /var/lib/my-agent/report.key host-1
bash sign.sh proof /var/lib/my-agent/report.key host-1 https://api.mitstack.dev /tmp/body.json "$(date +%s)"
```

Both scripts refuse an address that is not `https`. `sign.sh` also refuses a `kid`
with anything but letters, digits, dots, underscores and hyphens, a time that is not
a whole number, and a key that is not Ed25519.

A Docker host also keeps a stream open on which the platform announces new commits.
`bash sign.sh stream <key> <kid> <origin> <subscription id> <unix time>` prints the
token for it, as `reportproof.SignStream` does in Go. It lasts ten minutes and names
the host's own subscription.

The receiving side checks with `reportproof.Verify`, and with `VerifySubject` for a
token without a body. Both allow a clock one minute of drift.

## Letting a server send its own report

`helpers/reportsender` gives a server without Kubernetes everything it needs to
prove that it is ready, so your block never logs in to it. The server's image needs
systemd, `/usr/bin/python3`, bash and openssl.

Enrolment is the server's first call, which registers it with the platform. The
server proves who it is with an enrolment token, a one-use secret your block made
for it. The answer is the report token for every later report.

The drawing shows that the server calls the platform, and that your operator only
learns the result from there.

```mermaid
sequenceDiagram
    participant O as Your operator
    participant P as mitstack platform
    participant S as Server
    P->>O: subscribe
    O->>O: make the enrolment token
    O->>S: create it through the provider, with the token in its first files
    O-->>P: the digest of the token, as an output
    loop at each boot and every five minutes
        opt the server has no report token yet
            S->>P: register with the enrolment token
            alt the digest matches
                P-->>S: 200 with the report token
            else no digest yet, or no match
                P-->>S: 503 or 401, so ask again at a later run
            else the token was used before
                P-->>S: 409, so stop for good
            end
        end
        S->>S: check readiness, sign the report
        S->>P: the signed report
    end
    P->>O: ask whether the server is ready
    O->>P: read the newest reports
    P-->>O: the reports
    O-->>P: ready, or not yet
```

A run that has no report token after its registration ends there and sends no report.
The drawing was read from `helpers/reportsender`, `observe/node_reported.go` and the
platform's enrolment route.

### Making the token

1. Make a new token for each server, from at least 32 random bytes. It may hold 32
   to 512 letters, digits and `._~+/=-`.
2. Publish its digest, never the token, as the output `enrolmentTokenSha256` of the
   resource that stands for the server. The resource's type must declare that
   output, as `hetzner.server` does. Do this as soon as the server exists: until the
   platform has the digest it answers 503, and the server waits for a later run.
3. Keep the digest where your observer can read it later, such as in a label of the
   server. Report the same digest on every call. Do not make a new token for a server
   that exists, because it read its files at first boot only.

```go
sum := sha256.Sum256([]byte(token)) // no newline after the token
digest := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
```

To test your encoding: the token `enrol-0123456789abcdef0123456789abcdef` gives
`si7dfiznw5as4474qt4iji4b63hjiwew67hn3v6bmqmfspbx6qka`.

### Rendering the files

```go
files, err := reportsender.Sender{
	EnrolmentToken: token,
	ReadinessCheck: `printf '{"ready": %s}' "$(systemctl is-active -q app && echo true || echo false)"`,
}.Render(ctx)
```

Pass the context of the call you are answering, because it holds the platform's
address and the subscription. Write each file under `write_files` in cloud-init, and
add `reportsender.StartCommand` to `runcmd`. The command closes the directory to
everyone but root and starts the timer.

`Render` refuses a request without a callback or subscription id, an address that is
not `https`, an empty readiness check and a token outside the rule above. Its error
never holds the token.

### Writing the readiness check

The check is a shell command that prints one JSON object, which becomes the report's
`state`. Your observer reads it with `observe.NodeReportsClient`, as
[Observing a resource the platform cannot reach](observe.md#observing-a-resource-the-platform-cannot-reach)
shows. Count only a report whose `madeAt` is after the request's `VerbAt`.

- Do not print a member named `argocd`, `repositorySecrets`, `appProjects`,
  `kubernetes`, `admission`, `subscriptionResources`, `defaultDenyPolicies`,
  `securityScans`, `checks`, `nodes` or `subscriptionResourceKinds`. mitstack judges
  those as a cluster's. Nothing refuses them, so check this yourself.
- `state` becomes `{"unreadable": "<reason>"}` when the check exits with an error,
  runs longer than a minute, prints more than 64 KiB, or prints no JSON object. Read
  that as a server that is not ready yet. The reason never quotes the check's output.

## What happens on the server

The timer runs the program at once, at each boot, and every five minutes. A run
registers the server if it has no report token yet, runs the check, signs the report
and sends it. It ends after at most 2 minutes and 40 seconds. Read its log with
`journalctl -u mitstack-report`, which never holds a token. A run exits with 75 when
the next run asks again, and with 1 when it stopped for good or its report was not
taken.

| Answer to the registration | What the server does |
|---|---|
| 200 | Keeps the report token, deletes the enrolment token and sends the report |
| 401 | Asks again at each run |
| 429 or 503 | Waits as `Retry-After` says, at most an hour, or until the next run |
| Another 5xx, or no answer it can read | Asks again at the next run |
| 409 for a spent token, a redirect, 404 or another status | Stops for good |

A refused report is lost, and the next run sends a new one. The program checks the
platform's certificate, follows no redirect and ignores proxy settings.

Two states need a person:

- **It stopped for good.** The reason is in
  `/var/lib/mitstack-report/enrolment-stopped`. Rebuild the server, which gives it a
  new token. This also happens when the answer with the report token was lost, or
  when the disk was full, because the enrolment token is then spent.
- **It keeps getting 401.** The published digest is usually not the digest of the
  server's token. The type may also lack the output, or the subscription is being
  removed. The server never stops asking by itself.

In both, no report arrives. Let your observer answer that the resource
[stands but fails](observe.md#a-resource-that-stands-but-fails) when a server has
sent nothing well after its boot.
