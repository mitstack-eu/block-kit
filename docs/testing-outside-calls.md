# Testing your outside calls

This page is for a block author whose operator calls a host outside the cluster. It
shows how to prove three things in your tests: that `reaches` in your manifest is
complete, that `main` sends its calls through the egress guard, and that `main` fetches
its jobs correctly. [The hosts an operator calls](outside-hosts.md) explains `reaches`,
and [the egress guard](egress-guard.md) refuses every host it does not list.

| To prove | Use |
|---|---|
| Each host your tests call is in `reaches`, and each entry is used | `kittest.RunRecordingEgress` |
| `main` starts the egress forwarder before its first call | `kittest.AssertCallsOutThroughTheGuard` |
| `main` fetches jobs only once it is enrolled | `kittest.AssertFetchesJobsOnlyOnceEnrolled` |

`blockverify` requires none of them.

## Recording the hosts your tests call

`RunRecordingEgress` wraps a package's test run. The drawing shows that a recorder
stands between your code and a fake of the vendor, so your code keeps the vendor's real
address. It was read from `verify/kittest/egress.go`.

```mermaid
flowchart TD
    tests[Your tests]
    code{{Your block's code}}
    recorder[Egress recorder]
    answer[Your answer function]
    fake[Your fake of the vendor]
    reaches[reaches in manifest.yaml]
    tests -- run --> code
    code -- "calls api.example.com<br/>through HTTPS_PROXY" --> recorder
    recorder -- asks who answers<br/>for this host --> answer
    recorder -- passes the<br/>request to --> fake
    recorder -- is compared, after<br/>the last test, with --> reaches
```

```go
//go:embed manifest.yaml
var manifestYAML []byte

func TestMain(m *testing.M) {
	kittest.RunMainWhenAsked(main) // first, for the two checks below
	os.Exit(kittest.RunRecordingEgress(m, manifestYAML, answerAsTheVendor))
}

var fakeVendor = httptest.NewServer(vendorRoutes()) // your own handler

func answerAsTheVendor(target string) (string, error) {
	return fakeVendor.Listener.Addr().String(), nil
}
```

The run fails for a host that no entry of `reaches` admits. It also fails for an entry
that no test called, but only when every test ran and passed, so not with `-run`,
`-skip` or `-short`.

- **Build your test's HTTP client on `kittest.EgressTransport()`.** The recorder answers
  with a certificate that only this transport trusts.
- The answer function gets the `host:port` your code called, and returns the
  `host:port` of a plain HTTP test server. It runs again for each request, so a test can
  switch servers. When it returns an error, or is nil, the call is recorded and
  answered 502.
- Pass the bytes of your real `manifest.yaml`, never a list typed in the test.
- An entry that is one whole placeholder, such as `{appHost:name}`, admits every host on
  its port. The check then never reports a missing host on that port.
- The recorder sees only HTTPS calls that follow `HTTPS_PROXY`.

`kittest.CheckReaches` compares any list of hosts with a manifest. A call to the
platform itself needs no entry.

## Proving main starts the forwarder first

This check starts your test binary as a separate process that runs `main`, and sends it
a request that makes it call out. It does so twice: with a guard named in the settings,
and without one. Both times the call out is noted and refused with 502, so `main` answers
as it does when a vendor is down.

```go
kittest.AssertCallsOutThroughTheGuard(t, kittest.OperatorProcess{
	ListenSetting: "LISTEN_ADDR",
	Manifest:      manifestYAML,
	Env:           []string{"VENDOR_TOKEN=test"},
	CallOut: func(tb testing.TB, base string) {
		resp, err := http.Post(base+"/sync", "application/json", strings.NewReader(`{}`))
		if err != nil {
			tb.Fatalf("POST %s/sync = %v", base, err)
		}
		_ = resp.Body.Close()
	},
})
```

| Field | What it holds |
|---|---|
| `ListenSetting` | The setting `main` reads its listen address from. The check sets it to a free address such as `127.0.0.1:41234`, and `main` must log that exact text within ten seconds, once it listens |
| `Manifest` | The bytes of your manifest |
| `Env` | Every other setting `main` needs, as `NAME=value` |
| `CallOut` | Sends a request to `base`, the address of `main`, and returns once it has the answer. A call out that `main` makes later is not judged |

It fails when:

- with a guard named, a call does not reach the guard with the token the settings point
  to. `main` must call `egressforward.Start` before any other call;
- without a guard, no call goes out through `HTTPS_PROXY`, or one carries a token;
- `main` looks a host's name up itself, which shows a call past every proxy, such as a
  plain HTTP call;
- `main` calls a host that `reaches` does not admit;
- the guard's token appears in what `main` prints.

**What it cannot see.** A call to an address in digits, such as `http://203.0.113.9/`,
and a name that `main` looks up through a `net.Resolver` of its own both pass unseen. On a
cluster, the network rule of a namespace labelled `mitstack.dev/egress-guard-only` stops
them. A call that a package-level variable makes before `main` runs is not seen either.
It fixes Go's proxy setting too early, so the later calls skip the guard and the check
fails.

`main` gets the settings of your test process, and the check prints what `main` writes.
It hides only the guard's token, so any other secret that `main` logs reaches the test
log.

## Proving main fetches its jobs only once enrolled

An operator can [fetch its jobs](run-an-operator.md#fetching-jobs-instead-of-being-called)
instead of being called. This check plays the platform's three routes for that,
`/v1/agent/enrol`, `/v1/agent/fetch` and `/v1/agent/send`, and starts `main` three times:

| Run | What `main` has | What it must do |
|---|---|---|
| 1 | No code and no token file | Answer your signed call on `/hook`, log `sender: no enrolment` and open no connection to the three routes |
| 2 | A one-time code from mitstack | Enrol with it, fetch the same call as a job, and send back the answer of run 1 |
| 3 | A token file, as a cluster gives | Enrol with the token, naming its block and version, and then do the same as in run 2 |

The third run starts only when the second passed. It fails when `main` calls
`sender.Run` with your own routes, because only the handler of `handler.New` names the
block and version. A `main` that calls `sender.Serve` with your routes and no `Release`
already fails the first run. Set `Release` as
[Starting an operator with its own routes](run-an-operator.md#starting-an-operator-with-its-own-routes)
shows.

```go
signer := kittest.NewSigner(t, "kid-example", 7)
status, answer := kittest.AssertFetchesJobsOnlyOnceEnrolled(t, kittest.FetchingProcess{
	ListenSetting: "LISTEN_ADDR",
	Env:           []string{"MITSTACK_JWKS_URL=" + signer.JWKSServer(t)},
	Signer:        signer,
	Operation:     "subscribe",
	Body:          []byte(`{"operation":"subscribe","subscriptionId":"sub-example"}`),
})
if status != http.StatusOK || !strings.Contains(string(answer), `"subscriptionId":"sub-example"`) {
	t.Errorf("main answered the subscribe %d %s; want 200 naming the subscription", status, answer)
}
```

It returns the status and body of the first run, for your own comparison.

- `main` must trust the key of `Signer`. When `/hook` answers 401 or 403, the check fails
  at once. Set `MITSTACK_JWKS_URL` even when `main` reads it with
  `sender.JWKSURLFromEnv`, because the check serves no key set at its own origin.
- Leave `MITSTACK_API_ORIGIN`, `MITSTACK_ENROLMENT_CODE`, `MITSTACK_SENDER_KEY_FILE`,
  `MITSTACK_PLATFORM_TOKEN_FILE` and `SSL_CERT_FILE` out of `Env`. The check sets them.
  `main` reads the first four through `sender.ConfigFromEnv`.
- `main` must log its listen address, as in the check before this one.
