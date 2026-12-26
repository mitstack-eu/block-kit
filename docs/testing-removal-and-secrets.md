# Testing removal and secrets

This page is for a block author. It explains two tests that every block needs: that an
unsubscribe finds everything a failed subscribe left behind, and that no secret reaches
an answer or a log. [Testing a block](testing.md) lists the other tests.

## Proving teardown after a broken setup

A `subscribe` can fail after it has already made something. The `unsubscribe` may then
reach a restarted operator that has no record of it.
`kittest.AssertTeardownAfterBrokenSetup` proves that nothing stays, wherever the
`subscribe` broke. The drawing was read from `verify/kittest/brokensetup.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant T as The check
    participant B as Your block
    participant F as Your fake provider
    T->>B: subscribe, with nothing broken
    B->>F: make each change
    F->>T: report each change, to count them
    loop for each change that was counted
        T->>B: subscribe, with a new fake
        B->>F: make each change
        F->>T: report the change, before making it
        T-->>F: an error, at this one
        F-->>B: that error
        T->>B: unsubscribe, to a new process with no record
        B->>F: find and delete what stands
        T->>F: what do you still hold?
        F-->>T: nothing, or the test fails
    end
```

```go
func TestUnsubscribeDeletes_AfterASetupBrokenAtAnySideEffect(t *testing.T) {
	cfg := testConfig(t, "", nil)

	kittest.AssertTeardownAfterBrokenSetup(t, kittest.BrokenSetup{
		Manifest:    cfg.Manifest,
		Types:       cfg.Types, // your type snapshot
		Desired:     subscription,
		NewProvider: func(faults *kittest.Faults) kittest.FaultProvider { return newFakeHetzner(t, faults) },
	})
}
```

`NewProvider` returns an empty fake for each run. The fake has two methods:

| Method | What it returns |
|---|---|
| `Process() (handler.Resource, map[string]handler.Observer)` | Your block's code and its observers, as a newly started operator builds them |
| `Holds(subscriptionID string) []string` | The name of everything the fake holds for the subscription |

- The fake calls `faults.SideEffect("<what>")` before every change it makes, and returns
  the error it gets. When one call makes several changes, it reports each.
- The check counts the changes by position, so your block must make them in the same
  order on every run.
- A block that recovers from a broken change, by trying again for example, may answer
  the `subscribe` with 200. The unsubscribe that follows is still checked.

## Proving no secret leaks

`kittest.AssertNoSecretLeak` sends your handler signed requests with known secrets in
them. It fails for each secret, and each signed token of the request, that shows up in
an answer from `/hook`, in the standard logger's output or in a line of `GET /logs`. The
message shows the secret only in redacted form.

```go
kittest.AssertNoSecretLeak(t, kittest.SecretLeak{
	Secrets: []string{apiToken},
	Serve: func(logs *webhook.LogBuffer) (http.Handler, *kittest.Signer) {
		signer := kittest.NewSigner(t, "example", 1)
		cfg := testConfig(t, fake.url, logs)
		cfg.JWKSURL = signer.JWKSServer(t)
		h, err := handler.New(cfg)
		if err != nil {
			t.Fatalf("handler.New: %v", err)
		}
		return h, signer
	},
	Requests: []kittest.LeakRequest{
		{Name: "subscribe", Body: subscribe("sub_1")},
		{Name: "subscribe whose firewall name another firewall holds", Body: subscribe("sub_taken"), Fails: true},
	},
})
```

1. Put each secret where your operator reads it: under `secrets`, `secretInputs` or
   `appSecrets`.
2. Mark a request `Fails` when your code answers it with an error, so that your error
   texts are checked too. At least one request must fail.
3. Use your manifest's `metadata.id` as the body's `blockId`.
   `kittest.RequestBody(t, operation, desired)` builds a body from a
   `contract.Desired`. The check itself adds `nonce`, `createdAt`, `idempotencyKey` and
   the signed token.

It also fails a test that would prove nothing:

- a secret that is empty or in no request;
- no request marked `Fails`, or one that answers below 400;
- a body the kit cannot read, or an answer of 401;
- a `Serve` that replaces the standard logger's writer;
- a `GET /logs` that answers something other than 200, or has no lines.

Do not run it in parallel with a test that logs, because it listens to the standard
logger while it runs.
