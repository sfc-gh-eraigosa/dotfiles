#!/bin/bash
# Test driver for ai/grok/aliases.sh — the grok() wrapper and grok-config.
# Run: bash ai/grok/aliases_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../_test_helpers.sh
. "${SELF_DIR}/../_test_helpers.sh"

ALIASES="${SELF_DIR}/aliases.sh"

assert_file_exists "$ALIASES" "ai/grok/aliases.sh exists"
assert_exit_code 0 "ai/grok/aliases.sh parses with bash -n" bash -n "$ALIASES"
assert_grep_negative "no underscore-prefixed helper functions (shell-snapshot safe)" '^_[a-zA-Z_]+\(\)[[:space:]]*\{' "$ALIASES"
assert_grep "grok() defined" '^grok\(\)[[:space:]]*\{' "$ALIASES"
assert_in_subshell "grok and grok-config defined after sourcing" \
    ". '$ALIASES' && type grok >/dev/null 2>&1 && type grok-config >/dev/null 2>&1"
assert_in_subshell "grok body calls 'command grok' (avoids recursion)" \
    ". '$ALIASES' && declare -f grok | grep -q 'command grok'"

# === launch flags: the yolo sentinel ===
sb='H=$(mktemp -d); export HOME="$H" XDG_CONFIG_HOME="$H/cfg"; . '"'$ALIASES'"';'
assert_in_subshell "no sentinel -> no flags" \
    "$sb grok_launch_flags tty 'fix bug'; [ \${#GROK_LAUNCH_FLAGS[@]} -eq 0 ]"
assert_in_subshell "yolo on -> --always-approve" \
    "$sb grok-config yolo on >/dev/null; grok_launch_flags tty 'fix bug'; [ \"\${GROK_LAUNCH_FLAGS[*]}\" = '--always-approve' ]"
assert_in_subshell "yolo applies to print mode too" \
    "$sb grok-config yolo on >/dev/null; grok_launch_flags other -p 'x'; [ \"\${GROK_LAUNCH_FLAGS[*]}\" = '--always-approve' ]"
assert_in_subshell "yolo off removes the sentinel" \
    "$sb grok-config yolo on >/dev/null; grok-config yolo off >/dev/null; grok_launch_flags tty x; [ \${#GROK_LAUNCH_FLAGS[@]} -eq 0 ]"
assert_in_subshell "config lives under XDG_CONFIG_HOME/grok, not ~/.grok" \
    "$sb grok-config yolo on >/dev/null; [ -f \"\$H/cfg/grok/yolo.enabled\" ] && [ ! -e \"\$H/.grok\" ]"
assert_exit_code 2 "grok-config yolo with a bad arg exits 2" \
    bash -c "H=\$(mktemp -d); export HOME=\$H XDG_CONFIG_HOME=\$H/cfg; . '$ALIASES'; grok-config yolo maybe 2>/dev/null"
assert_exit_code 2 "grok-config unknown subcommand exits 2" \
    bash -c "H=\$(mktemp -d); export HOME=\$H XDG_CONFIG_HOME=\$H/cfg; . '$ALIASES'; grok-config bogus 2>/dev/null"
assert_in_subshell "status shows the state" \
    "$sb grok-config | grep -q 'yolo    OFF'; grok-config yolo on >/dev/null; grok-config status | grep -q 'yolo    ON'"

# === doctor ===
fake() { # fake <dir> <script-body>
    mkdir -p "$1"; printf '#!/bin/sh\n%s\n' "$2" > "$1/grok"; chmod +x "$1/grok"
}
db='H=$(mktemp -d); export HOME="$H" XDG_CONFIG_HOME="$H/cfg"; . '"'$ALIASES'"'; fake() { mkdir -p "$1"; printf "#!/bin/sh\n%s\n" "$2" > "$1/grok"; chmod +x "$1/grok"; };'
assert_in_subshell "doctor: healthy single binary -> rc 0, notes sign-in + guards" \
    "$db fake \"\$H/a\" 'echo \"grok 1.0.92 (abc)\"'; export PATH=\"\$H/a:/usr/bin:/bin\"; out=\$(grok-config doctor); rc=\$?; [ \$rc -eq 0 ] && printf '%s' \"\$out\" | grep -q 'not signed in' && printf '%s' \"\$out\" | grep -q 'guard hooks are not wired'"
assert_in_subshell "doctor: signed in + guards present -> says so" \
    "$db fake \"\$H/a\" 'echo \"grok 1.0.92 (abc)\"'; export PATH=\"\$H/a:/usr/bin:/bin\"; mkdir -p \"\$H/.grok/hooks\"; echo '{}' > \"\$H/.grok/auth.json\"; echo '{}' > \"\$H/.grok/hooks/guards.json\"; out=\$(grok-config doctor); printf '%s' \"\$out\" | grep -q 'credentials present' && printf '%s' \"\$out\" | grep -q 'guards.json present'"
assert_in_subshell "doctor: empty binary -> rc 1 (truncated install)" \
    "$db mkdir -p \"\$H/a\"; : > \"\$H/a/grok\"; chmod +x \"\$H/a/grok\"; export PATH=\"\$H/a:/usr/bin:/bin\"; out=\$(grok-config doctor); rc=\$?; [ \$rc -eq 1 ] && printf '%s' \"\$out\" | grep -q 'EMPTY'"
assert_in_subshell "doctor: exits 0 but prints no version -> rc 1" \
    "$db fake \"\$H/a\" 'exit 0'; export PATH=\"\$H/a:/usr/bin:/bin\"; out=\$(grok-config doctor); rc=\$?; [ \$rc -eq 1 ] && printf '%s' \"\$out\" | grep -q 'no version'"
assert_in_subshell "doctor: two binaries on PATH -> rc 1 with a warning" \
    "$db fake \"\$H/a\" 'echo \"grok 1.0.92 (abc)\"'; fake \"\$H/b\" 'echo \"grok 1.0.92 (abc)\"'; export PATH=\"\$H/a:\$H/b:/usr/bin:/bin\"; out=\$(grok-config doctor); rc=\$?; [ \$rc -eq 1 ] && printf '%s' \"\$out\" | grep -q 'more than one grok'"
assert_in_subshell "doctor: duplicate PATH entries of the SAME binary count once" \
    "$db fake \"\$H/a\" 'echo \"grok 1.0.92 (abc)\"'; export PATH=\"\$H/a:\$H/a:/usr/bin:/bin\"; grok-config doctor >/dev/null; [ \$? -eq 0 ]"
assert_in_subshell "doctor: no grok at all -> rc 1, says install" \
    "$db export PATH=/usr/bin:/bin; out=\$(grok-config doctor); rc=\$?; [ \$rc -eq 1 ] && printf '%s' \"\$out\" | grep -q 'not installed'"

# === no scratch variable leaks into the interactive shell ===
assert_in_subshell "grok-config / grok_launch_flags leave no scratch globals behind" \
    "H=\$(mktemp -d); export HOME=\$H XDG_CONFIG_HOME=\$H/cfg PATH=/usr/bin:/bin; . '$ALIASES'; mkdir -p \$H/a; printf '#!/bin/sh\\necho \"grok 1.0.92 (x)\"\\n' > \$H/a/grok; chmod +x \$H/a/grok; export PATH=\$H/a:\$PATH; grok-config doctor >/dev/null; grok-config status >/dev/null; grok_launch_flags tty x; leaked=''; for v in grok_tty grok_all grok_resolved grok_n grok_rc grok_d grok_yolo_state; do eval \"[ -n \\\"\\\${\$v-}\\\" ]\" && leaked=\"\$leaked \$v\"; done; [ -z \"\$leaked\" ]"

_test_report
