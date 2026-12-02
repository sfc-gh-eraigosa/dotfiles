#!/bin/bash
# Test driver for opt/scripts/system/install_grok_skills.sh
# Runs the provisioner against a sandboxed $HOME and asserts what lands there.
# Run: bash opt/scripts/system/install_grok_skills_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${SELF_DIR}/../../../ai/_test_helpers.sh"
SCRIPT="${SELF_DIR}/install_grok_skills.sh"
BASE_DIR_MARK="$(cd "${SELF_DIR}/../../.." && pwd)"

if ! command -v yq >/dev/null 2>&1 || ! command -v jq >/dev/null 2>&1; then
    echo "SKIP: yq/jq not installed — install_grok_skills tests skipped"
    exit 0
fi

# sandbox: a fresh HOME that already holds what xAI's installer writes.
mk() {
    H="$(mktemp -d)"; export HOME="$H"; unset GROK_HOME XDG_CONFIG_HOME
    mkdir -p "$H/.grok"
    printf '[cli]\ninstaller = "internal"\n' > "$H/.grok/config.toml"
}
run() { bash "$SCRIPT" >"$H/run.log" 2>&1; }
tget() { yq -p toml -o json "$1" "$H/.grok/config.toml" | jq -c '.'; }
tj() { yq -p toml -o json '.' "$H/.grok/config.toml" | jq -c "$1"; }
cleanup() { [ -n "${H:-}" ] && rm -rf "$H"; }

# === fresh host: everything lands ===
mk; run; rc=$?
assert_eq "$rc" "0" "provisioner exits 0"
assert_eq "$(tget '.cli.installer')" '"internal"' "xAI installer's [cli] key preserved"
assert_eq "$(tget '.compat.claude.hooks')" 'false' "claude-hook compat switched off"
assert_eq "$(tget '.ui.status_line.command')" '"~/.grok/statusline.sh"' "status_line command set"
assert_eq "$(tget '.keys.vim')" '"all"' "fresh host: vim keys seeded"
assert_eq "$(tget '.ui.show_timeline')" 'true' "fresh host: timeline seeded"
assert_eq "$(tget '.ui.screen_mode')" '"fullscreen"' "fresh host: fullscreen seeded"
assert_eq "$(tget '.ui.follow_up_behavior')" '"steer"' "fresh host: steer follow-ups seeded"
assert_eq "$(tget '.ui.auto_dark_theme')" '"groknight"' "fresh host: dark theme seeded"
assert_eq "$(tget '.ui.permission_mode')" '"auto"' "fresh host: permission mode seeded"
assert_eq "$(tget '.ui.compact_mode')" 'false' "fresh host: compact mode seeded"
assert_eq "$(tget '.models.default')" '"grok-4.7-build-fast"' "fresh host: default model seeded"
assert_eq "$(tj '.permission.deny | length > 5')" 'true' "forced deny rules merged"
assert_eq "$(tj '.permission.ask | index("Bash(sudo *)") != null')" 'true' "forced ask rules merged"
assert_file_exists "$H/.grok/hooks/grok_adapter.sh" "adapter copied"
assert_file_exists "$H/.grok/hooks/safety_guard.sh" "safety_guard copied"
assert_file_exists "$H/.grok/hooks/privacy_guard.sh" "privacy_guard copied"
assert_file_exists "$H/.grok/hooks/strip_heredocs.awk" "strip_heredocs.awk copied beside safety_guard"
assert_eq "$([ -x "$H/.grok/hooks/grok_adapter.sh" ] && echo exec)" "exec" "adapter is executable"
assert_eq "$(find "$H/.grok/hooks" -name '*_test.sh' | grep -c .)" "0" "test drivers are not copied"
assert_eq "$([ -e "$H/.grok/hooks/antigravity_adapter.sh" ] && echo present || echo absent)" "absent" "agy adapter is not copied"
assert_in_subshell "guards.json is valid JSON" "jq -e . '$H/.grok/hooks/guards.json' >/dev/null"
assert_eq "$(grep -c '__HOME__' "$H/.grok/hooks/guards.json")" "0" "no __HOME__ placeholder left"
assert_eq "$(jq -r '.hooks.PreToolUse[0].hooks[0].command' "$H/.grok/hooks/guards.json" | cut -d' ' -f1)" "$H/.grok/hooks/grok_adapter.sh" "guards.json points at the copied adapter by its HOME path"
assert_eq "$(jq -r '.hooks.PreToolUse[0].hooks[0].failClosed' "$H/.grok/hooks/guards.json")" "true" "hook fails closed"
assert_file_exists "$H/.grok/commands/sync.md" "slash command copied"
assert_file_exists "$H/.grok/statusline.sh" "gsl shim copied"
assert_eq "$([ -x "$H/.grok/statusline.sh" ] && echo exec)" "exec" "shim executable"
assert_grep "shim tells gsl the host is grok" 'export GSL_TOOL=grok' "$H/.grok/statusline.sh"
# the shim really exports it to gsl, and still falls back with no gsl binary
mkdir -p "$H/opt/bin"; printf '#!/bin/sh\necho "tool=$GSL_TOOL"\n' > "$H/opt/bin/gsl"; chmod +x "$H/opt/bin/gsl"
assert_eq "$(echo '{}' | bash "$H/.grok/statusline.sh")" "tool=grok" "shim runs gsl render with GSL_TOOL=grok"
rm -f "$H/opt/bin/gsl"
assert_eq "$(echo '{}' | bash "$H/.grok/statusline.sh" | grep -c .)" "1" "no gsl binary: shim still prints one fallback line"
assert_eq "$(find "$H" -type l | grep -c .)" "0" "no symlinks created"
assert_eq "$(grep -rl "$BASE_DIR_MARK" "$H/.grok" 2>/dev/null | grep -c .)" "0" "no repo-internal path leaked into ~/.grok"
cleanup

# === idempotence: a second run changes nothing ===
mk; run; ( cd "$H" && find .grok -type f ! -name run.log | sort | xargs cksum ) > "$H/snap1"
run;   ( cd "$H" && find .grok -type f ! -name run.log | sort | xargs cksum ) > "$H/snap2"
assert_eq "$(cmp -s "$H/snap1" "$H/snap2" && echo same || echo differ)" "same" "second run changes nothing"
cleanup

# === host-owned fields survive; .bak made once ===
mk
cat > "$H/.grok/config.toml" <<'C'
# my host config
[cli]
installer = "internal"

[ui]
theme = "solar"

[keys]
vim = "nav"

[models]
default = "grok-build"

[permission]
allow = ["Bash(ls)"]
C
run
assert_eq "$(tget '.ui.theme')" '"solar"' "host ui.theme preserved"
assert_eq "$(tget '.models.default')" '"grok-build"' "host models.default preserved"
assert_eq "$(tget '.keys.vim')" '"nav"' "host keys.vim is not overwritten by the seed"
assert_eq "$(tget '.ui.show_timeline')" 'true' "a preference the host never set is filled"
assert_eq "$(tj '.permission.allow | index("Bash(ls)") != null')" 'true' "host allow rule kept (unioned)"
assert_eq "$(tj '.permission.allow | index("Bash(gss push*)")')" 'null' "no forced allow: gss push/pr/sync stay prompted (their gate is a flag, not guaranteed)"
assert_eq "$(tj '.permission.allow')" '["Bash(ls)"]' "the host's allow list is exactly what the host had"
assert_file_exists "$H/.grok/config.toml.bak" ".bak created on first mutation"
assert_grep "host comment preserved" '# my host config' "$H/.grok/config.toml"
echo "sentinel" > "$H/.grok/config.toml.bak"; run
assert_eq "$(cat "$H/.grok/config.toml.bak")" "sentinel" ".bak is not churned on re-run"
cleanup

# === flag off: ai.grok.hooks undoes exactly what it wrote ===
mk; run
GFF_AI_GROK_HOOKS=false run
assert_eq "$(tget '.compat.claude.hooks // "gone"')" '"gone"' "hooks flag off: compat.claude.hooks removed"
assert_eq "$([ -e "$H/.grok/hooks/guards.json" ] && echo present || echo absent)" "absent" "hooks flag off: guards.json removed"
assert_eq "$([ -e "$H/.grok/hooks/grok_adapter.sh" ] && echo present || echo absent)" "absent" "hooks flag off: adapter removed"
assert_eq "$(tget '.ui.status_line.type')" '"command"' "hooks flag off: status line untouched"
assert_eq "$(tj '.permission.deny | length > 5')" 'true' "hooks flag off: permission rules stay"
assert_in_subshell "hooks flag off prints the skip message" "grep -q 'SKIP (gff: ai.grok.hooks=false)' '$H/run.log'"
run   # flag back on restores
assert_eq "$(tget '.compat.claude.hooks')" 'false' "flag back on: compat restored"
assert_file_exists "$H/.grok/hooks/guards.json" "flag back on: guards.json restored"
cleanup

# === flag off: ai.grok.statusline ===
mk; run
GFF_AI_GROK_STATUSLINE=false run
assert_eq "$(tget '.ui.status_line.command // "gone"')" '"gone"' "statusline flag off: command removed"
assert_eq "$([ -e "$H/.grok/statusline.sh" ] && echo present || echo absent)" "absent" "statusline flag off: shim removed"
assert_eq "$(tget '.compat.claude.hooks')" 'false' "statusline flag off: hooks wiring untouched"
cleanup

# === a host's own status line is not clobbered on flag-off ===
mk
printf '[ui.status_line]\ntype = "command"\ncommand = "/my/own.sh"\n' >> "$H/.grok/config.toml"
GFF_AI_GROK_STATUSLINE=false run
assert_eq "$(tget '.ui.status_line.command')" '"/my/own.sh"' "host's own status_line survives the flag-off unset"
cleanup

# === a pre-existing symlinked statusline shim is replaced by a real file ===
mk; ln -s /nonexistent "$H/.grok/statusline.sh"; run
assert_eq "$([ -L "$H/.grok/statusline.sh" ] && echo link || echo file)" "file" "legacy symlink replaced by a copy"
cleanup

# === no yq: warns, does not touch config, still copies files, exits 0 ===
mk; mkdir -p "$H/bin"; for t in bash cat cp mkdir chmod sed find rm ls install dirname basename cmp mktemp mv tr grep; do p=$(command -v "$t") && ln -s "$p" "$H/bin/$t"; done
PATH="$H/bin" bash "$SCRIPT" >"$H/run.log" 2>&1; rc=$?
assert_eq "$rc" "0" "no yq: still exits 0"
assert_in_subshell "no yq: warns" "grep -qi 'need jq and a mikefarah yq' '$H/run.log'"
assert_eq "$(cat "$H/.grok/config.toml")" "$(printf '[cli]\ninstaller = "internal"')" "no yq: config.toml untouched"
cleanup

# === a yq that cannot do TOML (python yq / old mikefarah): warn, but the hooks, shim and aliases STILL install ===
mk; mkdir -p "$H/bin"; for t in bash cat cp mkdir chmod sed find rm ls install dirname basename cmp mktemp mv tr grep jq awk; do p=$(command -v "$t") && ln -s "$p" "$H/bin/$t"; done
printf '#!/bin/sh\nexit 1\n' > "$H/bin/yq"; chmod +x "$H/bin/yq"
PATH="$H/bin" bash "$SCRIPT" >"$H/run.log" 2>&1; rc=$?
assert_eq "$rc" "0" "yq without TOML: exits 0"
assert_in_subshell "yq without TOML: warns" "grep -qi 'need jq and a mikefarah yq' '$H/run.log'"
assert_file_exists "$H/.grok/hooks/guards.json" "yq without TOML: guards.json still written"
assert_file_exists "$H/.grok/hooks/grok_adapter.sh" "yq without TOML: adapter still copied"
assert_file_exists "$H/.grok/statusline.sh" "yq without TOML: shim still copied"
cleanup

# === a merge that FAILS midway warns and does not skip the safety wiring ===
mk; mkdir -p "$H/bin"; for t in bash cat cp mkdir chmod sed find rm ls install dirname basename cmp mktemp mv tr grep jq awk; do p=$(command -v "$t") && ln -s "$p" "$H/bin/$t"; done
cat > "$H/bin/yq" <<'S'
#!/bin/sh
# passes the capability probe (reads stdin), fails every real merge
# the capability probe is `yq -p toml -o toml .` (5 args, stdin); every real merge passes a file
if [ "$#" -eq 5 ]; then cat >/dev/null; exit 0; fi
exit 1
S
chmod +x "$H/bin/yq"
PATH="$H/bin" bash "$SCRIPT" >"$H/run.log" 2>&1; rc=$?
assert_eq "$rc" "0" "a failing merge: exits 0"
assert_in_subshell "a failing merge: names the failed step" "grep -q \"forced-config step 'merge config.forced.toml' failed\" '$H/run.log'"
assert_file_exists "$H/.grok/hooks/guards.json" "a failing merge: guards.json still written"
cleanup

_test_report
