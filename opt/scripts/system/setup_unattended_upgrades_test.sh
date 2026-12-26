#!/usr/bin/env bash
# Test driver for opt/scripts/system/setup_unattended_upgrades.sh (gff install.system.unattended-upgrades).
#
# What must hold:
#   * no apt-get                        -> SKIP, exit 0, nothing written (macOS, Fedora, ...);
#   * no running systemd                -> SKIP, exit 0 (containers, WSL without systemd);
#   * package absent                    -> apt-get install unattended-upgrades;
#   * apply                             -> 20auto-upgrades with Update-Package-Lists "1" and
#                                          Unattended-Upgrade "1"; the two apt timers enabled;
#   * apply again                       -> no apt-get, no write ("already");
#   * a different 20auto-upgrades       -> backed up, then replaced;
#   * --dry-run                         -> prints the plan, writes nothing, installs nothing;
#   * --status                          -> reads only;
#   * a later file switches APT::Periodic off (DGX OS 99update-notifier-nvidia)
#                                       -> 99zz-dotfiles-auto-upgrades written, the vendor file
#                                          kept, effective values re-checked; still off -> loud
#                                          WARNING naming the winning file, exit 2; a late override
#                                          that already works (playground's) is not duplicated;
#   * a non-Jetson host with any sign of the driver: an NVIDIA kernel-module package with
#     files on disk (nvidia-dkms-*, nvidia-kernel*-dkms, linux-modules-nvidia-*; status 2nd
#     char not n/c; not linux-modules-nvidia-fs-*), /sys/module/nvidia, or an nvidia.ko*
#     under /lib/modules (not nvidia-fs.ko)
#                                       -> 99zz-dotfiles-nvidia-kernel-blacklist holding the kernel
#                                          prefixes, written FIRST; removed only when no sign is
#                                          left (a driver swap keeps it) or on a Jetson;
#                                          --status says active / MISSING / STALE / off;
#   * the blacklist cannot be written   -> exit 1 before the package install, 20auto-upgrades,
#                                          the override or the timers.
#
# Nothing touches the host: UU_APT_CONF_DIR is a sandbox, UU_SUDO is empty, apt-get /
# dpkg-query / systemctl / apt-config are recording fakes, UU_SYSTEMD_DIR and
# UU_TEGRA_RELEASE point into the sandbox. The fake apt-config reads the sandbox
# apt.conf.d the way apt does: C sort order, only names with no extension or ".conf",
# the last value of a key wins, list entries append.
#
# Run: bash opt/scripts/system/setup_unattended_upgrades_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../../.." && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

# assert_absent <path> <label>: counted like the helpers (a bare echo FAIL is not).
assert_absent() {
    if [ ! -e "$1" ]; then echo "PASS: $2"; PASS=$((PASS + 1)); else echo "FAIL: $2 (exists: $1)"; FAIL=$((FAIL + 1)); fi
}

SCRIPT="${SELF_DIR}/setup_unattended_upgrades.sh"
assert_file_exists "${SCRIPT}" "setup_unattended_upgrades.sh exists"
assert_exit_code 0 "parses with bash -n" bash -n "${SCRIPT}"
assert_grep_negative "no hardcoded home path" '/home/[a-z]|/Users/[a-z]' "${SCRIPT}"
set +e

TMP="$(mktemp -d "${TMPDIR:-/tmp}/uu_test.XXXXXX")"
trap 'rm -rf "${TMP}"' EXIT
LOG="${TMP}/calls.log"

FAKES="${TMP}/fakes"; mkdir -p "${FAKES}"
cat > "${FAKES}/apt-get" <<'FAKE'
#!/bin/sh
echo "apt-get $*" >> "${FAKE_LOG}"
FAKE
cat > "${FAKES}/dpkg-query" <<'FAKE'
#!/bin/sh
echo "dpkg-query $*" >> "${FAKE_LOG}"
case "$*" in
  *nvidia*)  # the NVIDIA kernel-module query: "<status-abbrev> <package>" for each
             # line of FAKE_NV_PKGS whose package matches one of the glob arguments
    [ -e "${FAKE_NV_PKGS}" ] || { echo "dpkg-query: no packages found matching nvidia-dkms-*" >&2; exit 1; }
    while read -r st pkg; do
      for pat in "$@"; do
        case "${pat}" in -*) continue ;; esac
        # shellcheck disable=SC2254 # the argument IS a glob, as dpkg-query reads it
        case "${pkg}" in ${pat}) echo "${st}  ${pkg}"; break ;; esac
      done
    done < "${FAKE_NV_PKGS}"
    exit 0 ;;
esac
# unattended-upgrades installed iff the marker file exists
[ -e "${FAKE_PKG_INSTALLED}" ] && { echo "install ok installed"; exit 0; }
exit 1
FAKE
cat > "${FAKES}/apt-config" <<'FAKE'
#!/bin/sh
echo "apt-config $*" >> "${FAKE_LOG}"
[ "$1" = dump ] || exit 0
cd "${FAKE_CONF}" 2>/dev/null || exit 0
files="$(LC_ALL=C ls -1 | grep -E '^[A-Za-z0-9_-]+$|^[A-Za-z0-9_.-]+\.conf$')"
[ -n "${files}" ] || exit 0
# shellcheck disable=SC2086 # one file name per word, by construction
awk -v force_off="${FAKE_APT_FORCE_OFF:-}" '
  /^[[:space:]]*\/\// { next }
  $1 ~ /^APT::Periodic::/ { v = $2; gsub(/[";]/, "", v); val[$1] = v; if (!($1 in seen)) { seen[$1] = 1; order[++n] = $1 } }
  $1 == "Unattended-Upgrade::Package-Blacklist" && /\{/ { inbl = 1; next }
  inbl && /\}/ { inbl = 0; next }
  inbl { v = $1; gsub(/[";]/, "", v); if (v != "") bl[++nb] = v }
  END {
    for (i = 1; i <= n; i++) printf "%s \"%s\";\n", order[i], (force_off ? "0" : val[order[i]])
    if (nb) { print "Unattended-Upgrade::Package-Blacklist \"\";"; for (i = 1; i <= nb; i++) printf "Unattended-Upgrade::Package-Blacklist:: \"%s\";\n", bl[i] }
  }' ${files}
FAKE
cat > "${FAKES}/systemctl" <<'FAKE'
#!/bin/sh
echo "systemctl $*" >> "${FAKE_LOG}"
case "$1" in is-enabled) [ -e "${FAKE_TIMERS_ENABLED}" ] && { echo enabled; exit 0; }; echo disabled; exit 1 ;; esac
exit 0
FAKE
# sudo that cannot write the kernel blacklist (a read-only /etc, a sudo rule that refuses).
cat > "${FAKES}/sudo-nokbl" <<'FAKE'
#!/bin/sh
case "$*" in *99zz-dotfiles-nvidia-kernel-blacklist*) echo "install: cannot create regular file: Read-only file system" >&2; exit 1 ;; esac
exec "$@"
FAKE
chmod +x "${FAKES}"/*

fresh() {  # fresh <name> [installed]
    CONF="${TMP}/$1/apt.conf.d"; SYSD="${TMP}/$1/run-systemd"; PKG="${TMP}/$1/pkg-installed"; TIMERS="${TMP}/$1/timers-enabled"
    TEGRA="${TMP}/$1/nv_tegra_release"; NV="${TMP}/$1/nv-pkgs"
    SYSMOD="${TMP}/$1/sys-module-nvidia"; MODS="${TMP}/$1/lib-modules"
    mkdir -p "${CONF}" "${SYSD}" "${MODS}"
    [ "${2:-}" = installed ] && : > "${PKG}"
    : > "${LOG}"
}
AUTO() { echo "${CONF}/20auto-upgrades"; }
OVR() { echo "${CONF}/99zz-dotfiles-auto-upgrades"; }
KBL() { echo "${CONF}/99zz-dotfiles-nvidia-kernel-blacklist"; }
OUT="${TMP}/out.txt"

run() {
    env HOME="${TMP}/home" FAKE_LOG="${LOG}" FAKE_PKG_INSTALLED="${PKG}" FAKE_TIMERS_ENABLED="${TIMERS}" \
        FAKE_CONF="${CONF}" FAKE_NV_PKGS="${NV}" \
        UU_APT_CONF_DIR="${CONF}" UU_SYSTEMD_DIR="${SYSD}" UU_TEGRA_RELEASE="${TEGRA}" UU_SUDO="" \
        UU_APT_GET="${FAKES}/apt-get" UU_DPKG_QUERY="${FAKES}/dpkg-query" UU_SYSTEMCTL="${FAKES}/systemctl" \
        UU_APT_CONFIG="${FAKES}/apt-config" UU_NVIDIA_SYSMODULE="${SYSMOD}" UU_MODULES_DIR="${MODS}" \
        "$@" 2>&1
}
# runo <args...>: run, output to ${OUT}, return the script's exit code.
runo() { run "$@" > "${OUT}"; }
# DGX OS's vendor file (nvidia-update-manager) that sorts after 20auto-upgrades.
vendor_off() {
    printf 'APT::Periodic::Update-Package-Lists "0";\nAPT::Periodic::Unattended-Upgrade "0";\n' > "${CONF}/99update-notifier-nvidia"
}
# spark1's dpkg state on 2026-12-26: the driver is DKMS; two old prebuilt module
# packages are config-files only (ic, rc); nvidia-fs is the in-tree GDS module.
spark_pkgs() {
    cat > "${NV}" <<'PKGS'
ii  nvidia-dkms-open
ic  linux-modules-nvidia-580-open-6.11.0-1014-nvidia
rc  linux-modules-nvidia-580-open-6.17.0-1031-nvidia
ii  linux-modules-nvidia-fs-7.0.0-1027-nvidia
PKGS
}

# 1. No apt-get -> SKIP.
fresh noapt
out="$(run UU_APT_GET="${TMP}/does-not-exist" bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "no apt-get: exit 0"
assert_in_subshell "no apt-get: says SKIP" "printf '%s' '${out//\'/}' | grep -q 'SKIP'"
assert_absent "$(AUTO)" "no apt-get: nothing written"

# 2. No systemd -> SKIP.
fresh nosystemd; rmdir "${SYSD}"
out="$(run bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "no systemd: exit 0"
assert_in_subshell "no systemd: says SKIP and names systemd" "printf '%s' '${out//\'/}' | grep -q 'SKIP.*systemd'"
assert_grep_negative "no systemd: no apt-get" 'apt-get' "${LOG}"

# 3. Apply on a host without the package -> install, write, enable timers.
fresh apply
out="$(run bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "apply: exit 0"
assert_grep "apply: installs the package" 'apt-get .*install.* unattended-upgrades' "${LOG}"
assert_file_exists "$(AUTO)" "apply: 20auto-upgrades written"
assert_grep "apply: periodic update" '^APT::Periodic::Update-Package-Lists "1";$' "$(AUTO)"
assert_grep "apply: periodic upgrade" '^APT::Periodic::Unattended-Upgrade "1";$' "$(AUTO)"
assert_grep "apply: enables apt-daily.timer" 'systemctl enable .*apt-daily.timer' "${LOG}"
assert_grep "apply: enables apt-daily-upgrade.timer" 'systemctl enable .*apt-daily-upgrade.timer' "${LOG}"

# 4. Apply again, package present, timers enabled -> no apt-get, no write.
fresh again installed; : > "${TIMERS}"; run bash "${SCRIPT}" >/dev/null; : > "${LOG}"
before="$(cat "$(AUTO)")"
out="$(run bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "re-apply: exit 0"
assert_in_subshell "re-apply: says already" "printf '%s' '${out//\'/}' | grep -qi 'already'"
assert_grep_negative "re-apply: no apt-get" 'apt-get' "${LOG}"
assert_grep_negative "re-apply: no enable" 'systemctl enable' "${LOG}"
assert_eq "$(cat "$(AUTO)")" "${before}" "re-apply: file unchanged"

# 5. A different 20auto-upgrades is backed up, then replaced.
fresh foreign installed; printf 'APT::Periodic::Unattended-Upgrade "0";\n' > "$(AUTO)"
out="$(run bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "foreign: exit 0"
assert_in_subshell "foreign: a .bak copy exists" "ls '${CONF}' | grep -qE '^20auto-upgrades\.[0-9]{14}\.bak$'"
# apt silently skips only names that END in .bak; anything else in apt.conf.d makes
# every apt run print "N: Ignoring file ... invalid filename extension".
assert_in_subshell "foreign: the copy ends in .bak (apt skips it silently)" "! ls '${CONF}' | grep -q '\.bak-'"
assert_grep "foreign: replaced" '^APT::Periodic::Unattended-Upgrade "1";$' "$(AUTO)"

# 5b. A .bak-<timestamp> copy left by an earlier version is renamed to <timestamp>.bak,
# even on a host that is otherwise current (found live 2026-11-13 on three hosts).
fresh legacy installed; : > "${TIMERS}"; run bash "${SCRIPT}" >/dev/null
printf 'old\n' > "$(AUTO).bak-20261110200219"
out="$(run bash "${SCRIPT}")"; rc=$?
assert_eq "${rc}" "0" "legacy backup: exit 0"
assert_file_exists "$(AUTO).20261110200219.bak" "legacy backup: renamed to <timestamp>.bak"
assert_absent "$(AUTO).bak-20261110200219" "legacy backup: old name gone"
assert_eq "$(cat "$(AUTO).20261110200219.bak")" "old" "legacy backup: content kept"

# 6. --dry-run writes and installs nothing; --status reads only.
fresh dry
out="$(run bash "${SCRIPT}" --dry-run)"; rc=$?
assert_eq "${rc}" "0" "dry-run: exit 0"
assert_in_subshell "dry-run: names the package" "printf '%s' '${out//\'/}' | grep -q 'unattended-upgrades'"
assert_absent "$(AUTO)" "dry-run: nothing written"
assert_grep_negative "dry-run: no apt-get" 'apt-get' "${LOG}"
assert_grep_negative "dry-run: no enable" 'systemctl enable' "${LOG}"
fresh status
out="$(run bash "${SCRIPT}" --status)"; rc=$?
assert_eq "${rc}" "0" "status: exit 0"
assert_in_subshell "status: reports the package state" "printf '%s' '${out//\'/}' | grep -qi 'package'"
assert_absent "$(AUTO)" "status: nothing written"
assert_grep_negative "status: no apt-get" 'apt-get' "${LOG}"

# 7. A plain host: effective values come from our file; no override, no blacklist.
fresh plain installed; : > "${TIMERS}"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "plain: exit 0"
assert_grep "plain: asks apt for the effective config" '^apt-config dump' "${LOG}"
assert_absent "$(OVR)" "plain: no override written"
assert_absent "$(KBL)" "plain: no kernel blacklist"
runo bash "${SCRIPT}" --status
assert_grep "plain status: effective Update-Package-Lists 1" '^effective APT::Periodic::Update-Package-Lists: "1"$' "${OUT}"
assert_grep "plain status: effective Unattended-Upgrade 1" '^effective APT::Periodic::Unattended-Upgrade: "1"$' "${OUT}"
assert_grep "plain status: blacklist off, no driver" '^nvidia kernel blacklist: off \(no NVIDIA' "${OUT}"
assert_grep "plain status: no effective blacklist" 'Package-Blacklist: \(none\)$' "${OUT}"

# 8. DGX OS: a vendor file after 20auto-upgrades switches both off.
fresh dgx installed; : > "${TIMERS}"; vendor_off
runo bash "${SCRIPT}" --status
assert_grep "dgx status (before): reports the effective 0" 'Unattended-Upgrade: 0 \(off; the file that wins: .*/99update-notifier-nvidia\)' "${OUT}"
assert_grep "dgx status (before): warns" '^WARNING: apt.s effective APT::Periodic is off' "${OUT}"
runo bash "${SCRIPT}" --dry-run
assert_grep "dgx dry-run: would write the override" 'would write .*/99zz-dotfiles-auto-upgrades' "${OUT}"
assert_absent "$(OVR)" "dgx dry-run: nothing written"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "dgx: exit 0"
assert_file_exists "$(OVR)" "dgx: 99zz-dotfiles-auto-upgrades written"
assert_grep "dgx: override sets Update-Package-Lists 1" '^APT::Periodic::Update-Package-Lists "1";$' "$(OVR)"
assert_grep "dgx: override sets Unattended-Upgrade 1" '^APT::Periodic::Unattended-Upgrade "1";$' "$(OVR)"
assert_grep "dgx: names the winning vendor file" 'wins: .*/99update-notifier-nvidia' "${OUT}"
assert_file_exists "${CONF}/99update-notifier-nvidia" "dgx: vendor file left in place"
runo bash "${SCRIPT}" --status
assert_grep "dgx status (after): effective 1" '^effective APT::Periodic::Unattended-Upgrade: "1"$' "${OUT}"
assert_grep_negative "dgx status (after): no warning" '^WARNING' "${OUT}"
before="$(cat "$(OVR)")"; : > "${LOG}"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "dgx re-apply: exit 0"
assert_grep "dgx re-apply: already" 'already set up' "${OUT}"
assert_eq "$(cat "$(OVR)")" "${before}" "dgx re-apply: override unchanged"

# 9. playground's hand-made late override already wins: no duplicate.
fresh playground installed; : > "${TIMERS}"; vendor_off
printf 'APT::Periodic::Update-Package-Lists "1";\nAPT::Periodic::Unattended-Upgrade "1";\n' > "${CONF}/99zz-playground-auto-upgrades"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "playground override: exit 0"
assert_absent "$(OVR)" "playground override: no dotfiles duplicate"
assert_file_exists "${CONF}/99zz-playground-auto-upgrades" "playground override: left in place"

# 10. Still off after the override (a winner outside apt.conf.d): loud warning, exit 2.
fresh stuck installed; : > "${TIMERS}"; vendor_off
runo env FAKE_APT_FORCE_OFF=1 bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "2" "still off: exit 2"
assert_file_exists "$(OVR)" "still off: override written anyway"
assert_grep "still off: loud warning" '^WARNING: apt.s effective APT::Periodic is STILL OFF' "${OUT}"
assert_grep "still off: names a file" '^WARNING: .*the file that wins: ' "${OUT}"

# 11. spark1: nvidia-dkms-open ii; rc/ic prebuilt modules and nvidia-fs do not count.
fresh spark installed; : > "${TIMERS}"; spark_pkgs
runo bash "${SCRIPT}" --status
assert_grep "spark status (before): MISSING" '^nvidia kernel blacklist: MISSING \(driver: nvidia-dkms-open\)' "${OUT}"
runo bash "${SCRIPT}" --dry-run
assert_grep "spark dry-run: would write the blacklist" 'would write .*/99zz-dotfiles-nvidia-kernel-blacklist \(driver: nvidia-dkms-open\)' "${OUT}"
assert_absent "$(KBL)" "spark dry-run: nothing written"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "spark: exit 0"
assert_file_exists "$(KBL)" "spark: kernel blacklist written"
for e in linux-image- linux-headers- linux-modules- linux-nvidia linux-generic; do
    assert_grep "spark: blacklists ${e}" "^    \"${e}\";$" "$(KBL)"
done
assert_grep "spark: one Package-Blacklist list" '^Unattended-Upgrade::Package-Blacklist \{$' "$(KBL)"
assert_grep "spark: names only the real driver" 'driver: nvidia-dkms-open\)' "${OUT}"
assert_grep_negative "spark: rc/ic/fs packages not counted" 'driver: .*linux-modules-nvidia' "${OUT}"
runo bash "${SCRIPT}" --status
assert_grep "spark status: active" '^nvidia kernel blacklist: active \(.*99zz-dotfiles-nvidia-kernel-blacklist; driver: nvidia-dkms-open\)' "${OUT}"
assert_grep "spark status: effective blacklist from apt-config" 'Package-Blacklist: linux-image- linux-headers- linux-modules- linux-nvidia linux-generic' "${OUT}"
before="$(cat "$(KBL)")"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "spark re-apply: exit 0"
assert_grep "spark re-apply: already" 'already set up' "${OUT}"
assert_eq "$(cat "$(KBL)")" "${before}" "spark re-apply: blacklist unchanged"

# 12. unattended-upgrades matches entries with Python re.match (anchored at the start).
# Every DGX kernel package must match an entry; the driver, firmware and the rest must not.
entries="$(sed -n 's/^    "\(.*\)";$/\1/p' "$(KBL)" | paste -sd'|' -)"
for p in linux-image-nvidia-hwe-24.04 linux-image-7.0.0-1027-nvidia linux-headers-7.0.0-1027-nvidia \
         linux-headers-nvidia-hwe-24.04 linux-modules-7.0.0-1027-nvidia linux-modules-extra-7.0.0-1027-nvidia \
         linux-modules-nvidia-580-open-7.0.0-1027-nvidia linux-modules-nvidia-fs-7.0.0-1027-nvidia \
         linux-nvidia-hwe-24.04 linux-generic linux-generic-hwe-24.04; do
    assert_in_subshell "blacklist matches ${p}" "printf '%s\n' '${p}' | grep -qE '^(${entries})'"
done
for p in nvidia-dkms-open linux-firmware linux-libc-dev openssl libc6 nvidia-kernel-common-580; do
    assert_in_subshell "blacklist leaves ${p} alone" "! printf '%s\n' '${p}' | grep -qE '^(${entries})'"
done

# 13. A prebuilt module package (no DKMS) counts too; hi (held) counts.
fresh prebuilt installed; : > "${TIMERS}"
printf 'hi  linux-modules-nvidia-580-open-7.0.0-1027-nvidia\n' > "${NV}"
runo bash "${SCRIPT}"
assert_file_exists "$(KBL)" "prebuilt (hi): kernel blacklist written"

# 14. Only config-files packages and nvidia-fs: no driver, no blacklist.
fresh leftovers installed; : > "${TIMERS}"
printf 'rc  nvidia-dkms-580-open\nic  linux-modules-nvidia-580-open-6.11.0-1014-nvidia\nii  linux-modules-nvidia-fs-7.0.0-1027-nvidia\nun  nvidia-dkms-open\n' > "${NV}"
runo bash "${SCRIPT}"
assert_absent "$(KBL)" "leftovers: no blacklist"

# 15. Driver gone: STALE in --status, removed on apply.
fresh gone installed; : > "${TIMERS}"; spark_pkgs; run bash "${SCRIPT}" >/dev/null
assert_file_exists "$(KBL)" "gone: blacklist there while the driver is"
printf 'rc  nvidia-dkms-open\n' > "${NV}"
runo bash "${SCRIPT}" --status
assert_grep "gone status: STALE" '^nvidia kernel blacklist: STALE' "${OUT}"
runo bash "${SCRIPT}" --dry-run
assert_grep "gone dry-run: would remove" 'would remove .*99zz-dotfiles-nvidia-kernel-blacklist' "${OUT}"
assert_file_exists "$(KBL)" "gone dry-run: still there"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "gone: exit 0"
assert_absent "$(KBL)" "gone: blacklist removed"
assert_grep "gone: says removed" '^removed .*99zz-dotfiles-nvidia-kernel-blacklist' "${OUT}"

# 16. A Jetson keeps kernels moving with L4T: never written, and removed if present.
fresh jetson installed; : > "${TIMERS}"; spark_pkgs; : > "${TEGRA}"
runo bash "${SCRIPT}"
assert_absent "$(KBL)" "jetson: no blacklist"
runo bash "${SCRIPT}" --status
assert_grep "jetson status: off, says Jetson" '^nvidia kernel blacklist: off \(Jetson' "${OUT}"
printf 'stale\n' > "$(KBL)"
runo bash "${SCRIPT}"
assert_absent "$(KBL)" "jetson: a stray blacklist is removed"

# 17. Debian / CUDA-repo DKMS names count: nvidia-kernel-open-dkms, nvidia-kernel-dkms.
fresh cudarepo installed; : > "${TIMERS}"
printf 'ii  nvidia-kernel-open-dkms\n' > "${NV}"
runo bash "${SCRIPT}"
assert_file_exists "$(KBL)" "nvidia-kernel-open-dkms: kernel blacklist written"
assert_grep "nvidia-kernel-open-dkms: named as the driver" 'driver: nvidia-kernel-open-dkms\)' "${OUT}"
fresh cudarepo2 installed; : > "${TIMERS}"
printf 'ii  nvidia-kernel-dkms\n' > "${NV}"
runo bash "${SCRIPT}"
assert_file_exists "$(KBL)" "nvidia-kernel-dkms: kernel blacklist written"

# 18. The nvidia module loaded, no matching package: still a driver host.
fresh loaded installed; : > "${TIMERS}"; mkdir -p "${SYSMOD}"
runo bash "${SCRIPT}"
assert_file_exists "$(KBL)" "module loaded: kernel blacklist written"
assert_grep "module loaded: says why" 'driver loaded: ' "${OUT}"

# 19. A driver swap in flight (old package rc, new one not unpacked, nvidia.ko still on
# disk for a kernel): the existing blacklist is kept, not removed on a transient negative.
fresh swap installed; : > "${TIMERS}"; spark_pkgs; run bash "${SCRIPT}" >/dev/null
assert_file_exists "$(KBL)" "swap: blacklist there before the swap"
printf 'rc  nvidia-dkms-open\nun  nvidia-dkms-580-open\n' > "${NV}"
mkdir -p "${MODS}/7.0.0-1027-nvidia/updates/dkms"; : > "${MODS}/7.0.0-1027-nvidia/updates/dkms/nvidia.ko.zst"
runo bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "0" "swap: exit 0"
assert_file_exists "$(KBL)" "swap: blacklist kept while nvidia.ko is on disk"
assert_grep_negative "swap: not removed" '^removed ' "${OUT}"
runo bash "${SCRIPT}" --status
assert_grep "swap status: active, names the module on disk" '^nvidia kernel blacklist: active \(.*driver module on disk: .*nvidia\.ko\.zst\)' "${OUT}"
rm -f "${MODS}/7.0.0-1027-nvidia/updates/dkms/nvidia.ko.zst"
runo bash "${SCRIPT}"
assert_absent "$(KBL)" "swap: removed once no nvidia.ko is left"

# 20. nvidia-fs.ko (GPUDirect Storage, every DGX kernel) is not the GPU driver.
fresh nvfs installed; : > "${TIMERS}"
mkdir -p "${MODS}/7.0.0-1027-nvidia/kernel/fs"; : > "${MODS}/7.0.0-1027-nvidia/kernel/fs/nvidia-fs.ko.zst"
runo bash "${SCRIPT}"
assert_absent "$(KBL)" "nvidia-fs.ko only: no blacklist"

# 21. The blacklist cannot be written: stop before anything turns upgrades on.
# (a) DGX: the vendor file has them off; the override must NOT be written.
fresh kblfail installed; : > "${TIMERS}"; vendor_off; spark_pkgs
runo UU_SUDO="${FAKES}/sudo-nokbl" bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "1" "blacklist write fails: exit 1"
assert_absent "$(KBL)" "blacklist write fails: no blacklist (the fake refused it)"
assert_absent "$(OVR)" "blacklist write fails: override NOT written (upgrades stay off)"
assert_grep "blacklist write fails: says so loudly" '^ERROR: could not write .*99zz-dotfiles-nvidia-kernel-blacklist' "${OUT}"
assert_grep "blacklist write fails: says it stopped" '^ERROR: Stopping BEFORE' "${OUT}"
# (b) A fresh driver host: neither the package (its postinst enables upgrades) nor 20auto-upgrades.
fresh kblfail2; spark_pkgs
runo UU_SUDO="${FAKES}/sudo-nokbl" bash "${SCRIPT}"; rc=$?
assert_eq "${rc}" "1" "blacklist write fails (fresh): exit 1"
assert_grep_negative "blacklist write fails (fresh): package not installed" 'apt-get .*install' "${LOG}"
assert_absent "$(AUTO)" "blacklist write fails (fresh): 20auto-upgrades not written"
assert_grep_negative "blacklist write fails (fresh): timers not enabled" 'systemctl enable' "${LOG}"

_test_report
