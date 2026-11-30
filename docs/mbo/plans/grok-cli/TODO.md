# grok-cli — execution cursor

First unchecked box = next action. Tick only after the evidence exists.

## Preflight (once)
- [ ] Worker worktree confirmed; `jq yq curl` present; read the IMPLEMENTATION §1 reading list

### Task 1 — Spike (plan Task 1)
- [ ] Install `grok` on this Pi via the official script; record path + checksum behavior → `evidence/spike/install.md`
- [ ] Capture a real PreToolUse stdin payload + tool names → `evidence/spike/pretooluse.json`
- [ ] Find the Claude-hook compat switch; prove it stops `.claude/settings.json` hooks
- [ ] Test TOML merge (`yq -p toml`) / `requirements.toml` for the forced subset
- [ ] Record `grok plugin install|marketplace add --help`; try a Claude marketplace
- [ ] Capture the real status-line payload; test ANSI/multi-line/timeout
- [ ] Find the custom slash-command location
- [ ] Amend spec/plan where reality differs; LEDGER; CHECKPOINT

### Task 2 — gff flags
- [ ] RED: `install_test.sh` skip-message cases + `gff-validate` for the five flags
- [ ] GREEN: add flags (`boolDefault: true`); VERIFY; COMMIT; LEDGER; CHECKPOINT

### Tasks 3–13
- [ ] Expand each plan §4 task into RED/RUN-RED/GREEN/RUN-GREEN/VERIFY/COMMIT/LEDGER/CHECKPOINT boxes when its predecessor lands (spike results change the details)
