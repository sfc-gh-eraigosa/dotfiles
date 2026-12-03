#!/bin/bash
# Test driver for ai/grok/scripts/sanity_check.sh: provision a sandbox HOME with
# the real provisioner + sync-skills and a stub grok, then break one thing at a time.
# Run: bash ai/grok/scripts/sanity_check_test.sh
set -u
SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../../_test_helpers.sh
. "${SELF_DIR}/../../_test_helpers.sh"
BASE="$(cd "$SELF_DIR/../../.." && pwd)"
SANITY="$SELF_DIR/sanity_check.sh"
command -v yq >/dev/null 2>&1 && command -v jq >/dev/null 2>&1 || { echo "SKIP: yq/jq missing"; exit 0; }
# Keep yq/jq reachable but hide any real grok: a minimal PATH plus their own dirs.
TOOLDIRS="$(dirname "$(command -v yq)"):$(dirname "$(command -v jq)")"

mk() {
    H="$(mktemp -d)"; export HOME="$H"; unset XDG_CONFIG_HOME GROK_HOME
    mkdir -p "$H/.grok/bin"
    printf '#!/bin/sh\necho "grok 1.0.92 (stub)"\n' > "$H/.grok/bin/grok"; chmod +x "$H/.grok/bin/grok"
    printf '[cli]\ninstaller = "internal"\n' > "$H/.grok/config.toml"
    bash "$BASE/opt/scripts/system/sync-skills.sh" >/dev/null 2>&1
    bash "$BASE/opt/scripts/system/install_grok_skills.sh" >/dev/null 2>&1
    export PATH="$TOOLDIRS:/usr/bin:/bin"
}
# The cases below force both flags on so a host export of false cannot leak.
# The last case unsets them: default-on means a missing binary fails.
export GFF_INSTALL_TOOLS_GROK=true GFF_INSTALL_AI_GROK=true
run() { bash "$SANITY" >"$H/out.log" 2>&1; }

mk; run; rc=$?
assert_eq "$rc" "0" "a fully provisioned host passes"
assert_in_subshell "…and says so" "grep -q 'Grok Sanity Check complete' '$H/out.log'"
rm -rf "$H"

mk; : > "$H/.grok/bin/grok"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "an empty grok binary fails"
assert_in_subshell "…naming the truncated install" "grep -q 'empty file' '$H/out.log'"
rm -rf "$H"

mk; rm "$H/.grok/hooks/guards.json"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "missing guards.json fails"
rm -rf "$H"

mk; yq -p toml -o toml -i '.compat.claude.hooks = true' "$H/.grok/config.toml"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "compat.claude.hooks=true fails (guards would run twice)"
rm -rf "$H"

mk; printf '#!/bin/sh\ncat >/dev/null; echo "{\\"decision\\":\\"allow\\"}"\n' > "$H/.grok/hooks/grok_adapter.sh"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "an adapter that allows a destructive command fails"
assert_in_subshell "…and says it did not deny" "grep -q 'did not deny' '$H/out.log'"
rm -rf "$H"

mk; yq -p toml -o toml -i 'del(.permission)' "$H/.grok/config.toml"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "no permission deny rules fails"
rm -rf "$H"

mk; rm -f "$H/.grok/commands/gss.md"; run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "a missing slash command fails"
rm -rf "$H"

mk; GFF_AI_GROK_HOOKS=false bash "$BASE/opt/scripts/system/install_grok_skills.sh" >/dev/null 2>&1
GFF_AI_GROK_HOOKS=false run; rc=$?
assert_eq "$rc" "0" "hooks flag off: the hooks check is skipped, the rest still passes"
assert_in_subshell "…with a SKIP line" "grep -q 'SKIP: ai.grok.hooks=false' '$H/out.log'"
rm -rf "$H"

mk; rm -rf "$H/.grok/bin" "$H/.grok/hooks" "$H/.grok/commands" "$H/.grok/skills" "$H/.grok/statusline.sh" "$H/.config"
GFF_INSTALL_TOOLS_GROK=false GFF_INSTALL_AI_GROK=false run; rc=$?
assert_eq "$rc" "0" "both flags off: nothing is checked, nothing fails"
assert_in_subshell "…and says what it skipped" "grep -q 'SKIP: install.tools.grok=false' '$H/out.log' && grep -q 'SKIP: install.ai.grok=false' '$H/out.log'"
rm -rf "$H"

mk; rm -rf "$H/.grok/bin"
GFF_INSTALL_TOOLS_GROK=false run; rc=$?
assert_eq "$rc" "0" "binary flag off: a missing binary is skipped, configuration still verified"
rm -rf "$H"

mk; rm -rf "$H/.grok/hooks"
GFF_INSTALL_TOOLS_GROK=false GFF_INSTALL_AI_GROK=true run; rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "binary flag off does not excuse missing configuration"
rm -rf "$H"

# default: the flags are unset (grok is on) => the check runs, and nothing installed fails
mk; rm -rf "$H/.grok" "$H/.config"
( unset GFF_INSTALL_TOOLS_GROK GFF_INSTALL_AI_GROK; run ); rc=$?
assert_eq "$([ "$rc" -ne 0 ] && echo fail)" "fail" "flags unset (default on): a missing binary fails"
assert_in_subshell "…naming the missing CLI" "grep -q 'FAIL: grok CLI not found' '$H/out.log'"
rm -rf "$H"

_test_report
