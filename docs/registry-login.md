# Logging a run in to a registry

This page is for an engineer whose GitHub Actions workflow pushes images to a
registry that logs a run in by the `openbao-jwt` method, such as a Harbor
registry whose logins an OpenBao secret store hands out. It covers the kit's
`registry-login` action, what your job must grant it, and how the login ends
with the run.

## Why the login lives in the kit

A run that pushes needs a registry login, and a login kept as a repository
secret outlives every run that uses it. The `openbao-jwt` method keeps no
secret anywhere: the run proves who it is with GitHub's identity token, and
OpenBao hands it a registry login that lasts only until the run revokes it.
The steps are easy to get subtly wrong, and a copy that forgets the revoke
leaves a login alive. So the kit holds them once, and every workflow calls the
same action.

## How it works

The action runs in two steps of your job, `login` before the push and `logout`
after it.

1. `login` asks GitHub for an identity token whose audience, the name of the
   service the token is meant for, is the registry's login address.
2. It logs in at OpenBao's `auth/jwt/login` with that token and the role
   `github-<repository id>`, where the number is your repository's numeric id.
   OpenBao answers a token of its own.
3. With that token it reads `harbor/creds/<role>`, and OpenBao creates a robot
   account in the registry, a login that belongs to no person, leased to the
   token.
4. It hands the robot's secret to `docker login --password-stdin`, so the
   secret never sits on a command line.
5. Your job pushes.
6. `logout` logs Docker out and revokes OpenBao's token at
   `auth/token/revoke-self`. Revoking the token ends the robot's lease, and
   OpenBao then deletes the robot from the registry.

The action masks GitHub's identity token, OpenBao's token and the robot's
secret before it uses any of them, so the runner replaces each with `***` in
the log. Between the two steps OpenBao's token waits in a file under the
runner's temporary directory, readable only by the job's user, which the
runner removes when the job ends.

## What the action reads from the registry

Each input but the last comes from an output of the registry your workflow
pushes to, so the kit names no host of its own.

| Input | The registry output it takes | Example |
|---|---|---|
| `mode` | None, it is `login` or `logout` | `login` |
| `method` | `loginMethod` | `openbao-jwt` |
| `login-address` | `loginAddress`, OpenBao's address, `https://host` or `https://host:port` | `https://openbao.example.com` |
| `registry` | `registryHost`, the host Docker pushes to | `registry.example.com` |
| `timeout-seconds` | None, optional, from 1 to 300 | `30` |

`timeout-seconds` bounds each call to GitHub or OpenBao, so an OpenBao that
does not answer fails the step at the bound and names the login address.

## Calling it from a workflow

Your job needs `id-token: write`, since without it GitHub offers the job no
identity token. Pin the action by the full commit SHA of a kit release. In the
example, `steps.registry` stands for the step of your job that reads the
registry's outputs.

```yaml
jobs:
  push:
    runs-on: ubuntu-24.04
    permissions:
      contents: read
      id-token: write
    steps:
      - uses: mitstack-eu/block-kit/scripts/registry-login@<full commit sha of a release>
        with:
          mode: login
          method: ${{ steps.registry.outputs.loginMethod }}
          login-address: ${{ steps.registry.outputs.loginAddress }}
          registry: ${{ steps.registry.outputs.registryHost }}
      - run: docker push "$IMAGE"
      - if: always()
        uses: mitstack-eu/block-kit/scripts/registry-login@<full commit sha of a release>
        with:
          mode: logout
          method: ${{ steps.registry.outputs.loginMethod }}
          login-address: ${{ steps.registry.outputs.loginAddress }}
          registry: ${{ steps.registry.outputs.registryHost }}
```

The `logout` step carries `if: always()`. The runner then runs it after a
failed push and after a cancelled run too. A step guarded by `!cancelled()`
would skip a cancelled run, and its login would live until its lease ends.

## What OpenBao must hold

The action asks OpenBao for nothing but the three calls above, so whoever runs
the OpenBao sets up the rest for each repository that pushes.

| Item | What it holds |
|---|---|
| A `jwt` login trusting GitHub's issuer | `https://token.actions.githubusercontent.com` as the issuer and its discovery address |
| The role `github-<repository id>` | The bound audience equal to the login address, the claims `repository_id` and `ref`, and a policy that reads `harbor/creds/github-<repository id>` |
| The Harbor secrets engine's role of the same name | The Harbor project the robot may push to, and a lease of a few minutes |

A repository whose id the role does not bind is refused at the login, and the
step fails naming the role and OpenBao's answer, with no Docker login made.

## When the step fails

| The step says | What happened |
|---|---|
| `the input login-address is empty` | The workflow passed no `loginAddress`. The same holds for `registry` |
| `GitHub offers this job no identity token` | The job lacks `permissions: id-token: write` |
| `OpenBao at <address> refused the login of role github-<id>` | OpenBao binds no role to this repository, or not on this branch |
| `OpenBao at <address> did not answer` | OpenBao was unreachable within `timeout-seconds` |
| `OpenBao at <address> refused the read of harbor/creds/github-<id>` | The role's policy does not reach its credentials. The token stays recorded, and `logout` still revokes it |
| `OpenBao at <address> refused the revoke` | The revoke failed, so the login lasts until its lease ends, and the step fails to show it |

## The code

The action is `scripts/registry-login/action.yml`, a composite action that
passes each input to `scripts/registry-login/registry-login.sh` through the
environment. The script checks each input against a fixed shape, then runs
`login` or `logout`. `scripts/registry_login_test.go` runs the script against a
fake OpenBao and GitHub token service over TLS, with Docker stubbed.
