# `/shipit` SKILL.md → gship: what moves, what stays

Source: `ai/skills/shipit/SKILL.md` as of dotfiles PR #499 (340 lines). Each
section is either **replaced by a gship command** (the skill calls it and
reads its exit code / JSON) or **stays prose** (judgment the tool cannot make).
The skill itself is edited after #499 and the gship PR settle; this file is
the plan for that edit, not the edit.

## Section by section

| SKILL.md section | Verdict | gship call | What stays in the skill |
| :--- | :--- | :--- | :--- |
| Frontmatter, intro, entry table (`/shipit <goal>`, `land`, `--land`, `revert`, `init`) | stays prose, shorter | `init` row becomes `gship config init` | the five entries and "`--land` never merges on its own" |
| **Gate** (`gff enabled … ai.skill.delivery-workflow`) | stays prose (one line) | none; gff stays the gate | the one command and its exit meaning |
| **Configuration** table (17 keys, defaults) | replaced | `gship config check` (schema, defaults, presets, unknown keys) | one line: run it first; quote its findings in the report |
| **What the config cannot do** | replaced | `gship config check` exits 2 naming the key; `pkg/shipit` refuses and drops it | one line: "a refused key is reported, the rule stays" |
| **Configure (`/shipit init`)** | replaced | `gship config init` (from `AGENTS.md` and the `Makefile`, no questions, uncommitted) | none |
| **Ask a human only when** | stays prose | none | the three conditions and "never ask should I proceed" |
| Stage 1 **Design** | stays prose | `gship run start "<goal>"`, `gship brief design` | reading the area, cutting units, the plan in the PR body |
| Stage 2 **Build in a feature worker** | mostly prose | `gship brief build --run <id>`; sub-agents call `gship run update` at start and end | gss worker commands, disjoint units, when to fan out |
| Stage 3 **Write the checks before the fan-out** | stays prose | `gship brief test` puts the config's `checks` in every brief | deciding which rules become tests |
| Stage 4 **Validate by running it** | stays prose | `gship gates <PR> --only evidence` confirms evidence landed | running the real thing, screenshots |
| Stage 5 **Review** (a) native, (c) second, (d) PR body | replaced | `gship review run <PR> --stage native --wait`; `gship review run <PR> --stage second`; `gship review status <PR> --json` (`body_line`) | (b) verifying each finding against the code and fixing it, then `gship review triage …` |
| **Second review: providers** (rule, order, discovery, sizing) | replaced | `gship providers pick --author <family>`; `review run --stage second` splits under `max_prompt_kb`, runs parts in parallel, falls back, never the author's family, counts `max_calls_per_hour` | a skill provider (`needs-skill`): run the skill, then `gship review ingest` |
| Stages 6–8 intro (needs stage 5; user's word is the authorisation) | stays prose | none | the authorisation sentence |
| **The five gates** (1 reviews … 5 soak) | replaced | `gship gates <PR>` (`--only reviews,ci,evidence,extra,rules` before the merge; `--only shipped` after the ship; soak via `gship soak`) | fixing a red check that is in scope (reading `gh run view --log-failed`) |
| **Last known good: record before shipping** | replaced | `gship lkg record --pr <PR>`; `gship lkg show` | none |
| **Restore on any failure** | split | trigger: `gship soak tick` exit 3, a failed `gates --only shipped`; proof: `gship soak start` after the restore and compare with `gship lkg show` | running `revert.steps` (a new worker, the pin put back, checkpoint, queue) |
| **Then fix and try again** (`retry.max`) | split | `gship record fail` exits 1 once `retry.max` attempts are used | diagnosing and fixing in a new worker |
| **Record every failure** | replaced | `gship record fail <PR> --gate G [--check N] [--fix path] < log`; `gship record stamp --event restored\|fixed\|reshipped`; `gship record check <PR>` proves the failing check passes at every soak tick | none |
| **`/shipit revert <PR>`** | split | `gship lkg show --pr <PR>`; proof by `gship soak start` | the restore itself |
| **6. Prepare to merge** (rebase, checks, queue, approval token, merged/restack) | mostly replaced | `gship merge <PR> --by-user "<words>"` (gates + `merge.require` + `merge.who` + the configured merge); `--dry-run` first | rebase/restack with gss; the approval-token handshake (operator's token) |
| **7. Ship** | stays prose | `gship gates <PR> --only shipped` closes the stage | running the ship skill/command named by the matching rule |
| **8. Verify what shipped** | split | `gship soak start\|tick\|status <PR>` (`delay_seconds` feeds `ScheduleWakeup`) | the browser interaction and screenshot; the marker grep if not a `verify.run` signal |
| **Sub-agents: right model, right job** | replaced | `gship models` (the table in effect vs defaults), `gship brief <stage>` (generated brief) | the rule "a sub-agent's report is a claim: re-check the one fact that matters" |
| **Hazards that hold in any repo** | stays prose, shorter | `gship brief` copies the config's `hazards` into every brief | the five lines (privacy hook, pkill, stale main, stacked PRs, one gss command at a time) |
| **The report** | stays prose | evidence from `gship gates --json`, `gship review status --json`, `gship soak status --json`, `gship cost --json`, `gship status` | the six-part shape and "no should, no likely" |

New in gship, not in today's skill: the run ledger (`gship run`, `gship status
--since 10m` for the periodic status line), `gship cost` with `budget:` and
tuning suggestions, solo/team profiles and `merge.require`.

## Target outline of the slimmed skill (about 55 lines of body)

```markdown
---
name: shipit
description: (unchanged)
metadata: { gff: ai.skill.delivery-workflow }
---

# shipit — the eight-stage delivery workflow

Entries: /shipit <goal> (1-5) · /shipit land <PR> (6-8, on the user's word for this PR)
· /shipit <goal> --land · /shipit revert <PR> · /shipit init (= gship config init).

Gate: gff enabled --source com.github.sfc-gh-eraigosa.dotfiles ai.skill.delivery-workflow
(exit 1 = off: say so and stop). Then `gship config check`: exit 2 names a refused key;
report it, the rule stays. gship does the mechanics; this file is the judgment.

## Ask a human only when
- outward-facing or irreversible and not yet authorised here (merge, deploy, paid calls, deleting)
- a credential or access is missing
- two readings of the goal give materially different work
Otherwise pick the default, say which in one line, go on. Never "should I proceed?".

## Stages (each sub-agent: `gship brief <stage> --run <id>`; it calls `gship run update`)
1. Design — `gship run start "<goal>"`; read the area, write the plan as the PR body's first lines.
2. Build — a gss feature worker; disjoint units; fan out at three or more.
3. Test — turn every rule into a test before the fan-out; the config's checks pass.
4. Validate — run the real thing; evidence where the config says (`gship gates <PR> --only evidence`).
5. Review — `gship review run <PR> --stage native --wait`, then `--stage second`;
   verify each finding against the code, fix the real ones, `gship review triage`;
   put each record's body_line in the PR body. Leave it a draft; report.
6. Merge (only on the user's word for this PR) — rebase if behind; `gship lkg record --pr <PR>`;
   `gship merge <PR> --by-user "<their words>"`; approval token: hand the operator the command.
7. Ship — run the matching ship rule's skill or command; `gship gates <PR> --only shipped`.
8. Verify — the browser check with a screenshot; `gship soak start <PR>`, then
   `gship soak tick <PR>` at each `ScheduleWakeup(delay_seconds)`.
   Exit 3 or a failed gate: restore first (revert.steps), `gship record fail`, fix in a new
   worker, retry; `gship record check <PR>` must say proven. Exit 1 from record fail: stop and ask.

Status: every tick, `gship status --since 10m`; post one line only when it changed.

## Sub-agents
`gship models` is the table (cheap for survey/status/writing, a thinking model for reviews
and hard code). A sub-agent's report is a claim: re-check the one fact that matters.

## Hazards
privacy hook (reword, never skip) · pkill -f kills your shell · a new worker starts from a
stale main: fetch and rebase · stacked PRs: rebase --onto, then restack · one gss command at a time.

## The report
1 Result · 2 Evidence (gship gates/review status/soak status/cost --json, one line per gate)
· 3 Features · 4 Config (gship config check line) · 5 Decisions or blockers · 6 PR URLs.
No should, no likely, no padding.
```

## Notes for the skill edit

- `review.native` in #499's example carries `command` and `after`; gship adds
  `run` (the headless command, default `claude -p --model <model>`), and reads
  model and effort from `models.native-review`, as the example's comment says.
- gship adds `ship.rules[].check`, `verify.run`, `verify.base_url`, and
  `{name, run, stable}` entries in `revert.last_known_good`. Without a
  `check`, gate 4 can only report that it cannot confirm the artifact.
- #499 writes `merge.require` as `checks`, `up_to_date`,
  `no_unresolved_threads`, `approvals: 1`, `labels: [..]`, `no_p0_alert:
  "<command>"`; gship reads exactly those (dashes also accepted).
- `budget.warn` / `budget.stop` take `80%` or `0.8`; `status.every` is read.
