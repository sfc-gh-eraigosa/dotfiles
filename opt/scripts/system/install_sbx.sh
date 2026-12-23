#!/usr/bin/env bash
# ==============================================================================
# Docker Sandboxes (sbx) Setup — the sbx CLI plus the kvm group it needs
# ==============================================================================
# Why this exists:
#   * sbx runs coding agents in microVM sandboxes. Docker's docs: "The sbx CLI
#     and local sandbox compute are free to use, including for commercial
#     work." Cloud sandboxes are pay-as-you-go and are not set up here.
#   * Local sandboxes start only when the user can open /dev/kvm ("your user
#     account in the kvm group"). Fleet hosts ship /dev/kvm as root:kvm 0660
#     with nobody in the group, so this script adds $USER to it.
#   * Docker lists Ubuntu 24.04+ only (amd64 + arm64); its 24.04 package also
#     runs on Debian 13, so the Pis take that one. Rather than
#     piping get.docker.com into a root shell and adding an apt source, we
#     fetch the pinned .deb from github.com/docker/sbx-releases and verify it
#     against the SHA-256 digest GitHub records for that release asset.
#     Fail-closed: no digest, no install. Other distros (such as
#     Ubuntu 22.04 on the Jetson and WSL) get the kvm step and a SKIP note.
#   * Opt-in (gff install.tools.sbx, boolDefault false); `sbx login` is left
#     to the user (it opens a browser, or takes a PAT on headless hosts).
#
# Safe to re-run: a host already on SBX_VERSION downloads nothing, and a user
# already in the kvm group is left alone.
# Env overrides:
#   SBX_VERSION       release to install (default: versions.tsv `sbx` row, else 0.57.0)
#   SBX_FORCE=1       reinstall even when the wanted version is present
#   SBX_RELEASE_BASE  download base (default: https://github.com/docker/sbx-releases/releases/download)
#   SBX_API_BASE      GitHub API base for the asset digest (default: https://api.github.com)
#   SBX_OS_RELEASE    os-release file to read (default: /etc/os-release; tests)
#   SBX_KVM_DEV       KVM device to check (default: /dev/kvm; tests)
set -e

SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PINS_LIB="${SELF_DIR}/../../lib/pins.sh"
if [ -f "${PINS_LIB}" ]; then
    # shellcheck source=../../lib/pins.sh
    . "${PINS_LIB}"
fi
# Fail-open: without the lib (or the manifest) the hardcoded default applies.
command -v pins_want >/dev/null 2>&1 || pins_want() { printf '%s\n' "${2:-}"; }
command -v pins_latest_gh >/dev/null 2>&1 || pins_latest_gh() { return 1; }

SBX_VERSION="${SBX_VERSION:-$(pins_want sbx 0.57.0)}"
RELEASE_BASE="${SBX_RELEASE_BASE:-https://github.com/docker/sbx-releases/releases/download}"
API_BASE="${SBX_API_BASE:-https://api.github.com}"
OS_RELEASE="${SBX_OS_RELEASE:-/etc/os-release}"
KVM_DEV="${SBX_KVM_DEV:-/dev/kvm}"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
BLUE='\033[0;34m'
NC='\033[0m'

info() { echo -e "${BLUE}$*${NC}"; }
ok()   { echo -e "${GREEN}$*${NC}"; }
warn() { echo -e "${YELLOW}install_sbx: $*${NC}" >&2; }
die()  { echo -e "${RED}install_sbx: $*${NC}" >&2; exit 1; }

TMP_DIR=""
# `if`, not `[ … ] &&`: under set -e a false && in the EXIT trap would turn a
# successful run (nothing to clean) into exit status 1.
cleanup() { if [ -n "${TMP_DIR}" ]; then rm -rf "${TMP_DIR}"; fi; }
trap cleanup EXIT

if [ "$(uname -s)" != "Linux" ]; then
    info "SKIP sbx: this installer covers Linux only (macOS: brew install docker/tap/sbx; Windows: winget)."
    exit 0
fi

# Run a command as root: directly when we already are, via sudo otherwise.
if [ "$(id -u)" -eq 0 ]; then
    as_root() { "$@"; }
else
    as_root() { sudo "$@"; }
fi
can_root() { [ "$(id -u)" -eq 0 ] || sudo -n true 2>/dev/null || [ -t 0 ]; }

# --- 1. kvm group -------------------------------------------------------------
# Runs on every Linux host, supported distro or not: it is what local
# sandboxes need, and it is harmless where sbx is never installed.
SBX_USER="${USER:-$(id -un)}"
if [ ! -e "${KVM_DEV}" ]; then
    warn "${KVM_DEV} is missing: local sandboxes need KVM (enable virtualization, or nested virtualization in a VM). Cloud sandboxes still work."
elif id -nG "${SBX_USER}" 2>/dev/null | tr ' ' '\n' | grep -qx kvm; then
    ok "kvm group: ${SBX_USER} is already a member"
elif [ "$(id -u)" -eq 0 ] && [ "${SBX_USER}" = "root" ]; then
    ok "kvm group: running as root, nothing to add"
elif ! can_root; then
    warn "sudo needs a password and there is no terminal; not adding ${SBX_USER} to the kvm group. Re-run install.sh interactively."
else
    info "Adding ${SBX_USER} to the kvm group (for ${KVM_DEV})..."
    if as_root usermod -aG kvm "${SBX_USER}"; then
        ok "kvm group: added ${SBX_USER}. Log out and back in (or run: newgrp kvm) for it to apply."
    else
        warn "could not add ${SBX_USER} to the kvm group; local sandboxes will not start until that is fixed."
    fi
fi

# --- 2. sbx CLI -----------------------------------------------------------------
if [ "${SBX_VERSION}" = "latest" ]; then
    SBX_VERSION="$(pins_latest_gh docker/sbx-releases)" || die "could not resolve the latest sbx release"
fi
case "${SBX_VERSION}" in
    *[!0-9.]*|"") die "SBX_VERSION must look like 0.57.0 (got '${SBX_VERSION}')" ;;
esac

case "$(uname -m)" in
    x86_64|amd64)   SBX_ARCH="amd64" ;;
    arm64|aarch64)  SBX_ARCH="arm64" ;;
    *) info "SKIP sbx: no Docker Sandboxes build for $(uname -m)"; exit 0 ;;
esac

OS_ID=""
OS_VERSION_ID=""
if [ -r "${OS_RELEASE}" ]; then
    OS_ID="$(sed -n 's/^ID=//p' "${OS_RELEASE}" | tr -d '"' | head -n 1)"
    OS_VERSION_ID="$(sed -n 's/^VERSION_ID=//p' "${OS_RELEASE}" | tr -d '"' | head -n 1)"
fi
case "${OS_ID}:${OS_VERSION_ID}" in
    ubuntu:24.04) SBX_DISTRO="ubuntu2404" ;;
    ubuntu:26.04) SBX_DISTRO="ubuntu2604" ;;
    debian:13)
        # Proven on a Pi 5 (Debian 13, arm64) with sbx 0.57.0. The 26.04 package
        # is reported to need a newer glibc than Debian 13 has.
        SBX_DISTRO="ubuntu2404"
        info "Docker does not list Debian; using its Ubuntu 24.04 package, which runs on Debian 13."
        ;;
    *)
        info "SKIP sbx: no build for this distro (this host: ${OS_ID:-unknown} ${OS_VERSION_ID:-?}; needs Ubuntu 24.04+ or Debian 13)."
        exit 0
        ;;
esac

# The packaged version, from dpkg: an sbx earlier on PATH must not hide it.
installed_version() {
    dpkg-query -W -f '${Version}' docker-sbx 2>/dev/null | grep -oE '^[0-9]+\.[0-9]+\.[0-9]+' || true
}

# Name an sbx that comes before the packaged one on PATH.
warn_if_shadowed() {
    seen="$(sbx version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1)" || true
    if [ "${seen}" != "$1" ]; then
        warn "$(command -v sbx || echo 'no sbx') comes first on PATH and reports ${seen:-nothing}, not the installed $1."
    fi
}

HAVE="$(installed_version)"
if [ "${HAVE}" = "${SBX_VERSION}" ] && [ "${SBX_FORCE:-0}" != "1" ]; then
    ok "sbx already installed: docker-sbx (${HAVE})"
    warn_if_shadowed "${HAVE}"
    exit 0
fi

if ! can_root; then
    warn "sudo needs a password and there is no terminal; skipping the sbx package install. Re-run install.sh interactively."
    exit 0
fi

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

command -v curl >/dev/null 2>&1 || die "curl is required to download sbx"
ASSET="DockerSandboxes-linux-${SBX_ARCH}-${SBX_DISTRO}.deb"
TAG="v${SBX_VERSION}"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/install_sbx.XXXXXX")"

if [ -n "${HAVE}" ]; then
    info "Updating sbx ${HAVE} -> ${SBX_VERSION} (${ASSET})..."
else
    info "Installing sbx ${SBX_VERSION} (${ASSET})..."
fi

# The release publishes no checksums file; GitHub records each asset's SHA-256
# as `"digest": "sha256:<hex>"` in the release JSON. Split the JSON into one
# key per line and take the digest that follows the asset's own "name".
curl_api() {
    if [ -n "${GITHUB_TOKEN:-}" ]; then
        curl -fsSL -H "Accept: application/vnd.github+json" -H "Authorization: Bearer ${GITHUB_TOKEN}" "$1"
    else
        curl -fsSL -H "Accept: application/vnd.github+json" "$1"
    fi
}
curl_api "${API_BASE}/repos/docker/sbx-releases/releases/tags/${TAG}" > "${TMP_DIR}/release.json" \
    || die "could not fetch release ${TAG} metadata from ${API_BASE}"
# shellcheck disable=SC2020 # three single-char delimiters, each to a newline
SHA="$(tr ',{}' '\n\n\n' < "${TMP_DIR}/release.json" | awk -v want="${ASSET}" '
    /"name"[[:space:]]*:/ {
        v = $0; sub(/^[^:]*:[[:space:]]*"/, "", v); sub(/".*$/, "", v); cur = v; next
    }
    /"digest"[[:space:]]*:/ && cur == want {
        v = $0; sub(/^[^:]*:[[:space:]]*"sha256:/, "", v); sub(/".*$/, "", v); print tolower(v); exit
    }')"
# Fail closed: the release must carry a well-formed digest for this asset.
if [ "${#SHA}" -ne 64 ] || [ -n "$(printf '%s' "${SHA}" | tr -d '0-9a-f')" ]; then
    die "release ${TAG} lists no valid SHA-256 digest for ${ASSET}; refusing to install an unverified package"
fi

curl -fsSL "${RELEASE_BASE}/${TAG}/${ASSET}" -o "${TMP_DIR}/${ASSET}" || die "download failed: ${RELEASE_BASE}/${TAG}/${ASSET}"
ACTUAL="$(sha256_of "${TMP_DIR}/${ASSET}")"
[ "${ACTUAL}" = "${SHA}" ] || die "checksum mismatch for ${ASSET}: expected ${SHA}, got ${ACTUAL}"

# apt drops to the _apt user to read a local .deb; let it into the temp dir.
chmod 755 "${TMP_DIR}"
chmod 644 "${TMP_DIR}/${ASSET}"
# --allow-downgrades: a rolled-back pin must move the host back.
# NEEDRESTART_SUSPEND: do not restart unrelated services along the way.
set -- install -y --allow-downgrades
if [ "${SBX_FORCE:-0}" = "1" ]; then set -- "$@" --reinstall; fi
apt_get() { as_root env DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 apt-get "$@"; }
if ! apt_get "$@" "${TMP_DIR}/${ASSET}"; then
    info "Refreshing the apt package lists and retrying once..."
    apt_get update || warn "apt-get update reported problems"
    apt_get "$@" "${TMP_DIR}/${ASSET}" || die "apt-get install ${ASSET} failed"
fi

NOW="$(installed_version)"
[ -n "${NOW}" ] || die "docker-sbx is not installed after installing ${ASSET}"
[ "${NOW}" = "${SBX_VERSION}" ] || warn "installed ${ASSET} but the package reports ${NOW}"
warn_if_shadowed "${NOW}"
ok "Success! sbx ${NOW} (sha256 verified). Next: sbx login"
