---
name: git-safe-sync
description: A reliable skill for synchronizing and pushing changes to any Git repository with built-in safety backups and dirty-repo scanning.
---
# Git Safe Sync (gss) Skill

This skill provides a structured and safe workflow for managing Git repositories using the 'gss' tool.

## Capabilities

- **Slash Command**: Use `/gss` for a quick status summary and help overview.
- **Introspect Changes**: Run 'gss status' to see what files are changed in a repo.
- **Scan for Changes**: Run 'gss scan [dir]' to find all repositories with uncommitted changes.
- **Reliable Push**: Run 'gss push' to backup, sync, and push changes safely.
- **Create PR**: Run 'gss pr' to create a feature branch and pull request.
- **Repository Summaries**: Generate categorized markdown tables of up to 50 open PRs and Issues, including latest changes and associated issue numbers.

## The Workflow

### 1. Identify & Introspect (Research Phase)
- If a sync is implied or requested, first use 'gss status' and 'git diff' to understand what would be pushed.
- Summarize the changes clearly for the user.

### 2. Mandatory Confirmation (Decision Phase)
- **NEVER** execute `git add`, `git commit`, `gss push`, `gss pr`, or `git push` autonomously.
- **Turn Break Mandate**: You MUST NOT chain `git add`, `git commit`, or `gss push` in the same conversational turn as code modifications. After making code changes, you MUST provide a summary and end your response. Explicitly asking the user for confirmation must be the primary focus of the *following* turn.
- **Autonomous-Mode Exception**: This mandatory confirmation rule **OVERRIDES** any autonomous-mode / minimal-interruption instructions (e.g. "YOLO mode"). You MUST ask for permission even if the user has requested minimal interruption.
- You MUST explicitly ask the user — using whatever confirmation mechanism your assistant provides (a direct question, an interactive prompt, or your host's user-confirmation tool) — to request permission to proceed, even if the user asks you to "sync", "add", or "commit" changes. A request to "sync" means start the workflow, not skip the confirmation.
- Present the user with clear options:
  - **Commit & Push**: (Add -> Commit -> Backup -> Sync -> Push)
  - **Commit Only**: (Add -> Commit)
  - **Create PR**: (Add -> Commit -> Feature Branch -> Push -> GH PR)
  - **Cancel**: Do nothing.

- **PR Hygiene — the description and labels must always match the PR's full current scope**: A PR's description and labels are part of its state, not a one-time creation step. Keep them accurate for *everything the PR now contains*, every time you change what's on it:
- **On create** (`gss pr`): `gss pr` does **not** infer a body or labels — pass them explicitly via `gss pr --title "<subject>" --body "<markdown body>"` and use `gh pr edit --add-label "<labels>"` immediately after.
- **`gss pr` never commits** — the Add → Commit steps above are yours, and they come **before** the approval token (the token is HEAD-bound; committing after invalidates it). On the default branch with no commits ahead of `origin/<default>`, `gss pr` fails fast with "nothing to PR" instead of pushing an empty feature branch; commit the pending work, ask the user for a fresh token (the handshake), and re-run.
- **On every later push to a branch that already has an open PR** (`gss push`, or a re-run `gss pr`): `gss push` only updates the branch. After such a push you MUST refresh the description and labels to cover the newly added commits, via `gh pr edit <number> --title "<subject>" --body "<body>" --add-label "<labels>"`. **Never push scope-changing commits to a PR and leave its description or labels behind.**
- **Label Selection**: Use standard prefixes (`feat`, `fix`, `docs`, `ci`, `test`, `style`, `refactor`, `chore`) and area-specific labels (e.g., `gsl`, `wispr`, `remote-claude`). If a PR addresses an issue, ensure it carries the same categorization labels as the issue.
- The body should always include — **What** (summary of functional changes), **Why** (rationale), **Impact** (effect on system/UX), **Testing** (how verified). NEVER use generic or empty descriptions.
- **Note**: `gss pr` has no `--draft` flag — classic PRs are created ready-for-review. (Draft PRs exist only in the `gss feature` stacked-worker workflow, whose PR bodies and labels are owned by `gss feature checkpoint` — do **not** hand-edit those with `gh pr edit`.)

### The approval handshake

> **Off by default since 2026-11-23.** The token is required only when the gff
> flag `gss.approval-token.enabled` is on (`gff get gss.approval-token.enabled`;
> `GSS_REQUIRE_APPROVAL=on` turns it on for one process; only the flag turns it off). While it is off,
> the gated verbs below run directly: no token, no handshake. Everything else
> stays: reviews, CI, the privacy hooks and the hooksPath check. The rest of
> this section applies when the flag is on.
> The flag is the operator's, like the token: an assistant never sets, unsets
> or edits it, and only reads `~/.config/gff` (the safety_guard hook refuses
> anything else). gss and the hook ask gff about the registered dotfiles source
> (`--source com.github.sfc-gh-eraigosa.dotfiles`) from outside any repo, gss with
> only HOME (from the password database) and a fixed PATH, so a command's own
> PATH, HOME or XDG settings, or a broken flag file in the repo it runs in,
> cannot make gff fail and read as off.
> Turning it on needs the key in gff's registered dotfiles snapshot: run
> `./install.sh` (it re-runs `gff install`) after pulling, then
> `gff set gss.approval-token.enabled true`.

The approval token is the **human's** signature on one exact commit. gss
checks it against `HEAD` and consumes it. **An assistant never writes
`~/.config/gss/approval.token`** — not with `>`, `tee`, `cp`, a script, or a
leftover token from earlier. Self-minting approves your own work: the
`safety_guard.sh` hook blocks chaining it, and Claude Code's auto-mode
classifier blocks it outright as undermining oversight.

**Which verbs need it**

| Ungated — run them yourself | Token-gated — handshake first |
| :-- | :-- |
| `gss feature start`, `worker add`, `checkpoint` (draft PR), `rebase`, `list`, `audit`, `conflicts`; `gss status`, `scan`, `diff` | `gss feature pr --ready [--merge]`, `merged`, `restack`; classic `gss push`, `gss pr`, `gss sync` |

**The flow — one handshake per publish**

1. **Finish the commits first.** The token is bound to `HEAD`, so any commit
   after it invalidates it. Commit everything (after the user confirms), then
   run the ungated `gss feature checkpoint` so the draft PR exists.
2. **Hand off — stop and ask.** End your turn with the exact command for the
   user to run, pointing at the repo the gated verb will act on:

   ```
   ! git -C <worktree path> rev-parse HEAD > ~/.config/gss/approval.token
   ```

   (`!` runs it inside the Claude Code session; in other harnesses the user
   runs it in their shell.) Put this in an interactive prompt or a
   `> ⚠️ **NEEDS YOUR INPUT:**` block, and name what it approves
   ("approves `<sha>`: mark PR #N ready and queue it for merge").
3. **Run one gated verb** once the user says it's done. To ship a worker PR
   that is **one** command — `gss feature pr --ready --merge` promotes it and
   adds the `ready-for-merge` label the Mergify queue lands, so there is no
   `gh pr edit` step and no second token.
4. **On a token error** (exit 22, `missing or unreadable approval token`,
   `ErrPRReadyNeedsToken`, a HEAD mismatch): do not retry and do not mint.
   Say which commit needs approving and ask again.

**Don't**: write the token "since the user already said yes"; chain the
token and the verb; follow a gated verb with `gh pr edit --add-label` /
`gh pr merge` / `git push` to finish the job — if gss has no verb for a
step, stop and ask.

### 3. Execution (Action Phase)
- ONLY proceed if the user explicitly selected a confirmation option in the previous turn.
- **Approval handshake** — see [The approval handshake](#the-approval-handshake) above: the **user** mints the token, you run the gated verb once. Never write `~/.config/gss/approval.token` yourself.
- **First push of a brand-new branch (no double prompt)**: `gss push` detects a branch with no `origin/<branch>` counterpart and creates it with `--set-upstream` instead of failing on the rebase step — it prints `New branch — … --set-upstream`. So one handshake → `gss push` works for a new branch too. Do **not** expect (or work around) the old `sync: rebase ... couldn't find remote ref <branch>` failure.
- **Auth/scope failures (403, "refusing to allow … without `workflow` scope", email-privacy rejections)**: check whether a stale `GITHUB_TOKEN` is exported in the environment (`env | grep -c GITHUB_TOKEN`) — gh prefers that env var over its keyring, so a shell-exported token keeps OLD scopes alive even after `gh auth refresh`. Fix: `unset GITHUB_TOKEN`, then retry. Tools that need a raw token fetch the current one on demand with `gh auth token`; never export it at shell startup.
- **GitHub App login (`GH_TOKEN` holds an installation token)**: `gh auth status` and `gh api user` fail by design; that is not a broken login, so don't unset the token or suggest logging in. The settings `defaults.user` / `GSS_DEFAULTS_USER` and `github.host` / `GSS_GITHUB_HOST` name the account and host. See the gss README, GitHub App logins.
- **Login unreadable ("The token in default is invalid", or every `gh` call hangs)**: `gh` found no login it could read; the login itself may be fine. "default" means no token was found (a refused one should name where it is stored, such as "keyring"). A hang usually means a locked keyring is waiting on a prompt nobody can see. Common when the session was started over SSH, by a service, or by a terminal multiplexer that was. Do not suggest `gh auth login` first. Ask the user to run `gh auth status` in a normal terminal on that machine's own desktop:
  - It works there → have them restart the multiplexer and this session from that terminal.
  - It fails there too → have them log in there, not in this session (where `gh` may fall back to storing the token in plain text): `gh auth login -h github.com --git-protocol ssh --skip-ssh-key`.
  - Never suggest revoking "GitHub CLI" on the GitHub website: that cancels the login on every machine and removes the SSH and deploy keys added through `gh`.
- **Refresh the PR description (mandatory after pushing to an existing PR)**: If the push added commits to a branch that *already* has an open PR (rather than creating a new one), the PR body is now stale — `gss push` never updates it. Immediately reconcile it with `gh pr edit <number> --title "<subject>" --body "<body>"` so the description covers the PR's new full scope (re-derive What/Why/Impact/Testing from *all* commits now on the branch, e.g. `git log <base>..HEAD`). This is part of the push, not an optional follow-up. (Skip only for `gss feature` worktrees — `gss feature checkpoint` owns those bodies.)

### 4. Summarize & Link (Verification Phase)
- After execution, summarize the result using the output from 'gss push'.
- **Detailed Summary**: If fewer than 10 files were changed, provide the list of files and their +/- line counts.
- **Compact Summary**: If 10 or more files were changed, provide the high-level stats (e.g., "15 files changed").
- Provide the **GitHub Comparison Link** or the **Pull Request URL**.
- **Description sync check**: If the push targeted an existing PR, confirm you refreshed its description (Execution phase) so it matches every commit now on the PR. A push that left the description stale is an incomplete sync — go back and run `gh pr edit`.
- **Browser Verification**: Ask the user whether to open the **GitHub Comparison/PR link** (from the push/pr output) in their browser for final verification. To open it, run the repo's `open-url <link>` helper (`opt/scripts/misc/open-url`), which picks the right opener per platform — `open` on macOS, `wslview`/`explorer.exe` under WSL, `xdg-open` on Linux. It exits non-zero and prints the link when no opener exists (e.g. a headless SSH session); in that case just leave the link visible rather than retrying.

### 5. Repository Summaries (PRs & Issues)
- When asked to summarize open PRs or issues, always fetch detailed data up to a limit of 50 items (e.g., `gh pr list --state open --limit 50 --json number,title,author,labels,state,updatedAt,body` and similarly for `gh issue list`).
- Present the results in **categorized markdown tables**, grouped by focus area or topic (e.g., "Infrastructure", "UI Improvements").
- Include columns for PR/Issue Number, Title, Status, and a brief Summary of what the item addresses.
- For PRs, explicitly extract and include **associated issue numbers** and highlight any **latest changes** or recent commits based on the retrieved data.
- **Label Markers**: Include visible markers for labels (e.g., `[feat]`, `[fix]`) in the Title or Status columns to help categorize items within the summary. If labels are missing but the intent is clear (e.g., "Fixes X"), suggest the appropriate label to the user.

## Guidelines
- **No Assumptions**: Even if a sync seems obvious, you must ask for permission first.
- **Always Backup**: Trust 'gss push' because it creates a safety branch before rebasing.
- **Provide Links**: Never hide the GitHub/PR links; they are the user's primary way to verify the result.
- **Handle Conflicts**: If a rebase conflict occurs, inform the user and show the output.

## Two operating modes

`gss` auto-detects its mode by whether the current directory is a registered
feature worker worktree (design.md → "Command surface"):

- **Classic** (regular checkout): `gss push` / `pr` / `sync` / `status` /
  `scan` — the workflow above. Refused inside a worker worktree
  (`ErrWrongMode`); `--force-autonomous` does not bypass that.
- **Feature / worker** (stacked PRs): the `gss feature …` subtree, for
  developing several dependent branches in parallel isolated worktrees.

### Which lane to pick

**Publishing your own work as an assistant → feature worker + `gss feature
checkpoint`.** It is ungated because it only opens a *draft* PR. `gss push` /
`gss pr` need `~/.config/gss/approval.token`, and minting that token *is* the
human gate — self-minting defeats the control rather than satisfying it, so
that lane is closed when you are working alone.

Promotion back to human: `gss feature pr --ready --merge` is token-gated —
follow [The approval handshake](#the-approval-handshake).

## Feature worker workflow (stacked PRs)

Use this when work splits into multiple dependent branches (a "stack") or when
running parallel AI/automation workers on one feature. Authoritative reference:
[design.md → Command surface](../docs/design.md#command-surface) and
[Stacked PRs](../docs/design.md#stacked-prs) — this section summarises, the
design governs.

### Mental model

- A **feature** groups one or more **workers**. Each worker is its own git
  worktree on its own branch `feature/<feature>/<user>/<purpose>[-<suffix>]`,
  recorded in `registry.json`.
- Workers form a **stack**: each worker's `base_branch` points at its parent's
  branch (or the default branch at the bottom). Review and merge **bottom-up**.
- When a parent merges, gss **re-targets** its children onto the parent's
  former base and — for a linear, never-restacked stack — auto-promotes the
  next draft to ready.

### Typical lifecycle

1. `gss feature start <name> [--base main] [--description "…"]` — create the
   feature. Targets the current repo, or `-r <path>` for another one. Add its
   first worker in the same sitting (see
   [Known rough edges](#known-rough-edges)).
2. `gss feature worker add --feature <name> --purpose <p> --description "…"`
   — add a worker worktree. `--json` prints `worker_ref` / `branch` /
   `worktree_path`; **keep the `worker_ref`** — it is how you address the
   worker from anywhere.
3. `gss feature checkpoint --worker <ref>` — rebase on base, push, and
   create/update the draft PR (refreshing the stack section across the
   feature). Add `--auto` for hook/pane-close use.
   When someone else may push to the branch (another session, a bot), add
   `--expect-remote <sha>` with the full commit id you last saw on origin:
   checkpoint then pushes only if the branch is still there (or at
   the worker's own tip, so a retry after a failed PR step takes the same id),
   and otherwise exits 24 and pushes nothing. Without it, their commit is replaced. After
   an exit 24, fetch and look at the new commit; don't just retry with its id.
   Not with `--auto`.
4. `gss feature list --tree` to see the stack; `gss feature conflicts` to see
   files touched by more than one worker.
5. When a worker is approved: `gss feature pr --ready` (promote the draft —
   **token-gated**, see below).
6. After a PR merges on the main repo: `gss feature merged <ref>` re-targets
   children and auto-promotes the next where eligible.
7. `gss feature done [<ref>] [--force]` — tear down a finished worker (and the
   feature if it empties and FEATURE.md is unedited).
7a. `gss feature gc [--feature <name>] [--apply] [--json]` — sweep every worker of
   this repo whose PR is merged or closed (state refreshed from GitHub), whose
   tree is clean and pushed, and that nothing bases on. Dry run by default;
   `--apply` removes through `done` (never `--force`) and deletes the local
   branch of each merged PR.
8. `gss feature audit [--repair]` — reconcile the registry against observed
   reality; run it first on a fresh machine (observable state wins).

### Known rough edges

Two hook-layer behaviours that `--help` will not tell you about:

- **Address workers with `--worker <ref>`, not by `cd`-ing in.**
  `safety_guard.sh` matches command text without expanding variables. It does
  expand `~`, `$HOME` and `${HOME}` in a leading `cd <path> &&` and in
  `--repo/-r <path>` (so `cd "$HOME/…/worker" && gss feature checkpoint` and
  `gss push --repo "$HOME/…"` resolve the repo you meant), but any other
  variable stays literal and the token gate refuses it — while
  `privacy_guard.sh` blocks the expanded literal path. `--worker` works from
  anywhere and is unambiguous.
- **The approval token is checked against the repo gss will act on** —
  `--repo/-r` first, else the leading `cd` target, else the session cwd — so
  for a cross-repo publish the command you hand the user must read *that*
  repo's HEAD (`! git -C "$HOME/…/other-repo" rev-parse HEAD > ~/.config/gss/approval.token`).
  A stale deny names the repo it compared against and how it chose it.
- **`--help` is refused for gated verbs outside a worktree** (the rules match
  the verb, not the flags). Read `sdk/gss/cmd/feature_<verb>.go` for the flag
  set, or pass `--worker` alongside `--help`.

### PR bodies are yours to write

`checkpoint` manages only the marked sections — the stack, and a feature-notes
block mirrored from FEATURE.md's "Decisions & notes". Everything else in the
body is preserved across checkpoints, so write a real PR description and it
stays. Put decisions that apply to the whole feature in FEATURE.md and they
propagate to every worker's PR.

To rewrite the prose after a fix round, use gss, not `gh pr edit`:
`gss feature checkpoint --body-from <file>` (the file becomes the prose; `-`
reads stdin) or `gss feature checkpoint --refresh-body` (WORKER.md's Goal and
notes again). Both keep the managed sections. The stack block names workers by
purpose and stacked bases by PR number, never by the user segment of a branch.

Teardown: `gss feature done <worker-ref>` removes a worker;
`gss feature done --feature <name>` removes a feature that has no workers
(both refuse to discard an edited FEATURE.md without `--force`).

### The approval token also gates the publish-class feature verbs

`gss feature pr --ready [--merge]`, `gss feature merged`, and `gss feature
restack` mutate remote state, so they follow [The approval
handshake](#the-approval-handshake): the user mints the token, you run the
verb once. `safety_guard.sh` refuses classic `--force-autonomous` inside a
worker worktree. To queue a worker PR, use `gss feature pr --ready --merge`
— never `gh pr edit --add-label ready-for-merge`.

### Description hygiene

- Give every feature and worker a short, specific `--description`; it seeds
  FEATURE.md / WORKER.md and the PR body (NFC-normalised; control chars and
  injection markers stripped).
- **What the first checkpoint publishes**: the draft PR's **title is the worker's
  `--description`** (fallback `<feature>: <purpose>`), and its **body is seeded
  from `WORKER.md`** — the `## Goal` text, then `## Decisions & notes` — with
  the stack section appended and this PR's own row already numbered. So fill
  Goal and notes in `WORKER.md` *before* the first checkpoint and there is
  nothing to `gh pr edit` afterwards. Later checkpoints preserve whatever the
  PR body says on GitHub (edit it there, or refresh it with `--body-from` /
  `--refresh-body`); only
  `FEATURE.md`'s notes and the stack block are re-mirrored each time.
- **`WORKER.md` placement (issue #132)**: `WORKER.md` is seeded **outside** the
  worker's git worktree, at
  `<worktrees-root>/<owner>/<repo>/<feature>/<user>/.gss-meta/<leaf>/WORKER.md`,
  so it never appears in the consumer repo's `git status` and **cannot** be
  accidentally committed. There is **no manual cleanup step** — `gss feature
  done` removes the worker's `.gss-meta/<leaf>/` automatically. (An older gss
  may have left a root-level `WORKER.md` inside the worktree; the next
  `checkpoint --auto` relocates it to the meta path.)
- **`FEATURE.md` cleanup**: `FEATURE.md` is transient feature-level scaffolding;
  `gss feature done` removes it when the feature empties and it carries no human
  edits (an edited FEATURE.md is retained with a notice). No manual step needed.
- `spawned_by` (engine/session/pane) is **informational only** — never the
  basis for a trust or control decision (design.md resolution #8).

### Restack & conflicts → reach for the git-machete skill

- `gss feature restack <worker> --onto <branch>` re-targets a worker's branch
  and **permanently** excludes it from auto-promote (increments
  `restack_count`). Use sparingly.
- When `gss feature conflicts` reports overlap, or a checkpoint/rebase/restack
  aborts on a conflict, drive the **git-machete** companion skill
  (`src/git-machete/skill/SKILL.md`) for the local multi-branch restack, then
  re-run the matching `gss feature` command so gss reconciles PRs + registry.
  gss stays the single writer for PRs and the registry.

## Help
- **Slash Command**: Type `/gss` at any time to see the status of the current repository and a quick usage guide.
- **Status Inquiry**: If the user asks "Which of my projects need a push?", use 'gss scan ~/git'.
- **Feature help**: `gss feature --help` lists every verb; `gss feature <verb> --help` shows its flags.
