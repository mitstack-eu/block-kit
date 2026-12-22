# Logging a run in to a registry

This page is for an engineer whose GitHub Actions workflow pushes images to a
registry that logs a run in by the `openbao-jwt` method, such as a Harbor
registry whose logins an OpenBao secret store hands out. It covers block-kit's
`registry-login` action, what your job must grant it, and how the login ends
with the run. block-kit is this repository, and each of its releases is a git
tag, such as `v1.2.3`, that the repository's tags list shows.

## Why the login lives in block-kit

A run that pushes needs a registry login, and a login kept as a repository
secret outlives every run that uses it. The `openbao-jwt` method keeps no
secret anywhere: the run proves who it is with GitHub's identity token, and
OpenBao hands it a registry login that lasts only until the run revokes it.
The steps are easy to get subtly wrong, and a copy that forgets the revoke
leaves a login alive. So block-kit holds them once, in one script. Your
workflow runs that script through this action, and `publish-block.yml` runs it
directly.

A block that publishes through `publish-block.yml` calls no action itself. It
names its registry in that workflow's inputs, as [Publishing to a Harbor
registry too](block-checks.md#publishing-to-a-harbor-registry-too) explains.

## How it works

The action runs in two steps of your job, `login` before the push and `logout`
after it. Two OpenBao words recur below. A role is a named set of rules for
who may log in and what the login may read. A lease is the time OpenBao lets a
login or a credential live before it ends it.

1. `login` asks GitHub for an identity token whose audience, the name of the
   service the token is meant for, is OpenBao's address.
2. It logs in at OpenBao's `auth/jwt/login` with that token and the role
   `github-<repository id>`, where the number is your repository's numeric id.
   The runner sets it as `GITHUB_REPOSITORY_ID`, and
   `gh api repos/<owner>/<repository> --jq .id` prints it. OpenBao answers a
   token of its own.
3. With that token it reads `harbor/creds/github-<repository id>`, the Harbor
   credentials of the same role. OpenBao creates a robot account in the
   registry, a login that belongs to no person, and leases it to the token.
4. It hands the robot's secret to `docker login --password-stdin`, so the
   secret never sits on a command line.
5. Your job pushes.
6. `logout` logs Docker out and revokes OpenBao's token at
   `auth/token/revoke-self`. Revoking the token ends the robot's lease, and
   OpenBao then deletes the robot from the registry.

When `login` fails after OpenBao has issued its token, at the read or at
Docker's login, it revokes that token itself before the step fails. If OpenBao
refuses that revoke too, the token stays recorded, and the `logout` step
revokes it.

The action masks GitHub's identity token, OpenBao's token and the robot's
secret before it uses any of them, so the runner replaces each with `***` in
the log. Between the two steps OpenBao's token waits in a file under the
runner's temporary directory, readable only by the job's user, which the
runner removes when the job ends.

## What the action reads from the registry

`method`, `login-address` and `registry` come from the outputs of the registry
your workflow pushes to, so block-kit names no host of its own.

| Input | Where its value comes from | Example |
|---|---|---|
| `mode` | You, `login` or `logout` | `login` |
| `method` | The registry's `loginMethod` output | `openbao-jwt` |
| `login-address` | The registry's `loginAddress` output, OpenBao's address, `https://host` or `https://host:port` | `https://openbao.example.com` |
| `registry` | The registry's `registryHost` output, the host Docker pushes to | `registry.example.com` |
| `timeout-seconds` | You, optionally, from 1 to 300, with 30 when left out | `30` |

`timeout-seconds` bounds each call to GitHub or OpenBao, so an OpenBao that
does not answer fails the step at the bound and names the login address.

## Calling it from a workflow

Your job needs `id-token: write`, since without it GitHub offers the job no
identity token. Pin the action at a block-kit release tag, listed at
https://github.com/mitstack-eu/block-kit/tags. The CI template's zizmor scan,
which checks every `uses:` line, accepts a tag for block-kit alone, because
no one can move or delete one. Below, `v1.2.3` stands for that tag.

The three registry values come from whoever runs the registry, which publishes
them for the workflows that push to it. The example reads them from an earlier
step with the id `registry`, which can be as plain as one that writes them to
its outputs:

```yaml
      - id: registry
        run: |
          echo "loginMethod=openbao-jwt" >> "$GITHUB_OUTPUT"
          echo "loginAddress=https://openbao.example.com" >> "$GITHUB_OUTPUT"
          echo "registryHost=registry.example.com" >> "$GITHUB_OUTPUT"
```

The job that pushes then runs these steps.

```yaml
jobs:
  push:
    runs-on: ubuntu-24.04
    permissions:
      contents: read
      id-token: write
    steps:
      - uses: mitstack-eu/block-kit/scripts/registry-login@v1.2.3
        with:
          mode: login
          method: ${{ steps.registry.outputs.loginMethod }}
          login-address: ${{ steps.registry.outputs.loginAddress }}
          registry: ${{ steps.registry.outputs.registryHost }}
      - run: docker push "$IMAGE"
      - if: always()
        uses: mitstack-eu/block-kit/scripts/registry-login@v1.2.3
        with:
          mode: logout
          method: ${{ steps.registry.outputs.loginMethod }}
          login-address: ${{ steps.registry.outputs.loginAddress }}
          registry: ${{ steps.registry.outputs.registryHost }}
```

The `logout` step carries `if: always()`. The runner then runs it after a
failed push and after a cancelled run too. A step guarded by `!cancelled()`
would skip a cancelled run, and its login would live until its lease ends.

One job logs in to a registry once. A second `login` to the same registry
before a `logout` fails, since its token would replace the first one's before
anything revoked it.

## What OpenBao must hold

The action asks OpenBao for nothing but the calls above, so whoever runs the
OpenBao sets up the rest for each repository that pushes.

| Item | What it holds |
|---|---|
| A `jwt` login trusting GitHub's issuer | `https://token.actions.githubusercontent.com` as both the issuer and the discovery address |
| The role `github-<repository id>` | The bound audience equal to the login address, the claims it binds, such as `repository_id`, `ref` set to `refs/heads/main` and `event_name` set to `push`, a token lease of a few minutes, and a policy that reads `harbor/creds/github-<repository id>` |
| The Harbor secrets engine's role of the same name | The Harbor project the robot may push to, and a lease of a few minutes |

A run whose claims the role does not bind is refused at the login, and the
step fails naming the role and OpenBao's answer, with no Docker login made.

## When the step fails

| The step says | What happened |
|---|---|
| `the input login-address is empty` | The workflow passed no `loginAddress`. The same holds for `registry` |
| `the method '<method>' is not one this action runs` | The registry logs runs in by another method, which this action does not run |
| `GitHub offers this job no identity token` | The job lacks `permissions: id-token: write` |
| `OpenBao at <address> refused the login of role github-<id>` | The role binds no claim this run carries: another repository, another branch, or another event than the role names |
| `OpenBao at <address> did not answer` | OpenBao was unreachable within `timeout-seconds` |
| `OpenBao at <address> refused the read of harbor/creds/github-<id>` | The role's policy does not reach its credentials. The step revokes the token it was issued before it fails |
| `the token stays recorded, so the logout step revokes it` | A failed login could not revoke its own token, so the `logout` step revokes it |
| `this run already holds an OpenBao token` | The job ran `login` twice for one registry. Run `logout` between them |
| `OpenBao at <address> refused the revoke` | The revoke failed, so the login lasts until its lease ends, and the step fails to show it |

A `logout` that finds OpenBao no longer knows the token, as after a job that
outlived the token's lease, says the login has already ended and succeeds.

## The code

The action is `scripts/registry-login/action.yml`, a composite action, which
is an action made of shell steps rather than a program of its own. It passes
each input to `scripts/registry-login/registry-login.sh` through the
environment. The script checks the form of each input, such as an `https`
address with no path, then runs `login` or `logout`.
`scripts/registry_login_test.go` runs the script against a fake OpenBao and
GitHub token service over TLS, with Docker stubbed.
