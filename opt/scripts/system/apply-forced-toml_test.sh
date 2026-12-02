#!/usr/bin/env bash
# Test driver for opt/scripts/system/apply-forced-toml.sh
# Run: bash opt/scripts/system/apply-forced-toml_test.sh
set -u
SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${SELF_DIR}/../../../ai/_test_helpers.sh"
APPLY="${SELF_DIR}/apply-forced-toml.sh"

if ! command -v yq >/dev/null 2>&1 || ! command -v jq >/dev/null 2>&1; then
    echo "SKIP: yq/jq not installed — apply-forced-toml tests skipped"
    exit 0
fi

T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
get() { yq -p toml -o json "$2" "$1" | jq -c '.'; }

cat > "$T/host.toml" <<'H'
# host comment survives
[cli]
installer = "internal"   # inline survives

[ui]
theme = "dark"

[permission]
allow = ["Bash(ls)", "Bash(git status)"]
deny = ["Bash(old)"]
H
cat > "$T/frag.toml" <<'F'
[permission]
allow = ["Bash(git status)", "Bash(gss push*)"]
deny = ["Bash(mkfs*)", "Bash(dd if=*)"]
ask = ["Bash(sudo *)"]

[compat.claude]
hooks = false

[ui.status_line]
type = "command"
command = "~/.grok/statusline.sh"
F

# --- merge ---
bash "$APPLY" merge "$T/host.toml" "$T/frag.toml"
assert_eq "$(get "$T/host.toml" '.permission.deny')" '["Bash(mkfs*)","Bash(dd if=*)"]' "deny list is REPLACED by the forced one"
assert_eq "$(get "$T/host.toml" '.permission.allow')" '["Bash(git status)","Bash(gss push*)","Bash(ls)"]' "allow list is UNIONED (host + forced, deduped, sorted)"
assert_eq "$(get "$T/host.toml" '.permission.ask')" '["Bash(sudo *)"]' "ask list set"
assert_eq "$(get "$T/host.toml" '.compat.claude.hooks')" 'false' "compat.claude.hooks=false set"
assert_eq "$(get "$T/host.toml" '.ui.theme')" '"dark"' "host-owned ui.theme preserved"
assert_eq "$(get "$T/host.toml" '.ui.status_line.type')" '"command"' "ui.status_line merged into the existing [ui] table"
assert_eq "$(get "$T/host.toml" '.cli.installer')" '"internal"' "the installer's [cli] key preserved"
assert_grep "host comment preserved" '# host comment survives' "$T/host.toml"
assert_grep "inline comment preserved" 'inline survives' "$T/host.toml"

# --- idempotence ---
cp "$T/host.toml" "$T/once.toml"
bash "$APPLY" merge "$T/host.toml" "$T/frag.toml"
assert_eq "$(cmp -s "$T/once.toml" "$T/host.toml" && echo same || echo differ)" "same" "second merge changes nothing"

# --- merge into a missing / empty file ---
rm -f "$T/new.toml"; bash "$APPLY" merge "$T/new.toml" "$T/frag.toml"
assert_eq "$(get "$T/new.toml" '.compat.claude.hooks')" 'false' "merge creates a missing host file"

# --- _doc table in a fragment is not applied ---
printf '[_doc]\nnote = "x"\n[a]\nb = 1\n' > "$T/doc.toml"
printf '' > "$T/h2.toml"; bash "$APPLY" merge "$T/h2.toml" "$T/doc.toml"
assert_eq "$(get "$T/h2.toml" '._doc // "absent"')" '"absent"' "[_doc] is ignored"
assert_eq "$(get "$T/h2.toml" '.a.b')" '1' "the rest of the fragment applies"

# --- a fragment's own comments never leak into the host file ---
printf '# FRAGMENT HEADER must not leak\n[x]\ny = 1 # frag inline\n' > "$T/cfrag.toml"
printf '# host header\n[z]\nw = 2\n' > "$T/ch.toml"
bash "$APPLY" merge "$T/ch.toml" "$T/cfrag.toml"
assert_grep_negative "fragment header comment not copied into host" 'FRAGMENT HEADER' "$T/ch.toml"
assert_grep_negative "fragment inline comment not copied into host" 'frag inline' "$T/ch.toml"
assert_grep "host header comment kept" '# host header' "$T/ch.toml"

# --- unset removes only what matches ---
cat > "$T/hookfrag.toml" <<'F'
[compat.claude]
hooks = false
[ui.status_line]
type = "command"
command = "~/.grok/statusline.sh"
F
bash "$APPLY" unset "$T/host.toml" "$T/hookfrag.toml"
assert_eq "$(get "$T/host.toml" '.compat.claude.hooks // "gone"')" '"gone"' "unset removes compat.claude.hooks"
assert_eq "$(get "$T/host.toml" '.ui.status_line.command // "gone"')" '"gone"' "unset removes the status_line command"
assert_eq "$(get "$T/host.toml" '.ui.theme')" '"dark"' "unset leaves unrelated host keys"
printf '[ui.status_line]\ncommand = "/my/own.sh"\n' > "$T/h3.toml"
bash "$APPLY" unset "$T/h3.toml" "$T/hookfrag.toml"
assert_eq "$(get "$T/h3.toml" '.ui.status_line.command')" '"/my/own.sh"' "unset keeps a host's own DIFFERENT value"

# --- fill sets only keys the host has not set ---
cat > "$T/seed.toml" <<'S'
# SEED HEADER must not leak
[ui]
show_timeline = true
permission_mode = "auto"
[keys]
vim = "all"
[models]
default = "grok-4.7-build-fast"
S
printf '# host header\n[cli]\ninstaller = "internal"\n[models]\ndefault = "grok-build"\n[keys]\nvim = "nav"\n' > "$T/fillhost.toml"
bash "$APPLY" fill "$T/fillhost.toml" "$T/seed.toml"
assert_eq "$(get "$T/fillhost.toml" '.models.default')" '"grok-build"' "fill keeps a host model"
assert_eq "$(get "$T/fillhost.toml" '.keys.vim')" '"nav"' "fill keeps a host vim mode"
assert_eq "$(get "$T/fillhost.toml" '.ui.show_timeline')" 'true' "fill adds a missing preference"
assert_eq "$(get "$T/fillhost.toml" '.ui.permission_mode')" '"auto"' "fill adds a missing sibling under a new table"
assert_eq "$(get "$T/fillhost.toml" '.cli.installer')" '"internal"' "fill keeps the installer's [cli] key"
assert_grep "fill keeps the host header comment" '# host header' "$T/fillhost.toml"
assert_grep_negative "fill does not copy the seed header" 'SEED HEADER' "$T/fillhost.toml"
cp "$T/fillhost.toml" "$T/fillonce.toml"
bash "$APPLY" fill "$T/fillhost.toml" "$T/seed.toml"
assert_eq "$(cmp -s "$T/fillonce.toml" "$T/fillhost.toml" && echo same || echo differ)" "same" "second fill changes nothing"

# --- failure modes leave the host untouched ---
printf 'not = [valid' > "$T/bad.toml"; cp "$T/bad.toml" "$T/bad.keep"
bash "$APPLY" merge "$T/bad.toml" "$T/frag.toml" >/dev/null 2>&1; rc=$?
assert_eq "$([ $rc -ne 0 ] && echo fail || echo ok)" "fail" "invalid host TOML -> non-zero"
assert_eq "$(cmp -s "$T/bad.toml" "$T/bad.keep" && echo same || echo changed)" "same" "invalid host file is untouched"
bash "$APPLY" merge "$T/host.toml" "$T/missing.toml" >/dev/null 2>&1; rc=$?
assert_eq "$([ $rc -ne 0 ] && echo fail || echo ok)" "fail" "missing fragment -> non-zero"
bash "$APPLY" bogus "$T/host.toml" "$T/frag.toml" >/dev/null 2>&1; rc=$?
assert_eq "$([ $rc -ne 0 ] && echo fail || echo ok)" "fail" "unknown mode -> non-zero"

# --- unset prunes the tables it emptied, but never a host table that merely is empty-adjacent ---
printf '[ui]\ntheme = "dark"\n[ui.status_line]\ntype = "command"\ncommand = "~/.grok/statusline.sh"\n[compat.claude]\nhooks = false\n[mine]\nx = 1\n' > "$T/p.toml"
bash "$APPLY" unset "$T/p.toml" "$T/hookfrag.toml"
assert_eq "$(get "$T/p.toml" '.ui.status_line // "pruned"')" '"pruned"' "unset prunes the emptied [ui.status_line]"
assert_eq "$(get "$T/p.toml" '.compat // "pruned"')" '"pruned"' "unset prunes the emptied [compat] chain"
assert_grep_negative "no bare [ui.status_line] header left" '^\[ui\.status_line\]' "$T/p.toml"
assert_eq "$(get "$T/p.toml" '.ui.theme')" '"dark"' "…while [ui] keeps its own keys"
assert_eq "$(get "$T/p.toml" '.mine.x')" '1' "…and unrelated tables survive"

# --- the prune is scoped to what unset emptied: an intentionally empty host table stays ---
printf '[plugins]\n[mcp_servers]\n[ui.status_line]\ntype = "command"\ncommand = "~/.grok/statusline.sh"\n[compat.claude]\nhooks = false\n' > "$T/q.toml"
bash "$APPLY" unset "$T/q.toml" "$T/hookfrag.toml"
assert_grep "an intentionally empty [plugins] survives unset" '^\[plugins\]' "$T/q.toml"
assert_grep "an intentionally empty [mcp_servers] survives unset" '^\[mcp_servers\]' "$T/q.toml"
assert_grep_negative "…while the emptied [ui.status_line] is pruned" '^\[ui\.status_line\]' "$T/q.toml"
assert_grep_negative "…and the emptied [compat.claude] is pruned" '^\[compat' "$T/q.toml"

_test_report
