#!/usr/bin/env bash
# Test driver for opt/scripts/system/setup_jtop.sh
#
# What must hold:
#   * gff jetson.jtop.enabled=false (from install.sh's exported GFF_* value, or
#     asked of gff on a standalone run) stops and disables the jtop service and
#     touches nothing else: no pip install, no enable, no restart. This is the
#     fix for `fleet update` turning jtop back on after it was disabled by hand;
#   * anything but an explicit false keeps today's behaviour (fail-open): the
#     flag true, unset, or unreadable installs jetson-stats, enables and
#     restarts the service;
#   * a host that is not a Jetson is left alone whatever the flag says;
#   * the flag is declared in features.yaml, on by default, and documented.
#
# Hermetic: the hardware library, sudo, pip3, systemctl and gff are stubs on a
# temp PATH that log their calls; nothing touches the host.
#
# Run: bash opt/scripts/system/setup_jtop_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../../.." && pwd)"
# shellcheck source=../../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

SCRIPT="${SELF_DIR}/setup_jtop.sh"
FEATURES="${REPO_ROOT}/.github/gff/features.yaml"
AGENTS="${SELF_DIR}/AGENTS.md"

assert_file_exists "${SCRIPT}" "setup_jtop.sh exists"
assert_exit_code 0 "parses with bash -n" bash -n "${SCRIPT}"
set +e

TMP="$(mktemp -d "${TMPDIR:-/tmp}/setup_jtop_test.XXXXXX")"
trap 'rm -rf "${TMP}"' EXIT
BIN="${TMP}/bin"
LOG="${TMP}/calls.log"
mkdir -p "${BIN}"

cat >"${TMP}/jetson.sh" <<'EOF'
is_jetson() { return 0; }
EOF
cat >"${TMP}/not-jetson.sh" <<'EOF'
is_jetson() { return 1; }
EOF
cat >"${BIN}/sudo" <<'EOF'
#!/bin/sh
exec env "$@"
EOF
cat >"${BIN}/pip3" <<EOF
#!/bin/sh
echo "pip3 \$*" >>"${LOG}"
EOF
cat >"${BIN}/systemctl" <<EOF
#!/bin/sh
if [ "\$1" = list-unit-files ]; then echo "\${STUB_UNITS:-jtop.service enabled enabled}"; exit 0; fi
echo "systemctl \$*" >>"${LOG}"
[ "\$1" = disable ] && [ -n "\${STUB_DISABLE_FAIL:-}" ] && exit 1
exit 0
EOF
# gff stub: answers "get jetson.jtop.enabled" from \$STUB_GFF_ANSWER.
cat >"${TMP}/gff" <<'EOF'
#!/bin/sh
# Exact shape only: gff --source <repo> get jetson.jtop.enabled
[ "$1" = --source ] && [ -n "$2" ] && [ "$3" = get ] && [ "$4" = jetson.jtop.enabled ] &&
    [ -n "${STUB_GFF_ANSWER:-}" ] && echo "${STUB_GFF_ANSWER}"
exit 0
EOF
chmod +x "${BIN}"/* "${TMP}/gff"

# run <hardware-lib> <env assignments...>: the script's output goes to
# ${TMP}/out, its exit status is returned, the stubs' calls land in ${LOG}.
run() {
    _lib="$1"
    shift
    : >"${LOG}"
    env -u GFF_JETSON_JTOP_ENABLED PATH="${BIN}:${PATH}" HOME="${TMP}/home" \
        SETUP_JTOP_HARDWARE_LIB="${TMP}/${_lib}" JTOP_GFF="${TMP}/no-gff" "$@" \
        bash "${SCRIPT}" >"${TMP}/out" 2>&1
}
calls() { cat "${LOG}"; }
has() { calls | grep -q -- "$1"; }
check() { # check <label> <command...>: pass when the command succeeds
    _label="$1"
    shift
    if "$@"; then assert_eq ok ok "${_label}"; else assert_eq nope ok "${_label}"; fi
}
lacks() { ! has "$1"; }

# --- flag false from install.sh's export --------------------------------------
run jetson.sh GFF_JETSON_JTOP_ENABLED=false
assert_eq "$?" "0" "flag false: exits 0"
check "flag false: jtop is disabled and stopped" has "systemctl disable --now jtop"
check "flag false: jetson-stats is not pip-installed" lacks "pip3"
check "flag false: the service is not enabled again" lacks "systemctl enable"
check "flag false: the service is not restarted" lacks "systemctl restart"
check "flag false: says so" grep -q "jtop is off on this host" "${TMP}/out"

# --- a disable that fails is reported, not claimed as done ---------------------
run jetson.sh GFF_JETSON_JTOP_ENABLED=false STUB_DISABLE_FAIL=1
assert_eq "$?" "1" "disable fails: the script exits non-zero so the run is not reported green"
check "disable fails: warns" grep -q "could not disable jtop" "${TMP}/out"
check "disable fails: does not claim jtop is off" sh -c "! grep -q 'jtop is off on this host' '${TMP}/out'"
check "disable fails: says it may still run" grep -q "jtop may still be running" "${TMP}/out"
check "disable fails: still does not pip-install" lacks "pip3"

# --- the legacy jetson_stats unit name ----------------------------------------
run jetson.sh GFF_JETSON_JTOP_ENABLED=false STUB_UNITS="jetson_stats.service enabled enabled"
check "legacy unit: jetson_stats is disabled and stopped" has "systemctl disable --now jetson_stats"

# --- only the unit itself, not another unit that contains the name -----------
run jetson.sh GFF_JETSON_JTOP_ENABLED=false STUB_UNITS="xjtop.service enabled enabled"
check "lookalike unit: nothing is disabled" lacks "disable"

# --- a standalone run through a symlink (the ~/opt link on a real host) -------
# gff is strict here: it answers only when --source is a real checkout.
cat >"${TMP}/gff-strict" <<'EOF'
#!/bin/sh
[ "$1" = --source ] && [ -f "$2/.github/gff/features.yaml" ] && [ "$3" = get ] &&
    [ "$4" = jetson.jtop.enabled ] && echo "${STUB_GFF_ANSWER:-}"
exit 0
EOF
chmod +x "${TMP}/gff-strict"
mkdir -p "${TMP}/home"
ln -s "${REPO_ROOT}/opt" "${TMP}/home/opt"
: >"${LOG}"
env -u GFF_JETSON_JTOP_ENABLED PATH="${BIN}:${PATH}" HOME="${TMP}/home" \
    SETUP_JTOP_HARDWARE_LIB="${TMP}/jetson.sh" JTOP_GFF="${TMP}/gff-strict" STUB_GFF_ANSWER=false \
    bash "${TMP}/home/opt/scripts/system/setup_jtop.sh" >"${TMP}/out" 2>&1
assert_eq "$?" "0" "via the ~/opt symlink: exits 0"
check "via the ~/opt symlink: gff found the checkout, so jtop is disabled" has "systemctl disable --now jtop"
check "via the ~/opt symlink: nothing is pip-installed" lacks "pip3"

# --- flag true: today's behaviour --------------------------------------------
run jetson.sh GFF_JETSON_JTOP_ENABLED=true
assert_eq "$?" "0" "flag true: exits 0"
check "flag true: jetson-stats is installed" has "pip3 install -U jetson-stats"
check "flag true: the service is enabled" has "systemctl enable jtop"
check "flag true: the service is restarted" has "systemctl restart jtop"
check "flag true: nothing is disabled" lacks "disable"

# --- no export: ask gff itself ------------------------------------------------
run jetson.sh JTOP_GFF="${TMP}/gff" STUB_GFF_ANSWER=false
check "standalone: gff says false, so jtop is disabled" has "systemctl disable --now jtop"
check "standalone: gff says false, so nothing is enabled" lacks "systemctl enable"

run jetson.sh JTOP_GFF="${TMP}/gff" STUB_GFF_ANSWER=true
check "standalone: gff says true, so jtop is enabled" has "systemctl enable jtop"

# --- fail-open: an unreadable flag keeps today's behaviour --------------------
run jetson.sh
check "no export and no gff: jtop is enabled as before" has "systemctl enable jtop"
check "no export and no gff: nothing is disabled" lacks "disable"

run jetson.sh JTOP_GFF="${TMP}/gff" STUB_GFF_ANSWER=
check "gff gives no answer: jtop is enabled as before" has "systemctl enable jtop"

# --- not a Jetson --------------------------------------------------------------
run not-jetson.sh GFF_JETSON_JTOP_ENABLED=false
assert_eq "$?" "0" "not a Jetson: exits 0"
assert_eq "$(calls)" "" "not a Jetson: no command runs"
check "not a Jetson: says so" grep -q "Not on NVIDIA Jetson hardware" "${TMP}/out"

# --- the flag is declared, on by default and documented -----------------------
assert_grep "features.yaml declares jetson.jtop.enabled" 'path: jetson.jtop.enabled' "${FEATURES}"
check "jetson.jtop.enabled defaults to true" \
    sh -c "grep -A3 'path: jetson.jtop.enabled' '${FEATURES}' | grep -q 'boolDefault: true'"
assert_grep "AGENTS.md documents jetson.jtop.enabled" 'jetson.jtop.enabled' "${AGENTS}"

_test_report
