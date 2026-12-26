# Publishing a block

This page is for a block author whose CI calls `publish-block.yml`, as
[Where CI runs it](block-checks.md#where-ci-runs-it) shows. It covers how a push
to your default branch becomes a release, and what to do when a step fails.
[The README](../README.md#what-a-block-and-its-operator-are) explains what a
block and its operator are.

The picture shows one release of a block written in Go, read from
`publish-block.yml`, `ci-go.yml` and `verify/blockprov`. Harbor and the last
step take part only when you name them in the inputs.

```mermaid
%%{init: {"themeVariables": {"fontSize": "14px"}}}%%
sequenceDiagram
    participant G as Your repository
    participant T as Go template
    participant P as publish job
    participant E as Amazon ECR
    participant H as Harbor
    participant M as mitstack
    G->>T: push to the default branch
    T->>E: push the image, tagged with the commit
    T->>E: sign the image
    T->>P: every check passed
    P->>E: is this version already there?
    E-->>P: yes or no
    P->>G: does the release tag name another commit?
    G-->>P: no, or the job fails
    P->>H: log in
    P->>E: add the version tag to the signed image
    P->>H: copy the image
    H-->>P: its digest, which must match
    P->>E: push the signed release record
    P->>G: create the release tag
    P->>G: start your publisher, if you have one
    P->>M: post the record
    M-->>P: stored, or refused with the reason
```

## Before the first release

A mitstack maintainer creates two things for you: an image repository in Amazon's
registry (ECR) and a role that may push to it. The maintainer then sets the
variable `AWS_BLOCK_PUBLISH_ROLE_ARN` on your repository. You pass the image
repository's name as `ecr-repository`.

Leave `ecr-repository` out when mitstack holds no image repository for your
block, as for one that the console or the MCP server created in your own GitHub
organisation. Every check still runs, and the run's summary says:

```text
No image registry was named in the ecr-repository input, so nothing was published.
```

## What each push does

Every push to your default branch that passes all checks leaves a signed image
tagged with its commit. It becomes a release only when `spec.version` is new:

- The image gets the tag `v` plus the version, such as `v1.2.0`, and your
  repository gets the same tag at that commit.
- A release record is pushed beside the image. It names your repository, commit
  and CI run, and is signed with the run's own GitHub identity.

A release tag never moves. The job fails before it gives the image a version tag
when the release tag already names another commit, and tells you to raise
`spec.version`. A later push that keeps the version, such as a change to a
README, adds no version tag and no release tag.

No job that can sign a release ever builds, tests or runs your code. A test of
yours that asks GitHub for an identity token therefore gets none.

## When a run fails halfway

| What happened | What to do |
|---|---|
| The image was pushed and the record was not | Re-run only the failed jobs, within one day. After that, raise `spec.version` and release again |
| You re-ran every job instead | The job refuses to sign a record for the new image, because the published one is another build. Re-run only the failed jobs of the run that pushed the image, or release a new version |

GitHub keeps the files that one job hands to the next for one day, which is
where the limit comes from.

## Showing releases in public

A block with a private source repository can show its releases in a second,
public repository that holds one commit for each release. You write the workflow
that copies them, the publisher. GitHub starts no workflow for the release tag,
because the run's own token pushed it, so the `publish` job starts your
publisher itself.

Name the file `.github/workflows/release-publisher.yml`, or pass another name as
`publisher-workflow`. Give it a `workflow_dispatch` trigger with an input `tag`,
which receives the release tag. Without that file the step is skipped. A rerun
of the `publish` job can start the publisher again at the same tag.

## Adding a Harbor registry

A block can publish each version to a Harbor registry beside ECR. First, whoever
runs the registry must admit your repository and tell you the Harbor project it
may push to. Until then every run fails at the login. Then pass these three
inputs together, with `ecr-repository`. A run that has only some of them
publishes no version.

| Input | Where its value comes from | Example |
|---|---|---|
| `harbor-registry` | The output `registryHost` of the registry's subscription | `registry.example.com` |
| `harbor-repository` | The Harbor project, a slash and the image's name | `shop/billing-db` |
| `harbor-login-address` | The output `loginAddress` of that subscription, the address of its OpenBao secret store | `https://openbao.example.com` |

GitHub stores no registry key. The job
[logs in with the run's own identity](registry-login.md) and logs out at the
end, also after a failure or a cancelled run. Both registries hold a version
under one digest, and the job fails when Harbor reports another. A version you
released before you added Harbor is copied by the next push that still carries
it.

| What went wrong | What to do |
|---|---|
| `refused the login of role github-<id>`: the registry does not admit your repository, and neither registry got the version | Ask whoever runs the registry to admit it, then re-run the failed jobs |
| The version did not reach ECR, so nothing was copied | Fix what the step names, then re-run the failed jobs |
| The copy failed, was cancelled or took over ten minutes. ECR holds the version, and a new version has no record or release tag yet | Re-run only the failed jobs, which copy it from ECR |
| The login ended before the copy did. It must last through the push to ECR and the copy, and whoever runs the registry sets its length | Re-run only the failed jobs, which log in again and only copy. If the copy alone takes too long, make the image smaller and release a new version |
| `harbor-repository` names a project you may not push to | Correct it on `main`. That push also copies a version you had already released. For a version with no record yet, release a new one |
| Harbor's tag already names another digest | Release a new version, since the tag is not moved |
| Only the logout failed | Nothing. The release is complete, and the login ends by itself |

A rerun works for one day. After that, the next push to `main` with the same
version does the work, if ECR does not hold the version yet or you had already
released it. A version that ECR holds without a record needs a new version.

## Sending the record to the platform

Set `record-api-url: https://api.mitstack.dev` in your call, and the job then
posts the release record to `POST /v1/block-releases`. It needs no token,
because the platform trusts the record's signature and nothing else. The input
is empty by default, and nothing is posted without it or without
`ecr-repository`.

The step tries once, so that a retry never hides a refusal. Its answer is in the
log and in the run's summary:

| The platform's answer | The job | What the line says |
|---|---|---|
| `201`, `"action":"stored"` | Passes | `stored the release record of billing-db 1.2.0` |
| `200`, `"action":"already-stored"` | Passes | `already holds the release record` and `stored nothing new` |
| Any other status | Fails | The status and the platform's reason, which opens with the check that refused, such as `binding: no binding under blocks/public names the block "billing-db"` |
| None within a minute | Fails | `gave no answer, so the release record is not known to be stored`, and the cause |

A block that has reached its daily limit of releases reads
`the block's daily release cap is reached`.

A failed post leaves the image, the record and the release tag in place. Fix
what the line names and re-run the failed jobs. After one day, re-run every job
of that same run. A later push that keeps the version posts nothing, because the
record belongs to the earlier run. To post that record, re-run the run that
built the image.
