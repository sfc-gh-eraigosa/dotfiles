# 🧰 The SDK — small Go tools that make an agent-driven workflow safe

Ten Go modules that turn a laptop and a pile of machines into an environment
where **AI agents can do real work without you holding your breath.**

Each one is a single static binary, independently versioned, `go install`-able,
and useful on its own. Together they cover the loop: *let an agent work
(`tmux-mgr`) → let it commit without losing anything (`gss`) → see what's
happening (`gsl`) → roll it out to every machine you own (`fleet`) → keep the
repository it pushes to configured the way you meant (`gcfg`).*

```bash
# Everything, wired into ~/opt/bin:
~/git/dotfiles/install.sh

# Or just the one you want:
go install github.com/sfc-gh-eraigosa/dotfiles/sdk/gss@latest
```

---

## Pick your tool

| Tool | Reach for it when… | One-liner |
| :--- | :--- | :--- |
| **[gss](#-gss--never-lose-work-to-git-again)** | An agent is about to touch git | Safe sync: automatic backups, approval gates, stacked feature worktrees |
| **[tmux-mgr](#-tmux-mgr--run-five-agents-at-once)** | One agent isn't fast enough | Parallel agents in isolated worktrees + tmux panes |
| **[gsl](#-gsl--know-what-your-agent-is-costing-you)** | You can't tell how much context is left | Powerline status line for Claude Code / Antigravity |
| **[fleet](#-fleet--is-every-machine-actually-updated)** | You have more machines than you can `ssh` into | Multi-host install-drift dashboard + wake ladder |
| **[gff](#-gff--flags-that-live-in-git)** | "Skip that step on this machine" | Layered feature flags with full provenance |
| **[wlink](#-wlink--why-does-ssh-hang-but-the-ip-work)** | `ssh host` hangs from WSL but `ssh <ip>` works | Pins the resolver that actually knows your fleet, reversibly |
| **[wol](#-wol--turn-it-on-from-anywhere)** | The machine you need is powered off | Wake-on-LAN magic packets |
| **[mono](#-mono--the-whole-machine-on-one-screen)** | You keep three terminals open to watch one machine | htop, a GPU monitor and gsl stacked in one screen, picked per host |
| **[gdash](#-gdash--your-grafana-dashboards-in-the-terminal)** | The graphs you need live in a browser tab | Grafana dashboards as braille charts and meters, read-only |
| **[gcfg](#-gcfg--repo-settings-that-live-in-git)** | Someone changed a repo setting and nobody knows who | GitHub settings as code: export, verify in CI, apply on purpose |
| **[ghapp](#-ghapp--an-admin-token-that-expires-by-itself)** | A workflow needs admin rights and `GITHUB_TOKEN` hasn't got them | GitHub App credentials: one browser round-trip, hour-long tokens |
| **[gship](#-gship--ship-by-the-rules-not-by-memory)** | An agent is about to merge and deploy | The /shipit engine: reviews, gates, merge rules, soak and records as commands with exit codes |
| **[libs](#-libs--the-shared-foundation)** | You're writing tool #8 | Shared logging: rotation, capture, XDG paths |

---

## 🛡️ `gss` — never lose work to git again

> **Git Safe Sync.** Safe pushes, automatic backups, and approval gates that
> autonomous agents cannot talk their way past.

**The problem.** Give an AI assistant push access and you have invented a new
way to lose a day. A rebase explodes mid-flight. A `git add -A` sweeps in an
unrelated half-finished file. An agent decides on its own that now is a good
time to force-push. Recovery means spelunking through the reflog, assuming you
notice at all.

**What it does about it.** Every push first writes a timestamped
`backup/gss-*` branch, so the "before" state is always one checkout away. Pushes
are gated on an approval token that a human has to mint — an agent can prepare a
push, but it cannot complete one. And when you want to parallelize a feature,
`gss feature` hands each worker its own worktree, branch, and stacked draft PR.

**Reach for it when:**

- An agent is about to commit or push on your behalf
- You want three workers on one feature without them stepping on each other
- You need to know which of your repos are dirty, without touching them
- A rebase just went wrong and you want the pre-rebase state back

```console
$ gss status
No changes detected in .

$ gss backup
Creating safety backup branch in .: backup/gss-20260823-120545
Backup branch created successfully.

$ gss feature start my-api --base main --description "REST API refactor"
Started feature "my-api" (base main)

$ gss feature worker add --feature my-api --purpose api --description "Core endpoints"
Added worker api to feature my-api
  Branch: feature/my-api/api   Base: main
```

**Gotchas.** `gss push` needs a fresh `~/.config/gss/approval.token` matched
against current `HEAD` — that gate is the point, not an obstacle to route
around. Inside a feature worktree, plain `gss push`/`pr`/`sync` are rejected on
purpose; use `gss feature checkpoint` instead. PR operations shell out to `gh`,
so it must be authenticated.

→ [Full docs](./gss/README.md) · [Agent context](./gss/AGENTS.md)

---

## 🪟 `tmux-mgr` — run five agents at once

> Spawn isolated AI agents into their own git worktrees and tmux panes, then
> collect their results.

**The problem.** Delegating to one assistant blocks your terminal. Delegating to
three corrupts your working tree, because all three are editing the same files.
And your carefully arranged four-pane layout evaporates the moment the terminal
dies.

**What it does about it.** `tmux-mgr agent start` provisions a fresh git
worktree *and* a tmux pane per agent, so parallel work is genuinely isolated —
no shared filesystem, no collisions. It detects whether you're in Claude Code or
Antigravity and launches the matching assistant. Layouts save and restore by
name. And any pane's contents can be captured as text, which is how you show an
agent what another process actually printed.

**Reach for it when:**

- Two independent chunks of work could proceed in parallel
- You want your daily multi-pane layout back with one command
- An agent needs to *see* output from a long-running process in another pane
- You're fanning out a migration across many files

```console
$ tmux-mgr agent list
No active agent sessions found.

$ tmux-mgr agent start refactor-auth \
    --task-description "Improve error handling in the auth module"

$ tmux-mgr agent list
SESSION ID          AGENT NAME     STATUS    START TIME
refactor-auth-...   refactor-auth  RUNNING   23 Aug 2026 14:30 UTC

$ tmux-mgr agent complete refactor-auth-...   # reads the worker's RESULT.md
```

**Gotchas.** tmux has to already be running. Anchor the orchestration root once
(`tmux-mgr pane anchor`) so splits target the right pane. Spawned agents are
expected to write their findings to `RESULT.md` — that file *is* the return
value, and `agent complete` reads it.

→ [Full docs](./tmux-mgr/README.md) · [Agent context](./tmux-mgr/AGENTS.md)

---

## 📊 `gsl` — know what your agent is costing you

> A powerline status line for Claude Code, Antigravity CLI, and Grok Build: git state, model,
> context burn, and rate limits at a glance.

**The problem.** Mid-session you cannot answer the two questions that matter
most — *how much context is left* and *what branch am I actually on*. Both need
a detour that breaks your train of thought, and the second one is how edits end
up on the wrong branch.

**What it does about it.** Five segments render after every assistant turn:
which machine you are on (a hardware-kind glyph — 🧠 DGX, 🍓 Pi, 🪟 WSL, 🍎 Mac —
plus the hostname, 11 columns when crowded and the full name when there is room), working directory + git state, repo/PR
context, the AI segment (model, context window %, MCP count, 5h/7d rate-limit
burn), and the clock. Each segment is
hard-capped at one second and drops itself rather than hanging your prompt — the
status line can never be the reason Claude feels slow.

**Reach for it when:**

- You want context-window headroom visible without asking
- You need branch and dirty-state confirmation before letting an agent edit
- You're on a terminal whose font can't render Nerd Font glyphs (there's an
  emoji and an ASCII fallback)

```console
$ gsl status
  dotfiles  main   12   2026-08-23 08:54:22 PDT

$ gsl preview --once          # single frame, full segments (fixture data)
💻 demohost · 📁 myproject 🌿 m · 🏠 · 🤖 Sonnet 4.6 🧠 30% · ⏰ 03:00 PDT

$ gsl config style emoji      # no Nerd Font? no problem
```

**Gotchas.** The default `powerline` style needs a Nerd Font installed on the
*client* terminal — over SSH that means your laptop, not the remote host. Fall
back with `gsl config style emoji`. Config lives at `~/.config/gsl/config.json`;
the time segment defaults to `America/Los_Angeles`.

→ [Full docs](./gsl/README.md) · [Agent context](./gsl/AGENTS.md)

---

## 🚚 `fleet` — is every machine *actually* updated?

> Install-drift dashboard for every host you own, with an interactive TUI and a
> wake ladder for machines that are merely asleep.

**The problem.** "Did I run the installer on the Pi after that change?" You
genuinely do not know. A host can sit on the newest commit while still *running*
a config from three weeks ago, because pulling and installing are different
events. So you SSH around one box at a time, guessing — and half of them don't
answer because they're asleep, not broken.

**What it does about it.** Each host writes an install stamp (commit, branch,
timestamp) when the installer actually runs. `fleet status` reads all of them
and classifies real drift — including the tell-tale case where the checked-out
branch differs from the one last installed from. The TUI adds vim navigation,
regex search, multi-select, and concurrent updates. Unreachable hosts go through
a non-destructive wake ladder: retry → ARP prime → relay through a peer that
*is* reachable.

**Reach for it when:**

- You just shipped an installer change and need to know who has it
- You want to update a subset of hosts concurrently, watching the logs stream
- A Wi-Fi machine is unreachable and you suspect it's asleep, not down
- You need to audit or prune SSH keys across every host

```console
$ fleet status
baseline: origin/main c6fccf8

HOST      COMMIT    BRANCH   LAST RUN   STATUS
web-01    c6fccf8   main     3h ago     up-to-date
web-02    d31a5f9   main     4h ago     behind 2
pi-01     -         -        never      unknown

$ fleet wake pi-01
  retry        x   still unreachable
  local-prime  x   skipped: not on target subnet
  peer-relay   OK  via web-01

$ fleet tui        # navigate, search, select, update concurrently
```

**Gotchas.** Your `~/.ssh/config` *is* the inventory — hosts opt in with a
`#fleet` marker comment (`fleet discover --add-all` bulk-adopts). Hosts show
`unknown` until they've run an installer new enough to write the stamp, so a
fresh pull alone won't clear it. `update --force` resets a dirty clone, but
commits the existing state to a `fleet-reset/<timestamp>` branch first.

→ [Full docs](./fleet/README.md) · [Agent context](./fleet/AGENTS.md)

---

## 🚩 `gff` — flags that live in git

> **git fast features.** A layered feature-flag engine that gates installer
> steps and survives across machines, with provenance for every decision.

**The problem.** Some steps should not run on some machines — the Windows
desktop automation on a Mac, the GPU bits on a Raspberry Pi. That logic
metastasizes into a thicket of `if [ "$(uname)" = ... ]` branches and
environment variables nobody remembers setting, and there's no way to ask *why*
a step was skipped.

**What it does about it.** Flags are declared in `.gff/features.yaml` and
resolved through five layers — system snapshot, user snapshot, repo live, system
override, user override — with the winning layer shown in the output. So "why
did that step skip?" is one command, not an afternoon. Flags export to shell,
dotenv, JSON, or YAML for CI and fresh machines.

**Reach for it when:**

- An install step should be per-machine optional
- You want the same toggles on a new laptop without re-deciding them
- CI needs the flag state without cloning the repo
- You need to prove which layer set a value

```console
$ gff list
PATH                      TYPE   VALUE   LAYER          DESCRIPTION
install.ai.antigravity    bool   true    repo-live      Runs the Antigravity blocks.
install.ai.claude         bool   true    user-snapshot  Claude CLI setup
install.ai.claude         bool   true    repo-live      Runs the Claude Code blocks.
install.ai.grok           bool   true    repo-live      Runs the Grok Build blocks.

$ gff set install.ai.claude false
$ eval "$(gff export --format shell)"     # GFF_INSTALL_AI_CLAUDE=false
$ gff enabled install.ai.claude && echo run || echo skip
skip
```

**Gotchas.** The design is deliberately **fail-open**: only an exact lowercase
`false` skips a step, so a broken or missing gff runs everything rather than
silently disabling your install. Namespaces are reverse-DNS and exclusive — two
repos can't claim the same one.

→ [Full docs](./gff/README.md) · [Agent context](./gff/AGENTS.md)

---

## 🔗 `wlink` — why does `ssh host` hang, but `ssh <ip>` work?

> Pins the DNS resolver that actually knows your fleet, reversibly — and tells
> you when the tunnel is merely still handshaking.

**The problem.** From WSL, `ssh lab-pi` sits for twenty seconds and dies with
*Temporary failure in name resolution*, while `ssh 10.10.0.21` connects
instantly. WSL2 points `/etc/resolv.conf` at the Windows NAT DNS proxy, which
answers from whatever resolver Windows treats as primary — normally your ISP's,
which has never heard of your hosts. And the obvious fix is wrong: the resolver
that *does* know them is frequently on a VPN interface, **not** the default
route, so "just use the gateway" picks the one server guaranteed to fail.

**What it does about it.** Probes *every* per-interface resolver Windows knows,
scores each against the `#fleet` hosts `fleet` already tracks, and pins the
winner — first in `resolv.conf`, with `options timeout:1 attempts:1` so an
off-network miss fails in about a second instead of twenty. It refuses to pin a
resolver that cannot answer public names, because `resolv.conf` is an ordered
list and an NXDOMAIN from nameserver #1 is *final* — that pin would silently
kill public DNS. Both files are snapshotted before the first byte is written,
and **nothing is written at all if no undo point can be recorded**.

**Reach for it when:**

- `ssh <host>` hangs from WSL but the IP works
- You just clicked connect and everything looks broken (it is still handshaking)
- `git` hangs forever over the tunnel instead of failing — `wlink doctor`
- You want one JSON document describing the link, for a status line or CI

```console
$ wlink status
link:      OK
tunnel:    down
resolver:  10.255.255.254   (present, but NOT written by wlink)
fleet:     3/3 resolvable
excluded:  selfhost   (served by /etc/hosts — files precedes dns)

$ wlink doctor
[warn] ssh has no keepalive for github.com (ServerAliveInterval 0, ConnectTimeout none)
       over a tunnel a connection can stall with TCP established and no bytes moving; with keepalives off neither end notices, so git hangs forever instead of failing
       fix: wlink doctor --fix   (adds ServerAliveInterval 20 / ServerAliveCountMax 3)
```

**Gotchas.**

- **Opt-in, fail-closed.** `gff set install.sdk.wlink true` — it is not built at
  all otherwise, because it rewrites host DNS and is only useful on a machine
  that reaches its fleet over a tunnel.
- **WSL only.** Everywhere else every command is a no-op that exits 0.
- **A tunnel that is attached is not a tunnel that is ready.** Windows publishes
  the adapter and its DNS server the moment you click connect, seconds before
  the handshake finishes. `wlink wait --ready` waits that window out.
- **`wlink unpin` restores exactly what was there**, symlink target included.

📖 [Deep docs](./wlink/README.md) · [maintenance](./wlink/AGENTS.md)

---

## ⏻ `wol` — turn it on from anywhere

> Wake-on-LAN magic packets, with MAC formats that just work.

**The problem.** The machine you need is off, and you are not in the same
building. Hand-rolling a magic packet means getting 6 bytes of `0xFF` plus
sixteen MAC repetitions exactly right, on the correct broadcast address and
port.

**What it does about it.** One argument, any MAC format — colons, hyphens, dots,
or bare hex. Broadcast address and port are flags when your network needs
something other than the defaults.

**Reach for it when:**

- A lab or fleet host needs powering on before you can `ssh` to it
- `fleet wake` reports a host is genuinely down rather than asleep
- You're scripting "power on, wait, deploy"

```console
$ wol b4:2e:99:aa:79:8b
Successfully sent magic packet for b4:2e:99:aa:79:8b to 255.255.255.255:9

$ wol --bcast 192.168.1.255 B4-2E-99-AA-79-8B
```

**Gotchas.** UDP broadcast gets you no delivery confirmation — success means the
packet left, not that anything woke. Many networks need the *subnet* broadcast
(`192.168.1.255`) rather than the `255.255.255.255` default, and some hardware
wants port 7. WoL must also be enabled in the target's BIOS/NIC.

→ [Agent context](./wol/AGENTS.md)

---

## 🖥️ `mono` — the whole machine on one screen

> htop, a GPU monitor and your status line, stacked in one terminal, with only the tools this machine can actually run.

**The problem.** Watching one machine means three terminals: htop for CPU and
memory, nvtop for the GPU, and something for git and the clock. On a laptop
where nvtop has no GPU it can read, that pane is just empty, and the layout you
like lives in nobody's dotfiles.

**What it does about it.** One command fills the terminal with stacked panes,
each a real program in its own pseudo-terminal: a title bar, `gsl status` at
the bottom refreshed every second, and between them one full-height middle
showing one tool at a time — gdash (the lab's Grafana dashboards), a GPU
monitor, htop. Tools missing or blind on this host drop out. Every key goes to
the focused program except `ctrl+b`, which leads to mono's own keys (the shared
sdk keymap, so `j`/`k`/`?`/`:`/`q` mean what they mean in fleet and gff).

**Reach for it when:**

- You want htop, GPU load and your git status in view at once
- The same dashboard should work on the WSL laptop, the NVIDIA box and a Pi
- You want to add a pane (`journalctl -f`, `watch df -h`) without a multiplexer

```console
$ mono doctor
PANE   SIZE  ROWS@40  RUNS         WHY
title  5%    2        -            version, commit, focused pane, help hint
htop   60%   35       htop         found htop
gpu    30%   -        (not shown)  nvtop not installed; nvitop not installed
gsl    5%    3        gsl status   found gsl

$ mono config set panes.gpu.cmd nvitop
$ mono                     # ctrl+b ? for keys, ctrl+b q to quit
```

**Gotchas.** Settings changed inside htop while it runs in mono are htop's
own (`~/.config/htop/htoprc`). Mouse input isn't passed through yet. If you run
mono inside a tmux on its default `ctrl+b` prefix, change one of them
(`mono config set prefix ctrl+g`).

→ [Agent context](./mono/AGENTS.md)

---

## 📈 `gdash` — your Grafana dashboards in the terminal

> The lab's Grafana dashboards, drawn as braille charts and htop-style meters,
> refreshed in place — and a pane in mono.

**The problem.** The numbers that say whether the lab is healthy (conductor,
the k3s nodes, CI) live in Grafana. Seeing them means a browser tab, a login,
and a window you're not looking at when something drifts.

**What it does about it.** `gdash <view>` fetches a dashboard and draws every
panel the way Grafana defines it: same queries, template variables, units and
thresholds. Time series become braille line charts, single values become
meters, tables become text tables, anything else becomes a one-line placeholder that says why. It
authenticates with a read-only token that lives in a 0600 file, an env var or a
password-manager command, never in its config. `gdash doctor --quiet` is how
mono decides whether to show the pane.

**Reach for it when:**

- You want the conductor, nodes or CI graphs next to htop, not in a browser
- You're on a host over SSH and want to know if the cluster is busy
- You're checking a token works and every view's dashboard exists (`gdash doctor`)

```console
$ gdash doctor
  ok   reachable                http://192.168.0.128:30300 (Grafana 13.1.3)
  ok   authenticated            profile lab
  ok   view k3s-nodes           dashboard "Kubernetes / Compute Resources / Nodes Overview" (058020e04168bfdea0c52269cb699df2)
  ok   datasource Prometheus    answers a query

$ gdash k3s-nodes           # j/k scroll, +/- range, r refresh, q quit
```

**Gotchas.** Variables with no saved value (Grafana fills them by running a
query) need one per view: `gdash config set views.<v>.vars.<name> <value>`.
Read-only: gdash never writes to Grafana.

→ [Full docs](./gdash/README.md) · [Agent context](./gdash/AGENTS.md)

---

## 📋 `gcfg` — repo settings that live in git

> Your repository's settings, declared in a file, checked in CI, and changed
> only on purpose.

**The problem.** Repository settings live in a web UI that records nothing. Six
months later the wiki is on, `delete_branch_on_merge` is off, secret scanning
was never enabled on the newest repo, and nobody can say when any of it changed
or whether it was deliberate. The usual fix is a script per setting — this repo
had grown two of them — each one a write with no way to ask "is it still like
that?"

**What it does about it.** One file, `.github/gcfg.yaml`, holds what the
settings should be. `gcfg export` writes it from whatever is live, so an
existing repo adopts it without anyone typing YAML. `gcfg verify` fails a PR
when the live repo disagrees, naming the key. `gcfg apply` makes the change and
then **reads every setting back**, because GitHub returning 200 is not the same
as a setting that actually changed — a plan that silently ignores
`non_provider_patterns` is reported as `not_honoured` rather than as drift that
never clears. Keys the file does not mention are left alone, so adopting it is
never all-or-nothing. Secrets are managed by **name only**; nothing gcfg writes
can carry a credential.

**Reach for it when:**

- A repo setting changed and you want the diff, not an argument
- A new repo should start with the same settings as the last one
- You want CI to fail when the live configuration drifts from the file
- An agent is about to change repository settings and you want a review first

```console
$ gcfg export --out .github/gcfg.yaml
wrote .github/gcfg.yaml (sfc-gh-eraigosa/dotfiles)

$ gcfg verify
sfc-gh-eraigosa/dotfiles: clean (2 families checked)

# someone turns the wiki off in the UI:
$ gcfg verify
sfc-gh-eraigosa/dotfiles: 1 drift (2 families checked)

general
  drift      features.wiki
             want true
             live false

$ gcfg plan
update general.features.wiki: false → true

$ gcfg apply --yes
update general.features.wiki: false → true
sfc-gh-eraigosa/dotfiles: clean (2 families checked)
```

Exit codes are the contract: **0** clean, **1** something needs a human, **2**
the file or the credential is the problem. That makes `gcfg verify` a CI gate
with no extra glue.

**Gotchas.** Writes need a credential with repository **Administration**
permission — Actions' built-in `GITHUB_TOKEN` does **not** have it, so a
workflow must bring a fine-grained PAT or an App token (see
[`ghapp`](#-ghapp--an-admin-token-that-expires-by-itself)). Off a terminal,
`apply` refuses without `--yes` and writes nothing, so no script changes a repo
by accident. Today it manages the `general` and `security` families; the rest
are landing family by family, and anything it does not manage it does not touch.

→ [Agent context](./gcfg/AGENTS.md) · [module README](./gcfg/README.md)

---

## 🔑 `ghapp` — an admin token that expires by itself

> A GitHub App's credential instead of yours: created in one browser
> round-trip, stored `0600`, and only ever an hour old.

**The problem.** Anything that administers a repository needs a token with
`Administration` rights. A classic PAT is all-or-nothing and ends up in a shell
history; a fine-grained one is scoped but is still a person's token that expires
on a date you will forget. Inside Actions, `GITHUB_TOKEN` has no administration
permission at all, so the workflow that would fix your settings cannot.

**What it does about it.** `ghapp create` registers a private GitHub App through
GitHub's manifest flow: it serves a one-page form on localhost, your browser
posts it to GitHub, GitHub redirects back with a code, and `ghapp` exchanges it
for the App id and private key — stored under `~/.config/ghapp/` with the
directory `0700` and the key `0600`, refusing to load a key anyone else can
read. After that `ghapp token --repo owner/repo` mints an installation token
scoped to that repository, cached until just before it expires. The token value
is printed by exactly one command, `token`, whose entire stdout is the token so
it can be captured; every other verb, log line, and error redacts it.

**Reach for it when:**

- A tool needs admin-level GitHub access and you don't want a long-lived PAT
- A workflow needs `Administration` and `GITHUB_TOKEN` cannot provide it
- You want to see exactly what a credential can do on a repo before trusting it

```console
$ ghapp status
no GitHub App stored in ~/.config/ghapp — run `ghapp create`

$ ghapp token --repo sfc-gh-eraigosa/dotfiles
ghapp: usage: no GitHub App in ~/.config/ghapp — run `ghapp create` first

$ ghapp create --name "gcfg (sfc-gh-eraigosa)" --no-browser
waiting for GitHub to hand back the App (up to 10m0s)…
open this URL in a browser: http://127.0.0.1:8479/
```

Open that URL, confirm on GitHub, and the redirect back stores the App id and
key. From then on `ghapp token --repo owner/repo` prints an installation token
and nothing else, so it composes:

```sh
GH_TOKEN=$(ghapp token --repo owner/repo) gcfg verify
```

`ghapp doctor --repo owner/repo` checks the whole chain in one go: store and key
permissions, that the id and key are a matching pair, where the App is
installed, and whether a freshly minted token can actually reach the repository.

**Gotchas.** `create` needs a browser that can reach `127.0.0.1` on this host —
over SSH, forward the port first (`ssh -L 8479:127.0.0.1:8479 host`). The code
GitHub hands back is valid for one hour; a stale one fails with a clear
*expired* error rather than a stack trace. In Actions you do not need this
binary at all: put the App id and key in repository secrets and mint the token
with `actions/create-github-app-token`.

→ [Agent context](./ghapp/AGENTS.md) · [module README](./ghapp/README.md)

---

## 🚢 `gship` — ship by the rules, not by memory

> The `/shipit` skill decides; gship checks. Reviews, land gates, merge rules,
> the soak and the failure records become commands with exit codes and JSON.

**The problem.** A delivery workflow written as prose drifts. "Both reviews
are in the PR body", "never merge on pending", "the second reviewer is never
the family that wrote the code", "restore, then retry at most twice": each is a
rule an agent re-derives from memory on every run, and a busy run skips one.
Nothing records that it held, so nobody can tell afterwards whether it did.

**What it does about it.** gship runs the mechanical half and leaves the
judgment to the skill. It validates `.shipit.yaml` and **refuses** any key that
waives the native review, the user's word to merge, a hook, the gff gate or a
land gate. It **conducts** the reviews: the native one headless with a thinking
model, the second one by a different model family, the diff split into prompts
that finish, each part answering a JSON verdict, written to a record. `gship
gates` reads those records (never free text), the required checks, the evidence,
the merge rules of a `solo` or `team` profile, the ship check and the soak, and
prints every command it ran with its output. `gship merge` runs the merge only
when all of that holds, and from an agent only with the user's word for that
PR. After the ship, `gship soak` re-reads every ten minutes and exits 3 on the
first difference, so the restore starts on a signal, not a hunch. A run ledger
gives the person a status line while sub-agents work.

**Reach for it when:**

- An agent is about to merge or deploy and you want the rules checked, not recalled
- You want the second review to come from another model family, every time, recorded
- One person and a team should run the same workflow with different merge rules
- A ship went wrong and you need the failing signal, the fix and the proof in one place

```console
$ cat bad.yaml
profile: team
merge:
  approval: none
retry:
  max: 5
skip_hooks: true
gates: [ci, reviews]
review:
  native:
    mode: off
  second:
    mode: off
foo: 1
$ gship config check --file bad.yaml
config: bad.yaml (profile team)
resolved: native review required; second review required; 1 human approvals; merge.who any-maintainer via command
refused  merge.approval (line 3): merge.approval: the user's word for merge and deploy is never waived; key ignored
refused  retry.max (line 5): retry.max 5 is above 2; more needs the user's word, not the config; key ignored
refused  skip_hooks (line 6): hooks are never skipped; key ignored
refused  gates (line 7): gates must keep all five land gates in order (reviews, ci, evidence, shipped, soak), got [ci reviews]; key ignored
refused  review.native.mode (line 10): review.native.mode is always required (no PR merges unreviewed by its builder), got "off"; key ignored
unknown  foo (line 13): unknown key `foo`, ignored
invalid  review.second.reason: review.second.mode "off" needs a reason; treated as required
REFUSED: 5 refused, 1 invalid, 1 unknown, 0 warnings
gship: usage: config refused: merge.approval, retry.max, skip_hooks, gates, review.native.mode, review.second.reason
exit 2

$ gship providers pick --author claude
author family: anthropic
chosen: grok
order:
  1. ok   grok   xai      skill conductor-second-review (run by the agent; not probed)
  2. ok   agy    google   skill conductor-second-review (run by the agent; not probed)
  3. ok   local  alibaba  skill conductor-second-review (run by the agent; not probed)
exit 0

```

`gship gates <PR>` against a real merged PR, with `--keep-going`, is in the
[module README](./gship/README.md#real-runs).

**Gotchas.** Gate 4 needs a `ship.rules[].check` (a command and the string it
must print, such as the merge commit); without one gship says it cannot confirm
the artifact and the gate fails. A second-review provider that is a skill (not a
CLI) is handed back to the agent and recorded with `gship review ingest`. State
lives in `.gship/` beside the evidence; keep it out of git. Exit codes are the
contract: **0** ok, **1** a gate or rule failed, **2** refused, **3** restore.

→ [Agent context](./gship/AGENTS.md) · [module README](./gship/README.md) · [skill map](./gship/docs/skill-map.md)

---

## 🪵 `libs` — the shared foundation

> The logging every other tool here uses. Not a CLI — import it.

**The problem.** Tool number eight hand-rolls its own logger, picks its own log
location, and grows an unbounded file that eventually fills the disk on a
Raspberry Pi. Multiply by seven.

**What it does about it.** One import gives you structured JSON diagnostics with
lumberjack rotation, XDG-correct paths, `0600` permissions, and per-tool env
overrides (`$FLEET_LOG_LEVEL`, `$FLEET_LOG_FILE`). Separately, `Capture` records
raw subprocess output as plain text — because a captured install log's whole
value is being readable as-is.

**The rule that matters:** construction never fails. A logger that cannot open
its file discards instead, and a nil `*Capture` is safe to call. **Logging must
never introduce a failure mode into the thing it observes.**

```go
import applog "github.com/sfc-gh-eraigosa/dotfiles/sdk/libs/log"

applog.SetDefaultTool("mytool")            // once, at startup
applog.Default().WithField("host", h).Info("started")
```

**Gotchas.** Call `SetDefaultTool` before the first `Default()` — the singleton
is lazy and built once. Diagnostics go through `Default()`; captured bytes from
another process go through `NewCapture` and stay plain text.

→ [Agent context](./libs/AGENTS.md)

---

## Install & versioning

Every module is independent: its own `go.mod`, its own release tag, its own
`build.sh`.

```bash
# All of them, into ~/opt/bin (the normal path):
~/git/dotfiles/install.sh

# One of them, from source:
bash sdk/<tool>/build.sh

# One of them, from anywhere:
go install github.com/sfc-gh-eraigosa/dotfiles/sdk/<tool>@sdk/<tool>/vX.Y.Z
```

Versions are **tag-driven — there is no `VERSION` file.** `build.sh` derives the
version from `git describe --tags --match "sdk/<tool>/v*"`, so a clean release
build stamps `X.Y.Z` and a dev build stamps `X.Y.Z-<n>-g<sha>`. Release tags are
cut automatically by `.github/workflows/sdk-auto-bump.yml`.

## Adding a tool

New module? Follow the checklist in **[AGENTS.md](./AGENTS.md)** — it covers the
module path, the docs a tool ships, wiring into `install.sh`, and adding a
section to this page so it doesn't go stale.

---

*Part of [sfc-gh-eraigosa/dotfiles](../README.md) · Apache 2.0*
