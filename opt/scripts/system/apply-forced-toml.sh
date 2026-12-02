#!/usr/bin/env bash
# apply-forced-toml.sh — the TOML twin of apply-forced-settings.sh.
#
#   apply-forced-toml.sh merge <host.toml> <fragment.toml>
#   apply-forced-toml.sh fill  <host.toml> <fragment.toml>
#   apply-forced-toml.sh unset <host.toml> <fragment.toml>
#
# merge: deep-merge the repo's forced fragment over a host-owned TOML file, in
#   place. Forced scalars/tables/arrays win (arrays are REPLACED — the policy
#   for permission deny/ask), except permission.allow, which is UNIONED
#   (host ∪ forced, deduped) so a host's own allow rules survive. Every
#   undeclared host key, and the host's comments, are preserved (mikefarah yq
#   round-trips TOML comments). Top-level "_doc" tables are ignored.
# fill: the reverse precedence. Keys the host has not set are taken from the
#   fragment; a key the host already set stays, including a different value.
#   This is how a preference seed lands on a fresh config and never clobbers
#   a later choice (model, theme, vim). No allow-list union.
# unset: remove only the scalar leaves the fragment would have set, and only
#   where the host still holds the fragment's value — a host's own different
#   value stays. This is how a gff flag turned off undoes exactly what the
#   installer wrote.
#
# Fails loud (non-zero) and leaves the host file untouched when an input is
# missing/invalid or yq/jq is absent. Grok's own installer also writes to the
# same file ([cli] installer = "internal"); this never touches keys it does
# not name.
set -euo pipefail

die() { echo "apply-forced-toml: $*" >&2; exit 1; }

mode="${1:-}"; host="${2:-}"; frag="${3:-}"
[ -n "$mode" ] && [ -n "$host" ] && [ -n "$frag" ] || die "usage: apply-forced-toml.sh merge|fill|unset <host.toml> <fragment.toml>"
case "$mode" in merge|fill|unset) ;; *) die "unknown mode '$mode' (merge|fill|unset)" ;; esac
command -v yq >/dev/null 2>&1 || die "yq (mikefarah) is required but not installed"
command -v jq >/dev/null 2>&1 || die "jq is required but not installed"
[ -f "$frag" ] || die "fragment not found: $frag"
[ -f "$host" ] || : > "$host"
yq -p toml -o json '.' "$host" >/dev/null 2>&1 || die "host file is not valid TOML: $host"
yq -p toml -o json '.' "$frag" >/dev/null 2>&1 || die "fragment is not valid TOML: $frag"

tmp="$(mktemp "${TMPDIR:-/tmp}/forced-toml.XXXXXX")"
trap 'rm -f "$tmp"' EXIT

if [ "$mode" = merge ] || [ "$mode" = fill ]; then
    cp "$host" "$tmp"
    # Fragment without the doc-style top-level "_doc" table.
    fragclean="$(mktemp "${TMPDIR:-/tmp}/forced-frag.XXXXXX")"
    trap 'rm -f "$tmp" "$fragclean"' EXIT
    # Round-trip through JSON so the fragment's own comments are dropped: with
    # them, yq's merge hands the HOST file the fragment's header comment.
    yq -p toml -o json 'del(._doc)' "$frag" | yq -p json -o toml '.' > "$fragclean"

    # Host and fragment allow lists, unioned below (empty lists when absent).
    # fill does not union: a preference seed has no permission.allow.
    host_allow="$(yq -p toml -o json '.permission.allow // []' "$host" | jq -c '.')"
    frag_allow="$(yq -p toml -o json '.permission.allow // null' "$fragclean" | jq -c '.')"

    if [ "$(yq -p toml -o json 'length' "$host")" = "0" ]; then
        # eval-all finds no first document in an empty (or comment-only) host;
        # keep any comments and append the fragment.
        cat "$host" "$fragclean" > "$tmp"
    elif [ "$mode" = fill ]; then
        # Fragment underneath, host on top: missing keys come from the
        # fragment, keys the host already set stay.
        yq -p toml -o toml eval-all 'select(fi==0) * select(fi==1)' "$fragclean" "$host" > "$tmp"
    else
        yq -p toml -o toml eval-all 'select(fi==0) * select(fi==1)' "$host" "$fragclean" > "$tmp"
    fi
    if [ "$mode" = merge ] && [ "$frag_allow" != "null" ]; then
        union="$(jq -cn --argjson a "$host_allow" --argjson b "$frag_allow" '($a + $b) | unique')"
        ALLOW_JSON="$union" yq -p toml -o toml -i '.permission.allow = (strenv(ALLOW_JSON) | from_json)' "$tmp"
    fi
    # An empty merge of an empty host would yield an empty file; that is valid.
    yq -p toml -o json '.' "$tmp" >/dev/null 2>&1 || die "$mode produced invalid TOML; host left untouched"
    cat "$tmp" > "$host"
else
    cp "$host" "$tmp"
    # Every scalar leaf path in the fragment, dotted.
    paths="$(yq -p toml -o json '[.. | select(tag != "!!map" and tag != "!!seq") | path | join(".")] | .[]' "$frag" | tr -d '"')"
    for p in $paths; do
        [ -n "$p" ] || continue
        want="$(yq -p toml -o json ".$p" "$frag")"
        have="$(yq -p toml -o json ".$p // null" "$tmp")"
        if [ "$want" = "$have" ]; then
            yq -p toml -o toml -i "del(.$p)" "$tmp"
            # Prune ONLY the ancestors this delete just emptied ([ui.status_line],
            # [compat.claude], then [compat]) — a bare header can fail a strict config
            # parse and is clutter. An empty table the host or grok wrote on purpose
            # ([plugins], [mcp_servers]) is not ours to remove.
            anc="${p%.*}"; cur="$p"
            while [ "$anc" != "$cur" ]; do
                if [ "$(yq -p toml -o json ".$anc | ((tag == \"!!map\") and (length == 0))" "$tmp" 2>/dev/null)" = "true" ]; then
                    yq -p toml -o toml -i "del(.$anc)" "$tmp"
                else
                    break
                fi
                cur="$anc"; anc="${anc%.*}"
            done
        fi
    done
    yq -p toml -o json '.' "$tmp" >/dev/null 2>&1 || die "unset produced invalid TOML; host left untouched"
    cat "$tmp" > "$host"
fi
