---
name: deliver
description: Take a goal from idea to a reviewed, ready-to-merge PR in one pass — design, build (with sub-agents), test, validate, native review, second review, fixes — asking the human only when truly blocked. Use when the user gives a feature or content goal and wants it built and reviewed ("build X", "add a section for Y", "deliver Z"), or types /deliver followed by the goal. Stops at "ready for review"; /land does merge, ship and verification.
metadata:
  gff: ai.skill.delivery-workflow
---

# deliver — stages 1 to 5 of the workflow

The workflow has eight stages: **(1) design, (2) build, (3) test, (4) validate,
(5) review and second review, (6) prepare to merge, (7) ship, (8) verify what
shipped, and revert if it is wrong.** `deliver` runs 1 to 5, `land` runs 6 to 8.
One request to each is the normal path.

**Gate.** `gff enabled --source com.github.sfc-gh-eraigosa.dotfiles ai.skill.delivery-workflow` (exit 1 = the operator turned
the workflow off: say so and stop; any other exit, including an unknown key, means on).

## Ask a human only when

- the step is outward-facing or irreversible and the user has not already
  authorised it in this conversation (merge, deploy, paid calls beyond a review,
  deleting something you did not create);
- a credential or access is missing and you cannot fetch it yourself;
- two readings of the goal would produce materially different work, and neither
  is the obvious default.

Everything else: pick the default, say which in one line of the report, go on.
Never ask "should I proceed?". Never ask a question whose answer is in the repo.

## Steps

1. **Design.** Read the area's `AGENTS.md` and one finished neighbour that is like
   the goal. Write the plan as the PR body's first lines: the goal, the units of
   work, how each is checked. For a large or ambiguous objective use the repo's
   planning skill (`mbo-plan` where it exists). Find gaps by looking at the record
   (grep, list the folders), not by guessing.
2. **Build in a feature worker.** `gss feature start <name> --description …`, then
   `gss feature worker add --feature <name> --purpose <p> --description …`; work only
   in that worktree, never the main checkout. Cut the work into units that touch
   disjoint files. With three or more units, fan out sub-agents (below).
3. **Write the checks before the fan-out.** Every rule the content or code must
   obey goes into a test the sub-agents can run on their own unit. Rules found late
   (length giveaways, answer keys that cite stale letters, claims that cannot happen
   with the code shown) cost a second round with every writer. Put the format spec in
   a README they read first.
4. **Validate by running it.** Run the real thing: the dev server in a browser, the
   CLI, the suite from a clean install. Capture evidence where the repo keeps it
   (the repo's demo skill or `demos/` if it requires one). Screenshots and raw test
   output, never typed summaries.
5. **Review.** (a) The native `/code-review high <PR>`, only after the PR exists.
   (b) Verify each finding against the code before acting; fix the real ones.
   (c) A second review from another model family: the repo's own second-review skill if its
   `AGENTS.md` names one, otherwise a headless `grok -p` or
   `agy -p` over the diff in prompts small enough to finish. Fix what survives
   verification. (d) The PR body says both reviews ran and what they found
   (`gss feature checkpoint --body-from <file>`). Leave the PR a draft and report.
   Promoting and merging belong to `land` and need the user's word.

## Sub-agents: right model, right job

| Job | Agent | Model / effort |
|---|---|---|
| find, count, survey the repo | `Explore` | default (cheap) |
| write content or a well-specified unit | `general-purpose`, one per unit | default; one brief each, with the test command |
| hard algorithm, tricky concurrency, security-sensitive code | `general-purpose` | `opus` |
| review of any kind | `/code-review` or an `Agent` | `opus`, effort `high` (a thinking model) |
| second opinion | another model family | its own high-effort model |

A brief names: the worktree, the files to read first, the exact test command, the
accuracy and privacy rules, what not to touch, and the shape of the report. Resume
a writer with `SendMessage` for a follow-up fix; it keeps its context. A sub-agent's
report is a claim: re-check the one fact that matters before relaying it.

## Hazards that have cost time

- The privacy hook rejects credential-shaped text (assignment-looking lines for a
  token or key, header examples with real-looking values, the login name, home paths)
  in files and in commands. Reword; never `--no-verify` or skip the hook. Tell every
  sub-agent up front.
- `pkill -f <pattern>` kills your own shell if the pattern is in the command. Kill by PID.
- A new worker is cut from the local `main`, which can be stale. `git fetch` and
  rebase before building anything from the worktree.
- Stacked PRs: after a parent squash-merges, `git rebase --onto origin/main
  <last parent commit>` then `gss feature restack <worker> --onto main`.
- `gss feature checkpoint` resolves the worker from cwd: run it from inside the
  worktree, as its own command.

## The report (final message of the stage)

Plain text, in this order, nothing else:

1. **Result** — one or two sentences: what now exists and works.
2. **Evidence** — test counts, screenshot paths, review outcomes. Each claim
   traceable to output you saw. No "should", no "likely".
3. **Features** — a short list of what was delivered.
4. **Decisions or blockers** — only what needs the human, each with the command or
   reply that unblocks it. If none, omit the section.
5. **PR URLs.**

Do not pad with next steps, nits, or work you invented. If you found a real gap you
could not close, say so once, with the evidence.
