#!/bin/bash
#
# Grok Build CLI (`grok`, xAI) installation script
#
# Cross-platform installer, one code path for every host we run:
#   - Raspberry Pi, NVIDIA Jetson, DGX Spark (aarch64 Linux), x86_64 Linux
#   - macOS (arm64 / x86_64)
#   - WSL2 (treated as Linux; the native Windows binary is installed by the
#     Desktop deploy — opt/Desktop/Apps/scripts/install-grok.ps1)
#
# How: xAI's own installer (https://x.ai/cli/install.sh) is DOWNLOADED to a
# temp file (never piped into a shell) and run with SHELL=/bin/false. That
# matters: left alone, it appends a PATH block to ~/.zshrc / ~/.bashrc and
# follows symlinks — and our rc files are symlinks into this checkout. Our
# profiles own PATH; the installer's ~/.local/bin links are enough for it.
#
# Integrity: xAI publishes no checksum — the installer only runs the new
# binary's `--version` and keeps the old install if that fails. This script
# adds what it can: the pin (GROK_VERSION=X.Y.Z, validated), an HTTPS-only
# fetch, a health check, and an npm fallback when the native binary will not
# run (e.g. an old-glibc Jetson image). Spike evidence:
# docs/mbo/plans/grok-cli/evidence/spike/FINDINGS.md.
#
# Idempotent and cheap to re-run: it fetches the (tiny) channel pointer and
# only runs the installer when the binary is missing, unhealthy (truncated), or
# older than the channel's version. Health uses `--version` only — every other
# grok subcommand demands a sign-in.
#
# Env: GROK_VERSION (pin), GROK_CHANNEL (stable|alpha|enterprise, default
# stable), GROK_NPM_FALLBACK=0 (disable the npm fallback), GROK_INSTALL_URL.
# Gated by the OPT-IN gff flag install.tools.grok in install.sh (not here).

GROK_INSTALL_URL="${GROK_INSTALL_URL:-https://x.ai/cli/install.sh}"
GROK_CHANNEL_BASE="${GROK_CHANNEL_BASE:-https://x.ai/cli}"
GROK_CHANNEL="${GROK_CHANNEL:-stable}"
GROK_NPM_PKG="@xai-official/grok"
GROK_PROC_VERSION="${GROK_PROC_VERSION:-/proc/version}"

# shellcheck source=../../lib/npm_allow_scripts.sh
_npm_allow_lib="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../lib" 2>/dev/null && pwd)/npm_allow_scripts.sh"
[ -f "${_npm_allow_lib}" ] && . "${_npm_allow_lib}"

# Echo one of: macos | wsl | linux | unknown
detect_platform() {
    case "$(uname -s)" in
        Darwin*) echo "macos" ;;
        Linux*)
            if grep -qi microsoft "$GROK_PROC_VERSION" 2>/dev/null; then
                echo "wsl"
            else
                echo "linux"
            fi
            ;;
        *) echo "unknown" ;;
    esac
}

# Exit 0 when the grok binary at $1 is usable: a non-empty file (test -s
# follows symlinks, so a dangling link fails) whose `--version` prints a dotted
# version. A 0-byte executable exits 0 and prints nothing. stdin is /dev/null
# and the call is bounded by `timeout` when available (macOS has none).
grok_binary_healthy() {
    [ -s "$1" ] || return 1
    if command -v timeout >/dev/null 2>&1; then
        timeout 20 "$1" --version </dev/null 2>/dev/null | grep -Eq '[0-9]+\.[0-9]+'
    else
        "$1" --version </dev/null 2>/dev/null | grep -Eq '[0-9]+\.[0-9]+'
    fi
}

# Echo the X.Y.Z[-suffix] of the grok at $1 ("grok 1.0.92 (hash)"), or nothing.
installed_version() {
    "$1" --version </dev/null 2>/dev/null \
        | sed -n 's/^grok \([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*[A-Za-z0-9._-]*\).*/\1/p' | head -1
}

# Exit 0 when dotted version $1 is strictly lower than $2 (numeric per field;
# awk, not `sort -V`, which BSD sort lacks).
version_lt() {
    awk -v a="${1%%-*}" -v b="${2%%-*}" 'BEGIN {
        na = split(a, x, "."); nb = split(b, y, "."); n = (na > nb) ? na : nb
        for (i = 1; i <= n; i++) {
            if (x[i] + 0 < y[i] + 0) exit 0
            if (x[i] + 0 > y[i] + 0) exit 1
        }
        exit 1
    }'
}

valid_version() {
    printf '%s' "$1" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9._]+)?$'
}

# Echo the channel's latest version, or nothing when unreachable / not a version.
latest_version() {
    local body
    body="$(curl -fsSL --proto '=https' --max-time 20 "${GROK_CHANNEL_BASE}/${GROK_CHANNEL}" 2>/dev/null \
        | tr -d '\r' | head -n1 | tr -d '[:space:]')" || return 0
    valid_version "$body" && printf '%s\n' "$body"
    return 0
}

# Download xAI's installer to a temp file, then run it from the file.
install_via_script() {
    local version="${1:-}" tmp rc
    command -v curl >/dev/null 2>&1 || { echo "ERROR: curl is required to install grok." >&2; return 1; }
    tmp="$(mktemp "${TMPDIR:-/tmp}/grok-install.XXXXXX")" || return 1
    if ! curl -fsSL --proto '=https' -o "$tmp" "$GROK_INSTALL_URL"; then
        rm -f "$tmp"
        echo "ERROR: could not download $GROK_INSTALL_URL" >&2
        return 1
    fi
    # SHELL=/bin/false: the installer picks the rc file to edit from $SHELL.
    if [ -n "$version" ]; then
        SHELL=/bin/false GROK_CHANNEL="$GROK_CHANNEL" bash "$tmp" "$version"
    else
        SHELL=/bin/false GROK_CHANNEL="$GROK_CHANNEL" bash "$tmp"
    fi
    rc=$?
    rm -f "$tmp"
    return "$rc"
}

# Fallback when the native binary will not run (old glibc, blocked host):
# xAI's npm package, through the same nvm node the other CLIs use.
install_via_npm() {
    [ "${GROK_NPM_FALLBACK:-1}" = "0" ] && return 1
    export NVM_DIR="$HOME/.nvm"
    # Source nvm WITHOUT --no-use, as claude_install.sh does: this script is not an
    # interactive shell (the profiles lazy-load nvm), so no node is on PATH until nvm
    # activates one — and this fallback exists for the hosts where that matters.
    # shellcheck disable=SC1091
    [ -s "$NVM_DIR/nvm.sh" ] && . "$NVM_DIR/nvm.sh"
    if ! command -v npm >/dev/null 2>&1; then
        if command -v nvm >/dev/null 2>&1; then
            echo "  npm not found; installing the latest LTS node via nvm..."
            nvm install --lts >/dev/null 2>&1 || true
            nvm alias default 'lts/*' >/dev/null 2>&1 || true
            nvm use default >/dev/null 2>&1 || true
        fi
        command -v npm >/dev/null 2>&1 || { echo "  npm not available (and no nvm to provide it); no fallback." >&2; return 1; }
    fi
    if command -v npm_allow_scripts >/dev/null 2>&1; then
        npm_allow_scripts "$GROK_NPM_PKG"
    fi
    echo "Installing $GROK_NPM_PKG via npm (fallback)..."
    npm install -g "$GROK_NPM_PKG"
}

# Where the xAI installer puts the binary (its own default).
grok_bin_path() {
    echo "${GROK_BIN_PATH:-$HOME/.grok/bin/grok}"
}

main() {
    set -u
    local platform bin alt version cur latest need=""
    platform="$(detect_platform)"
    echo "Detected platform: $platform ($(uname -m))"
    case "$platform" in
        macos|linux|wsl) ;;
        *) echo "ERROR: Unsupported platform: $(uname -s)" >&2; return 1 ;;
    esac

    version="${GROK_VERSION:-}"
    if [ -n "$version" ] && ! valid_version "$version"; then
        echo "ERROR: GROK_VERSION must look like X.Y.Z (got '$version')." >&2
        return 1
    fi

    bin="$(grok_bin_path)"
    # No native binary, but a healthy grok elsewhere on PATH (the npm fallback on a
    # host whose native build will not run): judge THAT one. Otherwise every re-run
    # sees "missing", re-downloads xAI's installer, fails the same way, and reinstalls
    # the npm package again.
    if [ ! -e "$bin" ] && [ ! -L "$bin" ]; then
        alt="$(command -v grok 2>/dev/null || true)"
        if [ -n "$alt" ] && grok_binary_healthy "$alt"; then bin="$alt"; fi
    fi
    if [ ! -e "$bin" ] && [ ! -L "$bin" ]; then
        need="missing"
    elif ! grok_binary_healthy "$bin"; then
        echo "WARNING: $bin is broken (empty, dangling link, or no version output) — reinstalling."
        need="broken"
    else
        cur="$(installed_version "$bin")"
        if [ -n "$version" ]; then
            [ "$cur" = "$version" ] || need="pin"
        else
            latest="$(latest_version)"
            if [ -n "$latest" ] && [ -n "$cur" ] && version_lt "$cur" "$latest"; then
                need="outdated"
            fi
        fi
    fi

    if [ -z "$need" ]; then
        echo "Grok Build up to date: $(installed_version "$bin")"
    else
        echo "Installing Grok Build ($need)..."
        install_via_script "$version" || echo "WARNING: xAI installer failed." >&2
        if ! grok_binary_healthy "$bin"; then
            echo "WARNING: native grok is not usable; trying the npm fallback." >&2
            install_via_npm || true
        fi
    fi

    # Verify: the binary on PATH, else the installer's own path.
    local on_path; on_path="$(command -v grok 2>/dev/null || true)"
    if grok_binary_healthy "${on_path:-$bin}"; then
        echo "Grok Build installed successfully: $("${on_path:-$bin}" --version </dev/null 2>/dev/null | head -1)"
        echo "Run 'grok login' (headless: 'grok login --device-code') to sign in."
        [ -n "$on_path" ] || echo "NOTE: 'grok' is not on PATH yet; open a new shell: grok is reached through xAI's ~/.local/bin link, which the profiles already put on PATH."
        return 0
    fi
    echo "ERROR: grok is missing or broken after install (looked at ${on_path:-$bin})." >&2
    echo "       Retry by hand: curl -fsSL $GROK_INSTALL_URL -o /tmp/grok-install.sh && SHELL=/bin/false bash /tmp/grok-install.sh" >&2
    return 1
}

# Run only when executed directly; sourcing (the test driver) loads the
# functions without performing an install.
if [ "${BASH_SOURCE[0]}" = "${0}" ]; then
    main "$@"
fi
