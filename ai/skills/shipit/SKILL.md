---
name: shipit
description: Take a goal from idea to a reviewed PR, and on the user's word take that PR to merged, shipped and verified live, with a revert if the live check fails. One workflow in eight stages (design, build, test, validate, review and second review, prepare to merge, ship, verify), shaped per repo by an optional .shipit.yaml and run through the gship tool. Use when the user types /shipit followed by a goal ("/shipit add a section on X"), /shipit land <PR> ("merge it and ship it", "land it", "deploy and validate"), /shipit revert <PR>, /shipit init, or asks for a feature to be built and reviewed in one pass. Merging and deploying run only on the user's explicit word for that PR.
metadata:
  gff: ai.skill.delivery-workflow
---

# shipit — the eight-stage delivery workflow

Entries: `/shipit <goal>` (stages 1-5, stops at a reviewed draft PR) · `/shipit land <PR>` (6-8: merged,
shipped, verified live or reverted) · `/shipit <goal> --land` (1-5, then 6-8 **only after the user's word for
that PR**; "looks great" is not that word) · `/shipit revert <PR>` (restore the recorded last known good and
prove it) · `/shipit init` (= `gship config init`, uncommitted).

**Gate.** `gff enabled --source com.github.sfc-gh-eraigosa.dotfiles ai.skill.delivery-workflow`; exit 1 = off:
say so and stop. Then `gship config check`: exit 2 names a refused key; report it, the rule stays. If `gship`
is not installed, say so and stop. `gship` does the mechanics; this file is the judgment. Config is
`.shipit.yaml` (or `.claude/shipit.yaml`); `shipit.example.yaml` next to this file is the commented reference.

## Ask a human only when
- the action is outward-facing or irreversible and not yet authorised here (merge, deploy, paid calls, deleting)
- a credential or access is missing
- two readings of the goal give materially different work

Otherwise pick the default, say which in one line, go on. Never "should I proceed?".

## Stages
Each sub-agent gets `gship brief <stage> --run <id>` and calls `gship run update` at start and end.

1. **Design** — `gship run start "<goal>"`. Read the area, cut units, write the plan as the PR body's first lines.
2. **Build** — in a gss feature worker (never the main checkout); disjoint units; fan out at three or more.
3. **Test** — turn each rule into a test before the fan-out; the config's `checks` pass.
4. **Validate** — run the real thing; evidence lands where the config says (`gship gates <PR> --only evidence`).
5. **Review** — `gship review run <PR> --stage native --wait`, then `--stage second` (never the author's family;
   a `needs-skill` provider: run its skill, then `gship review ingest`). Verify each finding against the code,
   fix the real ones, `gship review triage`. Put each record's `body_line` in the PR body. Leave it a draft; report.
6. **Merge** (only on the user's word for this PR) — rebase if behind; `gship lkg record --pr <PR>`;
   `gship merge <PR> --by-user "<their words>"` (`--dry-run` first). The approval token is the operator's: hand
   them the command.
7. **Ship** — run the skill or command the matching `ship` rule names; close with `gship gates <PR> --only shipped`.
8. **Verify** — the real check, with a screenshot; then `gship soak start <PR>` and `gship soak tick <PR>` at each
   `ScheduleWakeup(delay_seconds)`. Post one status line per tick, only when `gship status --since 10m` changed.

## When something goes wrong
Exit 3 from a soak tick, or a failed `gship gates <PR> --only shipped`: **restore first** (the config's
`revert.steps`, in a new worker; `gship lkg show` is the target), then `gship record fail <PR> --gate G < log`,
fix in a new worker, ship again. `gship record check <PR>` must say proven before it counts as fixed. Exit 1 from
`record fail` means `retry.max` is spent: stop and ask. For `revert <PR>` only the restore runs, proved by
`gship soak start`.

## Gates (`gship gates <PR>`)
reviews · ci · evidence · built (the artifact is what the ship rule says) · soak. The order and the
non-waivable rules (native review, user-approved agent merges, hooks, the gff gate, retry cap) are the tool's;
a red check in scope is fixed from `gh run view --log-failed`, not waived.

## Sub-agents
`gship models` is the table: cheap models for survey, status and writing; a thinking model for reviews and hard
code. A sub-agent's report is a claim: re-check the one fact that matters.

## Hazards
Privacy hook blocks: reword, never skip · `pkill -f` kills your shell · a new worker starts from a stale main:
fetch and rebase · stacked PRs: `rebase --onto`, then restack · one gss command at a time.

## The report
1 Result · 2 Evidence (`gship gates/review status/soak status/cost --json`, one line per gate) · 3 Features ·
4 Config (the `gship config check` line) · 5 Decisions or blockers · 6 PR URLs. No "should", no "likely".
