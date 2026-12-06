#!/usr/bin/env bash
# apply-forced-settings.sh <host_settings.json> <forced.json>
# apply-forced-settings.sh --defaults <host_settings.json> <defaults.json>
#
# --defaults reverses the precedence: the file fills only what the host lacks
# ($defaults * $host, so every host value wins, nested ones included). It is how
# a preference reaches hosts provisioned before it was added, without taking a
# host's own choice away (settings.defaults.json).
#
# Deep-merge the repo's "forced" (immutable) settings subset over a host-owned
# settings file, in place. Forced fields win; every undeclared host field is
# preserved. This is the reconcile mechanism for the AI-config provisioning
# design (docs/mbo/designs/2026-06-02-ai-config-home-provisioning.md §7 / D2) — it
# keeps security wiring (hooks, statusLine, deny/ask) current on every install
# without clobbering host customizations (enabledPlugins, theme, apiKeyHelper…).
#
# Uses jq's recursive merge `*`: objects merge, arrays/scalars are replaced by
# the right operand (the forced file). Fails loud (non-zero) and leaves the host
# file untouched if either input is missing or not valid JSON.
set -euo pipefail
mode=forced
if [ "${1:-}" = "--defaults" ]; then mode=defaults; shift; fi

host="${1:-}"
forced="${2:-}"

die() { echo "apply-forced-settings: $*" >&2; exit 1; }

[ -n "$host" ] && [ -n "$forced" ] || die "usage: apply-forced-settings.sh [--defaults] <host.json> <forced.json|defaults.json>"
command -v jq >/dev/null 2>&1 || die "jq is required but not installed"
[ -f "$host" ]   || die "host settings file not found: $host"
[ -f "$forced" ] || die "forced settings file not found: $forced"
jq -e . "$host"   >/dev/null 2>&1 || die "host settings is not valid JSON: $host"
jq -e . "$forced" >/dev/null 2>&1 || die "forced settings is not valid JSON: $forced"

# Merge into a temp file first; only replace the host file once the merge
# succeeds, so a jq error never leaves a half-written/clobbered settings file.
tmp="$(mktemp "${TMPDIR:-/tmp}/forced-settings.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
if [ "$mode" = defaults ]; then
    if jq -s '(.[1] | with_entries(select(.key | startswith("_") | not))) * .[0]' "$host" "$forced" > "$tmp" && [ -s "$tmp" ]; then
        cat "$tmp" > "$host"
        exit 0
    fi
    die "defaults merge failed; host file left unchanged: $host"
fi
# Merge rules:
#   - Drop top-level doc keys (leading underscore, e.g. "_comment") from the
#     forced document — they are self-documentation, not live config.
#   - `*` deep-merges: objects merge; arrays/scalars are REPLACED by the forced
#     value. That is what we want for hooks, statusLine, and permissions.deny/ask
#     (immutable security policy the host must not weaken).
#   - EXCEPT permissions.allow, which is UNIONED (host ∪ forced, deduped) so a
#     host's own allow additions survive while the forced convenience entries
#     (e.g. gss push/pr/sync — gated by the safety_guard token, not a prompt)
#     are guaranteed present.
#   - _retiredAllow (a doc-style key, so never merged itself) lists allow rules
#     the repo once shipped and has since withdrawn — e.g. a malformed rule
#     Claude Code warns about at every startup. The template only seeds a
#     FIRST run, so without this a withdrawn rule lives on every host already
#     provisioned. Only exact matches are removed.
if jq -s '
        (.[1] | with_entries(select(.key | startswith("_") | not))) as $forced
        | (.[1]._retiredAllow // []) as $retired
        | .[0] as $host
        | ($host * $forced)
        | if ($forced.permissions.allow // null) != null
          then .permissions.allow = (((($host.permissions.allow // []) + $forced.permissions.allow) | unique))
          else .
          end
        | if (.permissions.allow // null) != null
          then .permissions.allow -= $retired
          else .
          end
    ' "$host" "$forced" > "$tmp" && [ -s "$tmp" ]; then
    cat "$tmp" > "$host"
else
    die "merge failed; host file left unchanged: $host"
fi
