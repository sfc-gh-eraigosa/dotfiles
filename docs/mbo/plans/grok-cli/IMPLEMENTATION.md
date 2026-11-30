# grok-cli — implementation playbook

- **Plan:** [`../grok-cli.md`](../grok-cli.md) · **Spec:** [`../../specs/grok-cli.md`](../../specs/grok-cli.md)

## 0. The three files
`IMPLEMENTATION.md` (this: procedure) · `TRACKING.md` (evidence ledger) · `TODO.md` (cursor: first unchecked box = next action).

## 1. Preconditions (verify before Task 1)
- `gss feature list --feature grok-cli --json` shows the worker; work only inside its worktree. **Never run `install.sh` from a worktree.**
- `command -v jq yq curl` all present; `command -v grok` absent or recorded.
- A SuperGrok login or `XAI_API_KEY` is available **to the operator** for live checks; never write it to the repo.
- Read first: `docs/mbo/specs/shell-portability.md`, `docker/AGENTS.md`, `ai/AGENTS.md`, `ai/antigravity/AGENTS.md`, `opt/scripts/system/claude_install.sh`.

## 2. Worker map
Sequential default: one worker `grok-cli/<user>/build` (the design worker `grok-cli/<user>/design` carries these docs). Breakout cut: plan §6.1.

## 3. The execution loop (every task)
RED test → run RED → implement → run GREEN → VERIFY (task done-when) → COMMIT (explicit file names; confirm via `AskUserQuestion` first) → LEDGER (TRACKING row: SHA + observed output) → CHECKPOINT (`gss feature checkpoint --worker <ref>`).

## 4. Done-when gates
Per task in plan §4; a TRACKING row is `done` only with a commit SHA **and** observed command output in `evidence/<task>/`.

## 5. Hard rules
- Shell: bash 3.2 + BSD coreutils clean; `make lint-shell` and `make lint-portability` before every push.
- `$HOME` not an absolute home path; copy into `~/.grok` and `~/.config/grok` — no new symlinks, aliases included (Claude's aliases symlink is legacy; root CLAUDE.md forbids new ones).
- Every `gff_on` gets a `gff_skip_msg`; every new flag `boolDefault: true`.
- Extend tests first when touching `ai/hooks/safety_guard.sh` (root CLAUDE.md Hook rules).
- New files: `git status --short -- <path>`; if absent add a narrow `.gitignore` `!`-rule — never `git add -f`.
- Never `gff set` the approval-token flag; never write `~/.config/gss/approval.token`.
- Facts about `grok` come from `evidence/spike/`, not from memory or docs alone.
- Evidence files must not contain the account name, home path or tokens (privacy guard).

## 6. Command cheat-sheet
`make lint-shell lint-portability security skill-evals` + `gff lint` · `bash <unit>_test.sh` · `cd sdk/gsl && go test -race ./...` · `grok inspect` · `gss feature list --feature grok-cli --tree`.

## 7. Resuming, recovery, and corrections
Resume at the first unchecked `TODO.md` box. Drift: `gss feature audit --feature grok-cli --json` then `--repair`. If the spike contradicts the plan, amend plan + spec in the same commit and log it in TRACKING §5.

## 8. Kickoff prompt (always CURRENT — history lives in git)
```
Resume objective grok-cli at Task 13 (live matrix + closeout). Tasks 1-12 are committed; read
docs/mbo/plans/grok-cli/{IMPLEMENTATION,TRACKING,TODO}.md. First ask the user to run
`grok login --device-code` on this host, then do the TODO "Task 13" boxes: real payload captures,
real plugin-id syntax, permission-glob check, per-host evidence rows. Confirm before any
git add/commit/push; never run install.sh from a worktree.
```
