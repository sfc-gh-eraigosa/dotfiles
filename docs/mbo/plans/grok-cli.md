# grok-cli — implementation plan

- **Slug:** grok-cli
- **Date:** 2026-11-29
- **Status:** Draft
- **Relates to:** spec `../specs/grok-cli.md` · issue #488 · PR #489

## 1. Summary & verdict

Provision xAI's Grok Build (`grok`) the way Claude and `agy` are provisioned: installer, config +
forced subset, guard hooks via an adapter, shared skills, plugins/MCP, shell helpers, `gsl`, Windows
deploy, all gff-flagged (the three install-level flags default on as of 2026-12-03, fail-open; they were opt-in from 2026-11-30 — see spec §10). **Sequential single PR by default**; §6.1 gives the leaf cut if
the operator chooses a breakout. Task 1 is a spike: the docs are silent on eight items the design
depends on (spec §7), so no dependent task starts before its fixture exists.

## 2. File inventory

| Path | Purpose | Implements |
| :-- | :-- | :-- |
| `docs/mbo/plans/grok-cli/evidence/spike/*` | Recorded facts from a real `grok` (payloads, `--help`, install layout) | spec §7 |
| `opt/scripts/system/grok_install.sh` + `_test.sh` | Platform install, update, health check, forced reinstall, npm fallback | F1, F2 |
| `ai/grok/config.toml.template`, `ai/grok/requirements.toml` or merge script | Seed + forced subset | F3 |
| `opt/scripts/system/install_grok_skills.sh` + `_test.sh` | Config, hooks, aliases, statusline shim provisioning | F3–F5, F7 |
| `ai/hooks/grok_adapter.sh` + `_test.sh` | Payload translation for the shared guards | F4 |
| `ai/grok/hooks.json.template` | Hook wiring → `~/.grok/hooks/guards.json` | F4 |
| `ai/grok/aliases.sh` + `aliases_test.sh` | `grok` wrapper, `grok-config` | F7 |
| `ai/grok/statusline-command.sh` | gsl shim | F8 |
| `ai/grok/scripts/sanity_check.sh` | Post-install checks | UC1 |
| `ai/grok/AGENTS.md` + `CLAUDE.md` → symlink | Agent docs | F11 |
| `opt/scripts/system/sync-skills.sh` | add `~/.grok/skills` dest | F5 |
| `ai/plugins.yaml`, `opt/scripts/system/sync-plugins.sh` (+test) | `grok:` rows + section | F6 |
| `sdk/gsl/cmd/statusline.go` + tests, `internal/payload/testdata/grok_doc.json` | `GSL_TOOL=grok` host + doc-derived fixture | F8 |
| `opt/Desktop/Apps/scripts/install-grok.ps1`, `setup-apps.ps1`/`apps.json` | native Windows | F10 |
| `.github/gff/features.yaml` | flags (§3) | F9 |
| `install.sh`, `install_test.sh` | call sites + skip messages | F1, F9 |
| `opt/profiles/.zshrc`, `.bashrc` | source `~/.config/grok/aliases.sh` | F7 |
| `docker/Dockerfile` (only if the tiering rule allows) | sanity-check call | verify |
| `AGENTS.md`, `ai/AGENTS.md`, `docs/ai-plugins.md`, `.gitignore` | docs + allowlist | F11 |

## 3. Interface contracts

**gff flags** (all `boolDefault: true`; see spec §10 for why this differs from the first draft):
`install.tools.grok` — the binary (deps phase) · `install.ai.grok` — configuration (config phase) · `install.windows.grok` — native Windows ·
`ai.grok.hooks` — guard wiring · `ai.grok.plugins` — the grok section of sync-plugins ·
`ai.grok.statusline` — gsl wiring. Existing `install.ai.skills`, `ai.plugin.<name>`, `ai.mcp.<server>`
apply unchanged. Every `gff_on` has a `gff_skip_msg` else-branch (existing convention).

**`grok_adapter.sh <guard>...`** — stdin: grok PreToolUse JSON (`hookEventName`, `toolName`,
`toolInput`, `cwd`); stdout/exit: exit 0 allow, exit 2 deny with reason on stderr (also accepts the
guards' exit 3 = ask where grok has an ask path; shape fixed by the Task 1 spike). Guards resolve
relative to the adapter's own dir (copied side by side into `~/.grok/hooks/`).

**Hook wiring** (`~/.grok/hooks/guards.json`, `__HOME__` rendered at install):
`{"hooks":{"PreToolUse":[{"matcher":"<shell|edit|write tool names from spike>","hooks":[{"type":"command","command":"__HOME__/.grok/hooks/grok_adapter.sh safety_guard.sh privacy_guard.sh","timeout":10}]}]}}`

**Claude-compat off:** the exact switch from spike item 3, set in `ai/grok/aliases.sh` (env) and/or
`config.toml`, whichever the spike proves actually stops `.claude/settings.json` hooks.

**Installer functions:** `detect_platform` → `macos|wsl|linux`; `grok_binary_healthy <path>`;
`install_via_script`; `install_via_npm` (fallback); `resolve_canonical_grok`;
`cleanup_conflicting_installs`. `main` only when executed directly (testable by sourcing).

**gsl:** no parser change — grok's payload already decodes with the Claude struct. `deriveToolCtx` honours `GSL_TOOL=grok`
(exported by `ai/grok/statusline-command.sh`) first; grok gets no Claude usage link and never reads `~/.claude/settings.json`.

## 4. TDD build order

Each task: write the failing test → run RED → implement → run GREEN → verify → commit → ledger.
Evidence (`tee`, dated, append-only) goes to `plans/grok-cli/evidence/<task>/`.

1. **Spike (real host).** Install `grok` on this Pi; capture spec §7 items 1–7 as fixtures. Item 8 (Jetson glibc) needs a Jetson and is
   deferred to Task 13's live matrix. *Done-when:* items 1–7 each have an evidence file or an explicit
   "silent — decision: X" line; item 8 is listed as deferred; plan amended where reality differs.
2. **gff flags.** Add the five flags + `install_test.sh` skip-message cases. *Done-when:* `gff lint` and `install_test.sh` green.
3. **Installer** `grok_install.sh` (+ stub tests per platform/arch, truncated-binary repair, flag off). *Done-when:* `_test.sh` green incl. `uname -m` aarch64/x86_64/arm64 and no-curl cases; `make lint-portability`.
4. **Hook adapter** (+ wiring template): shared deny/allow corpus through the adapter; once-only test with Claude compat off. *Done-when:* corpus parity with `antigravity_adapter_test.sh`.
5. **Config provisioner** `install_grok_skills.sh`: seed, forced merge, `.bak`, idempotence, hooks copy, flag gates. *Done-when:* run-twice `diff` empty; host `auth`/model preserved.
6. **Skills dest** in `sync-skills.sh` + `grok inspect` check. *Done-when:* every discovered skill linked; existing sync-skills tests unchanged.
7. **Plugins + MCP**: `grok:` rows, `sync-plugins.sh` grok section, flags honoured, dry-run output. *Done-when:* extended `sync-plugins_test.sh` green; `ai.mcp.*` false denies in grok.
8. **Aliases** + `grok-config doctor`; profile sourcing; `aliases_test.sh` under bash 3.2 and zsh. *Done-when:* green; `lint-portability` clean.
9. **gsl**: fixture from the Task 1 real payload, `payload.FromGrok`, `--engine grok`, shim, `[ui.status_line]` wiring. *Done-when:* `go test -race ./...` ≥60%, golden render, empty-stdin degrade, `ai.grok.statusline` flag.
10. **Windows**: `install-grok.ps1`, `apps.json` hook, `install.ai.grok-windows`. *Done-when:* script test + live Windows evidence (operator-run; UAC prompts are the existing consolidated-elevation flow — never run `install.sh` backgrounded).
11. **Wire `install.sh`**, sanity check, Dockerfile (if allowed), profiles. *Done-when:* `install_test.sh` + `sanity_check.sh` green.
12. **Docs + allowlist**: `ai/grok/AGENTS.md` (+ symlink), root/`ai` links, `docs/ai-plugins.md`, `.gitignore` `!`-rules (verify with `git status`/`git check-ignore`). *Done-when:* new files all visible to `git status`.
13. **Live matrix + closeout:** Pi, Jetson, Spark, macOS, WSL, Windows evidence rows; `make security`, `make skill-evals`, `make lint-shell`, `gff lint`. *Done-when:* TRACKING §3 stop condition fully ticked.

## 5. Verification mapping

| Spec rule | Test |
| :-- | :-- |
| F1 per-platform, no-network when off | `grok_install_test.sh::{pi,jetson,spark,macos,wsl,flag_off,no_curl}` |
| F1 repair | `grok_install_test.sh::truncated_binary` |
| F2 canonical binary / doctor | `grok_install_test.sh::{duplicates,empty_binary}`; `ai/grok/aliases_test.sh::doctor` |
| F3 idempotence / host fields | `install_grok_skills_test.sh::{idempotent,preserves_host,bak_once}` |
| F4 deny/allow, once-only | `grok_adapter_test.sh::{corpus_deny,corpus_allow,no_jq_asks,single_invocation}` |
| F5 | `sync-skills` test + `grok inspect` evidence |
| F6 | `sync-plugins_test.sh::grok_*` |
| F7 | `ai/grok/aliases_test.sh` |
| F8 | `sdk/gsl/.../payload_grok_test.go`, `statusline_grok_test.go` |
| F9 | `install_test.sh::grok_flags`, `gff validate` |
| F10 | `install-grok.ps1` script test + Windows evidence |
| F11 docs | every new file visible to `git status --short`; `make check-legacy-paths`; link check |

## 6. Integration & rollout

Land as one PR from a `gss feature` worker; operator runs `install.sh` from the main checkout only
(never a worktree), per host, evidence per host class. Roll out Pi (this host) first, then Spark,
Jetson, macOS, WSL, Windows.

### 6.1 Build leaves / DAG (only if the operator chooses a breakout; default is sequential)

| Leaf | Owns (paths) | Consumes | `done-when` gate | Blocking? |
| :-- | :-- | :-- | :-- | :-- |
| spike | `plans/grok-cli/evidence/spike/**` | — | every §7 item recorded | yes (base) |
| flags | `.github/gff/features.yaml`, `install_test.sh` flag cases | spike | gff lint | yes (base) |
| install | `grok_install.sh` + test | flags | `_test.sh` green | no |
| guards | `grok_adapter.sh`, hooks template + tests | spike | corpus parity | no |
| config | `install_grok_skills.sh`, `ai/grok/config*` | spike, guards | idempotence | no |
| skills | `opt/scripts/system/sync-skills.sh` | spike, flags | existing sync-skills tests + `~/.grok/skills` link test | no |
| plugins | `plugins.yaml`, `sync-plugins.sh` | spike, flags | extended test | no |
| gsl | `sdk/gsl/**` grok payload, shim | spike, flags | `go test -race` ≥60% | no |
| windows | `opt/Desktop/Apps/scripts/**` | flags | script test + evidence | no |
| wire+docs | `install.sh`, profiles, docs, `.gitignore`, aliases | all | install_test + sanity | no (last) |

Overlap risk: `install.sh`, `features.yaml`, `sync-skills.sh` — owned by one leaf each, which is why
"wire+docs" is last and single. When in doubt, don't break out: the shared files make this a
mostly-serial change.

## 7. Validation & evidence

Coverage: `sdk/gsl` ≥60% (repo gate); shell units each carry a hermetic `_test.sh`. Evidence tree
`plans/grok-cli/evidence/<task>/` with dated, append-only `tee` output committed with each task;
`evidence/live/<host>.md` for the platform matrix. A feature without captured evidence is not done.

> Produced via `superpowers:writing-plans`. Execute with `superpowers:executing-plans`, TDD throughout.
