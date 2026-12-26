# The comment check and the wait check

This page is for anyone whose pull request, in a block or in the kit, fails on a comment
or on a wait. It says what the two checks refuse, how to run them yourself, and how to
fix what they find.

## The comment check

`commentcheck` judges the Go and TypeScript files that a pull request adds, changes or
renames. It leaves out deleted files, generated Go files, and everything under `testdata`,
`node_modules` or `vendor`. It fails on:

| What it finds | What to do |
|---|---|
| An added comment with an issue key, which is `MIT-` or `MS-` and a number | Put the key in the commit's subject |
| An added comment that points at a line, such as `main.go:42` | Say in words what the code there does |
| A file with too many comment lines: more than 7% of its lines, or more than 6% in a test file | Remove comments that repeat the code. This counts for the whole file, also when it was too high before your change |

In a block's repository, run it at the kit release that your CI's `kit-ref` names, shown
here as `<tag>`:

```sh
go run github.com/mitstack-eu/block-kit/cmd/commentcheck@<tag> -base "$(git merge-base origin/main HEAD)" .
```

A file that you moved without `git mv` counts as new until you stage the move.

Two flags help when you clean up comments. `-same-code` together with `-base` proves that
a change touched only comments, and names each file whose code differs. `-report <path>`
prints the share of comment lines, and needs no `-base`.

## The wait check

A fixed sleep waits longer than needed, or gives up too early. So a wait here goes on
when the other side says that it is done, for example through a webhook or a report. The
drawing shows what to use when nothing tells you so.

```mermaid
flowchart TD
    start([Your code must wait<br/>for something])
    q1{Does the other side<br/>send a signal?}
    q2{Is it a call that<br/>mitstack made to<br/>your block?}
    q3{Does its client library<br/>have a waiter?}
    signal[Go on when the<br/>signal arrives]
    pending[Answer pending, so<br/>mitstack asks again]
    waiter[Call that waiter, such as<br/>WaitFor in hcloud-go]
    write[Write one waiter for it first,<br/>in the kit or in the platform]
    start --> q1
    q1 -- yes --> signal
    q1 -- no --> q2
    q2 -- yes --> pending
    q2 -- no --> q3
    q3 -- yes --> waiter
    q3 -- no --> write
```

[Work that outlasts one call](waits.md#work-that-outlasts-one-call) shows how to answer
pending. `checkpolls` fails on a line that a change adds in one of these forms:

| Language | Files | Refused |
|---|---|---|
| Go | `.go`, `.go.tmpl` | `time.Sleep(`, `time.Tick(` and `time.NewTicker(` |
| TypeScript and JavaScript | `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs` | `setInterval(` and `refetchInterval` |
| Shell | Every file except prose, such as `.md` and `.txt` | `sleep` with a number or a variable, where a command can stand |

It judges only added lines, so an older sleep passes until someone changes its line. It
skips a line that starts as a comment. A quoted text that begins with `sleep 10` counts
as a command, so word such a message differently.

```sh
go run github.com/mitstack-eu/block-kit/cmd/checkpolls@<tag> -base "$(git merge-base origin/main HEAD)"
```

A failure names the file and line:

```text
.github/workflows/ci.yml:8: adds a shell sleep: - run: sleep 10
```

### What it cannot see

A reviewer must look for a timer that is reset in a loop, a `time.After` in a `select`, a
cron schedule, and a new job on `runEvery`, the platform's own function for work at a
fixed interval. A file whose `.gitattributes` line names a `filter`, as Git LFS does, is
judged as the filter writes it, so look at that file too. A binary file is not judged.

### A file that comes from another project

A file copied or rendered from another project's release, such as a Helm chart's
manifests, keeps that project's waits. Mark it in the repository's `.gitattributes`:

```text
charts/cache.yaml linguist-vendored
```

The check then leaves it out, and says how many lines it would have failed:

```text
charts/cache.yaml: left out, since .gitattributes marks it vendored: 14 added lines sleep or poll
```

Use the mark only for a file that your CI proves equal to a fresh copy or render of its
release. The check cannot see that proof, so **the reviewer must**:

1. Read every "left out" line of the run.
2. Find the CI step that proves that very file, and name the step in the review.
3. Refuse the change when a file has no such step.

Do this also when the mark is not new. A pattern such as `charts/** linguist-vendored`
covers every file that a later change adds there, a hand-written script included.

A file that your own tools generate is judged like any other, because its waits are your
own. `linguist-generated` changes nothing.

## Where CI runs them

In a block's CI, `publish-block.yml` runs both on each pull request, in the job
`conformance`. For an OpenTofu-only block, `opentofu-conformance` runs the wait check
alone. Your workflow names the kit twice: the tag in `uses:` picks the workflow, and
`kit-ref` picks the version of the checks.
