#!/usr/bin/env bash
# grok_adapter.sh — run the shared guards for Grok Build PreToolUse hooks.
#
# Grok (xAI `grok`) hooks are close to Claude's: stdin is one JSON line that
# carries BOTH camelCase (`toolName`, `toolInput`) and Claude snake_case
# (`tool_name`, `tool_input`) keys, and exit 2 denies. What differs is the tool
# NAMES — grok says `run_terminal_command` / `search_replace` / `write`, while
# safety_guard.sh and privacy_guard.sh key on Bash|run_shell_command and
# Write|Edit|write_file|replace — so this adapter translates the payload once
# and runs every guard off it:
#
#   guards.json:  grok_adapter.sh safety_guard.sh privacy_guard.sh
#
# Guard arguments without a "/" resolve beside this script (the installer
# copies adapter + guards side by side into ~/.grok/hooks/).
#
# Verdicts are printed as grok JSON on stdout, exit 0:
#   {"decision":"allow"|"deny"|"ask","reason":...}
# A grok `allow` only means "not blocked" — it never auto-approves a call the
# user would otherwise be asked about, so unlike the agy adapter this one does
# not widen permissions. Misconfiguration (no jq, missing guard, unreadable
# payload) degrades to "ask", never to silent allow; the wiring also sets
# "failClosed": true so a crash or timeout denies.
#
# Truncation: grok cuts long tool-input strings and sets toolInputTruncated.
# A guard cannot judge text it cannot see, so a truncated shell/file call is
# answered "ask".
#
# Sensitive roots: a file tool aimed under ~/.ssh ~/.aws ~/.gnupg ~/.config/gss
# ~/.kube ~/.docker is answered "ask" (the stand-in for Claude's DirectoryAdded
# dir_added_guard.sh; grok has no directory event).
#
# Tool-input keys for search_replace/write are not documented, so the file path
# is read from the first of file_path/path/target_file/TargetFile and the new
# text is every other string anywhere in the input, nested arrays included (a
# superset, never a subset). Relative paths are resolved against the call's cwd.
#
# Dependencies: jq, bash 3.2+

set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"

verdict() {
    local decision="$1" reason="${2:-}"
    if command -v jq >/dev/null 2>&1; then
        jq -cn --arg d "$decision" --arg r "$reason" \
            'if $r == "" then {decision: $d} else {decision: $d, reason: $r} end'
    else
        printf '{"decision": "%s"}\n' "$decision"
    fi
    exit 0
}

if [ "$#" -lt 1 ]; then
    verdict ask "grok_adapter: no guard argument configured (check guards.json)"
fi

if ! command -v jq >/dev/null 2>&1; then
    verdict ask "grok_adapter: jq not installed; guards cannot run"
fi

GUARDS=()
for g in "$@"; do
    case "$g" in
        */*) ;;
        *) g="$SELF_DIR/$g" ;;
    esac
    if [ ! -x "$g" ]; then
        verdict ask "grok_adapter: guard not found or not executable: $g"
    fi
    GUARDS+=("$g")
done

PAYLOAD="$(cat)"

TRANSLATED="$(printf '%s' "$PAYLOAD" | jq -c '
  (.toolName // .tool_name // "") as $n |
  (.toolInput // .tool_input // {}) as $i |
  ([$i.file_path, $i.path, $i.target_file, $i.TargetFile] | map(select(type == "string" and . != "")) | .[0] // "") as $fp |
  ([$i | to_entries[] | select(.key != "file_path" and .key != "path" and .key != "target_file" and .key != "TargetFile") | .value | .. | strings] | join("\n")) as $text |
  {truncated: (.toolInputTruncated // false),
   cwd: (.cwd // ""),
   call:
    (if $n == "run_terminal_command" or $n == "Bash" then
       {tool_name: "run_shell_command", tool_input: {command: ($i.command // "")}}
     elif $n == "write" or $n == "Write" then
       {tool_name: "write_file", tool_input: {file_path: $fp, content: ($i.content // $i.contents // $text)}}
     elif ($n == "search_replace" or $n == "hashline_edit" or $n == "Edit" or $n == "MultiEdit" or $n == "NotebookEdit") then
       {tool_name: "replace", tool_input: {file_path: $fp, new_string: $text}}
     else
       {tool_name: $n, tool_input: $i}
     end)}' 2>/dev/null)"

if [ -z "$TRANSLATED" ]; then
    verdict ask "grok_adapter: could not parse hook payload"
fi

CALL="$(printf '%s' "$TRANSLATED" | jq -c '.call + (if .cwd != "" then {cwd: .cwd} else {} end)')"
TOOL="$(printf '%s' "$CALL" | jq -r '.tool_name')"
GUARDED=0
case "$TOOL" in run_shell_command|write_file|replace) GUARDED=1 ;; esac

if [ "$GUARDED" -eq 1 ] && [ "$(printf '%s' "$TRANSLATED" | jq -r '.truncated')" = "true" ]; then
    verdict ask "grok_adapter: the tool input was truncated by grok, so the guards cannot judge all of it — confirm"
fi

ASK_REASON=""
for guard in "${GUARDS[@]}"; do
    REASON="$(printf '%s' "$CALL" | "$guard" 2>&1 >/dev/null)"
    GUARD_EXIT=$?
    if [ "$GUARD_EXIT" -eq 2 ]; then
        verdict deny "${REASON:-Blocked by $(basename "$guard")}"
    elif [ "$GUARD_EXIT" -eq 3 ] && [ -z "$ASK_REASON" ]; then
        ASK_REASON="${REASON:-$(basename "$guard") requests confirmation}"
    elif [ "$GUARD_EXIT" -ne 0 ] && [ -z "$ASK_REASON" ]; then
        # A guard that crashed (1, 127, killed...) has not judged anything: never
        # fall through to allow.
        ASK_REASON="$(basename "$guard") failed (exit $GUARD_EXIT) and could not judge this call${REASON:+: $REASON}"
    fi
done
[ -n "$ASK_REASON" ] && verdict ask "$ASK_REASON"

if [ "$TOOL" = "write_file" ] || [ "$TOOL" = "replace" ]; then
    FILE_PATH="$(printf '%s' "$CALL" | jq -r '.tool_input.file_path // empty')"
    # grok's edit-tool input keys are not documented. A file tool whose path we could
    # not read has NOT been checked against the sensitive roots — and this check is the
    # only one for them — so it is never allowed through silently.
    if [ -z "$FILE_PATH" ]; then
        verdict ask "grok_adapter: could not find the target path in this $TOOL call (unrecognised input keys), so the sensitive-path check could not run — confirm"
    fi
    if [ -n "$FILE_PATH" ]; then
        # shellcheck disable=SC2088  # matching a literal "~" in the payload string
        case "$FILE_PATH" in
            "~"|"~/"*) FILE_PATH="${HOME}${FILE_PATH#\~}" ;;
        esac
        FILE_PATH="${FILE_PATH%/}"
        # A relative path is relative to the call's cwd; then collapse "." and ".."
        # lexically so ../.ssh/x and $HOME/proj/../.ssh/x are judged as what they are.
        case "$FILE_PATH" in
            /*) ;;
            *)
                CWD_P="$(printf '%s' "$CALL" | jq -r '.cwd // empty')"
                # A relative path with no cwd cannot be resolved: do not guess "/<path>".
                [ -n "$CWD_P" ] || verdict ask "grok_adapter: relative path '$FILE_PATH' with no cwd in the payload, so the sensitive-path check could not run — confirm"
                FILE_PATH="$CWD_P/$FILE_PATH" ;;
        esac
        FILE_PATH="$(printf '%s' "$FILE_PATH" | awk -F/ '{
            n = 0
            for (i = 1; i <= NF; i++) {
                if ($i == "" || $i == ".") continue
                if ($i == "..") { if (n > 0) n--; continue }
                parts[++n] = $i
            }
            out = ""
            for (i = 1; i <= n; i++) out = out "/" parts[i]
            print (out == "" ? "/" : out)
        }')"
        for sensitive_root in "$HOME/.ssh" "$HOME/.aws" "$HOME/.gnupg" "$HOME/.config/gss" "$HOME/.kube" "$HOME/.docker"; do
            if [ "$FILE_PATH" = "$sensitive_root" ] || case "$FILE_PATH" in "$sensitive_root"/*) true ;; *) false ;; esac; then
                verdict ask "grok_adapter: $FILE_PATH is under the sensitive path $sensitive_root (credentials / security config) — confirm before writing; never copy key or token contents into the conversation, commits, or PRs"
            fi
        done
    fi
fi
verdict allow
