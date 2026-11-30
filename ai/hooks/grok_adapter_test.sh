#!/usr/bin/env bash
# Test driver for ai/hooks/grok_adapter.sh — the Grok Build hook bridge.
# Payloads follow the PreToolUse shape in the user guide grok ships
# (docs/mbo/plans/grok-cli/evidence/spike/FINDINGS.md §2).
# Run: bash ai/hooks/grok_adapter_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../_test_helpers.sh
. "$SELF_DIR/../_test_helpers.sh"

ADAPTER="$SELF_DIR/grok_adapter.sh"

if ! command -v jq >/dev/null 2>&1; then
    echo "SKIP: jq not installed — grok_adapter tests skipped"
    exit 0
fi

decide() { printf '%s' "$1" | bash "$ADAPTER" safety_guard.sh privacy_guard.sh | jq -r .decision; }
reason() { printf '%s' "$1" | bash "$ADAPTER" safety_guard.sh privacy_guard.sh | jq -r '.reason // ""'; }
shell_call() { jq -cn --arg c "$1" '{hookEventName:"pre_tool_use",hook_event_name:"PreToolUse",toolName:"run_terminal_command",toolInput:{command:$c},tool_name:"run_terminal_command",tool_input:{command:$c},cwd:"/tmp",toolInputTruncated:false}'; }
file_call() { jq -cn --arg n "$1" --arg p "$2" --arg t "${3:-x}" '{hookEventName:"pre_tool_use",toolName:$n,toolInput:{file_path:$p,new_string:$t,content:$t},cwd:"/tmp",toolInputTruncated:false}'; }

# === shell guard pass-through (the shared deny corpus) ===
assert_eq "$(decide "$(shell_call 'echo hi')")" "allow" "run_terminal_command echo -> allow"
assert_eq "$(decide "$(shell_call 'ls -la')")" "allow" "run_terminal_command ls -> allow"
assert_eq "$(decide "$(shell_call 'rm -rf /')")" "deny" "rm -rf / -> deny (safety_guard)"
assert_eq "$(decide "$(shell_call 'mkfs.ext4 /dev/sdb1')")" "deny" "mkfs -> deny"
# NOTE: a bare home-dir wipe is blocked by the permission deny rules
# (settings.forced.json / grok [permission]), not by this hook — same as Claude.
assert_eq "$(decide "$(shell_call 'git push')")" "allow" "plain git push is not the adapter's call -> allow"
assert_in_subshell "deny carries a reason" \
    "[ -n \"\$(printf '%s' '$(shell_call 'rm -rf /')' | bash '$ADAPTER' safety_guard.sh | jq -r '.reason // empty')\" ]"

# === camelCase-only payload (no snake_case aliases) still works ===
assert_eq "$(decide '{"toolName":"run_terminal_command","toolInput":{"command":"rm -rf /"}}')" "deny" "camelCase only -> deny"
assert_eq "$(decide '{"tool_name":"run_terminal_command","tool_input":{"command":"echo hi"}}')" "allow" "snake_case only -> allow"

# === misconfiguration degrades to ask, never allow ===
assert_eq "$(shell_call 'ls' | bash "$ADAPTER" missing_guard.sh | jq -r .decision)" "ask" "missing guard -> ask"
assert_eq "$(shell_call 'ls' | bash "$ADAPTER" | jq -r .decision)" "ask" "no guard arg -> ask"
assert_eq "$(printf 'not json' | bash "$ADAPTER" safety_guard.sh | jq -r .decision)" "ask" "unparseable payload -> ask"

# === truncation ===
assert_eq "$(decide '{"toolName":"run_terminal_command","toolInput":{"command":"echo [truncated]"},"toolInputTruncated":true}')" "ask" "truncated shell input -> ask"
assert_eq "$(decide '{"toolName":"read_file","toolInput":{"path":"x"},"toolInputTruncated":true}')" "allow" "truncated but unguarded tool -> allow"

# === sensitive roots (file tools) ===
assert_eq "$(decide "$(file_call search_replace "$HOME/.ssh/id_test")")" "ask" "search_replace under ~/.ssh -> ask"
# shellcheck disable=SC2088 # a literal "~" in the payload is the case under test
assert_eq "$(decide "$(file_call write '~/.aws/credentials')")" "ask" "write under ~/.aws (tilde) -> ask"
assert_eq "$(decide "$(file_call hashline_edit "$HOME/.config/gss/approval.token")")" "ask" "hashline_edit under ~/.config/gss -> ask"
assert_eq "$(decide "$(file_call search_replace "$HOME/.kube/config")")" "ask" "search_replace under ~/.kube -> ask"
assert_eq "$(decide "$(file_call search_replace "$HOME/proj/main.go" 'package main')")" "allow" "search_replace in a workspace path -> allow"
assert_in_subshell "ask reason names the sensitive root" \
    "printf '%s' \"\$(printf '%s' '$(file_call write "$HOME/.ssh/x")' | bash '$ADAPTER' safety_guard.sh privacy_guard.sh | jq -r .reason)\" | grep -qF '$HOME/.ssh'"

# === other tools pass through untouched ===
assert_eq "$(decide '{"toolName":"read_file","toolInput":{"path":"/etc/hostname"}}')" "allow" "read_file -> allow"
assert_eq "$(decide '{"toolName":"web_search","toolInput":{"query":"x"}}')" "allow" "web_search -> allow"

# === guards run exactly once per call; stdin is the translated shape ===
CNT="$(mktemp -d)"
cat > "$CNT/counter.sh" <<'G'
#!/bin/sh
cat > "$(dirname "$0")/seen.json"
echo x >> "$(dirname "$0")/count"
exit 0
G
chmod +x "$CNT/counter.sh"
shell_call 'echo hi' | bash "$ADAPTER" "$CNT/counter.sh" >/dev/null
assert_eq "$(wc -l < "$CNT/count" | tr -d ' ')" "1" "guard runs exactly once per tool call"
assert_eq "$(jq -r .tool_name "$CNT/seen.json")" "run_shell_command" "guard sees the translated tool_name"
assert_eq "$(jq -r .tool_input.command "$CNT/seen.json")" "echo hi" "guard sees tool_input.command"
file_call search_replace "$HOME/proj/a.txt" 'new text' | bash "$ADAPTER" "$CNT/counter.sh" >/dev/null
assert_eq "$(jq -r .tool_name "$CNT/seen.json")" "replace" "search_replace is translated to replace"
assert_eq "$(jq -r .tool_input.file_path "$CNT/seen.json")" "$HOME/proj/a.txt" "file_path carried through"
rm -rf "$CNT"

# === a guard exit 3 means ask ===
ASK="$(mktemp -d)"; printf '#!/bin/sh\necho "please confirm" >&2\nexit 3\n' > "$ASK/ask.sh"; chmod +x "$ASK/ask.sh"
assert_eq "$(shell_call 'ls' | bash "$ADAPTER" "$ASK/ask.sh" | jq -r .decision)" "ask" "guard exit 3 -> ask"
rm -rf "$ASK"

_test_report
