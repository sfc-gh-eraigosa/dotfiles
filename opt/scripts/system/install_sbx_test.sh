#!/usr/bin/env bash
# Test driver for opt/scripts/system/install_sbx.sh
#
# What must hold:
#   * the .deb is verified against the SHA-256 digest in the release JSON, and
#     a missing, malformed or mismatched digest is REFUSED (fail-closed);
#   * $USER is added to the kvm group when /dev/kvm exists and they are not in
#     it — on every Linux host, supported distro or not — and left alone when
#     they already are;
#   * sbx installs on Ubuntu 24.04/26.04 and Debian 13 (which takes the 24.04
#     package); other distros SKIP with exit 0;
#   * a host already on SBX_VERSION is a no-op with no download;
#   * no password-less sudo and no terminal: skip with a warning, never hang;
#   * install.sh gates it fail-CLOSED (gff_opt_in, boolDefault false) as a
#     deps-phase key, and fleet pins apply knows the same gate.
#
# Network and root are never touched: curl reads file:// fixtures; uname, id,
# sudo, usermod, apt-get and sbx are stubs that record what they were asked.
#
# Run: bash opt/scripts/system/install_sbx_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../../.." && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

SCRIPT="${SELF_DIR}/install_sbx.sh"
INSTALL_SH="${REPO_ROOT}/install.sh"
FEATURES="${REPO_ROOT}/.github/gff/features.yaml"
VERSIONS="${REPO_ROOT}/opt/profiles/versions.tsv"
PINS_APPLY="${REPO_ROOT}/sdk/fleet/cmd/pins_apply.go"

assert_file_exists "${SCRIPT}" "install_sbx.sh exists"
assert_exit_code 0 "parses with bash -n" bash -n "${SCRIPT}"
set +e

# --- source-level ------------------------------------------------------------
assert_grep "verifies against the GitHub asset digest" '"digest"' "${SCRIPT}"
assert_grep "fails closed on a missing digest" 'refusing to install an unverified package' "${SCRIPT}"
assert_grep_negative "never pipes a remote script into a shell" 'curl[^|]*\|[[:space:]]*(sudo[[:space:]]+)?(ba)?sh' "${SCRIPT}"
assert_grep "maps aarch64 (Spark)" 'arm64\|aarch64\) +SBX_ARCH="arm64"' "${SCRIPT}"
assert_grep "maps x86_64 (gigabyte)" 'x86_64\|amd64\) +SBX_ARCH="amd64"' "${SCRIPT}"

# --- fixtures ------------------------------------------------------------------
TMP="$(mktemp -d "${TMPDIR:-/tmp}/install_sbx_test.XXXXXX")"
trap 'rm -rf "${TMP}"' EXIT
BIN="${TMP}/stubs"; STATE="${TMP}/state"; mkdir -p "${BIN}" "${STATE}"

# shellcheck disable=SC2016 # stub bodies expand when they run
{
printf '#!/bin/sh\ncase "$1" in -s) echo Linux ;; -m) cat "%s/arch" ;; *) echo Linux ;; esac\n' "${STATE}" > "${BIN}/uname"
printf '#!/bin/sh\ncase "$1" in -u) echo 1000 ;; -un) echo tester ;; -nG) cat "%s/groups" ;; *) echo tester ;; esac\n' "${STATE}" > "${BIN}/id"
printf '#!/bin/sh\nif [ "$1" = "-n" ]; then [ -e "%s/nosudo" ] && exit 1; exit 0; fi\nexec "$@"\n' "${STATE}" > "${BIN}/sudo"
printf '#!/bin/sh\necho "usermod $*" >> "%s/log"\n[ -e "%s/nousermod" ] && exit 6\nprintf " kvm" >> "%s/groups"\n' "${STATE}" "${STATE}" "${STATE}" > "${BIN}/usermod"
printf '#!/bin/sh\n[ -s "%s/sbx_version" ] || exit 127\necho "sbx version v$(cat "%s/sbx_version") (fixture)"\n' "${STATE}" "${STATE}" > "${BIN}/sbx"
}
# apt-get "installs" the fixture .deb: its content is the version it carries.
# Like the real one it refuses a downgrade without --allow-downgrades, and
# fails until `update` has run while $STATE/stale exists.
cat > "${BIN}/apt-get" <<STUB
#!/bin/sh
echo "apt-get \$* [needrestart=\${NEEDRESTART_SUSPEND:-}]" >> "${STATE}/log"
[ "\$1" = update ] && { rm -f "${STATE}/stale"; exit 0; }
[ -e "${STATE}/stale" ] && exit 100
for a; do case "\$a" in *.deb)
    have=\$(cat "${STATE}/sbx_version" 2>/dev/null); want=\$(cat "\$a")
    if [ -n "\$have" ] && [ "\$have" != "\$want" ] && [ "\$(printf '%s\n%s\n' "\$have" "\$want" | sort -V | tail -1)" = "\$have" ]; then
        case " \$* " in *" --allow-downgrades "*) ;; *) exit 100 ;; esac
    fi
    cp "\$a" "${STATE}/sbx_version" ;;
esac; done
STUB
# shellcheck disable=SC2016 # the stub expands it when it runs
printf '#!/bin/sh\n[ -s "%s/sbx_version" ] || exit 1\nprintf "%%s-1~ubuntu.24.04~noble" "$(cat "%s/sbx_version")"\n' "${STATE}" "${STATE}" > "${BIN}/dpkg-query"
chmod +x "${BIN}"/*

REL="${TMP}/releases"; API="${TMP}/api"
sum_of() { if command -v sha256sum >/dev/null 2>&1; then sha256sum < "$1" | awk '{ print $1 }'; else shasum -a 256 < "$1" | awk '{ print $1 }'; fi; }
make_release() {  # make_release <version> [digest override for the arm64 2404 deb]
    mkdir -p "${REL}/v${1}" "${API}/repos/docker/sbx-releases/releases/tags"
    json='{"tag_name":"v'"$1"'","assets":['
    for a in amd64 arm64; do
        for d in ubuntu2404 ubuntu2604; do
            f="DockerSandboxes-linux-${a}-${d}.deb"
            printf '%s' "$1" > "${REL}/v${1}/${f}"
            dg="sha256:$(sum_of "${REL}/v${1}/${f}")"
            if [ "${a}-${d}" = "arm64-ubuntu2404" ] && [ -n "${2:-}" ]; then dg="$2"; fi
            json="${json}"'{"url":"x","name":"'"${f}"'","uploader":{"login":"docker"},"size":1,"digest":"'"${dg}"'"},'
        done
    done
    printf '%s{"name":"zz.sbom.json","digest":"sha256:%s"}]}\n' "${json}" "$(printf 'a%.0s' $(seq 1 64))" \
        > "${API}/repos/docker/sbx-releases/releases/tags/v${1}"
}
make_release 0.57.0
make_release 0.58.0

printf 'ID=ubuntu\nVERSION_ID="24.04"\n' > "${TMP}/ubuntu2404"
printf 'ID=ubuntu\nVERSION_ID="22.04"\n' > "${TMP}/ubuntu2204"
printf 'ID=debian\nVERSION_ID="13"\n' > "${TMP}/debian13"
printf 'ID=debian\nVERSION_ID="12"\n' > "${TMP}/debian12"
touch "${TMP}/kvm"

reset_host() {  # reset_host <arch> <groups>
    rm -f "${STATE}"/*; printf '%s\n' "$1" > "${STATE}/arch"; printf '%s' "$2" > "${STATE}/groups"; : > "${STATE}/log"
}
run_sbx() {  # run_sbx <os-release> [VAR=value ...]
    _os="$1"; shift
    env -u SBX_VERSION -u SBX_FORCE -u GITHUB_TOKEN PATH="${BIN}:${PATH}" USER=tester \
        SBX_RELEASE_BASE="file://${REL}" SBX_API_BASE="file://${API}" \
        SBX_OS_RELEASE="${_os}" SBX_KVM_DEV="${TMP}/kvm" "$@" bash "${SCRIPT}" < /dev/null 2>&1
}

# 1. Fresh Ubuntu 24.04 arm64 host, not in kvm: both steps run.
reset_host aarch64 "tester adm"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "fresh host exits 0"
assert_eq "$(grep -c '^usermod -aG kvm tester$' "${STATE}/log")" "1" "tester is added to the kvm group"
assert_eq "$(grep -c 'apt-get install -y .*/DockerSandboxes-linux-arm64-ubuntu2404.deb' "${STATE}/log")" "1" "the arm64 24.04 .deb is installed"
assert_eq "$(printf '%s' "${out}" | grep -c 'sha256 verified')" "1" "success says it verified the digest"
assert_eq "$(printf '%s' "${out}" | grep -c 'newgrp kvm')" "1" "the re-login hint is printed"

# 2. Re-run: already in kvm and on the pin -> no usermod, no download.
mv "${REL}" "${REL}.away"; : > "${STATE}/log"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "already-installed exits 0"
assert_eq "$(wc -l < "${STATE}/log" | tr -d ' ')" "0" "re-run touches neither usermod nor apt-get"
assert_eq "$(printf '%s' "${out}" | grep -c 'sbx already installed: .*(0.57.0)')" "1" "already-installed is reported"
mv "${REL}.away" "${REL}"

# 3. A different pin upgrades.
out="$(run_sbx "${TMP}/ubuntu2404" SBX_VERSION=0.58.0)"; rc=$?
assert_eq "${rc}" "0" "version change exits 0"
assert_eq "$(printf '%s' "${out}" | grep -c 'Updating sbx 0.57.0 -> 0.58.0')" "1" "version change is reported"

# 4. Unsupported distros: kvm step still runs, sbx is skipped, exit 0.
for os in debian12 ubuntu2204; do
    reset_host aarch64 "tester"
    out="$(run_sbx "${TMP}/${os}")"; rc=$?
    assert_eq "${rc}" "0" "${os}: exits 0"
    assert_eq "$(grep -c '^usermod -aG kvm tester$' "${STATE}/log")" "1" "${os}: kvm group still added"
    assert_eq "$(grep -c '^apt-get' "${STATE}/log")" "0" "${os}: no package install"
    assert_eq "$(printf '%s' "${out}" | grep -c 'SKIP sbx: no build for this distro')" "1" "${os}: SKIP is explained"
done

# 4b. Debian 13 (the Pis) takes the Ubuntu 24.04 package, never the 26.04 one,
#     and says Docker does not list Debian.
reset_host aarch64 "tester kvm"
out="$(run_sbx "${TMP}/debian13")"; rc=$?
assert_eq "${rc}" "0" "debian13: exits 0"
assert_eq "$(grep -c "apt-get install -y .*/DockerSandboxes-linux-arm64-ubuntu2404.deb" "${STATE}/log")" "1" "debian13: the arm64 24.04 .deb is installed"
assert_eq "$(printf "%s" "${out}" | grep -c "Docker does not list Debian")" "1" "debian13: says it is not officially supported"

# 5. x86_64 picks the amd64 .deb (gigabyte-class host on 24.04).
reset_host x86_64 "tester kvm"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "amd64 exits 0"
assert_eq "$(grep -c 'DockerSandboxes-linux-amd64-ubuntu2404.deb' "${STATE}/log")" "1" "the amd64 .deb is installed"
assert_eq "$(grep -c '^usermod' "${STATE}/log")" "0" "a kvm member is left alone"

# 6. No /dev/kvm: warn, no usermod, sbx still installs.
reset_host aarch64 "tester"
out="$(run_sbx "${TMP}/ubuntu2404" SBX_KVM_DEV="${TMP}/nokvm")"; rc=$?
assert_eq "${rc}" "0" "no-kvm host exits 0"
assert_eq "$(grep -c '^usermod' "${STATE}/log")" "0" "no usermod without a KVM device"
assert_eq "$(printf '%s' "${out}" | grep -c 'local sandboxes need KVM')" "1" "missing KVM is warned about"

# 7. Digest mismatch: refused, nothing installed.
make_release 0.57.0 "sha256:$(printf '0%.0s' $(seq 1 64))"
reset_host aarch64 "tester kvm"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "1" "digest mismatch exits 1"
assert_eq "$(printf '%s' "${out}" | grep -c 'checksum mismatch')" "1" "mismatch is the stated reason"
assert_eq "$(grep -c '^apt-get' "${STATE}/log")" "0" "nothing is installed on a mismatch"

# 8. Malformed / missing digest: refused before downloading.
make_release 0.57.0 "sha256:nothex"
reset_host aarch64 "tester kvm"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "1" "malformed digest exits 1"
assert_eq "$(printf '%s' "${out}" | grep -c 'refusing to install an unverified package')" "1" "malformed digest is refused"
make_release 0.57.0

# 9. No password-less sudo and no terminal: warn and skip both root steps.
reset_host aarch64 "tester"; touch "${STATE}/nosudo"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "no-sudo exits 0"
assert_eq "$(wc -l < "${STATE}/log" | tr -d ' ')" "0" "no-sudo runs neither usermod nor apt-get"
assert_eq "$(printf '%s' "${out}" | grep -c 'sudo needs a password')" "2" "both root steps say why they skipped"

# 10. A malformed SBX_VERSION never reaches a URL.
reset_host aarch64 "tester kvm"
out="$(run_sbx "${TMP}/ubuntu2404" SBX_VERSION='0.57.0/../../x')"; rc=$?
assert_eq "${rc}" "1" "malformed SBX_VERSION exits 1"

# 11. A rolled-back pin moves the host back.
reset_host aarch64 "tester kvm"; printf '0.58.0' > "${STATE}/sbx_version"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "downgrade to the pin exits 0"
assert_eq "$(cat "${STATE}/sbx_version")" "0.57.0" "the host is back on the pin"

# 12. A failed usermod warns, and sbx still installs.
reset_host aarch64 "tester"; touch "${STATE}/nousermod"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "failed usermod exits 0"
assert_eq "$(cat "${STATE}/sbx_version" 2>/dev/null)" "0.57.0" "sbx installs even when usermod fails"
assert_eq "$(printf '%s' "${out}" | grep -c 'could not add tester to the kvm group')" "1" "the failed usermod is warned about"

# 13. Stale apt lists: refresh once and retry. Services are not restarted.
reset_host aarch64 "tester kvm"; touch "${STATE}/stale"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "stale apt lists exit 0"
assert_eq "$(grep -c '^apt-get update' "${STATE}/log")" "1" "apt lists are refreshed once"
assert_eq "$(grep -c '^apt-get install .*needrestart=\]' "${STATE}/log")" "0" "every install suspends needrestart"

# 14. SBX_FORCE=1 really reinstalls.
: > "${STATE}/log"
out="$(run_sbx "${TMP}/ubuntu2404" SBX_FORCE=1)"
assert_eq "$(grep -c '^apt-get install .*--reinstall' "${STATE}/log")" "1" "SBX_FORCE=1 passes --reinstall"

# 15. Another sbx earlier on PATH: named, and the package is not fetched again.
printf '#!/bin/sh\necho "sbx version v0.10.0"\n' > "${BIN}/sbx.shadow"; cp "${BIN}/sbx" "${BIN}/sbx.keep"
cp "${BIN}/sbx.shadow" "${BIN}/sbx"; chmod +x "${BIN}/sbx"; : > "${STATE}/log"
out="$(run_sbx "${TMP}/ubuntu2404")"; rc=$?
assert_eq "${rc}" "0" "shadowed sbx exits 0"
assert_eq "$(grep -c '^apt-get' "${STATE}/log")" "0" "a shadowed sbx does not trigger a reinstall"
assert_eq "$(printf '%s' "${out}" | grep -c 'comes first on PATH')" "1" "the shadowing sbx is named"
mv "${BIN}/sbx.keep" "${BIN}/sbx"; rm -f "${BIN}/sbx.shadow"

# --- wiring --------------------------------------------------------------------
assert_grep "features.yaml declares install.tools.sbx" 'path: install\.tools\.sbx$' "${FEATURES}"
assert_eq "$(awk '$2 == "path:" { k = $3 } k == "install.tools.sbx" && $1 == "boolDefault:" { print $2; exit }' "${FEATURES}")" \
    "false" "install.tools.sbx is opt-in (boolDefault false)"
assert_grep "install.sh gates sbx fail-closed with gff_opt_in" 'gff_opt_in install\.tools\.sbx;' "${INSTALL_SH}"
assert_eq "$(grep -E '^_IP_DEPS_FLAGS=' "${INSTALL_SH}" | grep -c -w 'INSTALL_TOOLS_SBX')" "1" \
    "INSTALL_TOOLS_SBX is a deps-phase key"
assert_eq "$(grep -E '^_IP_CONFIG_FLAGS=' "${INSTALL_SH}" | grep -c -w 'INSTALL_TOOLS_SBX')" "0" \
    "INSTALL_TOOLS_SBX is NOT a config-phase key"
assert_grep "versions.tsv pins sbx to this installer" '^sbx +pin +[0-9.]+ +gh:docker/sbx-releases +opt/scripts/system/install_sbx\.sh' "${VERSIONS}"
assert_grep "fleet pins apply gates sbx as opt-in" 'install_sbx\.sh": +\{key: "install\.tools\.sbx", optIn: true\}' "${PINS_APPLY}"

_test_report
