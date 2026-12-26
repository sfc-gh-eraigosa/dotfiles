#!/usr/bin/env bash
# setup_unattended_upgrades.sh — unattended security upgrades on apt hosts
# (gff install.system.unattended-upgrades, default on).
#
# On a Debian/Ubuntu/Raspberry Pi OS host running systemd it:
#   1. FIRST, on a host with the NVIDIA driver (a kernel-module package nvidia-dkms-*,
#      nvidia-kernel*-dkms or linux-modules-nvidia-*; the nvidia module loaded; or an
#      nvidia.ko* on disk) that is not a Jetson, writes 99zz-dotfiles-nvidia-kernel-blacklist
#      so kernels never upgrade unattended (they move only with their module). If that
#      write fails it stops (exit 1) before anything below can turn upgrades on. It
#      removes the file once none of those signals is left;
#   2. installs the `unattended-upgrades` package when absent;
#   3. writes /etc/apt/apt.conf.d/20auto-upgrades turning on APT::Periodic
#      (a daily index refresh and a daily unattended-upgrade run);
#   4. checks apt's EFFECTIVE values (`apt-config dump`), not just our file: a later
#      file can switch them off (DGX OS: 99update-notifier-nvidia). If so it writes
#      99zz-dotfiles-auto-upgrades, which sorts last, and warns if that is not enough;
#   5. enables the apt-daily.timer and apt-daily-upgrade.timer units.
# WHICH packages get upgraded stays the distro's default in 50unattended-upgrades:
# the release's security origin (plus ESM on Ubuntu Pro). Third-party repos (NVIDIA,
# Docker, nodesource, GitHub CLI) are not in it, so L4T and CUDA never move on their own.
#
# SKIPs (exit 0) without apt-get (macOS, Fedora) or without a running systemd
# (containers, WSL without systemd). Idempotent: a host already set up is a no-op.
# A 20auto-upgrades that is not ours is backed up (.<timestamp>.bak) first.
# Exits 2 when apt's effective APT::Periodic values stay off after all of the above.
#
# Usage: setup_unattended_upgrades.sh [--dry-run | --status]
# Env (tests): UU_APT_CONF_DIR (/etc/apt/apt.conf.d), UU_SYSTEMD_DIR (/run/systemd/system),
#   UU_TEGRA_RELEASE (/etc/nv_tegra_release), UU_NVIDIA_SYSMODULE (/sys/module/nvidia),
#   UU_MODULES_DIR (/lib/modules), UU_APT_GET, UU_APT_CONFIG, UU_DPKG_QUERY,
#   UU_SYSTEMCTL, UU_SUDO ("sudo -n" when not root; empty = none).
# Companion test: setup_unattended_upgrades_test.sh. Docs: docs/sshd-hardening.md.
set -u

MODE=apply
for arg in "$@"; do
  case "${arg}" in
    --dry-run) MODE=dry ;;
    --status) MODE=status ;;
    -h|--help) sed -n '2,33p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "setup_unattended_upgrades.sh: unknown argument '${arg}' (use --dry-run | --status)" >&2; exit 64 ;;
  esac
done

APT_GET="${UU_APT_GET:-apt-get}"
APT_CONFIG="${UU_APT_CONFIG:-apt-config}"
DPKG_QUERY="${UU_DPKG_QUERY:-dpkg-query}"
SYSTEMCTL="${UU_SYSTEMCTL:-systemctl}"
CONF_DIR="${UU_APT_CONF_DIR:-/etc/apt/apt.conf.d}"
SYSTEMD_DIR="${UU_SYSTEMD_DIR:-/run/systemd/system}"
TEGRA_RELEASE="${UU_TEGRA_RELEASE:-/etc/nv_tegra_release}"
NV_SYSMODULE="${UU_NVIDIA_SYSMODULE:-/sys/module/nvidia}"
MODULES_DIR="${UU_MODULES_DIR:-/lib/modules}"
AUTO="${CONF_DIR}/20auto-upgrades"
OVERRIDE="${CONF_DIR}/99zz-dotfiles-auto-upgrades"
KBL="${CONF_DIR}/99zz-dotfiles-nvidia-kernel-blacklist"
PKG=unattended-upgrades
TIMERS="apt-daily.timer apt-daily-upgrade.timer"
PERIODIC_KEYS="Update-Package-Lists Unattended-Upgrade"
if [ -n "${UU_SUDO+x}" ]; then SUDO="${UU_SUDO}"
elif [ "$(id -u)" -eq 0 ]; then SUDO=""
else SUDO="sudo -n"; fi

skip() { echo "SKIP: unattended-upgrades: $*"; exit 0; }
command -v "${APT_GET}" >/dev/null 2>&1 || skip "no apt-get (not an apt host)"
[ -d "${SYSTEMD_DIR}" ] || skip "systemd is not running here (no ${SYSTEMD_DIR}); the apt timers need it"

# shellcheck disable=SC2016 # ${Status} is dpkg-query's own format token, not a shell variable
installed() { "${DPKG_QUERY}" -W -f='${Status}' "${PKG}" 2>/dev/null | grep -q 'install ok installed'; }
timer_enabled() { "${SYSTEMCTL}" is-enabled --quiet "$1" 2>/dev/null; }
render_auto() {
  cat <<RENDER
// Managed by dotfiles: opt/scripts/system/setup_unattended_upgrades.sh (gff install.system.unattended-upgrades).
// Which origins upgrade is the distro's default in 50unattended-upgrades (security only).
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
RENDER
}
render_override() {
  cat <<RENDER
// Managed by dotfiles: opt/scripts/system/setup_unattended_upgrades.sh (gff install.system.unattended-upgrades).
// Written because a file sorting after 20auto-upgrades switched APT::Periodic off
// (DGX OS: 99update-notifier-nvidia from nvidia-update-manager). "99zz" sorts after it.
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
RENDER
}
# unattended-upgrades matches each entry as a Python regex with re.match against the
# package name, i.e. anchored at the start: "linux-image-" covers linux-image-nvidia-hwe-24.04
# and linux-image-7.0.0-1027-nvidia. A package that needs a blacklisted one is held back too.
render_kbl() {
  cat <<RENDER
// Managed by dotfiles: opt/scripts/system/setup_unattended_upgrades.sh (gff install.system.unattended-upgrades).
// This host has the NVIDIA driver (a kernel-module package, the module loaded, or nvidia.ko on disk).
// A kernel installed unattended can boot without its GPU module, so kernels move only with
// their module (playground os-refresh). Every other security update still applies daily.
// Removed by the same script once no sign of the driver is left.
Unattended-Upgrade::Package-Blacklist {
    "linux-image-";
    "linux-headers-";
    "linux-modules-";
    "linux-nvidia";
    "linux-generic";
};
RENDER
}
current() { [ -f "$1" ] && "$2" | cmp -s - "$1"; }  # current <file> <render-fn>

have_apt_config() { command -v "${APT_CONFIG}" >/dev/null 2>&1; }
# effective <key> -> the value apt resolves for APT::Periodic::<key>, or "unset".
effective() {
  "${APT_CONFIG}" dump 2>/dev/null | awk -v k="APT::Periodic::$1" '
    $1 == k { v = $2; gsub(/[";]/, "", v); print v; found = 1; exit }
    END { if (!found) print "unset" }'
}
effective_on() {
  local k
  for k in ${PERIODIC_KEYS}; do [ "$(effective "${k}")" = 1 ] || return 1; done
}
# effective_blacklist -> the Unattended-Upgrade::Package-Blacklist entries apt resolves.
effective_blacklist() {
  "${APT_CONFIG}" dump 2>/dev/null | awk '
    $1 == "Unattended-Upgrade::Package-Blacklist::" { v = $2; gsub(/[";]/, "", v); if (v != "") printf "%s ", v }'
}
# winner <key> -> the last file in apt.conf.d (apt's read order) that sets APT::Periodic::<key>.
# apt reads names of [A-Za-z0-9_.-] with no extension or ".conf", in C sort order.
winner() {
  local LC_COLLATE=C f name last=""
  for f in "${CONF_DIR}"/*; do
    name="${f##*/}"
    case "${name}" in *[!A-Za-z0-9_.-]*) continue ;; *.conf) ;; *.*) continue ;; esac
    grep -q "APT::Periodic::$1" "${f}" 2>/dev/null && last="${f}"
  done
  echo "${last:-unknown (no file in ${CONF_DIR} sets it)}"
}
periodic_report() {  # periodic_report <prefix>
  local k v
  for k in ${PERIODIC_KEYS}; do
    v="$(effective "${k}")"
    if [ "${v}" = 1 ]; then echo "$1effective APT::Periodic::${k}: \"1\""
    else echo "$1effective APT::Periodic::${k}: ${v} (off; the file that wins: $(winner "${k}"))"; fi
  done
}

# nvidia_kmod_pkgs -> NVIDIA kernel-module packages with files on disk, one per line:
# nvidia-dkms-* (Ubuntu), nvidia-kernel*-dkms (Debian and NVIDIA's CUDA repo:
# nvidia-kernel-dkms, nvidia-kernel-open-dkms), linux-modules-nvidia-* (Ubuntu prebuilt).
# The second char of the status abbreviation is the package state: "n" (not installed) and
# "c" (config-files only, e.g. rc/ic) do not count; "i" (ii, hi) does, and so do the
# half-installed states (a DKMS build that failed leaves nvidia-dkms-* half-configured).
# linux-modules-nvidia-fs-* is not the GPU driver: it is the in-tree GPUDirect Storage
# filesystem module every DGX kernel ships.
nvidia_kmod_pkgs() {
  # shellcheck disable=SC2016 # dpkg-query format tokens, not shell variables
  "${DPKG_QUERY}" -W -f='${db:Status-Abbrev} ${Package}\n' \
      'nvidia-dkms-*' 'nvidia-kernel*-dkms' 'linux-modules-nvidia-*' 2>/dev/null |
    awk '{ s = substr($1, 2, 1) }
         s != "" && s != "n" && s != "c" && $2 != "" && $2 !~ /^linux-modules-nvidia-fs-/ { print $2 }'
}
# nvidia_ko -> the first nvidia.ko* under any kernel's module tree (DKMS, prebuilt or a
# .run install), or nothing. nvidia-fs.ko and the like do not match.
nvidia_ko() { find "${MODULES_DIR}"/*/ -name 'nvidia.ko*' 2>/dev/null | head -n 1; }
is_jetson() { [ -e "${TEGRA_RELEASE}" ]; }

# A driver host is one with ANY of: an NVIDIA kernel-module package on disk, the nvidia
# module loaded, or an nvidia.ko* in some kernel's module tree. One signal is enough, so a
# transient negative (a driver swap: the old package rc, the new one not unpacked yet)
# does not remove the blacklist while a module is still on disk or loaded.
NV_PKGS="$(nvidia_kmod_pkgs | tr '\n' ' ' | sed 's/ $//')"
NV_KO="$(nvidia_ko)"
if is_jetson; then KBL_WANT=0; KBL_WHY="Jetson (${TEGRA_RELEASE}): kernels come with L4T"
elif [ -n "${NV_PKGS}" ]; then KBL_WANT=1; KBL_WHY="driver: ${NV_PKGS}"
elif [ -e "${NV_SYSMODULE}" ]; then KBL_WANT=1; KBL_WHY="driver loaded: ${NV_SYSMODULE}"
elif [ -n "${NV_KO}" ]; then KBL_WANT=1; KBL_WHY="driver module on disk: ${NV_KO}"
else KBL_WANT=0; KBL_WHY="no NVIDIA kernel-module package, loaded module or nvidia.ko"; fi

if [ "${MODE}" = status ]; then
  if installed; then echo "package ${PKG}: installed"; else echo "package ${PKG}: absent"; fi
  if current "${AUTO}" render_auto; then echo "${AUTO}: current"; elif [ -f "${AUTO}" ]; then echo "${AUTO}: present, differs from the dotfiles render"; else echo "${AUTO}: absent"; fi
  if have_apt_config; then
    periodic_report ""
    effective_on || echo "WARNING: apt's effective APT::Periodic is off; unattended upgrades do not run here. Re-run this script to write ${OVERRIDE}."
  else echo "effective APT::Periodic: unknown (no ${APT_CONFIG})"; fi
  if [ -f "${OVERRIDE}" ]; then echo "${OVERRIDE}: present"; else echo "${OVERRIDE}: absent"; fi
  if [ "${KBL_WANT}" = 1 ]; then
    if current "${KBL}" render_kbl; then echo "nvidia kernel blacklist: active (${KBL}; ${KBL_WHY})"
    elif [ -f "${KBL}" ]; then echo "nvidia kernel blacklist: present, differs from the dotfiles render (${KBL}; ${KBL_WHY}); the next run rewrites it"
    else echo "nvidia kernel blacklist: MISSING (${KBL_WHY}); the next run writes ${KBL}"; fi
  elif [ -f "${KBL}" ]; then echo "nvidia kernel blacklist: STALE (${KBL} present, ${KBL_WHY}); the next run removes it"
  else echo "nvidia kernel blacklist: off (${KBL_WHY})"; fi
  if have_apt_config; then
    bl="$(effective_blacklist)"
    echo "effective Unattended-Upgrade::Package-Blacklist: ${bl:-(none)}"
  fi
  for t in ${TIMERS}; do if timer_enabled "${t}"; then echo "${t}: enabled"; else echo "${t}: not enabled"; fi; done
  exit 0
fi

if [ "${MODE}" = dry ]; then
  echo "unattended-upgrades --dry-run: plan"
  if installed; then echo "  package ${PKG}: already installed"; else echo "  would: ${APT_GET} install -y ${PKG}"; fi
  if current "${AUTO}" render_auto; then echo "  ${AUTO}: already current"; else echo "  would write ${AUTO}:"; render_auto | sed 's/^/    /'; fi
  if ! have_apt_config; then echo "  effective APT::Periodic: cannot check (no ${APT_CONFIG})"
  elif effective_on; then echo "  effective APT::Periodic: already on"
  else
    periodic_report "  "
    late=0
    for k in ${PERIODIC_KEYS}; do
      w="$(winner "${k}")"
      if [ "${w}" != "${AUTO}" ] && [ -f "${w}" ]; then late=1; fi
    done
    if [ "${late}" = 1 ]; then echo "  would write ${OVERRIDE} (a file after ${AUTO##*/} switches it off):"; render_override | sed 's/^/    /'
    else echo "  writing ${AUTO##*/} should turn it on; apply re-checks with apt-config and writes ${OVERRIDE} if it does not"; fi
  fi
  if [ "${KBL_WANT}" = 1 ]; then
    if current "${KBL}" render_kbl; then echo "  nvidia kernel blacklist: already current (${KBL_WHY})"
    else echo "  would write ${KBL} (${KBL_WHY}):"; render_kbl | sed 's/^/    /'; fi
  elif [ -f "${KBL}" ]; then echo "  would remove ${KBL} (${KBL_WHY})"
  else echo "  nvidia kernel blacklist: none needed (${KBL_WHY})"; fi
  for t in ${TIMERS}; do if timer_enabled "${t}"; then echo "  ${t}: already enabled"; else echo "  would: systemctl enable --now ${t}"; fi; done
  exit 0
fi

if [ -n "${SUDO}" ] && ! ${SUDO} true 2>/dev/null; then
  echo "WARNING: unattended-upgrades setup needs sudo and it wants a password; run 'sudo -v' then '$0' interactively."
  exit 0
fi

# write_conf <file> <render-fn>: install the render as <file>, mode 0644.
write_conf() {
  local tmp rc
  tmp="$(mktemp "${TMPDIR:-/tmp}/uu-conf.XXXXXX")" || return 1
  "$2" > "${tmp}"
  ${SUDO} mkdir -p "${CONF_DIR}" && ${SUDO} install -m 0644 "${tmp}" "$1"
  rc=$?
  rm -f "${tmp}"
  return "${rc}"
}

# Backups end in .bak: apt skips only that suffix silently, and any other name in
# apt.conf.d prints "N: Ignoring file ... invalid filename extension" on every apt
# run. Earlier versions wrote .bak-<timestamp>; rename those once.
for old in "${AUTO}".bak-*; do
  [ -e "${old}" ] || continue
  ${SUDO} mv "${old}" "${AUTO}.${old##*.bak-}.bak" && echo "renamed ${old##*/} to ${AUTO##*/}.${old##*.bak-}.bak (apt ignores it silently)"
done

changed=0
problem=0

# The kernel blacklist goes FIRST. Everything after it can turn unattended upgrades on
# (Ubuntu's unattended-upgrades postinst writes its own 20auto-upgrades), and on a driver
# host that must never happen without it: the next kernel would install unattended.
if [ "${KBL_WANT}" = 1 ]; then
  if ! current "${KBL}" render_kbl; then
    if ! write_conf "${KBL}" render_kbl; then
      echo "ERROR: ========================================================================" >&2
      echo "ERROR: could not write ${KBL} (${KBL_WHY})." >&2
      echo "ERROR: Stopping BEFORE installing ${PKG}, writing ${AUTO##*/} or ${OVERRIDE##*/}:" >&2
      echo "ERROR: turning unattended upgrades on now would let a kernel install without its" >&2
      echo "ERROR: NVIDIA module. Fix the write (sudo? read-only /etc?) and run this again." >&2
      echo "ERROR: ========================================================================" >&2
      exit 1
    fi
    echo "wrote ${KBL}: kernels no longer upgrade unattended (${KBL_WHY})"
    changed=1
  fi
elif [ -f "${KBL}" ]; then
  ${SUDO} rm -f "${KBL}" || { echo "ERROR: could not remove ${KBL}" >&2; exit 1; }
  echo "removed ${KBL} (${KBL_WHY}); kernels upgrade unattended again"
  changed=1
fi

if ! installed; then
  echo "installing ${PKG}..."
  if ! ${SUDO} env DEBIAN_FRONTEND=noninteractive "${APT_GET}" install -y -q "${PKG}"; then
    echo "install failed; refreshing the package index and retrying once..."
    ${SUDO} "${APT_GET}" update -q
    ${SUDO} env DEBIAN_FRONTEND=noninteractive "${APT_GET}" install -y -q "${PKG}" || { echo "ERROR: could not install ${PKG}" >&2; exit 1; }
  fi
  changed=1
fi

if ! current "${AUTO}" render_auto; then
  if [ -f "${AUTO}" ]; then
    BACKUP="${AUTO}.$(date +%Y%m%d%H%M%S).bak"
    ${SUDO} cp -p "${AUTO}" "${BACKUP}" && echo "kept the previous file as ${BACKUP}"
  fi
  write_conf "${AUTO}" render_auto || { echo "ERROR: could not write ${AUTO}" >&2; exit 1; }
  echo "wrote ${AUTO}"
  changed=1
fi

# Our file can be right and apt's answer still "0": a file that sorts later wins.
# A late override that already works (playground's 99zz-playground-auto-upgrades) is
# left alone and not duplicated.
if ! have_apt_config; then
  echo "WARNING: no ${APT_CONFIG}; cannot check apt's effective APT::Periodic values."
elif ! effective_on; then
  periodic_report "apt's "
  if ! current "${OVERRIDE}" render_override; then
    write_conf "${OVERRIDE}" render_override || { echo "ERROR: could not write ${OVERRIDE}" >&2; exit 1; }
    echo "wrote ${OVERRIDE} (sorts after the file that switched it off; that file is left in place)"
    changed=1
  fi
  if ! effective_on; then
    problem=1
    echo "WARNING: ========================================================================"
    echo "WARNING: apt's effective APT::Periodic is STILL OFF after writing ${OVERRIDE##*/}:"
    periodic_report "WARNING:   "
    echo "WARNING: unattended security upgrades will NOT run on this host until that is fixed."
    echo "WARNING: ========================================================================"
  fi
fi

for t in ${TIMERS}; do
  if ! timer_enabled "${t}"; then
    ${SUDO} "${SYSTEMCTL}" enable --now "${t}" && echo "enabled ${t}"
    changed=1
  fi
done

if [ "${problem}" -ne 0 ]; then
  echo "unattended-upgrades: set up, but apt's effective APT::Periodic is off (see the WARNING above)"
  exit 2
elif [ "${changed}" -eq 0 ]; then
  echo "unattended-upgrades: already set up (package installed, ${AUTO##*/} current and effective, timers enabled)"
else
  echo "unattended-upgrades: set up; security updates install daily (log: /var/log/unattended-upgrades/)"
fi
