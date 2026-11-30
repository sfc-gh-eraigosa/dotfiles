#!/usr/bin/env bash
# Test driver for opt/scripts/system/sync-skills.sh
#
# sync-skills.sh has no --dry-run flag, so we isolate side effects by
# pointing HOME at a tempdir for the duration of the run. The script
# only writes under "$HOME/.gemini/config/skills" and "$HOME/.claude/skills",
# so swapping HOME is a clean sandbox.
#
# Run: bash opt/scripts/system/sync-skills_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../../.." && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

SCRIPT="${SELF_DIR}/sync-skills.sh"

# === 1. Syntax check ===
assert_exit_code 0 "sync-skills.sh parses with bash -n" \
    bash -n "$SCRIPT"

# === 2. --help exits cleanly without touching HOME ===
assert_exit_code 0 "sync-skills.sh --help exits 0" \
    bash "$SCRIPT" --help

# === 3. Run inside a sandboxed HOME ===
TMP_HOME="$(mktemp -d)"
trap 'rm -rf "$TMP_HOME"' EXIT

# Run the script with sandboxed HOME. Suppress output, but capture exit.
if HOME="$TMP_HOME" bash "$SCRIPT" >/dev/null 2>&1; then
    echo "PASS: sync-skills.sh runs cleanly with sandboxed HOME"
    PASS=$((PASS + 1))
else
    echo "FAIL: sync-skills.sh failed under sandboxed HOME"
    FAIL=$((FAIL + 1))
fi

# === 4. Sandbox isolation — outputs land under TMP_HOME, not real ~ ===
assert_file_exists "${TMP_HOME}/.claude/skills" \
    "skills directory created under sandboxed HOME (.claude)"
assert_file_exists "${TMP_HOME}/.gemini/config/skills" \
    "skills directory created under sandboxed HOME (.gemini/config)"

# === 5. Skills are SYMLINKS, not copies ===
# Pick the first symlinked entry under .claude/skills and verify it's a
# symlink pointing back to the repo (not a copy of the directory).
FIRST_LINK=$(find "${TMP_HOME}/.claude/skills" -maxdepth 1 -type l | head -1)
if [ -n "$FIRST_LINK" ] && [ -L "$FIRST_LINK" ]; then
    echo "PASS: at least one skill is a symlink (not a copy): $(basename "$FIRST_LINK")"
    PASS=$((PASS + 1))
    LINK_TARGET=$(readlink "$FIRST_LINK")
    case "$LINK_TARGET" in
        "$REPO_ROOT"/*)
            echo "PASS: skill symlink points back into the dotfiles repo"
            PASS=$((PASS + 1))
            ;;
        *)
            echo "FAIL: skill symlink points outside the repo: $LINK_TARGET"
            FAIL=$((FAIL + 1))
            ;;
    esac
else
    echo "FAIL: no skill symlinks found in ${TMP_HOME}/.claude/skills"
    FAIL=$((FAIL + 1))
fi

# === 6. Real ~/.claude was NOT touched ===
# If the sandbox leaked, the real user's HOME would have new symlinks at
# the same timestamps. We only verify the test's HOME swap mechanism by
# asserting the script's destination references go through "$HOME".
assert_grep "sync-skills.sh uses \$HOME (not hardcoded /home/wenlock)" \
    'SKILLS_DESTS=\("\$\{HOME\}/\.gemini/config/skills"[[:space:]]+"\$\{HOME\}/\.claude/skills"' \
    "$SCRIPT"

# === 7. Grok Build destination: OPT-IN (gff install.ai.grok, default OFF) ===
assert_eq "$([ -e "${TMP_HOME}/.grok" ] && echo present || echo absent)" "absent" \
    "default (flag unset): no ~/.grok/skills — grok is opt-in"
assert_file_exists "${TMP_HOME}/.claude/skills" "default: the other assistants are still synced"

TMP_HOME2="$(mktemp -d)"
GFF_INSTALL_AI_GROK=true HOME="$TMP_HOME2" bash "$SCRIPT" >"$TMP_HOME2/run.log" 2>&1
assert_file_exists "${TMP_HOME2}/.grok/skills" "install.ai.grok=true: ~/.grok/skills created"
GROK_LINK=$(find "${TMP_HOME2}/.grok/skills" -maxdepth 1 -type l | head -1)
case "$(readlink "$GROK_LINK" 2>/dev/null)" in
    "$REPO_ROOT"/*)
        echo "PASS: a ~/.grok/skills entry is a symlink into the repo"; PASS=$((PASS + 1)) ;;
    *)
        echo "FAIL: no repo-pointing symlink in ${TMP_HOME2}/.grok/skills"; FAIL=$((FAIL + 1)) ;;
esac
assert_eq "$(find "${TMP_HOME2}/.grok/skills" -maxdepth 1 -type l | wc -l | tr -d ' ')" \
    "$(find "${TMP_HOME2}/.claude/skills" -maxdepth 1 -type l | wc -l | tr -d ' ')" \
    "install.ai.grok=true: grok and claude receive the same set of skills"
rm -rf "$TMP_HOME2"

TMP_HOME3="$(mktemp -d)"
GFF_INSTALL_AI_GROK=false HOME="$TMP_HOME3" bash "$SCRIPT" >/dev/null 2>&1
assert_eq "$([ -e "${TMP_HOME3}/.grok" ] && echo present || echo absent)" "absent" "install.ai.grok=false: no ~/.grok"
rm -rf "$TMP_HOME3"
TMP_HOME4="$(mktemp -d)"
GFF_INSTALL_AI_GROK=yes HOME="$TMP_HOME4" bash "$SCRIPT" >/dev/null 2>&1
assert_eq "$([ -e "${TMP_HOME4}/.grok" ] && echo present || echo absent)" "absent" "only the exact value 'true' enables it (fail-closed)"
rm -rf "$TMP_HOME4"

_test_report
