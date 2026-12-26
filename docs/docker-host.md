# Setting up a Docker host

This page is for the author of a block that builds a server which runs apps as
Docker containers. It covers the files `helpers/dockerhost` renders for that
server, how to open an app only to an organisation's members, and how to reach
an app over TLS inside the host. A block that lands an app on such a host reads
[Landing an app on a Docker host](docker-host-apps.md) instead.

The package renders text and writes nothing. Your block puts each file on the
host, through cloud-init or over SSH.

## The files of the host

The host gets Ubuntu's `docker.io` package, a Docker network named `appnet`, and
the edge: one `caddy:2` container that takes ports 80 and 443 and passes each
request to the right app.

| Call | What it gives |
|---|---|
| `dockerhost.SSHLockdown()` | An sshd setting that turns off password, keyboard-interactive and root login |
| `edge.Setup()` | The script `/usr/local/sbin/mitstack-host-setup`, which installs Docker, creates `appnet` and starts the edge |
| `dockerhost.Setup()` | The same script for an edge that sets no `RouteDir` |
| `edge.Caddyfile()` | The edge's configuration, `/opt/app/Caddyfile` |
| `edge.Site(route)` | The text of one more site, for a `.caddy` file in `RouteDir` |
| `dockerhost.SiteNames(file)` | The hostnames such a file serves, to see whether one is taken |
| `dockerhost.EdgeRunning` | A shell test that passes only while the edge runs, for a readiness check |
| `dockerhost.Package` | The name of the one Ubuntu package the host needs, for a block that installs it itself |

Each file is a `dockerhost.File` with a `Path`, a `Mode` and its `Content`. The
script tries the install and the start of the edge up to ten times each, ten
seconds apart, and exits 1 when either never succeeds.

```go
edge := dockerhost.Edge{
	PublicIP:   "203.0.113.10",
	IPUpstream: "shop-app:8080",
	Routes:     []dockerhost.Route{{Hostname: "shop.example.org", Upstream: "shop-app:8080"}},
	Compress:   true,
	RouteDir:   "/opt/app/routes",
}
caddyfile, err := edge.Caddyfile()
```

Caddy gets each hostname a publicly trusted certificate. It serves the public IP
with a certificate of its own and passes those requests to `IPUpstream`, always
over plain HTTP. Without an `IPUpstream` the IP answers 204. A call to port 80 is
redirected to HTTPS. `Compress` lets Caddy compress each answer for a client that
accepts it.

Set `RouteDir` when apps come and go after the host has started. To add a route,
write the text of `edge.Site(route)` there as `<app>.caddy`, then run
`docker exec caddy caddy reload --config /etc/caddy/Caddyfile`.

`Caddyfile` and `Site` refuse a value that could break out of the configuration:

- an address that is not plain IPv4
- a hostname of one label, one that is an IP address, or one with a character
  other than a small letter, a digit, a dot or a hyphen
- an upstream without a port from 1 to 65535
- a hostname routed twice
- a `RouteDir` or `UpstreamCA` that is not an absolute path of plain names

## Opening an app only to an organisation's members

The sign-in companion is a small container beside the edge. The edge asks it
about each request, and it lets only members of the app's organisation through.
Turn it on with a route's `SignIn` field:

```go
signIn := &dockerhost.SignIn{
	AppID:          "app_8d21b0c4",
	SignInHostname: "costs.apps.mitstack.dev",
	Hostnames:      []string{"costs.apps.mitstack.dev", "costs.example.org"},
}
site, err := edge.Site(dockerhost.Route{Hostname: "costs.example.org", Upstream: "costs-app:8080", SignIn: signIn})
```

`SignInHostname` must be the app's name under `apps.mitstack.dev`, mitstack's
public domain for apps, because mitstack returns a visitor only there. List every
hostname of the app in `Hostnames`, and render one site for each. `Site` refuses
a list that lacks the route's own hostname or `SignInHostname`, and an `AppID`
that is not 1 to 64 letters, digits, `-` or `_`.

The picture shows that the app sees a request only after the companion has admitted
the visitor. Every message between the visitor and the companion passes through the
edge.

```mermaid
sequenceDiagram
    participant V as Visitor's browser
    participant E as Edge
    participant C as Sign-in companion
    participant M as mitstack platform
    participant A as App
    V->>E: open a page of the app
    E->>C: may this visitor in?
    opt five minutes since the last check
        C->>M: is this person still a member?
        M-->>C: yes, no or no answer
    end
    alt a member
        C-->>E: yes, with the member's details
        E->>A: request with the member's headers
        A-->>V: page, through the edge
    else no session, or no longer a member
        C-->>V: go to mitstack to sign in
        V->>M: sign in
        alt a member of the app's organisation
            M-->>V: go back to SignInHostname with a code
            V->>C: the code
            C->>M: exchange the code, ask who this is
            M-->>C: the member
            C-->>V: a session, then open the page again
        else no member
            M-->>V: 403, on mitstack's own page
        end
    else mitstack does not answer
        C-->>V: 503, try again in a minute
    end
```

What the app and its visitors can rely on:

- The app receives `X-Mitstack-User`, `X-Mitstack-Email`, `X-Mitstack-Name`,
  `X-Mitstack-Org` and `X-Mitstack-Role`. The edge first deletes those headers
  from the visitor's request, so no visitor can forge them.
- The headers prove nothing about a call that did not come through the edge.
  Another container on `appnet` can call the app directly and send any header.
- A removed member keeps access for at most five minutes.
- A request without a session that is not a `GET` or `HEAD` gets status 401
  instead of the way to sign in.
- On a custom domain the visitor also signs in at `SignInHostname`. A link that
  works once, within 60 seconds and in the same browser, brings the session across.
- Paths under `/.mitstack/` belong to the companion. Signing out takes a `POST` to
  `/.mitstack/sign-out` from the app's own page and ends the session on that
  hostname only. After a sign-out on a custom domain, the session at
  `SignInHostname` still stands, so the app stays open there.
- One visitor address can make 30 sign-in requests a minute, and gets status 429
  after that. One sign-in takes two of them, or four on a custom domain.

Run the companion from the kit's [tools image](work-on-a-server.md), with
`tools.SignInPath` as the entrypoint. Name the container `signin.ContainerName`, put
it on `appnet`, and give it a volume at `/data`, which keeps its key and the ended
sessions. Without that volume, a restart signs every visitor out. It runs as user
65532 and holds no mitstack credential of its own.

## Reaching an app over TLS inside the host

Some apps refuse plain HTTP even from the edge. For such an app the host keeps
its own certificate authority, a key that signs certificates only this host
trusts. The program `mitstack-cert` does the work. Copy it onto the host with
`tools.Cert.Args(dest)`, as [Copying a tool out of an image](work-on-a-server.md)
shows, where `dest` is the path it lands at.

| Command | What it does |
|---|---|
| `mitstack-cert authority <authority dir>` | Makes an authority for ten years as `ca.crt` and `ca.key`, or keeps the one it finds |
| `mitstack-cert issue <authority dir> <container name> <cert dir>` | Writes a new `tls.crt` and `tls.key` for 90 days, for that container name and `127.0.0.1` |
| `mitstack-cert days-left <authority dir> <cert dir>` | Prints the whole days left. A certificate past its end gives a number below zero |

Do this in the host's setup, and repeat steps 2 to 4 on a schedule well inside
the 90 days:

1. Make the authority. Never mount its directory into an app's container, because
   `ca.key` can sign a certificate for every app.
2. Run `days-left` for each app. Issue a new certificate when it prints 30 or
   less, and whenever it exits with an error, as it does for an app without one.
3. After each `issue`, give `<cert dir>` and `tls.key` to the user the app runs
   as, with `chown`. Both are open to their owner alone. Under Docker's
   userns-remap, which gives a container's users other ids on the host, that id
   is the start of the remap user's range in `/etc/subuid` plus the user id inside
   the container. The remap user is `dockremap` when the setting is `default`.
4. Restart the app only after the `chown`, because until then it cannot read the
   new key.
5. Copy `ca.crt` into `RouteDir` under the name `dockerhost.HostAuthorityFile`,
   before you write the first route that uses it. Caddy refuses its whole
   configuration while that file is missing. The edge must have a `RouteDir`, or it
   cannot read the file.
6. Set the route's `UpstreamCA` to `dockerhost.EdgeHostAuthority`. The edge then
   calls the app over `https` and expects the container name of `Upstream` in its
   certificate.
7. Copy `ca.crt` alone into another directory and mount that read-only into the
   app at `/mitstack-tls`. Its
   [health check](docker-host-apps.md#checking-an-app-from-inside-its-container)
   then trusts only this authority.

Mount `<cert dir>` read-only into the app, and tell the app where to find both
files. Never point `IPUpstream` at an app that serves only TLS.

The program exits 1 with the cause when it cannot do the work, and 2 for wrong
use. It refuses an empty directory name, a container name that is not 1 to 63
small letters, digits and inner hyphens, and an authority that would end before
the new certificate. It also refuses an authority directory that holds only one
of the two files, so a lost key is never quietly replaced. Restore the other file, or
remove both to make a new authority. After a new authority, every app needs a new
certificate, and steps 5 and 7 need the new `ca.crt`.

From Go, use `EnsureAuthority`, `Issue` and `DaysLeft` in `helpers/hostca`. In a
test, `hostcatest.TLSServer` serves a certificate signed that way.
