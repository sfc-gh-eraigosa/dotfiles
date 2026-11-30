#!/bin/bash
# Test driver for opt/scripts/system/grok_install.sh
#
# The script is sourceable (main() runs only when executed directly), so the
# decision logic is exercised against a sandboxed $HOME with stub `curl` /
# `uname` / `npm` on PATH. No network, no real grok.
#
# Run: bash opt/scripts/system/grok_install_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${SELF_DIR}/../../../ai/_test_helpers.sh"

SCRIPT="${SELF_DIR}/grok_install.sh"

# --- source-level checks -----------------------------------------------------
assert_grep "script is sourceable (BASH_SOURCE guard)" 'BASH_SOURCE\[0\]' "$SCRIPT"
assert_grep "runs xAI's installer with the rc-file edit switched off" 'SHELL=/bin/false' "$SCRIPT"
assert_grep_negative "never pipes curl straight into a shell" 'curl[^|]*\|[[:space:]]*(ba)?sh' "$SCRIPT"
assert_in_subshell "sourcing loads functions without installing" \
    ". '$SCRIPT' && type grok_binary_healthy >/dev/null 2>&1 && type detect_platform >/dev/null 2>&1 && type main >/dev/null 2>&1"

# --- sandbox builder ---------------------------------------------------------
# A fake `curl` that serves (a) the channel pointer and (b) an "installer" that
# drops a fake grok at $HOME/.grok/bin/grok printing $FAKE_GROK_OUT. `uname`
# answers from $FAKE_UNAME_S / $FAKE_UNAME_M. Every curl call is logged.
mk_sandbox='
H=$(mktemp -d); export HOME="$H"; B="$H/stub"; mkdir -p "$B" "$H/.local/bin";
export PATH="$B:/usr/bin:/bin"
cat > "$B/curl" <<STUB
#!/bin/sh
echo "curl \$*" >> "$H/curl.log"
out=""; url=""
while [ \$# -gt 0 ]; do case "\$1" in -o) out="\$2"; shift 2 ;; -*) shift ;; *) url="\$1"; shift ;; esac; done
case "\$url" in
  */cli/stable|*/cli/alpha) echo "\${FAKE_LATEST:-1.2.3}"; exit 0 ;;
  *install.sh)
    [ -n "\$out" ] || exit 22
    cat > "\$out" <<INST
#!/bin/bash
echo "SHELL=\\\$SHELL ARGS=\\\$*" >> "$H/installer.log"
mkdir -p "\\\$HOME/.grok/bin"
printf "#!/bin/sh\\\\necho \\\"%s\\\"\\\\n" "\${FAKE_GROK_OUT:-grok 1.2.3 (abc123)}" > "\\\$HOME/.grok/bin/grok"
chmod +x "\\\$HOME/.grok/bin/grok"
INST
    exit 0 ;;
esac
exit 22
STUB
chmod +x "$B/curl"
cat > "$B/uname" <<STUB
#!/bin/sh
case "\$1" in -s) echo "\${FAKE_UNAME_S:-Linux}" ;; -m) echo "\${FAKE_UNAME_M:-aarch64}" ;; *) echo "\${FAKE_UNAME_S:-Linux}" ;; esac
STUB
chmod +x "$B/uname"
export GROK_BIN_PATH="$H/.grok/bin/grok"
'

# --- grok_binary_healthy -----------------------------------------------------
assert_in_subshell "healthy: prints a dotted version" \
    "$mk_sandbox . '$SCRIPT'; printf '#!/bin/sh\necho \"grok 1.0.92 (b06756fd6256)\"\n' > \"\$H/g\"; chmod +x \"\$H/g\"; grok_binary_healthy \"\$H/g\""
assert_in_subshell "unhealthy: 0-byte executable (truncated install)" \
    "$mk_sandbox . '$SCRIPT'; : > \"\$H/g\"; chmod +x \"\$H/g\"; ! grok_binary_healthy \"\$H/g\""
assert_in_subshell "unhealthy: exits 0 but prints no version" \
    "$mk_sandbox . '$SCRIPT'; printf '#!/bin/sh\nexit 0\n' > \"\$H/g\"; chmod +x \"\$H/g\"; ! grok_binary_healthy \"\$H/g\""
assert_in_subshell "unhealthy: dangling symlink" \
    "$mk_sandbox . '$SCRIPT'; ln -s \"\$H/nowhere\" \"\$H/g\"; ! grok_binary_healthy \"\$H/g\""
assert_in_subshell "unhealthy: missing file" \
    "$mk_sandbox . '$SCRIPT'; ! grok_binary_healthy \"\$H/absent\""

# --- detect_platform ---------------------------------------------------------
assert_in_subshell "platform: Darwin -> macos" \
    "$mk_sandbox export FAKE_UNAME_S=Darwin; . '$SCRIPT'; [ \"\$(detect_platform)\" = macos ]"
assert_in_subshell "platform: Linux (no microsoft in /proc/version) -> linux" \
    "$mk_sandbox . '$SCRIPT'; GROK_PROC_VERSION=\"\$H/pv\"; echo 'Linux version 6.1 (gcc)' > \"\$H/pv\"; [ \"\$(detect_platform)\" = linux ]"
assert_in_subshell "platform: Linux with microsoft in /proc/version -> wsl" \
    "$mk_sandbox . '$SCRIPT'; GROK_PROC_VERSION=\"\$H/pv\"; echo 'Linux version 5.15 microsoft-standard-WSL2' > \"\$H/pv\"; [ \"\$(detect_platform)\" = wsl ]"
assert_in_subshell "platform: anything else -> unknown" \
    "$mk_sandbox export FAKE_UNAME_S=FreeBSD; . '$SCRIPT'; [ \"\$(detect_platform)\" = unknown ]"

# --- version helpers ---------------------------------------------------------
assert_in_subshell "installed_version parses 'grok X.Y.Z (hash)'" \
    "$mk_sandbox . '$SCRIPT'; printf '#!/bin/sh\necho \"grok 1.0.92 (b06756fd6256)\"\n' > \"\$H/g\"; chmod +x \"\$H/g\"; [ \"\$(installed_version \"\$H/g\")\" = 1.0.92 ]"
assert_in_subshell "version_lt: 1.0.9 < 1.0.92, 1.0.92 !< 1.0.92, 1.1.0 !< 1.0.92" \
    "$mk_sandbox . '$SCRIPT'; version_lt 1.0.9 1.0.92 && ! version_lt 1.0.92 1.0.92 && ! version_lt 1.1.0 1.0.92"
assert_in_subshell "latest_version rejects a non-version body" \
    "$mk_sandbox . '$SCRIPT'; cat > \"\$B/curl\" <<'S'
#!/bin/sh
echo '<html>blocked</html>'
S
chmod +x \"\$B/curl\"; [ -z \"\$(latest_version)\" ]"

# --- main: fresh install on each Linux/arch/macOS host class ------------------
for combo in "Linux aarch64 pi/jetson/spark" "Linux x86_64 linux-x86" "Darwin arm64 macos-arm" "Darwin x86_64 macos-intel"; do
    set -- $combo
    assert_in_subshell "fresh install ($3): runs installer with SHELL=/bin/false, ends healthy" \
        "$mk_sandbox export FAKE_UNAME_S=$1 FAKE_UNAME_M=$2; bash '$SCRIPT' >\"\$H/out.log\" 2>&1; rc=\$?; [ \$rc -eq 0 ] && grep -q 'SHELL=/bin/false' \"\$H/installer.log\" && [ -x \"\$H/.grok/bin/grok\" ] && grep -q 'installed' \"\$H/out.log\""
done

assert_in_subshell "unsupported platform exits non-zero without downloading" \
    "$mk_sandbox export FAKE_UNAME_S=FreeBSD; bash '$SCRIPT' >/dev/null 2>&1; rc=\$?; [ \$rc -ne 0 ] && [ ! -e \"\$H/installer.log\" ]"

# --- main: idempotence / update / repair --------------------------------------
assert_in_subshell "up to date: does not re-run the installer" \
    "$mk_sandbox export FAKE_LATEST=1.2.3 FAKE_GROK_OUT='grok 1.2.3 (abc)'; bash '$SCRIPT' >/dev/null 2>&1; rm -f \"\$H/installer.log\"; bash '$SCRIPT' >/dev/null 2>&1; [ ! -e \"\$H/installer.log\" ]"
assert_in_subshell "outdated: re-runs the installer" \
    "$mk_sandbox export FAKE_LATEST=1.0.0 FAKE_GROK_OUT='grok 1.0.0 (abc)'; bash '$SCRIPT' >/dev/null 2>&1; rm -f \"\$H/installer.log\"; export FAKE_LATEST=1.2.3 FAKE_GROK_OUT='grok 1.2.3 (abc)'; bash '$SCRIPT' >/dev/null 2>&1; [ -e \"\$H/installer.log\" ] && \"\$H/.grok/bin/grok\" --version | grep -q 1.2.3"
assert_in_subshell "truncated (0-byte) binary: forces a reinstall" \
    "$mk_sandbox bash '$SCRIPT' >/dev/null 2>&1; : > \"\$H/.grok/bin/grok\"; rm -f \"\$H/installer.log\"; bash '$SCRIPT' >/dev/null 2>&1; [ -e \"\$H/installer.log\" ] && \"\$H/.grok/bin/grok\" --version | grep -q grok"
assert_in_subshell "pin: GROK_VERSION is passed to the installer" \
    "$mk_sandbox export GROK_VERSION=1.0.50 FAKE_GROK_OUT='grok 1.0.50 (abc)'; bash '$SCRIPT' >/dev/null 2>&1; grep -q 'ARGS=1.0.50' \"\$H/installer.log\""
assert_in_subshell "pin: an invalid GROK_VERSION is refused before any download" \
    "$mk_sandbox export GROK_VERSION='1.0; rm -rf /'; bash '$SCRIPT' >/dev/null 2>&1; rc=\$?; [ \$rc -ne 0 ] && [ ! -e \"\$H/curl.log\" ]"

# --- a healthy grok that is NOT at the native path (the npm fallback) is judged, not re-installed every run ---
assert_in_subshell "healthy grok elsewhere on PATH, current: installer is NOT re-run" \
    "$mk_sandbox mkdir -p \"\$H/npmbin\"; printf '#!/bin/sh\necho \"grok 1.2.3 (npm)\"\n' > \"\$H/npmbin/grok\"; chmod +x \"\$H/npmbin/grok\"; export PATH=\"\$H/npmbin:\$PATH\" FAKE_LATEST=1.2.3; bash '$SCRIPT' >\"\$H/out.log\" 2>&1; rc=\$?; [ \$rc -eq 0 ] && [ ! -e \"\$H/installer.log\" ] && grep -q 'up to date' \"\$H/out.log\""
assert_in_subshell "healthy grok elsewhere on PATH, outdated: installer runs once" \
    "$mk_sandbox mkdir -p \"\$H/npmbin\"; printf '#!/bin/sh\necho \"grok 1.0.0 (npm)\"\n' > \"\$H/npmbin/grok\"; chmod +x \"\$H/npmbin/grok\"; export PATH=\"\$H/npmbin:\$PATH\" FAKE_LATEST=1.2.3; bash '$SCRIPT' >/dev/null 2>&1; [ -e \"\$H/installer.log\" ]"
assert_in_subshell "a BROKEN grok elsewhere on PATH is not trusted: installer runs" \
    "$mk_sandbox mkdir -p \"\$H/npmbin\"; : > \"\$H/npmbin/grok\"; chmod +x \"\$H/npmbin/grok\"; export PATH=\"\$H/npmbin:\$PATH\"; bash '$SCRIPT' >/dev/null 2>&1; [ -e \"\$H/installer.log\" ]"

# --- npm fallback: the native binary will not run and NO node is on PATH -> nvm provides one, npm installs grok ---
npm_fallback_case() {
    local H B; H="$(mktemp -d)"; B="$H/stub"; mkdir -p "$B" "$H/.nvm"
    cat > "$H/.nvm/nvm.sh" <<'N'
nvm() {
  case "$1" in
    install) mkdir -p "$HOME/nodebin"
             printf '#!/bin/sh\necho "npm $*" >> "%s/npm.log"\n' "$HOME" > "$HOME/nodebin/npm"
             chmod +x "$HOME/nodebin/npm" ;;
    use)     export PATH="$HOME/nodebin:$PATH" ;;
  esac
}
N
    # a native installer that "succeeds" but leaves a binary that prints no version
    cat > "$B/curl" <<'S'
#!/bin/sh
out=''; url=''
while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift 2 ;; -*) shift ;; *) url="$1"; shift ;; esac; done
case "$url" in
  */cli/stable) echo 1.2.3 ;;
  *install.sh)  printf '#!/bin/bash\nmkdir -p "$HOME/.grok/bin"; : > "$HOME/.grok/bin/grok"; chmod +x "$HOME/.grok/bin/grok"\n' > "$out" ;;
esac
S
    printf '#!/bin/sh\ncase "$1" in -s) echo Linux ;; -m) echo aarch64 ;; *) echo Linux ;; esac\n' > "$B/uname"
    chmod +x "$B/curl" "$B/uname"
    ( export HOME="$H" PATH="$B:/usr/bin:/bin"; bash "$SCRIPT" >"$H/out.log" 2>&1 )
    printf '%s' "$H"
}
NPM_H="$(npm_fallback_case)"
assert_in_subshell "npm fallback: with no node on PATH, nvm installs one" "grep -q 'installing the latest LTS node via nvm' '$NPM_H/out.log'"
assert_in_subshell "npm fallback: then npm installs xAI's package" "grep -q 'install -g @xai-official/grok' '$NPM_H/npm.log'"
rm -rf "$NPM_H"

# --- main: failure modes ------------------------------------------------------
assert_in_subshell "no curl: clear error, non-zero" \
    "$mk_sandbox rm -f \"\$B/curl\"; for t in dirname grep mktemp tr head sed awk cat rm mkdir chmod timeout bash; do p=\$(command -v \$t) && ln -s \"\$p\" \"\$B/\$t\"; done; export PATH=\"\$B\"; bash '$SCRIPT' >\"\$H/out.log\" 2>&1; rc=\$?; [ \$rc -ne 0 ] && grep -qi 'curl is required' \"\$H/out.log\""
assert_in_subshell "installer yields a broken binary and no npm: errors out (never claims success)" \
    "$mk_sandbox export FAKE_GROK_OUT=''; cat > \"\$B/curl\" <<'S'
#!/bin/sh
out=''; url=''
while [ \$# -gt 0 ]; do case \"\$1\" in -o) out=\"\$2\"; shift 2 ;; -*) shift ;; *) url=\"\$1\"; shift ;; esac; done
case \"\$url\" in */cli/stable) echo 1.2.3 ;; *install.sh) printf '#!/bin/bash\nmkdir -p \"\$HOME/.grok/bin\"; : > \"\$HOME/.grok/bin/grok\"; chmod +x \"\$HOME/.grok/bin/grok\"\n' > \"\$out\" ;; esac
S
chmod +x \"\$B/curl\"; export GROK_NPM_FALLBACK=0; bash '$SCRIPT' >\"\$H/out.log\" 2>&1; rc=\$?; [ \$rc -ne 0 ] && ! grep -q 'installed successfully' \"\$H/out.log\""

# --- rc files are never touched ----------------------------------------------
assert_in_subshell "never edits ~/.zshrc or ~/.bashrc" \
    "$mk_sandbox echo '# mine' > \"\$H/.zshrc\"; echo '# mine' > \"\$H/.bashrc\"; export SHELL=/bin/zsh; bash '$SCRIPT' >/dev/null 2>&1; [ \"\$(cat \"\$H/.zshrc\")\" = '# mine' ] && [ \"\$(cat \"\$H/.bashrc\")\" = '# mine' ]"

_test_report
