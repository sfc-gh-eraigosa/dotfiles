# fleet — dotfiles install-status checker

`fleet` answers one question on demand — *"which of my hosts are out of sync with
the latest dotfiles install?"* — and manages the fleet's membership and SSH access
keys. It is never a daemon: you run it, it fans out over SSH, it prints, it exits.

It exists because `install.sh` used to leave **no record that it ran**. A host's
git clone could be current while the installer last ran weeks ago — "pulled" and
"installed" are different facts. `opt/scripts/system/install-stamp.sh` now records
the second one (`~/.local/state/dotfiles/install-stamp`), and `fleet` reads it.

## Install

`build.sh` compiles the binary and installs it to `~/opt/bin/fleet`:

```sh
cd sdk/fleet
bash build.sh
```

`build.sh` stamps version, commit, build date, and dirty flag via `-ldflags`
(injected by exact symbol path into `cmd.Version`/`Commit`/`Dirty`/`BuildDate`).
The repo's `install.sh` builds it for you via the same per-tool block as `gss`,
`gsl`, and `tmux-mgr`; `make bin` in this directory does the same.

## Inventory — where the host list comes from

`fleet` has no host file of its own. Its inventory **is** your `~/.ssh/config`: a
`Host` block is in the fleet when it carries a `#fleet` marker comment.

```sshconfig
Host web-01          # fleet
    HostName 10.0.0.21
    User deploy
```

Pattern hosts (`Host *.internal`) are skipped — only concrete aliases are polled.
Override the config path with `--config` and the marker with `--marker`.

Most of your hosts are probably in `~/.ssh/config` already. You don't re-declare
them — `fleet discover` shows which are adoptable and `fleet add <alias>` marks
one in place (see below), no hostname re-typing required.

## Subcommands

### `fleet status [host...]`

Fans out over SSH, reads each host's install stamp, classifies it against your
local dotfiles clone, and prints a worst-first table. Exits non-zero if **any**
host is stale, so it drops into scripts and CI.

```sh
fleet status                       # every #fleet host
fleet status web-01 db-01          # just these two
fleet status --json | jq .         # machine-readable
```

The `BRANCH` column is the branch **checked out on the host right now**. When it
differs from the one the host last installed from, both are shown —
`feature/gff≠main` reads *"checked out feature/gff, last installed from main"*,
which is usually the explanation for an `ahead/divergent` row. `detached` is a
detached HEAD and `-` means no clone. It costs nothing: the live branch rides in
the same SSH round-trip fleet already spends reading the install stamp.

Classes: `up-to-date`, `behind`, `divergent`, `unknown`, `unreachable`. An
unreachable host is reported in the table, never silently dropped. A host that has
never run the stamped installer reads `unknown` (the stamp is **not** retroactive);
a stamp that exists but won't parse reads `unknown (corrupt stamp)` — deliberately
distinct from never-installed.

A host that only *looked* unreachable and was roused by the wake ladder reads its
real class with provenance attached: `up-to-date (woke via nano-01)`.

The `PINS` column is the host's own `fleet pins status --installed` verdict
(see [`fleet pins`](#fleet-pins-status--bump--apply)): `ok`, `N drift` (N managed tools
off their pin), or `-` when the host's fleet predates pins. It rides the same SSH
round-trip. A *missing* tool never raises the cell, because it may be absent on purpose
(its gff install flag is off). The JSON `pins` object carries the full
`{ok, drift, missing, unknown}` summary.

### `fleet wake [host...]`

Some hosts are asleep, not dead. A Wi-Fi NIC with power saving enabled sleeps
through the **broadcast** ARP requests that a cold neighbour cache has to send, so
your workstation never resolves its MAC and gives up at layer 2 — before a single
SSH packet is sent. The host is up; you simply cannot address it.

`fleet wake` escalates a bounded ladder against each target and prints it rung by
rung, because the ladder *is* the diagnostic:

```sh
fleet wake pi-01                   # one host
fleet wake                         # every #fleet host
fleet wake pi-01 --json | jq .     # full ladder, machine-readable
```

```text
pi-01
  retry        x   still unreachable after 1 retries
  local-prime  x   skipped: workstation is not on the target's subnet
  peer-relay   OK via nano-01
  => reachable (woke via nano-01)
```

| Rung | What it does | When it applies |
| :-- | :-- | :-- |
| `retry` | re-probe after a short backoff | always; catches a neighbour entry that just expired |
| `local-prime` | ping the target so the local stack ARPs for it | only when this machine shares the target's subnet |
| `peer-relay` | ask a reachable peer for `$SSH_CONNECTION` to learn this workstation's LAN address, reach the target **through** that peer, and tell it to send traffic back | whenever another fleet host answers |

`peer-relay` is the rung that resolves the common case, and the only one that works
when your workstation has no layer-2 presence on the fleet's subnet at all — under
WSL2's NAT the ARP table that matters belongs to Windows, so `local-prime` correctly
skips itself there.

Two properties worth knowing:

- **Wake never modifies a target.** It sends ICMP, reads `$SSH_CONNECTION`, and probes.
- **Only a direct re-probe counts as success.** A working relay proves the *peer* can
  reach the target, not that you can — so a real network partition can never be
  reported as a wake.

Wake also runs **automatically** whenever a probe would report `unreachable`, inside
`status`, `tui`, and `update` alike. It runs within the existing concurrent fan-out,
so ten sleeping hosts cost about one budget of wall clock rather than ten. Use
`--no-wake` when you want the fast, literal answer (CI, cron, scripts).

> **The permanent fix lives on the host, not here.** If a machine needs waking on
> every run, disable Wi-Fi power save on it — check with
> `iw dev wlan0 get power_save`, and make it stick with a NetworkManager drop-in at
> `/etc/NetworkManager/conf.d/wifi-powersave-off.conf` containing
> `[connection]` and `wifi.powersave = 2`.
>
> fleet deliberately will not do this for you: reconfiguring a machine's networking
> as a side effect of *looking* at it is a worse surprise than a slow probe.

### `fleet herdr sync [host...]`

Make fleet hosts show up in the herdr you already have open, as herdr **saved
machines** — then switch to one with `prefix+w`. With no hosts it covers every
`#fleet` host except this machine; named hosts limit the set.

```bash
fleet herdr sync --dry-run        # what would be added; changes nothing
fleet herdr sync                  # add the missing ones (herdr may prompt)
fleet herdr sync pi-01 --json     # one host, machine-readable
```

Each host reports `already`, `saved`, `disabled`, `needs-approval` or `failed`
(`would-add` under `--dry-run`). herdr can prompt before preparing a remote
install, so without a terminal nothing is added and the exact
`herdr machine add <alias> --label <alias>` to run is printed. It only ever
adds — machines are never removed or renamed. Exits non-zero when any host is
`needs-approval` or `failed`. A host whose herdr server is turned off (`gff set
herdr.server.enabled false` there; `install_herdr.sh` leaves a guard at its
`~/.local/bin/herdr`) reports `disabled` and is left alone: its guard would
refuse the server `herdr machine add` needs. fleet asks every unsaved host at once (one
unattended command each, given up on after 10 s); one that does not answer is
treated as before. The tui's `S` key does the same for one host from
inside a herdr pane, and outside one it explains instead of starting a client
the guard would refuse. The question is asked under `--dry-run` too (nothing is
added). fleet looks for the guard at the installer's default path,
`~/.local/bin/herdr`: a host installed with `HERDR_REMOTE_LINK` set elsewhere
reads as enabled, and so does one that takes longer than 10 s to answer.

### `fleet tui`

Real output — `FLEET_DEMO=1 go test ./cmd/ -run TestDemoFrames` frame 14, with all three
panes open:

```text
╭────────────────────────────────────────────────────────────────────────────────────────────────╮
│ 🛰️  fleet dev (none)                                                                           │
│ ❓ ?: help  🔍 /: search  ● space: selection  🚀 u: update  📜 l: log pane                     │
│ 🗂️ h: host list  ⚠️ e: stderr pane  🖥️ s: ssh  🔄 r: refresh  🚪 q: quit                       │
╰────────────────────────────────────────────────────────────────────────────────────────────────╯
╭────────────────────────────────────────────────────────────────────────────────────────────────╮
│     HOST             COMMIT    BRANCH           LAST RUN      STATUS                 UPDATE    │
│ >   host-desktop     72392c9   main             2h ago        up-to-date                       │
│     host-edge        -         -                -             unknown (corrupt stamp)          │
│     host-lab         abc1234   feature/gff≠main 3h ago        divergent                        │
│     host-nano        9484943   main             2w ago        behind 24                        │
╰────────────────────────────────────────────────────────────────────────────────────────────────╯
╭────────────────────────────────────────────────────────────────────────────────────────────────╮
│ logs   following   tab: focus  l: hide                                                         │
│ !19:12:48 host-nano     │ WARNING: apt-get update failed; installs may be incomplete.          │
│ !19:12:48 host-pi       │ WARNING: grouped install failed; retrying individually...            │
╰────────────────────────────────────────────────────────────────────────────────────────────────╯
╭────────────────────────────────────────────────────────────────────────────────────────────────╮
│ errors — ⚠ 2 warnings on 2 hosts   following   tab: focus  e: hide                             │
│  19:12:48 host-nano     │ WARNING: apt-get update failed; installs may be incomplete.          │
│  19:12:48 host-pi       │ WARNING: grouped install failed; retrying individually...            │
╰────────────────────────────────────────────────────────────────────────────────────────────────╯

1/5 · ⚠ 2 warnings on 2 hosts
```

On a wide terminal (panel inner width of at least `pinsMinInner()`, 104 cells) the host
table adds a `PINS` column between `LAST RUN` and `STATUS` (`ok` / `N drift` / `-`, as in
`fleet status`). Narrower, it is hidden and a host with drift says so in the row tip.

The interactive dashboard. Framed panels provide unified visual structure and clear
discoverability for all actions. Opens **instantly** and streams rows in as each host
answers — a slow or unreachable host never blocks the view.

```sh
fleet tui
fleet tui --jobs 8                       # more concurrent updates
fleet tui --update-ref feature/x         # update targets that ref instead of main
```

| Key | Does |
|-----|------|
| `j` `k` `↓` `↑` | move cursor |
| `gg` / `G` | first / last host |
| `ctrl+d` / `ctrl+u` | half page down / up |
| `ctrl+f` / `ctrl+b` | page down / up |
| `/` | regex search — smartcase, live match count, inline error on a bad pattern |
| `n` / `N` | next / previous match (wraps) |
| `space` | toggle selection on the cursor host |
| `v` | visual range select (extend with motions) |
| `esc` | clear search / selection |
| `a` | select all — respects an active `/` filter |
| `u` | update the selection (or the cursor host) |
| `w` | wake the selection (or the cursor host) — rows tick `waking ⠋` |
| `F` | forget the remembered answers (including the saved preferences) |
| `s` | ssh to the cursor host (once is enough to prime a password-auth host) |
| `S` | attach the cursor host's **herdr** through the local client (`herdr --remote <alias>`) — copies land on *this* machine's clipboard, which a plain `s` session over ssh cannot do (see [docs/macos-keys.md](../../docs/macos-keys.md), "herdr over SSH"); needs a herdr installed here. Inside a herdr pane the client refuses to nest, so `S` instead saves the host as a herdr **machine** (`herdr machine add <alias> --label <alias>`, once — already-saved hosts are skipped) and the status line says `prefix+w` to switch the herdr you already have open to it. Before either, `S` asks the host whether its herdr server is turned off (`gff herdr.server.enabled=false` there) and says so on the status line instead of attaching; the status line shows `asking <host>…` while it waits, and a second `S` is ignored until the answer comes |
| `T` | **trust** a host whose SSH host key changed — runs `fleet trust` (compare fingerprints, type the alias) |
| `A` | **authorize** your public key on a host that refuses it and takes a password — runs `ssh-copy-id`. A keys-only host is not offered `A` (there is no password to log in with); its status line names `fleet keys enroll` instead |
| `p` / `P` | pull ssh config FROM / push it TO the cursor host (`fleet config pull\|push`) |
| `h` | show / hide the **host list** |
| `l` | show / hide the streaming **log** pane |
| `e` | show / hide the **stderr** pane (off by default) · on the confirm strip: edit the remembered answers |
| `tab` | move the vim keys between the visible panes |
| `J` / `K` | scroll the log pane |
| `gg` / `G` | (a stream pane focused) first line / resume following the tail |
| `/` `n` `N` | (a stream pane focused) search that pane, next / previous match |
| `r` | refresh — and after an update, hand the status dots back to the selection |
| `?` | help overlay |
| `q` | quit (guarded while updates run) |

`?` groups the keys into sections — **SSH & access** (`s` `S` `T` `A` `p` `P`), Update &
recover, Panes & history, Search & select, Navigate, General — in two columns on a
terminal at least 80 cells wide. A short terminal drops whole sections from the end,
so the access keys are the last to go.

**The status line tells you which key fixes the cursor row**, whenever nothing more
recent is being reported:

```text
1/1   gig: host key CHANGED — press T to compare fingerprints and trust
1/1   pi: refused our key — press A to authorize it (ssh-copy-id), or s once if it uses a password
1/1   nas: refuses this machine's key and takes no password — on a machine that already reaches it, run: fleet keys enroll me@10.0.0.42
1/1   nano: unreachable — press w to wake it
1/1   lab: 24 commits behind — press u to update
```

A row whose last update failed points at `H` (history), `e` (stderr) and `u` (retry).
`T`, `A` and `P` are different fixes on different machines: `T` repairs **your**
`known_hosts`, `A` adds your public key to **the host's** `authorized_keys`, and `P`
writes **the host's** `~/.ssh/config` (it needs a working login first). A reinstalled
host typically wants `T`, then `A`, then optionally `P`.

#### Three panes

The dashboard is three stacked panels you compose. The host table is on top; the log stream and
the stderr stream share the bottom. Hide any of them and the rest take the space — one visible
pane fills the viewport. Hiding the last one is refused, so there is no blank-screen state.

The **errors pane** exists because a host can print

```
WARNING: apt-get update failed; installs may be incomplete.
```

on stderr, exit **0**, and look like a clean `ok`. stdout and stderr are streamed on separate
pipes now, so that line lands in the errors pane, keeps a `!` gutter in the log (which still
shows everything, in arrival order), and puts `ok ⚠1` on the host's row without you opening
anything. The pane shows exactly the WARNING subset, not every stderr line: routine ssh/git/sudo
chatter (`Warning: Permanently added …`, git's fetch/checkout progress, the sudo prompt echo)
and a tool announcing news about ITSELF (gcloud's "components update" self-update nag, `npm warn`,
pip's `[notice]`) are real stderr but never count as a warning or appear in this pane — they're
still visible in the log pane if you want the raw stream. The per-host capture under
`~/.local/state/fleet/logs/` marks the same lines with `!! `, so a headless `fleet update` can be
read the same way afterwards, and `fleet history`'s `⚠N` column always agrees with what the pane
would have shown.

fleet's ssh never forwards YOUR locale to a host: whatever `LANG`/`LC_*` your shell (and
`SendEnv` in your own `~/.ssh/config` or `/etc/ssh/ssh_config`) would otherwise send is stripped
before every ssh invocation, so a host that never installed `en_US.UTF-8` falls back to its own
default instead of printing `setlocale: LC_ALL: cannot change locale` on stderr on every command
— which used to show up as a permanent, unfixable warning on an otherwise healthy host.

The status dot left of each hostname is **navy** when selected, and flips
**green** or **red** to report an update's outcome — so a finished wave reads at
a glance. The outcome stays on the dot until you press `r`, which puts every dot
back to showing the selection (the UPDATE column keeps its `ok` / `FAIL: …`, and
the run stays in `H` history), or until you select or deselect that host —
changing a finished host's selection always clears its outcome from the dot.
Deselecting a host mid-update leaves its update alone: the UPDATE column keeps
ticking and the outcome still lands on the dot. Each area (host list, log pane, help, answer form) is its own framed
panel.

Rows are colored by status (ok up-to-date · info behind · accent divergent ·
dim unknown · crit unreachable · warn auth-failed) and degrade cleanly on
terminals without color. The colors are the sdk's shared scheme
([`libs/tui/theme`](../libs/tui/theme)), the same in fleet, gff, gsl, mono and
gdash: palettes `dark`, `light`, `dark8` and `dark-daltonism`, picked by
`FLEET_THEME` or `SDK_THEME`, else `dark8` inside tmux (unless `COLORFGBG` is
set) or on an 8-color terminal, else your terminal's background
(`FLEET_THEME=dark-daltonism fleet` for red-green safe colors).

**Updates run concurrently in the background.** `u` prechecks each target with
`sudo -n true`, then updates up to `--jobs` (default 4) hosts at once *without
taking the terminal* — each row shows `queued → updating → ok/FAIL`, and the
TUI stays fully interactive: you can navigate, search, and even `r` refresh
while a wave runs (hosts being updated are excluded from the re-poll).

Background runs use `ssh -o BatchMode=yes`, so a host that unexpectedly asks
for a password **fails fast with the reason on its row** instead of hanging on
input it cannot receive. Hosts whose precheck says they *need* a password are
routed to a serial interactive handoff that runs after the background wave —
there the terminal is genuinely released so the sudo prompt reaches you.

**The log pane is on by default.** While idle it collapses to a single hint
line, so it costs the host list nothing; once output starts flowing it claims
its share. `l` splits the view: the host list keeps the top ~20% and a
framed pane below streams each in-flight host's output live, tagged with the
alias — each host in its own colour, so a concurrent wave stays readable. It follows the tail by default;
`J`/`K` scroll (which pauses following so the tail can't yank the view away
mid-read). `l` again restores the list to the full height. The per-host
progress column and `FAIL:` text are unchanged — the pane adds detail, it does
not replace the summary.

Pressing `u` again while a host is still updating leaves that run alone and
says so — it never starts a second install on top of a live one. Hosts that
have *finished* can be updated again freely; re-running clears the previous
`ok`/`FAIL` from the row.

**Unattended answers.** `u` opens a short form before anything runs — asked once
per **session**, not once per wave:

| Field | Feeds |
|-------|-------|
| sudo password | primes `sudo -S -v` on the host so install.sh's privileged steps actually run. Masked on screen; held in memory only; sent over ssh **stdin** — never argv or env, both of which are world-readable via `/proc`. Leave empty to skip privileged steps. |
| windows setup `[y/n/s]` | `WINSETUP_ANSWER` — install.sh's Windows desktop prompt (`s` = never ask again, recorded as a gff override) |
| WSL networking | `WSLNET_ANSWER` — install.sh's WSL networking prompt (`off\|nat\|bridged\|mirrored\|skip`, default `skip`: nothing is recorded; the existing setup is still detected and recorded) |
| force reset `[y/n]` | hard-resets each host onto the fetched commit instead of fast-forwarding — for a host whose branch has diverged. **Destructive**, so the host's entire current state (local commits *and* uncommitted files) is committed to a `fleet-reset/<ts>` branch first. The confirm gate calls it out in red. |
| gemini leftovers `[y/k/n]` | `GEMINI_TEARDOWN_ANSWER` — `yes` clean up, `keep` never ask again, `skip` this run only |

**The password is checked before the wave, not by it.** Committing the form asks ONE
target host whether the credential actually authenticates (the same `sudo -S -v` the
run will use, secret on stdin). A rejected password puts the cursor back on the field,
cleared, and says which host refused it — one retype instead of a fleet-wide failure,
which is what a single mistyped character used to cost. A host that cannot answer at
all (unreachable, no marker in the reply) is **not** a verdict on the password: the run
continues and says the check was skipped. An empty password is a deliberate answer
("skip privileged steps") and is never checked. The benign cases — already root, no
sudo installed, a credential that needs no password — all pass.

The credential is primed and used in the **same ssh session** as install.sh
(sudo's default `timestamp_type=tty` has no tty to key on over ssh, so it
falls back to the PPID of whatever process ran `sudo` — priming in a separate
connection is not guaranteed to carry). The prime is then **verified from a
forked child** (`sh -c 'sudo -n true; exit $?'` — the trailing command stops a bash `/bin/sh` from exec'ing sudo in place), not a bare check in the same shell —
a bare check shares the primer's PPID and always passes, even on a host where
install.sh's own children (a different PPID) never see the credential. A
rejected password is reported as a named failure on the row; a credential
that does not reach children instead **routes the host to the interactive
lane**, the same handoff a step that flat-out needs a terminal gets, with a
status line naming why. A host with `Defaults timestamp_type=global` (or
NOPASSWD) in sudoers has no PPID scoping to trip on and stays in the
background lane.

**Keeping password-sudo hosts in the streaming lane.** With
`fleet.update.sudo-timestamp-global` (on by default), on a host where the
credential you typed does not reach install.sh's children, the run installs
`/etc/sudoers.d/fleet-timestamp` (`Defaults:<user> timestamp_type=global`,
written, checked with `visudo -cf`, and installed by root from a root-owned
temp file) using the credential it just primed, prints a line saying so, and
carries on streaming instead of dropping to the interactive lane. It is a
one-time change per host; delete the file to undo. If the drop-in turns out
to change nothing (your `/etc/sudoers` does not include `sudoers.d`), the run
removes it again, says so, and the host takes the interactive lane with a
status line naming that cause. The
trade-off: for sudo's timeout (about 15 minutes) any process running as you
on *that* host can sudo without a prompt. The password itself never leaves
the priming shell — forwarding it to the children was reviewed and rejected,
because anything inside install.sh's tree could then read the reusable
password rather than merely gain root on one box.

The default is **on**, deliberately: it only ever fires when you have already
typed the sudo password for that host, the change is announced in the stream
and the captured log, and one file undoes it — whereas the alternative is the
streaming TUI suspending itself to re-prompt for a password you just typed.
On a host whose sudoers is managed centrally, `gff set
fleet.update.sudo-timestamp-global false` restores the interactive fallback.
Either way the flag is fail-closed: if gff or the key cannot be resolved, no
host is changed.

**Answers are sticky.** They survive `esc`, selection changes, and every later
wave, so a fleet-wide update applies *the same* answers everywhere without you
retyping them — retyping is exactly how two waves end up diverging. On later
waves `u` skips the form and goes straight to the confirm strip, which shows
what is about to be applied:

```text
update 7 host(s) → main: web-01, web-02, db-01, …
  answers: sudo •••••• · windows s · gemini keep   y: go  e: edit answers  n/esc: cancel
```

That display is the point: the old design forgot the answers between waves, so
it never had to show them. This one remembers, so it shows them every time.

- `e` on the confirm strip reopens the form, pre-filled.
- `F` forgets everything, credential included, and deletes the saved preferences.
- The **credential is never written to disk** and dies with the process. Only
  `windows` and `gemini` persist, to `~/.config/fleet/answers.json` (`0600`) —
  the on-disk type has no field for a credential, so it cannot leak there even
  by accident.

**Targeting a subset.** `a` selects everything currently visible, and it respects
an active search — so `/feature` then `a` then `u` updates exactly the hosts on
a feature branch, which is what the `BRANCH` column is for.

Selection and cursor are keyed by host **alias**, not row position, so the
worst-first re-sort that happens as rows stream in never moves your cursor or
corrupts a selection.

### `fleet update <host>...`

Brings hosts current from a **plan** — a small YAML file, `fleet.yaml`, naming the
repos on every host and a dependency graph of steps to run in them. Hosts run one
at a time (an interactive step cannot share a terminal); within a host the steps
run in dependency order, a failed step blocks only its dependents, transient
failures retry with backoff under per-attempt timeouts, and one line per step is
reported at the end.

**With no plan file, nothing changes**: the built-in plan is exactly the old
`fleet update` — `fetch` → checkout `main` → `merge --ff-only` → `./install.sh`
over `ssh -t` — byte for byte on the wire.

**The machine you are sitting at is updated in place, not over ssh.** When a
host turns out to be the machine `fleet` is running on, `update`, `status` and
the dashboard's probes and updates run its commands in a local shell: your own
shell, started in your home directory, with the same script text ssh would
have carried. A machine that reaches itself over ssh gets a session with no
desktop behind it, and on macOS that session cannot read the login keychain,
so a private HTTPS remote failed its `sync` step with `could not read Username
for 'https://github.com'` while every other host passed.

A host counts as this machine only when `ssh -G <alias>` says the connection
would land here as you: the address ssh would dial is loopback, one of this
machine's, its hostname, or on a Mac its Bonjour name (`<LocalHostName>.local`,
the name that follows it across Wi-Fi and Ethernet); the user is you; the port
is 22; and there is no `ProxyJump` or `ProxyCommand`. Anything else stays on
ssh, and so does everything under WSL. A batch step still has no terminal, an interactive step
still owns it (Ctrl-C stops the step, not `fleet`), and a timeout kills the
whole step. The capture header of such a run carries `via=local`.
When a host fails over ssh with `could not read Username for
'https://github.com'`, `fleet update` prints a hint: if that host is the machine
you are on, fleet did not recognise it (compare `ssh -G <alias>`'s hostname with
`hostname` and `scutil --get LocalHostName`), and the macOS keychain holding gh's
token is locked over ssh; otherwise the host needs a git credential helper (`gh auth setup-git` for GitHub). `FLEET_NO_LOCAL=1` sends every host over ssh again. The dashboard's `s` shell
and provider handoffs still open an ssh session to the row, this machine
included.

```sh
fleet update web-01                          # built-in plan, or your fleet.yaml if present
fleet update web-01 --ref v1.2.0             # point the (sole / dotfiles) repo at a tag or branch
fleet update web-01 --ref scripts=release    # per-repo form when the plan has several
fleet update web-01 db-01 --dry-run          # print every script that WOULD run; send nothing
fleet update web-01 --file ./fleet.yaml      # an explicit plan (skips gff resolution)
fleet update init                            # write the starter plan to ~/.config/fleet/fleet.yaml
fleet update init --print                    # ...or just show it
```

| Flag | Does |
|------|------|
| `--local skip\|rescue\|carry` | override every repo's local-changes policy (table below) |
| `--force` | alias for `--local rescue` — the pre-plan meaning, unchanged |
| `--no-restore` | leave each host on the target branch; never re-apply a carried stash |
| `--reset` | hard-reset onto the fetched commit instead of fast-forwarding — for a diverged host. **Destructive**, so the clone's whole state is committed to `fleet-reset/<ts>` first. Incompatible with `carry` |
| `--timeout D` | override every **batch** step's per-attempt timeout (interactive steps keep the plan's) |
| `--no-retry` | run every step at most once |
| `--ref B` / `--ref repo=B` | target a ref; repeatable. Bare `B` picks the repo named `dotfiles`, or the plan's only repo |
| `--list-inputs` | describe every value this plan needs, then exit (needs no host) |
| `--input <id>=<v>` | a value for a plan-declared input; `<id>=@<file>`, `<id>=env:<NAME>`, or `<host>:<id>=...` for a per-host one; repeatable |
| `--file PATH` | read this plan; must exist |
| `--dry-run` | print the plan source, every effective script and each step's timeout/retry; touch no runner |
| `--json` (global) | the report as one JSON document, nothing else |

#### `fleet.yaml` — the plan

`fleet update init` writes this starter (it is the built-in plan, and it is what
`opt/etc/fleet/fleet.yaml` in this repo contains):

```yaml
# fleet.yaml — the fleet-update plan.
# With no repos/steps overridden this is byte-for-byte today's `fleet update`:
# fetch+ff-only dotfiles under ~/git, then re-run ./install.sh interactively.
version: 1
update:
  # root: where relative repo paths resolve (repos.<name>.path defaults to <name>).
  root: ~/git
  repos:
    dotfiles:
      path: dotfiles
      branches: [main]
      # local: skip|rescue|carry (default skip); restore: true|false (default true)
  steps:
    - id: dotfiles.sync
      kind: sync
      repo: dotfiles
    - id: dotfiles.install
      kind: run
      repo: dotfiles
      run: ./install.sh
      interactive: true
      needs: [dotfiles.sync]
```

The full schema, with every default:

```yaml
version: 1                              # must be 1
update:
  root: ~/git                           # absolute or ~/ path; relative repo paths resolve under it
  baseline: <repo name>                 # which repo the STATUS column tracks (see below)
  inputs:                               # values the plan needs before it can run (see below)
    - id: <lower_snake>                 # required; the name used by --input
      prompt: "..."                     # what to ask
      type: text | password | bool | choice     # default text; password implies confidential; bool is true|false
      secret: true                      # confidential: delivered over stdin, never argv
      scope: run | host                 # default run (once per run) vs once per host
      env: UPPER_SNAKE                  # variable to export; default = the id upshouted
      flag: <gff.flag.key>              # instead of an env var: `gff set` it on the host
      options: [a, b]                   # choice only
      default: a                        # static fallback
      default_from: <shell>             # ...or let the HOST find it (runs there)
      validate: <regexp>                # POSIX ERE; checked before the fleet is touched (and on the host for a discovered value)
      description: |                    # the longer "what is this for"
        ...
      needed_by: [<step id>, ...]       # default: every run step
  defaults:                             # merged into every step, field by field
    timeout: 30m                        # per ATTEMPT; 0 = none; interactive steps default to 0
    retry:
      attempts: 1                       # >= 1; 1 = no retry
      on: [transport]                   # transport | timeout | any | <exit code> ...
      backoff: { initial: 5s, factor: 2, max: 2m, jitter: true }
  repos:
    <name>:                             # ^[a-z0-9][a-z0-9._-]*$
      path: <rel | /abs | ~/...>        # default = <name>; [A-Za-z0-9._/-], no "..", no leading "-"
      url: <https:// | ssh:// | git@…>  # optional; lets a MISSING clone be cloned (that clone is the one network call)
      stamp: ~/.local/state/<n>/install-stamp   # what this repo's entry point writes on a host;
                                        # required for a status column (no convention, no guessing)
      branches: [default]               # "default" = the remote HEAD, only allowed first; the rest are branch names
                                        # (a tag works only as the sole entry — multi-entry lists are branches)
      local: skip                       # skip | rescue | carry — what to do with a DIRTY clone (table below)
      restore: true                     # put the host back on the branch it was on (and re-apply a carried stash)
  steps:
    - id: <id>                          # ^[a-z0-9][a-z0-9._-]*$, unique
      kind: sync | run | gh-auth
      repo: <name>                      # sync: required; run: optional (adds `cd <path> &&`); gh-auth: forbidden
      run: <shell>                      # run only, required; VERBATIM — no quoting, no filtering (see trust boundary)
      runs_on: host                     # run only; workstation = the machine fleet runs on, once per host (below)
      interactive: false                # run only; true = `ssh -t`, terminal handed over, never retried
      hostname: github.com              # gh-auth only
      needs: [<id>, ...]                # existing ids, not self, acyclic
      expect: { exit: [0] }             # exit codes that count as ok, each 0..255
      on_failure: stop                  # stop = dependents are dep-fail; continue = they run, host still fails
      timeout: <duration>               # overrides defaults.timeout for this step
      retry: { attempts: 3, on: [transport, timeout], backoff: {...} }   # merges over defaults; forbidden on interactive steps
```

Unknown keys are errors (`KnownFields`), and every fault in the file is reported
at once — a plan with two mistakes costs one round-trip, not two.

Step kinds:

- **`sync`** — a read-only precheck (`state=missing|clean|dirty|in-progress branch=…`),
  then exactly **one** network call: `git fetch origin <b>` + `merge --ff-only` for a
  single branch (the old string), one `fetch origin b1 b2 …` for several (extras are
  fast-forwarded only when the local branch is an ancestor of its remote, otherwise
  `skipped(diverged)`), the remote HEAD for `default`, or a `git clone` when the path
  is missing and a `url` is set. A merge or rebase in progress is skipped under every
  policy.
- **`run`** — `cd <path> && <run>` (or just `<run>` with no `repo`), batch or, with
  `interactive: true`, over `ssh -t`. `WINSETUP_ANSWER` / `GEMINI_TEARDOWN_ANSWER` / `WSLNET_ANSWER`
  from your local environment are exported into run steps only.
  `runs_on: workstation` runs it on the machine you are typing on instead, once per
  host, with the host's ssh alias in `$FLEET_HOST`: for a check, or a fix, the host
  cannot do for itself before it is updated. It is sent no inputs and no sudo password
  (it does see your own environment), and cannot be interactive. With a `repo:` it
  starts in that same path on your machine, so the checkout must be there too. Steps
  for different hosts in one fleet take turns. Nothing else is locked: updating your own machine,
  or a second fleet, can change that checkout meanwhile, so keep the step safe to run beside one.
  Under WSL fleet can't tell which host is your machine: updating it puts a carried branch back
  before a later workstation step. Closing `fleet tui`'s terminal leaves a running step to finish, and quitting it at once (a third `q`) can too. Lines it writes to stderr starting `WARNING:` show as
  warnings, in the report too, so a check that should not stop the update prints one and exits 0. An older
  fleet refuses a plan with this key: update fleet on every workstation first.
- **`gh-auth`** — `gh auth status` in batch; only if that fails, `gh auth login --web`
  + `gh auth setup-git` interactively, then one re-check. An authenticated host makes
  zero interactive calls; `gh` missing reads `gh not installed`, not an auth failure;
  no token, `GH_TOKEN`, `GITHUB_TOKEN` or `--with-token` ever appears in a remote string.

#### Values the plan needs — `inputs:`

A shared plan cannot hardcode which cluster node a machine is, must not carry a join
credential, and has no way to turn a repo's feature on for one host. `inputs:` declares
those, and fleet collects them before the first host is contacted — discovering a
missing value halfway through a fleet leaves half of it converged.

```yaml
update:
  inputs:
    - {id: node,   scope: host, env: CONVERGE_NODE, prompt: "which node is this host?"}
    - {id: ollama, scope: host, type: bool, flag: converge.ollama.enabled}
    - {id: k3s_join,  type: password, env: K3S_TOKEN, needed_by: [pg.converge]}
```

```sh
fleet update h1 --input h1:node=jetson1 --input h1:ollama=true --input k3s_join=@<path>
fleet update h1 --input k3s_join=env:<NAME>          # ...or from the environment
```

Three ways a value is delivered, each picked for what it protects:

| Kind | Delivery |
|---|---|
| plain | `export <ENV>=<value>;` in the step's preamble — the `export` form, never `VAR=x cmd`, which scopes to the `cd` and never reaches the script |
| `flag:` | `( cd <repo> && gff set <key> <value> )` before the step, so answering a question turns the feature on **in that host's gff state**. A failure here exits `94`, distinct from a script failure: a switch that silently stayed off is the whole problem this removes. A value the host *discovered* (`default_from:`) is set **only if it differs from what gff already resolves** — the common `default_from: gff get <flag>` pattern therefore changes nothing and writes nothing, so a later `boolDefault` change in the repo still reaches the host; only a value you `--input` is pinned outright |
| `secret:` / `type: password` | written to the step's **stdin** and read into the environment there (`IFS= read -r ...; export ...`). It never appears in the remote command line, which is world-readable through `/proc` on the host |

**A host that can answer for itself is never asked.** `default_from:` is a command
fleet runs **on the host** when the operator supplied nothing — the node name this
machine is already registered as, the join token already on its disk:

```yaml
- id: node
  scope: host
  env: CONVERGE_NODE
  default_from: make -s --no-print-directory -C ~/github/<org>/playground/k3s k3s-node
  validate: '^[a-z][a-z0-9]*$'
- id: joinkey
  type: password
  env: K3S_TOKEN
  default_from: sudo -n cat /var/lib/rancher/k3s/server/node-token
```

For a confidential value this is the *better* path, not merely the friendlier one: the
value is computed in the remote shell and **never travels** — not over stdin, not in
fleet's memory, not in any command text.

Discovery that comes up empty **fails the step** (`95`) rather than exporting a blank:
converging with an empty node name is worse than not converging. A `validate:` rule is
applied to what the host found as well, so a half-read token is caught there too — on
the host, through `grep -E`, which is why a rule must be **POSIX ERE**: `[0-9]` not `\d`,
`[[:space:]]` not `\s`, no `(?i)`. A rule using Go-only syntax is refused when the plan is
read, since it would pass every local check and then fail on the host.

A flag-bound input honours its `default:` the same way an answer is honoured — with
`gff set`, not an environment variable — and a `default_from:` flag input sets the flag
to whatever the host found.

A **secret may not carry a static `default:`**: the plan file is plain text, and the
value would then travel as a literal on every host's command line. `default_from:` is the
fallback for a secret, computed on the host.

**In the TUI**, a plan's inputs are applied exactly as above for every value the plan can
answer on its own — a `default:`, a `default_from:` — but the TUI has no form for the
values only an operator can supply. A plan that needs one is **refused before any host
is contacted**, with the missing ids named, and points at `fleet update --input`.

`--list-inputs` prints what a plan needs and where each value comes from, so you do not
have to read the plan to find out:

```
  node — which k3s node is this host?
      text, once per host, arrives as $CONVERGE_NODE
      default: found on the host (make -s --no-print-directory -C … k3s-node)
      must match: ^[a-z][a-z0-9]*$
      The name this machine is registered as in k3s/cluster.yaml. Registry
      entries target it through placement.node, so it must match exactly.
```

**A confidential value is never a literal on the command line.** `--input k3s_join=<value>`
is refused — local argv is world-readable through `/proc` too — so it must come from
`@<file>` or `env:<NAME>`.

**A confidential value cannot go to an `interactive: true` step**, whose stdin is the
operator's terminal; there is nowhere to put it but argv. fleet refuses the plan up
front and says so. Make the step batch (the TUI primes sudo for it) or have the script
prompt for the value itself. The exception is a secret nobody supplied that the host
finds for itself through `default_from:` — nothing travels, so nothing needs a channel.
An input's `needed_by:` may only name `run` steps: a sync or gh-auth step never receives
a preamble or stdin, so a value bound to one could only be demanded and then dropped.

`--dry-run` prints the **effective** script, preamble included, so the `gff set` that
will change the host is visible before anything runs — and the confidential value is
not, because it is a `read` from stdin rather than text in the command.

#### What the status column tracks — `baseline:` and `stamp:`

`fleet status` and the TUI answer "what has this host actually converged to". That is
two facts about **one repo**: the local baseline (`--repo` + `--ref`) and the stamp
file the host wrote. The plan names the repo and the stamp, so the two can never
disagree:

```yaml
update:
  baseline: playground
  repos:
    playground:
      path: ~/github/<org>/playground
      url:  git@github.com:<org>/playground.git
      stamp: ~/.local/state/playground/install-stamp
```

With no `baseline:`, the repo named `dotfiles` is used; failing that, the only repo,
when there is exactly one. Several repos and no way to tell which is the subject is a
question for the plan author — fleet says so instead of guessing.

**`stamp:` is declared, never conventional.** A baseline repo without one has no status
data, and naming the missing field beats reporting every host as `unknown` against a
path no entry point writes. The one exception is compatibility, not convention: a
baseline repo named `dotfiles` with no `stamp:` keeps `~/.local/state/dotfiles/install-stamp`,
because every plan written before this feature looks exactly like that and an upgrade
must not turn `fleet status` into a hard failure.

Once a repo's plan is in play, dotfiles is not consulted at all — the baseline, the
stamp and the branch column all come from that repo.

#### Which repo — `--repo`

`--repo` is the repo fleet operates on: its plan is discovered (below) and it is the
status baseline. It defaults to **the git work tree you are standing in**, so
`cd ~/github/<org>/playground && fleet update <host>` runs *that* repo's plan; outside
any work tree it falls back to `~/git/dotfiles`. An explicit `--repo` always wins.

Standing inside the dotfiles default is not treated as *choosing* a repo — that keeps
the resolution order below byte-identical for everyone who simply runs `fleet` from
their dotfiles checkout.

#### Which plan runs — resolution order

1. `--file PATH` — must exist; skips everything below. A file that fails the
   ownership/mode check is a hard error here: you named it, so you get the reason.
2. gff `fleet.update.enabled` — `false` pins the built-in plan regardless of any file.
   Discovery is not a way around that switch.
3. **The repo's own plan, when the repo was chosen** (an explicit `--repo`, or a cwd
   inside it). First hit wins:

   | | |
   |---|---|
   | 1 | `<repo>/fleet.yaml` |
   | 2 | `<repo>/.github/fleet.yaml` |
   | 3 | `<repo>/.fleet/fleet.yaml` |
   | 4 | `<repo>/opt/etc/fleet/fleet.yaml` — the dotfiles layout, which predates discovery |

   The `plan:` line says where it came from:
   `plan: <path> (discovered in <repo>)`.
4. gff `fleet.update.config` — `home` (the default) is `~/.config/fleet/fleet.yaml`
   (`$XDG_CONFIG_HOME/fleet/fleet.yaml`); `repo` is `<--repo>/opt/etc/fleet/fleet.yaml`,
   the **tracked team plan** in the local dotfiles clone. Switch with
   `gff set fleet.update.config repo`.
5. That file missing ⇒ **the repo's own plan**, if one was discovered. This is the
   "a real plan beats the built-in default" case, and it is why an unchosen repo still
   gets its plan — it just never displaces a selection you already made.
6. Nothing at all ⇒ the built-in plan, and the report says so:
   `plan: built-in default (no ~/.config/fleet/fleet.yaml)`.

**A discovered plan that fails the mode check is skipped, not fatal.** git does not
record the group-write bit, so a clone made under umask `002` (Ubuntu's default) has a
`664` plan file — an entirely ordinary state that, before discovery, `fleet` only met
when you pointed it at that file on purpose. (dotfiles' own `install.sh` normalises the
tracked plan's mode on every host, so this stops recurring after the next update.) Now that fleet finds it on its own, the
same hard failure would break `fleet` for anyone merely standing in such a repo. So a
discovered candidate that fails is reported on stderr with the fix and the search moves
on:

```
warning: skipping discovered plan <path>: … refusing a group/world-writable plan file …
         (if the mode is the problem: chmod g-w <path>)
```

gff is **fail-open** here: gff missing, a key unknown, a bad selection — all behave as
enabled + `home`, with the reason appended to the `plan:` line. Lookups are scoped to
the `--repo` checkout's live feature file, never the current directory.

A plan file that is present must be **owned by you and writable by nobody else**, or
`fleet update` refuses it. World write is always refused. Group write is accepted in one
case only: the group is provably yours alone. That means a Linux host whose accounts all
come from sources that can be listed in full (`files` and `systemd` in `nsswitch.conf`),
where the file's group is your primary group, has no other member, and is no other
account's primary group. That is the user-private group Debian, Ubuntu and Raspberry Pi
OS give every user, and it is why git leaves a tracked plan `664` there. Anything that
cannot be shown (macOS, an LDAP or sssd directory, a shared group, a failed lookup) is
refused, and the message says which. It is checked on every load, so a group that gains a
member is refused the next time. That is the whole trust boundary: `run:` is executed
verbatim, exactly as written — it is not quoted, filtered or inspected, because a
plan file is executable config in the same sense a Makefile is. What protects you is
who can write the file, and `--dry-run`, which prints the exact bytes that would go
over the wire so you can read them before anything runs.

#### Local changes on the host — `local:` policy

`sync` never clobbers work. What it does with a **dirty** clone is the repo's policy
(overridable fleet-wide with `--local`, and `--force` still means `rescue`):

| State on the host | `skip` (default) | `rescue` (`--force`) | `carry` |
|---|---|---|---|
| clean, on the target branch | sync | sync | sync |
| clean, on another branch (or detached) | switch, sync, steps, **switch back** | same | same |
| dirty (tracked edits and/or untracked files) | **skip** — dependents blocked | `git add -A` onto `fleet-rescue/<ts>`, materialised as a worktree under `~/.local/state/fleet/rescue/<repo>/<ts>`; then sync, steps, switch back | `git stash push -u` (SHA captured), switch, sync, steps, then `checkout <orig>` + `stash apply <sha>` + `stash drop <sha>` |
| merge / rebase in progress | skip | skip | skip |
| missing, `url:` set | clone | clone | clone |
| missing, no `url:` | fail | fail | fail |

Restore rules, under every policy:

- The host is put back on the branch it was on **by default**; `restore: false` on
  the repo or `--no-restore` leaves it on the target (noted on the step, not a failure).
- Restore is **cleanup, not a dependent**: it runs after the last step that uses the
  repo even if that step failed, and immediately if the sync itself failed after
  switching or stashing. It has its own fixed policy (3 attempts, transport only, 5m).
- A carried stash is dropped **only after a clean apply**. On a conflict it is kept and
  the report names it: `restore-failed stash=<sha> branch=<orig>`. Manual recovery on
  the host is then `git checkout <orig> && git stash apply <sha>`.
- Why `carry` may use a stash when the old rescue could not: the old proposal was
  `stash push` + `git branch <n> stash@{0}`, and a branch cut from a stash commit does
  **not** contain the untracked files (they live in `stash^3`). `carry` pushes with `-u`
  and restores with `stash apply <sha>` — the entry itself, by SHA, never `stash@{0}` or
  `pop` — which re-applies the whole entry, untracked files included.

#### Retries and timeouts

| Setting | Default | Meaning |
|---|---|---|
| `timeout` | `30m` batch, `0` (none) interactive | per **attempt**; on expiry the local `ssh` is killed (the remote job is not — it keeps running), the step reads `timed out after 30m` |
| `retry.attempts` | `1` | total attempts; the whole script re-runs |
| `retry.on` | `[transport]` | which failures retry: `transport` (ssh exit 255 / dial failure), `timeout`, `any`, or an exit code such as `75`. An **expected** exit is never retried |
| `retry.backoff` | `5s × 2, max 2m, jitter` | wait before attempt *n* is `min(max, initial × factor^(n-1))` ± 50 % |
| interactive steps | — | never auto-retry (a retried `install.sh` would re-ask everything), never get a deadline unless the plan sets one; `--timeout` does not touch them |
| `<repo>.restore` | fixed | 3 attempts, transport only, 5m — `--no-retry` / `--timeout` do not apply |

`--no-retry` forces one attempt everywhere; `--timeout D` overrides every batch step.
Each attempt writes `=== step <id> attempt a/n (after <wait>) ===` into the run log.

#### The report

The first line names the plan source. Then, per host, `=== host ===` and one line per
step — `ok|FAIL|skip|dep-fail <id> [exit N] [attempt a/n] [timeout] <duration> <notes|reason>`
— then `log: <path>` pointing at the full capture under `~/.local/state/fleet/logs/`
(every CLI run is teed there, header `fleet update — host=H plan=<source> mode=<fast-forward|FORCE RESET> started=<RFC3339>`;
a capture that cannot be opened never costs the update). Exit status is non-zero with
`N host(s) not updated` if any step on any host is not `ok`. `--json` emits
`{ "plan": …, "reports": [ … ] }` with every field of every step, verbatim.

#### Console demo (real output, `--dry-run`; host alias and home redacted)

A two-repo plan with a `gh-auth` gate, `local: carry` on dotfiles, and a `make` step
that tolerates exit 2 and does not block anything:

```yaml
version: 1
update:
  root: ~/git
  defaults:
    timeout: 30m
    retry: { attempts: 3, on: [transport], backoff: { initial: 5s, factor: 2, max: 2m, jitter: true } }
  repos:
    dotfiles:
      branches: [main]
      local: carry
    scripts:
      path: work/scripts
      url: git@github.com:example/scripts.git
      branches: [default]
  steps:
    - id: gh
      kind: gh-auth
    - id: dotfiles.sync
      kind: sync
      repo: dotfiles
      needs: [gh]
    - id: dotfiles.install
      kind: run
      repo: dotfiles
      run: ./install.sh
      interactive: true
      needs: [dotfiles.sync]
    - id: scripts.sync
      kind: sync
      repo: scripts
      needs: [gh]
    - id: scripts.make
      kind: run
      repo: scripts
      run: make install
      needs: [scripts.sync]
      expect: { exit: [0, 2] }
      on_failure: continue
      timeout: 10m
```

```console
$ fleet update <host> --dry-run --file $TMPDIR/fleet.yaml
plan: $TMPDIR/fleet.yaml
=== gh (gh-auth) ===
  check: command -v gh >/dev/null 2>&1 || exit 127; gh auth status -h github.com >/dev/null 2>&1
  login (if check fails, interactive): gh auth login -h github.com --web --git-protocol https && gh auth setup-git -h github.com
  timeout=30m0s retry=3 on=[transport]
=== dotfiles.sync (sync) ===
  precheck: if [ ! -e ~/git/dotfiles/.git ]; then echo "state=missing"; else cd ~/git/dotfiles && g=$(git rev-parse --git-dir) && if [ -e "$g/MERGE_HEAD" ] || [ -d "$g/rebase-merge" ] || [ -d "$g/rebase-apply" ]; then s=in-progress; elif [ -n "$(git status --porcelain)" ]; then s=dirty; else s=clean; fi; b=$(git symbolic-ref -q --short HEAD || echo detached); echo "state=$s branch=$b"; fi
  sync (local=carry): cd ~/git/dotfiles && orig=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD) && echo "fleet: orig=$orig" && ts=$(date -u +%Y%m%dT%H%M%SZ) && { [ -z "$(git status --porcelain)" ] || { git stash push -q -u -m "fleet-carry $ts" && echo "fleet: carried stash=$(git rev-parse stash@{0}) from=$orig"; }; } && git fetch origin main && git checkout main && git merge --ff-only FETCH_HEAD; rc=$?; now=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD); [ "$orig" = "$now" ] || echo "fleet: switched $orig -> $now"; exit $rc
  timeout=30m0s retry=3 on=[transport]
=== dotfiles.install (run) ===
  run (interactive): cd ~/git/dotfiles && ./install.sh
  timeout=0s retry=3 on=[transport]
=== scripts.sync (sync) ===
  precheck: if [ ! -e ~/git/work/scripts/.git ]; then echo "state=missing"; else cd ~/git/work/scripts && g=$(git rev-parse --git-dir) && if [ -e "$g/MERGE_HEAD" ] || [ -d "$g/rebase-merge" ] || [ -d "$g/rebase-apply" ]; then s=in-progress; elif [ -n "$(git status --porcelain)" ]; then s=dirty; else s=clean; fi; b=$(git symbolic-ref -q --short HEAD || echo detached); echo "state=$s branch=$b"; fi
  clone (if missing): mkdir -p "$(dirname ~/git/work/scripts)" && git clone -q 'git@github.com:example/scripts.git' ~/git/work/scripts && cd ~/git/work/scripts && b1=$(git symbolic-ref -q --short HEAD)
  sync (local=skip): cd ~/git/work/scripts && orig=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD) && echo "fleet: orig=$orig" && git fetch origin && { b1=$(git symbolic-ref -q --short refs/remotes/origin/HEAD); b1=${b1#origin/}; [ -n "$b1" ] || { b1=$(git ls-remote --symref origin HEAD | sed -n 's|^ref: refs/heads/\(.*\)[[:space:]]HEAD$|\1|p') && [ -n "$b1" ] && git remote set-head origin "$b1"; }; [ -n "$b1" ] || { echo 'fleet: cannot resolve the default branch' >&2; exit 3; }; } && git checkout -q "$b1" && git merge --ff-only "origin/$b1"; rc=$?; now=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD); [ "$orig" = "$now" ] || echo "fleet: switched $orig -> $now"; exit $rc
  timeout=30m0s retry=3 on=[transport]
=== scripts.make (run) ===
  run: cd ~/git/work/scripts && make install
  timeout=10m0s retry=3 on=[transport]
```

(`dotfiles.install` shows the merged `retry=3`, but interactive steps are forced to one
attempt at run time.) The same command with no plan file names its source and is the
old update exactly:

```console
$ fleet update <host> --dry-run
plan: built-in default (no $HOME/.config/fleet/fleet.yaml)
=== dotfiles.sync (sync) ===
  precheck: if [ ! -e ~/git/dotfiles/.git ]; then echo "state=missing"; else cd ~/git/dotfiles && g=$(git rev-parse --git-dir) && if [ -e "$g/MERGE_HEAD" ] || [ -d "$g/rebase-merge" ] || [ -d "$g/rebase-apply" ]; then s=in-progress; elif [ -n "$(git status --porcelain)" ]; then s=dirty; else s=clean; fi; b=$(git symbolic-ref -q --short HEAD || echo detached); echo "state=$s branch=$b"; fi
  sync (local=skip): cd ~/git/dotfiles && orig=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD) && echo "fleet: orig=$orig" && git fetch origin main && git checkout main && git merge --ff-only FETCH_HEAD; rc=$?; now=$(git symbolic-ref -q --short HEAD || git rev-parse HEAD); [ "$orig" = "$now" ] || echo "fleet: switched $orig -> $now"; exit $rc
  timeout=30m0s retry=1 on=[transport]
=== dotfiles.install (run) ===
  run (interactive): cd ~/git/dotfiles && ./install.sh
  timeout=0s retry=1 on=[transport]
```

#### `fleet update init`

Writes the starter plan to the resolved location (`~/.config/fleet/fleet.yaml`, dir
`0700`, file `0644`) and refuses to overwrite without `--overwrite`; `--file PATH`
writes elsewhere; `--print` writes to stdout instead. It **shadows a host named
`init`** — `fleet update init` is always this verb.

> **Note:** the install-stamp that `status` reads is written by `install.sh`, so
> a host only starts reporting a real commit/age once it has run an `install.sh`
> that *contains* the stamp step. Until then it reads `unknown` — correctly, not
> as an error.

### `fleet pins status` / `bump` / `apply`

Version-pin management for the tools `install.sh` installs. The manifest is
[`opt/profiles/versions.tsv`](../../opt/profiles/versions.tsv): one row per tool with a
**track** (`pin` = exact, `floor` = at least, `latest` = follow upstream), the version
(or `@file`, e.g. Go's `@.go-version`), the upstream to check, the converging installer
(`-` = report-only, needs install.sh), and the probe that prints the installed version.
The installers read their default version from the same file through `opt/lib/pins.sh`, so a
bump reaches **every** host on its next install, not just new ones.

```sh
fleet pins status                  # each pin vs its latest upstream release (gap: patch/minor/major)
fleet pins status --installed      # THIS host vs the pins: ok | drift | missing | unknown
fleet pins bump yq sops            # rewrite those pins to latest (--all: every pin behind)
fleet pins bump go --to 1.26.3     # an exact version, no network
fleet pins apply                   # run the installer of every drifted tool, once each
fleet pins apply vault --dry-run   # named tools may also be missing; dry-run prints the plan
```

`status` uses `$GITHUB_TOKEN` (or `gh auth token`) for the GitHub API. A failed lookup
marks only that row `error`. `bump` only edits the manifest, so you land it like any
change (`/sync`, gss). Choose the mode per host with gff: `gff set pins.track.mode latest`
makes every installer follow upstream, `pin` forces concrete pins even on `latest` rows,
and `manifest` (the default) honours each row.

**Fleet rollout without the interactive install.sh:**

```sh
fleet update --file opt/etc/fleet/pins.yaml web-01 db-01   # sync → rebuild fleet → fleet pins apply
```

Every managed installer writes to `~/opt/bin` without sudo, so this runs in the batch
lane. A weekly workflow (`.github/workflows/pins-report.yml`) keeps one issue,
*pins: upstream drift report*, listing pins behind upstream.

### `fleet discover`

Lists every concrete host in `~/.ssh/config` and whether it's already in the
fleet — the `available` rows are the ones you can adopt. `--json` for scripts.

```sh
fleet discover
# HOST             HOSTNAME             STATUS
# nano             10.0.0.5             available
# web              10.0.0.1             in-fleet
#
# 1 host(s) available — adopt one with `fleet add <alias>`,
# or all of them with `fleet discover --add-all`

fleet discover --add-all              # adopt every available host (confirms first)
fleet discover --add-all --dry-run    # show the resulting config, write nothing
fleet discover --add-all --yes        # non-interactive
```

`--add-all` marks every available host in **one pass**, so the whole batch is a
single write and a single backup rather than one per host — a partial write to
`~/.ssh/config` would cost SSH access to every machine. It names the hosts and
asks before touching anything, does nothing when everything is already in the
fleet (no write, no backup), and is fully reversible: `fleet remove <alias>`
restores the original block byte-for-byte.

### `fleet add` / `fleet remove`

`add` has two modes and picks automatically:

- **Adopt** — if the alias is *already* a Host block in `~/.ssh/config`, `add`
  just marks it `#fleet` in place, preserving every directive. No `--hostname`,
  because ssh already knows how to reach it. This is the common case.
- **Create** — if the alias is *not* in the config, `add` writes a new marked
  block; that genuinely needs `--hostname`.

```sh
fleet add nano                                         # adopt an existing entry
fleet add web-02 --hostname 10.0.0.22 --user deploy    # create a new #fleet block
fleet add nano --dry-run                               # print the diff, write nothing
fleet remove web-02                                    # unmark — keeps SSH access
fleet remove web-02 --purge                            # delete the Host block entirely
```

Adopting is idempotent (`already in the fleet`) and reversible (`remove` unmarks
it, restoring the original block). `remove` only **unmarks** by default: leaving
the fleet never costs you SSH access. `--purge` is the destructive form.

### `fleet keys list` / `sync` / `enroll` / `delete` / `prune`

Audit and manage `authorized_keys` across the fleet.

```sh
fleet keys list                    # which of your public keys each host authorizes
fleet keys sync                    # authorize your public key where it's missing
fleet keys enroll me@10.0.0.42     # authorize ANOTHER machine's key (run where you have access)
fleet keys enroll --pubkey new.pub laptop   # …from a copied .pub, when it runs no SSH server
fleet keys delete old_key          # revoke one of your keys — shown first, confirm per host
fleet keys prune                   # remove foreign keys — diff-first, confirm-per-change
```

- **`sync` sends public-key material only** — no private key ever leaves the
  workstation. The remote append is `grep`-guarded (a key already authorized under
  any comment counts), so re-syncing is a no-op; a real append backs the file up
  to `authorized_keys.bak-<ts>` first and never glues onto an unterminated line.
- **`enroll` is how a new machine joins a keys-only fleet.** A machine whose key
  nothing accepts cannot fix that itself — appending to a host's `authorized_keys`
  needs the access it lacks, and `ssh-copy-id` has no password to fall back on. So
  run `enroll` on a machine that already has access, naming the new one by alias or
  `user@address`. It reads the new machine's **public** key over SSH, prints the
  fingerprint and every host that would change, and only on confirmation appends it
  (backup first, existing keys kept) here and on every fleet host. It then logs in
  from the new machine to each host and reports `ok`, a refusal, or a host key the
  new machine has not trusted yet (with the `fleet trust` line to run there).
  `--key NAME` picks a non-default key; `--host A` narrows the hosts; `--yes` skips
  the prompt. `fleet status`, `fleet tui` and `fleet discover --scan` print the
  exact `fleet keys enroll …` line whenever a host refuses the key and takes no
  password, and first-run onboarding prints it right after generating a key.
- **`delete <name>`** revokes `~/.ssh/<name>.pub` on every fleet host: each matching
  line (under any comment) is shown and removed only on confirmation. It warns when
  `<name>` is the key this machine uses to reach the fleet, and never deletes the
  local key files.
- **`prune` is diff-first**: it prints every removal, applies nothing without your
  confirmation, and deletes only that exact line — it never rewrites
  `authorized_keys` from local state.
- Per-host failures are named and rolled into the exit code, never swallowed.

### `fleet trust <alias>`

Re-trust a host whose SSH host key **changed** (a reinstall, or DHCP handing its
address to another machine) or was **never accepted**. `fleet status` names these
rows `auth-failed (host key CHANGED|unverified)` and points here; in `fleet tui` the
status line on such a row says `press T`, which runs this command. (`A`'s
`ssh-copy-id` cannot help here: it connects through the same `known_hosts` and is
refused the same way, printing ssh's MITM banner twice.)

```console
$ fleet trust gig        # real output; alias, address and home redacted
!!!! HOST KEY CHANGED for gig (10.0.0.9)
     Expected after a reinstall or when DHCP hands the address to another machine.
     Otherwise it is the man-in-the-middle case ssh refused to guess about.
  trusted now (~/.ssh/known_hosts):
    ED25519 SHA256:nEpRjwA41zNIcUbX4ERgK7s1uZ/0A6hIZLuM0zOnEuw
    RSA SHA256:j9VIO7/Lkgf/RPFx2+obVaNIYjP8G9zrPde5DXvla98
    ECDSA SHA256:m/H3bsmS1SuR9G9ph90wfUMZihcziC9HD5RIOOgIJLc
  presented by the host:
    RSA SHA256:gArNN8nCLha/UlzA0USQwrpsbJNxTN9T+/AyPchNbh8
    ECDSA SHA256:811Ka4o5Qoq15vPZ0iSwz8hU5/k3J0Q+zhz2zMEVyZE
    ED25519 SHA256:l4dTM0zlvA7yqKgd/INOwAJov9XLQw3JYZy/+WVmmi8
  verify on the host itself (console, or a path you already trust):
    for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$f"; done
type the alias (gig) to trust the presented key: no
Error: host key NOT trusted — nothing changed
```

- **Nothing is accepted on a reflexive `y`.** You type the alias back, or pass
  `--fingerprint SHA256:…` (non-interactive) and it proceeds only if the host
  presents exactly that key — and then writes only that key.
- It follows what ssh itself resolves (`ssh -G`): the `HostKeyAlias` if one is set,
  `[host]:port` off port 22, the resolved addresses under `CheckHostIP`, and **every**
  `UserKnownHostsFile` (a stale key in `known_hosts2` breaks ssh just the same).
- A key counts as already trusted only if **every** key type both sides know matches —
  ssh prefers the types it knows, so one changed ED25519 key fails the connection even
  when the RSA key still matches.
- Each known_hosts file is backed up to `<file>.fleet-bak-<UTC>` first, every entry for
  the host is removed (`ssh-keygen -R`), and the accepted keys are appended to the first
  file — hashed when your client hashes. A failed write restores the backups; a missing
  `known_hosts` is created. With `--fingerprint`, only the pinned key is written.
- **Every acceptance is recorded** at WARN (`host key trusted`, with old and new
  fingerprints, the backup path and how it was confirmed) in
  `~/.local/state/fleet/fleet.log`, so a key change never passes unnoticed.
- The host is re-probed afterwards; one that still refuses is reported as a failure.

### `fleet history [host]`

Every `fleet update` — from the CLI or the dashboard — is captured to a per-host
file under `~/.local/state/fleet/logs`. `history` is how you read them back.

```sh
fleet history                      # every run, newest first
fleet history pi-01                # just this host's runs
fleet history pi-01 --show         # print the newest run
fleet history pi-01 --show --run 3 # the third-newest
fleet history pi-01 --show --errors        # only what the host wrote to stderr
fleet history pi-01 --show --grep 'sudo:'  # only matching lines
fleet history --json | jq .
```

```console
$ fleet history
#  WHEN              HOST     RESULT    WARN  SIZE
1  2026-09-08 20:47  db-01    finished  ⚠11   20.3K
2  2026-09-08 20:47  nano-01  finished  ⚠19   29.5K
3  2026-09-08 20:47  pi-01    finished  ⚠35   29.9K
4  2026-09-08 20:47  web-01   finished  ⚠79   28.0K

read one with: fleet history db-01 --show --run N
```

**Finding what went wrong** — `--problems` is the digest:

```sh
fleet history --problems            # newest run of every host: what is broken, where
fleet history pi-01 --problems      # one host
```

It reads **both** streams. `install.sh` writes its own diagnosis to stdout
(`WARNING: could not install these apt packages: …`) while stderr carries the
mechanical cause underneath — so a stderr-only filter shows the mechanism and
hides the consequence. Authored lines lead, repeats collapse:

```console
$ fleet history pi-01 --problems
pi-01  2026-09-08 13:47  4 failures · 2 stderr · 2 advisories
  failures
    WARNING: cannot detect the focused window on this wayland session.
    WARNING: Wayland needs the keyd GNOME extension:
        WARNING:   ln -s /usr/local/share/keyd/gnome-extension-45 \
        WARNING:         ~/.local/share/gnome-shell/extensions/keyd
    WARNING: REFUSING to install the keyd config: without per-app overrides,
        WARNING: Cmd+C in a terminal would send SIGINT instead of copying.
    9× WARNING: ollama create teams-… failed (base model 'qwen3.8:27b' likely not pulled)
  stderr
    5× WARN: skipping '….md' — a host-local memory of the same name exists
  advisories
    Updates are available for some Google Cloud CLI components.  To install them,
        please run:
        $ gcloud components update
```

That host's raw log lists **34** separate problems. Nothing here is hidden —
advisories are labelled and sorted last, continuation lines are attached to
their parent, and lines differing only by an identifier collapse to one entry
with a count and an elided middle.

- **Class comes from content, not the stream.** `install.sh` writes some of its
  own warnings to stdout and others to stderr, so an explicit `WARNING:` /
  `ERROR:` marker is a failure wherever it appears; the stream only decides the
  rest, where an unrecognised stderr line is cause-level evidence.
- **Advisories are classified, never suppressed** — `npm warn`, `[notice]`,
  gcloud's component notice. The list is short and specific: an unrecognised
  line stays a failure.

That run's raw log is 79 stderr lines, 74 of which are those two messages.

- **An empty digest reads `clean` only if the run was observed.** An interactive
  run captures none of `install.sh`'s output, so it digests to nothing for the
  same reason a perfect run does. Those report `not captured (interactive run)`
  instead — a host nobody saw must never look verified.

- **`RESULT` says `finished` / `unfinished`, never `ok` / `failed`.** A capture
  records output, not an exit code. `unfinished` means the file has no footer —
  the run was killed or is still going — which is a different fact from a run
  that completed badly, and the table will not merge them.
- **`WARN` counts non-benign stderr only.** `git` writes its entire fetch
  progress to stderr, so counting raw stderr would badge every healthy run. The
  classifier is the same one the dashboard's error pane uses, so the two views
  can never disagree.
- **Retention is 50 runs per host**, pruned as each new capture opens. A host
  updated once a month never has its history evicted by one updated hourly.

### History inside the dashboard — `H`

`fleet history` reads captures from the shell. `H` does it from the dashboard,
where you are already standing when you wonder what happened last time.

```
H        open the past runs of the SELECTION (or the cursor host, like u and w)
j k gg G move the run cursor          /  search        h l e  toggle the panes
enter    open the run under the cursor into the log and stderr panes
esc      close the run, then leave history
```

```console
╭──────────────────────────────────────────────────────────────────────────╮
│     WHEN             HOST             RESULT     WARN   SIZE             │
│ >   2026-09-08 13:47 host-nano        finished   -      343B             │
│     2026-09-08 13:30 host-pi          finished   !1     244B             │
│     2026-09-07 03:15 host-nano        finished   -      207B             │
╰──────────────────────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────╮
│ logs   scrolled 1/2   tab: focus  l: hide                                │
│  03:30:00 host-pi       │ === step dotfiles.sync (sync) ===              │
│ !03:30:02 host-pi       │ fatal: could not read Username for 'https://…' │
╰──────────────────────────────────────────────────────────────────────────╯
```

- **It is the same panes, reading a different source.** History is a view of
  the model, not a separate screen, so every motion, both pane toggles and `/`
  keep working and there are no new bindings to learn beyond `H` and `enter`.
- **Reading the past never costs you the present.** An update still running
  keeps streaming into the log buffer the whole time a capture is on screen;
  closing the run shows it again with nothing missing.
- **`RESULT` says `finished` / `unfinished`, never `ok` / `failed`** — the same
  honesty the CLI listing keeps, for the same reason: a capture records
  output, not an exit code.

### `fleet version`

```sh
fleet version                      # version, commit, dirty flag, build date
fleet version --json
```

## Global flags

| Flag | Default | Description |
|------|---------|-------------|
| `--config` | `~/.ssh/config` | ssh config path (the host inventory) |
| `--marker` | `#fleet` | comment that marks a `Host` block as in-fleet |
| `--repo` | `~/git/dotfiles` | local dotfiles clone used as the up-to-date baseline |
| `--json` | off | machine-readable output |
| `--no-wake` | off | never try to rouse an unreachable host — fast, literal answer |
| `--wake-timeout` | `12s` | per-host budget for the reachability ladder |

**ASCII frames.** If a panel border renders as a row of `?` with the lines
below it shifted (reported over Terminus on iPadOS; the same bytes render
fine on other clients, and the client-side cause is not pinned down), tell
the TUI to draw its frames — panel and dialog borders, and the log pane's
column separator — in plain ASCII (`-`/`|`/`+`) instead of Unicode
box-drawing:

```sh
gff set fleet.tui.ascii-borders true   # host default, on the machine you run fleet from
FLEET_ASCII_BORDERS=1 fleet            # per session: force ASCII
FLEET_ASCII_BORDERS=0 fleet            # per session: force the rounded frames back
```

The environment variable only honours `1` and `0`; anything else defers to
the flag. Resolved once at startup.

## Safety invariants

Each of these is pinned by a test — they are the reason the tool is trustworthy
against real machines:

- No private key ever leaves the workstation.
- `prune` applies nothing without confirmation and deletes only exact lines.
- `remove` unmarks; only `--purge` deletes. Leaving the fleet keeps SSH access.
- Every ssh-config write takes a backup first and keeps `0600`.
- A dirty clone is skipped unless `--force` / `local: rescue`, which *preserves* work in
  a rescue worktree; `local: carry` stashes with `-u` and re-applies by SHA; a stash is
  dropped only after a clean apply. Nothing is ever discarded.
- Every `sync` step makes exactly one network call; `run:` is verbatim and the plan file
  must be yours and not group/world-writable; `--dry-run` sends nothing.
- A failed step blocks its dependents, never its siblings; a host is put back on its
  original branch by default; interactive steps never auto-retry.
- Failures are named per host and reflected in the exit code.
- A host is run in place only when ssh itself would land back on this machine as this
  user (the address it would dial, user, port 22, no proxy); any doubt keeps it on ssh.
- Wake never mutates a target: ICMP, `$SSH_CONNECTION`, and the probe, nothing else.
- Only a direct re-probe can report a host woken — a working relay is not enough.
- A changed host key is never accepted silently: `fleet trust` needs the alias typed
  back (or a matching `--fingerprint`), backs up `known_hosts`, and logs the swap.

## Design

The whole decision surface is pure text-in / struct-out and unit-tested without
opening a socket. Only one package touches a remote host:

| Path | Responsibility |
|------|----------------|
| `cmd/` | cobra commands, table/JSON rendering, SSH fan-out |
| `internal/sshconf` | parse **and edit** `~/.ssh/config` (the inventory) |
| `internal/stamp` | parse the install stamp |
| `internal/drift` | classify drift + format age (clock injected, never `time.Now()`) |
| `internal/keys` | `authorized_keys` diff (reports removals, never applies them) |
| `internal/runner` | the only seam that runs a remote command (`Exec` real, `Fake` for tests) |
| `internal/updplan` | the `fleet.yaml` schema: parse, defaults merge, validation, step order (pure) |
| `internal/updexec` | the remote script builders + the per-host executor (retries, cascade, restore); clock, sleep and I/O injected |
| `internal/featflag` | fail-open resolution of the `fleet.update.*` gff flags; the only import of the gff SDK |

## Development

```sh
cd sdk/fleet
go build ./...
go test ./... -cover
./scripts/test.sh          # repo-wide; enforces the fleet coverage floor
```

The coverage floor lives in `scripts/test.sh` `coverage_min()`; a module missing
from that map is silently exempt from the gate. See [`AGENTS.md`](./AGENTS.md) for
the full invariant list and gotchas.
```
