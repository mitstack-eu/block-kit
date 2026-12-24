# Reporting a check on an app's commit

This page is for a block author whose workflow checks an app's pull request from
another repository than the app's. It covers the three GitHub actions that
block-kit, this repository, holds for that: one gets a token to the app's
repository, one opens a check on the commit, and one closes it with the result.

A block is a building block that people add to their app on the platform. The
app's subscription to a block is the record that it was added.

## Why a workflow needs them

A block can offer a check to an app's CI pipeline, as [Offering a check to an
app's CI pipeline](helpers.md#offering-a-check-to-an-apps-ci-pipeline) explains.
The pipeline may run in a repository of its own, and GitHub gives a job a token
to the repository it runs in and to no other. So the job can neither read the
app's private code nor show its result on the app's pull request.

The platform's CI dispatcher, the service that starts such a pipeline, hands out
a token to the app's repository. With it the job can read the code and report a
check. The job proves who it is with GitHub's identity token, so nobody stores a
secret for it. The token stops working after an hour at most, so a job that runs
longer cannot close its check.

Your block asks for the app's repository and commit by setting `NeedsAppRepo` in
the check it offers. Without it, the pipeline passes neither to your workflow.

The dispatcher gives a token only to a workflow that a block offers the app, and
only while the app's subscription to that block is active. While the block is
being added or updated, the dispatcher answers 403, and the job can run again
once that is done.

The `Uses` of the check your block offers has to end in `@main`. The dispatcher
answers 403 every time to a workflow offered at a tag, a commit or another
branch.

## The three actions

| Action | What it does | What it answers |
|---|---|---|
| `repository-token` | Asks GitHub for the job's identity token, and hands it to the dispatcher for a token to one repository | `token` |
| `open-check` | Opens a check on a commit, which GitHub shows as running | `id`, the check's id |
| `close-check` | Closes that check with a result, a title and a summary | Nothing |

Every input is required.

| Action | Input | What to pass |
|---|---|---|
| All three | `repository` | The app's repository, as `owner/name` |
| `repository-token` | `dispatcher` | The dispatcher's base address with its path, such as `https://dispatch.example.com/ci`. The action adds `/repo-token` and posts there |
| `repository-token` | `audience` | The name the dispatcher expects in the identity token as the service it is meant for. Whoever runs the dispatcher tells you both |
| `repository-token` | `when-refused` | A sentence for the reader of the log on what to do when the dispatcher answers 403, its answer to a job that may not have the token now |
| `open-check`, `close-check` | `token` | The first action's output |
| `open-check` | `commit` | The pull request's newest commit, by its 40 characters |
| `open-check` | `name` | The check's name, as the pull request lists it |
| `close-check` | `check` | The second action's output |
| `close-check` | `conclusion` | `${{ job.status }}`, which is `success`, `failure` or `cancelled` |
| `close-check` | `title` | The title above the summary |
| `close-check` | `report` | The file that holds the summary, which GitHub shows as Markdown. The action sends its first 60,000 characters, since GitHub takes 65,535 at most |

When the report is empty, missing or unreadable, the summary is one line that
gives the job's result and points at its log. Keep the report outside the app's
checkout, since a symbolic link there could point its path at another file.

An action whose call is refused or gets no answer fails its step, with an error
that names the service and its status. It also fails, before it calls anyone,
when `audience` is empty, or when `repository`, `dispatcher`, `commit` or `check`
has another form than the table gives. The id in `check` is a number. The
dispatcher's address has to start with `https://`, since the identity token
travels to it.

The first action masks both tokens before it uses them, so the runner replaces
each with `***` in the log. No token sits on a command line, and none stays on
the disk.

## Calling them from a workflow

This workflow fails a pull request while a file of the app holds the word FIXME.
The pipeline that calls it passes `repo` and `headSha` as JSON strings, which
`fromJSON` decodes, and `prTitle` and `baseRef`, which it does not use.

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

- **The release.** `v1.2.3` stands for a block-kit release, listed at
  https://github.com/mitstack-eu/block-kit/tags.
- **The dispatcher.** Ask whoever runs it for its audience, and write that in
  place of `the-audience-you-were-told`. Ask also which variable holds its
  address, and write that name in place of `DISPATCHER`. GitHub reads `vars` from
  the repository whose pipeline calls your workflow, so a variable you set in
  your own repository is not found.
- **The permission.** Without `id-token: write` GitHub offers the job no identity
  token. The job that calls your workflow has to grant it too, which the block
  that writes the app's pipeline takes care of.
- **The app's code.** Read it, and do not run it. A program from a pull request
  could ask for the same token as the job.
- **Links in the app's code.** `git grep` with `HEAD` reads the commit and not
  the files that were checked out. A pull request can hold a symbolic link to a
  file of the runner, and a tool that follows it could copy a secret into the
  report.
- **The last step.** It carries `always()`, so the runner closes the check after
  a failed or cancelled run too. Without it, the check stays open on the pull
  request. The second half of the condition skips the step when no check was
  opened.

## Where the code is

All of it is in `scripts/check-actions`. Each action has a folder of its name
with its `action.yml`, which runs the script beside that folder:
`repository-token.sh`, `open-check.sh` or `close-check.sh`. They share `lib.sh`,
and `actions_test.go` runs each action's own command against a stand-in for
`curl`.
