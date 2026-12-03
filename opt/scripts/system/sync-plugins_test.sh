#!/usr/bin/env bash
# Test driver for sync-plugins.sh --dry-run. Mirrors safety_guard_test.sh style.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SYNC="${SCRIPT_DIR}/sync-plugins.sh"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
MANIFEST="${REPO_ROOT}/ai/plugins.yaml"
FEATURES="${REPO_ROOT}/.github/gff/features.yaml"
# Hermetic: never read this machine's own gff overrides; each case sets the
# GFF_* values it needs, as install.sh's export would.
export SYNC_PLUGINS_GFF_EXPORT=0

PASS=0
FAIL=0

assert_contains() {
    local haystack="$1" needle="$2" desc="$3"
    if printf '%s' "$haystack" | grep -qF -- "$needle"; then
        echo "PASS: $desc"; PASS=$((PASS+1))
    else
        echo "FAIL: $desc (missing: $needle)"; FAIL=$((FAIL+1))
    fi
}

assert_not_contains() {
    local haystack="$1" needle="$2" desc="$3"
    if printf '%s' "$haystack" | grep -qF -- "$needle"; then
        echo "FAIL: $desc (unexpectedly present: $needle)"; FAIL=$((FAIL+1))
    else
        echo "PASS: $desc"; PASS=$((PASS+1))
    fi
}

assert_eq() {
    local got="$1" want="$2" desc="$3"
    if [ "$got" = "$want" ]; then
        echo "PASS: $desc"; PASS=$((PASS+1))
    else
        echo "FAIL: $desc (got '$got' want '$want')"; FAIL=$((FAIL+1))
    fi
}

OUT="$(bash "$SYNC" --dry-run 2>&1)"

assert_contains "$OUT" "DRY-RUN: claude plugin marketplace add anthropics/claude-plugins-official" "adds the official marketplace"
assert_contains "$OUT" "DRY-RUN: claude plugin marketplace add forrestchang/andrej-karpathy-skills" "adds the karpathy marketplace for claude"
assert_contains "$OUT" "DRY-RUN: claude plugin install superpowers@claude-plugins-official" "installs superpowers"
assert_contains "$OUT" "DRY-RUN: claude plugin install mcp-apps@claude-plugins-official" "installs mcp-apps"

INSTALL_COUNT="$(printf '%s' "$OUT" | grep -c 'DRY-RUN: claude plugin install ')"
assert_eq "$INSTALL_COUNT" "13" "plans install for all 13 plugins"

ENABLE_COUNT="$(printf '%s' "$OUT" | grep -c 'DRY-RUN: claude plugin enable ')"
assert_eq "$ENABLE_COUNT" "29" "plans enable for all 29 plugins (13 installed + 16 synced)"
assert_contains "$OUT" "DRY-RUN: claude plugin enable pdf-viewer@synced" "enables a synced plugin whose flag is on"
assert_not_contains "$OUT" "plugin install pdf-viewer@synced" "never installs a synced plugin"
assert_not_contains "$OUT" "plugin update pdf-viewer@synced" "never updates a synced plugin"
assert_not_contains "$OUT" "claude plugin disable" "disables nothing while every flag is on"

AGY_COUNT="$(printf '%s' "$OUT" | grep -c 'DRY-RUN: agy plugin install ')"
assert_eq "$AGY_COUNT" "7" "plans install for all 7 antigravity plugin sources"

# --- Behavioral: idempotent skip + no-hang (hermetic, fake CLIs on PATH) -------
# Real `yq` still resolves (the fakes only shadow claude/agy), so the manifest
# is parsed for real. The fake agy reports superpowers as already installed and
# reads stdin on install — if install.sh ever attached an interactive stdin the
# read would block and this test would hang, so completing here is itself the
# hang-guard assertion.
FAKE_BIN="$(mktemp -d)"
cat > "$FAKE_BIN/claude" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat > "$FAKE_BIN/agy" <<'EOF'
#!/usr/bin/env bash
if [ "$1 $2" = "plugin list" ]; then
    echo "superpowers (1.0.0)"
elif [ "$1 $2" = "plugin install" ]; then
    IFS= read -r _ </dev/stdin 2>/dev/null || true   # must hit EOF, never block
    case "$3" in
        # Simulate a source whose plugin name differs from its repo basename
        # and is already installed: the name pre-skip cannot catch it, so the
        # install path must treat "already installed" as a quiet skip.
        *gemini-agent-creator*)
            echo 'Plugin "agent-creator" is already installed. Please uninstall it first.' >&2
            exit 1 ;;
        # FAKE_HANG=1 makes this source mimic a SIGTERM-ignoring CLI: refuse to
        # die, so only the timeout's -k SIGKILL escalation can stop it. Off by
        # default so the idempotency run (OUT2) stays fast.
        *mcp-toolbox*)
            if [ "${FAKE_HANG:-0}" = "1" ]; then
                trap '' TERM
                for _ in $(seq 1 120); do sleep 0.2; done
            fi
            echo "INSTALL_CALLED $3" ;;
        *) echo "INSTALL_CALLED $3" ;;
    esac
fi
EOF
chmod +x "$FAKE_BIN/claude" "$FAKE_BIN/agy"
OUT2="$(PATH="$FAKE_BIN:$PATH" bash "$SYNC" 2>&1)"

assert_contains "$OUT2" "(superpowers already installed)" "skips an already-installed antigravity plugin"
CR_INSTALLS="$(printf '%s' "$OUT2" | grep -c 'INSTALL_CALLED https://github.com/gemini-cli-extensions/code-review')"
assert_eq "$CR_INSTALLS" "1" "installs the duplicated code-review source only once"
SP_INSTALLS="$(printf '%s' "$OUT2" | grep -c 'INSTALL_CALLED https://github.com/obra/superpowers')"
assert_eq "$SP_INSTALLS" "0" "does not reinstall the already-installed superpowers source"

# Name-mismatch source (repo basename != extension name) that is already
# installed: must be reported as a quiet skip, never a WARNING.
assert_contains "$OUT2" "(https://github.com/jduncan-rva/gemini-agent-creator already installed)" "treats name-mismatched 'already installed' as a quiet skip"
assert_not_contains "$OUT2" "WARNING — agy install https://github.com/jduncan-rva/gemini-agent-creator" "does not warn on a name-mismatched already-installed plugin"

# --- Behavioral: timeout actually kills a SIGTERM-ignoring install (-k) --------
# A SIGTERM-ignoring CLI would make a plain `timeout N` wait forever. With
# FAKE_HANG=1 the mcp-toolbox fake ignores SIGTERM too. A short timeout (2s) + kill
# grace (2s) must SIGKILL it. The outer `timeout 40` is the test's own backstop:
# if -k were missing the inner run would hang and this would exit 124, failing the
# completion assertion loudly instead of wedging the whole suite.
OUT3="$(FAKE_HANG=1 SYNC_PLUGINS_TIMEOUT=2 SYNC_PLUGINS_KILL_GRACE=2 \
        PATH="$FAKE_BIN:$PATH" timeout 40 bash "$SYNC" 2>&1)"
T3RC=$?
rm -rf "$FAKE_BIN"
assert_eq "$T3RC" "0" "sync completes (no hang) when an install ignores SIGTERM"
assert_contains "$OUT3" "timed out after 2s" "escalates to SIGKILL on a SIGTERM-ignoring install"

# --- Behavioral: plugin calls run under setsid (no controlling terminal) -------
# The real claude/agy plugin subcommands open /dev/tty directly and render an
# interactive TUI when a controlling terminal is present — bypassing the
# </dev/null stdin guard and wedging the unattended installer (observed as a
# job-control-stopped `claude`). sync-plugins must run them under `setsid` so the
# CLIs have no controlling terminal and fall back to non-interactive mode. Verify
# the wiring with a `setsid` shim that records its use (and shadows any real one,
# so this also asserts the intent on macOS where setsid is absent).
GUARD_BIN="$(mktemp -d)"
cat > "$GUARD_BIN/setsid" <<'EOF'
#!/usr/bin/env bash
echo "SETSID_USED" >&2
[ "$1" = "-w" ] && shift   # sync-plugins is expected to pass -w; then exec the rest
exec "$@"
EOF
cat > "$GUARD_BIN/claude" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat > "$GUARD_BIN/agy" <<'EOF'
#!/usr/bin/env bash
[ "$1 $2" = "plugin list" ] && exit 0
exit 0
EOF
chmod +x "$GUARD_BIN/setsid" "$GUARD_BIN/claude" "$GUARD_BIN/agy"
GUARDOUT="$(PATH="$GUARD_BIN:$PATH" bash "$SYNC" 2>&1)"
rm -rf "$GUARD_BIN"
assert_contains "$GUARDOUT" "SETSID_USED" "runs plugin commands under setsid to detach the controlling terminal"

# --- Behavioral: a /dev/tty-grabbing CLI must NOT hang the installer -----------
# End-to-end proof of the fix: run sync_claude under a real pseudo-terminal (so a
# controlling terminal exists, as in an interactive `./install.sh`) with a fake
# claude that blocks forever IF it can open its controlling terminal, and prints
# a sentinel only when it cannot. With setsid the controlling terminal is gone,
# so the fake runs headless and sync completes; without setsid it would block
# (and the sentinel would never appear). Linux-only — skipped where `script` or
# `setsid` are unavailable (e.g. macOS).
if command -v script >/dev/null 2>&1 && command -v setsid >/dev/null 2>&1; then
    TTY_BIN="$(mktemp -d)"
    cat > "$TTY_BIN/claude" <<'EOF'
#!/usr/bin/env bash
if : <>/dev/tty 2>/dev/null; then
    sleep 600            # controlling terminal reachable -> mimic the hanging TUI
else
    echo "headless-ok"   # no controlling terminal -> setsid detached it
fi
exit 0
EOF
    cat > "$TTY_BIN/agy" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
    chmod +x "$TTY_BIN/claude" "$TTY_BIN/agy"
    # Short per-call timeout bounds the pre-fix blocking case; outer `timeout 60`
    # backstops the whole pty run so a regression fails loudly instead of wedging.
    TTYOUT="$(SYNC_PLUGINS_TIMEOUT=3 SYNC_PLUGINS_KILL_GRACE=2 PATH="$TTY_BIN:$PATH" \
              timeout 60 script -qec "bash '$SYNC'" /dev/null </dev/null 2>&1 | tr -d '\r')"
    TTYRC=$?
    rm -rf "$TTY_BIN"
    assert_eq "$TTYRC" "0" "sync completes under a pty when the CLI would grab /dev/tty"
    assert_contains "$TTYOUT" "headless-ok" "setsid detaches the controlling terminal so claude runs headless"
fi

# --- Behavioral: macOS keg-only util-linux setsid is discovered via brew -------
# On macOS `command -v setsid` fails (no native setsid), so sync-plugins must
# probe Homebrew's keg-only util-linux (`brew --prefix util-linux`) — otherwise
# the detach guard no-ops and a fresh `claude plugin install` hangs on /dev/tty.
# Simulate macOS: a curated PATH with NO setsid, a fake `brew` whose
# `--prefix util-linux` points at a keg holding a fake setsid, and fake CLIs.
# Assert the keg setsid actually gets invoked.
KEG_ROOT="$(mktemp -d)"
mkdir -p "$KEG_ROOT/bin"
cat > "$KEG_ROOT/bin/setsid" <<'EOF'
#!/usr/bin/env bash
echo "KEG_SETSID_USED" >&2
[ "$1" = "-w" ] && shift   # sync-plugins passes -w; then exec the rest
exec "$@"
EOF
chmod +x "$KEG_ROOT/bin/setsid"
KEGBIN="$(mktemp -d)"
# Curated PATH: symlink the real tools sync-plugins needs, but deliberately NOT
# setsid (so the keg probe is exercised) and NOT timeout (so GUARD = setsid only).
for _t in bash sh env yq grep egrep awk sed tr cat head cut sort uniq dirname basename readlink mktemp; do
    _src="$(command -v "$_t" 2>/dev/null)" && ln -s "$_src" "$KEGBIN/$_t" 2>/dev/null
done
cat > "$KEGBIN/brew" <<EOF
#!/usr/bin/env bash
[ "\$1" = "--prefix" ] && [ "\$2" = "util-linux" ] && { printf '%s\n' "$KEG_ROOT"; exit 0; }
exit 0
EOF
cat > "$KEGBIN/claude" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat > "$KEGBIN/agy" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$KEGBIN/brew" "$KEGBIN/claude" "$KEGBIN/agy"
KEGOUT="$(PATH="$KEGBIN" bash "$SYNC" 2>&1 || true)"
rm -rf "$KEGBIN" "$KEG_ROOT"
assert_contains "$KEGOUT" "KEG_SETSID_USED" "discovers keg-only util-linux setsid via 'brew --prefix' when setsid is off PATH (macOS)"

# --- Behavioral: warns when uvx is missing and an AWS plugin is enabled -------
# dotfiles#312: deploy-on-aws/aws-serverless/aws-core's MCP servers launch via
# `uvx`, which nothing in this repo installs or checks for — on a host without
# it, those servers fail to connect at every future session start with a
# confusing "Executable not found in $PATH: uvx", naming a binary the user
# never chose to depend on. sync-plugins must warn once, actionably, at sync
# time instead. Curated PATH (coreutils + yq, no uvx) makes this deterministic
# regardless of whether uvx happens to be installed on the machine running
# this test suite.
NOUVX_BIN="$(mktemp -d)"
for _t in bash sh env yq grep egrep awk sed tr cat head cut sort uniq dirname basename readlink mktemp xargs; do
    _src="$(command -v "$_t" 2>/dev/null)" && ln -s "$_src" "$NOUVX_BIN/$_t" 2>/dev/null
done
NOUVXOUT="$(PATH="$NOUVX_BIN" bash "$SYNC" --dry-run 2>&1)"
NOUVXOFF="$(GFF_AI_PLUGIN_DEPLOY_ON_AWS=false GFF_AI_PLUGIN_AWS_SERVERLESS=false GFF_AI_PLUGIN_AWS_CORE=false PATH="$NOUVX_BIN" bash "$SYNC" --dry-run 2>&1)"
rm -rf "$NOUVX_BIN"
assert_not_contains "$NOUVXOFF" "uvx is not on PATH" "no uvx warning when this host's flags turn the AWS plugins off"
assert_contains "$NOUVXOUT" "uvx is not on PATH" "warns when uvx is missing and an AWS (uvx-dependent) plugin is enabled"
UVX_WARNING="$(printf '%s\n' "$NOUVXOUT" | grep "uvx is not on PATH")"
assert_contains "$UVX_WARNING" "deploy-on-aws" "warning names deploy-on-aws"
assert_contains "$UVX_WARNING" "aws-serverless" "warning names aws-serverless"
assert_contains "$UVX_WARNING" "aws-core" "warning names aws-core"

# --- Behavioral: no warning when uvx IS on PATH --------------------------------
UVX_BIN="$(mktemp -d)"
for _t in bash sh env yq grep egrep awk sed tr cat head cut sort uniq dirname basename readlink mktemp xargs; do
    _src="$(command -v "$_t" 2>/dev/null)" && ln -s "$_src" "$UVX_BIN/$_t" 2>/dev/null
done
cat > "$UVX_BIN/uvx" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$UVX_BIN/uvx"
UVXOUT="$(PATH="$UVX_BIN" bash "$SYNC" --dry-run 2>&1)"
rm -rf "$UVX_BIN"
assert_not_contains "$UVXOUT" "uvx is not on PATH" "does not warn when uvx is already on PATH"

# --- Behavioral: git index.lock on `claude plugin update` — bounded retry ----
# Observed on real fleet-update runs: `claude plugin update` failed on a FRESH
# clone dir with "fatal: Unable to create '.../.clone/.git/index.lock': File
# exists". Live verification (dotfiles#343) found this is NOT reliably
# transient — one plugin failed identically on every standalone attempt — so
# the retry is a cheap bet on a genuinely momentary lock, not a fix for the
# deterministic case (see the retry-budget comment in sync-plugins.sh before
# raising SYNC_PLUGINS_LOCK_RETRIES). What must hold: a lock that clears is
# recovered silently, a lock that persists warns ONCE after the budget with
# the attempt count and exit code, a non-lock failure never retries — and the
# retry notice goes to STDOUT, because fleet scores any unclassified stderr
# line as a ⚠ on the host, which would make a recovered retry look like a
# failure in `fleet history`.
LOCK_BIN="$(mktemp -d)"
for _t in bash sh env yq grep egrep awk sed tr cat head cut sort uniq dirname basename readlink mktemp xargs; do
    _src="$(command -v "$_t" 2>/dev/null)" && ln -s "$_src" "$LOCK_BIN/$_t" 2>/dev/null
done
COUNT_DIR="$(mktemp -d)"
cat > "$LOCK_BIN/claude" <<EOF
#!/usr/bin/env bash
if [ "\$1 \$2" = "plugin update" ]; then
    name="\$3"
    f="$COUNT_DIR/\${name//[^a-zA-Z0-9]/_}"
    n=0; [ -f "\$f" ] && n=\$(cat "\$f")
    n=\$((n + 1)); echo "\$n" > "\$f"
    case "\$name" in
        deploy-on-aws@claude-plugins-official)
            # Locked on the first attempt only; clear by the retry.
            if [ "\$n" -eq 1 ]; then
                echo "fatal: Unable to create '/home/x/.claude/plugins/cache/temp_subdir_1.clone/.git/index.lock': File exists." >&2
                exit 1
            fi
            exit 0 ;;
        aws-serverless@claude-plugins-official)
            # Always locked: the retry budget must still run out and warn.
            echo "fatal: Unable to create '/home/x/.claude/plugins/cache/temp_subdir_2.clone/.git/index.lock': File exists." >&2
            exit 1 ;;
        superpowers@claude-plugins-official)
            # A real, non-lock failure must never retry.
            echo "some other real failure" >&2
            exit 1 ;;
    esac
fi
exit 0
EOF
chmod +x "$LOCK_BIN/claude"
LOCKERR="$(mktemp)"
LOCKOUT="$(SYNC_PLUGINS_LOCK_RETRY_DELAY=0 PATH="$LOCK_BIN:$PATH" bash "$SYNC" 2>"$LOCKERR")"
LOCKOUT="$LOCKOUT$(printf '\n'; cat "$LOCKERR")"
rm -rf "$LOCK_BIN"
assert_eq "$(cat "$COUNT_DIR/deploy_on_aws_claude_plugins_official")" "2" "a transient index.lock failure is retried exactly once before succeeding"
assert_not_contains "$LOCKOUT" "WARNING — 'claude plugin update deploy-on-aws@claude-plugins-official'" "a transient index.lock failure that clears on retry reports no warning"
assert_eq "$(cat "$COUNT_DIR/aws_serverless_claude_plugins_official")" "2" "a persistent index.lock failure retries up to the budget, not forever"
assert_contains "$LOCKOUT" "WARNING — 'claude plugin update aws-serverless@claude-plugins-official' still hit a git index.lock" "a persistent index.lock failure still warns once the retry budget is spent"
assert_contains "$LOCKOUT" "crashes on claude's partial-clone checkout and leaves the lock behind" "…and the warning names the real cause (a git that crashes), not a transient lock"
assert_contains "$LOCKOUT" "setup_git_apt_repo.sh" "…and it names the fix: a current git from the git-core PPA"
assert_contains "$LOCKOUT" "on this host git is " "…and it reports which git this host is running"
assert_not_contains "$LOCKOUT" "transient" "…and it never calls the lock transient"
assert_contains "$LOCKOUT" "after 2 attempt(s) (rc=1)" "…and it reports the attempts actually made and the exit code"
assert_eq "$(cat "$COUNT_DIR/superpowers_claude_plugins_official")" "1" "a non-lock failure is never retried"
assert_contains "$LOCKOUT" "WARNING — 'claude plugin update superpowers@claude-plugins-official' failed" "a non-lock failure still warns immediately"
# Only the WARNING lines may reach stderr; a retry notice there would be
# scored as a host warning by fleet even when the retry recovers.
assert_contains "$LOCKOUT" "git lock updating deploy-on-aws@claude-plugins-official; retrying" "the retry is announced"
assert_not_contains "$(cat "$LOCKERR")" "retrying (attempt" "…on stdout, never stderr (fleet would count it as a ⚠)"
assert_contains "$(cat "$LOCKERR")" "WARNING — 'claude plugin update aws-serverless@claude-plugins-official' still hit a git index.lock" "the exhausted-budget warning is on stderr"
rm -f "$LOCKERR"
rm -rf "$COUNT_DIR"

# --- gff flags: one per plugin and per MCP server, all on by default ----------
flag_default() { awk -v want="$1" '$2 == "path:" { k = $3 } k == want && $1 == "boolDefault:" { print $2; exit }' "$FEATURES"; }
MISSING=""
while IFS= read -r n; do
    [ "$(flag_default "ai.plugin.$n")" = "true" ] || MISSING="$MISSING ai.plugin.$n"
done < <(yq -r '.plugins[] | select(.claude.plugin != null) | .name' "$MANIFEST")
while IFS= read -r m; do
    [ "$(flag_default "ai.mcp.$m")" = "true" ] || MISSING="$MISSING ai.mcp.$m"
done < <(yq -r '.plugins[] | select(.claude.plugin != null) | .mcp[]?' "$MANIFEST")
assert_eq "$MISSING" "" "every manifest plugin and MCP server has its gff flag, on by default"
assert_eq "$(flag_default ai.connectors.claude-ai)" "true" "ai.connectors.claude-ai is declared, on by default"
assert_eq "$(yq -r '.plugins[].mcp[]?' "$MANIFEST" | sort | uniq -d)" "" "MCP server names are unique across the manifest (they name the flag)"

# --- A plugin flag set false disables the plugin and skips install/update -----
OFF="$(GFF_AI_PLUGIN_AWS_CORE=false GFF_AI_PLUGIN_PDF_VIEWER=false bash "$SYNC" --dry-run 2>&1)"
assert_contains "$OFF" "DRY-RUN: claude plugin disable aws-core@claude-plugins-official" "a false plugin flag disables the plugin"
assert_not_contains "$OFF" "plugin install aws-core@claude-plugins-official" "…and skips its install"
assert_not_contains "$OFF" "plugin update aws-core@claude-plugins-official" "…and skips its update"
assert_not_contains "$OFF" "plugin enable aws-core@claude-plugins-official" "…and never enables it"
assert_contains "$OFF" "DRY-RUN: claude plugin disable pdf-viewer@synced" "a false flag disables a synced plugin"
assert_contains "$OFF" "DRY-RUN: claude plugin install superpowers@claude-plugins-official" "other plugins are untouched"

# --- MCP server and connector flags: deniedMcpServers / disableClaudeAiConnectors
MCP_ROOT="$(mktemp -d)"
PLUG="$MCP_ROOT/plugins"
mkdir -p "$PLUG/cache/claude-plugins-official/aws-core/1.1.0" "$PLUG/synced/acct/pdf-viewer~g2" "$PLUG/synced/acct/browser-use"
cat > "$PLUG/cache/claude-plugins-official/aws-core/1.1.0/.mcp.json" <<'EOF'
{"mcpServers":{"aws-mcp":{"command":"uvx","args":["mcp-proxy-for-aws@1.6.4","https://aws-mcp.us-east-1.api.aws/mcp"]}}}
EOF
cat > "$PLUG/synced/acct/pdf-viewer~g2/.mcp.json" <<'EOF'
{"pdf":{"command":"npx","args":["-y","@modelcontextprotocol/server-pdf","--stdio"]}}
EOF
cat > "$PLUG/synced/acct/browser-use/.mcp.json" <<'EOF'
{"mcpServers":{"other":{"command":"x"}}}
EOF
jq -n --arg p "$PLUG/cache/claude-plugins-official/aws-core/1.1.0" \
    '{version:2, plugins:{"aws-core@claude-plugins-official":[{scope:"user", installPath:$p}]}}' > "$PLUG/installed_plugins.json"
SETTINGS="$MCP_ROOT/settings.json"
echo '{"model":"x","deniedMcpServers":[{"serverName":"mine"}]}' > "$SETTINGS"
MCP_FAKE="$(mktemp -d)"
printf '#!/usr/bin/env bash\nexit 0\n' > "$MCP_FAKE/claude"; cp "$MCP_FAKE/claude" "$MCP_FAKE/agy"; chmod +x "$MCP_FAKE/claude" "$MCP_FAKE/agy"
mcp_run() { CLAUDE_PLUGINS_DIR="$PLUG" CLAUDE_SETTINGS_FILE="$SETTINGS" SYNC_PLUGINS_STATE_DIR="$MCP_ROOT/state" \
    PATH="$MCP_FAKE:$PATH" bash "$SYNC" "$@" 2>&1; }

DRYOFF="$(GFF_AI_MCP_AWS_MCP=false mcp_run --dry-run)"
assert_contains "$DRYOFF" "DRY-RUN: deny MCP server aws-mcp" "dry-run prints the planned denial"
assert_eq "$(jq -c '.deniedMcpServers' "$SETTINGS")" '[{"serverName":"mine"}]' "dry-run leaves settings.json alone"

MCPOUT="$(GFF_AI_MCP_AWS_MCP=false GFF_AI_MCP_PDF=false GFF_AI_MCP_BROWSER_USE=false GFF_AI_CONNECTORS_CLAUDE_AI=false mcp_run)"
assert_eq "$(jq -c '.deniedMcpServers' "$SETTINGS")" \
    '[{"serverName":"mine"},{"serverCommand":["uvx","mcp-proxy-for-aws@1.6.4","https://aws-mcp.us-east-1.api.aws/mcp"]},{"serverCommand":["npx","-y","@modelcontextprotocol/server-pdf","--stdio"]}]' \
    "false MCP flags deny each server by its own command, keeping the user's entries"
assert_eq "$(jq -r '.disableClaudeAiConnectors' "$SETTINGS")" "true" "ai.connectors.claude-ai false disables the claude.ai connectors"
assert_eq "$(jq -r '.model' "$SETTINGS")" "x" "other settings are kept"
assert_contains "$MCPOUT" "browser-use" "a server missing from its plugin's config is named…"
assert_contains "$MCPOUT" "not denied" "…as not denied"
GFF_AI_MCP_AWS_MCP=false GFF_AI_MCP_PDF=false GFF_AI_MCP_BROWSER_USE=false GFF_AI_CONNECTORS_CLAUDE_AI=false mcp_run >/dev/null
assert_eq "$(jq '.deniedMcpServers | length' "$SETTINGS")" "3" "a re-run adds no duplicates"

mcp_run >/dev/null
assert_eq "$(jq -c '.deniedMcpServers' "$SETTINGS")" '[{"serverName":"mine"}]' "flags back on remove only what sync-plugins added"
assert_eq "$(jq -r 'has("disableClaudeAiConnectors")' "$SETTINGS")" "false" "…and the connectors switch it set"

echo '{"disableClaudeAiConnectors":true}' > "$SETTINGS"
rm -rf "$MCP_ROOT/state"
mcp_run >/dev/null
assert_eq "$(jq -c . "$SETTINGS")" '{"disableClaudeAiConnectors":true}' "a connectors switch the user set by hand is never removed"
rm -rf "$MCP_ROOT" "$MCP_FAKE"

# ---------------------------------------------------------------------------
# Grok Build (grok:) — manifest, dry-run, signed-in / signed-out, flags
# ---------------------------------------------------------------------------
# Grok is on by default (gff_on): an unset flag plans the grok installs.
# Only an exact false skips. Any other value, including "yes", still runs.
GDEF="$(env -u GFF_INSTALL_AI_GROK bash "$SYNC" --dry-run 2>&1)"
assert_contains "$GDEF" "DRY-RUN: grok plugin marketplace add anthropics/claude-plugins-official" "grok: default (flag unset) plans the marketplace add"
assert_contains "$GDEF" "DRY-RUN: claude plugin install superpowers@claude-plugins-official" "grok: default leaves the claude section alone"
GFALSE="$(GFF_INSTALL_AI_GROK=false bash "$SYNC" --dry-run 2>&1)"
assert_not_contains "$GFALSE" "DRY-RUN: grok" "grok: install.ai.grok=false plans nothing for grok"
assert_contains "$GFALSE" "SKIP (gff: install.ai.grok=false)" "grok: install.ai.grok=false says why"
GYES="$(GFF_INSTALL_AI_GROK=yes bash "$SYNC" --dry-run 2>&1)"
assert_contains "$GYES" "DRY-RUN: grok plugin marketplace add anthropics/claude-plugins-official" "grok: a value other than false still enables it (fail-open)"
export GFF_INSTALL_AI_GROK=true   # the rest of this section tests grok ENABLED
GOUT="$(bash "$SYNC" --dry-run 2>&1)"
assert_contains "$GOUT" "DRY-RUN: grok plugin marketplace add anthropics/claude-plugins-official" "grok: adds the official marketplace"
assert_not_contains "$GOUT" "grok plugin marketplace add forrestchang/andrej-karpathy-skills" "grok: does not add the karpathy marketplace"
assert_not_contains "$GOUT" "grok plugin install andrej-karpathy-skills@karpathy-skills" "grok: does not install the skills-only karpathy plugin"
assert_contains "$GOUT" "DRY-RUN: grok plugin install superpowers@claude-plugins-official --trust" "grok: installs superpowers with --trust (no trust prompt)"
assert_eq "$(printf '%s' "$GOUT" | grep -c 'DRY-RUN: grok plugin install ')" "12" "grok: plans install for the 12 non-synced plugins"
assert_not_contains "$GOUT" "grok plugin install pdf-viewer@synced" "grok: never installs account-synced (Claude-only) plugins"
assert_not_contains "$GOUT" "grok plugin disable" "grok: disables nothing while every flag is on"
GOFF="$(GFF_AI_GROK_PLUGINS=false bash "$SYNC" --dry-run 2>&1)"
assert_not_contains "$GOFF" "DRY-RUN: grok" "grok: ai.grok.plugins=false plans nothing for grok"
assert_contains "$GOFF" "SKIP (gff: ai.grok.plugins=false)" "grok: ai.grok.plugins=false says why"
assert_contains "$GOFF" "DRY-RUN: claude plugin install superpowers@claude-plugins-official" "grok: …and leaves the claude section alone"
GPLUG="$(GFF_AI_PLUGIN_GITHUB=false bash "$SYNC" --dry-run 2>&1)"
assert_contains "$GPLUG" "DRY-RUN: grok plugin disable github@claude-plugins-official" "grok: ai.plugin.github=false disables it for grok too"
assert_not_contains "$GPLUG" "grok plugin install github@" "grok: …and does not install or update it"

GR="$(mktemp -d)"; GBIN="$GR/bin"; mkdir -p "$GBIN"
cat > "$GBIN/grok" <<'STUB'
#!/usr/bin/env bash
echo "grok $*" >> "$GROK_STUB_LOG"
if [ "${GROK_STUB_SIGNED_IN:-1}" != "1" ]; then
    echo "Not signed in. To authenticate without a browser, run:" >&2
    echo "  grok login --device-code" >&2
    exit 1
fi
[ "$1 $2" = "plugin enable" ] && [ "${GROK_STUB_ALREADY:-0}" = "1" ] && { echo "plugin already enabled" >&2; exit 1; }
if [ "${GROK_STUB_MARKET:-0}" = "1" ]; then
    case "$*" in
        "plugin marketplace add "*)
            echo "Marketplace source already configured: https://github.com/example/${3}.git" >&2
            exit 1
            ;;
        "plugin marketplace update")
            echo "Updated marketplace claude-plugins-official: 1 plugins indexed"
            echo "karpathy-skills: no installable plugins found" >&2
            exit 1
            ;;
    esac
fi
if [ "${GROK_STUB_MARKET_FAIL:-0}" = "1" ] && [ "$*" = "plugin marketplace update" ]; then
    echo "Error: marketplace update exploded" >&2
    exit 1
fi
exit 0
STUB
printf '#!/usr/bin/env bash\nexit 0\n' > "$GBIN/claude"; cp "$GBIN/claude" "$GBIN/agy"; chmod +x "$GBIN/grok" "$GBIN/claude" "$GBIN/agy"
grok_run() { GROK_STUB_LOG="$GR/log" GROK_CONFIG_FILE="$GR/config.toml" SYNC_PLUGINS_STATE_DIR="$GR/state" \
    CLAUDE_SETTINGS_FILE="$GR/claude-settings.json" CLAUDE_PLUGINS_DIR="$GR/plugins" PATH="$GBIN:$PATH" bash "$SYNC" 2>&1; }

# signed out: no install/enable/update, a clear note, rc 0
: > "$GR/log"
SOUT="$(GROK_STUB_SIGNED_IN=0 grok_run)"
assert_contains "$SOUT" "grok is not signed in" "grok signed out: says so and how to fix it"
assert_not_contains "$(cat "$GR/log")" "plugin install" "grok signed out: installs nothing"

# signed in: installs with --trust, enables, updates; an already-enabled plugin is quiet
: > "$GR/log"
IOUT="$(grok_run)"
assert_contains "$(cat "$GR/log")" "grok plugin marketplace add anthropics/claude-plugins-official" "grok signed in: adds the marketplace"
assert_contains "$(cat "$GR/log")" "grok plugin install superpowers@claude-plugins-official --trust" "grok signed in: installs with --trust"
assert_contains "$(cat "$GR/log")" "grok plugin enable superpowers@claude-plugins-official" "grok signed in: enables"
assert_contains "$(cat "$GR/log")" "grok plugin update superpowers@claude-plugins-official" "grok signed in: updates"
assert_not_contains "$IOUT" "WARNING — grok" "grok signed in: no warnings on a clean run"
: > "$GR/log"
AOUT="$(GROK_STUB_ALREADY=1 grok_run)"
assert_not_contains "$AOUT" "WARNING — grok plugin enable" "grok: an already-enabled plugin is not a warning"

# marketplace add already configured, and an empty catalog during update, are
# quiet. A real update error still warns. stdout keeps the grok text; fleet
# only scores the WARNING line. Match the marketplace warning only: this run
# also executes the rest of sync-plugins, which warns when uvx is absent.
: > "$GR/log"
MOUT="$(GROK_STUB_MARKET=1 grok_run)"
assert_not_contains "$MOUT" "WARNING — 'grok plugin marketplace" "grok: already-configured add and an empty catalog on update are not warnings"
assert_contains "$MOUT" "Marketplace source already configured" "grok: the already-configured note is still printed"
assert_contains "$MOUT" "Updated marketplace claude-plugins-official" "grok: a catalog that did update is still reported"
assert_contains "$MOUT" "no installable plugins found" "grok: the empty catalog is still reported"
: > "$GR/log"
FOUT="$(GROK_STUB_MARKET_FAIL=1 grok_run)"
assert_contains "$FOUT" "WARNING — 'grok plugin marketplace update' failed" "grok: a real marketplace update failure still warns"

# MCP flags -> disabled_mcp_servers in config.toml (works signed out)
printf '# host\ndisabled_mcp_servers = ["mine"]\n\n[ui]\ntheme = "dark"\n' > "$GR/config.toml"
GROK_STUB_SIGNED_IN=0 GFF_AI_MCP_AWS_MCP=false GFF_AI_MCP_AWSIAC=false grok_run >/dev/null
assert_eq "$(yq -p toml -o json '.disabled_mcp_servers' "$GR/config.toml" | jq -c .)" '["mine","awsiac","aws-mcp"]' "grok: ai.mcp.*=false adds the servers, keeping the host's own"
assert_eq "$(yq -p toml -o json '.ui.theme' "$GR/config.toml")" '"dark"' "grok: other host config is kept"
GROK_STUB_SIGNED_IN=0 GFF_AI_MCP_AWS_MCP=false GFF_AI_MCP_AWSIAC=false grok_run >/dev/null
assert_eq "$(yq -p toml -o json '.disabled_mcp_servers | length' "$GR/config.toml")" "3" "grok: a re-run adds no duplicates"
GROK_STUB_SIGNED_IN=0 grok_run >/dev/null
assert_eq "$(yq -p toml -o json '.disabled_mcp_servers' "$GR/config.toml" | jq -c .)" '["mine"]' "grok: flags back on remove only what sync-plugins added"
GROK_STUB_SIGNED_IN=0 GFF_AI_MCP_AWS_MCP=false GFF_AI_PLUGIN_AWS_CORE=false grok_run >/dev/null
assert_eq "$(yq -p toml -o json '.disabled_mcp_servers' "$GR/config.toml" | jq -c .)" '["mine"]' "grok: a server of a disabled plugin is not listed separately"
DMCP="$(GFF_AI_MCP_AWS_MCP=false bash "$SYNC" --dry-run 2>&1)"
assert_contains "$DMCP" "DRY-RUN: grok MCP server aws-mcp -> disabled_mcp_servers" "grok: dry-run prints the planned MCP disable"
GROK_STUB_SIGNED_IN=0 GFF_AI_GROK_PLUGINS=false GFF_AI_MCP_AWS_MCP=false grok_run >/dev/null
assert_eq "$(yq -p toml -o json '.disabled_mcp_servers' "$GR/config.toml" | jq -c .)" '["mine"]' "grok: ai.grok.plugins=false skips the MCP flags too"
# a config.toml with a syntax error: warn, leave config and state alone (never truncate the state file)
GB="$(mktemp -d)"; mkdir -p "$GB/state"
echo '{"denied":["recorded-earlier"]}' > "$GB/state/grok-mcp-flags.json"
printf 'this is [not valid toml\n' > "$GB/config.toml"; cp "$GB/config.toml" "$GB/config.keep"
BOUT="$(GFF_INSTALL_AI_GROK=true GFF_AI_MCP_AWS_MCP=false GROK_STUB_LOG="$GB/log" GROK_CONFIG_FILE="$GB/config.toml" SYNC_PLUGINS_STATE_DIR="$GB/state" CLAUDE_SETTINGS_FILE="$GB/c.json" CLAUDE_PLUGINS_DIR="$GB/p" PATH="$GBIN:$PATH" GROK_STUB_SIGNED_IN=0 bash "$SYNC" 2>&1)"
assert_contains "$BOUT" "is not valid TOML" "grok: an unparseable config.toml is reported"
assert_eq "$(cmp -s "$GB/config.toml" "$GB/config.keep" && echo same || echo changed)" "same" "grok: …and left untouched"
assert_eq "$(jq -c . "$GB/state/grok-mcp-flags.json")" '{"denied":["recorded-earlier"]}' "grok: …and the state file is NOT truncated"
rm -rf "$GB"
rm -rf "$GR"
unset GFF_INSTALL_AI_GROK

echo "----"
echo "PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ]
