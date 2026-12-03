#!/usr/bin/env bash
# shellcheck shell=bash
# Shell helpers for the Grok Build CLI (`grok`, xAI).
# Sourced from opt/profiles/.zshrc and opt/profiles/.bashrc (so the runtime
# shell is always bash or zsh — both support arrays/`local`, which the flag
# injection below relies on; never executed by a bare POSIX sh).
#
# Mirrors ai/claude/aliases.sh and ai/antigravity/aliases.sh: the same
# wrapper + `*-config` pair, so all three assistants start the same way. Scratch
# variables are `local` so nothing leaks into the interactive shell (the one
# deliberate global is GROK_LAUNCH_FLAGS, the array the wrapper reads).
#
# Commands:
#
#   grok            Honors the on-disk launch config and auto-anchors in tmux when possible.
#                     - Inside a tmux pane: anchors the pane as "grok" so AI-driven
#                       'tmux-mgr window split' targets it correctly.
#                     - Not in tmux but a server is running: prints a nudge.
#                     - Injects --always-approve when the YOLO sentinel exists
#                       (OFF by default — opt in with `grok-config yolo on`):
#                     grok "fix bug"   -> grok [--always-approve] "fix bug"
#                     grok -p "..."    -> grok [--always-approve] -p "..."
#
#   grok-config     Show or change the launch config:
#                     grok-config                 # show current state
#                     grok-config yolo on|off     # --always-approve
#                     grok-config doctor          # report the installed grok binary,
#                                                 # warn on duplicates / empty / broken
#                                                 # binaries; note sign-in + guard wiring
#
# Config is a sentinel file under $XDG_CONFIG_HOME/grok (default ~/.config/grok/ —
# the dir this file is copied into), kept out of ~/.grok/ (owned by grok).
# Present => ON, absent => OFF, so the safe, no-config default is OFF:
#
#   yolo.enabled     present => YOLO ON (default OFF — opt in).
#
# There is no remote-control sentinel: grok has no --remote-control flag.
# Deny rules ([permission]) and PreToolUse hooks still apply under
# --always-approve (grok docs), so YOLO never lifts the repo's guards.
#
# The config logic lives in top-level functions (NOT underscore-prefixed):
# Claude Code's shell-snapshot mechanism strips `_`-prefixed functions, and the
# same shape keeps this file safe if grok ever snapshots (aliases_test.sh guards it).

GROK_CONFIG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/grok"
GROK_YOLO_FILE="$GROK_CONFIG_DIR/yolo.enabled"

# Decide which launch flags to inject. Populates the global array
# GROK_LAUNCH_FLAGS. TTY state is PASSED IN (not probed) so the test driver can
# exercise this deterministically; YOLO applies to every mode (interactive and
# print), so today the TTY state is informational only.
#   $1     : "tty" if stdin is an interactive terminal, anything else otherwise
#   $2..   : the user's grok args
grok_launch_flags() {
    local grok_tty
    GROK_LAUNCH_FLAGS=()
    grok_tty="$1"
    shift
    [ -f "$GROK_YOLO_FILE" ] && GROK_LAUNCH_FLAGS+=(--always-approve)
    : "$grok_tty"
}

grok() {
    local grok_tty
    if [ -n "$TMUX_PANE" ]; then
        command -v tmux-mgr >/dev/null 2>&1 && tmux-mgr pane anchor "grok" 2>/dev/null || true
    elif tmux info >/dev/null 2>&1; then
        echo "Tip: run inside a tmux pane for AI pane-split support." \
             "Use 'tmux-start' or 'tmux new-session -A -s main' first." >&2
    fi

    grok_tty="other"
    [ -t 0 ] && grok_tty="tty"
    grok_launch_flags "$grok_tty" "$@"
    command grok "${GROK_LAUNCH_FLAGS[@]}" "$@"
}

grok-config() {
    local grok_all grok_resolved grok_n grok_rc grok_d grok_yolo_state
    mkdir -p "$GROK_CONFIG_DIR"
    case "$1" in
        yolo)
            case "$2" in
                on)  : > "$GROK_YOLO_FILE"
                     echo "grok YOLO: ON  — grok runs with --always-approve (deny rules and hooks still apply)." ;;
                off) rm -f "$GROK_YOLO_FILE"
                     echo "grok YOLO: OFF — grok prompts for permissions." ;;
                *)   echo "usage: grok-config yolo on|off" >&2; return 2 ;;
            esac
            ;;
        doctor)
            # Report which grok binary the wrapper actually runs (via PATH —
            # `command grok` bypasses this function but still does a PATH lookup)
            # and warn on more than one, an empty file (truncated install), or a
            # binary that prints no version. Health uses `--version` ONLY: every
            # other grok subcommand refuses to run signed out. Split PATH via tr,
            # not `for d in $PATH`: zsh does not word-split unquoted variables.
            grok_all="$(
                printf '%s\n' "$PATH" | tr ':' '\n' | while IFS= read -r grok_d; do
                    [ -x "$grok_d/grok" ] && printf '%s\n' "$grok_d/grok"
                done | awk '!seen[$0]++'
            )"
            grok_resolved="$(printf '%s\n' "$grok_all" | sed '/^$/d' | head -1)"
            grok_n="$(printf '%s\n' "$grok_all" | grep -c .)"
            echo "grok binary diagnostics:"
            echo "  command grok -> ${grok_resolved:-<not found>}"
            echo "  on PATH ($grok_n):"
            printf '%s\n' "$grok_all" | sed '/^$/d; s/^/    /'
            grok_rc=0
            if [ -z "$grok_resolved" ]; then
                echo "  WARNING: grok is not installed. install.sh installs it by default; if this host turned it off, gff set install.tools.grok true and re-run install.sh."
                grok_rc=1
            elif [ ! -s "$grok_resolved" ]; then
                echo "  WARNING: $grok_resolved is an EMPTY file (truncated install)."
                grok_rc=1
            elif ! { if command -v timeout >/dev/null 2>&1; then
                         timeout 20 "$grok_resolved" --version </dev/null 2>/dev/null
                     else
                         "$grok_resolved" --version </dev/null 2>/dev/null
                     fi; } | grep -Eq '[0-9]+\.[0-9]+'; then
                echo "  WARNING: $grok_resolved --version printed no version (broken install)."
                grok_rc=1
            fi
            [ "$grok_rc" -ne 0 ] && echo "  Fix: re-run install.sh (grok_install.sh reinstalls a broken binary)."
            if [ "$grok_n" -gt 1 ]; then
                echo "  WARNING: more than one grok binary is on PATH. The dotfiles installer"
                echo "  (grok_install.sh, run by install.sh) keeps xAI's layout: ~/.grok/bin/grok"
                echo "  linked from ~/.local/bin. Remove the extra copy."
                grok_rc=1
            fi
            # Notices (not failures).
            if [ -s "${GROK_HOME:-$HOME/.grok}/auth.json" ]; then
                echo "  sign-in: credentials present"
            else
                echo "  NOTE: not signed in — run 'grok login' (headless: 'grok login --device-code')."
                echo "        Plugin installs and every grok subcommand except --version need it."
            fi
            if [ -f "${GROK_HOME:-$HOME/.grok}/hooks/guards.json" ]; then
                echo "  guards: ~/.grok/hooks/guards.json present"
            else
                echo "  NOTE: guard hooks are not wired (gff ai.grok.hooks off, or install.sh not run)."
            fi
            return "$grok_rc"
            ;;
        ""|status)
            [ -f "$GROK_YOLO_FILE" ] && grok_yolo_state="ON" || grok_yolo_state="OFF"
            echo "grok launch config:"
            echo "  yolo    $grok_yolo_state   (grok-config yolo on|off)"
            echo "  (run 'grok-config doctor' to check the installed binary)"
            ;;
        *)
            echo "usage: grok-config [status]" >&2
            echo "       grok-config yolo on|off" >&2
            echo "       grok-config doctor" >&2
            return 2
            ;;
    esac
}
