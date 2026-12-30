# gss (Git Safe Sync)

gss is a specialized tool for safely synchronizing and pushing changes to Git repositories. It is designed to prevent data loss by automating safety backups before performing destructive actions like rebases or forced pushes.

## Core Purpose
The primary goal of gss is to provide a "safety net" for developers and autonomous agents working in Git. It ensures that every synchronization attempt is preceded by a local backup branch, making it easy to recover if a rebase goes wrong.

## Commands

- gss status: Summarizes changes in a repository.
- gss push: Safely pushes changes.
- gss sync: Synchronizes with the origin using rebase.
- gss backup: Explicitly creates a safety backup branch.
- gss scan [dir]: Scans a directory for any Git repositories that have uncommitted changes.
- gss pr: Creates a feature branch, pushes it, and opens a Pull Request via the gh CLI.
- gss feature checkpoint [--expect-remote <sha>]: Rebases, pushes and creates or updates a feature worker's draft PR. With `--expect-remote` and the full 40-character commit id you last saw on origin, it pushes only if the branch is still at that commit, or at the worker's own local tip (so a checkpoint that pushed and then failed on the PR can be retried with the same id). If the branch moved elsewhere or is gone it changes nothing; if somebody pushes while it runs, git refuses the push (`--force-with-lease=<branch>:<sha>`). Both exit 24 (`remote_moved`) and leave origin and the PR alone. A value that is not a full id exits 17, and `--auto` does not take the flag. `gss feature checkpoint --help` lists the other flags.
- gss hooks log <hook> <exit-code|chained>: Called by the privacy git hooks, once per run; appends one JSON line (time, host, repo, hook, result, exit, skip) to `$XDG_STATE_HOME/githooks/runs.jsonl` (override: `GSS_HOOK_LOG`). Always exits 0, so it cannot change what a hook allows. A commit or push with no line had no hook run.
- gss hooks check [--fix] [paths...]: Lists repos whose own core.hooksPath switches off the global privacy git hooks; --fix removes the redundant kind (a value pointing at the repo's own .git/hooks). Every push gss makes refuses such a repo.
- gss provenance stamp <msg-file> / show [--host <name>...]: The commit-msg privacy hook calls `stamp` (before its check) to add `Built-By`, `Built-On` (a hash of the short host name, never the name), `Built-Session` and `Hooks: global` trailers when an assistant made the commit (`GSS_BUILT_BY`, `CLAUDECODE=1` or `AI_AGENT`); a commit by a person is left alone. `show` prints what would be stamped here, and `--host` maps a fleet host name to its `Built-On` id. `gss feature checkpoint` writes the same fields, plus the worktree's hooks state, into a managed "Provenance" section of the PR body.

## Usage

Run from within a repository:
gss push

Run from outside a repository:
gss status --repo ~/git/project-a

Scan for dirty repositories:
gss scan ~/git

## GitHub App logins

`gss` works with an App's installation token in `GH_TOKEN`. It never asks GitHub who is
logged in, which an App may not ask. Name the account and the host in the settings:

| `~/.config/gss/config.yaml` | Environment | What it does |
|---|---|---|
| `defaults.user` | `GSS_DEFAULTS_USER` | the account in worker names and branches. `my-app[bot]` becomes `my-app-bot`. `--user` still wins. Unset: git email, then `$USER` |
| `github.host` | `GSS_GITHUB_HOST` | the host `gh` calls use (as `GH_HOST`) in a checkout whose `origin` is on it (an ssh alias counts as the host behind it). Other checkouts, or unset: `gh` decides |

`git` doesn't read `GH_TOKEN`. Use an `https://` origin and let `gh` supply the token:

    git config credential.https://github.com.helper '!gh auth git-credential'

Commits keep the name and email from `git config`; set those for the App yourself. On a
GitHub Enterprise Server host, `gh` reads `GH_ENTERPRISE_TOKEN` instead of `GH_TOKEN`.

## Safety Features
- Auto-Backup: Every push creates a backup/gss-TIMESTAMP branch.
- Rebase by Default: Encourages a clean history by using pull --rebase.
- Introspection: Built-in scanning for dirty files across multiple projects.
