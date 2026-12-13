---
name: shipit
description: Take a goal from idea to a reviewed PR, and on the user's word take that PR to merged, shipped and verified live, with a revert if the live check fails. One workflow in eight stages (design, build, test, validate, review and second review, prepare to merge, ship, verify), shaped per repo by an optional .shipit.yaml. Use when the user types /shipit followed by a goal ("/shipit add a section on X"), /shipit land <PR> ("merge it and ship it", "land it", "deploy and validate"), /shipit init, or asks for a feature to be built and reviewed in one pass. Merging and deploying run only on the user's explicit word for that PR.
metadata:
  gff: ai.skill.delivery-workflow
---

# shipit — the eight-stage delivery workflow

The workflow has eight stages: **(1) design, (2) build, (3) test, (4) validate,
(5) review and second review, (6) prepare to merge, (7) ship, (8) verify what
shipped, and restore the last known good state if it is wrong.**

| Entry | Runs | Stops at |
|---|---|---|
| `/shipit <goal>` | stages 1 to 5 | a draft PR, reviewed, ready for review |
| `/shipit land <PR>` | stages 6 to 8 | merged, shipped, verified live (or reverted) |
| `/shipit <goal> --land` | 1 to 5, then 6 to 8 **only after the user's explicit word for that PR** | as above |
| `/shipit revert <PR>` | restore only: put the PR's recorded last known good state back and prove it | the good state, verified |
| `/shipit init` | writes a starter `.shipit.yaml` | the file, uncommitted |

`--land` never merges on its own: after stage 5 it reports and waits for the user to
say, in this conversation and about this PR, to merge and ship. "Looks great" is not
that word.

**Gate.** `gff enabled --source com.github.sfc-gh-eraigosa.dotfiles ai.skill.delivery-workflow`
(exit 1 = the operator turned the workflow off: say so and stop; any other exit,
including an unknown key, means on). Checked first, on every entry.

## Configuration

Read the repo's config before stage 1 (or 6): `.shipit.yaml` at the repo root, else
`.claude/shipit.yaml`. Every key is optional. A missing key, or no file at all, means
the default: discover it from the repo's `AGENTS.md` (or `CLAUDE.md`) as the stages
below describe. A commented example is `shipit.example.yaml` next to this file.

| Key | Used in | What it holds | Default when absent |
|---|---|---|---|
| `workers` | 2, 6 | how to start and save work: `start`, `add`, `save`, `body`, `rebase`, `restack`, `merged` command templates; `never_main` | the `gss feature` verbs below |
| `plan_skill` | 1 | the planning skill for a large or ambiguous goal | none; plan in the PR body |
| `demo` | 4 | `skill` or `path` rule, `required` for implementation PRs, `exempt` path globs | whatever `AGENTS.md` asks |
| `checks` | 3, 6 | list of `{name, run}` commands that must pass | the repo's test targets from `AGENTS.md` / `Makefile` |
| `validate` | 4 | how to run the real thing (`run`), where evidence goes (`evidence`) | run it as `AGENTS.md` says; evidence beside the demo |
| `review.native` | 5 | `command`, `effort`, `model`, `after` (when it may run) | `/code-review high <PR>` after the PR exists, `opus` |
| `review.second` | 5 | `providers`: a ranked list, each `{name, family, skill or command, host, max_prompt_kb, timeout, max_calls_per_hour}` (see "Second review: providers") | any other installed CLI (`grok -p`, `agy -p`), then a local model (`ollama`) |
| `merge` | 6 | `command`; `approval` (how the repo's approval token, if any, is checked) | `gss feature pr --ready --merge` |
| `ship` | 7 | `rules`: list of `{paths: [globs], skill or command, note}`; `shipped` (what "shipped" means) | find it in `AGENTS.md` |
| `verify` | 8 | `health` paths, `revision` check, `marker` check, `browser` note | the stage 8 list below |
| `revert` | 6 to 8 | `last_known_good`: how to read the live state (commands or files: commit, image tag and digest, chart pin, version); `steps`: the restore recipe (list of commands or instructions) | the default restore below |
| `retry` | 6 to 8 | `max`: fix-and-retry attempts after a restore | `max: 2` |
| `record` | 6 to 8 | where failure records go (`path`, with `<N>` for the attempt) | `<evidence folder>/attempt-<N>/` |
| `soak` | 8 | `every`, `total`: how often and how long to re-validate after going live | `every: 10m`, `total: 30m` |
| `gates` | 6 to 8 | the five land gates (`reviews`, `ci`, `evidence`, `shipped`, `soak`), plus any extra `{name, run}` gates | the five, all on |
| `report` | report | extra fields to add to the report | none |
| `hazards` | all | repo-specific gotchas (list of strings), read before stage 2 and passed to every sub-agent | none |
| `models` | all | overrides for the sub-agent table (job name to model/effort) | the table below |

**What the config cannot do.** It adds checks, names skills and commands, and
describes the repo. It can never turn off: the human's word for merge and deploy, the
privacy hook (or any hook: no `--no-verify`, no skip variables), the gff gate, the
review in stage 5, or any of the five land gates (a `soak` shorter than one re-check
is raised to the default). A key that tries (`approval: none`, `skip_hooks: true`,
`review: false`, `auto_merge: true`, `gates: [ci]`, a second-review provider in the
author's family, `revert: none`, a `retry.max`
above 2 without the user's word, and the like) is refused: say which key and that
it was ignored, then go on with the rule. A key not in the table is reported in one
line ("unknown key `x`, ignored") and not used. Commands in the config are the repo's
own; run them as written, from the worktree, never with a credential pasted in.

## Configure (`/shipit init`)

Write a starter `.shipit.yaml` at the repo root from what `AGENTS.md` already shows:
the worker commands, the planning and demo skills it names, the test and lint targets,
the shipping paths, the health endpoints, and the hazards it warns about. Each value
gets a comment naming where it came from; keys with nothing to go on are left out (the
defaults apply). Ask nothing. Leave it uncommitted and report the path and the keys
written. A repo that keeps a `.shipit.yaml` should name it in `AGENTS.md`.

## Ask a human only when

- the step is outward-facing or irreversible and the user has not already
  authorised it in this conversation (merge, deploy, paid calls beyond a review,
  deleting something you did not create);
- a credential or access is missing and you cannot fetch it yourself;
- two readings of the goal would produce materially different work, and neither
  is the obvious default.

Everything else: pick the default, say which in one line of the report, go on.
Never ask "should I proceed?". Never ask a question whose answer is in the repo or
its `.shipit.yaml`.

## Stages 1 to 5 (`/shipit <goal>`)

1. **Design.** Read the area's `AGENTS.md`, the config's `hazards`, and one finished
   neighbour that is like the goal. Write the plan as the PR body's first lines: the
   goal, the units of work, how each is checked. For a large or ambiguous objective use
   `plan_skill`. Find gaps by looking at the record (grep, list the folders), not by
   guessing.
2. **Build in a feature worker** (`workers`; default `gss feature start <name>
   --description …`, then `gss feature worker add --feature <name> --purpose <p>
   --description …`). Work only in that worktree, never the main checkout. Cut the work
   into units that touch disjoint files. With three or more units, fan out sub-agents
   (below).
3. **Write the checks before the fan-out.** Every rule the content or code must obey
   goes into a test the sub-agents can run on their own unit, alongside the config's
   `checks`. Rules found late cost a second round with every writer. Put the format
   spec in a README they read first.
4. **Validate by running it** (`validate`). Run the real thing: the dev server in a
   browser, the CLI, the suite from a clean install. Capture evidence where the repo
   keeps it (`demo`, when it is required for this change). Screenshots and raw output,
   never typed summaries.
5. **Review.** (a) `review.native`, only after the PR exists. (b) Verify each finding
   against the code before acting; fix the real ones. (c) `review.second`: a review
   from another model family, in prompts small enough to finish (see "Second review:
   providers"); record which provider answered. Fix what survives
   verification. (d) The PR body says both reviews ran and what they found
   (`gss feature checkpoint --body-from <file>`, or the `workers.save` equivalent).
   Leave the PR a draft and report. Promoting and merging are stage 6 and need the
   user's word.

### Second review: providers

The rule: **never a model family that wrote the code.** The author's family is the
family of the session that built the PR (Claude for a Claude session; a PR label such
as `built-by:<family>` or the commit trailers say it for others). Walk
`review.second.providers` in order and use the first provider whose `family` differs
from the author's and that is available. A provider that is not installed, refuses,
is rate-limited or times out is skipped: fall to the next one and note why. Never fall
back to the author's family, even when every other provider failed: then the second
review is a blocker, reported with each provider's error. Record which provider
answered (its raw output or a `--by` file) in the PR body: "second review by
<provider>, N concerns, M fixed, rejected: <why>".

Each provider entry: `name`, `family` (e.g. `xai`, `google`, `local`, `anthropic`),
how to run it headless (`skill`, or `command` reading the prompt on stdin), `host`
where it must run, `max_prompt_kb`, `timeout`, `max_calls_per_hour`. A local model is
smaller: give it focused prompts (one file or one concern each), and say in the PR body
that a local model reviewed it.

With no `providers` configured, discover them, in this order:

```
command -v grok      # grok -p "<prompt>"       family xai
command -v agy       # agy -p "<prompt>"        family google
command -v ollama && ollama list   # ollama run <model> < prompt   family local
```

Drop any whose family is the author's. Split the diff into prompts of about 20 KB or
less; larger prompts time out.

## Stages 6 to 8 (`/shipit land <PR>`)

Needs a PR that finished stage 5. The user's instruction to merge or ship this PR is
the authorisation. If the instruction names a sub-agent, run this in one (brief it
with this file, the config and the PR URL).

### The five gates

`/shipit land` enforces five gates, in this order. Each is checked with commands, and the
command and its output go into the report as evidence. A gate that fails stops the
run (or, where noted, is fixed first). They are always on: the config's `gates` lists
them and may add more gates (each `{name, run}`, run after these five), never remove or
reorder one.

1. **`reviews`** — a review and a second review from another model family are
   recorded for this PR. Read the PR body (`gh pr view <N> --json body`) for both
   statements. Either missing: run it (stage 5, `review.native` / `review.second`) or
   stop and say which is missing.
2. **`ci`** — every required check passes. Read the rollup
   (`gh pr view <N> --json statusCheckRollup,mergeStateStatus`). A red check: read its
   log (`gh run view <id> --log-failed`); fix it if it is in this PR's scope. Never merge
   on red or on "pending": wait for pending to finish. An unrelated failure in a check
   that is not required is named with its log line, and only then passed over.
3. **`evidence`** — evidence from running the real thing exists in the branch (the
   `demo` rule's entry and its evidence files, or the repo's own evidence rule). List
   the files (`git diff --name-only origin/main...HEAD`). Missing for a change that
   needs it: stop.
4. **`shipped`** — "shipped" is defined and actuated. The `ship` rule matching the
   changed paths says what shipping means (image published and pinned, a release tag,
   a deploy merged and reconciled). Before declaring shipped, confirm with commands
   that the artifact exists and matches the merged commit (the digest is in the
   registry and pinned, the tag points at the merge commit, the served revision equals
   it). No `ship` rule for a path that serves something: stop and say the config needs
   one; a path that serves nothing (docs) is shipped when merged, and the report says so.
5. **`soak`** — after shipping, validate health right away, then re-validate every
   `soak.every` (default 10m) until `soak.total` (default 30m) has passed since it
   went live. Schedule the re-checks with `ScheduleWakeup` (`delaySeconds: 600` for
   10m) when a loop is active, else `CronCreate`. Each wake re-runs the `verify`
   checks and compares them with the first reading: restarts, errors, revision
   unchanged, endpoints healthy. Any failed re-check restores `last_known_good`, then
   fix and retry (above).
   At the end, post the soak report: each reading with its time and result.

### Last known good, restore, retry

**Record before shipping.** Before the merge, read the state that is live now, per
`revert.last_known_good` (else the `ship` rule's pin files and the `verify` readings):
the commit, image tag and digest, chart pin, version, and one `verify` reading of it.
Write it as `last_known_good` into the PR's evidence (beside the demo) and the report.
Keep it through the soak; it is what a restore puts back.

**Restore on any failure.** Red CI after the merge, a gate 4 mismatch, a failed stage 8
check or a failed soak re-check: restore first, investigate second. Run `revert.steps`,
else the default: a new commit that puts the recorded pin back, save (checkpoint),
queue with `merge.command`, wait for the rollout, re-run `verify` against the old
state and prove it matches the recorded good reading (same revision, same digest,
healthy). Putting the recorded previous state back needs no approval beyond the
original merge authorisation; say so in the report. Anything more than the recorded
state (a new fix, a different pin) is not a restore. A restore that does not match the
recorded reading is a blocker: stop and report it with both readings.

**Then fix and try again** (bounded by `retry.max`, default 2). After the restore:
diagnose from the evidence (logs, the failing check, the diff against last known
good); fix it in a **new worker** when the old branch is merged (a merged branch is
dead); run stages 3 to 5 on the fix; retry the ship through the gates. Each attempt goes
into the report with its evidence.

**Record every failure, so the fix sticks.** On every failure and every retry, write a
failure record to `record.path` (default the evidence folder's `attempt-<N>/`), in the
PR that carries the fix: the failing gate; the raw logs and check output; the
`last_known_good` reading and the failing reading, taken with the same `verify`
commands on both sides; the diff of the fix; and timestamps (failure, restore, fix,
re-ship). After a retry ships, the soak compares each reading against **both**
recorded readings and proves the original failure signal is gone: the exact check
that failed now passes, and keeps passing at every re-check through the whole soak.
Healthy-looking alone is not enough. The user's instruction to ship this PR covers the
retries of the same change within `retry.max`, never a different change; if the first
merge needed an approval token, each retry needs it again. After `retry.max` failed
attempts, stop in the restored good state and ask the human with the exact blocker.

**`/shipit revert <PR>`** does only the restore: read the PR's recorded
`last_known_good` from its evidence (or, if none was recorded, the state before the
PR's merge commit, stated as such), restore it, prove it, report. The user's word to
revert is the authorisation.

### 6. Prepare to merge

Gates 1 to 3 must pass first, and `last_known_good` is recorded. Then check with commands, not memory:

```
gh pr view <N> --json state,isDraft,mergeStateStatus,statusCheckRollup
git -C <worktree> fetch && git -C <worktree> status -sb      # behind main? rebase
```

- Run the config's `checks` again.
- Behind main or conflicting: rebase in the worker, save (`gss feature checkpoint`),
  then gate 2 again on the new head.
- Queue it with `merge.command` (default `gss feature pr --ready --merge`), run from
  inside the worktree as its own command. Never `gh pr merge`, never `gh pr edit`.
- If the merge command refuses for an approval token (see `merge.approval`), give the
  operator the command that writes it (for gss: `git -C <worktree> rev-parse HEAD >
  ~/.config/gss/approval.token`) and wait. Never write the token yourself unless the
  operator tells you to in this session, for this PR, at the HEAD you reviewed.
- After a squash-merge, `gss feature merged`; a child PR is rebased with `git rebase
  --onto origin/main <last parent commit>` and `gss feature restack`.

### 7. Ship

Merging is not shipping. Match the PR's changed paths against `ship.rules` (first
match wins) and run the named skill or command; with no rule, find what serves the
change in `AGENTS.md`. State in one line which path applies and what `ship.shipped`
says done looks like. A deploy is its own PR with its own evidence. Gate 4 closes this
stage: the artifact exists and matches the merged commit.

### 8. Verify what shipped, then trust it

Evidence from the running system, not from the merge (`verify`, else this list):

- the health endpoints answer and the build revision changed;
- a content marker only the new change contains is in what is served (grep the
  served bundle or response);
- one real interaction in a browser, with a screenshot;
- raw outputs saved with the PR's evidence, login names removed
  (`sed "s#$USER#<u>#g"`).

If a check fails: **restore first** (`last_known_good`, `revert`, above), prove the
good state is back, then diagnose, fix and retry within `retry.max`. Report the
failure and each attempt with its evidence.

The first reading here is the soak's baseline (gate 5); the run is finished only when
the soak report is posted.

Evidence that exists only after the deploy merges needs a second small PR on a **new
worker**: a merged worker's branch is dead (`checkpoint` fails with a stale
force-push).

## Sub-agents: right model, right job

| Job | Agent | Model / effort |
|---|---|---|
| find, count, survey the repo | `Explore` | default (cheap) |
| write content or a well-specified unit | `general-purpose`, one per unit | default; one brief each, with the test command |
| hard algorithm, tricky concurrency, security-sensitive code | `general-purpose` | `opus` |
| review of any kind | `/code-review` or an `Agent` | `opus`, effort `high` (a thinking model) |
| second opinion | another model family | its own high-effort model |

`models` in the config may override a row; it may not drop the review rows. A brief
names: the worktree, the files to read first, the exact test command, the accuracy and
privacy rules, the config's `hazards`, what not to touch, and the shape of the report.
Resume a writer with `SendMessage` for a follow-up fix; it keeps its context. A
sub-agent's report is a claim: re-check the one fact that matters before relaying it.

## Hazards that hold in any repo

- Privacy hooks reject credential-shaped text (assignment-looking lines for a token or
  key, header examples with real-looking values, the login name, home paths) in files
  and in commands. Reword; never skip the hook. Tell every sub-agent up front.
- `pkill -f <pattern>` kills your own shell if the pattern is in the command. Kill by
  PID.
- A new worker is cut from the local `main`, which can be stale. Fetch and rebase
  before building anything from the worktree.
- Stacked PRs: after a parent squash-merges, `git rebase --onto origin/main <last
  parent commit>` then `gss feature restack <worker> --onto main`.
- `gss feature` verbs resolve the worker from cwd: run each from inside the worktree,
  as its own command.

## The report (final message)

Plain text, in this order, nothing else:

1. **Result** — one or two sentences: what now exists and works (for stages 6 to 8:
   merged, shipped, live or reverted).
2. **Evidence** — test counts, screenshot paths, review outcomes, PR states with merge
   times, the digest or revision, the live checks. For `/shipit land`: one line per gate, in
   order (reviews, ci, evidence, shipped, soak), each with the command run and its
   result, then the soak readings, the recorded `last_known_good`, and any restore
   (with the proof it matches, and that it needed no new approval) and retry attempts.
   After a retry: the failing signal, the fix, and the clean soak readings side by
   side, with the failure record's path. Each claim traceable to output you saw. No
   "should", no "likely".
3. **Features** — a short list of what was delivered.
4. **Config** — one line: which `.shipit.yaml` was read (or none), and any key refused
   or unknown. Then the config's `report` fields.
5. **Decisions or blockers** — only what needs the human, each with the command or
   reply that unblocks it. Omit when none.
6. **PR URLs.**

Do not pad with next steps, nits, or work you invented. If you found a real gap you
could not close, say so once, with the evidence. When the user asks "did it ship",
answer with output you just ran, against the URL they use.
