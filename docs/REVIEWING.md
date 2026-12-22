# Reviewing pull requests

This page describes how a pull request moves from opened to merged, and what
reviewers check. The rules are numbered so they can be referenced on a PR.
What a PR needs before it is opened is in
[CONTRIBUTING.md](../CONTRIBUTING.md#contributing-code).

## Review flow

AI-powered tools may support the review. They run automatically on PRs of
committers who opted in, and the PR steward can request them for PRs of
external contributors. Without an AI review, the PR goes directly to a
reviewer.

The flow depends on the author. External contributors are authors without
write access to the repository.

<a name="flow-roles"></a>

- [1.](#flow-roles) The flow has these roles:
  - Author: opens the PR and addresses findings and requested changes.
  - PR steward: a committer who moves the PR through the flow.
  - AI review: an AI agent that reviews the PR, e.g.
    [EclipseSourceAI](https://github.com/EclipseSourceAI). It follows the
    [review checklist](#review-checklist) and the reviewing guidance in
    [AGENTS.md](../AGENTS.md#reviewing-pull-requests).
  - Maintainer (human reviewer): a committer who reviews and approves the PR.

<a name="design-review"></a>

- [2.](#design-review) A PR can be opened early for a design review before
  the detailed implementation. Mark it as a draft and ask for the design
  review in a comment. Drafts get no automatic AI review.

<a name="fixups"></a>

- [3.](#fixups) Push changes made after opening the PR as new commits instead
  of rewriting the existing ones, so reviewers can re-review only the update.
  PRs are squash-merged, so the PR title becomes the commit subject and must
  follow [Conventional Commits](DEV.md#commits).

<a name="ai-review-findings"></a>

- [4.](#ai-review-findings) The author fixes or answers each AI finding. The
  AI review approves once all findings are fixed or answered, and reviewers
  settle answered findings in their review. The AI approval does not count
  for merging.

<a name="ai-review-rounds"></a>

- [5.](#ai-review-rounds) Without an AI approval after multiple rounds, the
  PR steward decides how to continue.

<a name="ai-review-approval"></a>

- [6.](#ai-review-approval) After the AI approval, the PR steward requests a
  human review. On committer PRs, the author may do that too.

<a name="ai-review-secondary"></a>

- [7.](#ai-review-secondary) After fixes for requested changes, the reviewer
  or the PR steward may request a secondary AI review before the next human
  review. On committer PRs, the author may request it too.

<a name="follow-up-issues"></a>

- [8.](#follow-up-issues) After the merge, the PR steward creates issues for
  the `Follow-ups` of the PR description and for
  [out of scope changes](#changes-no-out-of-scope) that have no issue yet.

In the diagrams below, purple marks AI steps and green marks human steps.

### Committer flow

<a name="flow-committer"></a>

- [1.](#flow-committer) Committers opt in to the AI review. It then starts
  automatically when they open a non-draft PR or mark a draft PR as ready for
  review. To postpone it, they open a draft PR.

<a name="flow-committer-rereview"></a>

- [2.](#flow-committer-rereview) The author re-requests the AI review after
  fixing or answering the findings.

<a name="flow-committer-review-request"></a>

- [3.](#flow-committer-review-request) The author may request a review from a
  maintainer or wait for the PR steward to do it.

<a name="flow-committer-merge"></a>

- [4.](#flow-committer-merge) The author merges after the approval of a
  maintainer, see [merging](#merging-pr).

```mermaid
sequenceDiagram
    actor A as Committer
    participant AI as AI review
    actor S as PR steward
    actor R as Maintainer
    opt Optional AI review
        rect rgba(139, 92, 246, 0.18)
            A->>AI: Open PR
            loop Until no open findings
                AI->>A: Findings
                A->>AI: Fixes and answers, re-request
            end
            AI->>S: Approve when no findings are open
        end
    end
    rect rgba(16, 185, 129, 0.18)
        alt Committer
            A->>R: Request review
        else PR steward
            S->>R: Request review
        end
    end
    loop While changes are requested
        rect rgba(16, 185, 129, 0.18)
            R->>A: Changes requested
            A->>A: Fixes
        end
        opt Optional secondary AI review
            rect rgba(139, 92, 246, 0.18)
                alt Committer
                    A->>AI: Request review
                else Maintainer
                    R->>AI: Request review
                else PR steward
                    S->>AI: Request review
                end
                loop Until no open findings
                    AI->>A: Findings
                    A->>AI: Fixes and answers, re-request
                end
                AI->>A: Approve when no findings are open
            end
        end
        rect rgba(16, 185, 129, 0.18)
            A->>R: Re-request review
        end
    end
    rect rgba(16, 185, 129, 0.18)
        R->>A: Approve with comment
        A->>A: Merge
        opt Follow-ups exist
            S->>S: Create follow-up issues
        end
    end
```

### External contributor flow

<a name="flow-external-welcome"></a>

- [1.](#flow-external-welcome) The
  [PR welcome workflow](../.github/workflows/pr-welcome.yml) welcomes the
  author with a summary of this flow. On drafts, it notes that the review
  starts once the PR is marked as ready for review. For first-time
  contributors, a second comment lists failed basic checks: a missing
  [ECA](../CONTRIBUTING.md#legal), a failed `lint` job, more than one failed
  CI job, or an incomplete
  [PR description](../CONTRIBUTING.md#pull-request-checklist), including an
  empty `changelog` block. The comment is removed once they pass.

<a name="flow-external-classification"></a>

- [2.](#flow-external-classification) The PR steward approves pending CI runs
  before or with the high-level classification. The classification is one
  comment on the approach, no line comments:
  - Go: the steward requests the AI review or, if it is skipped, a review
    from a maintainer.
  - Major changes: the author reworks the PR and comments when done. The
    steward then classifies it again.
  - No-go: the steward closes the PR with a reason, see
    [closing](#closing-pr-reasons).

<a name="flow-external-ai-review"></a>

- [3.](#flow-external-ai-review) The author fixes or answers the AI findings
  and comments on the PR when done. The PR steward then requests the next AI
  review round.

<a name="flow-external-merge"></a>

- [4.](#flow-external-merge) A committer of the author's organization or, if
  none is available, the approving maintainer merges the PR, see
  [merging](#merging-pr).

```mermaid
sequenceDiagram
    actor C as External contributor
    participant GH as GitHub Action
    actor S as PR steward
    participant AI as AI review
    actor R as Maintainer
    rect rgba(16, 185, 129, 0.18)
        C->>S: Open PR
    end
    GH->>C: Welcome comment explaining the flow
    opt First-time contributor
        opt ECA or PR description incomplete
            GH->>C: Guidance on the first steps, e.g. signing the ECA and filling in the PR description
        end
        Note over S: Approve CI runs
        opt CI failures
            GH->>C: Update the guidance with pointers to the CI failures
        end
    end
    rect rgba(16, 185, 129, 0.18)
        S->>S: High-level classification
    end
    alt No-go
        rect rgba(16, 185, 129, 0.18)
            S->>C: Close with a reason
        end
    else Major changes needed
        rect rgba(16, 185, 129, 0.18)
            S->>C: Request major changes
            C->>C: Major changes
            C->>S: Done, back to the high-level classification
        end
    else Go
        opt Optional AI review
            rect rgba(139, 92, 246, 0.18)
                loop Until no open findings
                    S->>AI: Request review
                    AI->>C: Findings
                    C->>S: Fixes and answers, comment when done
                end
                AI->>S: Approve when no findings are open
            end
        end
        rect rgba(16, 185, 129, 0.18)
            S->>R: Request review
        end
        loop While changes are requested
            rect rgba(16, 185, 129, 0.18)
                R->>C: Changes requested
                C->>C: Fixes
            end
            opt Optional secondary AI review
                rect rgba(139, 92, 246, 0.18)
                    loop Until no open findings
                        alt Maintainer
                            R->>AI: Request review
                        else PR steward
                            S->>AI: Request review
                        end
                        AI->>C: Findings
                        C->>C: Fixes and answers, comment when done
                    end
                    AI->>C: Approve when no findings are open
                end
            end
            rect rgba(16, 185, 129, 0.18)
                C->>R: Re-request review
            end
        end
        rect rgba(16, 185, 129, 0.18)
            R->>C: Approve with comment
            R->>R: Merge
            opt Follow-ups exist
                S->>S: Create follow-up issues
            end
        end
    end
```

## Review checklist

<a name="checklist-build-and-test"></a>

- [1.](#checklist-build-and-test) The change is built and tested according to
  the `How to test` section of the PR description, and CI passes.

<a name="checklist-architecture"></a>

- [2.](#checklist-architecture) The change fits the
  [architecture](ARCHITECTURE.md) and the guidance in
  [AGENTS.md](../AGENTS.md), e.g. focused packages under `internal/` and no
  unrelated refactors.

<a name="checklist-changelog"></a>

- [3.](#checklist-changelog) The `changelog` block of the PR description
  follows the
  [pull request checklist](../CONTRIBUTING.md#pull-request-checklist).
  A missing `CHANGELOG.md` entry is not a finding. These are: an empty or
  missing `changelog` block, a user-visible change marked `none`, a note not
  written in the user's terms, and a `Breaking changes` checkbox that
  disagrees with the `Breaking:` items.

<a name="checklist-contracts"></a>

- [4.](#checklist-contracts) Changes to integration contracts, such as JSON
  output, background-run output, lifecycle commands, and container naming,
  are coordinated with their consumers, see [integration.md](integration.md).

<a name="checklist-docs"></a>

- [5.](#checklist-docs) User-visible flags and behavior are documented on
  their canonical page, see [docs/README.md](README.md). Generated files are
  regenerated, see [code generation](DEV.md#code-generation).

<a name="checklist-dependencies"></a>

- [6.](#checklist-dependencies) New dependencies are justified and listed in
  [DEPENDENCIES.md](DEPENDENCIES.md). Version updates follow
  [Dependency updates](DEV.md#dependency-updates).

<a name="checklist-security"></a>

- [7.](#checklist-security) Changes to isolation, mounts, network policy, or
  credential handling keep the boundaries described in
  [security/README.md](security/README.md).

<a name="checklist-license-headers"></a>

- [8.](#checklist-license-headers) New files carry the license header, see
  [AGENTS.md](../AGENTS.md#license-headers).

## Reviewing

<a name="reviewing-template"></a>

- [1.](#reviewing-template) Reviewers check that the PR description follows
  the [PR template](../.github/PULL_REQUEST_TEMPLATE.md).

<a name="reviewing-share"></a>

- [2.](#reviewing-share) A reviewer does not need to verify everything but
  can verify a part and say so in a comment.

<a name="changes-no-nit"></a>

- [3.](#changes-no-nit) Changes cannot be requested because of the personal
  preferences of a reviewer. Such requests should be dismissed.

<a name="changes-no-out-of-scope"></a>

- [4.](#changes-no-out-of-scope) Changes cannot be requested for issues out of
  the scope of the PR. Such requests are dismissed and filed as separate
  issues. This also applies to AI findings; the PR steward files the issues,
  see [follow-up issues](#follow-up-issues).

<a name="justifying-approve"></a>

- [5.](#justifying-approve) Each approval has a comment saying what was
  checked. An approval implies that the reviewer is prepared to merge the PR.
  Reviewers who are not satisfied block the merge by requesting changes.

<a name="ai-approval-not-sufficient"></a>

- [6.](#ai-approval-not-sufficient) An [AI approval](#ai-review-approval) is
  not sufficient. A maintainer has to approve the PR.

<a name="completing-pr"></a>

- [7.](#completing-pr) If an important PR is stuck because the author cannot
  address outstanding issues, maintainers may offer help in a comment and
  complete the PR with additional commits. The original author's commits are
  preserved for attribution.

## Landing

<a name="landing-pr"></a>

- [1.](#landing-pr) A PR can be merged when:
  - CI has succeeded.
  - The author has signed the [ECA](../CONTRIBUTING.md#legal).
  - A maintainer approved it. The [AI approval](#ai-review-approval) does not
    count.
  - No review comments are unresolved.

<a name="merging-pr"></a>

- [2.](#merging-pr) Approved PRs are squash-merged in a timely fashion by:
  - The author, if the author is a committer.
  - A committer from the author's organization, if one is available.
  - The approving maintainer, otherwise.

## Closing

<a name="closing-pr"></a>

- [1.](#closing-pr) A PR is not closed without a reason.

<a name="closing-pr-reasons"></a>

- [2.](#closing-pr-reasons) A PR may be closed, for example, because:
  - It adds a new tool, which belongs in
    [enclave-extensions](../CONTRIBUTING.md#where-it-goes).
  - It changes the set of six core tools without the committer vote
    described in [CONTRIBUTING.md](../CONTRIBUTING.md#where-it-goes).
  - It is a substantial change that was not discussed in an issue first, see
    [discuss first](../CONTRIBUTING.md#discuss-first), and does not fit the
    project's direction.
  - It violates the
    [human-in-the-loop](../CONTRIBUTING.md#human-in-the-loop) policy.
