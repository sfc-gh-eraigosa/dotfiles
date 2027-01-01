# fleet — dotfiles install-status checker

> **Up:** [`sdk/`](../AGENTS.md) · objective [`docs/mbo/`](../../docs/mbo/index.md) slug `fleet`
> (design · spec · plan · execution trio).

Answers *"which of my hosts are out of sync with the latest dotfiles install?"* —
on demand, never as a daemon — updates them from a `fleet.yaml` step plan, and manages
fleet membership and access keys.

## Why it exists

`install.sh` used to leave **no record that it ran**, so a host's git clone could be
current while the installer last ran weeks ago. "Pulled" and "installed" are different
facts. `opt/scripts/system/install-stamp.sh` now records the second one; this tool reads it.

## Commands

| Command | Does |
| :-- | :-- |
| `fleet status [host...]` | table of host · commit · **branch** · last run · status; `--json`; exits non-zero if any host is stale |
| `fleet discover [--scan]` | list every concrete ssh-config host as `in-fleet` / `available`; `--scan` sweeps the subnet to refresh a moved `HostName` and offer unknown responders; `--json`; `--add-all` bulk-adopts (one pass, one backup; `--dry-run` / `--yes`) |
| `fleet tui` | streaming dashboard: vim nav (`gg`/`G`/`ctrl+d`), `/` regex search, `space`/`v`/`a` selection, concurrent background updates (`--jobs`), `ctrl+c` cancels updates in flight (scoped like `u`; press twice), `w` wake, `s` ssh, `S` herdr attach via the local client (`herdr --remote`, so copies reach this machine's clipboard; inside a herdr pane it saves the host as a herdr machine instead and says `prefix+w`; either way it first asks the host, off the UI thread, whether its herdr server is turned off, and explains instead of handing off when the server guard is in place), `T` trust a changed host key, `A` authorize your key, `F` forget answers, `?` grouped help; the status line names the key that fixes the cursor row. The header names **this** machine (`⌂ <hostname>`) and its row's alias is painted the same colour, then what `u` would run (`📦 <repo>:<entry> [+N] (<sha>)`); the version's commit is an OSC 8 link to its GitHub page |
| `fleet update <host>...` | walks a `fleet.yaml` step plan per host, serially: a DAG of `sync` (fetch → ff-only, one network call) / `run` (verbatim shell, batch or `ssh -t`) / `gh-auth` steps; with no plan file it is today's fetch → ff → `install.sh`. Flags: `--local skip\|rescue\|carry`, `--force` (= `--local rescue`), `--no-restore`, `--reset`, `--timeout D`, `--no-retry`, `--ref B\|repo=B` (repeatable), `--file PATH`, `--dry-run` (prints every effective script, preamble included, sends nothing), `--list-inputs` (what the plan's `inputs:` need; no host), `--input [host:]id=v\|@file\|env:NAME` (repeatable; a confidential value only from a file or the environment); `--json` from root. `fleet update init [--file] [--overwrite] [--print]` writes the starter plan |
| `fleet add <alias>` | **adopt** an existing ssh-config entry (marks in place, no `--hostname`); with `--hostname H` **creates** a new `#fleet` block. `--dry-run` |
| `fleet remove <alias> [--purge]` | unmark (keeps SSH access); `--purge` deletes the block |
| `fleet trust <alias>` | re-trust a host whose SSH host key changed / was never accepted: shows stored vs presented fingerprints, needs the alias typed back (or `--fingerprint SHA256:…`), backs up `known_hosts`, swaps, logs WARN `host key trusted`, re-probes |
| `fleet keys list\|sync\|enroll\|delete\|prune` | audit / authorize this machine's keys / authorize ANOTHER machine's key from one that has access / revoke one key / remove foreign keys |
| `fleet config pull\|push\|diff` | one-way ssh-config transfer: import FROM one host, publish TO hosts, or compare without changing anything |
| `fleet herdr sync [host...]` | save every in-fleet host except this one (or the named ones) as a herdr **saved machine**, so it shows in the local herdr sidebar (`prefix+w`); per-host `disabled` (its herdr server is turned off there, `gff herdr.server.enabled=false`: not added, not a failure)/`already`/`saved`/`needs-approval`/`failed`; no TTY → prints the `herdr machine add` to run instead; `--dry-run`, `--json`; additive only; exits non-zero on any `needs-approval`/`failed` |
| `fleet wake [host...]` | rouse hosts asleep at layer 2: ladder `retry → local-prime → peer-relay`, printed rung by rung; `--json`; exits non-zero if any target stayed down |
| `fleet history [host]` | list the captures past updates left behind (newest first: when · host · finished/unfinished · ⚠N · size); naming a host narrows to it. `--show` prints a run (`--run N`, 1 = newest), `--errors` keeps only stderr, `--grep RE` filters lines, `--limit N`, `--json` |
| `fleet history --problems` | the digest: what actually went wrong, deduped — the installer's own `WARNING:`/`ERROR:` lines first, then non-benign stderr with repeats collapsed (`37× sudo: a password is required`). With no host it reports the NEWEST run of every host, so one command answers "what is broken across the fleet" |
| `fleet tui` → `H` | history INSIDE the dashboard: the run list for the selection (or cursor host), `enter` opens a run into the log/stderr panes, `esc` unwinds one level. Same motions, same pane toggles, same `/` search |

## Layout

| Path | Responsibility |
| :-- | :-- |
| `cmd/` | cobra commands, rendering, SSH fan-out |
| `cmd/tui_model.go` | TUI state machine: modes, alias-keyed cursor/selection, update engine |
| `cmd/tui_view.go` | pure `View()` + the one lipgloss `theme` |
| `cmd/tui_keys.go` | keymap + mode routing (`keyHelp` is the single source of truth) |
| `cmd/tui_cmds.go` | tea.Cmd producers: poll, precheck, background update, handoffs |
| `cmd/plan_badge.go` | the header's `📦 <repo>:<entry> (<sha>)` badge — `updplan.Plan.Entry()` (baseline repo's last run step, `+N` other runs) and `resolveEntrySHA`, the commit `u` would deliver (`origin/<branch>`, `--update-ref` included) |
| `cmd/local.go` | "which of these rows is the machine I am typing on" — `detectLocal` (the one impure edge) + the pure `isLocalHost` match, and the `⌂` glyph / colour the header badge and the row share |
| `cmd/local_exec.go` | "would ssh to this alias land back here, as me" — `selfAwareRunner` (what `update`, `tui` and `status` use; plain ssh under WSL), `runsHere` + `dialsThisMachine` (the pure decision over `ssh -G` output), `newLocalMatcher` (verdicts cached for `localVerdictTTL`), `sshOnly` (the wake ladder's runner), `transportOf` (the capture header's `via=local`) |
| `internal/runner/local.go` | the local lane: `Exec.Local`, `Exec.cmd` / `Exec.interactiveCmd` (the forks between ssh and a local shell), `newLocalCmd` (`$SHELL -c "<argv joined>"` in `$HOME`, `localEnv`), `FLEET_NO_LOCAL`; `local_unix.go` holds the job control: `detach` (own session, no terminal), `foreground` (own foreground group, terminal handed back), `killGroup` |
| `internal/sshconf` | parse **and edit** `~/.ssh/config` (the only inventory) |
| `internal/stamp` | parse the install stamp |
| `internal/drift` | classify drift + format age (`now` injected — never `time.Now()`) |
| `internal/homedir` | `Expand(p, home)` — the one `~` / `~/…` resolver (hostkey and the header badge share it) |
| `internal/hostkey` | known_hosts evidence + repair for `fleet trust`, all from what `ssh -G` resolves (HostKeyAlias, port, every UserKnownHostsFile, CheckHostIP addresses): `Resolve`, `Known`, `Scan` (per-key fingerprints), `Compare` (per key type, as ssh decides), `Entries` (lookup names, hashed by `ssh-keygen -H`), `Replace` (backup every file → `-R` each → append to the first; restore on a failed write); every command via an injected `Exec` |
| `internal/sshfail` | read ssh's stderr to tell a refused *connection* from a refused *credential* |
| `internal/cfgplan` | plan a ONE-WAY ssh-config transfer (pure): `Build` + `Apply` |
| `internal/lanscan` | sweep a subnet for a listening port (injected dialer — no nmap, no socket in tests) |
| `internal/keys` | authorized_keys diff (reports removals, never applies them) |
| `internal/histindex` | read past captures (pure but for the file open): `Scan` decodes `<UTC>__<host>.log` positionally, `Read` splits header/body/footer and decodes the `!! ` mark, `Summarize` adds finished + warning count |
| `cmd/tui_history.go` | the dashboard's history view: `historyRuns` (scoped loader), the load/open Cmds and msgs, the run-keyed cursor, and `logEntries` -- the single accessor that swaps the panes between the live stream and a stored capture |
| `internal/herdrmach` | herdr saved machines (pure but for `List`, via a one-method `Runner`): `Parse` (`herdr machine list --json`; non-array → error), `Saved` (match on target, not label), `AddArgv`; and the question "is this host's herdr server turned off?": `ServerOffProbe` (the one command run on the host), `ParseServerOff`, and `ServerGuardMarker`, which must stay the string `install_herdr.sh` writes into its guard (a test compares them). Shared by `fleet herdr sync` and the tui `S` key |
| `internal/reach` | the wake ladder: rung order, peer ranking, provenance (pure; every impure edge injected via `Deps`) |
| `cmd/answers_store.go` | the non-secret prompt preferences on disk (`0600`); the on-disk type has no credential field |
| `internal/runner` | the **only** seam that touches a remote host (`Exec` real, `Fake` for tests); `RunStreamCtx` is the deadline-aware path |
| `internal/updplan` | the `fleet.yaml` schema, pure: `Parse` (`KnownFields`, defaults merge field by field, aggregated validation, path resolution), `Default`/`DefaultYAML`, `WithRef`/`WithRefs`, `Order`/`Dependents`/`LastStepUsing`, `Backoff.Wait` |
| `internal/updexec` | the remote script builders (`Precheck`/`Sync`/`Clone`/`Rescue`/`Reset`/`Restore`/`Run`/`GhAuth*` — every builder re-validates its inputs) and the `Executor` (attempt loop, cascade, synthesized restore) over the `StepIO` lanes `Console` (CLI) and `Background` (TUI) |
| `internal/featflag` | `Resolve` of `fleet.update.{enabled,config}` (fail-open) and `fleet.update.sudo-timestamp-global` (fail-closed — it mutates hosts); `gff.go` is the **only** import of `sdk/gff/pkg/gff`, behind the `Source` interface; `Static` for tests |
| `cmd/update*.go` | `loadPlan` (`--file` → gff → `~/.config/fleet/fleet.yaml` → built-in, with the ownership/mode check), `runUpdate`, the report / `--json` / `--dry-run`, `update init`, the headless capture |

Everything but `runner` is pure text-in/struct-out (the executor's clock, sleep, jitter and
I/O are all injected), so the decision surface is unit-tested without opening a socket.

## Invariants (each pinned by a test — don't regress these)

- **No private key ever leaves the workstation.** Sync authorizes public keys only.
- **`prune` is diff-first**: prints each removal, applies nothing without confirmation, and
  deletes only that exact line — never rewrites `authorized_keys` from local state.
- **`add` adopts before it creates.** An alias already in `~/.ssh/config` is marked
  in place (`sshconf.Mark`), preserving every directive — `--hostname` is required
  *only* when writing a genuinely new block. Adoption is idempotent and reversible
  by `remove`.
- **`remove` unmarks; only `--purge` deletes.** Leaving the fleet never costs SSH access.
- **Every ssh-config write takes a timestamped backup first** and keeps `0600`.
- **A dirty clone is skipped by default; `rescue` (= `--force`) commits work aside; `carry`
  stashes and re-applies; nothing is ever dropped.** `rescue` is `git add -A` onto a
  `fleet-rescue/<ts>` branch, materialised as a worktree under
  `~/.local/state/fleet/rescue/<repo>/<ts>` — **not** `git branch <n> stash@{0}`, which the
  original plan proposed and which silently loses untracked files: a stash *commit*'s tree
  excludes them (they live in the third parent, `stash^3`), so a branch cut from `stash@{0}`
  never contains them. `carry` uses a stash on purpose and is safe where that was not, for two
  reasons that both have to hold: the push is `git stash push -u`, so the untracked files ARE
  in the entry; and the restore is `git stash apply <sha>` — the entry itself, addressed by the
  40-hex SHA the push echoed (`fleet: carried stash=<sha> from=<orig>`), which re-applies the
  whole entry, untracked tree included. It is never `stash pop`, never `stash@{0}` (another
  push on the host would re-index it), and `stash drop <sha>` runs only after a clean apply;
  on any conflict the stash is kept and the report names `stash=<sha> branch=<orig>`. A merge
  or rebase in progress is skipped under every policy. Pinned by
  `TestUpdateSkipsDirtyCloneByDefault`, `TestForceRescuesDirtyWorkBeforePulling`,
  `TestRescuePreservesUntrackedWork`, `TestCarryStashesWithUntrackedAndCapturesTheSHA`,
  `TestRestoreUsesApplyBySHANeverPop`, `TestRestoreConflictKeepsTheStash`,
  `TestInProgressMergeIsSkippedUnderEveryPolicy`, `TestForceIsAnAliasForLocalRescue`.
  **The live G7 carry round-trip has not run yet** (tracked + untracked restored, `git stash
  list` empty, on a real host): the reasoning above is pinned against scripted output, not a
  machine. G7's transcript under `docs/mbo/plans/fleet-update/evidence/e2e/` is what finally
  licenses this paragraph — until it exists, treat `carry` as reviewed, not proven.
- **Failures are named per host** and reflected in the exit code; never swallowed.
- **Every sync step makes exactly ONE unconditional network call.** Single branch is
  `fetch origin <b>` + `merge --ff-only FETCH_HEAD` (today's string, byte for byte — a `pull`
  would fetch a second time, and a DNS blip between the two once failed an update that
  already had everything it needed); multi-branch is one `fetch origin b1 b2 …` and extras are
  moved with `branch -f` only when the local branch is an ancestor of its remote; `default`
  resolves the remote HEAD from the local symref, falling back to `ls-remote --symref` at most
  once; a missing clone with a `url` clones and never also fetches. The fetch stays inside the
  `&&` chain — a bare `;` let a failed fetch fall through to checking out stale refs and exit
  0. Pinned by `TestEverySyncFormMakesAtMostOneUnconditionalNetworkCall`,
  `TestUpdateMakesExactlyOneNetworkCall`, `TestSyncScriptSingleBranchMatchesTodaysForm`,
  `TestMultiBranchFetchesAllInOneCall`, `TestExtrasOnlyForceMoveAnAncestor`,
  `TestCloneNeverFetches`, `TestDefaultSyncFailsWhenFetchFails`.
- **A failed step blocks its dependents, never its siblings.** Order is a stable Kahn sort;
  a step whose need is not `ok` under `on_failure: stop` (or is itself `dependency-failed`) is
  `dep-fail blocked by <id>` and the other chains keep running. `on_failure: continue` lets
  dependents run but the host is still reported as not updated. Pinned by
  `TestFailedStepSkipsTransitiveDependents`, `TestDependencyFailedAlsoBlocks`,
  `TestOnFailureContinueLetsDependentsRunButStillFailsTheHost`, `TestOrderIsTopologicalAndStable`.
- **gh-auth checks before it prompts, and never forwards a token.** `gh auth status` runs in
  batch first; an authenticated host makes zero interactive calls. Only a failed check runs
  `gh auth login --web` over `ssh -t`, once, never retried, then one re-check. No remote
  string ever contains a token, `GH_TOKEN`, `GITHUB_TOKEN`, or `--with-token`; exit 127 is
  reported as `gh not installed`, not as an auth failure. Pinned by
  `TestGhAuthSkipsLoginWhenStatusPasses`, `TestGhAuthNeverCarriesAToken`,
  `TestGhAuthNeverUsesStdin`, `TestGhAuthReports127AsNotInstalled`,
  `TestGhAuthLoginIsNeverRetriedButCheckIs`, `TestGhAuthWithoutATerminalFailsCleanly`.
- **A workstation step never reaches the host, and the host's secrets never reach it.**
  `runs_on: workstation` goes through `runner.Exec.OnWorkstation`; a runner without it fails
  the step. No sudo preamble, inputs or stdin; it does inherit fleet's own
  environment. One runs at a time per fleet process
  (`workstationTurn`), each attempt waiting outside its timeout. Deliberately no cross-process
  lock and no turn for the workstation's own update: both were tried and cost more failure
  modes (nested fleets, restores, inherited markers) than they closed. Pinned by
  `TestWorkstationStepRunsHereWithTheHostsName`, `TestWorkstationStepNeverGoesToTheHost`,
  `TestWorkstationStepIsNotAHostStep`.
- **`run:` is verbatim — the plan file is executable config.** A run step is `cd <path> &&
  <run>` with the operator's text unquoted and unfiltered; the guards are elsewhere: the file
  must be owned by the current uid and writable by nobody else (group write passes only for
  the owner's own private group, see the `664` note further down) or `loadPlan` refuses it, and
  `--dry-run` prints every effective script (the exact wire) while touching no runner at all.
  Everything ELSE interpolated into a remote string is allowlisted (`ValidRef`, `ValidPath`,
  `ValidRepoName`, `ValidURL`, `ValidHostname`, `ValidSHA`) and every builder re-validates,
  so a hand-built `Repo`/`Step` that bypassed `Parse` still cannot smuggle a metacharacter.
  The CLI's `WINSETUP_ANSWER`/`GEMINI_TEARDOWN_ANSWER`/`WSLNET_ANSWER` (always sent, default `skip`) preamble and the TUI's sudo stdin apply
  to run steps only — never to a sync or gh-auth script. Pinned by
  `TestRunScriptIsVerbatimAfterCd`, `TestLoadPlanRefusesAWorldWritableFile`,
  `TestDryRunSendsNothing`, `TestBuildersRejectUnvalidatedInput`,
  `TestWithRefRejectsShellInjection`, `TestPreambleAndStdinApplyToRunStepsOnly`,
  `TestLocalAnswerEnvIsExportedForRunStepsOnly`.
- **The built-in plan is today's update, byte for byte.** With no `fleet.yaml`,
  `Default() == Parse(DefaultYAML)` is one repo (`~/git/dotfiles`, `main`, `local: skip`) and
  two steps (`dotfiles.sync` → `dotfiles.install`, interactive `./install.sh`); the sync
  string is the pre-plan `remoteUpdateScript` minus `&& ./install.sh`, and `fleet update
  init --print` emits exactly that YAML. There is ONE definition of "update a host" — the
  executor in `internal/updexec`; the CLI verb and the TUI both drive it, and no other
  update script string exists in `cmd`. Pinned by
  `TestDefaultPlanIsTodaysUpdate`, `TestDefaultYAMLRoundTripsToDefault`,
  `TestSyncScriptSingleBranchMatchesTodaysForm`, `TestInitOutputParsesToDefault`,
  `TestUpdateDefaultPlanSendsExactlyOneFetchPerSyncStep`.
- **A rejected plan names every fault at once, and an unknown key is a fault.** `Parse` runs
  with `KnownFields(true)` (a typo like `retires:` is an error, not a silently ignored key)
  and aggregates with `errors.Join`, so two mistakes cost one round-trip. Pinned by
  `TestParseRejects`, `TestParseAggregatesEveryError`, `TestStepInheritsDefaultsFieldByField`.
- **gff is fail-open for the plan flags, fail-closed for the host-mutating one.**
  `featflag.Resolve` returns `Enabled: false` only for an explicit,
  successfully-read `fleet.update.enabled=false`; a missing gff, an unknown key, a nil or
  typed-nil source, two selections on a single-choice flag, or a relative `--repo` all resolve
  to enabled + the home path and say so in a `Note` (surfaced on the `plan:` line). The one
  exception is `fleet.update.sudo-timestamp-global` (`Settings.SudoTimestampGlobal`): it
  changes a host's sudoers, so only a successfully-read `true` turns it on and no fallback is
  Noted — off is its safe default, not a degradation (`TestResolveSudoTimestampGlobalIsFailClosed`).
  Lookups are scoped to the `--repo` checkout's LIVE feature file, not the cwd. Pinned by
  `TestResolveDefaultsWhenSourceErrors`, `TestResolveUnknownKeyIsFailOpen`,
  `TestResolveNilSourceUsesDefaults`, `TestResolveTypedNilGFFIsFailOpen`,
  `TestResolveMultipleSelectionsIsFailOpenWithANote`, `TestResolveHonoursDisabled`,
  `TestLoadPlanUsesBuiltInWhenDisabled`, `TestGFFScopesToTheRepoPathNotTheCwd`.
- **The TUI's interactive lane is the CLI verb.** `Background` is `Console` with
  `Interactive` replaced by `ErrNoTerminal`, so a background update that meets an interactive
  step (an `interactive: true` run, a `gh auth login`) fails cleanly and is routed to the
  serial interactive queue rather than hanging on a prompt nobody can see; that queue
  self-execs `fleet update <alias>`, so every guard applies identically from either entry
  point. Pinned today by `TestBackgroundRefusesInteractive`,
  `TestGhAuthWithoutATerminalFailsCleanly`,
  `TestPrecheckRoutesInteractiveHostsToTheFallbackQueue` and
  `TestInteractiveLaneCarriesTheAnswers`; the TUI-side routing tests are leaf E's (spec F11)
  and land with it.
- **A host on another branch is put back by default, under every policy.** The sync
  prologue records `orig` (`symbolic-ref --short HEAD`, falling back to the SHA — `rev-parse
  --abbrev-ref` prints the literal `HEAD` when detached, which once stranded a rescue) and
  the epilogue echoes `switched a -> b`; a synthesized `<repo>.restore` checks `orig` out
  again after the last step that uses the repo. A host already on the target never gets a
  restore; `restore: false` / `--no-restore` leave it on the target and note it on the sync
  step instead of failing the host. `orig` and the stash SHA are the only remote-originated
  values ever interpolated, and both are validated first. Pinned by
  `TestCleanOffBranchIsRestoredUnderEveryPolicy`, `TestRescueOffBranchRestoresTheBranchWithoutAStash`,
  `TestDetachedHeadRestoresToTheSHA`, `TestOnTargetNeverSynthesizesARestore`,
  `TestRestoreFalseLeavesHostOnTarget`, `TestDisabledRestoreDoesNotFailTheHost`,
  `TestRescueRecordsOrigViaSymbolicRefNotAbbrevRef`, `TestRestoreRejectsUnvalidatedOrigOrSHA`.
- **Restore is cleanup, not a dependent.** It runs after the last step in `Order()` that
  references the repo even when that step failed, and immediately when the sync itself failed
  after switching or stashing; it has its own fixed policy (3 attempts, transport only, 5m)
  that `--no-retry`/`--timeout` do not touch; a retried sync keeps the FIRST `orig=` note
  (the successful attempt starts from the target branch, not the operator's). A Ctrl-C of `fleet update` starts none (`StopOnCancel`): the remote script may still be running. Pinned by
  `TestRestoreRunsEvenWhenAnIntermediateStepFailed`,
  `TestRestoreRunsImmediatelyWhenSyncFailsAfterStash`,
  `TestCarryRestoreRunsAfterTheLastStepUsingTheRepo`, `TestRestoreStepHasFixedRetryPolicy`,
  `TestNoRestoreIsHonouredWhenTheSyncFails`, `TestCarryNotesSurviveARetry`,
  `TestCarryPrologueIsIdempotentAcrossAttempts`, `TestLastStepUsingRepo`.
- **Interactive steps never auto-retry, and get no deadline unless the plan sets one.** A
  retried `install.sh` would re-ask every question; a retried `gh auth login` would open a
  second browser flow. `--timeout` overrides batch steps only. Pinned by
  `TestInteractiveStepsAreNeverRetried`, `TestInteractiveHasNoDeadlineUnlessSet`,
  `TestExplicitTimeoutOnInteractiveStepIsKept`, `TestExecutorTimeoutOverridesBatchSteps`,
  `TestGhAuthLoginIsNeverRetriedButCheckIs`.
- **Retry re-runs the whole script, only for the class the plan names.** `transport` (ssh
  255 / dial failure), `timeout`, `any`, or a bare exit code; an EXPECTED exit is never
  retried; the wait is `min(max, initial×factor^(n-1))` ± 50 % jitter with the cap applied
  before the `Duration` conversion (the built-in 5s/2× schedule overflows `int64` at n≈32).
  Every attempt writes `=== step <id> attempt a/n (after <wait>) ===` to the capture. Pinned
  by `TestTransportFailureIsRetriedWithBackoff`, `TestExpectedExitIsNeverRetried`,
  `TestRetryOnExitCodeMatchesOnlyThatCode`, `TestAttemptsAreExhaustedThenOnFailureApplies`,
  `TestBackoffScheduleIsExponentialAndCapped`, `TestBackoffWaitNeverOverflowsAndRejectsNaN`,
  `TestAttemptHeaderIsWrittenToTheCapture`, `TestNoRetryForcesOneAttempt`.
- **A timeout kills the local `ssh`, not the remote job.** Each attempt runs under
  `context.WithTimeout` and `runner.RunStreamCtx` uses `exec.CommandContext`, so the deadline
  ends the local process; whatever it started on the host (an `install.sh` mid-apt) keeps
  running there. A `timed out` step is therefore "we stopped waiting", and it is retried only
  if `timeout` is in `retry.on`. An interactive step with a deadline is killed the same way via
  the runner's optional `RunInteractiveCtx` — never by racing a goroutine that would leave the
  `ssh -t` child holding the terminal. A successful attempt is never reported as timed out.
  Pinned by `TestRunStreamCtxKillsTheChildOnDeadline`, `TestTimeoutCancelsTheAttempt`,
  `TestTimeoutIsRetriedOnlyWhenListed`, `TestInteractiveDeadlineKillsTheChild`,
  `TestASuccessfulAttemptIsNeverReportedAsTimedOut`.
- **`--reset` preserves before it destroys, and targets the right ref.** The clone's whole
  state is committed to `fleet-reset/<ts>` first; the hard reset lands on `FETCH_HEAD` only in
  the single-branch form (where the fetch named one ref) and on `origin/$b1` in the multi and
  `default` forms (there `FETCH_HEAD` is whichever ref was advertised last). `--reset` is
  incompatible with `carry`. Pinned by `TestResetScriptUnchanged`,
  `TestResetInMultiAndDefaultFormsTargetsOriginB1NotFetchHead`,
  `TestResetInSingleBranchFormKeepsFetchHead`, `TestResetIsIncompatibleWithCarry`.
- **Plan resolution is `--file` → gff → home → built-in, and the source is always named.**
  The first output line is `plan: <path | built-in default (no <path>) | built-in default
  (fleet.update.enabled=false)>`; a `--file` that does not exist is a hard error, a missing
  configured file is the built-in plan. A capture that cannot be opened never costs the
  update. Pinned by `TestLoadPlanPrefersFileFlag`, `TestLoadPlanUsesBuiltInWhenNoFile`,
  `TestLoadPlanReadsTheConfiguredPath`, `TestLoadPlanReadsTheRepoLocation`,
  `TestReportNamesEveryStepAndTheLog`, `TestJSONReportIsMachineReadable`,
  `TestHeadlessUpdateIsCaptured`, `TestAnUnusableCaptureDirDoesNotBreakTheCLIRun`.
- **`unreachable` means the network, never the keys.** A probe that CONNECTED and was
  then refused — unknown or changed host key, no accepted credential — classifies as
  `auth-failed`, not `unreachable`. Every probe runs `BatchMode=yes`, so an unknown host
  key fails *instantly* and used to look exactly like a dead machine; the cost was a real
  investigation aimed at the network for a one-line `known_hosts` gap. The evidence is
  ssh's stderr, which `(*exec.Cmd).Output()` already captures. A failure with no stderr
  to read stays `unreachable` — `internal/sshfail` never invents a diagnosis. Pinned by
  `TestAuthFailureReportsAuthFailedNotUnreachable` and
  `TestFailureWithNoEvidenceStaysUnreachable`.
- **The STATUS HINT keeps that split too — an unreachable host is never offered a key
  fix.** `bootstrapNeeded` (the `ssh-copy-id`/password sentence) lists only `auth-failed`
  hosts; `unreachableHosts` feeds a separate `unreachableHint` that names the network
  fault, never a credential. It offers `fleet wake` only under `--no-wake`; otherwise status
  already ran the wake ladder, so it says so instead of repeating the step that just failed. The two were once one bucket, so
  a host that opened NO session was told to `ssh-copy-id` — advice that cannot help a host
  you cannot connect to, and the exact misdirection the row-level invariant above exists to
  prevent. Pinned by `TestUnreachableHostIsNotBlamedOnTheKey` and
  `TestHostsThatRefuseUsAreReportedAsManualBootstrap`.
- **A host-key fault is repaired here, never accepted silently.** `sshfail.IsHostKey`
  splits the auth notes: a host-key fault lives in OUR `known_hosts`, a credential fault
  in the remote `authorized_keys`. They get different keys because they are different
  fixes on different machines — TUI `T` self-execs `fleet trust` (only on a host-key row,
  `canTrust`) and `A` runs `ssh-copy-id` (only on a credential row, `canAuthorize`);
  `fleet status` likewise sends the first to `fleet trust` and only the second to
  `ssh-copy-id` (which on a host-key row connects twice and prints ssh's MITM banner
  twice, fixing nothing). `fleet trust` never decides for the operator: a changed key
  needs the alias typed back — a reflexive `y` is refused — or a `--fingerprint` the host
  actually presents, and a pin writes ONLY that key, never the host's unchecked others.
  It works on the names and files ssh itself uses (`HostKeyAlias` verbatim, else
  `[host]:port` off 22, plus CheckHostIP addresses; every `UserKnownHostsFile` — a stale
  key in `known_hosts2` fails ssh too). `Compare` decides per key type, because ssh prefers
  the types it knows: one mismatched type is `Changed` even if another matches (treating
  "any match" as trusted would wave a swapped ED25519 key through behind a matching RSA
  one). Every file is backed up before `ssh-keygen -R`, a failed removal appends nothing, a
  failed append restores the backups, a missing `known_hosts` is created (0700 dir) rather
  than failing first contact; every acceptance is a WARN `host key trusted` record in
  `fleet.log` (old + new fingerprints, names, backups, how confirmed), and a host still
  refusing afterwards is a failure. Pinned by `TestTrustShowsBothFingerprintsAndRefusesWithoutTheTypedAlias`,
  `TestTrustPinThatDoesNotMatchChangesNothing`, `TestTrustRecordsTheReplacementForLaterReview`,
  `TestReplaceStopsBeforeAppendingWhenRemovalFails`, `TestReplaceRestoresTheBackupWhenTheAppendFails`,
  `TestReplaceOnAFreshMachineCreatesTheFile`, `TestResolveHonoursHostKeyAlias`,
  `TestResolveReadsEveryUserKnownHostsFile`, `TestCheckHostIPAddsTheResolvedAddresses`,
  `TestCompare`, `TestTrustPinWritesOnlyThePinnedKey`,
  `TestHostKeyRowsAreSentToFleetTrustNotSshCopyID`, `TestTrustAndAuthorizeSplitByFault`,
  `TestTKeyHandsOverOnlyOnAHostKeyRow`.
- **Every fault row names the key that fixes it.** `rowTip` puts it on the status line
  (`press T` / `A` or `s` / `w` / `u`, and `H`·`e`·`u` after a failed update) whenever no
  fresher `m.status` is being shown, and only when that key would act — a host another
  path owns (polling, waking, updating) gets no tip. Keys living only in `?` were
  undiscoverable at exactly the moment they were needed. Pinned by
  `TestRowTipNamesTheKeyThatFixesTheRow`, `TestTheLatestStatusOutranksTheTip`,
  `TestNoTipForAHostAnotherPathOwns`.
- **`?` is grouped, and drops whole sections from the end.** Every `keyHelp` entry has a
  `group` from `helpGroups` (SSH & access first, General last); `layoutHelp` places whole
  sections into two balanced columns at `panelInner() >= 80` (one otherwise), with each
  section's key column sized to its own longest key, and drops trailing sections — never
  the access keys — on a short terminal; a known size is never treated as unbounded, however
  small. Descriptions must fit a column at width 100.
  Pinned by `TestEveryKeyBelongsToADeclaredHelpGroup`, `TestSSHKeysShareOneSection`,
  `TestHelpRendersSectionsInDeclaredOrder`, `TestShortTerminalHelpKeepsTheSSHSection`,
  `TestHelpDescriptionsFitTheirColumn`, `TestTinyTerminalHelpStaysSmall`.
- **Execute() is the one error printer, and a failed run prints no usage.** Root sets
  `SilenceErrors`; `PersistentPreRun` sets `SilenceUsage`, so arg/flag mistakes (which
  fail before it) still show usage. Pinned by `TestARuntimeFailurePrintsNoUsageAndNoCobraError`,
  `TestAWrongArgCountStillShowsUsage`.
- **`discover` is a local read; `--scan` is the ONE exception.** Without the flag it never
  opens a socket. The sweep needs no nmap — the shell `ssh-find` it replaces shells out to
  it, and on a machine without nmap that script exits before scanning anything, which is a
  discovery tool that silently cannot discover. `internal/lanscan` takes an injected
  dialer, so the sweep is unit-tested without a socket.
- **A scan matches on the host's OWN reported name, never on the address.** That is what
  turns a DHCP move into a one-line `HostName` refresh instead of a duplicate `Host` block
  under a second alias, and the refresh goes through `sshconf.Update` so a `ProxyCommand`
  survives it. Pinned by `TestScanPlanRefreshesAMovedHostRatherThanAddingIt`.
- **`moved` is decided against the RESOLVED `HostName`, not its text.** A block may say
  `HostName named-box`, and that string never equals `10.0.0.5`, so a literal
  comparison reported every name-based host as `moved` on every run and each apply rewrote
  a working DNS name into a DHCP address that expires — actively downgrading a config that
  was correct. `classifyScan` takes a resolver; an unresolvable name is still `moved`,
  because the address we found is then the only thing that works. Pinned by
  `TestClassifyScanTreatsAResolvedDNSNameAsCurrent`,
  `TestClassifyScanStillReportsAGenuineMoveWhenTheNameResolvesElsewhere`.
- **A scan probe carries the fleet credentials EXPLICITLY.** The sweep dials an address,
  and no `Host` block matches an address — it matches an alias — so ssh offered neither the
  fleet user nor the fleet key and every responder came back "would not authenticate",
  including hosts already in the fleet. `scanIdentities` collects the distinct
  `User`/`IdentityFile` pairs of the fleet-marked blocks and `identify` tries each, bare
  `ssh` last (right when a wildcard block or the agent already supplies the key). Nothing
  outside the config is ever guessed at. **Beware the mux caveat above when testing this:**
  a live master pins the credentials it was opened with, so a stale socket makes an
  unfixed binary look fixed — compare with `FLEET_NO_MUX=1`. Pinned by
  `TestScanIdentitiesCollectsDistinctFleetCredentials`,
  `TestIdentifyTriesEachFleetIdentityUntilOneAuthenticates`.
- **A scan probe gets past the host key without trusting it for anyone else.** Under
  `BatchMode` an address never connected to fails on the unknown host key before a
  credential is offered, so on a fresh workstation (no `known_hosts`) every responder —
  this machine included — was reported "would not authenticate" without one key being
  tried. `runner.Exec.ScanKnownHosts` makes the probe `StrictHostKeyChecking=accept-new`
  into a per-scan scratch file listed FIRST (ssh writes there), followed by every
  `UserKnownHostsFile` the operator's own config resolves (`ssh -G`, so a custom file or
  `known_hosts2` still refuses a CHANGED key), each path quoted; the operator's files are
  never written. The probe uses `ControlMaster=no` (may ride a master someone primed, never
  leaves one behind) and turns off agent/X11/port forwarding, `LocalCommand` and `SendEnv`
  regardless of a `Host *` block — it now authenticates to hosts nobody vouched for.
- **Because any LAN device can now answer, what it says is untrusted input.** A reported
  hostname must be one `[A-Za-z0-9._-]` token or the row is unidentified (`logged in, but
  reported an unusable hostname`); `sshconf.Add`/`Update` independently refuse any field with
  a control character and any alias with whitespace or `#`, so a newline can never plant a
  `ProxyCommand`. A responder CLAIMING an existing alias from a new address is a `moved`
  write only when its host key proves it (`judgeMove` against `hostkey.Known` for the alias;
  a key ssh verified from the operator's own files leaves no scratch entry and counts as
  proven); otherwise it is `unverified`, never written, and the hint names the `fleet trust`
  recovery. Each unidentified row names ssh's reason (`host key unverified`, `key not
  accepted[; host takes a password]`, `timed out`, `refused/closed the connection`, …), and
  the ssh-copy-id bootstrap hint prints only when nothing was identified AND a refused key is
  among the causes. Pinned by `TestScanProbeAcceptsNewHostKeysIntoTheScratchFileOnly`,
  `TestScanProbeForwardsNothingToAnUnverifiedHost`, `TestScanProbeNeverOpensAMaster`,
  `TestIdentifyRecordsWhyAResponderWasNotIdentified`,
  `TestAClaimedMoveIsWrittenOnlyWhenTheHostKeyProvesIt`, `TestJudgeMove`,
  `TestScanHintOnlyWhenARefusedKeyIsTheProblem`, `TestScanKnownHostsKeepsTheOperatorsFiles`,
  `TestWritersRefuseAValueThatWouldInjectADirective`, `TestAuthMethodsReadsTheRefusalList`,
  `TestReasonNamesWhichNetworkFailureItWas`.
- **Under WSL the subnet comes from the WINDOWS host, not from this kernel.** The default
  route here leaves on the Hyper-V NAT interface (`172.x/20`), a private segment the fleet
  is not on; WSL holds no interface on the real LAN, so it can route there but cannot
  enumerate it and no amount of inspecting local interfaces finds it. That `/20` also
  exceeds `lanscan`'s 1024-address ceiling, so the old behaviour did not merely scan the
  wrong network — it refused to scan at all. `detectCIDR` asks Windows for the address and
  prefix of its lowest-metric default route, and falls back to the local interfaces when
  interop is unavailable or mirrored networking already puts the LAN on `eth0`. Every
  impure edge is injected via `subnetDeps`. Pinned by
  `TestDetectCIDRPrefersTheWindowsHostLANUnderWSL`,
  `TestDetectCIDRFallsBackToLocalInterfacesWhenHostLANUnavailable`,
  `TestDetectCIDRUsesLocalInterfacesWhenNotUnderWSL`.
- **A responder that will not authenticate is never written.** We do not know what it is or
  which user it wants, and guessing would put a broken block in the file every command
  depends on. It is reported and left alone. Pinned by
  `TestApplyScanNeverWritesAnUnidentifiedResponder`.
- **Addresses render in numeric order.** Lexical order puts `.128` before `.16` and `.201`
  before `.61`, which makes a scan of the same network read as noise. Pinned by
  `TestClassifyScanOrdersAddressesNumerically` — a bug found by running a live sweep, not
  by review.
- **One authentication per host, then connection reuse.** Every ssh invocation carries
  `ControlMaster=auto` / `ControlPersist=10m`, so the first connection authenticates —
  interactively, on a real terminal, with fleet never seeing the secret — and every later
  command rides that socket and skips authentication entirely, BatchMode included. This is
  deliberately NOT a stored credential: `sudo -S` reads stdin by design, but `ssh` opens
  `/dev/tty` precisely so a password cannot be piped, so the sudo pattern cannot be copied
  here. Multiplexing is better than copying it would have been — nothing is stored, it
  serves key and password auth alike, and it removes a full handshake per command
  (measured: 3 connections in 0.98s cold vs 0.016s warm).
  **A password-auth host can only be primed interactively.** No BatchMode probe can
  answer a password prompt, so such a host stays `auth-failed` on the CLI until someone
  opens `fleet tui` and presses `s` once; that session establishes the master every later
  command reuses. `bootstrapHint` says so on `fleet status`, because a CLI-only operator
  has no other way to discover it.
  **The relay lane is deliberately NOT multiplexed** (`ControlPath=none` in `viaArgs`): it
  exists because the direct lane failed, and on a client older than OpenSSH 8.4 `%C`
  hashes only `%l%h%p%r` — no `%j` — so the relayed and direct sockets are the same file
  and a live direct master would silently win, skipping the peer entirely. Even where
  `%j` is included, `ConnectTimeout` does not apply to an established master, and the wake
  ladder's budget assumes probing a dead host costs one connect timeout. Pinned by
  `TestRelayNeverReusesAMultiplexedConnection`.
  `ControlPath` uses `%C`, a fixed-length hash: a literal `%r@%h:%p` grows with the user
  and host name and can exceed the ~104-byte unix socket limit, at which point
  multiplexing fails SILENTLY and prompting returns. The TUI's interactive `s` session
  passes the SAME options via `runner.MuxArgs`, or it would open its own socket and the
  next probe would prompt again. **Caveat:** a live master pins the connection settings it
  was opened with, so an `IdentityFile`/`User` change does not take effect until it expires
  or is closed (`ssh -O exit -o ControlPath=~/.ssh/fleet-mux-* <host>`). `FLEET_NO_MUX=1`
  disables the whole mechanism. Pinned by `TestEveryRemotePathCarriesTheMuxOptions`,
  `TestControlPathIsShortEnoughToBeAUnixSocket`, `TestMultiplexingCanBeDisabled`.
- **fleet's ssh never forwards the operator's locale.** Every ssh invocation goes through
  ONE constructor, `runner.sshCmd`, whose `Env` is `filteredEnv(os.Environ())` with
  `LANG`, `LANGUAGE` and every `LC_*` variable removed — the choke point exists precisely
  so no future call site can rebuild its own `exec.Command("ssh", …)` and forget the
  filter. This matters because an operator's `/etc/ssh/ssh_config` commonly sets
  `SendEnv LANG LC_*`, which forwards their workstation locale to whatever host ssh
  connects to; a host that never installed that locale package answers with
  `/bin/bash: warning: setlocale: LC_ALL: cannot change locale (en_US.UTF-8)` on stderr,
  on every single command, which `histindex.WarnFilter` (see above) then correctly counts
  as a warning on an otherwise perfectly healthy host — ssh can only forward what it finds
  in ITS OWN environment, so nothing on the remote needs to change. Everything else
  (`SSH_AUTH_SOCK`, `PATH`, `HOME`, …) passes through untouched. Pinned by
  `TestFilteredEnvDropsLocaleKeepsEverythingElse`, `TestEverySSHSiteUsesFilteredEnv`.
- **The update, probe and status lanes run in place on the machine fleet is running on.**
  A host that is this machine gets its commands in a local shell through `runner.Exec.cmd`
  (batch) and `Exec.interactiveCmd` (terminal-owning), the two forks between the
  transports. The reason is the session, not the round trip: sshd on macOS hands out a
  session that cannot read the login keychain (`security: User interaction is not
  allowed`), so a git credential helper that keeps its token there has no answer, the
  fetch falls back to a prompt with no terminal, and `sync` fails with `could not read
  Username for 'https://github.com'` — on the operator's own machine only, and only for a
  private repo. The local lane keeps ssh's contract (argv joined by spaces, the user's
  `$SHELL -c`, cwd `$HOME`), so every script builder is unchanged, and it keeps ssh's
  terminal rules too: a **batch** command runs in its own session (`Setsid`), so it cannot
  open `/dev/tty` and a step that would prompt fails at once instead of prompting on the
  dashboard's raw terminal; an **interactive** command gets its own foreground process
  group, so Ctrl-C reaches the step and not fleet, and fleet takes the terminal back
  afterwards. Either way a deadline kills the whole process group, not just the wrapper
  shell. The environment is fleet's own minus git's repository pointers (`GIT_DIR`,
  `GIT_WORK_TREE`, `GIT_INDEX_FILE`, …). **The decision is stricter than the dashboard's
  highlight**: `isLocalHost` costs a colour when wrong and says yes on the alias alone;
  `runsHere` runs a script, so it accepts only what `ssh -G` resolves — the address ssh
  would dial is loopback, one of ours, our full hostname, or on macOS our Bonjour name
  (`<LocalHostName>.local`, cached: re-read after `localVerdictTTL`, a miss retried after
  `bonjourMissTTL`; the one name that follows a Mac across
  Wi-Fi and Ethernet); same `user`; port 22 (any
  other is a container or VM published here); no `ProxyJump` / `ProxyCommand` — and
  nothing is local under WSL, where the Windows host can share this kernel's addresses. A
  verdict is trusted for `localVerdictTTL` (30 s) and then asked again with the machine's
  addresses re-read, because the dashboard outlives config edits and network changes.
  **Not covered, still ssh to self:** the dashboard's `s` shell and provider handoffs
  (they build their own `ssh -t` argv), the wake ladder (`newWaker` strips the local lane
  with `sshOnly`: its peer rung needs a real `$SSH_CONNECTION`), bridges, and every command
  built on the zero `Exec` (keys, config, enroll, trust). `FLEET_NO_LOCAL=1` is the way
  back, and the A/B for a suspected regression. Residual: with `$SHELL` unset (cron,
  launchd) the local shell is `/bin/sh`, where sshd would have used the passwd shell.
  Pinned by `TestALocalHostRunsInPlaceOnEveryDirectLane`,
  `TestRunsHereWhenSSHDialsThisMacsBonjourName`,
  `TestARemoteHostStillGoesOverSSH`, `TestRelayAndBridgeNeverRunLocally`,
  `TestLocalCommandKeepsTheSSHContract`, `TestLocalCommandDropsGitRepositoryPointersOnly`,
  `TestLocalBatchCommandHasNoTerminal`, `TestADeadlineKillsEverythingTheLocalStepStarted`,
  `TestLocalIsOptInAndCanBeSwitchedOff`,
  `TestRunsHereOnlyWhenSSHWouldLandBackOnThisMachineAsThisUser`,
  `TestAnAliasNamingThisMachineIsNotEnoughToRunHere`,
  `TestLocalMatcherCachesBrieflyThenAsksAgain`, `TestSSHOnlySwitchesTheLocalLaneOff`,
  `TestHeaderNamesTheLocalTransport`. The interactive hand-over (foreground group, terminal
  taken back) is verified by hand under a pty, not by a test.
- **A missing `~/.ssh/config` is an EMPTY fleet, not a failure.** Every command reads the
  inventory through `readConfig`; four of them once used `os.ReadFile` directly and treated
  "missing" as fatal, which made `fleet` refuse to start on precisely the fresh machine that
  needed setting up — and once bare `fleet` opened the dashboard, that was the first thing a
  new user hit. Pinned by `TestMissingConfigIsAnEmptyFleetNotAnError`.
- **First run offers, it never assumes.** An empty fleet triggers an offer to create the
  config and then to scan; nothing is written without an explicit yes, and no self entry is
  added (a `HostName` equal to the machine's own name resolves to loopback, which the
  transfer verbs correctly refuse as a peer — a confusing thing to create for someone
  automatically). An existing key is ALWAYS looked for before generating is offered:
  a second key where a good one exists is how a machine ends up with credentials nobody
  can account for. Pinned by `TestPickIdentityPrefersAnExistingKeyOverGenerating`.
- **Interactivity is decided by asking the descriptor, not the file mode.** `/dev/null` is
  itself a character device, so the usual `Mode()&os.ModeCharDevice` idiom classified a
  script run with `</dev/null` as interactive — it printed a question nobody could see and
  read the EOF as "no". `isTerminal` uses `term.IsTerminal` (already in the module graph via
  bubbletea, so no new dependency). Pinned by `TestDevNullIsNotATerminal`.
- **Bare `fleet` opens the dashboard.** Help is `fleet help` (and `--help`). `Args` is
  constrained so a mistyped subcommand still errors rather than falling through to the TUI
  and hiding the typo behind a working-looking UI.
- **The TUI list orders by host name, never by severity.** Severity ordering is unstable
  while rows stream in: a class changes, its severity changes, and the row jumps under the
  operator's eyes. `fleet status` keeps worst-first — a one-shot report has no re-sorting
  problem and leading with the broken hosts is the point there. Pinned by
  `TestTUIOrderDoesNotMoveWhenAClassChanges`.
- **Config transfer is one-way, always.** `config pull` and `config push` each move
  configuration in exactly one direction, named at the call site. There is deliberately no
  `sync` verb: a combined operation would resolve conflicts by policy instead of by an
  operator reading a diff, and would make one mistake's blast radius the union of both
  directions. `config diff` shows both directions and writes nothing — that is how you
  choose a verb, not a third direction.
- **A transfer cannot carry an exec directive.** `sshconf.Host` models only inert fields,
  so `ProxyCommand` / `LocalCommand` / `Match exec` have nowhere to land. This is
  STRUCTURAL, not a filter — there is no allowlist to forget to update. Because that also
  makes the exclusion invisible, `cfgplan` scans the raw text and NAMES what it withheld,
  along with any `Include` it could not follow. Pinned by
  `TestBuildNeverCarriesAnExecDirective` and `TestBuildNamesWhatItWithheld`.
- **`Add` purges; `Update` preserves.** `sshconf.Add` re-renders a block from the struct
  and would silently take an operator's `ProxyCommand` with it, so it is used ONLY for
  aliases that do not exist yet. Every update goes through `sshconf.Update`, which
  rewrites the four modelled directives in place. Pinned by
  `TestUpdateRewritesOnlyModelledDirectives`.
- **A transfer MERGES into the destination, never replaces it.** Applying a plan to an
  empty string would delete every host and directive the destination had that we do not
  model. Push applies onto the target's own text. Pinned by
  `TestPushMergesIntoTheTargetConfigRatherThanReplacingIt` — a bug caught by that test
  before it ever ran against a machine.
- **A push validates before it commits.** The staged config is parsed by ssh ON THE TARGET
  before it can replace the live one, the original is backed up first, and the target is
  re-probed after. Fleet cannot repair a host it can no longer reach — the transport it
  would need is the thing that broke — so these guards exist to make that outcome unlikely
  and human-recoverable when it happens. Pinned by `TestRemoteInstallValidatesBeforeMoving`.
- **A push never silently retargets its own route.** A plan that changes `HostName`/`Port`/
  `User`/`IdentityFile` for the alias being written to is refused without
  `--allow-self-retarget`. Pinned by `TestSelfRetargetIsDetected`.
- **Omission is never deletion.** An empty field on either side leaves the destination
  value alone; no transfer blanks a directive the other side simply did not set.
- **Key readiness is a `stat`, never a read.** An imported `IdentityFile` is only a path,
  so a missing key is NAMED rather than left to fail at connect time — but no private key
  is ever read, transmitted, or written. `keys sync --host` authorizes only named hosts,
  and hosts that refuse us are reported as needing MANUAL bootstrap, because appending to
  a remote `authorized_keys` requires the access we are trying to establish.
- **A keys-only refusal is routed to `fleet keys enroll`, never to `ssh-copy-id`.** When
  ssh's `Permission denied (…)` lists no `password`/`keyboard-interactive`
  (`sshfail.KeysOnly`), the probe sets `sshfail.KeysOnlyNote`; `A` is withheld
  (`canAuthorize`), and the status hint, scan hint, TUI tip and first-run onboarding all
  name `fleet keys enroll <selfDest()>` — to be run on a machine that already has access.
  Every add to an `authorized_keys` (sync, enroll, onboarding) goes through ONE builder,
  `appendKeyCmd`: append-only, needle-matched on type+blob (comment, spacing and CRLF
  ignored), backup before write, newline-safe, and a key present only behind options is
  reported `restricted`, never widened. Its twin `revokeKeyCmd` (`keys delete`) matches
  the same way ON the host — never by echoing a displayed line back through the shell —
  and fails unless the key is verifiably gone. Remote builders run as `posixSh(...)`
  (`sh -c '<cmd>'`) so a fish/tcsh login shell cannot break them, and their awk avoids
  `!` and POSIX classes (tcsh, mawk 1.3.3). Pinned by the `TestAppendKeyCmd*`,
  `TestRevoke*`, `TestRemoteBuildersRunUnderShFromAnyLoginShell`, `TestEnroll*` and
  `TestKeysOnly*` tests.
- **An empty config is never backed up.** `writeConfig` skips the backup when the old file
  is empty/whitespace: onboarding creates it empty seconds before the scan writes it, and
  the 0-byte `config.bak-*` read like lost data. Pinned by
  `TestWriteConfigSkipsTheBackupOfAnEmptyFile`.
- **The TUI delegates config transfer to the CLI verb.** `p` / `P` suspend the TUI and run
  `fleet config pull|push`, so the diff is visible and every guard applies identically from
  either entry point. A second confirm flow inside the TUI would be a second place for
  those guards to drift.
- **An answering host is never woken, and never relays.** The ladder rouses machines
  asleep at layer 2; a host that refused us is awake, so waking it spends a full budget
  (~12s) per host per run to fix nothing. It is equally never ranked as a live relay
  peer — we cannot run a command through a hop that refuses us. Pinned by
  `TestWakeLadderNeverFiresForAnAuthFailure` and
  `TestAuthFailedHostIsNeverOfferedAsALiveRelayPeer`.
- **The header says what `u` would run, after where you are.** `📦 <repo>:<entry> (<sha>)` is
  `updplan.Plan.Entry()` — the baseline repo's last run step (the same repo the status column
  tracks), else the plan's last run step, with `+N` for the other run steps — computed once in
  `newTUIModel`. The `(sha)` is the commit `u` DELIVERS, not what this machine has checked out:
  `origin/<Branches[0]>` (`--update-ref` is already folded in; `default` is `origin/HEAD`),
  resolved in this machine's clone at the plan's own path — never `--repo`, which can be a
  different repo (the dotfiles default under a playground plan), while a gss worktree shares its
  refs with that clone anyway. One git call, with a 2s timeout and a `--show-toplevel` check (`git -C` walks up, so a plain dir under a git-managed `$HOME` would
  otherwise answer with the parent's commit). Anything unresolvable is no `(sha)`, never a guess.
  Like `base.Head()` it is read once — a local update does not move what the fleet is brought to.
  `run:` text is stripped of control characters before rendering. The badge only gets the width
  the host badge left and is dropped below 12 columns. Pinned by `TestBannerNamesThePlanEntryAndCommit`,
  `TestPlanBadgeGivesWayToTheHostBadge`, `TestResolveEntrySHA*`,
  `TestGitRevParseRefusesADirectoryInsideAnotherRepo`, `TestPlanBadgeStripsControlCharacters`
  and the `TestEntry*` cases in `internal/updplan`.
- **The dashboard says which machine it is RUNNING on, and never guesses.** Every row looks
  like a remote, so the header carries a `⌂ <hostname>` badge and the matching row's alias is
  painted the same colour (`localColorFor` — per palette —, deliberately none of the drift classes' colours —
  location is a different question from status). The match is by ADDRESS *and* by NAME and
  either suffices, because each covers the other's blind spot: a DHCP move makes a configured
  `HostName` stale while the alias still names the box, and a nickname alias says nothing
  about the box while its address still resolves to it. On macOS the Bonjour name
  (`<LocalHostName>.local`) is a name of ours too, compared whole: macOS suffixes it because
  another Mac owns the plain `<name>.local`, so a `.local` target never matches by short name, and is a verdict the alias fallback does
  not override (`runsHere` applies the same rule). Loopback in any spelling (`127.0.0.0/8`,
  `::1`, `localhost`) is local by definition. There is deliberately **no DNS**: a resolver hang
  would stall startup for a cosmetic highlight, so a name that needs resolving simply does not
  match. Not being in the fleet is SAID (`(not in fleet)`) rather than left to look like an
  unhighlighted row, the pick walks the alias-sorted rows so two matching blocks resolve the
  same way on every run, and a search hit outranks the highlight (the search is transient; the
  badge is re-readable). `detectLocal` is called once in `tui.go` and handed to `setLocal` as
  data — a model that read the hostname itself would render the developer's machine into every
  test. Pinned by `TestLocalHostMatchesByAlias`,
  `TestLocalHostMatchesThisMacsBonjourName`, `TestLocalHostDoesNotTakeTheMacThatOwnsOurPlainBonjourName`,
  `TestLocalHostMatchesAnAliasThatIsOurBonjourLabel`,
  `TestABonjourHostNameIsAVerdictTheAliasCannotOverride`, `TestBonjourCacheRetriesAMissAndRereadsAHit`,
  `TestRunsHereRefusesABonjourNameThatIsOnlyOurHostname`, `TestLocalHostMatchesByInterfaceIP`,
  `TestLocalHostMatchesLoopback`, `TestLocalHostRejectsEveryOtherMachine`,
  `TestLocalAliasIsDeterministicWhenTwoBlocksMatch`,
  `TestBannerSaysWhenThisMachineIsNotInTheFleet`, `TestBannerStaysInsideThePanel`,
  `TestLocalHighlightDoesNotChangeTheRowWidth`, `TestSearchHighlightWinsOverTheLocalHighlight`.
- **The banner's commit is a link, and a doubtful link is no link.** `commitURL` resolves
  `Repo` (injected verbatim from `git remote get-url origin`) to a GitHub commit page and
  returns "" for anything else — a GitLab remote wants `/-/commit/`, so a guessed URL would be
  a broken link that looks exactly like a working one, strictly worse than the plain text it
  replaced. A build with no real SHA (`none`, `dev`) links nothing rather than offering a 404.
  The URL rides in an OSC 8 escape and therefore costs ZERO cells, which is what keeps the
  panel's width budget intact. Pinned by `TestCommitURLAcceptsEveryRemoteSpelling`,
  `TestCommitURLNeedsARealSHA`, `TestCommitURLOnlyLinksKnownForges`,
  `TestBannerVersionLinksTheCommitAtZeroWidth`, `TestBannerVersionIsPlainWithoutASHA`.
- **Updates are cancellable, and quitting cancels them.** `Executor.RunHostCtx` threads one
  context through every step: a cancel kills the step's local `ssh` (the same path a timeout
  takes), is never retried, cuts a backoff short, and marks that step and every unstarted one
  `cancelled`. A due `<repo>.restore` still runs, on `context.WithoutCancel`, so stopping an
  update never strands stashed work. In the TUI `ctrl+c` cancels the in-flight hosts among
  `updateTargets()` (else every in-flight update), armed by the first press and confirmed by
  an immediate second — any other key disarms it; with nothing to cancel it still quits. That
  is the sdk's shared `keymap.Interrupt` (`sdk/libs/tui/GUIDE.md` §3); fleet still routes keys
  by hand, so `TestCancelKeyIsTheSharedInterruptBinding` keeps the two in step. A
  cancel that lands before a cancel func exists (precheck, or between `pump` and
  `streamStartedMsg`) is recorded in `cancelReq` and honoured by the arriving message. `q`
  while busy warns, then cancels everything and exits once no update is in flight (a wake
  ladder is not cancelled and does not hold the exit); a third `q` exits at once, and a
  warning the updates outlived lapses. The row reads `cancelled`, never `FAIL`. Pinned by
  `TestCancelMidStepStopsTheHostWithoutRetrying`, `TestRestoreStillRunsAfterCancel`,
  `TestCtrlCArmsThenCancelsTheRunningUpdate`, `TestCancelBeforeTheStreamStartsCancelsItOnArrival`,
  `TestQuitCancelsEveryUpdateAndExitsOnceTheyStop`.
- **TUI in-flight ownership**: a host is in exactly one of `pending` / `updating` /
  `waking` / resolved. Refresh skips hosts an async path owns; every completion
  re-polls its host. Two async paths must never own one row.
- **A layout change repaints the whole screen** (`tuiModel.Update` wraps `update`
  and batches `tea.ClearScreen` when `layoutSig` changed — mode, open panes,
  panes *active* (open AND non-empty: the heights key on `logActive`/`errActive`,
  so the first streamed line of a session is a layout change), history list/run;
  search mode is not one, its prompt reuses the status row). bubbletea repaints
  only lines whose text changed and skips the rest; on a terminal whose usable
  rows differ from what it reported (a mobile client with a bar over the bottom
  row), a full-height frame scrolls by one and skipped lines keep stale content —
  duplicate host rows, two log headers. Fleet's frames themselves never exceed
  the terminal (`fitFrame`, and every budgeted panel line is truncated to
  `panelInner` by `renderPanel`; the `wrapPanel` dialogs are measured instead).
  The repaint recovers a one-shot shear like that; a device that persistently
  under-reports its rows re-scrolls every frame and needs the (deferred) one-row
  bottom reserve instead. It fires only on layout changes because a clear costs
  one blank frame and would flicker on every streamed line. Pinned by
  `TestLayoutChangesRepaintTheWholeScreen`, `TestFirstStreamedLineRepaints`,
  `TestOrdinaryInputDoesNotRepaintTheWholeScreen`,
  `TestRepaintIsBatchedWithTheKeysOwnCommand`.
- **TUI updates are background-first**: `tea.ExecProcess` suspends the WHOLE TUI, so
  it is reserved for the sudo-precheck fallback and the `s` ssh action. The default
  lane runs over the runner seam with `BatchMode=yes` so a surprise prompt fails
  fast and visibly instead of hanging.
- **The sudo credential is memory-only and stdin-only.** It is never persisted,
  logged, rendered (the form masks it), placed in argv, or exported as an env
  var — `/proc/<pid>/{cmdline,environ}` are world-readable. `runner.RunStdin` is
  the only channel. Pinned by `TestSudoSecretNeverAppearsInTheRemoteCommand`.
- **Prime and install share one ssh session, and the prime is verified from a
  CHILD process.** sudo's default `timestamp_type=tty` has no tty to key on
  over ssh, so it falls back to the PPID of whatever process ran `sudo` — a
  separate priming connection may not carry, but neither does priming in the
  SAME shell that then execs install.sh: install.sh's own children
  (opt/bin/pkg-install-apt, the keep-alive loop, the docker step) have
  install.sh's PPID, not the top shell's, and never saw a credential primed
  there. `sudoGate` therefore checks with `sh -c 'sudo -n true; exit $?'`, a forked
  child in that same PPID shape, so it can't rubber-stamp a session where the
  children would fail anyway (exit 91 = bad password, 92 = did not persist —
  which now also means "does not reach children"; the TUI routes that case to
  the interactive lane, see below, instead of failing the row). A host with
  `Defaults timestamp_type=global` (or NOPASSWD) has no PPID scoping to trip
  on and keeps the background lane.
- **A failed child-process sudo check reroutes to the interactive lane, it
  does not fail the row.** `sudoGateFailed` (tui_cmds.go) matches the gate's
  exit 92 the same way `explainExit` already string-matches it; tui_model's
  `bgUpdateDoneMsg` case queues the host onto `iaQueue` exactly like
  `errNeedsTerminal` does, with a status line naming the cause — a real pty
  gets sudo's normal tty-keyed timestamp, which install.sh's children DO
  share.
- **The fix for such a host is a sudoers change, never a credential
  bridge.** With `fleet.update.sudo-timestamp-global` on — the default, on
  purpose: it fires only once the operator has typed the sudo password for
  that host, is announced in the stream, and one file undoes it (`bgPolicy`,
  derived by `policyFrom` from the ONE `featflag.Resolve` that `resolveTUIPlan`
  performs for the plan — never a second resolution — fail-closed: unresolvable
  means off) — the preamble becomes `sudoGlobalFixup`: prime; run the child
  check; only if it fails, ONE `sudo sh -c` writes
  `Defaults:<user> timestamp_type=global` to a **root-owned** temp file, has
  `visudo -cf` vet it (stderr left on the stream — "unknown defaults entry"
  on an old sudo is the diagnostic the operator needs), and installs it 0440
  as `/etc/sudoers.d/fleet-timestamp`. Root owns the file from write to
  install: a user-owned temp file would let anything running as the operator
  swap the vetted content before the copy (a permanent sudoers rule, not the
  bounded exposure below). Then announce, re-prime, re-check; if the check
  STILL fails (sudoers.d not included from `/etc/sudoers`) the drop-in is
  removed again, the stream says so, and the step exits `rcSudoFixupInert`
  (93) so `tui_model` names that cause instead of tty keying. A reroute
  therefore always means the host was left as found.
  A security review compared this with forwarding the password to the
  children through an askpass FIFO + `sudo -A` shim and rejected the bridge:
  a compromised step inside install.sh's tree (npm postinstall, plugin update)
  would read the reusable plaintext password from it, whereas
  `timestamp_type=global` only gives it root on that host for the sudo timeout
  — which a primed sudo already grants. Do not reintroduce a bridge. The
  password stays a plain shell variable in the priming shell (xtrace off, never
  exported, never argv — `printf` is a builtin), pinned by
  `TestSudoGlobal*` in `cmd/tui_sudoglobal_test.go`.
- **Bulk adopt is one pass, one write.** `discover --add-all` accumulates every
  `Mark` into a single config then writes once — N separate writes would mean N
  backups and N windows in which a partial write costs SSH access. Nothing
  available ⇒ no write at all.
- **Answers are sticky for the session; the confirm strip is the gate.** This
  deliberately *reverses* the earlier "form starts empty every wave" rule. That rule
  forced a retype for every wave of a fleet-wide update, and retyping is exactly how two
  waves end up applying *different* answers — the opposite of what the form is for. `esc`
  now backs out without forgetting, `u` skips the form when answers are remembered, and
  the protection against stale answers comes from the confirm strip **displaying** them
  (masked) rather than from throwing them away. `F` forgets on purpose; process exit
  forgets unconditionally. Don't "restore" the old behaviour thinking it was an oversight.
- **The credential is session-scoped and never serialised.** Sticky answers widened its
  lifetime from one wave to one process — a bounded, deliberate trade. `~/.config/fleet/answers.json`
  (`0600`) holds `windows` and `gemini` only: the on-disk type has no field for a
  credential, so the mistake is unrepresentable rather than merely avoided. Pinned by
  `TestSavedAnswersNeverContainTheCredential` (asserts on the marshalled bytes) and
  `TestLoadIgnoresACredentialPlantedInTheFile`.
- **The persistence path is INJECTED (`tuiModel.ansPath`), never resolved inside the model.**
  A model that called `answersPath()` itself made every test write to the developer's real
  `~/.config/fleet`. Empty path = no persistence, which is what tests get.
- **So is the CAPTURE path — same rule, learned the same way twice.** `runUpdateWith`
  injected its writer and its runner but resolved the capture itself via
  `newRunLogOutput()`, so every test driving the real CLI path wrote a file into the
  operator's own `~/.local/state/fleet/logs`; a plain `go test ./...` left three there per
  run, and 351 of the 384 files accumulated were named after test fixtures (`h`, `host-a`,
  `alpha`). The capture is now a parameter — production passes `newRunLogOutput()`, tests
  pass `updexec.Discard{}` — and `libs/log` no longer resolves a directory of its own
  (`CaptureOptions` has no `Tool` field and an empty `Dir` means no capture at all), so
  neither layer can invent a location. Pinned by `TestUpdateCapturesOnlyWhereTheCallerNamed`,
  `TestZeroValueCaptureOutputWritesNothing`, and `libs/log`'s `TestEmptyDirMeansNoCapture`.
- **The digest cannot be built on the stdout/stderr split.** `install.sh` writes its own
  explanation of what broke to STDOUT (`WARNING: could not install these apt packages: …`)
  because it is a message to the operator; stderr carries the mechanical cause underneath.
  On a host whose sudo was broken, stderr held 79 lines that were two distinct messages
  repeated 37 times each, while the five lines naming what the machine was now MISSING were
  all stdout — so `--errors` showed the mechanism and hid the consequence. `Problems()`
  reads both, leads with the authored lines in the order they were written, then non-benign
  stderr loudest-first, and collapses repeats to one entry with a count. Colour is stripped
  BEFORE matching, not just before printing: a leading escape sequence hid the `WARNING:`
  prefix from the matcher, so a coloured warning was not merely grouped separately, it was
  not recognised at all — and `Read`'s WARN count strips through the SAME `clean` helper,
  or the table and the digest disagree on precisely the colourised lines. Pinned by
  `TestProblemsLeadWithTheAuthoredDiagnosis`, `TestProblemsCollapseRepeats`,
  `TestProblemsStripColourBeforeGrouping`,
  `TestColouredBenignStderrIsNotCountedAsAWarning`.
- **History in the TUI is VIEW state, never a `tuiMode`.** Modes exist to reroute
  keystrokes -- a key typed in search is text, not a motion -- and history reroutes
  nothing: every motion, both pane toggles and `/` keep their meaning. Only what the panes
  READ changes, from the live stream to a stored capture. The branch lives in two motion
  primitives (`move`/`moveTo`), in `listLen`, and in ONE source accessor (`logEntries`), so
  a second copy of the normal-mode routing table never has to exist to drift out of sync.
  Scope is snapshotted from `updateTargets()` at press time -- the same selection-or-cursor
  rule the update and wake keys use -- so moving the run cursor cannot silently change
  which runs the list covers. Pinned by `TestHistoryKeyScopeFollowsTheSelection`,
  `TestHistoryMotionUsesTheSameKeysAsTheHostList`,
  `TestHistoryMotionLeavesTheHostCursorAlone`, `TestEscUnwindsOneLevelAtATime`.
- **`m.logDir` must be WIRED, and the whole feature is silent when it is not.** It was
  declared and read twice but never assigned outside tests: `H` scanned `""` and always
  rendered "no captured runs", and the same empty string reached `beginStream`, where
  `libs/log`'s "an empty `Dir` means no capture" rule meant the dashboard's own updates
  wrote NOTHING. Both paths looked correct in tests, which inject a temp dir directly into
  `historyRuns`. `wireTUIPaths` now attaches `ansPath` and `logDir` together, in one place,
  so the next path cannot be half-wired. Pinned by `TestTUIWiresTheCaptureDirectory`.
- **The run list has its OWN scroll offset (`histTop`).** `m.vp` belongs to the host list
  and `clampViewport` recomputes it from the host cursor, so slicing runs by it rendered a
  framed header with nothing under it whenever the host cursor sat deeper than the run
  count — and pinned the run cursor off-screen with no way to reach it. Pinned by
  `TestHistoryViewportFollowsTheRunCursor`.
- **Both exits from an open run go through `closeHistoryRun`.** `histRunOpen()` keys off
  `histPath` alone, so `H` toggling off while a run was open brought the dashboard back
  with the stored capture still filling the panes over a live update. It also restores the
  follow state the panes had before the open — a capture is read from its start, and
  returning to a still-growing buffer frozen at line 1 is not a state anyone asked for.
  Pinned by `TestHTogglingOffClosesTheOpenedRun`, `TestClosingARunRestoresLiveFollowing`.
- **A stored line keeps the time it was WRITTEN.** Stamping every line with the model's
  construction time made a three-minute run read as one instant repeated, in the column
  that exists to show how long a step took. Pinned by
  `TestCaptureLinesKeepTheirRecordedTime`.
- **Everything that classifies a captured line strips colour first.** The `!` gutter passed
  `Benign` the raw text while `histindex.Read` strips, so a colourised benign git line
  counted 0 in the run list and raised a warning gutter once opened. Pinned by
  `TestWarnGutterAgreesWithTheRunListColumn`.
- **A history load is answered only for the scope that asked.** Two `H` presses with
  different scopes race; without a scope tag the slower answer overwrote the newer list,
  leaving `histScope` describing one set of hosts while the rows showed another — which
  also flips the HOST-column decision and lets `enter` open a run outside the shown scope.
  Pinned by `TestStaleHistoryLoadIsDropped`.
- **Every pane read follows the active source — body AND chrome.** `errTotal` and
  `warnTotals` join `logEntries`/`errEntries`: a title summing `m.warns` (live-only) over a
  stored capture is the same lie as a body showing the wrong lines. Pinned by
  `TestOpenedRunFillsTheStderrPane`, `TestStderrTitleFollowsTheOpenedCapture`.
- **Reading the past never costs the present.** The log pane is shared with a running
  update, so opening a capture leaves `m.logs` completely alone: the engine keeps appending
  the whole time a run is on screen, and closing it shows the live stream again with
  nothing missing. `tailFor` deliberately does NOT follow the switch -- a host row's FAIL
  text is about the run that failed, not about whatever the operator is reading. Pinned by
  `TestOpeningARunNeverLosesLiveStreamLines`.
- **An opened capture must drive the pane's EMPTINESS check too, not just its contents.**
  `errCount` is maintained incrementally as live lines arrive and is therefore zero for a
  capture read from disk, so the stderr pane rendered "stderr: none captured" directly
  underneath the captured stderr line it was showing. `errTotal()` reads whichever source
  is active; the counter still serves the live path, where it exists to keep height queries
  off a 2000-entry filtered rebuild. **Found by the demo frames, not by a unit test** --
  every unit assertion about the opened capture passed while the pane on screen said the
  opposite, which is the case for rendering real frames and looking at them. Pinned by
  `TestOpenedRunFillsTheStderrPane`.
- **The new panel gets its own size sweep.** The existing 1219-size sweep renders the HOST
  list and says nothing about the run list, and bubbletea drops lines from the TOP of an
  over-tall frame -- one row of overflow walks the banner off the screen. Both history
  states are swept, including the empty-history prose, which wraps and is the likelier to
  grow. Pinned by `TestHistoryFrameNeverExceedsTheTerminal`.
- **The digest CLASSIFIES; it never hides.** Every line still appears — advisories are
  labelled and sorted last, not suppressed, because a filter that hides is a filter that can
  hide the one line that mattered. Three reductions, all structural rather than selective:
  continuation lines attach to their parent as detail (an unfinished sentence ending `,` `:`
  `\`, a line indented **two** spaces past its severity tag, or the same tool tag at the same
  timestamp), near-duplicates differing only by an identifier collapse to one entry with a
  count and an elided middle (`9× WARNING: ollama create teams-… failed`, cut on rune
  boundaries and carrying every merged entry's detail with it), and repeats
  collapse by count. Together those took a healthy host from 34 "problems" to 8.
  Each rule is deliberately shallow — a miss costs tidiness, never information.
  **Two traps found by real captures, both now pinned:** the tool-tag rule needs the same
  TIMESTAMP or a tool's independent remarks merge (`install_herdr:` says two unrelated
  things); and the indentation rule needs **two** spaces, since `WARNING: text` always has
  one and a single-space test folded the entire list into its first entry. A line already
  recorded as a problem is a REPEAT, not a continuation — checked first, or a repeated
  tagged line folds into itself and loses its count. Pinned by
  `TestContinuationLinesFoldIntoTheirParent`, `TestSeverityTagIsNotATagForFolding`,
  `TestNearDuplicatesCollapseIntoOne`, `TestDistinctFailuresAreNotMerged`.
- **Class is decided by CONTENT, not by stream.** `install.sh` sends some of its own
  warnings to stdout and others to stderr — on one host every install failure arrived on
  stdout, on another every one arrived on stderr — so keying the class off the stream left
  the `failures` group empty on exactly the hosts that had failures. An explicit
  `WARNING:`/`ERROR:` marker is a failure wherever it was written; the stream only decides
  the remainder, where an unrecognised stderr line is cause-level evidence. Advisories
  (`npm warn`, `[notice]`, gcloud's component notice, pip's root-user warning) are matched
  by a short, specific list — an unrecognised line stays a failure, the same conservative
  default `Benign` uses. Pinned by `TestFailureIsDecidedByContentNotStream`,
  `TestAdvisoriesAreClassifiedNotHidden`.
- **An empty digest is "clean" ONLY if the run was observed.** An interactive run captures
  none of `install.sh`'s output, so it digests to nothing for the same reason a perfect run
  does; reporting that as clean would mark a host verified on the strength of a file known
  to be missing the only part that mattered — the same unearned success fleet exists to
  catch. `Capture.Observed` is false when a `run` step's banner is followed by no output,
  or when the capture carries `updexec.InteractiveNote`. The STRUCTURAL rule is the load-
  bearing one: the note is recent and every capture already on disk predates it, which is
  exactly the set of past runs someone opens this tool to investigate. A genuinely silent
  batch step reads as unobserved too — the conservative direction. Pinned by
  `TestUncapturedRunIsNotReportedAsProblemFree`, `TestARunStepWithNoOutputIsUnobserved`,
  `TestARunStepWithOutputIsObserved`, `TestUncapturedRunIsNotCalledClean`.
- **`history` reads the capture; it never claims an exit code.** A capture records
  OUTPUT, not a status, so the listing's RESULT column says `finished` / `unfinished` —
  whether the run reached its footer — and never `ok` / `failed`, which the file cannot
  prove. The warning count (`⚠N`) goes through `histindex.WarnFilter`, the SAME classifier
  the TUI's badge and errors pane use, so the CLI and the dashboard cannot disagree about
  what a warning is. `--errors` is deliberately the RAW stderr projection (`Capture.Stderr()`,
  every stderr line — what the log pane marks with its `!` gutter), not the warning subset,
  and `Problems()` keeps its own digest folding; `internal/updexec.StderrMark` is exported for the same
  reason — the reader must strip exactly what the writer wrote, and two copies of `"!! "`
  would drift. The log directory and the timezone are both PARAMETERS of `runHistory` (see
  the injected-capture invariant above). Pinned by `TestHistoryListsNewestFirstWithOutcome`,
  `TestHistoryErrorsShowsOnlyStderr`, `TestHistoryUnknownHostNamesWhatExists`.
- **A warning is more than "non-benign stderr" — `histindex.WarnFilter` is the ONE place
  that decides, and everything that counts or badges a warning goes through it.**
  `updexec.Benign` alone recognises routine ssh/git/sudo chatter but not a tool
  announcing news about ITSELF: gcloud's 3-line self-update nag
  (`Updates are available for some Google Cloud CLI components. …` / `please run:` /
  `  $ gcloud components update`) is real, non-benign stderr on its own terms, and before
  `WarnFilter` existed it badged every host that ran gcloud with a permanent ⚠3 that
  had nothing to fix. `WarnFilter.Warn` is STATEFUL per line stream: a line is a warning
  only if it is stderr, not `updexec.Benign`, not itself matching `advisoryPatterns`, and
  not a `continues()` continuation of the IMMEDIATELY PRECEDING line when that line was
  itself an advisory (narrower than `Problems()`'s own folding, which continues off any
  prior problem — a real warning that happens to end in `:` must not give its own next
  line a free pass). A caller streaming several hosts at once MUST give each host its
  own `WarnFilter` (the TUI keeps `m.warnFilters` keyed by alias) or one host's line
  landing between another's advisory and its continuation would break the fold; a single
  capture (`histindex.Read`, `captureEntries`) is always one host, so one filter walked
  in file order is enough. The errors pane (`errEntries`/`errCount`/`histErrCount`) shows
  exactly the WARNING subset now, not every stderr line — the log pane still shows every
  line, stderr gutter included, for anyone who wants the raw stream. Pinned by
  `TestWarnFilterFoldsTheGcloudNagToZero`, `TestWarnFilterKeepsPerHostState`,
  `TestWarnFilterExemptionRequiresAPrecedingAdvisory`, `TestGitChatterAndGcloudNagStayOutOfTheErrorsPane`,
  `TestBadgeCountEqualsTheErrorsPaneLineCount`.
- **Captures are kept 50 per HOST** (`captureKeep`), not globally. `libs/log` defaults to
  200, which is far more scrollback than an operator reads; 50 answers "what changed since
  this host last worked" while keeping the directory listable. Pruning is per subject and
  runs inside `NewCapture`, so a host updated once a month never has its history evicted by
  one updated hourly — and equally, a RETIRED host's 50 files are never reclaimed, because
  nothing new is ever captured for it. Pinned by `TestCaptureKeepsFiftyRunsPerHost`.
- **Branch costs no extra round-trip.** The live checked-out branch rides in the *same*
  remote command as the stamp read, split on `probeDelim`. A second dial per host would
  double the poll for one column. Pinned by `TestBranchCostsNoExtraRoundTrip`.
- **The frame must never be taller than the terminal.** bubbletea's standard renderer
  drops lines from the TOP of an over-tall frame ("we can't navigate the cursor into the
  terminal's scrollback buffer"), so a single row of overflow silently walks the banner off
  the screen — which is what an operator sees as "the window shifted up and ate the header"
  during a multi-host update. Three things kept it from fitting, and all three are now
  structural rather than arithmetic: **(a)** lipgloss counts horizontal padding INSIDE
  `Style.Width`, so a panel declared `Width(n)` with `Padding(0, 1)` gives content only
  `n-2` cells — `panelInner()` is that number and `renderPanel` clamps every line to it, so
  a long log line can no longer wrap onto a second row; **(b)** the log pane's height is
  MEASURED against the already-rendered banner, list and status blocks rather than predicted
  from a constant (the old `- 10` was three short: the banner had grown a row and the panels
  had grown borders); **(c)** a style is never applied to already-rendered text — lipgloss
  re-styles character by character, so nesting stranded the streaming legend's escape bytes,
  printed them as literal `[38;5;33mhost-nano[0m`, and counted them as visible cells.
  `View()` then verifies rather than trusts: it hands log rows back until the frame fits,
  drops the pane entirely for a dialog that outgrows it, and `fitFrame` clips the BOTTOM as
  a last resort so the header is never what is lost. Prose dialogs (`wrapPanel`) still wrap
  — losing the tail of the force-reset warning is worse than spending a row — and their
  height is measured, so they cost the log pane rather than the banner. Pinned by
  `TestViewNeverExceedsTerminalHeight`, `TestViewFitsAcrossEveryTerminalSize` (1219 sizes),
  `TestLogTitleNeverNestsStyles`,
  `TestHelpOverlayOnAShortTerminalSaysWhatItHidRatherThanOverflowing`, and the height guard
  in `TestDemoFrames` — the twin of the width guard, whose absence is why this shipped.
- **Truncation must CLOSE the style it cuts through, and tests must run under a real
  colour profile.** `trunc` is `ansi.Truncate`, not a hand-rolled rune loop. The hand-rolled
  version copied runes until the width ran out, which dropped the trailing reset of any
  styled run it cut in half; lipgloss ends the line for padding but then **re-opens** the
  still-open style at the start of the NEXT line, so a streaming legend cut inside a host's
  colour repainted the row below it — the first log row's timestamp rendered in that host's
  colour instead of dim, while every row beneath it was correct. `ansi.Truncate` keeps
  collecting escape sequences past the cut, so the run's own reset survives; it is also one
  pass instead of re-measuring the whole accumulated prefix per rune (a 300-character line
  went 21.5µs → 1.1µs, 187 allocs → 3, and a full `View()` 731µs → 480µs). The second half
  of this invariant is why the first half shipped broken: `init()` pins `termenv.Ascii`, and
  under Ascii every style is a no-op, so a 1219-size sweep was measuring frames with no
  escape bytes in them at all. **Any test that reasons about layout, width, or styling must
  set `ANSI256` itself.** Pinned by `TestTruncClosesTheStyleItCutsThrough`,
  `TestTruncLeavesUnstyledAndShortStringsAlone` and
  `TestLeakedStyleNeverRepaintsTheFollowingRow` — those three, and only those three, pin the
  style half. `TestViewNeverExceedsTerminalHeight` and `TestViewFitsAcrossEveryTerminalSize`
  now run under `ANSI256` as well, which pins the WIDTH half against escape bytes being
  miscounted; neither of them catches a leaked style, so do not treat the 1219-size sweep as
  cover for one.
- **PINS is width-gated, one helper.** `showPins()` (panel inner >= `pinsMinInner()` =
  `rowPrefixWidth + pinsColWidth + updateMinWidth`) drives the header, `rowView`, and
  `failWidth`, so they cannot disagree. Hidden, the table is byte-identical to before and
  `rowTip()` names drift on an otherwise healthy row instead.
- **Row width is derived, not guessed.** `rowPrefixWidth` sums the same numbers as
  `rowView`'s format string and `failWidth` budgets from it; the failure cause is dropped
  rather than clamped to a floor when nothing fits. Adding the BRANCH column against a
  hardcoded prefix overflowed the row, and a minimum-width floor pushed it past the edge
  anyway — both caught by the demo width guard.
- **TUI cursor/selection are alias-keyed**, never index-keyed — rows re-sort as they
  stream in.
- **Wake never mutates a target.** The ladder sends ICMP, reads `$SSH_CONNECTION` on a
  peer, and probes — nothing else. It runs automatically inside `status`, a *read* path,
  so anything that wrote to a host would be a side effect of merely looking at it. Pinned
  by `TestWakeNeverSendsAnythingThatWritesToATarget` (argv allowlist + banned-substring
  sweep).
- **Only a DIRECT re-probe may report `Woke`.** A successful `ssh -J` proves the *peer*
  can route to the target, which is strictly weaker than "this workstation can". Reporting
  wake on relay success alone would turn a real network partition into a green row. Pinned
  by `TestRelaySuccessAloneNeverReportsWoke`.
- **The cheap rung may not starve the effective one.** `retry` gets at most `Budget/3`;
  the rest is reserved for `peer-relay`. Found by live testing, not review: two retries
  against a dead host ate a 20s budget whole and the relay never ran. Pinned by
  `TestRetryRungCannotStarveThePeerRelay`.
- **`waking` joins the in-flight ownership set.** A host is in exactly one of `pending` /
  `updating` / `waking` / resolved; refresh skips the first two, `u` and `s` cannot claim
  a waking host, and every wake completion releases its claim **unconditionally** — a
  failed ladder that kept ownership would freeze that row for the rest of the session.
- **No `ping -W` anywhere.** It means *seconds* on GNU and *milliseconds* on BSD. Local
  pings are bounded by `exec.CommandContext`; the relay nudge is detached and never waited
  on at all.

## Gotchas

- **`fleet update init` shadows a host named `init`.** `init` is a subcommand of `update`, so
  `fleet update init` always writes the starter plan and never updates a host called `init`.
  Deliberate: a plan-authoring verb needs a stable name more than that hostname needs
  protecting. Rename the host, or drive it from `fleet tui`.
- **An interactive step's output is NOT in the capture — the capture says so.** `ssh -t`
  hands the terminal to the remote command, so not one byte of an `interactive: true` step
  (the default plan's `./install.sh`) passes through this process. The capture holds the
  step banner, the `(interactive step: output went to the terminal …)` note, and nothing
  else — a two-minute install that did the entire job leaves a ~570-byte file. Without the
  note that is indistinguishable in `fleet history` from a step that produced no output at
  all, which is exactly how a broken-sudo run and the successful re-run that fixed it came
  to look identical. Capturing it for real needs a pty proxy; naming the gap costs one
  line. **The note describes the LANE, not the plan flag.** `Background` (the TUI) runs an
  `interactive: true` run step as Batch and tees every line into the capture, so writing
  the note there would stamp "output went to the terminal" onto a file holding the whole
  run — and `histindex` reads that as "never observed" and refuses to call the host clean,
  inverting the exact signal the note exists to give. Pinned by
  `TestInteractiveStepSaysItsOutputWentToTheTerminal` and
  `TestBackgroundLaneDoesNotClaimAnInteractiveGap`.
- **A `timed out` (or `cancelled`) step is "we stopped waiting", not "it stopped".** The deadline kills the
  local `ssh`; the remote command keeps running (an `install.sh` in the middle of `apt` will
  finish on its own; a non-tty remote job usually dies at its next write once ssh is gone). Check the host before re-running, and list `timeout` in `retry.on` only
  for steps that are safe to start twice.
- **Manual recovery after a failed carry/restore**: the report line names everything you
  need — `restore-failed stash=<sha> branch=<orig>`. On the host:
  `git checkout <orig> && git stash apply <sha>` (then `git stash drop <sha>` once it applied
  cleanly). The stash is never dropped by fleet unless its apply succeeded, so nothing is
  lost while you look. A `rescue` lives at `~/.local/state/fleet/rescue/<repo>/<ts>` as a
  worktree on `fleet-rescue/<ts>`.
- **The gff SDK link costs +5.56 MB.** Wiring `internal/featflag/gff.go` took the binary from
  7.1 MB to 12.7 MB (+78 %); it is the only import of `sdk/gff/pkg/gff`, behind the
  `featflag.Source` interface, precisely so the follow-up — a `gff get` shell-out adapter
  implementing the same interface — can swap it out without touching a caller. Tracked in
  `docs/mbo/plans/fleet-update/TRACKING.md`.
- **Every fleet host is currently `behind`, so the mutating live gates are pending on the
  operator.** G1 (no-file `--dry-run`), G2's wire (`--dry-run` of a two-repo + gh-auth plan)
  and G4 (`gff set fleet.update.enabled false` ⇒ built-in) are evidenced under
  `docs/mbo/plans/fleet-update/evidence/e2e/`; G2-live (failing `make` cascade), G3 (gh-auth
  zero prompts), G5 (TUI lanes), G6 (clean feature-branch round-trip), G7 (carry
  round-trip), G8 (carry conflict keeps the stash) and G9 (forced 255 retried with backoff)
  need a host it is safe to mutate. Do not describe those as run.
- **A `664` plan loads only where the group is provably the owner's alone.** git stores
  only the exec bit, so `opt/etc/fleet/fleet.yaml` comes out `664` under umask `002`
  (Debian's and Ubuntu's default) at every clone and every pull that changes it. The mode
  check IS the trust boundary for verbatim `run:`, so it is not relaxed: `planTrust`
  (`cmd/update_plan.go`) accepts group write only when `privateGroupVerdict`
  (`cmd/plan_group.go`) can show the group has no member but the owner: Linux, `nsswitch`
  account and group sources limited to `files`/`systemd`, the group is the owner's primary
  group, no other member, no other account with it as primary group. Every lookup failure
  refuses, world write always refuses, and `vault.yaml` keeps the strict rule
  (`fileTrust`). Do not widen the list of sources or skip a lookup to make a host pass;
  on a host that is refused, `chmod g-w` is still the fix. Pinned by
  `TestPrivateGroupVerdict`, `TestPlanFileGroupWritable*`, `TestPlanFileWorldWritableNeverAsksAboutTheGroup`,
  `TestVaultConfigStaysStrictAboutGroupWrite`.
- **The interactive step's `retry=` in `--dry-run` is the merged plan value, not what will
  happen**: the executor forces one attempt for any interactive step regardless (see the
  invariant above).
- The stamp is **not retroactive**: a host reports `unknown` until it runs an
  `install.sh` that *contains* the stamp step. Pre-merge, `fleet update <host>`
  (default target `main`) pulls a `main` whose `install.sh` has no stamp step yet,
  so status stays `unknown` — expected, not a bug. Point `update --ref` at the
  feature branch to prove the stamp before it merges.
- A stamp that exists but won't parse reports `unknown (corrupt stamp)` — deliberately
  distinct from never-installed.
- `auth-failed (host key unverified)` almost always means the alias was never accepted
  into `~/.ssh/known_hosts` — common right after `ssh-find` rewrites a `Hostname`, since
  the *new* address is an unknown host to ssh. Fix: `fleet trust <alias>` after checking
  the fingerprint. `auth-failed (host key CHANGED)` is NOT routine — it is the MITM
  warning, and the row is orange rather than red precisely so it is not mistaken for a
  dead host; `fleet trust` is the recovery, and it shows both fingerprints first.
- **A host that needs waking every run is not healthy — it is power-saving.** The `woke via
  <peer>` note exists to keep that visible instead of smoothing it away. The permanent cure
  is on the host, not in fleet: a Wi-Fi NIC with `power_save on` sleeps through the
  *broadcast* ARP requests a cold neighbour cache must send (`iw dev wlan0 get power_save`
  to check). Disable it persistently with a NetworkManager drop-in —
  `/etc/NetworkManager/conf.d/wifi-powersave-off.conf` containing `[connection]` /
  `wifi.powersave = 2`. Fleet deliberately does **not** apply this for you; see the
  non-mutation invariant. But it now **detects the mirror-image case** — when THIS
  workstation's own Wi-Fi is asleep (`cmd/powersave.go`: `radioProbe.powerSaveOn` walks
  `/sys/class/net/*`, skips anything not wireless or not `operstate` up, and asks
  `iw dev <i> get power_save` under a 2 s timeout; `findIW` falls back to `/usr/sbin/iw` and
  `/sbin/iw` because sbin is off a normal user's PATH on Pi OS/Debian), a cold peer's
  broadcast ARP to US is dropped, so a live host reads as `unreachable` from here. The probe
  runs at most once per process (`localPowerSaveIface`, a `sync.OnceValue`) and only when an
  unreachable host gives the note somewhere to go. Status appends the one-line cause and
  cure to the unreachable hint, and the TUI's unreachable row tip names it too. Best-effort
  and silent off Linux, without iw, or on any unexpected answer. Pinned by
  `TestParsePowerSave`, `TestFindIWFallsBackToTheSbinDirs`,
  `TestRadioProbeReportsOnlyAnUpWirelessNICWithPowerSaveOn`,
  `TestPowerSaveProbeRunsOnlyForAnUnreachableHost`, and
  `TestUnreachableTipNamesTheLocalPowerSaveCause`.
- **`BRANCH` shows the LIVE checkout, not the stamp.** `feature/x≠main` means "checked
  out feature/x, last installed from main" — usually the explanation for an
  `ahead/divergent` row. `detached` is a detached HEAD; `-` means no clone (or a host too
  old to answer the two-part probe). Branch is in the search haystack, so `/feature` → `a`
  → `u` targets every feature-branch host.
- **`BRANCH` shows the LIVE checkout, not the stamp.** `feature/x≠main` means "checked out
  feature/x, last installed from main" — usually the explanation for an `ahead/divergent`
  row. `detached` is a detached HEAD; `-` means no clone, no git, or a host too old to
  answer the two-part probe. Branch is in the search haystack, so `/feature` → `a` → `u`
  targets every feature-branch host in three keystrokes.
- **`local-prime` is a no-op under WSL2 NAT and that is expected.** The workstation's
  `eth0` is a private `172.x` link with no layer-2 presence on the fleet subnet, so the
  rung reports `skipped: workstation is not on the target's subnet`. It earns its place
  when fleet runs *on* a fleet member, which is genuinely on the LAN.
- `build.sh` injects `cmd.Version`/`Commit`/`Dirty`/`BuildDate`/`Repo` by exact symbol path.
  Keep them exported, or the ldflags silently no-op and every binary reports `dev`. `Repo`
  gets the origin remote VERBATIM — normalising its spelling is `commitURL`'s job (unit-tested
  Go), not `sed`'s — and a checkout with no origin keeps the compiled-in default.
- The coverage floor lives in `scripts/test.sh` `coverage_min()`; a module missing from that
  map is silently exempt.

## Build & test

```bash
bash sdk/fleet/build.sh          # -> ~/opt/bin/fleet
cd sdk/fleet && go test ./... -cover
./scripts/test.sh                # repo-wide; enforces the fleet coverage floor
```
