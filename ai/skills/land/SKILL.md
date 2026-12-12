---
name: land
description: Take a reviewed PR from "ready for review" to merged, shipped and verified live, with a revert if the live check fails — stages 6 to 8 of the workflow. Use when the user says "merge it and ship it", "land it", "deploy and validate", or types /land followed by the PR number. Merging and deploying are outward-facing, so it runs only on the user's word for that PR.
metadata:
  gff: ai.skill.delivery-workflow
---

# land — stages 6 to 8

**Gate.** `gff enabled --source com.github.sfc-gh-eraigosa.dotfiles ai.skill.delivery-workflow` (exit 1 = off: say so and stop).

Needs a PR that `deliver` finished (both reviews done, findings fixed, evidence in
the branch, the PR body states the reviews). The user's instruction to merge or ship
is the authorisation; "looks great" is not. If the instruction names a sub-agent, run
this in one (brief it with this file and the PR URL).

## 6. Prepare to merge

Check with commands, not memory:

```
gh pr view <N> --json state,isDraft,mergeStateStatus,statusCheckRollup
git -C <worktree> fetch && git -C <worktree> status -sb      # behind main? rebase
```

- A required check is red: read its log. Fix it if it is in this PR's scope. If it is
  an unrelated check (network or vendoring failures), say so with the log line and go
  on only if it is not a required check.
- Behind main or conflicting: rebase in the worker, `gss feature checkpoint`.
- Queue it with `gss feature pr --ready --merge`, run from inside the worktree as its
  own command. Never `gh pr merge`, never `gh pr edit`. A draft fails the queue's
  `-draft` condition.
- If gss refuses for the approval token (`gff get --source com.github.sfc-gh-eraigosa.dotfiles
  gss.approval-token.enabled` is true), give the operator `git -C <worktree> rev-parse HEAD > ~/.config/gss/approval.token`
  and wait; never write the token yourself.
- After a squash-merge, `gss feature merged`; a child PR is rebased with `git rebase
  --onto origin/main <last parent commit>` and `gss feature restack`.

## 7. Ship

Merging content is not shipping it. Find what serves the change in this repo
(`AGENTS.md`, or the repo's own shipping skill, if its `AGENTS.md` names one) and do it; state in one line which path applies. A deploy is its own
PR with its own evidence entry.

## 8. Verify what shipped, then trust it

Evidence from the running system, not from the merge:

- the health endpoints answer and the build revision changed;
- a content marker only the new change contains is in what is served (grep the
  served bundle or response);
- one real interaction in a browser, with a screenshot;
- raw outputs saved with the PR's evidence, login names removed
  (`sed "s#$USER#<u>#g"`).

If a check fails and the cause is not obvious in a minute: **revert first**. Put the
previous pin or version back (a new commit, checkpoint, ready+merge), wait for the
rollout, re-check the old behaviour, then investigate. Report the failure with its
evidence.

Evidence that exists only after the deploy merges needs a second small PR on a **new
worker**: a merged worker's branch is dead (`checkpoint` fails with a stale
force-push).

## Report

The result in one line (merged, shipped, live or reverted), then the evidence: PR
states with merge times, the digest or revision, the live checks and the screenshot
path, then the PR URLs. When the user asks "did it ship", answer with output you just
ran, against the URL they use.
