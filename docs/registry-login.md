# Logging a run in to a registry

This page is for an engineer whose GitHub Actions workflow pushes images to a registry
that uses the login method `openbao-jwt`. An example is a Harbor registry whose logins
come from OpenBao, a store for secrets. Your repository then keeps no password: each run
proves who it is, and gets a login that ends with the run.

A block that publishes through `publish-block.yml` needs none of this. It only
[names its registry](publishing.md#adding-a-harbor-registry).

The drawing shows that the last step ends the login, so a workflow without it leaves one
open. It was read from `scripts/registry-login/registry-login.sh`.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant J as Your job
    participant G as GitHub
    participant O as OpenBao
    participant R as Harbor registry
    J->>G: ask for an identity token
    G-->>J: a token that is meant for OpenBao
    J->>O: log in as github-<repository id>
    O-->>J: an OpenBao token, or refused
    J->>O: ask for registry credentials
    O->>R: create a robot account
    O-->>J: its name and secret
    J->>R: docker login, then your push
    J->>O: log out, also after a failure
    O->>R: delete the robot account
```

## Adding it to your workflow

Your job needs `id-token: write`. Replace `v1.2.3` with a
[kit release](https://github.com/mitstack-eu/block-kit/tags):

```yaml
jobs:
  push:
    runs-on: ubuntu-24.04
    permissions:
      contents: read
      id-token: write
    steps:
      - id: registry
        run: |
          echo "loginMethod=openbao-jwt" >> "$GITHUB_OUTPUT"
          echo "loginAddress=https://openbao.example.com" >> "$GITHUB_OUTPUT"
          echo "registryHost=registry.example.com" >> "$GITHUB_OUTPUT"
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

- **Keep `if: always()` on the logout step.** With `!cancelled()`, a cancelled run would
  skip it and leave the login open until it runs out.
- Log in to a registry once per job. A second login before a logout fails.
- A tag is enough to pin this action, because nobody can move or delete a tag of
  block-kit. The CI template's workflow scan accepts a tag for block-kit alone.

| Input | What it holds |
|---|---|
| `mode` | `login` or `logout` |
| `method` | The registry's output `loginMethod`, which must be `openbao-jwt` |
| `login-address` | Its output `loginAddress`: OpenBao's address, as `https://host` or `https://host:port` |
| `registry` | Its output `registryHost`: the host that Docker pushes to, without `https://` |
| `timeout-seconds` | How long each call to GitHub or OpenBao may take, from 1 to 300. Default 30 |

Whoever runs the registry gives you the three outputs. The action hides every token and
secret in the log, and never puts a secret on a command line. Between the two steps the
OpenBao token waits in a file that only the job's user can read.

## What the OpenBao side needs

Whoever runs OpenBao sets this up for each repository that pushes. `<id>` is the
repository's number, which `gh api repos/<owner>/<repository> --jq .id` prints.

| Item | What it holds |
|---|---|
| A `jwt` login that trusts GitHub | `https://token.actions.githubusercontent.com` as issuer and as discovery address |
| The login role `github-<id>` | The login address as audience. The claims a run must have, such as `repository_id`, `ref` `refs/heads/main` and `event_name` `push`. A token life of a few minutes, and a policy that may read `harbor/creds/github-<id>` |
| The role `github-<id>` of the Harbor secrets engine | The Harbor project the robot may push to, and a life of a few minutes |

## When a step fails

| The step says | What to do |
|---|---|
| `the input login-address is empty`, or the same for `registry` | Pass the registry's output. The step that sets it may have failed |
| `the method '<method>' is not one this action runs` | The registry uses another login method. Use that method's own tool |
| `GitHub offers this job no identity token` | Give the job `id-token: write` |
| `OpenBao at <address> refused the login of role github-<id>` | The role does not admit this repository, branch or event. Ask whoever runs OpenBao |
| `OpenBao at <address> did not answer` | OpenBao was not reachable in time. Run the job again, or raise `timeout-seconds`. A token that it issued meanwhile lives until it runs out |
| `OpenBao at <address> refused the read of harbor/creds/github-<id>` | The role's policy may not read its credentials. Ask whoever runs OpenBao |
| `this run already holds an OpenBao token` | The job logged in twice. Log out first |
| `the token stays recorded, so the logout step revokes it` | A failed login could not end its own token. The logout step tries again |
| `OpenBao at <address> refused the revoke` | The login stays open until it runs out, within minutes when set up as above |

A failed login normally ends its own token. A logout succeeds when the token has already
run out.
