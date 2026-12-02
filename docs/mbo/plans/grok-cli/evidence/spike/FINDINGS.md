# grok-cli — Task 1 spike findings

- **Date:** 2026-11-29 · **Host:** Raspberry Pi 5 (aarch64, Debian 13, glibc 2.41) · **grok:** 1.0.92 (b06756fd6256)
- **Sources:** the real installer script (read in full before running), the binary's own `--help`, and the
  user guide the installer ships to `~/.grok/docs/user-guide/` (authoritative; newer than docs.x.ai summaries).
- **Not yet observed live:** anything behind sign-in. `grok plugin|mcp|inspect|update ... --help` all fail with
  "Not signed in" until `grok login --device-code`. Items marked (LIVE-TODO) are re-checked after login in Task 13.

## 1. Installer (spec §7.1) — FACTS
| Fact | Value |
| :-- | :-- |
| Script | `https://x.ai/cli/install.sh`, **bash** (`[[`, arrays) — not POSIX sh |
| Binary | `~/.grok/downloads/grok-<os>-<arch>` ; symlinks `~/.grok/bin/grok` **and `~/.grok/bin/agent`** |
| PATH | if `~/.grok/bin` not on PATH, symlinks `grok`+`agent` into `~/.local/bin` (or `/usr/local/bin`) |
| Pin / env | `bash -s <X.Y.Z>`; `GROK_CHANNEL=stable\|alpha\|enterprise`; `GROK_BIN_DIR`; `GROK_DEPLOYMENT_KEY` |
| Integrity | **No checksum.** Only `[ -s bin ] && bin --version`; failed check keeps the existing install |
| Arch/OS | linux/macos × x86_64/aarch64 (Rosetta-aware); `MINGW/MSYS/CYGWIN` → native Windows `.exe` |
| **Side effect** | **Appends a "grok installer" PATH block to `~/.bashrc`/`~/.zshrc`, following symlinks into the repo checkout**, plus a `.bak.<ts>` copy. Suppressed by running with `SHELL=/bin/false` (verified: rc md5 unchanged) |
| Side effect | Writes `[cli] installer = "internal"` into `~/.grok/config.toml`; writes shell completions to `~/.grok/completions/` and `~/.config/fish/completions/` |
| Pi (aarch64) | installs and runs: `grok 1.0.92` |
| Jetson/Spark/macOS/WSL | not reachable from this host (Task 13) |

**Decision:** `grok_install.sh` downloads the script to a temp file, runs `SHELL=/bin/false bash <file>`, and owns PATH in our profiles. No checksum exists upstream, so the repo adds a TLS-only warning to its docs and a `GROK_VERSION` pin option; it does not invent verification.

## 2. PreToolUse payload (spec §7.2) — FACTS (docs)
stdin one JSON line: `hookEventName` (`pre_tool_use`), `hook_event_name` (`PreToolUse`), `sessionId`, `cwd`, `workspaceRoot`, `permissionMode`, `toolName`, `toolInput`, `toolUseId`, `toolInputTruncated`; **also** Claude snake_case aliases `tool_name`, `tool_input`, `session_id`.
Tool names (values): shell = `run_terminal_command` (`toolInput.command`); edits = `search_replace` (also `write`, `hashline_edit`); read = `read_file`.
Deny: exit 2 (stderr first line = reason) **or** stdout `{"decision":"deny","reason":..}`; ask: `{"decision":"ask"}`; `defer` = no opinion. Other exits and timeouts **fail open** unless the handler sets `"failClosed": true` (PreToolUse/UserPromptSubmit only).
`toolInputTruncated: true` → guards must deny/ask, strings are cut.
**Consequence:** the guards read `.tool_name`, which grok sends, but compare to `Bash|run_shell_command` / `Write|Edit` — so a thin adapter must map `run_terminal_command→Bash` and the edit tools→Write/Edit and their input keys. (LIVE-TODO: exact `search_replace` input key names.)

## 3. Claude-hook compatibility switch (spec §7.3) — FACTS
`~/.claude/settings.json` hooks load by default. Off: `[compat.claude] hooks = false` in `~/.grok/config.toml`, or env `GROK_CLAUDE_HOOKS_ENABLED=0`. Same cells for `skills`, `mcps`, `agents`, `rules`. Dedup: a handler resolving to the same command+args+env runs once, but `~/.claude/hooks/x.sh` and `~/.grok/hooks/x.sh` are different commands → would run twice. Confirms decision 1.
Hooks also: untrusted folders hold back personal hooks (`/hooks-trust`, `~/.grok/trusted_folders.toml`); `$HOME` is "trusted".

## 4. Config / forced subset (spec §7.4) — FACTS
`~/.grok/config.toml` is user-owned TOML and the installer already writes `[cli]` into it. Tighten-only pins live in `requirements.toml` (`$GROK_HOME` / `/etc/grok`), but an **unsigned** `~/.grok/requirements.toml` "loads as your own hooks" — i.e. not enforced. So the forced subset is merged into `config.toml` (managed block / `yq -p toml`), same host-owned policy as Claude. (LIVE-TODO: confirm `yq -p toml` round-trips comments.)

## 5. Plugins (spec §7.5) — FACTS
`grok plugin marketplace add <owner/repo|url|path>` · `list|update|remove`; `grok plugin install <name|source> --trust` (**without `--trust` it prints a warning and stops**); `list [--json] [--available]`, `enable|disable|uninstall|update|details|validate`. Plugins are **off until enabled** (`[plugins] enabled`). Marketplace index accepts `.grok-plugin/` **and `.claude-plugin/`**, so Claude marketplaces work. Plugin = `skills/ commands/ agents/ hooks/hooks.json .mcp.json plugin.json`. All verbs need sign-in (LIVE-TODO: syntax for naming `plugin@marketplace`).

## 6. Status line (spec §7.6) — FACTS
`[ui.status_line] type="command" command="~/.grok/statusline.sh" [refresh_interval=N]`; read at startup; **user config only**. stdin JSON: `cwd`, `session_id`, `model.{id,display_name}`, `workspace.{current_dir,repo_root,branch,git_worktree}`, `cost.total_cost_usd`, `context_window.{used_percentage,context_tokens,context_window_size,session_*}`, `effort.level`, `trigger`. **ANSI allowed, up to 5 lines, 1024 chars/line, 10 s timeout.** The shape is Claude's status-line convention → gsl likely needs a fixture test, not a new parser (verify in Task 9).

## 7. Slash commands / skills (spec §7.7) — FACTS
Skills AND commands load from `.grok/ .agents/ .claude/ .cursor/` at local, repo and user levels (`~/.grok`, `~/.agents`, `~/.claude`). `commands/*.md` = Claude's legacy format → `~/.grok/commands/<name>.md`. Dedup by name; priority `.grok` > `.agents` > `.claude`, so linking into `~/.grok/skills` wins over compat copies — duplicates are harmless.

## 8. Other corrections to the web docs
- headless login is `grok login --device-code` (web docs said `--device-auth`).
- `agent` is a second name for the same binary; the installer creates it. We leave it alone and `grok-config doctor` ignores it.
- Every subcommand except `--version`/`--help` needs sign-in → health checks use `--version` only; `grok-config doctor` reports "not signed in" as a notice, not a failure; sync-plugins' grok section skips when signed out.

## 9. Added after the code review (2026-11-30)
- **Permission rule class:** the guide's "Tool Names" section lists `Bash`, `Read`, `Edit`/`Write`, `Grep`/`Glob`, `MCPTool`, `WebFetch`, `WebSearch` as the recognized rule tools, so `Bash(...)` rules govern the shell tool (named `run_terminal_command` in hook payloads). Whole-command glob semantics are still unconfirmed live.
- **No forced `allow`:** `gss push/pr/sync` are not pre-approved for grok, because their gate is a flag-dependent hook rather than a guaranteed one.

