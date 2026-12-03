# grok-cli — spec

- **Slug:** grok-cli
- **Date:** 2026-11-29
- **Status:** Draft (awaiting operator approval)
- **Relates to:** issue #488 / PR #489 / plan `../plans/grok-cli.md`

## 1. Goal

`grok` — xAI's **Grok Build** terminal coding agent — is provisioned by this repo with the same
shape as Claude Code and Antigravity (`agy`): one `install.sh` run installs the binary, wires the
safety/privacy guards, shared skills, plugins and MCP servers, the shell helpers and the `gsl`
status line, on **every platform we run**: Raspberry Pi, NVIDIA Jetson, DGX Spark (all aarch64
Linux), macOS, WSL2 and native Windows. Every part is behind a **gff flag** (the three install-level flags default on, fail-open; `gff set … false` skips — see §10).

## 2. Use cases

| # | Actor / trigger | Flow | Acceptance |
| :-- | :-- | :-- | :-- |
| UC1 | Operator runs `install.sh` on a fresh Pi / Jetson / Spark / macOS / WSL host | Binary installed, config + guards + skills + plugins + status line provisioned, no prompts beyond the existing front-loaded ones | `grok --version` prints a dotted version; `grok-config doctor` exits 0; `grok inspect` lists the repo skills and the guard hooks |
| UC2 | Operator re-runs `install.sh` | Idempotent: updates the binary, repairs a truncated one, re-merges the forced config, never clobbers host-owned fields (auth, model, theme) | second run changes nothing but the version; a 0-byte `grok` is reinstalled |
| UC3 | Operator turns a part off on one host (`gff set install.ai.grok false`, `ai.grok.statusline false`, `ai.plugin.<name> false`…) | That block is skipped / disabled; nothing is uninstalled | each flag has a skip-message test and a "flag on again restores" test |
| UC4 | A grok session tries `rm -rf $HOME`, or writes a secret into a tracked file | `safety_guard.sh` / `privacy_guard.sh` deny it (exit 2) | same deny corpus as Claude/agy passes through the grok adapter; guards fire **once** per tool call |
| UC5 | A skill under `ai/skills/` or `src/` | `sync-skills` links it into `~/.grok/skills`; it shows as `/<skill>` in grok | `grok inspect` lists every synced skill |
| UC6 | A plugin row in `ai/plugins.yaml` | `sync-plugins` installs + enables it for grok (`grok:` block), ensure-only; its MCP servers load | `grok plugin list` shows it; `ai.mcp.<server>` false denies that server in grok too |
| UC7 | Operator opens grok | The `gsl` powerline status line renders from grok's status-line payload | `gsl` renders model, cwd, branch, context % from a captured grok payload fixture; degrades to one plain line on empty stdin |
| UC8 | Windows desktop deploy | Native `grok` installed with x.ai's `install.ps1` from the Desktop deploy scripts | `grok --version` in PowerShell; flag `install.ai.grok-windows` off skips it |

## 3. Architecture

Mirrors the Claude/agy layout; each unit is independently testable.

| Unit | Path | Mirrors |
| :-- | :-- | :-- |
| Installer | `opt/scripts/system/grok_install.sh` | `claude_install.sh` / `antigravity_install.sh` |
| Config provisioner | `opt/scripts/system/install_grok_skills.sh` | `install_claude_skills.sh` |
| Config template + forced subset | `ai/grok/config.toml.template`, `ai/grok/requirements.toml` (or forced-merge, see §7 spike) | `settings.json.template` + `settings.forced.json` |
| Hook adapter | `ai/hooks/grok_adapter.sh` (+ `_test.sh`) | `antigravity_adapter.sh` |
| Hook wiring | `ai/grok/hooks.json.template` → `~/.grok/hooks/guards.json` | `hooks.json.template` |
| Shell helpers | `ai/grok/aliases.sh` → `~/.config/grok/aliases.sh` | `ai/claude/aliases.sh` |
| Skills | `sync-skills.sh` gains `~/.grok/skills` | one linker for all assistants |
| Plugins + MCP | `ai/plugins.yaml` `grok:` blocks + a grok section in `sync-plugins.sh` | existing claude/antigravity sections |
| Status line | `~/.grok/statusline.sh` shim + `gsl` payload adapter (`sdk/gsl/internal/payload`) | `statusline-command.sh` |
| Windows | `opt/Desktop/Apps/scripts/install-grok.ps1` + `apps.json`/`setup-apps.ps1` hook | other Desktop installers |
| Sanity check | `ai/grok/scripts/sanity_check.sh` | `ai/claude/scripts/sanity_check.sh` |
| Flags | `.github/gff/features.yaml` | existing `install.ai.*` / `ai.*` |

**Decided (operator, 2026-11-29):**
1. **Hooks:** own `~/.grok/hooks/` (copied, not symlinked) and switch off grok's Claude-hook
   compatibility so a guard never runs twice. Works with no Claude install.
2. **Windows:** WSL gets the Linux install; the Windows host gets `install.ps1` via the Desktop
   deploy, each behind its own flag.

**Platform install matrix** (xAI docs: macOS and Linux, x86_64 and arm64; Windows PowerShell):

| Host | Arch | Path |
| :-- | :-- | :-- |
| Raspberry Pi | aarch64 | `curl -fsSL https://x.ai/cli/install.sh \| bash` |
| Jetson (Orin / Nano) | aarch64 | same; **old-glibc Nano images may need the npm fallback** — verified per host, not assumed |
| DGX Spark | aarch64 | same |
| macOS | arm64 / x86_64 | same (no brew cask documented) |
| WSL2 | x86_64 / arm64 | same, Linux path |
| Windows | x86_64 | `irm https://x.ai/cli/install.ps1 \| iex` via Desktop deploy |
| Fallback (any) | — | `npm install -g @xai-official/grok` (documented on xAI's enterprise page) via the nvm path `claude_install.sh` uses |

**Config model.** Grok config is TOML at `~/.grok/config.toml` (user), `.grok/config.toml`
(project, only `[mcp_servers]`/`[plugins]`/`[permission]`), with a pinned `requirements.toml`
layer. Host-owned fields (auth, model, theme) are preserved; the repo's forced subset (hooks wiring
lives in `~/.grok/hooks/*.json`; `[permission]` deny/ask; `[ui.status_line]`) is re-applied on
every run, same policy as `apply-forced-settings.sh`.

## 4. Behavior / features

- **F1 install** (all platforms, idempotent, health-checked, forced reinstall of a truncated binary).
- **F2 single canonical binary**; `grok-config doctor` reports which `grok` wins on PATH and flags duplicates / empty / no-version binaries.
- **F3 config provisioning**: seed from template once; forced subset merged every run; `.bak` once.
- **F4 guards**: `grok_adapter.sh` translates grok's PreToolUse stdin (`toolName`, `toolInput`, camelCase) to the shared guard contract and relays exit 2 as deny; fails to `ask`/deny-safe, never to silent allow on a missing `jq`.
- **F5 skills**: shared `SKILL.md` folders linked into `~/.grok/skills`.
- **F6 plugins**: `grok:` rows in `plugins.yaml`; ensure-only; `ai.plugin.<name>` / `ai.mcp.<server>` / `ai.connectors.*` flags apply to grok as they do to Claude.
- **F7 aliases**: `grok` wrapper (tmux anchor) and `grok-config yolo on|off|doctor` — the *same minimal surface* as Claude minus `remote` (no grok equivalent).
- **F8 gsl**: grok payload recognised; status line wired through `[ui.status_line]`.
- **F9 gff flags** (all `boolDefault: true`): `install.ai.grok` (installer + config), `install.ai.grok-windows` (native Windows), `ai.grok.hooks`, `ai.grok.plugins`, `ai.grok.statusline`; skills ride `install.ai.skills`; per-plugin/MCP flags are the existing `ai.plugin.*` / `ai.mcp.*`.
- **F10 Windows**: native install through the Desktop deploy.
- **F11 docs**: `ai/grok/AGENTS.md` + `CLAUDE.md` symlink, root + `ai/AGENTS.md` links, `docs/ai-plugins.md` grok section, `.gitignore` allowlist rules.

## 5. Evaluation criteria (per feature)

| Feature | Fires | Must-not-fire | Edge | Pass |
| :-- | :-- | :-- | :-- | :-- |
| F1 | no `grok` on PATH → installer runs the platform path | flag off → no network call | `uname -m` aarch64/x86_64/arm64 per host; no `curl` → clear error | stubbed `curl` test per platform; live matrix evidence per host |
| F1 repair | 0-byte `grok` → forced reinstall | healthy binary → no reinstall | dangling symlink | `grok_binary_healthy` unit test |
| F3 | first run seeds; every run merges forced | host fields (auth/model) overwritten | pre-existing file → `.bak` once; legacy symlink | idempotence test: run twice, `diff` empty |
| F4 | `rm -rf $HOME` → exit 2 | `ls` → exit 0 | missing `jq` → ask, malformed payload → ask | the shared deny/allow corpus re-run through the adapter |
| F4 once | one guard run per tool call | Claude-compat hooks also run | Claude installed on same host | counter-hook test: exactly one invocation |
| F5/F6 | skill/plugin appears in `grok inspect` | un-flagged plugin installed | `ai.plugin.x` false → disabled, not removed | dry-run + stub tests mirroring `sync-plugins_test.sh` |
| F7 | `grok` inside tmux anchors the pane | `grok -p` gets yolo/remote noise | zsh and bash 3.2 | `aliases_test.sh` |
| F8 | grok payload renders segments | claude/agy payload regress | empty / invalid stdin, missing fields | golden fixtures from a **real** captured payload |
| F9 | each flag skip-message + restore | any flag default false | `gff` schema validate | `gff lint` + install_test cases |
| F10 | PowerShell install runs | non-Windows | already installed | Pester-less script test + live Windows evidence |

## 6. Verification harness

- Hermetic shell tests (stubbed `curl`, `uname`, `npm`, `grok`) wired into the existing
  `make test`/shell-lint gates; `make lint-portability` (bash 3.2 + BSD coreutils clean).
- `go test -race` and the ≥60% gate for the `sdk/gsl` payload change.
- Docker CI image: `grok_install.sh` health check on the amd64 image (no network install in CI
  beyond what the Dockerfile tiering rule allows — read `docker/AGENTS.md` first).
- **Live matrix (human-evidenced):** one evidence row per host class — Pi, Jetson, Spark, macOS,
  WSL, native Windows — `grok --version`, `grok inspect`, one guard deny, one status-line render.
- `make skill-evals`, `make security`, `make lint-shell`.

## 7. Prerequisites / dependencies — and the research spike

Docs were read from docs.x.ai but **no `grok` binary has been run** (not installed on the planning
host). Task 1 is a **spike on a real host** that turns these documented-silent items into recorded
facts (fixtures, not guesses) before any dependent code is written:

1. Where the x.ai installer puts the binary; whether it verifies a checksum; uninstall path.
2. Exact PreToolUse stdin payload and tool names (`toolName` values for shell/edit/write).
3. The env var or config key that disables Claude-hook compatibility (`GROK_CLAUDE_*_ENABLED` — exact name).
4. Whether `config.toml`/`requirements.toml` can carry the forced subset, and a TOML-safe merge tool (`yq -p toml`, else a managed block).
5. `grok plugin install|marketplace add` argument syntax; whether `.claude-plugin` marketplaces work as the docs claim.
6. Whether the status-line command may emit ANSI / multi-line, its timeout, the real payload (docs conflict: `cwd` vs `workspace.current_dir`).
7. Custom slash-command location (`~/.agents/commands/`? ), else commands become skills.
8. Whether the binary runs on each Jetson image (glibc), else npm fallback.

`jq`, `yq`, `curl`, `node`/nvm — already provisioned by `install.sh`. Needs a SuperGrok subscription
or `XAI_API_KEY` for any live test (auth is never stored by the repo).

## 8. Out of scope (and why)

- **AI teams → grok subagents** (`~/.grok/agents/`): file format undocumented; follow-up objective once the spike shows it.
- **`grok-config remote`**: no grok equivalent of `--remote-control`.
- Grok's own `grok import` from Claude Code: unrelated to provisioning.
- Storing or syncing grok credentials: never.

## 9. Rollback

Every block is flag-gated (`gff set install.ai.grok false`). Nothing is uninstalled by a flag; the
binary's uninstall steps are spike item 1 (the docs name none) and will be recorded in `ai/grok/AGENTS.md`. Config
changes are `.bak`-backed once; deployed copies under `~/.grok/` are overwritten on re-run, so
revert = revert the repo commit and re-run `install.sh` from the main checkout.

## 10. Amendments after the Task 1 spike and build (2026-11-30)

Reality, observed on a real grok 1.0.92 (aarch64) and from the user guide it ships
(`plans/grok-cli/evidence/spike/FINDINGS.md`), changed these decisions:

| Was | Now | Why |
| :-- | :-- | :-- |
| One flag `install.ai.grok` for binary + config | **`install.tools.grok`** (binary, deps phase) + **`install.ai.grok`** (config, config phase) | `docker/AGENTS.md` three-tier rule: a downloaded CLI is a cached deps-layer step; repo-content is config. Precedent: `install.tools.herdr` / `-integrations`. |
| `install.ai.grok-windows` | **`install.windows.grok`** | The WSLENV bridge only exports `GFF_INSTALL_WINDOWS_*`; the old name would never reach PowerShell. |
| `curl … \| bash` of xAI's installer | download to a file, run with **`SHELL=/bin/false`** | The installer appends to `~/.zshrc`/`~/.bashrc` **through symlinks into this checkout**. No checksum exists upstream. |
| Forced subset via `requirements.toml` | merged into `config.toml` with `yq` (`apply-forced-toml.sh`) | An unsigned `requirements.toml` loads as the user's own, not enforced. |
| gsl payload adapter | **no parser change**; explicit `GSL_TOOL=grok` from the shim | The payload already parses as Claude's; it has no self-identifying key, so host detection must be explicit. |
| Health via `grok doctor` / subcommands | **`--version` only** | Every other grok subcommand refuses to run signed out. |
| `grok_adapter.sh` possibly unnecessary | still needed (thin) | Grok sends snake_case aliases but its tool *names* differ (`run_terminal_command`, `search_replace`). |
| Plugin/MCP via CLI only | plugin verbs need sign-in; **MCP on/off written to `disabled_mcp_servers`** | Works signed out; recorded so a flag turned back on undoes only our entries. |
| herdr integration for grok was out of scope | `install.sh` runs `herdr integration install grok` after the binary and `~/.grok` exist | herdr ships that integration (`HERDR_INTEGRATIONS` includes `grok`). It is a SessionStart hook, not a row in `ai/herdr/plugins.tsv`. |

**Default OFF (operator decision, 2026-11-30):** `install.tools.grok`, `install.ai.grok` and
`install.windows.grok` were `boolDefault: false`, gated with the fail-closed `gff_opt_in` / `Test-GffOptIn`
(unset flag, missing `gff`, or any value but exactly `true` skipped). The feature shipped dark so the
owner could enable and test it per host (`gff set install.ai.grok true`).

**Default ON (operator decision, 2026-12-03):** those three flags are `boolDefault: true`, gated with
the fail-open `gff_on` / `Test-GffOn` (only an exact `false` skips; an unset flag or a missing `gff`
installs grok). `gff set install.tools.grok false`, `gff set install.ai.grok false`, or
`gff set install.windows.grok false` still skips that part. The sync-skills `~/.grok/skills` link and
the grok section of sync-plugins follow `install.ai.grok`; `ai.grok.*` sub-flags stay default on
inside it. This restores the "every flag default on" goal in §1 for the install-level flags. Hosts
that already set a flag keep that value.

Known gaps, stated rather than hidden: native-Windows config (only the binary is installed there);
the Windows script is **unexecuted** (no PowerShell on the build host); the gsl fixture is
**doc-derived, not a live capture**; `name@marketplace` plugin ids and `search_replace` input keys
are unconfirmed until a signed-in run. The `gsl` `mcp` segment still reads `claude mcp list`.

