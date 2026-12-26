#!/usr/bin/env bash
# privacy_rules.sh — the ONE rule set behind every privacy guard.
#
# Sourced (never executed) by:
#   ai/hooks/privacy_guard.sh        the agent PreToolUse hook (Claude / agy)
#   ai/githooks/pre-commit           the git index, whatever wrote it
#   ai/githooks/commit-msg           the commit message, -m or -F
#   ai/githooks/pre-push             the outgoing commits (this is what gss hits)
#
# One library so the agent-side and git-side layers cannot drift: a token the
# git hook refuses is exactly a token the agent hook refuses.
#
# API
#   privacy_scan <text> [context-dir]
#       Judges text. Prints "category<TAB>snippet" for the FIRST finding and
#       returns 2; returns 0 when clean. context-dir is where identity is
#       gathered from (the repo being written to), default $PWD.
#   privacy_identity_tokens [context-dir]
#       Prints the literal identity tokens in force, one per line. For
#       diagnostics ("why was this blocked?").
#
# Configuration (all optional), in $PRIVACY_GUARD_CONFIG_DIR, default
# ${XDG_CONFIG_HOME:-~/.config}/privacy_guard — LOCAL to the machine, never
# tracked:
#   identity   extra literal tokens to refuse, one per line (# comments ok):
#              an old handle, a project codename, a relative's name.
#   allow      tokens to NEVER refuse, one per line. The escape for a login
#              name that is also an ordinary word.
#
# Always exempt: a git trailer (Signed-off-by:, Co-authored-by:, any *-by:)
# carrying the CONFIGURED git user.email of the repo being judged — that address
# is already on every commit's author line. Trailers naming anyone else are not.
#
# Secrets: when `gitleaks` is on PATH its ruleset (~160 shapes, entropy-scored,
# maintained upstream) judges the text FIRST; our built-in shapes stay as the
# floor so a machine without the binary regresses to today, never to nothing.
#   gitleaks   "off" in this file, or PRIVACY_GUARD_GITLEAKS=0, disables it.
#              A <repo>/.gitleaks.toml is passed through when present.
#
# Time: every judged call is timed. PRIVACY_GUARD_BUDGET_MS (default 1500) —
# over it prints a SLOW warning (never a block) and every run is appended to
# PRIVACY_GUARD_TIMING_LOG (default ~/.local/state/privacy_guard/timing.log),
# summarised by `make hook-timing`. Security must not cost time silently.
#
# Portability: bash 3.2+ (no associative arrays, no mapfile, no ${v,,}), and
# only POSIX grep -E. Every helper is prefixed privacy_ so sourcing it into a
# hook cannot shadow anything.

# --- identity -------------------------------------------------------------------

privacy_config_dir() {
    printf '%s' "${PRIVACY_GUARD_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/privacy_guard}"
}

# privacy_file_tokens <file>: the non-comment, non-empty lines of a config file.
privacy_file_tokens() {
    [ -r "$1" ] || return 0
    grep -Ev '^[[:space:]]*(#|$)' "$1" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//'
}

# privacy_identity_tokens [context-dir]: every literal that names THIS person
# or THIS machine. Sources, in order: login name, home basename, short
# hostname, the git user.email of the context repo (whole address and the
# local part), and the identity file. Tokens shorter than 3 chars are dropped
# (they cannot be matched safely) and the allow file removes the rest.
privacy_identity_tokens() {
    local ctx="${1:-$PWD}" cfg tok email
    cfg="$(privacy_config_dir)"
    {
        printf '%s\n' "${USER:-$(id -un 2>/dev/null || true)}"
        [ -n "${HOME:-}" ] && basename "$HOME"
        printf '%s\n' "${HOSTNAME:-$(hostname 2>/dev/null || true)}" | cut -d. -f1
        email="$(git -C "$ctx" config user.email 2>/dev/null || true)"
        if [ -n "$email" ]; then
            printf '%s\n' "$email"
            printf '%s\n' "${email%%@*}"
        fi
        privacy_file_tokens "$cfg/identity"
    } | awk 'length($0) >= 3 && $0 != "localhost" && !seen[$0]++' \
      | privacy_drop_allowed "$cfg/allow"
}

# privacy_drop_allowed <allow-file>: filter stdin, removing allowlisted tokens
# (case-insensitive).
privacy_drop_allowed() {
    local allow="$1"
    if [ -r "$allow" ]; then
        grep -Fixv -f <(privacy_file_tokens "$allow") || true
    else
        cat
    fi
}

# privacy_allowed <token>: is this exact token allowlisted? Used by the rules
# that match by SHAPE (email) rather than by token.
privacy_allowed() {
    local allow
    allow="$(privacy_config_dir)/allow"
    [ -r "$allow" ] && privacy_file_tokens "$allow" | grep -Fixq -- "$1"
}

# --- matching helpers ----------------------------------------------------------

# Every grep that judges text takes -a: one byte that is not text would else
# make grep call the input binary and print no match.
#
# privacy_first <text> <ERE>: first case-insensitive match, for a readable
# deny message. `--` guards patterns that begin with '-' (a PEM header).
privacy_first() { printf '%s' "$1" | grep -aEio -- "$2" | head -n1; }

# privacy_hit <text> <ERE>: does text match (case-insensitive)?
privacy_hit() { printf '%s' "$1" | grep -aEiq -- "$2"; }

# privacy_escape <token>: make a literal safe inside an ERE.
privacy_escape() { printf '%s' "$1" | sed 's/[][\.|$(){}?+*^]/\\&/g'; }

# privacy_found <category> <snippet>: emit a finding. Callers `return 2`.
privacy_found() { printf '%s\t%s\n' "$1" "$2"; }

# privacy_mask <key ERE> <match>: the match with its value left out. A refused
# secret must not live on in the block log or in a transcript.
privacy_mask() { printf '%s' "$2" | sed -E "s#^($1).*#\\1(value hidden)#"; }

# --- what git would record or publish --------------------------------------------
# Shared by the git hooks and the agent hook, so both judge the same lines.

# privacy_added_lines: the ADDED lines of a diff on stdin, without their '+'.
# Only additions are judged: a leak already in history is not this change's
# doing. Headers are told from content by position, so an added line that
# itself begins with "++ " is kept. In a merge's combined diff (@@@) only lines
# that no parent has count.
privacy_added_lines() {
    LC_ALL=C tr -d '\000' | LC_ALL=C awk '
        /^diff /        { head = 1; next }
        /^@@+ /         { head = 0; match($0, /^@+/); n = RLENGTH - 1; plus = substr("++++++++++++++++", 1, n); next }
        !head && n && substr($0, 1, n) == plus { print substr($0, n + 1) }'
}

# The line that stands for text nobody could read. privacy_scan refuses it, so
# a failure anywhere in the readers below can never pass for "nothing found".
PRIVACY_UNREAD=$'\001privacy_guard: not read: '

# Secret shapes long and fixed enough that random bytes do not produce them.
PRIVACY_SECRET_SHAPES='-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----
(AKIA|ASIA)[0-9A-Z]{16}
ghp_[A-Za-z0-9]{30,}
github_pat_[A-Za-z0-9_]{20,}
gh[ousr]_[A-Za-z0-9]{30,}
glpat-[A-Za-z0-9_-]{20,}
xox[baprs]-[A-Za-z0-9-]{10,}
xapp-[0-9]-[A-Za-z0-9-]{10,}
hooks\.slack\.com/services/[A-Za-z0-9/]{20,}
AIza[0-9A-Za-z_-]{30,}
sk-ant-[A-Za-z0-9_-]{20,}
sk-(proj|svcacct|admin)-[A-Za-z0-9_-]{20,}
sk-[A-Za-z0-9]{40,}
sk_(live|test)_[A-Za-z0-9]{20,}
npm_[A-Za-z0-9]{36}
eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}'

# privacy_decode <raw file> <names>: the lines of a file worth judging. Text
# (UTF-8, UTF-16, or bytes that are mostly printable) comes out whole. From a
# real binary come only the printable runs that hold one of the names or a
# fixed secret shape: random bytes look like an address or a short word now
# and then, never like these.
privacy_decode() {
    local raw="$1" names="$2" all odd
    case "$(head -c 2 "$raw" | od -An -tx1 | tr -d ' \n')" in
        fffe|feff) iconv -f UTF-16 -t UTF-8 "$raw" > "$raw.text" 2>/dev/null || tr -d '\000' < "$raw" > "$raw.text" ;;
        *) tr -d '\000' < "$raw" > "$raw.text" ;;
    esac || return 1
    all="$(wc -c < "$raw.text")"
    odd="$(tr -d '[:print:][:space:]' < "$raw.text" | wc -c)"
    if [ "$((odd * 10))" -le "$((all * 3))" ] || iconv -f UTF-8 -t UTF-8 "$raw.text" > /dev/null 2>&1; then
        cat "$raw.text"
    else
        tr -c '[:print:]' '\n' < "$raw.text" > "$raw.runs" || return 1
        # a name may hold a non-ASCII letter, so its bytes stay in this search
        [ -z "$names" ] || tr -c '[:print:]\200-\377' '\n' < "$raw.text" | grep -aiF -- "$names"
        grep -aE -- "$PRIVACY_SECRET_SHAPES" "$raw.runs"
        return 0
    fi
}

# privacy_blob_text <ctx>: git prints no diff for a file it calls binary (one
# NUL byte near the start is enough), so read the file itself. stdin: git's
# --numstat -z records, with a commit id before each commit's (none: the
# index). Prints the lines that no parent's version of the file has. Runs in
# a subshell: the copies go away however it ends.
privacy_blob_text() (
    ctx="$1"; rev=""; tmp=""
    export LC_ALL=C
    trap '[ -z "$tmp" ] || rm -rf "$tmp"' EXIT
    trap 'exit 130' INT TERM HUP
    names="$({ privacy_identity_tokens "$ctx"; [ -z "${HOME:-}" ] || printf '%s\n' "/home/${HOME##*/}" "/Users/${HOME##*/}"; } | awk 'length($0) >= 5')"
    while IFS= read -r -d '' rec; do
        case "$rec" in
            *"	"*) name="${rec#*	*	}"; was="$name" ;;
            *) rev="${rec%% *}"; continue ;;
        esac
        # a rename: no name in the record, then the old and the new one
        [ -n "$name" ] || { IFS= read -r -d '' was; IFS= read -r -d '' name; }
        case "$rec" in "-	-	"*) ;; *) continue ;; esac
        if [ -z "$tmp" ]; then
            tmp="$(mktemp -d "${TMPDIR:-/tmp}/privacy_blob.XXXXXX" 2>/dev/null)" || { tmp=""; printf '%s%s\n' "$PRIVACY_UNREAD" "$name"; continue; }
        fi
        : > "$tmp/before"
        if [ -n "$rev" ]; then parents="$(git -C "$ctx" rev-parse "$rev^@" 2>/dev/null)"; else parents="HEAD $(git -C "$ctx" rev-parse -q --verify MERGE_HEAD 2>/dev/null)"; fi
        for p in $parents; do
            for n in "$was" "$name"; do
                git -C "$ctx" cat-file blob "$p:$n" > "$tmp/old" 2>/dev/null && privacy_decode "$tmp/old" "$names" >> "$tmp/before"
                [ "$was" != "$name" ] || break
            done
        done
        if git -C "$ctx" cat-file blob "${rev:-:0}:$name" > "$tmp/new" 2>/dev/null && privacy_decode "$tmp/new" "$names" > "$tmp/after"; then
            awk 'FILENAME == ARGV[1] { had[$0]; next } !($0 in had)' "$tmp/before" "$tmp/after"
        else
            printf '%s%s\n' "$PRIVACY_UNREAD" "$name"
        fi
    done
    exit 0
)

# privacy_staged_text <repo>: what a commit would add. T is a type change, a
# symlink turned into a file for one.
privacy_staged_text() (
    set -o pipefail
    git -C "$1" rev-parse --git-dir > /dev/null 2>&1 || exit 0
    added() { git -C "$repo" -c diff.relative=false diff --cached -U0 -M --no-color --no-ext-diff --no-textconv --diff-filter=ACMRT "$@" 2>/dev/null | privacy_added_lines; }
    repo="$1"
    if git -C "$repo" rev-parse -q --verify MERGE_HEAD > /dev/null 2>&1; then
        # Finishing a merge: a line counts when it is new to both branches.
        # --text: their version may be one git calls binary and shows no lines of.
        other="$(added --text MERGE_HEAD)" && added \
            | { printf '%s\n\001\n' "$other"; cat; } | LC_ALL=C awk '!mine && $0 == "\001" { mine = 1; next } !mine { new[$0]; next } $0 in new'
    else
        added
    fi || printf '%s%s\n' "$PRIVACY_UNREAD" "the staged changes"
    git -C "$1" -c diff.relative=false diff --cached --numstat -z -M --no-ext-diff --no-textconv --diff-filter=ACMRT 2>/dev/null \
        | privacy_blob_text "$1" || printf '%s%s\n' "$PRIVACY_UNREAD" "the staged files"
)

# privacy_outgoing_text <repo> <range...>: what pushing the range would publish.
privacy_outgoing_text() (
    set -o pipefail
    repo="$1"; shift
    git -C "$repo" -c diff.relative=false log -p --cc -U0 -M --no-color --no-ext-diff --no-textconv --format='%n%B' "$@" 2>/dev/null \
        | privacy_added_lines || printf '%s%s\n' "$PRIVACY_UNREAD" "the outgoing commits"
    git -C "$repo" rev-list "$@" 2>/dev/null \
        | git -C "$repo" -c diff.relative=false diff-tree --stdin -r -m --root --numstat -z -M --no-ext-diff --no-textconv --diff-filter=ACMRT 2>/dev/null \
        | privacy_blob_text "$repo" || printf '%s%s\n' "$PRIVACY_UNREAD" "the outgoing files"
    git -C "$repo" log --no-color --format='%B' "$@" 2>/dev/null
)

# --- gitleaks ------------------------------------------------------------------
privacy_gitleaks_enabled() {
    [ "${PRIVACY_GUARD_GITLEAKS:-1}" != "0" ] || return 1
    local f; f="$(privacy_config_dir)/gitleaks"
    if [ -f "$f" ] && grep -Eiq '^[[:space:]]*(off|false|0)[[:space:]]*$' "$f"; then return 1; fi
    command -v gitleaks >/dev/null 2>&1
}

# privacy_gitleaks_scan <text> <ctx>: prints "RuleID" and returns 2 on a finding,
# 0 when clean. Errors (binary broken, unknown flags) return 1 and are reported
# on stderr; the caller falls through to the built-in shapes — never to nothing.
privacy_gitleaks_scan() {
    local text="$1" ctx="$2" root cfg="" rep err rc rule
    root="$(git -C "$ctx" rev-parse --show-toplevel 2>/dev/null || true)"
    [ -n "$root" ] && [ -f "$root/.gitleaks.toml" ] && cfg="$root/.gitleaks.toml"
    rep="$(mktemp "${TMPDIR:-/tmp}/privacy_gl.XXXXXX")"; err="$rep.err"
    # 8.19+ has `gitleaks stdin`; older releases spell it `detect --pipe`.
    # shellcheck disable=SC2086 # $cfg is either empty or a single path
    printf '%s\n' "$text" | gitleaks stdin --no-banner --redact --exit-code 2 \
        --report-format json --report-path "$rep" ${cfg:+-c "$cfg"} >/dev/null 2>"$err"
    rc=$?
    if [ "$rc" -eq 1 ] && grep -qi 'unknown command' "$err"; then
        # shellcheck disable=SC2086
        printf '%s\n' "$text" | gitleaks detect --pipe --no-banner --redact --exit-code 2 \
            --report-format json --report-path "$rep" ${cfg:+-c "$cfg"} >/dev/null 2>"$err"
        rc=$?
    fi
    case "$rc" in
        0) rm -f "$rep" "$err"; return 0 ;;
        2) rule="$(grep -o '"RuleID":[[:space:]]*"[^"]*"' "$rep" 2>/dev/null | head -n1 | sed 's/.*"\([^"]*\)"$/\1/')"
           rm -f "$rep" "$err"; printf '%s' "${rule:-unknown-rule}"; return 2 ;;
        *) printf 'privacy_guard: gitleaks failed (exit %s): %s — using built-in secret shapes only\n' \
               "$rc" "$(head -n1 "$err" 2>/dev/null)" >&2
           rm -f "$rep" "$err"; return 1 ;;
    esac
}

# --- timing --------------------------------------------------------------------
# privacy_now_ms: bash 5 has EPOCHREALTIME; GNU date has %N; BSD date has neither
# (it prints a literal N) and falls back to whole seconds.
privacy_now_ms() {
    local n
    if [ -n "${EPOCHREALTIME:-}" ]; then n="${EPOCHREALTIME/./}"; printf '%s' "${n%???}"; return; fi
    n="$(date +%s%N 2>/dev/null)" # portability-ok: guarded — a literal N (BSD date) drops to whole seconds below
    case "$n" in
        *N*|"") printf '%s000' "$(date +%s)" ;;
        *)      printf '%s' "$((n / 1000000))" ;;
    esac
}

privacy_timing_log() { printf '%s' "${PRIVACY_GUARD_TIMING_LOG:-${XDG_STATE_HOME:-$HOME/.local/state}/privacy_guard/timing.log}"; }

# privacy_timing <name> <start_ms> <bytes>: append a line to the timing log;
# returns 1 (after a SLOW warning on stderr) when over PRIVACY_GUARD_BUDGET_MS.
privacy_timing() {
    local name="$1" start="$2" bytes="$3" now ms budget log gl=off
    now="$(privacy_now_ms)"; ms=$((now - start)); [ "$ms" -ge 0 ] || ms=0
    budget="${PRIVACY_GUARD_BUDGET_MS:-1500}"
    privacy_gitleaks_enabled && gl=on
    log="$(privacy_timing_log)"
    if mkdir -p "$(dirname "$log")" 2>/dev/null; then
        printf '%s\t%s\t%s\t%s\tgitleaks=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$name" "$ms" "$bytes" "$gl" >> "$log" 2>/dev/null
        # keep the log bounded: past 4000 lines, keep the newest 2000
        if [ "$(wc -l < "$log" 2>/dev/null || echo 0)" -gt 4000 ]; then
            tail -n 2000 "$log" > "$log.tmp" 2>/dev/null && mv "$log.tmp" "$log"
        fi
    fi
    if [ "$ms" -gt "$budget" ]; then
        printf 'privacy_guard: SLOW — %s took %sms (budget %sms; %s bytes judged; gitleaks %s). Investigate: make hook-timing  (log: %s)\n' \
            "$name" "$ms" "$budget" "$bytes" "$gl" "$log" >&2
        return 1
    fi
    return 0
}

# --- the rules -----------------------------------------------------------------

# privacy_scan <text> [context-dir]
privacy_scan() {
    local text="$1" ctx="${2:-$PWD}"
    [ -n "$text" ] || return 0
    # Judge bytes, not characters: in a UTF-8 locale a class such as
    # [^A-Za-z0-9] never matches an invalid byte, so a leak right beside one
    # would pass, and BSD sed stops at it.
    local -x LC_ALL=C

    # Text a reader could not get at is refused, never taken for clean.
    case "$text" in *"$PRIVACY_UNREAD"*)
        privacy_found "A file could not be read, so it was not judged" "$(printf '%s' "$text" | grep -aF -- "$PRIVACY_UNREAD" | head -n1 | cut -c2-)"
        return 2 ;;
    esac

    # Trailers ("Signed-off-by: Name <addr>", "Co-authored-by: …") are where git
    # identity is SUPPOSED to appear, and the author field already publishes the
    # configured address on every commit. A *-by: trailer carrying the
    # configured user.email is therefore no leak: it is cut out before judging,
    # wherever it sits (a message line, or inside -m "…" on a command line).
    # Only the trailer itself goes — the name part may not carry a path, URL or
    # address — so anything else on the line is still judged, and a trailer
    # naming anyone ELSE is judged like any other text.
    local gitmail
    gitmail="$(git -C "$ctx" config user.email 2>/dev/null || true)"
    if [ -n "$gitmail" ]; then
        local stripped
        # A failed sed must never leave less to judge than there was.
        stripped="$(printf '%s\n' "$text" | sed -E "s|[A-Za-z][A-Za-z-]*-[Bb][Yy]:[[:space:]]*[^<>/:@]*<$(privacy_escape "$gitmail")>||g")" && text="$stripped"
        [ -n "$(printf '%s' "$text" | tr -d '[:space:]')" ] || return 0
    fi

    # Rule A — Windows / WSL user-home paths: C:\Users\<name>, /mnt/c/Users/<name>.
    # Placeholders (Users\<user>, Users\%USERNAME%, Users\${USER}) do not match:
    # the trailing class excludes '<', '%' and '$'.
    local win='(/mnt/[a-z]/|[a-z]:[\\/])users[\\/]+[a-z0-9._-]+'
    if privacy_hit "$text" "$win"; then
        privacy_found "Windows/WSL user-home path leaks the account name (use \$HOME / a variable)" "$(privacy_first "$text" "$win")"
        return 2
    fi

    # Rule B — this host's real Unix home path. The REAL basename only, so
    # /home/linuxbrew, /Users/Shared and CI's /home/runner do not trip it.
    local homebase=""
    [ -n "${HOME:-}" ] && homebase="$(basename "$HOME")"
    if [ -n "$homebase" ] && ! privacy_allowed "$homebase"; then
        local unix
        unix="/(home|users)/$(privacy_escape "$homebase")([/\"' ]|$)"
        if privacy_hit "$text" "$unix"; then
            privacy_found "Absolute home path leaks the account name (use \$HOME or ~)" "$(privacy_first "$text" "/(home|users)/$(privacy_escape "$homebase")")"
            return 2
        fi
    fi

    # Rule C — identity tokens, two shapes each:
    #   whole word   "deployed by alice"          (the original rule)
    #   prefix       "alicegigabyte", "aliceboxpi" (a fleet hostname that
    #                extends the login name — the shape the original missed)
    # The prefix shape needs 5+ chars or every short login name matches
    # ordinary words. The VALUE is matched, never "$USER", so ${USER} stays legal.
    local tok esc label user host
    user="${USER:-$(id -un 2>/dev/null || true)}"
    host="$(printf '%s' "${HOSTNAME:-$(hostname 2>/dev/null || true)}" | cut -d. -f1)"
    while IFS= read -r tok; do
        [ -n "$tok" ] || continue
        esc="$(privacy_escape "$tok")"
        case "$tok" in
            "$user") label="Login username appears verbatim (use \${USER} or <user>)" ;;
            "$host") label="Hostname/computer name appears verbatim (use a <host> placeholder)" ;;
            *@*)     label="Your email address appears verbatim (use <email> or a role address)" ;;
            *)       label="Identity token \"$tok\" appears verbatim (use a placeholder)" ;;
        esac
        if privacy_hit "$text" "(^|[^A-Za-z0-9_\$\{@.-])${esc}([^A-Za-z0-9_@.-]|$)"; then
            privacy_found "$label" "$tok"
            return 2
        fi
        if [ "${#tok}" -ge 5 ] && privacy_hit "$text" "(^|[^A-Za-z0-9_\$\{@.-])${esc}[a-z0-9]+([^A-Za-z0-9_@.-]|$)"; then
            privacy_found "${label%% appears*} appears as a prefix of \"$(privacy_first "$text" "${esc}[a-z0-9]+")\" (use a placeholder)" "$tok"
            return 2
        fi
    done <<EOF
$(privacy_identity_tokens "$ctx")
EOF

    # Rule E — ANY email address is somebody's identity, not just yours.
    # Exempt: placeholder local parts (<user>, user, you, me, name, test,
    # noreply) and a variable in the local-part slot ($USER@…, %USERNAME%@…).
    # Angle brackets are NOT a placeholder: "<bob@corp.example>" is an address.
    local mail='[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}'
    # EVERY address is judged: a placeholder must not hide a real one after it.
    local addr
    while IFS= read -r addr; do
        [ -n "$addr" ] || continue
        if ! privacy_allowed "$addr" && ! privacy_hit "$text" "[\$%{]$(privacy_escape "$addr")"; then
            privacy_found "An email address appears verbatim (use <email> or a role address)" "$addr"
            return 2
        fi
    done <<EOF
$(printf '%s' "$text" | grep -aEio -- "$mail" | sort -u \
    | grep -aEiv '^(user|you|me|name|test|example|noreply|no-reply|someone|admin|root|git|bot)@')
EOF

    # Rule D — secrets. gitleaks first when available (the broad, maintained
    # ruleset), then our built-in high-confidence shapes as the floor.
    local rule
    if privacy_gitleaks_enabled; then
        rule="$(privacy_gitleaks_scan "$text" "$ctx")"
        if [ $? -eq 2 ]; then
            privacy_found "gitleaks rule \"$rule\" matched — looks like a secret/credential (store it in a secret manager, reference a variable)" "$rule"
            return 2
        fi
    fi
    if printf '%s' "$text" | grep -aEq -- "$PRIVACY_SECRET_SHAPES"; then
        privacy_found "Looks like a hard-coded secret/credential (store it in a secret manager, reference a variable)" "$(printf '%s' "$text" | grep -aEo -- "$PRIVACY_SECRET_SHAPES" | head -n1 | cut -c1-12)…"
        return 2
    fi

    # Credentials inside a URL: scheme://user:password@host. Placeholders and
    # variables in the password slot are fine.
    local urlcred='[a-z][a-z0-9+.-]*://[^/:@[:space:]]+:[^/@[:space:]]{3,}@'
    local cred
    cred="$(printf '%s' "$text" | grep -aEio -- "$urlcred" \
        | grep -aEiv '(redact|changeme|example|password|placeholder|xxx|\*\*\*|<|\$|%)' | head -n1)"
    if [ -n "$cred" ]; then
        privacy_found "A URL carries an inline password (reference a variable or secret store)" "$(privacy_mask '[^:]*://' "$cred")"
        return 2
    fi

    # Heuristic: password|secret|token|api_key|access_key = <real value>,
    # excluding variables ($X, ${X}), placeholders (<...>, %...%) and masks.
    # In valid UTF-8 the value is counted in characters (continuation bytes
    # don't count), so a short non-ASCII word is not taken for a credential.
    # Any other text is counted in bytes: there those bytes are characters.
    local key='([Cc][Ll][Ii][Ee][Nn][Tt][_-]?[Ss][Ee][Cc][Rr][Ee][Tt]|[Aa][Cc][Cc][Ee][Ss][Ss][_-]?[Kk][Ee][Yy]|[Aa][Pp][Ii][_-]?[Kk][Ee][Yy]|[Pp][Aa][Ss][Ss][Ww][Oo][Rr][Dd]|[Pp][Aa][Ss][Ss][Ww][Dd]|[Ss][Ee][Cc][Rr][Ee][Tt]|[Tt][Oo][Kk][Ee][Nn])'
    local cont='' value="[^[:space:]\"'<\$%*]{6,}"
    if printf '%s' "$text" | iconv -f UTF-8 -t UTF-8 >/dev/null 2>&1; then
        cont=$'\x80-\xbf'
        value="([^[:space:]\"'<\$%*$cont][$cont]*){6,}"
    fi
    local assign="${key}[\"']?[[:space:]]*[:=][[:space:]]*[\"']?$value"
    # One exact phrase is prose, not a credential: the health address /readyz
    # after a lone "token" (operator, 2026-12-26). It is cut out before the
    # match, and only when a space or the line's end follows it, so nothing
    # longer, different or attached to another value is exempt.
    local prose cand
    prose="$(printf '%s\n' "$text" | sed -E "s#(^|[[:space:]])[Tt][Oo][Kk][Ee][Nn]:[[:space:]]*/readyz([[:space:]]|\$)#\1\2#g")" || prose="$text"
    # EVERY match is judged, and once more with a line break before each
    # keyword, so that a placeholder never hides a real value after it.
    cand="$({ printf '%s\n' "$prose"; printf '%s\n' "$prose" | sed -E "s#$key#\\
\1#g"; } | grep -aEo -- "$assign" \
        | grep -aEiv '(redact|changeme|example|your[-_]|placeholder|xxxx+|\*\*\*|<.+>|\$\{?[A-Za-z_])' | head -n1)"
    if [ -n "$cand" ]; then
        privacy_found "Possible hard-coded credential assignment (reference a variable or secret store)" "$(privacy_mask "${key}[\"']?[[:space:]]*[:=]" "$cand")"
        return 2
    fi

    return 0
}
