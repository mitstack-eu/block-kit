# Reporting a check on an app's commit

This page is for a block author whose workflow checks an app's pull request but
runs in another repository than the app's. GitHub gives such a job no access to
the app's repository. Three actions in block-kit solve that, with no stored
secret.

A block first
[offers the check to the app's CI pipeline](github.md#offering-a-check-to-an-apps-ci-pipeline).
The picture shows what the job then does, read from the scripts in
`scripts/check-actions`. The dispatcher is the part of the platform that starts
the pipeline.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant J as Your workflow's job
    participant G as GitHub
    participant D as Dispatcher
    D->>G: start the app's pipeline
    G->>J: run your workflow with the repository and commit
    J->>G: repository-token asks who am I
    G-->>J: identity token
    J->>D: send the identity token
    D-->>J: token to the app's repository, or 403
    J->>G: open-check on the commit
    G-->>J: the check's id
    J->>G: read the app's code
    J->>G: close-check with the result
```

## Before you start

- Set `NeedsAppRepo` in the check your block offers. Without it, your workflow
  is not told the app's repository and commit.
- End the check's `Uses` in `@main`. The dispatcher answers 403 to a workflow
  offered at a tag, a commit or another branch.
- Expect 403 while the app's subscription to your block is being added or
  updated. Run the job again once it is active.
- Keep the job under an hour. The token then stops working, and the check can no
  longer be closed.

## The workflow

This one fails a pull request while a file of the app holds the word FIXME. The
pipeline passes `repo` and `headSha` as JSON strings.

```yaml
on:
  workflow_call:
    inputs:
      repo: { type: string, required: true }
      headSha: { type: string, required: true }
      prTitle: { type: string }
      baseRef: { type: string }
jobs:
  lint:
    runs-on: ubuntu-24.04
    permissions:
      id-token: write
    steps:
      - id: access
        uses: mitstack-eu/block-kit/scripts/check-actions/repository-token@v1.2.3
        with:
          repository: ${{ fromJSON(inputs.repo) }}
          dispatcher: ${{ vars.DISPATCHER }}
          audience: the-audience-you-were-told
          when-refused: Run this job again once the block that offers this check is active
      - id: check
        uses: mitstack-eu/block-kit/scripts/check-actions/open-check@v1.2.3
        with:
          token: ${{ steps.access.outputs.token }}
          repository: ${{ fromJSON(inputs.repo) }}
          commit: ${{ fromJSON(inputs.headSha) }}
          name: lint
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          repository: ${{ fromJSON(inputs.repo) }}
          ref: ${{ fromJSON(inputs.headSha) }}
          token: ${{ steps.access.outputs.token }}
          persist-credentials: false
      - run: |
          git grep -n FIXME HEAD > "$RUNNER_TEMP/lint.txt" && exit 1
          [ $? = 1 ] # git grep ends 1 when it finds nothing, and higher when it fails
      - if: always() && steps.check.outputs.id != ''
        uses: mitstack-eu/block-kit/scripts/check-actions/close-check@v1.2.3
        with:
          token: ${{ steps.access.outputs.token }}
          repository: ${{ fromJSON(inputs.repo) }}
          check: ${{ steps.check.outputs.id }}
          conclusion: ${{ job.status }}
          title: Lint
          report: ${{ runner.temp }}/lint.txt
```

When you adapt it:

1. Replace `v1.2.3` with a
   [block-kit release](https://github.com/mitstack-eu/block-kit/tags).
2. Ask whoever runs the dispatcher for its audience and for the name of the
   variable that holds its address. GitHub reads that variable from the
   repository whose pipeline calls your workflow, not from yours.
3. Keep `id-token: write`, without which GitHub gives no identity token. The
   calling job needs it too, and the block that writes the app's pipeline grants
   it.
4. Never run the app's code. A program from a pull request could ask for the
   same token as the job.
5. Read the commit, as `git grep` with `HEAD` does, and not the checked-out
   files. A pull request can hold a symbolic link to a file of the runner, and
   following it could copy a secret into the report.
6. Write the report outside the app's checkout, where such a link could point
   its path at another file.
7. Keep `always()` on the last step. Without it, a failed or cancelled run
   leaves the check open on the pull request.

## Inputs

Every input is required.

| Action | Input | What to pass |
|---|---|---|
| All three | `repository` | The app's repository, as `owner/name` |
| `repository-token` | `dispatcher` | The dispatcher's `https://` address with its path, such as `https://dispatch.example.com/ci`. The action adds `/repo-token` |
| `repository-token` | `audience` | The service name the dispatcher expects in the identity token |
| `repository-token` | `when-refused` | What the log should tell a reader to do after a 403 |
| `open-check`, `close-check` | `token` | The output `token` of `repository-token` |
| `open-check` | `commit` | The pull request's newest commit, all 40 characters |
| `open-check` | `name` | The check's name on the pull request |
| `close-check` | `check` | The output `id` of `open-check`, a number |
| `close-check` | `conclusion` | `${{ job.status }}`, which is `success`, `failure` or `cancelled` |
| `close-check` | `title` | The title above the summary |
| `close-check` | `report` | The file with the summary, in Markdown. Only its first 60,000 characters are sent |

When the report is empty, missing or unreadable, the summary is one line with
the result and a pointer to the log.

An action fails its step when a call is refused or gets no answer, and names the
service and its status. It fails before any call when `audience` is empty or
another value has the wrong form. Both tokens are masked in the log, and neither
is put on a command line or left on the disk.
