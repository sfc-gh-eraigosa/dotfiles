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
# Tests set GFF_* themselves; never read the host's real gff config.
export SYNC_SKILLS_GFF_EXPORT=0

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
if env -u GFF_INSTALL_AI_GROK HOME="$TMP_HOME" bash "$SCRIPT" >/dev/null 2>&1; then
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

# === 7. Grok Build destination: on by default (gff install.ai.grok) ===
assert_file_exists "${TMP_HOME}/.grok/skills" "default (flag unset): ~/.grok/skills is created"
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
assert_file_exists "${TMP_HOME4}/.grok/skills" "a value other than false still links ~/.grok/skills (fail-open)"
rm -rf "$TMP_HOME4"

# === 8. gff-gated skills: `metadata: gff: <flag>` in SKILL.md frontmatter ===
# Build a fake repo (script + gff.sh + three fixture skills) so the real
# skills are not involved; BASE_DIR is derived from the script's own location.
FAKE="$(mktemp -d)"
mkdir -p "$FAKE/opt/scripts/system" "$FAKE/opt/lib" "$FAKE/ai/skills/gated" "$FAKE/ai/skills/plain"
cp "$SCRIPT" "$FAKE/opt/scripts/system/sync-skills.sh"
cp "$REPO_ROOT/opt/lib/gff.sh" "$FAKE/opt/lib/gff.sh"
printf -- '---\nname: gated\ndescription: x\nmetadata:\n  gff: test.skill.gate\n---\nbody\n' > "$FAKE/ai/skills/gated/SKILL.md"
printf -- '---\nname: plain\ndescription: x\n---\nbody gff: test.skill.gate\n' > "$FAKE/ai/skills/plain/SKILL.md"
run_fake() { # <home> [VAR=value...]
    local h="$1"; shift
    local unset=() v
    for v in $(compgen -e | grep '^GFF_' || true); do unset+=(-u "$v"); done
    env "${unset[@]}" "$@" HOME="$h" bash "$FAKE/opt/scripts/system/sync-skills.sh" 2>&1
}
linked() { [ -L "$1/.claude/skills/$2" ] && [ -L "$1/.gemini/config/skills/$2" ] && [ -L "$1/.grok/skills/$2" ] && echo yes || echo no; }
none() { [ -e "$1/.claude/skills/$2" ] || [ -L "$1/.claude/skills/$2" ] || [ -e "$1/.gemini/config/skills/$2" ] || [ -L "$1/.gemini/config/skills/$2" ] || [ -e "$1/.grok/skills/$2" ] || [ -L "$1/.grok/skills/$2" ] && echo no || echo yes; }

GH="$(mktemp -d)"
run_fake "$GH" GFF_TEST_SKILL_GATE=true >/dev/null
assert_eq "$(linked "$GH" gated)" "yes" "gff flag true: gated skill is linked into all three destinations"
assert_eq "$(linked "$GH" plain)" "yes" "gff flag true: skill without a gff key is linked"
OUT=$(run_fake "$GH" GFF_TEST_SKILL_GATE=false)
assert_eq "$(none "$GH" gated)" "yes" "gff flag exactly false: link removed from all three destinations"
assert_eq "$(linked "$GH" plain)" "yes" "gff flag false: skill without a gff key is unaffected"
case "$OUT" in
    *"Removed gated from"*"Skipping gated"*) echo "PASS: one log line per removal and skip"; PASS=$((PASS + 1)) ;;
    *) echo "FAIL: missing removal/skip log lines: $OUT"; FAIL=$((FAIL + 1)) ;;
esac
GH2="$(mktemp -d)"
run_fake "$GH2" GFF_TEST_SKILL_GATE=false >/dev/null
assert_eq "$(none "$GH2" gated)" "yes" "gff flag false on a fresh home: gated skill is not linked"
assert_eq "$(linked "$GH2" plain)" "yes" "gff flag false on a fresh home: plain skill is linked"
run_fake "$GH2" >/dev/null
assert_eq "$(linked "$GH2" gated)" "yes" "flag unset (fail-open): gated skill is linked again"
run_fake "$GH2" GFF_TEST_SKILL_GATE=0 >/dev/null
assert_eq "$(linked "$GH2" gated)" "yes" "flag set to a value other than false: skill stays linked"
# A foreign real directory with the skill's name is never removed.
GH3="$(mktemp -d)"; mkdir -p "$GH3/.claude/skills/gated"
run_fake "$GH3" GFF_TEST_SKILL_GATE=false >/dev/null
assert_eq "$([ -d "$GH3/.claude/skills/gated" ] && [ ! -L "$GH3/.claude/skills/gated" ] && echo kept)" "kept" "flag false: a non-symlink of the same name is left alone"
# A link into another checkout's ai/skills tree is removed; an unrelated link is kept.
GH4="$(mktemp -d)"; mkdir -p "$GH4/other/ai/skills/gated" "$GH4/elsewhere" "$GH4/.claude/skills" "$GH4/.gemini/config/skills"
ln -s "$GH4/other/ai/skills/gated" "$GH4/.claude/skills/gated"
ln -s "$GH4/elsewhere" "$GH4/.gemini/config/skills/gated"
OUT4=$(run_fake "$GH4" GFF_TEST_SKILL_GATE=false)
assert_eq "$([ -L "$GH4/.claude/skills/gated" ] && echo linked || echo gone)" "gone" "flag false: link into another checkout's ai/skills is removed"
assert_eq "$([ -L "$GH4/.gemini/config/skills/gated" ] && echo linked || echo gone)" "linked" "flag false: a link to somewhere unrelated is kept"
case "$OUT4" in *"is still linked"*) echo "PASS: kept link is warned about"; PASS=$((PASS + 1)) ;; *) echo "FAIL: no still-linked warning: $OUT4"; FAIL=$((FAIL + 1)) ;; esac
# Only a file whose first line is --- has frontmatter; a top-level gff: key is not the gate.
mkdir -p "$FAKE/ai/skills/nofm" "$FAKE/ai/skills/toplevel"
printf 'no frontmatter\n---\nmetadata:\n  gff: test.skill.gate\n---\n' > "$FAKE/ai/skills/nofm/SKILL.md"
printf -- '---\nname: toplevel\ngff: test.skill.gate\n---\n' > "$FAKE/ai/skills/toplevel/SKILL.md"
GH5="$(mktemp -d)"
run_fake "$GH5" GFF_TEST_SKILL_GATE=false >/dev/null
assert_eq "$(linked "$GH5" nofm)" "yes" "flag false: a SKILL.md without frontmatter is never gated"
assert_eq "$(linked "$GH5" toplevel)" "yes" "flag false: a top-level gff: key (outside metadata) is not the gate"
# Run by hand (no GFF_* in the environment): the flag is read from gff export.
STUB="$(mktemp -d)"
printf '#!/bin/sh\n[ "$1" = export ] && echo "export GFF_TEST_SKILL_GATE=false"\n' > "$STUB/gff"; chmod +x "$STUB/gff"
GH6="$(mktemp -d)"
run_fake "$GH6" PATH="$STUB:$PATH" SYNC_SKILLS_GFF_EXPORT=1 >/dev/null
assert_eq "$(none "$GH6" gated)" "yes" "no GFF_* in env, stub gff exports false: gated skill is not linked"
assert_eq "$(linked "$GH6" plain)" "yes" "no GFF_* in env, stub gff: plain skill is linked"
GH7="$(mktemp -d)"
run_fake "$GH7" PATH="$STUB:$PATH" >/dev/null
assert_eq "$(linked "$GH7" gated)" "yes" "SYNC_SKILLS_GFF_EXPORT=0 (test default): gff is not consulted"
rm -rf "$STUB" "$GH4" "$GH5" "$GH6" "$GH7"
# The real repo's shipit carries the gate key; deliver and land are gone.
assert_grep "shipit SKILL.md carries metadata gff: ai.skill.delivery-workflow" '^  gff: ai\.skill\.delivery-workflow$' "${REPO_ROOT}/ai/skills/shipit/SKILL.md"
assert_eq "$([ -e "${REPO_ROOT}/ai/skills/deliver" ] || [ -e "${REPO_ROOT}/ai/skills/land" ] && echo present || echo gone)" "gone" "deliver and land are replaced by shipit"
rm -rf "$FAKE" "$GH" "$GH2" "$GH3"

_test_report
