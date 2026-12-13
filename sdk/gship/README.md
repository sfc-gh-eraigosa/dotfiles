# gship — the deterministic engine behind `/shipit`

> The `/shipit` skill decides; gship checks. Every gate, review record, merge
> rule, soak reading and failure record is a command with an exit code and
> JSON, so the skill stops re-deriving them in prose.

`/shipit` (dotfiles `ai/skills/shipit/`) takes a goal to a reviewed PR and, on
the user's word, to merged, shipped and verified live. Its rules were prose,
and prose gates drift: a gate read from memory is a gate skipped on a busy day.
gship makes the mechanical half deterministic, testable and JSON-emitting:

| Command | What it does |
| :--- | :--- |
| `gship config check [--file F]` | Find `.shipit.yaml` / `.claude/shipit.yaml` up to the git root, validate, resolve the profile. Unknown keys reported; a waiver is **refused** (exit 2, naming the key). |
| `gship config init [--stdout] [--force]` | A starter `.shipit.yaml` from `AGENTS.md` and the `Makefile`; asks nothing. |
| `gship review run <PR> --stage native\|second [--provider P] [--wait]` | Conducts a review and writes its record (background unless `--wait`). |
| `gship review status\|triage\|skip\|ingest <PR>` | Records, triage counts, a user-asked skip of the second review, output from a skill provider. Each record keeps the PR head it read; `triage` re-records the head (after the fixes, or a clean rebase), and the reviews gate fails when the head moved since. |
| `gship providers pick --author <family>` | The first usable second reviewer not in the author's family, and the fallback order. |
| `gship gates <PR> [--only g,…] [--keep-going]` | reviews → ci → evidence → extra gates → merge rules → shipped → soak, each with its commands and their output. |
| `gship merge <PR> [--dry-run] [--by-user "<words>"]` | Every pre-merge gate and rule, then who is asking, then the configured merge. |
| `gship lkg record\|show [--pr N]` | Last known good: run `revert.last_known_good`, store the readings. |
| `gship soak start\|tick\|status <PR>` | Gate 5: first reading, re-checks every `soak.every` until `soak.total`; `tick` exits 3 on a difference; the soak completes only once `soak.total` has passed and every re-check was taken (back-to-back ticks do not finish it), and `soak.total` is never under 30m. |
| `gship record fail\|check\|stamp <PR>` | `attempt-N/` failure records; prove the failing check passes at every soak tick. |
| `gship run start\|update`, `gship status [--since 10m]` | The run ledger sub-agents update; the status line the main session posts. |
| `gship brief <stage>`, `gship models`, `gship cost` | Generated sub-agent briefs, the model table in effect, spend against `budget:` with tuning suggestions. |

Every command takes `--json`. Exit codes: **0** ok · **1** a gate or rule
failed · **2** usage, or a refused config key or request · **3** a soak or
proof signal differs: restore last known good.

## What can never be configured away

Enforced in code, not config: the **native review** (`review.native.mode` is
always `required`; `gship review skip --stage native` is refused); **the
user's word for an agent-driven merge** (`gship merge` from an agent, or
anything without a terminal, needs `--by-user`; `merge.who: human-only`
refuses agents outright); **hooks** and the **privacy hook**; the **gff gate**;
the **five land gates** in order (`gates:` may add, never drop or reorder);
`revert: none`; `retry.max` above 2. A key that tries is refused, dropped, and
the rule stays.

The **second review** *is* a policy: `review.second.mode: required | optional |
off`, with a mandatory `reason` when not `required`. `off` passes the reviews
gate as `skipped by policy: <reason>`, and the skip goes into the record and
the PR-body line, so it is never silent. Under `optional` the second review still runs; only a run that found no provider passes as skipped, and no record at all fails the gate. A per-PR skip the user asks for is
`gship review skip <PR> --reason … --by-user "<who, in their words>"`.

## Solo and team, side by side

`profile:` picks a preset (`solo` when absent); every key stays overridable (the file overrides the
preset, and a `rules:` block overrides the file's `review`, `merge` and `ship`).

| Rule | `solo` | `team` |
| :--- | :--- | :--- |
| native review | required | required |
| second review (`review.second.mode`) | `required` | `required` |
| human approvals (`review.human.required`) | 0 | 1 |
| author may self-approve | yes | no |
| CODEOWNERS (`reviewDecision` must be `APPROVED`) | no | yes |
| who merges (`merge.who`) | `author` | `any-maintainer` |
| `merge.require` | `checks`, `up_to_date` | `checks`, `up_to_date`, `no_unresolved_threads`, `no_changes_requested`, `approvals` |
| agent merges | only with `--by-user` | only with `--by-user` |

`merge.require` entries: `checks` (every required check green, from
`gh pr checks --required`; a red check that is not required is named and passed
over), `up_to_date` (`mergeStateStatus` not `BEHIND`/`DIRTY`), `no_unresolved_threads`
(GraphQL review threads), `no_changes_requested`, `approvals` / `approvals: N`,
`labels: [..]`, `no_labels: [..]`, `no_p0_alert` (the `alert-gate` check, else a
command you give). `merge.via`: `command` (run `merge.command`), `queue` (run
`merge.command` when set, else add `merge.label`), `gh` (`gh pr merge
--<method>`). `merge.protect_branches` lists heads that are never merged from.
`ship.when`: `after-merge | on-tag | manual`.

## Keys gship adds to the shipit schema

The example in `ai/skills/shipit/shipit.example.yaml` is the base; gship reads
these as well:

- `ship.rules[].check: {run, contains}` — the machine check for gate 4.
  Placeholders `<merge>`, `<head>`, `<PR>`, `<repo>`. A rule that ships by a
  skill or command and has no `check` fails the gate, saying so; a rule that
  names no ship action passes once merged.
- `verify.run: [{name, run, stable}]` and `verify.base_url` (each
  `verify.health` path becomes a `curl` signal) — what `soak` re-reads.
  `stable: false` lets a reading change between ticks.
- `revert.last_known_good` entries as `{name, run, stable}`; a plain string is
  run only when its first word is a program on `PATH`, otherwise it is kept as
  a note for a person to read.
- `review.native.run` (default `claude -p --model <model>`), `family`,
  `timeout`; model and effort come from `models.native-review`.
- `review.second.parallel`, `providers[].parallel`, `max_calls_per_hour`
  (counted across runs in `.gship/calls/`).

## How the skill calls it

```text
stage 2-4   gship run start "<goal>"  →  gship brief <stage> --run <id>  →  sub-agents: gship run update <id> …
stage 5     gship review run <PR> --stage native --wait
            gship review run <PR> --stage second            (background; poll gship review status <PR>)
            (agent triages)  gship review triage <PR> --stage second --fixed N --rejected M --note "…"
            PR body: the body_line of each record (gship review status <PR> --json)
stage 6     gship lkg record --pr <PR>
            gship merge <PR> --by-user "<the user's words>"     (only after the user said it for this PR)
stage 7     (the ship skill or command runs)  gship gates <PR> --only shipped
stage 8     gship soak start <PR>;  every wake: gship soak tick <PR>   (ScheduleWakeup(gship soak status --json .delay_seconds))
            exit 3 → restore (revert.steps), gship record fail <PR> --gate soak < log, fix, retry
            after the retry soaks: gship record check <PR>
status      gship status --since 10m   (posted only when "changed")
report      gship gates <PR> --json, gship cost --json
```

State lives beside the evidence: `<evidence>/.gship/<PR>/` (`review-*.json`,
raw reviewer output, `lkg.json`, `soak.json`, `merge.json`), failure records in
`record.path` (`attempt-N/`), and the run ledger in `<repo>/.gship/runs/<id>/`.
The evidence folder is `--evidence`, else the config's template matched against
the PR's changed files.

## Real runs

The playground's `.shipit.yaml` (path shortened):

```console
$ gship config check
config: <playground worktree>/.shipit.yaml (profile solo)
resolved: native review required; second review required; 0 human approvals; merge.who author via queue
OK: 0 refused, 0 invalid, 0 unknown, 0 warnings
exit 0
```

A config that tries to waive things:

```console
$ cat bad.yaml
profile: team
merge:
  approval: none
retry:
  max: 5
skip_hooks: true
gates: [ci, reviews]
review:
  native:
    mode: off
  second:
    mode: off
foo: 1
$ gship config check --file bad.yaml
config: bad.yaml (profile team)
resolved: native review required; second review required; 1 human approvals; merge.who any-maintainer via command
refused  merge.approval (line 3): merge.approval: the user's word for merge and deploy is never waived; key ignored
refused  retry.max (line 5): retry.max 5 is above 2; more needs the user's word, not the config; key ignored
refused  skip_hooks (line 6): hooks are never skipped; key ignored
refused  gates (line 7): gates must keep all five land gates in order (reviews, ci, evidence, shipped, soak), got [ci reviews]; key ignored
refused  review.native.mode (line 10): review.native.mode is always required (no PR merges unreviewed by its builder), got "off"; key ignored
unknown  foo (line 13): unknown key `foo`, ignored
invalid  review.second.reason: review.second.mode "off" needs a reason; treated as required
REFUSED: 5 refused, 1 invalid, 1 unknown, 0 warnings
gship: usage: config refused: merge.approval, retry.max, skip_hooks, gates, review.native.mode, review.second.reason
exit 2
```

Every gate against a real merged PR, playground #2166 (`--keep-going` so all
of them print; without it the run stops at the first failure). Reviews fail
because that PR predates gship's records; `shipped` fails because the
playground's `images-ship` rule has no `check` yet; `ci` passes on the nine
required checks and names the two red ones that are not required:

```console
$ gship gates https://github.com/sfc-gh-eraigosa/playground/pull/2166 --repo sfc-gh-eraigosa/playground --keep-going
PR sfc-gh-eraigosa/playground#2166 MERGED https://github.com/sfc-gh-eraigosa/playground/pull/2166

[FAIL] reviews
  $ gh api repos/sfc-gh-eraigosa/playground/pulls/2166/files --paginate --jq .[].filename   (exit 0)
    | demos/2026-12-12-ship-pr-review-exercises/README.md
    | demos/2026-12-12-ship-pr-review-exercises/evidence/publish.txt
    | exercises/web/chart/values.yaml
    | … (2 more lines)
  records: <playground worktree>/demos/2026-12-12-ship-pr-review-exercises/evidence/.gship/2166
  FAIL no native review recorded (gship review run <PR> --stage native)
  FAIL no second review recorded (gship review run <PR> --stage second)

[PASS] ci
  $ gh pr view 2166 --repo sfc-gh-eraigosa/playground --json number,url,state,isDraft,headRefOid,headRefName,baseRefName,mergeStateStatus,reviewDecision,author,mergeCommit,labels,latestReviews,reviewRequests,statusCheckRollup   (exit 0)
    | state=MERGED head=27da802 merge=825eb8b mergeStateStatus=UNKNOWN checks=20 reviews=0 labels=merged-by-mergify
  $ gh pr checks 2166 --repo sfc-gh-eraigosa/playground --required --json name,bucket   (exit 0)
    | [{"bucket":"pass","name":"ollama-contracts"},{"bucket":"pass","name":"alert-gate"},{"bucket":"pass","name":"build"},{"bucket":"pass","name":"lint"},{"bucket":"pass","name":"proto-drift"},{"bucket":"pass","name":"repolint"},{"bucket":"pass","name":"test"},{"bucket":"pass","name":"label"},{"bucket":"pass","name":"conductor"}]
  9/9 required checks green (gh pr checks --required)
  not required, passed over: fail images (failure) https://github.com/sfc-gh-eraigosa/playground/actions/runs/49009863632/job/150746128332
  not required, passed over: fail k3s-verify (failure) https://github.com/sfc-gh-eraigosa/playground/actions/runs/49009863522/job/150746128401

[PASS] evidence
  1 evidence files under demos/<date>-<slug>/evidence/
    demos/2026-12-12-ship-pr-review-exercises/evidence/publish.txt

[PASS] rules
  $ gh pr checks 2166 --repo sfc-gh-eraigosa/playground --required --json name,bucket   (exit 0)
    | [{"bucket":"pass","name":"ollama-contracts"},{"bucket":"pass","name":"alert-gate"},{"bucket":"pass","name":"build"},{"bucket":"pass","name":"lint"},{"bucket":"pass","name":"proto-drift"},{"bucket":"pass","name":"repolint"},{"bucket":"pass","name":"test"},{"bucket":"pass","name":"label"},{"bucket":"pass","name":"conductor"}]
  $ gh api graphql -f 'query=query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100){nodes{isResolved isOutdated path comments(first:1){nodes{author{login} body}}}}}}}' -F owner=sfc-gh-eraigosa -F name=playground -F number=2166   (exit 0)
    | {"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}
  profile solo; merge.who author; via queue
  ok   human approvals: 0 of 0 required (none)
  ok   checks: 9/9 required checks green (gh pr checks --required); not required, passed over: fail images (failure) https://github.com/sfc-gh-eraigosa/playground/actions/runs/49009863632/job/150746128332; not required, passed over: fail k3s-verify (failure) https://github.com/sfc-gh-eraigosa/playground/actions/runs/49009863522/job/150746128401
  ok   up_to_date: n/a: the PR is merged
  ok   no_unresolved_threads: 0 of 0 threads unresolved
  ok   no_p0_alert: alert-gate check pass

[FAIL] shipped
  merge commit 825eb8be479a9d86fe3fa1967391c8f7c40045c8; ship.when after-merge
  FAIL rule 0 [exercises/** exercises/web/** images/defs/exercises-web.yaml] (2 paths): ships by "images-ship" but has no check; add ship.rules[0].check {run, contains} so gate 4 can confirm: exercises-web published, digest pinned in images.lock.yaml and exercises/web/chart/values.yaml, merged, and the served build_info revision equals the pinned spec
  ok   rule 1 [**] (3 paths): merged; the rule names no ship action (merged and reconciled; the served revision equals the merge commit)

[FAIL] soak
  no soak started (gship soak start 2166)

PR body lines:
  no native review recorded (gship review run <PR> --stage native)
  no second review recorded (gship review run <PR> --stage second)

STOPPED: gate reviews failed
gship: failed: gate reviews failed
exit 1
```

Providers and the model table, same worktree:

```console
$ gship providers pick --author claude
author family: anthropic
chosen: grok
order:
  1. ok   grok   xai      skill conductor-second-review (run by the agent; not probed)
  2. ok   agy    google   skill conductor-second-review (run by the agent; not probed)
  3. ok   local  alibaba  skill conductor-second-review (run by the agent; not probed)
exit 0

$ gship models
JOB            MODEL     EFFORT  AGENTS DEFAULT        FROM
explore        sonnet    low     3      haiku/low      config
write-unit     sonnet    medium  6      sonnet/medium  config
hard-code      opus      high    2      opus/high      config
native-review  opus      high    1      opus/high      default
second-review  provider  high    8      provider/high  config
verify         sonnet    low     2      sonnet/low     default
triage         opus      medium  2      sonnet/medium  config
status         sonnet    low     1      haiku/low      config
```

The run ledger, in a scratch repo (`/tmp/demo`):

```console
$ gship run start "add gship to the sdk" --stage design --owner main
20261213-060505-add-gship-to-the-sdk
$ gship run update $id --stage design --state done --note "plan in the PR body" --model sonnet --usd 0.40
20261213-060505-add-gship-to-the-sdk design done
$ gship run update $id --stage build --state running --owner unit-config --note "pkg/shipit" --model sonnet
20261213-060505-add-gship-to-the-sdk build running
$ gship run update $id --stage review --state blocked --note "second review" --blocker "approve the grok quota for today"
20261213-060505-add-gship-to-the-sdk review blocked
$ gship status --since 10m
run 20261213-060505-add-gship-to-the-sdk: add gship to the sdk
  STAGE     STATE    WHO              ELAPSED   LAST NOTE
  design    done     main             0s        plan in the PR body
  build     running  unit-config      0s        pkg/shipit
  test      pending  -                -         
  validate  pending  -                -         
  review    blocked  -                -         second review
  merge     pending  -                -         
  ship      pending  -                -         
  verify    pending  -                -         
  now: running build (unit-config, 0s): pkg/shipit
  needs a human: approve the grok quota for today; review: second review
  06:05:05 design running started
  06:05:06 design done plan in the PR body
  06:05:06 build running pkg/shipit
  06:05:06 review blocked second review

$ gship cost
runs: 20261213-060505-add-gship-to-the-sdk
total: $0.40, 0 tokens in, 0 out, 1 reported calls
budget: 8% of the usd cap: ok
per stage:
  design         $   0.40          0 in          0 out    1 calls
per model:
  sonnet         $   0.40          0 in          0 out    1 calls
tuning (suggestions only, from .gship history):
  not enough history yet (a suggestion needs two finished runs of a stage)
exit 0
```

Reviews, soak and merge are exercised end to end by `cmd/e2e_test.go` with a
faked `gh` and faked model CLIs; a real review run calls `claude -p` and the
second-review provider, which costs model time, so it is not in this demo.

## Gotchas

- **`ship.rules[].check` is what makes gate 4 a gate.** Without it gship can
  only say the rule names a ship action it cannot confirm, and the gate fails.
- **A skill provider is not run by gship.** `providers[].skill` (the
  playground's `conductor-second-review`) comes back as `needs-skill`; the agent
  runs the skill and hands the output to `gship review ingest`.
- **State is local.** `.gship/` lives in the worktree (the dotfiles
  `.gitignore` allowlist keeps it untracked; elsewhere add `.gship/` to
  `.gitignore`). `--evidence` points every verb at the same folder.
- **Agent detection is by environment** (`CLAUDECODE`, `GEMINI_CLI`,
  `CODEX_SANDBOX`, … or no terminal on stdin). `--by-user` is the user's word,
  quoted; it is written into `merge.json`.
- **`--race` needs a kernel with a 48-bit VMA**; on a Pi 5 run the suite without it.
