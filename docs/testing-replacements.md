# Testing replacements and long work

This page is for a block author whose block keeps data, or whose work outlasts one
call. It shows the test that replaces the block's server and looks for lost data, and
the test that long work goes on where it stopped.
[Replacing a resource that holds data](replacements.md) explains the calls themselves.

## The replacement drill

Write `TestReplacementDrill` when your manifest gives a unit, one entry of
[the state your block keeps](manifest.md#the-state-a-block-keeps), a
`handover: snapshot`. The drill plays a replacement from start to end. The drawing shows
that it writes, destroys and reads the data itself, so your block cannot pass by saying
that all went well. It was read from `verify/kittest/replacement.go`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant T as The drill
    participant B as Your block
    participant D as The unit's data
    participant F as Your fake provider
    T->>B: subscribe
    T->>D: write three known values
    loop until a handover, 10 seconds at most
        T->>B: snapshot
        B->>D: copy it elsewhere
        B-->>T: handover, or not yet
    end
    T->>D: destroy everything, and check that it is gone
    T->>F: lose each resource that holds data
    T->>B: upgrade, to make them again
    T->>B: restore, with the handover
    B->>D: write the copy back
    loop until healthy, 10 seconds at most
        T->>B: validate
        B-->>T: present, healthy or not
    end
    T->>D: read the three values back
```

```go
func TestReplacementDrill(t *testing.T) {
	dir := t.TempDir()
	kittest.AssertReplacement(t, kittest.Replacement{
		Block: testBlock(t, dir), // the kittest.Block of TestDeclaredResources, keeping its data in dir
		Unit:  "app-data",        // a name under spec.continuity
		Data:  &volumeData{dir: dir},
	})
}
```

`Data` is your test's own hand on the live data, and must look at the same data as the
block. For a unit that is a directory:

```go
type volumeData struct{ dir string }

func (v *volumeData) Write(_ context.Context, data map[string]string) error {
	for name, value := range data {
		if err := os.WriteFile(filepath.Join(v.dir, name), []byte(value), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (v *volumeData) Read(context.Context) (map[string]string, error) {
	entries, err := os.ReadDir(v.dir)
	if err != nil {
		return nil, err
	}
	data := map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(v.dir, e.Name()))
		if err != nil {
			return nil, err
		}
		data[e.Name()] = string(raw)
	}
	return data, nil
}

// Replace destroys the data as a lost server would, and leaves an empty place.
func (v *volumeData) Replace(context.Context) error {
	if err := os.RemoveAll(v.dir); err != nil {
		return err
	}
	return os.Mkdir(v.dir, 0o700)
}
```

- The values are named `alpha`, `beta` and `gamma`, which are safe as file names.
- Every call from the snapshot on has `d.Replacing` set to `true`.
- A snapshot that is sent again carries the time of the first one, which your block
  reads as `d.VerbAt`.
- Call `AssertReplacement` once for each such unit. `blockverify` reads the line that
  each drill logs, and fails a block with a unit that no drill covered.
- A block that uses [the kit's snapshot hook](keep-data-safe.md) writes the same test.

| Message | What it means |
|---|---|
| `replacement lost datum "beta"` | The restore did not bring this value back |
| `replacement changed datum "beta"` | It came back with another content |
| `Data.Replace left datum …` | `Replace` did not destroy the data, so the test would prove nothing |
| `the snapshot of "app-data" still answered pending after 10s` | No handover came in time. Your block's last detail follows |
| `reads unhealthy after the restore` | A resource did not turn healthy within ten seconds. Its cause and detail follow |

## Work that goes on after a second subscribe

A block with [work that outlasts one call](waits.md#work-that-outlasts-one-call) gets a
second `subscribe` when that work is done. `kittest.AssertVerbSemantics` proves that the
second one goes on from what stands and redoes nothing. You pass a `kittest.VerbSeams`,
a set of functions that each drive your own handler. All are required except `Redrive`:

| Function | What it does | What must hold |
|---|---|---|
| `Subscribe func() (int, error)` | Subscribes, and counts the resources | A second call gives the same count |
| `Unsubscribe func() (int, error)` | Unsubscribes, and counts what is left | Zero |
| `UnsubscribeWhenAbsent func() error` | Unsubscribes when nothing exists | No error |
| `Upgrade func() (bool, error)` | Upgrades, and says whether what existed is still there | `true` |
| `ValidateWhileConverging func() (pending, isError bool)` | Validates a resource that is still coming up | Pending, and no error |
| `ValidateWhenDead func() (pending, isError bool)` | Validates a resource that will not recover | Not pending |
| `Redrive func() (RedriveRun, error)` | Runs the long work across its calls. Set it only when your block has such work | The next table |

| Field of `kittest.RedriveRun` | What it reports | Must be |
|---|---|---|
| `FirstPending` | The first `subscribe` answered pending | `true` |
| `Redrive` | The `validate` after the work was done answered `redrive` beside pending | `true` |
| `Settled` | The second `subscribe` answered without pending | `true` |
| `Changed` | How many resources of the first `subscribe` the second one changed | 0 |

### Checking only your manifest

Before your own code exists, you can check that the kit's handler serves every call for
the resources in your manifest:

```go
func TestManifestServesEachVerb(t *testing.T) {
	kittest.AssertVerbSemantics(t, kittest.VerbSeamsOverHandler(t, manifestYAML, &kittest.FakeResource{}))
}
```

The fake stands in for your block's code, so this says nothing about your code. It
leaves `Redrive` out.
