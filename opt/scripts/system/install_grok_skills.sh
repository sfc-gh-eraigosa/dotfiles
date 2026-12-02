#!/bin/bash
# install_grok_skills.sh — idempotently provision Grok Build's assistant-specific
# config: config.toml (forced subset), guard hooks, slash commands, the gsl
# status-line shim and the shell aliases.
#
# Mirrors install_claude_skills.sh / install_antigravity_skills.sh. Skill LINKING
# is NOT done here — sync-skills.sh is the one linker for every assistant
# (it links into ~/.grok/skills too). The binary is grok_install.sh's job.
#
# Everything is COPIED into well-known $HOME paths (no new symlinks, and no
# repo-internal paths in config): ~/.grok/config.toml, ~/.grok/hooks/,
# ~/.grok/commands/, ~/.grok/statusline.sh, ~/.config/grok/aliases.sh.
#
# gff flags honoured here (all default on; opt/lib/gff.sh, fail-open):
#   ai.grok.hooks       guard files + guards.json + compat.claude.hooks=false
#   ai.grok.statusline  ~/.grok/statusline.sh + [ui.status_line]
# A flag turned OFF removes only what this script wrote (files it copies, keys
# still holding its value) — nothing else is touched.
# install.ai.grok (the whole feature) is checked by install.sh, not here.

set -e

BASE_DIR="${BASE_DIR:-$(cd "$(dirname "$0")/../../.." && pwd)}"
GROK_HOME="${GROK_HOME:-${HOME}/.grok}"
APPLY_TOML="$BASE_DIR/opt/scripts/system/apply-forced-toml.sh"

# shellcheck source=../../lib/gff.sh
[ -f "$BASE_DIR/opt/lib/gff.sh" ] && . "$BASE_DIR/opt/lib/gff.sh"
type gff_on >/dev/null 2>&1 || gff_on() { return 0; }
type gff_skip_msg >/dev/null 2>&1 || gff_skip_msg() { echo "SKIP (gff: $1=false)"; }

echo "Configuring Grok Build..."
mkdir -p "$GROK_HOME/hooks" "$GROK_HOME/commands"

# --- config.toml (host-owned real file; forced subset merged on every run) ---
# xAI's installer already writes [cli] into it; the host keeps auth/model/theme.
CONFIG="$GROK_HOME/config.toml"
if [ -s "$CONFIG" ] && [ ! -L "$CONFIG" ] && [ ! -e "$CONFIG.bak" ]; then
    echo "  Backing up existing config.toml -> config.toml.bak"
    cp "$CONFIG" "$CONFIG.bak"
fi
if [ -L "$CONFIG" ]; then
    echo "  Replacing a symlinked config.toml with a host-owned copy"
    tmpc="$(mktemp "${TMPDIR:-/tmp}/grok-config.XXXXXX")"
    cat "$CONFIG" > "$tmpc" 2>/dev/null || : > "$tmpc"
    rm -f "$CONFIG"
    mv "$tmpc" "$CONFIG"
fi
[ -f "$CONFIG" ] || : > "$CONFIG"

# The merge needs jq and a mikefarah yq that can read AND write TOML (apt's `yq` is
# the python one; older mikefarah builds lack TOML). Probe the capability, not just
# the name. A failed merge warns and moves on: it must never skip the hooks, shim and
# aliases below, which are the repo's safety wiring.
toml_merge_ok() {
    command -v jq >/dev/null 2>&1 || return 1
    command -v yq >/dev/null 2>&1 || return 1
    printf 'a = 1\n' | yq -p toml -o toml '.' >/dev/null 2>&1
}
toml_step() { # toml_step <merge|fill|unset> <fragment>
    bash "$APPLY_TOML" "$1" "$CONFIG" "$BASE_DIR/ai/grok/$2" \
        || echo "  WARNING: forced-config step '$1 $2' failed; config.toml left as it was" >&2
}
if toml_merge_ok; then
    echo "  Applying forced permission rules (deny/ask replaced, allow unioned)"
    toml_step merge config.forced.toml

    if gff_on ai.grok.hooks; then
        echo "  Turning off grok's Claude-hook compatibility (guards are wired natively)"
        toml_step merge config.hooks.toml
    else
        gff_skip_msg ai.grok.hooks
        toml_step unset config.hooks.toml
    fi

    if gff_on ai.grok.statusline; then
        echo "  Pointing [ui.status_line] at the gsl shim"
        toml_step merge config.statusline.toml
    else
        gff_skip_msg ai.grok.statusline
        toml_step unset config.statusline.toml
    fi

    # Preferences (model, vim, theme, screen). fill, not merge: a host that
    # already chose something else keeps it. See ai/grok/config.defaults.toml.
    echo "  Seeding Grok preferences the host has not set"
    toml_step fill config.defaults.toml
else
    echo "  WARNING: need jq and a mikefarah yq with TOML support to merge the forced config — config.toml left as is" >&2
fi

# --- Hooks: the shared guards, COPIED beside the adapter (the adapter resolves
# guard names relative to its own dir), plus the rendered wiring file. Test
# drivers (*_test.sh) stay in the repo. safety_guard.sh loads
# strip_heredocs.awk from its own directory, so the .awk sibling is copied too.
HOOKS_DEST="$GROK_HOME/hooks"
hook_files() {
    local f
    for f in "$BASE_DIR/ai/hooks"/*.sh "$BASE_DIR/ai/hooks"/*.awk; do
        [ -e "$f" ] || continue
        case "$(basename "$f")" in
            *_test.sh|antigravity_adapter.sh) continue ;;
        esac
        printf '%s\n' "$(basename "$f")"
    done
}
if gff_on ai.grok.hooks; then
    if [ -d "$BASE_DIR/ai/hooks" ]; then
        echo "  Installing guard hooks into ~/.grok/hooks"
        hook_files | while IFS= read -r name; do
            cp "$BASE_DIR/ai/hooks/$name" "$HOOKS_DEST/$name"
        done
        chmod +x "$HOOKS_DEST"/*.sh 2>/dev/null || true
    fi
    if [ -f "$BASE_DIR/ai/grok/hooks.json.template" ]; then
        # __HOME__ is the only placeholder; $HOME has no sed-special characters
        # that matter here (| is the delimiter and cannot be in a home path).
        sed "s|__HOME__|${HOME}|g" "$BASE_DIR/ai/grok/hooks.json.template" > "$HOOKS_DEST/guards.json"
    fi
else
    gff_skip_msg ai.grok.hooks
    rm -f "$HOOKS_DEST/guards.json"
    hook_files | while IFS= read -r name; do rm -f "$HOOKS_DEST/$name"; done
fi

# --- Slash commands: Claude's legacy command format is what grok reads from
# ~/.grok/commands/*.md (spike FINDINGS.md §7). Copied, not linked.
if [ -d "$BASE_DIR/ai/claude/commands" ]; then
    echo "  Installing custom slash commands"
    for cmd in "$BASE_DIR/ai/claude/commands"/*.md; do
        [ -e "$cmd" ] || continue
        cp "$cmd" "$GROK_HOME/commands/$(basename "$cmd")"
    done
fi

# --- gsl status-line shim: like Claude's, but exports GSL_TOOL=grok first (grok's
# payload has no self-identifying key). It execs `gsl render`.
SHIM_SRC="$BASE_DIR/ai/grok/statusline-command.sh"
SHIM_DEST="$GROK_HOME/statusline.sh"
if gff_on ai.grok.statusline; then
    if [ -f "$SHIM_SRC" ]; then
        if [ -L "$SHIM_DEST" ]; then rm -f "$SHIM_DEST"; fi
        install -m 0755 "$SHIM_SRC" "$SHIM_DEST"
    fi
else
    gff_skip_msg ai.grok.statusline
    [ -f "$SHIM_DEST" ] && cmp -s "$SHIM_SRC" "$SHIM_DEST" && rm -f "$SHIM_DEST"
fi

# --- Shell helpers: grok() wrapper + grok-config, sourced from the profiles.
if [ -f "$BASE_DIR/ai/grok/aliases.sh" ]; then
    XDG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/grok"
    mkdir -p "$XDG_DIR"
    if [ -L "$XDG_DIR/aliases.sh" ]; then rm -f "$XDG_DIR/aliases.sh"; fi
    install -m 0644 "$BASE_DIR/ai/grok/aliases.sh" "$XDG_DIR/aliases.sh"
fi

echo "Grok Build configuration complete."
