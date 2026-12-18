# Change Workflow

## Branches

Develop every change on a branch. `main` changes only by a merged PR.

- Create a worktree with Claude Code's `EnterWorktree` tool, with the name `<type>-<topic>`. It lands
  under `.claude/worktrees/`, which `.gitignore` covers, on the branch `worktree-<type>-<topic>`.
- Rename that branch before the first commit: `git branch -m <type>/<topic>`.
- Use `git switch -c <type>/<topic> main` only when no other agent can use this checkout.
- Use the commit type as the branch prefix: `feat/resetpoints`, `fix/parity-gaps`.
- Dependabot PRs keep their `dependabot/` branches; merge them as "Pull requests" says.

## Issues

Call the Skill tool with `tasks:tasks-core` before you touch an issue.

**Local delta:**

- The store is the central store `werft`; `taskmgr where` resolves it from this checkout.
- Run `taskmgr update <id> --status in_progress` before the first implementation edit.
- Close the issue after the PR merges, by the closing rules in
  `taskmgr guide pkg:task-writing:closing`.

## Commits

Call the Skill tool with `commit-commands:commit` for the standard flow.

**Local delta:** write Conventional Commits with an optional scope: `feat: add werft list, start
and stop`, `fix(provision): name the stick at its mount in the hand-over message`.

## Before push

Pass the checks in [TESTING.md](TESTING.md#minimum-checks-before-opening-a-pr); when the live
checks ran, say so in the PR body.

## Pull requests

Call the Skill tool with `commit-commands:commit-push-pr` for the standard flow.

**Local delta:**

1. Open the PR against `main` with `gh pr create`.
2. Run `gh pr checks --watch` and fix every red check before the merge.
3. Merge with `gh pr merge --merge`. The history keeps merge commits; use no squash and no rebase.
   Do not add `--delete-branch` from a worktree: it switches to `main`, which the main checkout
   holds.
4. Check that nothing is lost: `git status --short` prints nothing, and `git rev-parse HEAD` prints
   what `gh pr view <pr> --json headRefOid -q .headRefOid` prints. Then leave and remove the worktree
   with `ExitWorktree`, `action: "remove"`, `discard_changes: true`. Without the flag it refuses after
   the merge, because the branch holds commits that the start commit of the session lacks.
5. Run `git pull --ff-only` in the main checkout, then `git push origin --delete <branch>`.

## Session close

Before you treat a session as finished:

- Every PR of the session is merged, or handed to the user with its URL.
- No worktree of the session is left under `.claude/worktrees/`: `git worktree list`.
- Every issue of the session is closed as [Issues](#issues) says, or has a comment on what is
  left. Set an issue that no session continues to `open`: `taskmgr update <id> --status open`.
