#!/bin/bash
# Sanity check for the Grok Build dotfiles integration (mirrors
# ai/claude/scripts/sanity_check.sh). Exits non-zero on the first FAIL.
# Honors the gff flags: grok is OPT-IN (default off), so with the flags unset every
# check is SKIPPED, not failed. A part switched off on this host is skipped too.
#
# Uses only `grok --version` — every other grok subcommand refuses to run signed out.
set -e

BASE_DIR="${BASE_DIR:-$(cd "$(dirname "$0")/../../.." && pwd)}"
GROK_HOME="${GROK_HOME:-$HOME/.grok}"
# shellcheck source=../../../opt/lib/gff.sh
[ -f "$BASE_DIR/opt/lib/gff.sh" ] && . "$BASE_DIR/opt/lib/gff.sh"
type gff_on >/dev/null 2>&1 || gff_on() { return 0; }
# The binary and the configuration are OPT-IN (default off): fail-closed when unknown.
type gff_opt_in >/dev/null 2>&1 || gff_opt_in() { return 1; }

echo "Starting Grok Sanity Check..."

# 1. CLI presence + health (xAI's layout first, then PATH) — gff install.tools.grok
if ! gff_opt_in install.tools.grok; then
    echo "SKIP: install.tools.grok is opt-in and not enabled"
    GROK_VER="skipped"
else
echo "Verifying Grok CLI..."
GROK_BIN="$(command -v grok 2>/dev/null || true)"
[ -n "$GROK_BIN" ] || { [ -x "$GROK_HOME/bin/grok" ] && GROK_BIN="$GROK_HOME/bin/grok"; }
if [ -z "$GROK_BIN" ]; then
    echo "FAIL: grok CLI not found on PATH or in $GROK_HOME/bin"
    exit 1
fi
if [ ! -s "$GROK_BIN" ]; then
    echo "FAIL: $GROK_BIN is an empty file (truncated install)"
    exit 1
fi
GROK_VER="$("$GROK_BIN" --version </dev/null 2>/dev/null | head -1 || true)"
if ! printf '%s' "$GROK_VER" | grep -Eq '[0-9]+\.[0-9]+'; then
    echo "FAIL: $GROK_BIN --version printed no version"
    exit 1
fi
echo "PASS: grok CLI present ($GROK_VER)"
fi

# Everything below is the CONFIGURATION (install.ai.grok): hooks, skills, commands,
# status line, aliases. A host that turned it off has none of it, and that is not a failure.
CONFIG="$GROK_HOME/config.toml"
if ! gff_opt_in install.ai.grok; then
    echo "SKIP: install.ai.grok is opt-in and not enabled — configuration checks skipped"
    echo "Grok Sanity Check complete."
    exit 0
fi

# 2. config.toml carries the forced subset
echo "Verifying $GROK_HOME/config.toml..."
if ! command -v yq >/dev/null 2>&1; then
    echo "SKIP: yq not installed — config.toml not inspected"
elif [ ! -f "$CONFIG" ]; then
    echo "FAIL: $CONFIG missing"
    exit 1
else
    yq -p toml -o json '.' "$CONFIG" >/dev/null 2>&1 || { echo "FAIL: $CONFIG is not valid TOML"; exit 1; }
    DENY_N="$(yq -p toml -o json '.permission.deny // [] | length' "$CONFIG")"
    if [ "${DENY_N:-0}" -lt 1 ]; then
        echo "FAIL: no [permission] deny rules in $CONFIG (forced subset not applied)"
        exit 1
    fi
    echo "PASS: config.toml valid, $DENY_N deny rules"
fi

# 3. Hooks: wiring resolves, compat is off, and the adapter really guards
if gff_on ai.grok.hooks; then
    echo "Verifying guard hooks..."
    GUARDS="$GROK_HOME/hooks/guards.json"
    [ -f "$GUARDS" ] || { echo "FAIL: $GUARDS missing"; exit 1; }
    command -v jq >/dev/null 2>&1 || { echo "FAIL: jq required to verify hooks"; exit 1; }
    jq -e . "$GUARDS" >/dev/null 2>&1 || { echo "FAIL: $GUARDS is not valid JSON"; exit 1; }
    CMD="$(jq -r '.hooks.PreToolUse[0].hooks[0].command' "$GUARDS" | cut -d' ' -f1)"
    [ -x "$CMD" ] || { echo "FAIL: hook command not executable: $CMD"; exit 1; }
    if command -v yq >/dev/null 2>&1 && [ -f "$CONFIG" ]; then
        [ "$(yq -p toml -o json '.compat.claude.hooks' "$CONFIG")" = "false" ] \
            || { echo "FAIL: compat.claude.hooks is not false — guards would run twice on a host with Claude"; exit 1; }
    fi
    V_DENY="$(printf '%s' '{"toolName":"run_terminal_command","toolInput":{"command":"mkfs.ext4 /dev/sdb1"}}' | "$CMD" safety_guard.sh privacy_guard.sh | jq -r .decision)"
    V_ALLOW="$(printf '%s' '{"toolName":"run_terminal_command","toolInput":{"command":"echo hi"}}' | "$CMD" safety_guard.sh privacy_guard.sh | jq -r .decision)"
    [ "$V_DENY" = "deny" ]   || { echo "FAIL: the installed guard did not deny a destructive command (got '$V_DENY')"; exit 1; }
    [ "$V_ALLOW" = "allow" ] || { echo "FAIL: the installed guard blocked a harmless command (got '$V_ALLOW')"; exit 1; }
    echo "PASS: guard hooks wired, compat off, deny/allow verified"
else
    echo "SKIP: ai.grok.hooks=false"
fi

# 4. Skills + commands
echo "Verifying $GROK_HOME/skills and commands..."
for s in git-safe-sync tmux; do
    [ -e "$GROK_HOME/skills/$s/SKILL.md" ] || { echo "FAIL: skill '$s' missing in $GROK_HOME/skills"; exit 1; }
done
[ -e "$GROK_HOME/commands/gss.md" ] || { echo "FAIL: /gss command missing in $GROK_HOME/commands"; exit 1; }
echo "PASS: skills and commands present"

# 5. Status line
if gff_on ai.grok.statusline; then
    echo "Verifying status line..."
    [ -x "$GROK_HOME/statusline.sh" ] || { echo "FAIL: $GROK_HOME/statusline.sh missing or not executable"; exit 1; }
    if command -v yq >/dev/null 2>&1 && [ -f "$CONFIG" ]; then
        [ "$(yq -p toml -o json '.ui.status_line.command' "$CONFIG")" = '"~/.grok/statusline.sh"' ] \
            || { echo "FAIL: [ui.status_line] does not point at ~/.grok/statusline.sh"; exit 1; }
    fi
    echo "PASS: status line wired"
else
    echo "SKIP: ai.grok.statusline=false"
fi

# 6. Aliases
AL="${XDG_CONFIG_HOME:-$HOME/.config}/grok/aliases.sh"
[ -f "$AL" ] || { echo "FAIL: $AL missing"; exit 1; }
bash -n "$AL" || { echo "FAIL: $AL does not parse"; exit 1; }
echo "PASS: aliases present"

echo "Grok Sanity Check complete."
