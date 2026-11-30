#!/usr/bin/env bash
# Test driver for install.sh — source-level guards only.
#
# install.sh mutates the host (apt installs, chsh, ~/.* symlinks). We
# deliberately do NOT execute it from this driver. Instead we:
#   1. syntax-check with bash -n
#   2. grep for forbidden patterns CLAUDE.md calls out
#   3. assert structural shape of an idempotent installer
#
# Run: bash install_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=ai/_test_helpers.sh
. "${SELF_DIR}/ai/_test_helpers.sh"

INSTALL="${SELF_DIR}/install.sh"

# === 1. Syntax check ===
assert_exit_code 0 "install.sh parses with bash -n" bash -n "$INSTALL"

# === 2. Source-level guards (per CLAUDE.md) ===
# Never `git add -A` / `git add .` inside the installer.
assert_grep_negative "no 'git add -A' in install.sh" \
    'git[[:space:]]+add[[:space:]]+-A([[:space:]]|$)' "$INSTALL"
assert_grep_negative "no 'git add .' in install.sh" \
    'git[[:space:]]+add[[:space:]]+\.([[:space:]]|$)' "$INSTALL"

# No hardcoded home paths. CLAUDE.md mandates $HOME / ~ / $DOTFILES_DIR.
assert_grep_negative "no hardcoded /home/wenlock in install.sh" \
    '/home/wenlock' "$INSTALL"
assert_grep_negative "no hardcoded /Users/eraigosa in install.sh" \
    '/Users/eraigosa' "$INSTALL"

# Every top-level `cd` must use $BASE_DIR or $HOME (interpolated or as
# the variable itself). Subshell `(cd /tmp/zsh ...)` is fine for build
# dirs we created ourselves earlier in the same script, so the check is
# scoped to NON-/tmp absolute cd targets.
# Pattern: a literal `cd /` that isn't $HOME / $BASE_DIR / /tmp.
# We allow `cd "${HOME}/..."`, `cd "${BASE_DIR}/..."`, `cd /tmp/...`.
BAD_CD=$(grep -nE '(^|[[:space:](])cd[[:space:]]+/' "$INSTALL" \
    | grep -vE 'cd[[:space:]]+/tmp' \
    | grep -vE 'cd[[:space:]]+"?\$\{?(HOME|BASE_DIR)' \
    | grep -vE '"\$\{?HOME' \
    || true)
assert_eq "$BAD_CD" "" "every absolute cd uses \$HOME / \$BASE_DIR / /tmp"

# BASE_DIR is exported (so child scripts can reuse it). Accept both the
# combined `export BASE_DIR=...` and the SC2155-safe split form
# (`BASE_DIR=...` then `export BASE_DIR` on its own line).
assert_grep "BASE_DIR is exported" \
    '^export[[:space:]]+BASE_DIR([[:space:]]|=|$)' "$INSTALL"

# === 3. Idempotency shape ===
# An installer that re-runs cleanly must guard symlink creation: the
# canonical pattern checks `-L` AND that the link resolves to this checkout
# before recreating. install.sh compares `cd -P` physical paths
# (_opt_current vs _opt_target), not `readlink`, so a link spelled through
# another symlinked path (~/git -> elsewhere) still counts as correct.
assert_grep "symlink idempotency guard present" \
    '\[[[:space:]]+-L[[:space:]]+"\$\{HOME\}/opt"[[:space:]]+\][[:space:]]+&&.*"\$\{_opt_current\}"[[:space:]]+=[[:space:]]+"\$\{_opt_target\}"' \
    "$INSTALL"

# `ln -sf` should be used (overwrite-safe), never `ln -s` alone (which
# fails on re-run when the link already exists). One miss here means a
# second `install.sh` run errors out instead of being idempotent.
NAKED_LN_S=$(grep -nE '(^|[[:space:]])ln[[:space:]]+-s[[:space:]]+[^f]' "$INSTALL" || true)
assert_eq "$NAKED_LN_S" "" "no naked 'ln -s' (need -sf for idempotency)"

# Existing-file backup pattern: when ~/.claude settings.json exists as a
# real file, the installer backs it up before applying the forced-field
# merge, so re-running is safe on a machine with pre-existing config.
# Settings provisioning lives in the per-tool skill installers (install.sh
# delegates to them), so assert the guard there. Antigravity needs no such
# guard: agy owns its settings file and we only render hooks.json (wholly
# repo-owned) — but its aliases link must keep the backup pattern.
CLAUDE_SKILLS="${SELF_DIR}/opt/scripts/system/install_claude_skills.sh"
ANTIGRAVITY_SKILLS="${SELF_DIR}/opt/scripts/system/install_antigravity_skills.sh"
assert_grep "claude settings backup-on-conflict guard present" \
    'settings\.json\.bak' "$CLAUDE_SKILLS"
assert_grep "antigravity aliases backup-on-conflict guard present" \
    'aliases\.sh\.bak' "$ANTIGRAVITY_SKILLS"

# === Install stamp (fleet F1) must be invoked, and be the last action ===
assert_grep "install.sh invokes the install stamp" \
    'opt/scripts/system/install-stamp\.sh' "$INSTALL"
# The stamp must be the final executable block: anything after it could fail
# AFTER a success marker was written.
STAMP_LINE="$(grep -n 'install-stamp\.sh' "$INSTALL" | tail -1 | cut -d: -f1)"
TAIL_CODE="$(tail -n "+$((STAMP_LINE + 1))" "$INSTALL" | sed 's/#.*//' | tr -d '[:space:]')"
assert_eq "$TAIL_CODE" "fi" \
    "nothing runs after the stamp (only its closing 'fi')"

# === Self-sufficient PATH (fleet update regression) ===
# install.sh WRITES into ~/opt/bin (yq, sops, kubectl, every sdk/ binary) and
# ~/.local/bin (pipx CLIs) and then immediately CONSUMES those tools. Those dirs
# are put on PATH only by ~/.profile — a LOGIN-shell file. `fleet update <host>`
# runs install.sh over `ssh -t host "... ./install.sh"`, a NON-login shell, so a
# real run produced "yq not resolvable after install", "sync-plugins: 'yq' not
# found" and "install_ai_teams: yq is required" on a host where yq had just been
# installed correctly. install.sh must therefore fix its own PATH.
#
# The block is EXECUTED here, extracted verbatim from the shipped install.sh
# rather than re-implemented, so deleting or breaking it fails these cases.
PATH_BLOCK="$(awk '/^# --- Self-sufficient PATH/{f=1} f{print} f&&/^export PATH$/{exit}' "$INSTALL")"
assert_grep "install.sh carries the self-sufficient PATH block" \
    '^# --- Self-sufficient PATH' "$INSTALL"

# run_path_block <initial PATH> -> resulting PATH, with HOME pinned to a fixture.
# Resolve bash up front: the fixture PATHs need not contain its dir (macOS
# keeps it in /bin, which '/fixture/home/opt/bin:/usr/bin' lacks).
BASH_BIN="$(command -v bash)"
# INSTALL_BREW_DIRS defaults to a dir with no brew, so the host's real
# Homebrew never leaks into the expected PATHs; pass $2 to offer one.
run_path_block() {
    env HOME=/fixture/home PATH="$1" INSTALL_BREW_DIRS="${2:-/nonexistent}" \
        "$BASH_BIN" -c "$PATH_BLOCK"'; printf %s "$PATH"'
}

assert_eq "$(run_path_block '/usr/local/bin:/usr/bin:/bin')" \
    "/fixture/home/opt/bin:/fixture/home/.local/bin:/usr/local/bin:/usr/bin:/bin" \
    "non-login PATH gains ~/opt/bin and ~/.local/bin"

# ~/opt/bin must WIN over ~/.local/bin, exactly as in a login shell (.profile
# prepends ~/opt/bin last). The reverse order let an upstream installer's stale
# copy in ~/.local/bin (herdr 0.8.2 on spark) shadow the managed ~/opt/bin one
# for the whole install, and install_herdr reported the shadow every run.
PROFILE_OPT_LAST="$(grep -n 'PATH=.*opt/bin' "${SELF_DIR}/opt/profiles/.profile" | tail -1 | cut -d: -f1)"
PROFILE_LOCAL_LAST="$(grep -n 'PATH=.*\.local/bin' "${SELF_DIR}/opt/profiles/.profile" | tail -1 | cut -d: -f1)"
assert_eq "$([ "$PROFILE_OPT_LAST" -gt "$PROFILE_LOCAL_LAST" ] && echo opt-first || echo local-first)" \
    "opt-first" ".profile resolves ~/opt/bin ahead of ~/.local/bin (the order install.sh mirrors)"

# Repeated fleet runs must not accumulate duplicate entries.
CONFIGURED_PATH="/fixture/home/opt/bin:/fixture/home/.local/bin:/usr/bin:/bin"
assert_eq "$(run_path_block "$CONFIGURED_PATH")" "$CONFIGURED_PATH" \
    "already-configured PATH is unchanged (no duplicates)"

assert_eq "$(run_path_block '/fixture/home/opt/bin:/usr/bin')" \
    "/fixture/home/.local/bin:/fixture/home/opt/bin:/usr/bin" \
    "only the missing dir is prepended (an existing entry is never moved)"

# A neighbouring dir that merely shares a prefix must not read as "present".
assert_eq "$(run_path_block '/fixture/home/opt/bin-extra:/usr/bin')" \
    "/fixture/home/opt/bin:/fixture/home/.local/bin:/fixture/home/opt/bin-extra:/usr/bin" \
    "substring match does not count as present"

# Homebrew's bin joins a non-login PATH (fleet's ssh session) at the END, so it
# only fills gaps and never shadows ~/opt/bin, even one already on PATH; and only
# a dir that actually holds `brew` counts.
BREW_FIX="$(mktemp -d)"
trap 'rm -rf "$BREW_FIX"' EXIT
mkdir -p "$BREW_FIX/bin" && : > "$BREW_FIX/bin/brew" && chmod +x "$BREW_FIX/bin/brew"
assert_eq "$(run_path_block '/usr/bin:/bin' "/nonexistent/bin $BREW_FIX/bin")" \
    "/fixture/home/opt/bin:/fixture/home/.local/bin:/usr/bin:/bin:$BREW_FIX/bin" \
    "brew dir is appended, behind ~/opt/bin, ~/.local/bin and the system dirs"
assert_eq "$(run_path_block '/fixture/home/opt/bin:/usr/bin' "$BREW_FIX/bin")" \
    "/fixture/home/.local/bin:/fixture/home/opt/bin:/usr/bin:$BREW_FIX/bin" \
    "brew dir never lands ahead of an ~/opt/bin the caller already had"
assert_eq "$(run_path_block "$BREW_FIX/bin:/usr/bin" "$BREW_FIX/bin")" \
    "/fixture/home/opt/bin:/fixture/home/.local/bin:$BREW_FIX/bin:/usr/bin" \
    "brew dir already on PATH is not duplicated"

# The block must precede the first consumer of an installed tool: the gff
# early-export probes `command -v gff`, and gff lives in ~/opt/bin.
PATH_BLOCK_LINE="$(grep -n '^# --- Self-sufficient PATH' "$INSTALL" | head -1 | cut -d: -f1)"
GFF_PROBE_LINE="$(grep -n 'command -v gff' "$INSTALL" | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$PATH_BLOCK_LINE" ] && [ -n "$GFF_PROBE_LINE" ] && \
    [ "$PATH_BLOCK_LINE" -lt "$GFF_PROBE_LINE" ] && echo before || echo after)" \
    "before" "PATH block runs before the gff early-export probe"

# goenv appends its shims to the END of PATH unless GOENV_PATH_ORDER=front, and
# `goenv init` reads that variable when it runs. install.sh never loads
# .goenv.sh (which sets it), so on a host with a system Go (/usr/bin/go on the
# Pi, from apt's golang-go) every run printed goenv's "System 'go' found …
# system 'go' will be used" warning. It must be exported before the first init.
ORDER_LINE="$(grep -n '^[[:space:]]*export GOENV_PATH_ORDER=front' "$INSTALL" | head -1 | cut -d: -f1)"
INIT_LINE="$(grep -n 'goenv init - bash' "$INSTALL" | grep -v '^[0-9]*:[[:space:]]*#' | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$ORDER_LINE" ] && [ -n "$INIT_LINE" ] && [ "$ORDER_LINE" -lt "$INIT_LINE" ] && echo before || echo missing-or-after)" \
    "before" "install.sh exports GOENV_PATH_ORDER=front before the first goenv init"

# The pinned Go is installed BEFORE the first goenv init. The init code reads
# .go-version, and while that version is missing it prints "goenv: version 'X' is
# not installed" on stderr: a fleet warning on every host after each Go bump
# (2026-11-13, go1.27.4).
PIN_INSTALL_LINE="$(grep -n 'goenv install -s "\${PINNED_GO_VERSION}"' "$INSTALL" | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$PIN_INSTALL_LINE" ] && [ -n "$INIT_LINE" ] && [ "$PIN_INSTALL_LINE" -lt "$INIT_LINE" ] && echo before || echo missing-or-after)" \
    "before" "install.sh installs the pinned Go before the first goenv init"

# One module cache for every Go version, exported before the first goenv init
# (the sdk builds follow it). goenv's GOPATH is $HOME/go/<version>, so without
# it each Go bump re-downloaded every module: ~35 "go: downloading" stderr
# lines per host on 2026-11-14, each a fleet warning.
MODCACHE_LINE="$(grep -n '^[[:space:]]*export GOMODCACHE=' "$INSTALL" | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$MODCACHE_LINE" ] && [ -n "$INIT_LINE" ] && [ "$MODCACHE_LINE" -lt "$INIT_LINE" ] && echo before || echo missing-or-after)" \
    "before" "install.sh exports a shared GOMODCACHE before the first goenv init"
MODCACHE_VAL="$(env -i HOME=/h bash -c "$(sed -n "${MODCACHE_LINE:-1}p" "$INSTALL"); printf '%s' \"\$GOMODCACHE\"")"
assert_eq "$MODCACHE_VAL" "/h/go/pkg/mod" "install.sh's GOMODCACHE is \$HOME/go/pkg/mod, the same cache the shell profile uses"

# --- Locale fallback -----------------------------------------------------------
# ssh forwards the caller's LANG/LC_*, so a fleet run can arrive with a locale
# the host never generated (the WSL host: LC_ALL=en_US.UTF-8, only C.UTF-8). The
# behaviour lives in opt/profiles/.locale.sh and is tested (bash/dash/zsh) by
# opt/profiles/.locale_test.sh; here: install.sh's block, executed as shipped,
# really falls back, and does so before install.sh starts using tools.
set +e  # assert_exit_code above leaves errexit on; grep -c 0 would kill the driver
LOCALE_BLOCK="$(awk '/^# --- Locale fallback/{f=1} f{print} f&&/^# --- end locale fallback/{exit}' "$INSTALL")"
assert_grep "install.sh carries the locale fallback block" '^# --- Locale fallback' "$INSTALL"
LSTUB="$(mktemp -d "${TMPDIR:-/tmp}/install_locale_test.XXXXXX")"
cat > "${LSTUB}/locale" <<'STUB'
#!/bin/sh
ok() { case "$1" in "" | C | POSIX | C.UTF-8 | C.utf8) return 0 ;; esac; return 1; }
if [ "${1:-}" = "-a" ]; then printf 'C\nC.utf8\nPOSIX\n'; exit 0; fi
ok "${LC_ALL:-}" || echo "locale: Cannot set LC_ALL to default locale: No such file or directory" >&2
ok "${LANG:-}" || echo "locale: Cannot set LC_CTYPE to default locale: No such file or directory" >&2
echo "LANG=${LANG:-}"
STUB
chmod +x "${LSTUB}/locale"
# --norc/--noprofile and a closed stdin: bash reads ~/.bashrc when it thinks
# stdin is a network connection, which would pollute the captured output.
out="$(env -i PATH="${LSTUB}:/usr/bin:/bin" BASE_DIR="${SELF_DIR}" LANG=C.UTF-8 LC_ALL=en_US.UTF-8 \
    bash --norc --noprofile -c "${LOCALE_BLOCK}"$'\n''printf "LANG=%s LC_ALL=%s\n" "${LANG:-}" "${LC_ALL:-}"' </dev/null 2>&1)"
assert_eq "$(printf '%s\n' "$out" | tail -1)" "LANG=C.UTF-8 LC_ALL=" "install.sh's block drops the unavailable forwarded LC_ALL"
assert_eq "$(printf '%s\n' "$out" | grep -c 'dropped LC_ALL=en_US.UTF-8')" "1" "and says once what it dropped"
rm -rf "${LSTUB}"
LOCALE_LINE="$(grep -n '^# --- Locale fallback' "$INSTALL" | head -1 | cut -d: -f1)"
FIRST_CHILD_LINE="$(grep -n '^\. "\${BASE_DIR}/opt/lib/gff.sh"' "$INSTALL" | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$LOCALE_LINE" ] && [ -n "$FIRST_CHILD_LINE" ] && [ "$LOCALE_LINE" -lt "$FIRST_CHILD_LINE" ] && echo before || echo after)" \
    "before" "the locale fallback runs before install.sh starts using tools"

# === 8. Directly-executed helper scripts must carry the exec bit ===
# install.sh invokes some helpers in command position ("${BASE_DIR}/foo.sh")
# rather than via `bash foo.sh`. A 100644 mode on any of those turns into a
# runtime "Permission denied" that the `|| echo WARNING` guards swallow, so the
# component silently never installs (this bit herdr: install_herdr.sh shipped
# non-executable and every install printed "Permission denied ... continuing").
# Sourced (`. path`) and `bash path` call sites are exempt by construction:
# the pattern only matches a quoted path at the start of a command.
DIRECT_SCRIPTS="$(grep -oE '^[[:space:]]*"\$\{BASE_DIR\}/[^"]+\.sh"' "$INSTALL" \
    | sed -e 's#^[[:space:]]*"\${BASE_DIR}/##' -e 's#"$##' | sort -u)"
assert_eq "$([ -n "$DIRECT_SCRIPTS" ] && echo found || echo none)" "found" \
    "install.sh has directly-invoked helper scripts to check"

NON_EXEC=""
for rel in $DIRECT_SCRIPTS; do
    [ -f "${SELF_DIR}/${rel}" ] || continue
    [ -x "${SELF_DIR}/${rel}" ] || NON_EXEC="${NON_EXEC}${rel} "
done
assert_eq "${NON_EXEC% }" "" \
    "every directly-invoked helper in install.sh is executable"

# === 3. Grok Build wiring ===
# Two flags, like herdr: install.tools.grok = the binary (a downloaded CLI -> the
# cached DEPS layer), install.ai.grok = configuration (repo content -> CONFIG layer).
assert_grep "grok installer is invoked" 'opt/scripts/system/grok_install\.sh' "$INSTALL"
assert_grep "grok config provisioner is invoked" 'opt/scripts/system/install_grok_skills\.sh' "$INSTALL"
# OPT-IN (default off): fail-closed gff_opt_in, never the fail-open gff_on.
assert_eq "$(grep -c 'gff_opt_in install\.tools\.grok' "$INSTALL")" "1" "install.tools.grok gates the binary install (opt-in)"
assert_eq "$(grep -c 'gff_opt_in install\.ai\.grok' "$INSTALL")" "1" "install.ai.grok gates the configuration (opt-in)"
assert_grep_negative "no fail-open gff_on gate on the grok flags (they default off)" 'gff_on install\.(tools|ai)\.grok' "$INSTALL"
assert_grep "install.tools.grok prints an opt-in skip message" 'SKIP \(gff: install\.tools\.grok is opt-in and not enabled' "$INSTALL"
assert_grep "install.ai.grok prints an opt-in skip message" 'SKIP \(gff: install\.ai\.grok is opt-in and not enabled' "$INSTALL"
assert_grep "binary key is in the deps-phase list (downloaded CLI)" '^_IP_DEPS_FLAGS=.*INSTALL_TOOLS_GROK' "$INSTALL"
assert_grep_negative "binary key is not also in the config-phase list (a key in both runs twice)" '^_IP_CONFIG_FLAGS=.*INSTALL_TOOLS_GROK' "$INSTALL"
assert_grep "config key is in the config-phase list (repo content)" '^_IP_CONFIG_FLAGS=.*INSTALL_AI_GROK' "$INSTALL"
assert_grep_negative "config key is not also in the deps-phase list" '^_IP_DEPS_FLAGS=.*INSTALL_AI_GROK' "$INSTALL"
assert_grep "a failed grok install never aborts the bootstrap" 'grok_install\.sh" \|\| echo "WARNING' "$INSTALL"
assert_grep "a failed grok config never aborts the bootstrap" 'install_grok_skills\.sh" \|\| echo "WARNING' "$INSTALL"
assert_grep_negative "install.sh never pipes xAI's installer into a shell" 'x\.ai/cli/install\.sh[^"]*\|' "$INSTALL"
# the forced-config merge needs yq: the provisioner must come after install.tools.yq
YQ_LINE="$(grep -n 'gff_on install\.tools\.yq' "$INSTALL" | head -1 | cut -d: -f1)"
CFG_LINE="$(grep -n 'install_grok_skills\.sh" ||' "$INSTALL" | head -1 | cut -d: -f1)"
BIN_LINE="$(grep -n 'grok_install\.sh" ||' "$INSTALL" | head -1 | cut -d: -f1)"
assert_eq "$([ -n "$YQ_LINE" ] && [ -n "$CFG_LINE" ] && [ "$YQ_LINE" -lt "$CFG_LINE" ] && echo after || echo before)" "after" \
    "grok config provisioning runs after yq is installed"
assert_eq "$([ -n "$BIN_LINE" ] && [ -n "$CFG_LINE" ] && [ "$BIN_LINE" -lt "$CFG_LINE" ] && echo after || echo before)" "after" \
    "grok config provisioning runs after the grok binary install"
# every flag the grok code reads exists in features.yaml: the three install-level
# flags are OPT-IN (default off); the ai.grok.* sub-flags default on within them
FEATS="${SELF_DIR}/.github/gff/features.yaml"
for key in install.tools.grok install.ai.grok install.windows.grok; do
    assert_eq "$(grep -A4 "path: ${key}\$" "$FEATS" | grep -c 'boolDefault: false')" "1" "flag ${key} exists and defaults OFF (opt-in)"
done
for key in ai.grok.hooks ai.grok.plugins ai.grok.statusline; do
    assert_eq "$(grep -A4 "path: ${key}\$" "$FEATS" | grep -c 'boolDefault: true')" "1" "sub-flag ${key} exists and defaults on (inside install.ai.grok)"
done

_test_report
