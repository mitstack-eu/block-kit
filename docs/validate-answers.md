# What a validate can tell a builder

This page is for a block author whose block reads an app's repository or starts
an app. On a `validate`, such a block can say what it will do, what stops it and
which settings the app needs, before it writes anything.

An observer returns all of this in its `contract.Observation`. The handler reads
it on a `validate` alone and removes the request's secrets from the findings.

## What the block will do and what stops it

Return each message in `Observation.Findings` as a `contract.Finding`:

| `Kind` | `Text` says | `Fix` says |
|---|---|---|
| `contract.FindingPlan` | What the block will do | Nothing |
| `contract.FindingBlocker` | What stops it | What the builder changes |

A validate with a blocker answers 400, a refusal of class `blocker` that names
each blocker and its fix. The answer still carries every finding, as in this
part of [the whole answer](../examples/validate-answer.json):

```json
"findings": [
  {
    "kind": "plan",
    "text": "adds .github/workflows/build.yml, which builds the image from the Dockerfile at the repository root"
  },
  {
    "kind": "blocker",
    "text": "the Dockerfile names no port, so the host cannot route requests to the app",
    "fix": "add an EXPOSE line naming the port the app listens on"
  }
]
```

An answer with no findings has no `findings` key. In your tests,
`kittest.CheckResponse` fails an answer that carries a blocker and is no
refusal, since mitstack would read it as a pass.

## Which settings an app reads

Return them in `Observation.Settings`, a `contract.Settings`. `File` names the
file the block read in the app's repository, `Branch` and `Commit` say where,
and `Found` says whether the file was there. Each of its `Variables` has a
`Name` and one of five sources:

| `Source` | What fills the setting |
|---|---|
| `contract.SettingFromSecret`, `secret` | The app secret that `Secret` names. An app secret is a value the app's owner stores in mitstack under a lower-case name, such as `app-key` |
| `contract.SettingFromBlock`, `block` | A value from the block that `Block` names, such as a database's password |
| `contract.SettingFromRepository`, `repository` | The app's own repository, such as its config file |
| `contract.SettingRunWithout`, `run-without` | Nothing, and the app starts without it |
| `contract.SettingMissing`, `missing` | Nothing yet, though the app needs it. `Secret` names the app secret that would fill it, when one can |

- **A missing setting is reported, not refused.** Answer `missing` too when the
  block cannot tell which source applies.
- **A setting carries names and never a value.** `Names` in `helpers/dotenv`
  reads the names from a file of `NAME=value` lines and leaves the values
  behind.
- **The handler answers 500** for a source outside the five, and for a name
  equal to one of the request's secret values. It does not print that value.
- **An answer with no settings** has no `settings` key.

[`examples/validate-settings-answer.json`](../examples/validate-settings-answer.json)
is a whole answer with all five sources.

## A check that needs a created app

A builder can run a dry run before the app exists, so the request has no
`appId`. A check that reads something only a created app has then returns
`handler.NeedsApp` with the reason:

```go
if ref.Desired.AppID == "" {
	return contract.Observation{}, handler.NeedsApp("its check reads the app's delivery record, which exists once the app is created")
}
```

The platform then reports the check as one it runs when the app is created. For
an app that exists, it reads the same answer as a refusal, so return it only for
a request with no `appId`.

A check that needs the app's name calls `handler.NeedsAppName(ref.Desired)`
first and returns its error when there is one. The platform sends the name in
the `appName` setting, `handler.ParamAppName`, and leaves it out only for a dry
run that names neither an app nor an app name.

Tests in `handler/declared_test.go` serve each of these answers through the
handler and compare the two example files byte for byte.
