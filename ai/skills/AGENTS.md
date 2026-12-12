# ai/skills — shared agent skills

This directory holds **generic agent skills** (each a folder with a `SKILL.md`) that drive
Claude Code, Antigravity CLI (`agy`), and Grok Build (`grok`). `opt/scripts/system/sync-skills.sh` discovers every
`SKILL.md` here (and under `src/<tool>/`, `sdk/<tool>/skill/`) and links it into
`~/.claude/skills`, `~/.gemini/config/skills`, and `~/.grok/skills` — edit once, use it in each.
The Grok destination is the default and is skipped when `install.ai.grok` is false.

## Anatomy of a skill folder

```
ai/skills/<name>/
  SKILL.md            required — YAML frontmatter (name, description) + instructions
  evals/evals.json    recommended — the trigger/behavior eval corpus (see below)
  scripts/ references/ assets/   optional bundled resources
```

A tool can instead host its skill at `<tool>/skill/SKILL.md` (e.g. `sdk/gss/skill/`); the
skill is named after `<tool>` in that layout. New skills are typically authored with the
`skill-creator` skill and routed through the [`docs/mbo`](../../docs/mbo/AGENTS.md) pipeline
(the "A new skill" row of its task→workflow table).

## Evals are part of a skill (the requirement)

Every skill should ship an **`evals/evals.json`** in the `skill-creator` format — a corpus of
realistic trigger/behavior cases used to prove the skill activates and behaves correctly:

```json
{
  "skill_name": "<name>",
  "evals": [
    { "id": 1, "prompt": "a realistic user request", "expected_output": "what should happen", "assertions": [] }
  ]
}
```

- `skill_name` **must equal the skill folder name**.
- Each case needs a unique integer `id`, a non-empty `prompt`, and a non-empty `expected_output`.
- `assertions` (optional) make a case machine-gradable; without them a case is gradable only
  qualitatively.

### Two ways evals are exercised

1. **`make skill-evals`** → `opt/scripts/system/skill-eval.sh --check` — a **deterministic,
   no-model, CI-safe** validator. It walks **every** skill folder, validates each
   `evals/evals.json` that exists (JSON well-formed, `skill_name` matches, non-empty `evals`,
   unique ids, non-empty prompt/expected_output), and prints a **SKIP** line for any skill
   folder that has no corpus yet. Exit 0 when every present corpus is valid (skips are fine);
   exit 1 on an invalid corpus. This is the gate to keep corpora honest.
2. **The `skill-creator` eval loop** — the on-demand, **model-driven** behavioral grading
   (spawn with-skill vs baseline agents per case, grade, view accuracy/lift). This is where you
   actually measure whether the skill helps; it is **not** a deterministic make target.

> Validate before you commit a skill change: `make skill-evals`. A skill with no corpus is
> reported as SKIP — acceptable, but adding one is how the skill earns a regression signal.

## Feature-flagging a skill

A skill can be gated by a gff flag: add `gff: <flag>` under `metadata:` in its `SKILL.md` frontmatter
(`metadata:` with an indented `gff: ai.skill.delivery-workflow` in `deliver` and `land`; a top-level `gff:` breaks the Agent Skills spec that skill-creator validates) and declare the flag in
`.github/gff/features.yaml`. `sync-skills` then skips the skill, and removes the link it
made earlier, in `~/.claude/skills`, `~/.gemini/config/skills` and `~/.grok/skills` when the
flag is **exactly `false`**. `sync-skills` reads the flag from the `GFF_*` environment `install.sh` exports, or from `gff export` when run by hand. It fails open: no `gff` key, a file without frontmatter, a missing gff or flag, or any
other value links the skill as before. One log line is printed per skipped or removed skill.
A symlink into another checkout's `ai/skills`, `src` or `sdk` tree is removed too; other links are kept with a warning. `gff set <flag> false` then `sync-skills` (or `./install.sh`) takes the skill away on a host.

Per-directory docs rule: this dir has `AGENTS.md` + `CLAUDE.md → AGENTS.md`, linked from the
root `AGENTS.md` Repository Structure section.
