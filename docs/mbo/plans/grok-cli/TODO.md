# grok-cli — execution cursor

First unchecked box = next action. Tick only after the evidence exists.

## Preflight (once)
- [ ] Worker worktree confirmed; `jq yq curl` present; read the IMPLEMENTATION §1 reading list

### Task 1 — Spike (plan Task 1)
- [x] Install `grok` on this Pi via the official script; record path + checksum behavior → `evidence/spike/install.md`
- [~] PreToolUse payload + tool names recorded from the shipped guide (FINDINGS §2); a REAL capture needs `grok login`
- [~] Find the Claude-hook compat switch; prove it stops `.claude/settings.json` hooks — answered from the shipped guide / yq; live confirmation in Task 13
- [~] Test TOML merge (`yq -p toml`) / `requirements.toml` for the forced subset — answered from the shipped guide / yq; live confirmation in Task 13
- [~] Record `grok plugin install|marketplace add --help`; try a Claude marketplace — answered from the shipped guide / yq; live confirmation in Task 13
- [~] Capture the real status-line payload; test ANSI/multi-line/timeout — answered from the shipped guide / yq; live confirmation in Task 13
- [~] Find the custom slash-command location — answered from the shipped guide / yq; live confirmation in Task 13
- [x] Amend spec/plan where reality differs (spec §10); LEDGER; CHECKPOINT

### Task 2 — gff flags
- [x] RED: `install_test.sh` skip-message cases + `gff lint` for the five flags
- [x] GREEN: add flags (`boolDefault: true`); VERIFY; COMMIT; LEDGER; CHECKPOINT

### Tasks 3–12 — done (see TRACKING §1 for SHAs and evidence)

### Task 13 — live matrix + closeout  ← NEXT
- [ ] `grok login --device-code` on the Pi (user)
- [ ] Re-run: `grok plugin install`, `grok inspect`, `grok mcp doctor` via `sync-plugins`; record the real `name@marketplace` id syntax
- [ ] Capture a REAL PreToolUse payload (esp. `search_replace` input keys) and a REAL status-line payload; replace `grok_doc.json`
- [ ] Verify `[permission]` glob semantics (`Bash(rm -rf $HOME)` etc.) and that symlinked skills load
- [ ] Live rows: Jetson, DGX Spark, macOS, WSL, native Windows → `evidence/live/<host>.md`
- [ ] Ready for merge: `make security`, `make skill-evals`, `make lint-shell`, `gff lint`
