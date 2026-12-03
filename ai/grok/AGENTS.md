# Grok Build CLI (grok) Configuration

Assistant-specific config for **Grok Build** — xAI's terminal coding agent (`grok`).
Provisioned into the home directory by `opt/scripts/system/install_grok_skills.sh`;
the binary is installed by `opt/scripts/system/grok_install.sh`; shared skills are
linked by `sync-skills.sh`; plugins and MCP flags by `sync-plugins.sh`.

**Parity with Claude Code and agy** (objective: `docs/mbo/specs/grok-cli.md`): the
same startup contract — an opt-in launch config (`grok-config`), the repo's
deny/ask permission policy re-applied on every install, the shared guards wired in,
the shared skills + slash commands, the plugin manifest, and the `gsl` status line.
Each file below has a Claude / agy twin under [`../claude/`](../claude/) and
[`../antigravity/`](../antigravity/).

## gff flags — grok is **on by default**

A fresh `install.sh` installs the binary and the configuration the same way it installs Claude.
From 2026-11-30 through 2026-12-02 the three install-level flags were opt-in (`boolDefault: false`,
fail-closed `gff_opt_in`). As of 2026-12-03 they are `boolDefault: true` and use the fail-open
`gff_on` / `Test-GffOn` gate: an unset flag, a missing `gff`, or any value other than exactly
`false` means install. To leave Grok off on one host:

```
gff set install.tools.grok false     # the binary
gff set install.ai.grok false        # configuration, skills, plugins, status line
gff set install.windows.grok false   # native Windows (Desktop deploy)
./install.sh                         # from the main checkout, never a worktree
```

The `ai.grok.*` sub-flags stay default on *inside* an enabled `install.ai.grok`. Turning
`install.ai.grok` off also skips them.

| Flag | Covers | Phase |
| :-- | :-- | :-- |
| `install.tools.grok` (default on) | the binary (`grok_install.sh`) — Pi / Jetson / Spark / x86_64 Linux / macOS / WSL | deps (cached Docker layer) |
| `install.ai.grok` (default on) | configuration (`install_grok_skills.sh`) **and** the `~/.grok/skills` destination of sync-skills | config (per commit) |
| `install.windows.grok` (default on) | native Windows `grok.exe` via the Desktop deploy (`opt/Desktop/Apps/scripts/install-grok.ps1`) | Windows only |
| `ai.grok.hooks` | guard files + `guards.json` + `compat.claude.hooks = false` | inside the config step |
| `ai.grok.plugins` | the `grok:` rows of `ai/plugins.yaml` (sync-plugins) and the MCP flags for grok | inside sync-plugins |
| `ai.grok.statusline` | `~/.grok/statusline.sh` + `[ui.status_line]` | inside the config step |

Plus the existing per-plugin / per-server flags, which apply to grok too: `ai.plugin.<name>=false`
disables that plugin, `ai.mcp.<server>=false` adds the server to `disabled_mcp_servers`.
A flag turned **off** undoes only what this repo wrote; nothing is uninstalled.

## Layout

| File | Purpose | Twin |
| ---- | ------- | ---- |
| `aliases.sh` | `grok()` wrapper (tmux auto-anchor, `--always-approve` when the YOLO sentinel exists) and `grok-config status\|yolo on\|off\|doctor`. **Copied** to `~/.config/grok/aliases.sh`; sentinel `~/.config/grok/yolo.enabled`. | `claude/aliases.sh` |
| `config.forced.toml` | Forced permission policy: `[permission]` deny/ask **replaced**, allow **unioned**, merged into the host-owned `~/.grok/config.toml` on every run by `opt/scripts/system/apply-forced-toml.sh`. | `claude/settings.forced.json` |
| `config.defaults.toml` | Preference seed (vim, fullscreen, timeline, steer, GrokNight, `grok-4.7-build-fast`). **Filled only where the host key is absent** — a later choice is never overwritten. | — |
| `config.hooks.toml` | `[compat.claude] hooks = false` — applied while `ai.grok.hooks` is on. | — |
| `config.statusline.toml` | `[ui.status_line]` → the gsl shim — applied while `ai.grok.statusline` is on. | `settings.forced.json` `statusLine` |
| `hooks.json.template` | One `PreToolUse` entry running `~/.grok/hooks/grok_adapter.sh safety_guard.sh privacy_guard.sh`, `failClosed`. Rendered (`__HOME__`) to `~/.grok/hooks/guards.json`. | `antigravity/hooks.json.template` |
| `statusline-command.sh` | gsl shim: exports `GSL_TOOL=grok` then execs `gsl render`. Copied to `~/.grok/statusline.sh`. | `claude/statusline-command.sh` |
| `scripts/sanity_check.sh` | Container/CI check: binary healthy (`--version` only), config forced subset, guard wiring **and a live deny/allow probe**, skills, commands, status line, aliases. | `claude/scripts/sanity_check.sh` |

The guards themselves are the shared `ai/hooks/*` (copied to `~/.grok/hooks/`), translated
by `ai/hooks/grok_adapter.sh` (`run_terminal_command`→shell, `search_replace`/`write`→edit).

## Where grok reads config (verified against grok 1.0.92 and the user guide it ships)

- The installer unpacks the full user guide to `~/.grok/docs/user-guide/` — **read that, not
  third-party summaries**.
- User config: `~/.grok/config.toml` (TOML; xAI's installer writes `[cli] installer = "internal"`).
  Project `.grok/config.toml` is read for `[mcp_servers]`, `[plugins]`, `[permission]` only; a
  status line can only be set in user config.
- Hooks: `~/.grok/hooks/*.json` (all merged). `~/.claude/settings.json` hooks are also loaded
  **unless `[compat.claude] hooks = false`** (we set it — otherwise guards run twice).
- Skills/commands: `~/.grok/skills`, `~/.grok/commands/*.md` (Claude's command format); grok also
  scans `~/.claude` and `~/.agents`, dedupes by name, priority `.grok` > `.agents` > `.claude`.
- Instruction files: `AGENTS.md`, `CLAUDE.md` (this repo's symlink pair) are read natively.
- Auth: `grok login` (browser) / `grok login --device-code` (headless) → `~/.grok/auth.json`, or
  `XAI_API_KEY`. **Every grok subcommand except `--version`/`--help` refuses to run signed out**
  (including `grok plugin ...`), so health checks use `--version` and sync-plugins skips installs
  with a note until you sign in.
- Binary: `~/.grok/downloads/grok-<os>-<arch>`, linked at `~/.grok/bin/grok` and (xAI's choice)
  `~/.grok/bin/agent`, then into `~/.local/bin`. **Gotcha:** xAI's installer appends a PATH block to
  `~/.zshrc`/`~/.bashrc` and follows symlinks into this checkout; `grok_install.sh` runs it with
  `SHELL=/bin/false` for that reason. xAI publishes **no checksum** — pin with `GROK_VERSION=X.Y.Z`.
- Uninstall: not documented by xAI. Remove `~/.grok/bin/{grok,agent}`, `~/.grok/downloads/`, the two
  `~/.local/bin` links; `~/.grok/` also holds auth and sessions — leave or delete deliberately.

## Not done yet (recorded, not hidden)

- **Native-Windows config** (guards, status line, permission rules): only the binary is installed there.
- **Herdr** is `herdr integration install grok` (a SessionStart hook in `~/.grok/hooks/herdr.json`), run by `install_herdr.sh` after the Grok config dir exists. It is not a row in `ai/herdr/plugins.tsv`.
- **AI teams → grok subagents** (`~/.grok/agents/`), **`gsl` MCP segment** for
  grok (still reads `claude mcp list`).
- Live evidence on Jetson / Spark / macOS / WSL / Windows and a signed-in capture of the real
  status-line and hook payloads — see `docs/mbo/plans/grok-cli/TRACKING.md`.
