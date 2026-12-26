# Testing on a scratch server

This page is for the author of a block whose servers
[enrol with mitstack and send signed reports](node-reports.md). It shows how to prove
that with a real server, without calling the real platform. `verify/platformstandin`
starts a stand-in: a small program on a server of its own, which your block's server can
reach. It answers the platform's routes for reports and for enrolment (the one call by
which a new server registers with mitstack).

The drawing shows that your test starts both servers, and that your block's server talks
only to the stand-in. It was read from `verify/platformstandin/scratch.go` and
`platform.go`.

```mermaid
flowchart TD
    test{{Your scratch test}}
    code[Your block's<br/>server code]
    hetzner(Scratch project<br/>at Hetzner Cloud)
    standin[Stand-in server]
    server[Your block's server]
    test -- creates and deletes<br/>the stand-in through --> hetzner
    test -- publishes a digest to,<br/>and waits for reports at --> standin
    test -- calls --> code
    code -- creates and deletes<br/>the server through --> hetzner
    hetzner -- runs --> standin
    hetzner -- runs --> server
    server -- enrols with, and<br/>sends reports to --> standin
```

## Before you start

Make a Hetzner Cloud project that is used for tests alone, because the stand-in creates
and deletes servers, SSH keys and firewalls in it. In that project, under Security, then
API tokens, make a token with read and write rights. The test reads it from
`HCLOUD_SCRATCH_TOKEN`, and `Start` fails when that is not set.

Your block must make its own server in the same project with the same token, for example
with `cloud.New(os.Getenv(platformstandin.TokenVariable))` from
`capabilities/hetzner/cloud`.

## Writing the test

Put the test behind the `scratch` build tag, so that CI never runs it. `makeServer` and
`deleteServer` stand for your block's own code.

```go
//go:build scratch

package yourblock_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reportsender"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

// writeFiles goes into cloud-init's write_files, and runcmd into its runcmd.
var (
	makeServer   func(ctx context.Context, writeFiles []reportsender.File, runcmd []string) (serverID int64, err error)
	deleteServer func(ctx context.Context, serverID int64) error
)

func TestScratch_ServerEnrolsAndSignsItsReports(t *testing.T) {
	ctx := t.Context()
	standIn, err := platformstandin.Config{Run: "myblock-enrol"}.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := standIn.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})

	subscriptionID := "sub_" + rand.Text()
	enrolmentToken := rand.Text() + rand.Text()
	sum := sha256.Sum256([]byte(enrolmentToken))
	digest := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
	if err := standIn.Publish(ctx, subscriptionID, digest); err != nil {
		t.Fatal(err)
	}

	ctx = events.WithEnvelope(ctx, events.Envelope{SubscriptionID: subscriptionID, Callback: &events.Callback{
		URL: standIn.Origin + "/v1/webhooks/operator-events", Token: standIn.Token,
	}})
	files, err := reportsender.Sender{EnrolmentToken: enrolmentToken, ReadinessCheck: `echo '{"ready": true}'`}.Render(ctx)
	if err != nil {
		t.Fatal(err)
	}
	serverID, err := makeServer(ctx, files, []string{reportsender.StartCommand})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := deleteServer(context.Background(), serverID); err != nil {
			t.Error(err)
		}
	})

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	report, err := standIn.AwaitNodeReport(waitCtx, platformstandin.ReportWait{SubscriptionID: subscriptionID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report.Verdict), `"signed"`) {
		t.Errorf("the server's first report has the verdict %s; want it signed", report.Verdict)
	}
}
```

Run it with room for every wait. Go's own limit of ten minutes would stop it part way,
and could leave servers behind:

```bash
HCLOUD_SCRATCH_TOKEN=<scratch project token> go test -tags scratch -run TestScratch_ -count=1 -timeout 60m ./...
```

- **Give each test its own `Run` name.** Two tests with the same name delete each
  other's servers. A name has 1 to 32 lowercase letters, digits and inner hyphens.
- **Delete your block's server yourself.** `Close` deletes only what carries the label
  `platform-standin-run=<run>`: the stand-in's server, its SSH key and its firewalls.
- **Pass `reportsender.StartCommand`.** Without it the server never sends a report, and
  the wait runs out with no other sign of the reason.
- **Call your server code, not a whole lifecycle handler.** The stand-in has no route for
  the progress events a handler reports.

### What Start and Close do

`Start` first deletes what an earlier run of the same name left. It creates a `cx23`
server, builds the stand-in from the block-kit version in your `go.mod`, copies it there
and gets a Let's Encrypt certificate for the server's address. This takes a few minutes.
After ten it gives up, and it deletes what it made whenever it fails.

`Close` gives each of its three steps, for firewalls, server and SSH key, one minute, and
its error says which step failed. When a test never reached `Close`, the next start of
the same run cleans up.

### Waiting for a report

`AwaitNodeReport` returns as soon as the report arrives. It sets no limit of its own, so
give it a context with a deadline. When that passes, the error wraps
`context.DeadlineExceeded`.

The first report comes about a second after the server's first boot has run
`StartCommand`, and then one every `reportsender.ReportInterval`, which is five minutes.
To wait for the next one, pass the last report's `Sequence` as `ReportWait.After`. When
two servers report for one subscription, set `ReportWait.From` to the public address of
the one you want.

## How the stand-in differs from the platform

The stand-in checks a proof with the same `reportproof.Verify` as the platform. Its
verdict on a report is `signed`, `refused` or `unsigned`. A report without a proof is
`unsigned` until the server has signed one, and `refused` after that.

| Case | Stand-in | Platform |
|---|---|---|
| A report with a new key set | Keeps the first set, even when `jwksProof` signs the new one | Takes the new set when `jwksProof` proves it |
| An enrolment before a digest is published | 401 `enrolment refused` | 503 |
| The verdict | Holds only `reportSignature` | Holds more |
| A report that contains `\u0000` | Keeps it | 400 |

After `Close`, Hetzner may show the server as `deleting` for a short while.

### The routes

Your test normally reaches these through the functions above. The routes marked "test"
need `standIn.Token` as the bearer token.

| Route | Caller | Answers |
|---|---|---|
| `PUT /stand-in/v1/subscriptions/{id}/enrolment-digest` | test | 204 when recorded |
| `POST /v1/cluster-enrolments` | server | 200 with a report token, once. 401 for another token, 409 for a used one, 413 over 4 KiB |
| `POST /v1/cluster-reports` | server | 204 when kept. 401 `report token not recognised`, 400 when it is no JSON object, 413 over 256 KiB, 500 when it cannot read the sender's address |
| `GET /v1/subscriptions/{id}/node-reports` | test | The newest reports first, at most 50, or fewer with `?limit` |
| `GET /stand-in/v1/subscriptions/{id}/next-node-report` | test | The first report after `?after`, and from `?from` when given. 400 for a value it cannot read, 503 when the request ends first |

Both `GET` routes answer 404 `subscription not found` before a digest is published.

## Cutting the server off

`CutOutbound` puts a firewall on a server of the scratch project that admits only
outbound ICMP, so every connection the server opens fails. It returns once Hetzner has
applied the firewall, and gives up after five minutes. `Close` removes the firewall. To
prove that the server falls silent, cut it straight after a report and wait two report
intervals:

```go
if err := standIn.CutOutbound(ctx, serverID); err != nil {
	t.Fatal(err)
}
quiet, cancelQuiet := context.WithTimeout(ctx, 2*reportsender.ReportInterval)
defer cancelQuiet()
late, err := standIn.AwaitNodeReport(quiet, platformstandin.ReportWait{SubscriptionID: subscriptionID, After: report.Sequence})
if !errors.Is(err, context.DeadlineExceeded) {
	t.Errorf("after the cut, AwaitNodeReport = report %d, %v; want no report", late.Sequence, err)
}
```

## Recording the connections your test opens

`platformstandin.CaptureConnects` runs a function with `strace` attached to your test,
and returns the address and port of every connection that the test process and its
children opened meanwhile, successful or not. Here it proves that your code calls the
stand-in alone:

```go
standInAddr := netip.MustParseAddr(strings.TrimPrefix(standIn.Origin, "https://"))
connects, err := platformstandin.CaptureConnects(func() {
	callYourBlock(ctx) // the code whose connections you check
})
if err != nil {
	t.Fatal(err)
}
for _, c := range connects {
	if c.Addr() != standInAddr {
		t.Errorf("the block connected to %s; want only the stand-in at %s", c, standInAddr)
	}
}
```

- It works on Linux only, so use the build constraint `linux && scratch`.
- It never sees what your block's server opens.
- It returns addresses and no host names, and leaves out Unix sockets. Code that looks a
  name up also shows a connection to the name server, on port 53. Go may connect to each
  address of a name on port 53 too, without sending anything.
- It fails when `strace` does not attach or stop within 30 seconds, ends early, or writes
  a line that it cannot read.
- One gap remains. When another process interrupts `strace` just before your function
  returns, the last connections can be missing without an error.

It needs `strace`, and the right to trace your test. A container may refuse that. On a
machine, read `/proc/sys/kernel/yama/ptrace_scope`:

| Value | Does it work? |
|---|---|
| 0 or 1 | Yes |
| 2 | Only when the test runs as root |
| 3 | No |
