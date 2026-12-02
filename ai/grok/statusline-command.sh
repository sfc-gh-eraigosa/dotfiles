#!/usr/bin/env bash
# statusline-command.sh — shim Grok Build calls for the gsl status line.
#
# Installed as ~/.grok/statusline.sh and wired by [ui.status_line] in
# ~/.grok/config.toml. Grok pipes a JSON payload on stdin (Claude's status-line
# convention) and shows this script's stdout. Unlike Claude's and agy's payloads
# it carries no self-identifying key, so this shim says which host it is:
# GSL_TOOL=grok makes gsl skip Claude's usage link and ~/.claude theme.
#
# Strategy:
#   1. If ~/opt/bin/gsl exists and is executable, exec it with 'render'.
#      The exec replaces this process, so stdin flows straight through.
#   2. Otherwise (binary missing / pre-build), consume stdin and emit a
#      minimal fallback line so the status bar never goes blank or errors out.

# Use pipefail but NOT -e: we must never exit non-zero in fallback paths.
set -uo pipefail
# execfail: if 'exec' below fails (e.g. a corrupt/incompatible binary), return
# control to this script (and run the fallback) instead of aborting non-zero.
shopt -s execfail

GSL_BIN="${HOME}/opt/bin/gsl"
export GSL_TOOL=grok

if [[ -x "$GSL_BIN" ]]; then
    # exec replaces the current process; stdin from Claude passes straight through.
    # On exec failure, execfail returns here and we fall through to the fallback.
    exec "$GSL_BIN" render
fi

# --- Fallback: binary missing ---
# Drain stdin so the calling pipe doesn't block/SIGPIPE.
cat > /dev/null 2>&1 || true

# Build a minimal status line without external deps.
_dir="$(basename "$PWD" 2>/dev/null || echo '?')"
_branch="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
_date="$(date '+%H:%M' 2>/dev/null || true)"

_line="$_dir"
[[ -n "$_branch" ]] && _line="$_line  $_branch"
[[ -n "$_date"   ]] && _line="$_line  $_date"

printf '%s\n' "$_line"
