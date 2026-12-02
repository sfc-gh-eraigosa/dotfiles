#!/usr/bin/env bash
# ==============================================================================
# herdr Setup — install the `herdr` agent terminal workspace into ~/opt/bin
# ==============================================================================
# Why this exists:
#   * herdr (https://github.com/herdrdev/herdr, Apache-2.0) ships static release
#     binaries for linux + macOS on x86_64 and aarch64. There is no apt package;
#     brew, mise and nix packages exist upstream, but this repo has no mise/nix
#     surface and a brew copy would lag the "track latest" policy below. One
#     script covers every host we run (WSL, macOS, Jetson, 64-bit Pi).
#   * The upstream installer (herdr.dev/install.sh, piped straight into a shell)
#     works, but cannot pin a version, lands in ~/.local/bin, and is a pattern
#     this repo avoids. We fetch the same release asset ourselves and verify the
#     SHA-256 herdr publishes in its manifest (https://herdr.dev/latest.json).
#     Fail-closed: no published checksum, no install.
#   * Tracks LATEST by default so `fleet update` keeps every host on the same
#     release. herdr's client/server protocol is versioned, so `herdr --remote`
#     between hosts on different releases is the thing to avoid. Pin with
#     HERDR_VERSION=x.y.z when a release misbehaves; the manifest carries
#     checksums for older releases too.
#   * `herdr update` (herdr's self-updater) writes over whichever binary it is
#     run from. That is harmless here — the next install.sh / fleet update
#     re-converges the host on the manifest version.
#
# Modes:
#   install_herdr.sh                # the binary            (install.sh --phase deps)
#   install_herdr.sh integrations   # agent integrations    (install.sh --phase config)
#   install_herdr.sh config         # managed config.toml   (install.sh --phase config)
#   install_herdr.sh plugins        # herdr plugins         (install.sh --phase deps)
#   install_herdr.sh server         # apply gff herdr.server.enabled now: off puts a
#                                   # guard at the remote path AND stops the server
#                                   # (install mode writes the guard, never stops)
#   install_herdr.sh doctor         # host readiness checks (dotfiles#262); also
#                                   # run best-effort at the end of `install`
#
#   `config` renders ai/herdr/config.toml into ~/.config/herdr/config.toml so
#   herdr follows the host terminal's light/dark appearance with the fleet
#   Solarized palette (a dark catppuccin sidebar on a Solarized Light terminal
#   is unreadable). The host OWNS the file: it is written when missing or when
#   it still carries the "managed by dotfiles" marker; a hand-edited file
#   without the marker is left alone (HERDR_CONFIG_FORCE=1 reclaims it, keeping
#   a .bak). A running server is reloaded best-effort so the change is live.
#
#   Plugins come from the manifest ai/herdr/plugins.tsv (one row per plugin:
#   name, herdr plugin id, owner/repo[/subdir], pinned ref, and optionally
#   the OSes it supports, e.g. `macos`). Each row is switched by
#   its own gff flag, install.herdr-plugin.<name>, declared in
#   .github/gff/features.yaml: `gff set install.herdr-plugin.<name> false`
#   turns one off on this host. A row without a declared flag never installs
#   (fail-closed: plugins are unsandboxed third-party code).
#
#   `plugins` runs `herdr plugin install <owner/repo> --ref <ref> --yes` for
#   each enabled row. A plugin runs its own build step at install time
#   (herdr-file-viewer downloads a checksummed prebuilt on x86_64 Linux/macOS
#   and builds with cargo elsewhere, hence install_rust.sh), so every ref is
#   PINNED to a reviewed release tag or commit and bumping it is a PR. Refs
#   are treated as immutable: a plugin already installed at the wanted ref is
#   a no-op with no network call (a reinstall rebuilds it, about a minute of
#   cargo on aarch64). HERDR_PLUGIN_FORCE=1 reinstalls anyway. A flag turned
#   off stops dotfiles installing and binding that plugin; it never
#   uninstalls one (`herdr plugin uninstall <id>` does, keeping its config).
#
#   `config` appends ai/herdr/plugins/<name>.toml (the plugin's keybindings)
#   for each enabled row whose plugin is actually installed, so a plugin's
#   keys ship with it and a failed or skipped install never leaves a dead
#   binding (herdr accepts bindings to plugins that do not exist). install.sh
#   therefore runs `plugins` before `config`.
#
#   `integrations` runs `herdr integration install <id>` for each id in
#   HERDR_INTEGRATIONS whose agent CLI is present on this host. Ordering
#   relative to install_antigravity_skills.sh no longer matters: that script
#   MERGES its `guards` entry into ~/.gemini/config/hooks.json and preserves
#   every other named hook (herdr's included). Claude's SessionStart hook
#   likewise survives the forced-settings merge (only hooks.PreToolUse /
#   DirectoryAdded are replaced).
#
# Safe to re-run. Env overrides:
#   HERDR_VERSION       release to install (default: latest from the manifest)
#   HERDR_INSTALL_DIR   target dir (default: ~/opt/bin)
#   HERDR_FORCE=1       reinstall even when the wanted version is already present
#   HERDR_INTEGRATIONS  space-separated integration ids
#                       (default: claude antigravity-cli grok)
#   HERDR_CONFIG_DIR    herdr config dir (default: ${XDG_CONFIG_HOME:-~/.config}/herdr)
#   HERDR_CONFIG_TEMPLATE  template to render (default: ai/herdr/config.toml in this repo)
#   HERDR_THEME_DARK    dark theme / no-report fallback (default: solarized)
#   HERDR_THEME_LIGHT   light theme (default: solarized-light)
#   HERDR_CONFIG_FORCE=1  overwrite a hand-edited (unmanaged) config.toml, keeping a .bak
#   HERDR_MANIFEST_URL  manifest location (default: https://herdr.dev/latest.json)
#   HERDR_MANIFEST_FILE use a local manifest file instead of fetching (tests)
#   HERDR_PLUGIN_FORCE=1   reinstall plugins already at the wanted ref
#   HERDR_PLUGINS_MANIFEST plugin manifest (default: ai/herdr/plugins.tsv in this repo)
#   HERDR_PLUGIN_KEYS_DIR  per-plugin keybinding fragments (default: ai/herdr/plugins in this repo)
#   HERDR_GFF              gff binary asked for a plugin flag or herdr.server.enabled
#                          when install.sh has not exported GFF_* (default: gff on
#                          PATH; a missing binary falls back to the declared defaults)
#   HERDR_FEATURES_FILE    declared flag defaults, the last resort (default:
#                          .github/gff/features.yaml in this repo)
#   HERDR_HOST_OS          override the detected OS (linux | macos) for the manifest's
#                          os column (tests)
set -e

MODE="${1:-install}"
HERDR_VERSION="${HERDR_VERSION:-latest}"
INSTALL_DIR="${HERDR_INSTALL_DIR:-${HOME}/opt/bin}"
REMOTE_LINK="${HERDR_REMOTE_LINK:-${HOME}/.local/bin/herdr}"
HERDR_INTEGRATIONS="${HERDR_INTEGRATIONS:-claude antigravity-cli grok}"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
CONFIG_DIR="${HERDR_CONFIG_DIR:-${XDG_CONFIG_HOME:-${HOME}/.config}/herdr}"
CONFIG_TEMPLATE="${HERDR_CONFIG_TEMPLATE:-${REPO_ROOT}/ai/herdr/config.toml}"
HERDR_THEME_DARK="${HERDR_THEME_DARK:-solarized}"
HERDR_THEME_LIGHT="${HERDR_THEME_LIGHT:-solarized-light}"
MANAGED_MARKER="managed by dotfiles"
MANIFEST_URL="${HERDR_MANIFEST_URL:-https://herdr.dev/latest.json}"
PLUGINS_MANIFEST="${HERDR_PLUGINS_MANIFEST:-${REPO_ROOT}/ai/herdr/plugins.tsv}"
PLUGIN_KEYS_DIR="${HERDR_PLUGIN_KEYS_DIR:-${REPO_ROOT}/ai/herdr/plugins}"
FEATURES_FILE="${HERDR_FEATURES_FILE:-${REPO_ROOT}/.github/gff/features.yaml}"
RELEASE_BASE="https://github.com/herdrdev/herdr/releases/download"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

info() { echo -e "${BLUE}$*${NC}"; }
ok()   { echo -e "${GREEN}$*${NC}"; }
warn() { echo -e "${YELLOW}install_herdr: $*${NC}" >&2; }
die()  { echo -e "${RED}install_herdr: $*${NC}" >&2; exit 1; }

# install.sh may run from a non-login shell (`fleet update` over ssh) where
# ~/opt/bin is not yet on PATH; make sure our own binary is resolvable.
case ":${PATH}:" in
    *":${INSTALL_DIR}:"*) ;;
    *) PATH="${INSTALL_DIR}:${PATH}" ;;
esac

TMP_DIR=""
# `if`, not `[ … ] &&`: under set -e a false && in the EXIT trap would turn a
# successful run (nothing to clean) into exit status 1.
cleanup() { if [ -n "${TMP_DIR}" ]; then rm -rf "${TMP_DIR}"; fi; }
trap cleanup EXIT

# ------------------------------------------------------------------------------
# Manifest access. herdr.dev/latest.json carries the current version plus, per
# target, the asset URL and SHA-256 — and a `releases.<version>` map with the
# same for older releases, so a pinned install can still be checksummed.
# jq is preferred (installed by the common core); python3 is the fallback.
# ------------------------------------------------------------------------------
MANIFEST=""
load_manifest() {
    if [ -n "${HERDR_MANIFEST_FILE:-}" ]; then
        [ -r "${HERDR_MANIFEST_FILE}" ] || die "manifest file not readable: ${HERDR_MANIFEST_FILE}"
        MANIFEST="${HERDR_MANIFEST_FILE}"
        return
    fi
    command -v curl >/dev/null 2>&1 || die "curl is required to fetch the release manifest"
    TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/install_herdr.XXXXXX")"
    MANIFEST="${TMP_DIR}/latest.json"
    curl -fsSL "${MANIFEST_URL}" -o "${MANIFEST}" || die "could not fetch ${MANIFEST_URL}"
}

# manifest_field <version|latest> <version|assets|sha256> <target>
manifest_field() {
    if command -v jq >/dev/null 2>&1; then
        if [ "$1" = "latest" ]; then
            case "$2" in
                version) jq -r '.version // empty' "${MANIFEST}" ;;
                *)       jq -r --arg k "$2" --arg t "$3" '.[$k][$t] // empty' "${MANIFEST}" ;;
            esac
        else
            case "$2" in
                version) jq -r --arg v "$1" 'if .releases[$v] then $v else empty end' "${MANIFEST}" ;;
                *)       jq -r --arg v "$1" --arg k "$2" --arg t "$3" '.releases[$v][$k][$t] // empty' "${MANIFEST}" ;;
            esac
        fi
    elif command -v python3 >/dev/null 2>&1; then
        python3 - "${MANIFEST}" "$1" "$2" "${3:-}" <<'PY'
import json, sys
path, ver, key, target = sys.argv[1:5]
with open(path) as fh:
    doc = json.load(fh)
node = doc if ver == "latest" else doc.get("releases", {}).get(ver)
if node is None:
    print("")
elif key == "version":
    print(doc.get("version", "") if ver == "latest" else ver)
else:
    print((node.get(key) or {}).get(target) or "")
PY
    else
        die "jq or python3 is required to read the release manifest"
    fi
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum < "$1" | awk '{ print $1 }'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 < "$1" | awk '{ print $1 }'
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 < "$1" | awk '{ print $NF }'
    else
        die "SHA-256 verification requires sha256sum, shasum, or openssl"
    fi
}

installed_version() {
    if [ -x "${INSTALL_DIR}/herdr" ]; then
        "${INSTALL_DIR}/herdr" --version 2>/dev/null | awk '{ print $2 }'
    fi
}

# ------------------------------------------------------------------------------
# Mode: install the binary
# ------------------------------------------------------------------------------
install_binary() {
    # --- OS / arch detection (matches the herdr release asset naming) ---
    case "$(uname -s)" in
        Linux)  HERDR_OS="linux" ;;
        Darwin) HERDR_OS="macos" ;;
        *) die "unsupported OS $(uname -s)" ;;
    esac
    case "$(uname -m)" in
        x86_64)        HERDR_ARCH="x86_64" ;;
        arm64|aarch64) HERDR_ARCH="aarch64" ;;
        armv7l|armv6l)
            # herdr publishes no 32-bit ARM build. A 64-bit Pi/Nano userland
            # reports aarch64 and is covered above.
            warn "no upstream build for $(uname -m) (32-bit ARM); skipping herdr"
            exit 0 ;;
        *) die "unsupported arch $(uname -m)" ;;
    esac
    TARGET="${HERDR_OS}-${HERDR_ARCH}"

    load_manifest
    WANT="$(manifest_field "${HERDR_VERSION}" version "")"
    [ -n "${WANT}" ] || die "release ${HERDR_VERSION} is not in the manifest (${MANIFEST_URL})"

    HAVE="$(installed_version)"
    if [ "${HAVE}" = "${WANT}" ] && [ "${HERDR_FORCE:-0}" != "1" ]; then
        ok "herdr already installed: ${INSTALL_DIR}/herdr (${HAVE})"
        link_remote_path
        report_shadowing
        check_clipboard_tool || true
        return 0
    fi

    URL="$(manifest_field "${HERDR_VERSION}" assets "${TARGET}")"
    [ -n "${URL}" ] || URL="${RELEASE_BASE}/v${WANT}/herdr-${TARGET}"
    SHA="$(manifest_field "${HERDR_VERSION}" sha256 "${TARGET}")"
    SHA="$(printf '%s' "${SHA}" | tr '[:upper:]' '[:lower:]')"
    # Fail closed: the manifest must publish a checksum for this exact
    # version+target, or we do not install.
    if [ "${#SHA}" -ne 64 ] || [ -n "$(printf '%s' "${SHA}" | tr -d '0-9a-f')" ]; then
        die "manifest has no valid SHA-256 checksum for herdr ${WANT} (${TARGET}); refusing to install an unverified binary"
    fi

    command -v curl >/dev/null 2>&1 || die "curl is required to download herdr"
    [ -n "${TMP_DIR}" ] || TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/install_herdr.XXXXXX")"
    DL="${TMP_DIR}/herdr"

    if [ -n "${HAVE}" ]; then
        info "Updating herdr ${HAVE} -> ${WANT} (${TARGET}) in ${INSTALL_DIR}..."
    else
        info "Installing herdr ${WANT} (${TARGET}) to ${INSTALL_DIR}/herdr..."
    fi
    curl -fsSL "${URL}" -o "${DL}" || die "download failed: ${URL}"

    ACTUAL="$(sha256_of "${DL}")"
    [ "${ACTUAL}" = "${SHA}" ] || die "checksum mismatch for ${URL}: expected ${SHA}, got ${ACTUAL}"
    chmod +x "${DL}"

    mkdir -p "${INSTALL_DIR}"
    # Clear any stale entry (including a dangling symlink) before moving the
    # verified binary into place. `-e` is false for a dangling symlink, so test
    # `-L` too.
    if [ -e "${INSTALL_DIR}/herdr" ] || [ -L "${INSTALL_DIR}/herdr" ]; then
        rm -f "${INSTALL_DIR}/herdr"
    fi
    mv "${DL}" "${INSTALL_DIR}/herdr"

    "${INSTALL_DIR}/herdr" --version >/dev/null 2>&1 || die "installed binary does not run: ${INSTALL_DIR}/herdr"
    ok "Success! $("${INSTALL_DIR}/herdr" --version | head -1) (sha256 verified)"
    link_remote_path
    report_shadowing
    check_clipboard_tool || true
}

# ------------------------------------------------------------------------------
# herdr.server.enabled — keep the server stopped on a host, herdr installed
# ------------------------------------------------------------------------------
# A remote client (`herdr --remote`, a saved machine) starts this host's
# server by running `~/.local/bin/herdr remote-client-bridge` over ssh, and
# starts it again every time it reconnects; `herdr server stop` on the host
# lasts seconds. With `gff set herdr.server.enabled false` the remote entry
# point is a small guard instead of the link: it refuses to start a server
# and hands everything else (--version, `server stop`, plugins) to the managed
# binary. herdr stays installed, and typing `herdr` on the host itself still
# works: that is a person choosing to use it. For the same reason only
# `install_herdr.sh server` stops a running server; the install mode (every
# `fleet update`) writes the guard and leaves a running server alone, because
# it cannot tell a session someone is sitting in from one a client started.
# Back on: `gff set herdr.server.enabled true`, then `install_herdr.sh server`
# (or the next install.sh), which puts the link back.
GUARD_MARKER="herdr-server-guard, managed by dotfiles"

# server_flag: "true", "false", or "" when the flag cannot be read (no gff,
# an unknown key), from install.sh's exported GFF_* value or gff itself.
server_flag() {
    _val="${GFF_HERDR_SERVER_ENABLED:-}"
    [ -n "${_val}" ] || _val="$(gff_query herdr.server.enabled)"
    case "${_val}" in true|false) printf '%s' "${_val}" ;; esac
}

# server_enabled: only an explicit "false" turns the server off (fail-open,
# like every install.* flag), with one exception: a host that already carries
# the guard was turned off on purpose, and an unreadable flag must not turn it
# back on. There the guard stays until gff says "true".
server_enabled() {
    case "$(server_flag)" in
        false) return 1 ;;
        true)  return 0 ;;
    esac
    if is_remote_guard "${REMOTE_LINK}"; then
        warn "herdr.server.enabled cannot be read (no gff?); this host has the server guard, so it stays disabled"
        return 1
    fi
    return 0
}

is_remote_guard() {
    [ -f "$1" ] && [ ! -L "$1" ] && grep -q "${GUARD_MARKER}" "$1" 2>/dev/null
}

render_remote_guard() {
    cat <<GUARD
#!/bin/sh
# ${GUARD_MARKER} (opt/scripts/system/install_herdr.sh).
# gff herdr.server.enabled is false on this host: nothing may start herdr's
# server through this path. Everything else goes to the managed binary.
# Back on: gff set herdr.server.enabled true && install_herdr.sh server
refuse() {
    echo "herdr: the server is disabled on this host (gff herdr.server.enabled=false)" >&2
    exit 78
}
case "\${1:-}" in
    remote-client-bridge) refuse ;;
    server)
        # only the subcommands that talk to a server, never one that starts it
        case "\${2:-}" in
            stop|reload-config|agent-manifests|update-agent-manifests|reload-agent-manifests) ;;
            *) refuse ;;
        esac ;;
esac
exec "$1" "\$@"
GUARD
}

write_remote_guard() {
    WANT_TARGET="${INSTALL_DIR}/herdr"
    if [ "${REMOTE_LINK}" = "${WANT_TARGET}" ]; then
        warn "herdr.server.enabled is false, but the remote path IS the managed binary (${REMOTE_LINK}); no guard can sit in front of it"
        return 0
    fi
    WANT_GUARD="$(render_remote_guard "${WANT_TARGET}")"
    if is_remote_guard "${REMOTE_LINK}" && [ "$(cat "${REMOTE_LINK}")" = "${WANT_GUARD}" ]; then
        return 0
    fi
    if [ -d "${REMOTE_LINK}" ] && [ ! -L "${REMOTE_LINK}" ]; then
        warn "${REMOTE_LINK} is a directory; cannot put the server guard there (herdr.server.enabled is false but not enforced for remote clients)"
        return 0
    fi
    mkdir -p "$(dirname "${REMOTE_LINK}")"
    # No rm first: mv replaces a link or a file in one step, so there is never
    # a moment with nothing here for a reconnecting client to fill with its own copy.
    printf '%s\n' "${WANT_GUARD}" > "${REMOTE_LINK}.tmp"
    chmod +x "${REMOTE_LINK}.tmp"
    mv "${REMOTE_LINK}.tmp" "${REMOTE_LINK}"
    ok "herdr server disabled on this host: ${REMOTE_LINK} now refuses remote clients (gff herdr.server.enabled=false)"
}

# stop_disabled_server: with the flag off, stop a server that is running now.
# Called by the `server` mode only (see the note above). The guard is what
# keeps it stopped; a stop that fails is said so, never reported as done.
stop_disabled_server() {
    server_enabled && return 0
    HERDR_BIN="${INSTALL_DIR}/herdr"
    [ -x "${HERDR_BIN}" ] || return 0
    if [ ! -e "${CONFIG_DIR}/herdr.sock" ]; then
        ok "herdr server: disabled on this host, and not running"
        return 0
    fi
    STOP_RC=0
    STOP_OUT="$("${HERDR_BIN}" server stop 2>&1)" || STOP_RC=$?
    [ -z "${STOP_OUT}" ] || printf '%s\n' "${STOP_OUT}" | sed 's/^/  /'
    if [ "${STOP_RC}" -eq 0 ]; then
        ok "herdr server: stopped (herdr.server.enabled is false)"
    else
        warn "herdr.server.enabled is false, but 'herdr server stop' failed (exit ${STOP_RC}); the server may still be running: stop it by hand"
        return 1
    fi
}

# Mode: server — apply herdr.server.enabled now, without a download.
apply_server_flag() {
    [ -x "${INSTALL_DIR}/herdr" ] || die "herdr is not installed (${INSTALL_DIR}/herdr); nothing to apply the flag to"
    link_remote_path
    if server_enabled; then
        ok "herdr server: enabled on this host (remote clients may start it)"
        return 0
    fi
    stop_disabled_server
}

# `herdr --remote` and `herdr machine add` find the remote binary through the
# remote's NON-interactive ssh shell (`command -v herdr`), then
# ~/.local/bin/herdr, and install their own copy there when neither is the
# matching version. That shell never has ~/opt/bin on PATH, so without this
# link every fleet host gets a second, unmanaged herdr in ~/.local/bin, or
# keeps a stale one there that remote clients then talk to. The link makes
# the managed binary the one they find, at the version install.sh converges.
link_remote_path() {
    WANT_TARGET="${INSTALL_DIR}/herdr"
    if ! server_enabled; then
        write_remote_guard
        return 0
    fi
    [ "${REMOTE_LINK}" = "${WANT_TARGET}" ] && return 0
    if [ -L "${REMOTE_LINK}" ] && [ "$(readlink "${REMOTE_LINK}")" = "${WANT_TARGET}" ]; then
        return 0
    fi
    if [ -d "${REMOTE_LINK}" ] && [ ! -L "${REMOTE_LINK}" ]; then
        warn "${REMOTE_LINK} is a directory; not linking it to ${WANT_TARGET} (herdr --remote will not find the managed binary)"
        return 0
    fi
    if is_remote_guard "${REMOTE_LINK}"; then
        info "herdr.server.enabled is on again: replacing the server guard at ${REMOTE_LINK} with the link"
    elif [ -f "${REMOTE_LINK}" ] && [ ! -L "${REMOTE_LINK}" ]; then
        OLD_VER="$("${REMOTE_LINK}" --version 2>/dev/null | awk '{ print $2 }')"
        info "Replacing standalone ${REMOTE_LINK} (${OLD_VER:-unknown version}) with a link to ${WANT_TARGET}"
    fi
    mkdir -p "$(dirname "${REMOTE_LINK}")"
    rm -f "${REMOTE_LINK}"
    ln -s "${WANT_TARGET}" "${REMOTE_LINK}"
    ok "Linked ${REMOTE_LINK} -> ${WANT_TARGET} (where herdr --remote looks)"
}

# A host bootstrapped with the upstream installer has a second copy in
# ~/.local/bin. Our profiles put ~/opt/bin first, so ours wins in login shells,
# but say so rather than leave two herdr binaries silently diverging.
report_shadowing() {
    RESOLVED="$(command -v herdr 2>/dev/null || true)"
    # Nor is our own server guard (herdr.server.enabled=false), which execs it.
    if [ "${RESOLVED}" = "${REMOTE_LINK}" ] && is_remote_guard "${REMOTE_LINK}"; then
        return 0
    fi
    # Our own remote-probe link resolves to the managed binary: not a shadow.
    if [ "${RESOLVED}" = "${REMOTE_LINK}" ] && [ "$(readlink "${REMOTE_LINK}" 2>/dev/null)" = "${INSTALL_DIR}/herdr" ]; then
        return 0
    fi
    if [ -n "${RESOLVED}" ] && [ "${RESOLVED}" != "${INSTALL_DIR}/herdr" ]; then
        warn "another herdr is earlier in PATH: ${RESOLVED} (probably the upstream installer's copy). Remove it or let ~/opt/bin win."
    fi
}

# ------------------------------------------------------------------------------
# Mode: doctor — host readiness checks beyond "does herdr run" (dotfiles#262)
# ------------------------------------------------------------------------------
# check_clipboard_tool: warn when no clipboard tool is on PATH for this
# session type. herdr's Linux clipboard path is wl-copy -> xclip -> xsel, and
# only when NONE of those exist does it fall back to emitting an OSC 52
# escape to the outer terminal — which most terminals (gnome-terminal/VTE:
# https://gitlab.gnome.org/GNOME/vte/-/issues/2495) silently drop. herdr still
# shows its "copied to clipboard" toast either way (OSC 52 is one-way and
# unconfirmable: https://github.com/herdrdev/herdr/issues/2399), so the only
# symptom is paste returning stale content — exactly what opened this issue.
# A fresh host must never silently fall into that path.
#
# macOS always has pbcopy/pbpaste, so the check is a no-op there. Otherwise:
# Wayland (WAYLAND_DISPLAY set) needs wl-copy; X11 (DISPLAY set) needs xclip
# or xsel (opt/profiles/packages.tsv installs both on every apt host as of
# this fix). Neither var set usually means a headless/SSH session with no
# local clipboard to write to regardless of tooling — see docs/macos-keys.md
# for the remote-session guidance (native clipboard is a server-side no-op
# there; only an OSC 52-capable local terminal or `herdr --remote` helps).
check_clipboard_tool() {
    case "$(uname -s)" in
        Darwin) return 0 ;;
    esac
    if [ -n "${WAYLAND_DISPLAY:-}" ]; then
        command -v wl-copy >/dev/null 2>&1 && return 0
        warn "Wayland session (\$WAYLAND_DISPLAY set) but wl-clipboard (wl-copy) is not on PATH — herdr copy will silently fail (falls back to an OSC 52 escape most terminals drop). Install wl-clipboard."
        return 1
    fi
    if [ -n "${DISPLAY:-}" ]; then
        if command -v xclip >/dev/null 2>&1 || command -v xsel >/dev/null 2>&1; then
            return 0
        fi
        warn "X11 session (\$DISPLAY set) but neither xclip nor xsel is on PATH — herdr copy will silently fail (falls back to an OSC 52 escape gnome-terminal/VTE drops: https://gitlab.gnome.org/GNOME/vte/-/issues/2495). Install xclip or xsel."
        return 1
    fi
    return 0
}

run_doctor() {
    check_clipboard_tool && ok "herdr doctor: clipboard tool OK for this session type"
}

# ------------------------------------------------------------------------------
# Mode: agent integrations
# ------------------------------------------------------------------------------
# herdr integration id -> the agent CLI whose presence means "install it here".
integration_cli() {
    case "$1" in
        claude)          echo "claude" ;;
        antigravity-cli) echo "agy" ;;
        codex)           echo "codex" ;;
        copilot)         echo "copilot" ;;
        opencode)        echo "opencode" ;;
        cursor)          echo "cursor-agent" ;;
        *)               echo "$1" ;;
    esac
}

install_integrations() {
    HERDR_BIN="${INSTALL_DIR}/herdr"
    [ -x "${HERDR_BIN}" ] || HERDR_BIN="$(command -v herdr 2>/dev/null || true)"
    if [ -z "${HERDR_BIN}" ]; then
        warn "herdr is not installed; skipping integrations (is install.tools.herdr enabled?)"
        return 0
    fi
    status=0
    for id in ${HERDR_INTEGRATIONS}; do
        cli="$(integration_cli "${id}")"
        if ! command -v "${cli}" >/dev/null 2>&1; then
            echo "  herdr integration ${id}: ${cli} not on this host; skipping"
            continue
        fi
        # Idempotent upstream: reports "current" when nothing changed.
        if "${HERDR_BIN}" integration install "${id}"; then
            ok "  herdr integration ${id}: installed"
        else
            warn "integration ${id} failed"
            status=1
        fi
    done
    return "${status}"
}

# ------------------------------------------------------------------------------
# Plugins: the manifest, their gff flags, and herdr's record of what is installed
# ------------------------------------------------------------------------------
# manifest_rows: "name plugin_id owner/repo[/subdir] ref [os]" per row, with
# comments and blank lines dropped.
manifest_rows() {
    [ -r "${PLUGINS_MANIFEST}" ] || return 0
    awk '!/^[[:space:]]*(#|$)/ { print $1, $2, $3, $4, $5 }' "${PLUGINS_MANIFEST}"
}

host_os() {
    if [ -n "${HERDR_HOST_OS:-}" ]; then echo "${HERDR_HOST_OS}"; return; fi
    case "$(uname -s)" in
        Linux)  echo linux ;;
        Darwin) echo macos ;;
        *)      echo other ;;
    esac
}

# os_matches <os column>: an empty column or `any` means every OS; otherwise a
# comma-separated list such as `macos` or `linux,macos`.
os_matches() {
    case "$1" in "" | any) return 0 ;; esac
    case ",$1," in *",$(host_os),"*) return 0 ;; esac
    return 1
}

# feature_default <key>: the boolDefault features.yaml declares for <key>, or
# "false" when the key is not declared.
feature_default() {
    [ -r "${FEATURES_FILE}" ] || { echo false; return; }
    awk -v key="$1" '
        $1 == "-" && $2 == "path:" { inkey = ($3 == key); next }
        inkey && $1 == "boolDefault:" { print $2; found = 1; exit }
        END { if (!found) print "false" }
    ' "${FEATURES_FILE}"
}

# gff_query <key>: the flag's effective value from gff itself (which layers
# the host's `gff set` overrides over the repo defaults), or "" when gff is
# absent or does not know the key.
gff_query() {
    GFF_BIN="${HERDR_GFF:-gff}"
    command -v "${GFF_BIN}" >/dev/null 2>&1 || return 0
    "${GFF_BIN}" --source "${REPO_ROOT}" get "$1" 2>/dev/null || true
}

# plugin_flag_on <name>: install.herdr-plugin.<name>. Resolution order:
#   1. the exported GFF_* value — what install.sh materialises before any
#      gate, and therefore authoritative inside a run;
#   2. gff itself, for a standalone `install_herdr.sh plugins|config` — so a
#      host's `gff set install.herdr-plugin.<name> true` is honoured without
#      a full install.sh (it was not: standalone runs saw only the defaults
#      and rendered every opt-in plugin off);
#   3. the declared default in features.yaml. Undeclared => off.
plugin_flag_on() {
    _key="install.herdr-plugin.$1"
    _var="GFF_$(printf '%s' "${_key}" | tr '[:lower:]' '[:upper:]' | tr '.-' '__')"
    eval "_val=\${${_var}:-}"
    [ -n "${_val}" ] || _val="$(gff_query "${_key}")"
    [ -n "${_val}" ] || _val="$(feature_default "${_key}")"
    [ "${_val}" = "true" ]
}

# require_json_reader: plugins.json is read with jq or python3. Neither means
# "installed?" cannot be answered, and an unanswerable question must not
# read as "no" (that reinstalls every plugin on every run). Called up front
# by both modes because a die inside a $(...) helper only exits the subshell.
require_json_reader() {
    [ -r "${CONFIG_DIR}/plugins.json" ] || return 0
    command -v jq >/dev/null 2>&1 || command -v python3 >/dev/null 2>&1 \
        || die "jq or python3 is required to read ${CONFIG_DIR}/plugins.json"
}

# valid_row <name> <id> <repo> <ref> <os>: the manifest row shape BOTH modes
# accept, checked before anything reaches the herdr CLI (option injection,
# path escapes). Warns and returns 1 on a bad row.
valid_row() {
    case "$1" in *[!A-Za-z0-9._-]*|*..*|"") warn "manifest row '$1': bad name (want [A-Za-z0-9._-]); skipping"; return 1 ;; esac
    case "$2" in *[!A-Za-z0-9._-]*|-*|*..*|"") warn "manifest row '$1': bad plugin id '$2'; skipping"; return 1 ;; esac
    case "$3" in
        *[!A-Za-z0-9._/-]*|-*|/*|*/|*//*|*..*|"") warn "manifest row '$1': repo '$3' is not owner/repo[/subdir]; skipping"; return 1 ;;
        */*) ;;
        *) warn "manifest row '$1': repo '$3' is not owner/repo[/subdir]; skipping"; return 1 ;;
    esac
    case "$4" in *[!A-Za-z0-9._/-]*|-*|*..*|"") warn "manifest row '$1' needs a pinned ref (release tag or commit); skipping"; return 1 ;; esac
    case "$5" in *[!a-z,]*) warn "manifest row '$1': bad os '$5' (want e.g. macos or linux,macos); skipping"; return 1 ;; esac
    return 0
}

# installed_plugin_field <plugin_id> <requested_ref|plugin_root|kind>: herdr's
# own record of an installed plugin (plugins.json). Empty when it is not
# installed (call require_json_reader first, so empty never means unreadable).
installed_plugin_field() {
    PLUGINS_JSON="${CONFIG_DIR}/plugins.json"
    [ -r "${PLUGINS_JSON}" ] || return 0
    if command -v jq >/dev/null 2>&1; then
        jq -r --arg id "$1" --arg f "$2" '.[]? | select(.plugin_id == $id)
            | (if $f == "plugin_root" then .plugin_root else .source[$f] end) // empty' \
            "${PLUGINS_JSON}" 2>/dev/null | head -1
    elif command -v python3 >/dev/null 2>&1; then
        python3 - "${PLUGINS_JSON}" "$1" "$2" <<'PY2'
import json, sys
path, pid, field = sys.argv[1:4]
try:
    with open(path) as fh:
        doc = json.load(fh)
except (OSError, ValueError):
    doc = []
for p in doc if isinstance(doc, list) else []:
    if p.get("plugin_id") == pid:
        node = p if field == "plugin_root" else (p.get("source") or {})
        print(node.get(field) or "")
        break
PY2
    fi
}

# herdr (0.9.0) runs a plugin's [[build]] in a temporary checkout with
# HERDR_PLUGIN_ROOT pointing at it, then moves the checkout into place, so a
# build step that symlinks to $HERDR_PLUGIN_ROOT leaves a dangling link.
# Re-point those links at the final root. Runs on every pass, so a host that
# installed the plugin earlier heals too.
fixup_plugin_links() {
    root="$(installed_plugin_field "$1" plugin_root)"
    if [ -z "${root}" ] || [ ! -d "${root}" ]; then return 0; fi
    case "$1" in
        ohmyzsh.shell)
            # Only a DANGLING custom/plugins/herdr (herdr's temp checkout) is
            # re-pointed, through the plugin's own link step; a live link —
            # including one the user chose — is left alone, like reviewr's.
            command -v zsh >/dev/null 2>&1 || return 0
            link="${ZSH_CUSTOM:-${ZSH:-${HOME}/.oh-my-zsh}/custom}/plugins/herdr"
            if [ -L "${link}" ] && [ ! -e "${link}" ]; then
                HERDR_PLUGIN_ROOT="${root}" zsh "${root}/bin/install-zsh-plugin" >/dev/null 2>&1 \
                    || warn "could not link herdr-ohmyzsh into Oh My Zsh (${ZSH})"
            fi
            ;;
        persiyanov.reviewr)
            # The two places its herdr/install.sh links the binary.
            for link in "${HOME}/.local/state/herdr/plugins/persiyanov.reviewr/bin/herdr-reviewr" \
                        "${HOME}/.local/bin/herdr-reviewr"; do
                if [ -L "${link}" ] && [ ! -e "${link}" ]; then
                    ln -sfn "${root}/bin/herdr-reviewr" "${link}"
                fi
            done
            ;;
    esac
}

install_plugins() {
    [ -r "${PLUGINS_MANIFEST}" ] || die "plugin manifest not readable: ${PLUGINS_MANIFEST}"
    HERDR_BIN="${INSTALL_DIR}/herdr"
    [ -x "${HERDR_BIN}" ] || HERDR_BIN="$(command -v herdr 2>/dev/null || true)"
    if [ -z "${HERDR_BIN}" ]; then
        warn "herdr is not installed; skipping plugins (is install.tools.herdr enabled?)"
        return 0
    fi
    # Plugin build steps may need cargo; install_rust.sh puts it here without
    # touching rc files, and install.sh may be a non-login shell.
    CARGO_BIN="${CARGO_HOME:-${HOME}/.cargo}/bin"
    case ":${PATH}:" in
        *":${CARGO_BIN}:"*) ;;
        *) if [ -d "${CARGO_BIN}" ]; then PATH="${CARGO_BIN}:${PATH}"; fi ;;
    esac
    # herdr-ohmyzsh links itself into $ZSH/custom/plugins at install time, and
    # install.sh is not an interactive zsh: resolve the clone the way
    # opt/profiles/.zshrc and oh-my-zsh_update.sh do.
    if [ -z "${ZSH:-}" ]; then
        if [ -d "${HOME}/.oh-my-zsh" ]; then ZSH="${HOME}/.oh-my-zsh"; else ZSH="${GIT_WORKSPACE:-${HOME}/git}/oh-my-zsh"; fi
        export ZSH
    fi
    require_json_reader
    status=0
    rows="$(manifest_rows)"
    [ -n "${rows}" ] || { echo "  herdr plugins: manifest lists none"; return 0; }
    while read -r name id repo ref os; do
        valid_row "${name}" "${id}" "${repo}" "${ref}" "${os}" || { status=1; continue; }
        if ! plugin_flag_on "${name}"; then
            echo "  herdr plugin ${name}: off (gff install.herdr-plugin.${name})"
            continue
        fi
        if ! os_matches "${os}"; then
            echo "  herdr plugin ${name}: ${os} only; skipped on $(host_os)"
            continue
        fi
        # A plugin someone `herdr plugin link`ed (source.kind local) is that
        # developer's checkout; a managed install over it would replace it.
        have_kind="$(installed_plugin_field "${id}" kind)"
        if [ -n "${have_kind}" ] && [ "${have_kind}" != "github" ]; then
            echo "  herdr plugin ${name}: installed from ${have_kind} (herdr plugin link); leaving it alone"
            continue
        fi
        have_ref="$(installed_plugin_field "${id}" requested_ref)"
        if [ "${have_ref}" = "${ref}" ] && [ "${HERDR_PLUGIN_FORCE:-0}" != "1" ]; then
            ok "  herdr plugin ${name}: already installed at ${ref}"
            fixup_plugin_links "${id}"
            continue
        fi
        if [ -n "${have_ref}" ]; then
            info "  herdr plugin ${name}: ${have_ref} -> ${ref}..."
        else
            info "  herdr plugin ${name}: installing ${repo}@${ref}..."
        fi
        # </dev/null: `read` owns stdin in this loop; the install must not eat
        # it. herdr's install preview is shown only when the install fails.
        if plugin_out="$("${HERDR_BIN}" plugin install "${repo}" --ref "${ref}" --yes 2>&1 </dev/null)"; then
            ok "  herdr plugin ${name}: installed at ${ref}"
            fixup_plugin_links "${id}"
        else
            printf '%s\n' "${plugin_out}" | tail -n 20 | sed 's/^/    /' >&2
            warn "plugin ${name} (${repo}@${ref}) failed to install"
            status=1
        fi
    done <<EOF_ROWS
${rows}
EOF_ROWS
    return "${status}"
}

# ------------------------------------------------------------------------------
# Mode: managed config.toml
# ------------------------------------------------------------------------------
render_config() {
    sed -e "s|@HERDR_THEME_DARK@|${HERDR_THEME_DARK}|g" \
        -e "s|@HERDR_THEME_LIGHT@|${HERDR_THEME_LIGHT}|g" "${CONFIG_TEMPLATE}"
    render_plugin_keys
}

# Append the keybinding fragment (ai/herdr/plugins/<name>.toml) of every
# enabled manifest row for this OS whose plugin is installed, in manifest
# order. Rows without a fragment add nothing. Warnings go to stderr; stdout
# is the config.
render_plugin_keys() {
    manifest_rows | while read -r name id repo ref os; do
        valid_row "${name}" "${id}" "${repo}" "${ref}" "${os}" || continue
        plugin_flag_on "${name}" || continue
        os_matches "${os}" || continue
        if [ -z "$(installed_plugin_field "${id}" plugin_root)" ]; then
            warn "plugin ${name} is on but not installed; its keys are not bound (run install_herdr.sh plugins, then config)"
            continue
        fi
        frag="${PLUGIN_KEYS_DIR}/${name}.toml"
        [ -r "${frag}" ] || continue
        printf '\n'
        cat "${frag}"
    done
}

# Best-effort: only when a server is up (its API socket exists). Never fails
# the install; the next `herdr` launch reads the file anyway.
reload_running_server() {
    HERDR_BIN="${INSTALL_DIR}/herdr"
    [ -x "${HERDR_BIN}" ] || HERDR_BIN="$(command -v herdr 2>/dev/null || true)"
    [ -n "${HERDR_BIN}" ] || return 0
    [ -e "${CONFIG_DIR}/herdr.sock" ] || return 0
    if "${HERDR_BIN}" server reload-config 2>&1 | sed 's/^/  /'; then
        ok "  herdr: running server reloaded config"
    else
        warn "running server did not reload config (it will apply on next launch)"
    fi
}

install_config() {
    [ -r "${CONFIG_TEMPLATE}" ] || die "config template not readable: ${CONFIG_TEMPLATE}"
    require_json_reader
    for t in "${HERDR_THEME_DARK}" "${HERDR_THEME_LIGHT}"; do
        case "${t}" in
            *[!a-z0-9-]*|"") die "theme names must match [a-z0-9-]+ (got '${t}')" ;;
        esac
    done
    TARGET="${CONFIG_DIR}/config.toml"
    WANT_CONTENT="$(render_config)"

    if [ -e "${TARGET}" ]; then
        if ! grep -q "${MANAGED_MARKER}" "${TARGET}"; then
            if [ "${HERDR_CONFIG_FORCE:-0}" != "1" ]; then
                warn "${TARGET} is hand-edited (no '${MANAGED_MARKER}' marker); leaving it alone. Set HERDR_CONFIG_FORCE=1 to replace it (a .bak is kept)."
                return 0
            fi
            cp -p "${TARGET}" "${TARGET}.bak"
            info "Replacing hand-edited ${TARGET} (backup: ${TARGET}.bak)..."
        elif [ "$(cat "${TARGET}")" = "${WANT_CONTENT}" ]; then
            ok "herdr config up to date: ${TARGET}"
            return 0
        else
            info "Updating managed ${TARGET}..."
        fi
    else
        info "Seeding ${TARGET} (theme: ${HERDR_THEME_DARK} / ${HERDR_THEME_LIGHT}, follows host appearance)..."
    fi

    mkdir -p "${CONFIG_DIR}"
    # Write-then-rename so a reload never sees a half-written file.
    printf '%s\n' "${WANT_CONTENT}" > "${TARGET}.tmp"
    mv "${TARGET}.tmp" "${TARGET}"
    ok "  herdr config written: ${TARGET}"
    reload_running_server
}

case "${MODE}" in
    install)      install_binary ;;
    server)       apply_server_flag ;;
    integrations) install_integrations ;;
    config)       install_config ;;
    plugins)      install_plugins ;;
    doctor)       run_doctor ;;
    *) die "unknown mode '${MODE}' (expected: install | integrations | config | plugins | server | doctor)" ;;
esac
