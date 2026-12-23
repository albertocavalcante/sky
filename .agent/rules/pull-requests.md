---
description: Definition of done and PR submission standard for every change
---

# Pull Requests

Every change reaches `main` through a pull request. The `main-branch-protection`
ruleset requires one, so local squash-merging into `main` is not a workflow.
Open the PR from a `<type>/<short-kebab-description>` branch (see
`git-workflow.md`).

## Definition of done

A change is ready only when all of these hold. Do not open the PR before they do.

1. **Reproduce first.** For a bug fix, write the failing test before the fix and
   confirm it fails for the stated reason. A regression test that never failed
   proves nothing.
2. **Fix the cause, not the symptom.** If the same defect pattern exists
   elsewhere (a repeated type assertion, the same off-by-one in a sibling
   function), fix those too or list them in the PR body.
3. **Tests cover success and failure paths.** Concurrency changes need a
   `-race` test that exercises the shared state.
4. **Verification passes locally**, in this order:
   ```bash
   just format && just format-sh
   just gazelle         # first: BUILD files must match the Go files and imports
   go vet ./...
   go test -race ./...
   just lint            # bazel build //... (nogo)
   just lint-sh         # shellcheck; CI fails on what format-sh lets through
   just test            # bazel test //...; Go tests alone miss Bazel fixtures
   git diff --check
   ```
   CI also runs golangci-lint and `go mod tidy`. Run them if you touched
   dependencies or lint-sensitive code.
5. **BUILD files stay in sync.** New `_test.go` files and new imports need
   `just gazelle`. Never hand-edit `BUILD.bazel` without running Bazel.
6. **User-visible behavior is documented.** Update `docs/`, command help text
   and READMEs when flags, output, exit codes or config keys change.
7. **`CHANGELOG.md` has an entry if users notice the change.** Write it by hand
   under **Unreleased**, in the same PR, as one short point that says what
   changes for them compared with the last release. A change that they do not
   notice (tests, CI, refactoring, a fix for something not released yet) needs
   none.
8. **No unrelated changes.** No drive-by reformatting, no generated binaries,
   no local build output. Review `git diff --cached` before every commit.

## Scope

- One logical change per PR. Separate fix, refactor and dependency bump PRs.
- Large audits are split by area into separate PRs, each reviewable alone.
- Never mix a behavior change with mechanical churn in the same commit.
- Generated code (`internal/protocol/protocol.go`): change the generator or
  post-processor and regenerate. Do not hand-patch the output.

## Commits

- Conventional Commits: `<type>(<scope>): <description>`.
- Commits are small and each one builds and passes tests on its own.
- Do not add AI co-author trailers or attribution lines to commits or PR bodies.

## PR title and body

Title: the Conventional Commit line of the change.

Body (the template in `.github/pull_request_template.md` has these headings):

- **Summary**: what changed and why, in a few bullets.
- **Root cause** (fixes): the actual defect, with a failing input or scenario.
- **Verification**: the exact commands you ran and what you observed. State
  anything you could not run (for example Bazel without private-dependency
  auth) instead of implying it passed.
- **Risk**: public API, config, concurrency, build or protocol changes, and
  anything intentionally left out with the reason.

## Opening the PR

```bash
git branch --show-current          # never on main
git status                         # nothing unexpected
git diff main...HEAD               # review the complete diff the PR ships
git log --oneline main..HEAD       # and every commit in it
git push -u origin <branch>        # never --force; --force-with-lease if needed
gh pr create --fill-first --web=false   # then edit title/body to the format above
gh pr checks <PR_NUMBER> --watch
```

An agent pushes its branch and opens the PR without asking when the work is in
the scope of its task. See "Agent autonomy" below.

## CI failures

- A failure caused by your change is yours to fix before asking for review.
- A failure caused by billing, quota or a platform outage is not a code
  problem. Say so in the PR and do not "fix" it by editing the workflow.
- Never merge over a failing technical check without the owner's explicit say-so.

## After review

Follow `.agent/workflows/review.md`: every thread gets a fix, a defer (with an
issue link) or a reasoned rejection, and a reply. Resolve fixed and deferred
threads. Leave rejected threads unresolved so the reviewer can respond.

## After merge

Delete the branch and any worktrees you made (see `git-workflow.md`, Branch Hygiene). Do not leave them for later.

## Review tiers

Every change is reviewed. The tier decides when.

| Tier | What | Rule |
|---|---|---|
| A: review first | Paths listed in `.agent/review-tiers.json` (transport, install and store code, protocol, CLI `run.go`, CI, snapshots, the action, workflows, manifests, lockfiles), diffs over 400 lines, or the `review:first` label | An independent review of the exact head reports merge-ready, the verdict is recorded on the PR, and CI is green, before merge |
| B: merge, then review | Small and isolated, new tests fail without the fix | Merge when CI is green. A different agent reviews the merged commit within the same task, and findings become issues |
| C: docs or tests only | Nothing runs differently | Merge when CI is green |

- If unsure, treat it as A. The labels `review:first` and `review:after` override the computed tier for one PR. Anyone may add `review:first`. `review:after` lowers a tier only when the owner or the independent reviewer applies it, never the author.
- Anything found after a merge becomes a tracked follow-up issue (a checklist item with a link to the comment), never a lost comment.
- A green CI run is evidence, not review. Tests must be shown to fail without the fix (run them against the base) before a PR is tier B.

## Agent autonomy

Agents finish the work without waiting for the owner. Review and CI are the
gates, not owner approval.

- **Tier.** The tier is computed from `.agent/review-tiers.json` and the diff.
  An agent never lowers it.
- **Review.** For tier A the reviewer is a separate agent session that neither
  wrote nor edited the change and was not given the author's conclusions. It
  reviews the complete final diff. Its verdict, the reviewed head SHA, the
  findings and what was not verified are posted on the PR as a comment or
  review. Any push, including a rebase, needs a new review.
- **Merge.** An agent merges its own PR once the tier rule is met. The squash
  merge is pinned to the reviewed head SHA and has a handwritten Conventional
  Commit subject and body. If the head moved, review again.
- **Decide.** When a design choice is open, pick the option that best fits the
  rules in this directory, state the choice and the tradeoff that would reverse
  it in the PR body, and continue. The owner can reverse it afterwards. This
  does not cover the actions in the table below.
- **Follow up.** Anything left unfixed becomes an issue with its impact, next
  action and acceptance criteria.
- **Stale work.** Close a Dependabot PR, or an agent PR you opened, once a
  merged change has superseded it. Comment why. Closing another agent's PR
  needs the owner.

Only these need the owner first:

| Action | Why |
|---|---|
| Publishing a release or tag, or changing what a release ships | Users install it; it cannot be recalled |
| Changing secrets, repository visibility, the license or branch rulesets | Access and legal boundaries |
| Merging over a failing technical check, or disabling or skipping a required check | CI is the gate that replaces approval |
| Loosening a gate: these agent rules, `.agent/review-tiers.json`, the PR template, required checks or the branch ruleset | An agent must not relax its own constraints |
| Rewriting history on `main` | Everyone builds on it |
| Deleting unmerged work that another person or agent created | It may be the only copy |
| Removing a shipped command, flag or output format | It breaks existing users |
