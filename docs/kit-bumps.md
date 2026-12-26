# How a kit release is offered to the blocks

This page is for a maintainer of block-kit, or of another kit that uses the same
workflow. It explains the pull request that a new kit release opens in each block, here
called a bump: when it opens, what it changes, and what to do when a run fails.

The drawing shows that the job reads all repositories with one token, and writes with a
second token that reaches only the ones that need a bump. It was read from
`.github/workflows/open-kit-bumps.yml` and `scripts/open-kit-bumps.sh`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant R as Release job
    participant J as Bump job
    participant G as GitHub
    participant B as Block repository
    R->>J: the module and its new tag
    J->>G: ask for a read-only token
    G-->>J: a token for every repository of the App
    J->>B: read go.mod
    B-->>J: the kit version it requires
    opt at least one requires an older kit
        J->>G: ask for a write token
        G-->>J: a token for those repositories alone
        J->>B: are a check and auto-merge switched on?
        alt no
            J->>J: name it as refused
        else yes
            J->>B: open the bump and arm auto-merge
            J->>B: close bumps for older releases
        end
    end
```

## Which repositories get one

The kit bump App is a GitHub App, and the repositories it is installed on are the only
list there is. An owner adds a block by installing the App on it, and removes a block by
removing the App. Nothing in the kit names a repository.

| The repository | What happens |
|---|---|
| Requires an older kit in the `go.mod` at its root | It gets a bump. A version made from a commit counts as older than the release after it |
| Does not require the kit there, or already has this release or a newer one | Nothing |
| Requires the kit only in a subfolder's `go.mod` | Nothing. That module keeps its version |
| Is archived | It is named as skipped |
| Has no required check on its default branch, or has auto-merge off | It is named as refused. Without a check, an untested change would merge |

## What a bump changes

It is one commit on the branch `kit-bump/block-kit-<tag>`:

- the kit's version in `go.mod`, through `go get` and `go mod tidy`;
- the tag of each call to a workflow of the kit, and each `kit-ref`, that names the old
  release;
- each action of the kit that is called by commit, when the comment behind it names the
  old release. Both the commit and the comment move:

  ```yaml
  uses: mitstack-eu/block-kit/scripts/check-actions/open-check@0123456789abcdef0123456789abcdef01234567 # v0.103.0
  ```

- in a block, `spec.version` goes up by one patch, `releaseClass` becomes
  `correctness-fix`, and the release note names the kit release.

A call that names another release than the one in `go.mod` stays as it is, and so does an
action of another repository. The job runs none of the block's own code.

## The App's tokens

The job is skipped while the variable `MITSTACK_KIT_BUMP_APP_ID` is empty. The App's
private key is the secret `MITSTACK_KIT_BUMP_APP_PRIVATE_KEY` in the environment
`kit-bump`, which an owner must restrict to `main`. Only the two steps that ask for a
token can read it.

| Token | Reaches | May do |
|---|---|---|
| First | Every repository of the App | Read contents and metadata |
| Second | Only the repositories that need a bump | Write contents, pull requests and workflows |

Modules are always fetched with the first token. When no bump is needed, the second
token is never made.

The workflow scanner zizmor reports the first token, because it reaches every
repository. `security/exceptions.yaml` accepts that for the whole file. So a test in
`scripts/open_kit_bumps_workflow_test.go` fails when the file asks for a second token
that reaches every repository, or gives this one more rights. Keep that test.

## Reading a run

The kit is public, so its logs are too. The run hides the names of the repositories, and
its own lines give only their numbers:

```text
refused: repository 4102: auto-merge is switched off, so a bump would wait for a person
opened: repository 4103, pull request #12
```

A member of the organisation finds the name with
`gh api repositories/4102 --jq .full_name`.

| What you see | What to do |
|---|---|
| `failed: repository <number>` | The run went on with the others and then failed. Fix what the line names and run the failed `bump` job again. It finds a bump that is already open, and finishes it |
| The new tag's commit could not be read | Nothing was pushed to that repository. Run the job again, or wait for the next release |
| `the installation reaches no repository` | The App is installed nowhere. Install it again |
| `refused` or `skipped` | The run stays green. For a refused one, require a check or switch auto-merge on |

## Testing the script

```sh
bash scripts/open-kit-bumps_test.sh
```

The first `go` on your `PATH` must be the Go toolchain itself, at the version in
`ci.yml`. The gccgo package of a Linux distribution reports an older version, and the
test then fails before its first case.

## Using it for another kit

Another kit's release job can call `open-kit-bumps.yml` with its own `module` and
`version`, and with `kit-ref`, the block-kit release to read the script from. Name
nested modules that carry the same version in `siblings`, separated by spaces.
