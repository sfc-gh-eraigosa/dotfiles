#!/usr/bin/env bash
# Test driver for opt/profiles/.goenv.sh: which Go an interactive shell gets.
#
# Regression: the profile set GOENV_ROOT=$HOME/go while install.sh installs and
# pins Go in $HOME/.goenv (the clone it maintains, which the fleet pins probe
# and opt/etc/fleet/pins.yaml also read). Two goenv trees: a pin bump landed in
# ~/.goenv, every host's PINS read "ok", and every interactive shell kept
# running the old Go from ~/go. The profile also ran `goenv shell <newest
# installed>`, overriding the `goenv global <pin>` install.sh sets.
#
# Hermetic: a temp HOME with a stub goenv; no real Go is touched.
# Run: bash opt/profiles/goenv_profile_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../.." && pwd)"
# shellcheck source=../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

GOENV_SH="${SELF_DIR}/.goenv.sh"
TMP=$(mktemp -d)
trap 'rm -rf "${TMP}"' EXIT

# make_home <name> <global> <installed...> -> prints the HOME path
make_home() {
    _h="${TMP}/$1"; _g="$2"; shift 2
    mkdir -p "${_h}/.goenv/bin" "${_h}/.goenv/shims" "${_h}/.goenv/versions"
    for v in "$@"; do mkdir -p "${_h}/.goenv/versions/${v}"; done
    printf '%s\n' "${_g}" > "${_h}/.goenv/version"
    cat > "${_h}/.goenv/bin/goenv" <<'STUB'
#!/bin/sh
case "$1" in
    init) # a shell function, like the real init, so `goenv shell X` sets GOENV_VERSION
        shift; echo "$*" > "${GOENV_ROOT}/init.args"
        echo 'goenv() { if [ "$1" = shell ]; then export GOENV_VERSION="$2"; else command goenv "$@"; fi; }' ;;
    global) cat "${GOENV_ROOT}/version" ;;
    rehash) echo "rehash $2" >> "${GOENV_ROOT}/rehash.calls" ;;
    versions) ls "${GOENV_ROOT}/versions" | sort -V ;;
esac
STUB
    chmod +x "${_h}/.goenv/bin/goenv"
    printf '%s' "${_h}"
}

# effective <shell> <home> [VAR=value ...] -> "GOENV_ROOT|effective version"
effective() {
    _sh="$1"; _home="$2"; shift 2
    # TERM_PROGRAM=vscode takes the editor early-return, so the daily
    # `go install` maintenance never runs in a test.
    env -i HOME="${_home}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode "$@" "${_sh}" -c "
        . '${GOENV_SH}'
        printf '%s|%s' \"\${GOENV_ROOT}\" \"\${GOENV_VERSION:-\$(goenv global)}\"" 2>/dev/null
}

for sh in bash zsh; do
    command -v "${sh}" >/dev/null 2>&1 || { echo "SKIP: ${sh} not installed"; continue; }

    # 1. One root: the tree install.sh maintains.
    H=$(make_home "${sh}-pin" 1.26.9 1.26.1 1.26.9 1.27.0)
    out=$(effective "${sh}" "${H}")
    assert_eq "${out%%|*}" "${H}/.goenv" "${sh}: GOENV_ROOT is \$HOME/.goenv (install.sh's tree)"

    # 2. The pin install.sh set as global wins, even with a newer Go installed.
    assert_eq "${out#*|}" "1.26.9" "${sh}: the goenv global pin is honoured over the newest installed"

    # 3. No usable global (system, or a pin not installed yet) -> newest installed.
    H=$(make_home "${sh}-system" system 1.26.1 1.27.0)
    out=$(effective "${sh}" "${H}")
    assert_eq "${out#*|}" "1.27.0" "${sh}: global=system falls back to the newest installed"
    H=$(make_home "${sh}-missing" 1.28.0 1.26.1 1.27.0)
    out=$(effective "${sh}" "${H}")
    assert_eq "${out#*|}" "1.27.0" "${sh}: a global that is not installed falls back to the newest installed"

    # 4. An explicit GOENV_VERSION is never overridden.
    H=$(make_home "${sh}-explicit" 1.26.9 1.26.1 1.26.9)
    out=$(effective "${sh}" "${H}" GOENV_VERSION=1.26.1)
    assert_eq "${out#*|}" "1.26.1" "${sh}: an explicit GOENV_VERSION is left alone"

    # 6. A fallback pick the profile exported is re-decided, not inherited as
    #    if explicit: a long-lived parent (herdr/tmux server) started before
    #    the pin was installed must not hold every later pane on the old Go
    #    (spark, 2026-10-23: herdr from 2026-10-02 kept GOENV_VERSION=1.26.1).
    H=$(make_home "${sh}-inherited" 1.27.3 1.26.1 1.27.3)
    out=$(effective "${sh}" "${H}" GOENV_VERSION=1.26.1 GOENV_VERSION_AUTO=1.26.1)
    assert_eq "${out#*|}" "1.27.3" "${sh}: an inherited auto-picked GOENV_VERSION yields to the installed pin"
    H=$(make_home "${sh}-autoset" system 1.26.1 1.27.0)
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode "${sh}" -c "
        . '${GOENV_SH}'; printf '%s' \"\${GOENV_VERSION_AUTO:-}\"" 2>/dev/null)
    assert_eq "${out}" "1.27.0" "${sh}: the fallback pick is marked as the profile's own"

    # 7. One module cache for every Go version. goenv sets GOPATH to
    #    $HOME/go/<version>, and the module cache defaults to $GOPATH/pkg/mod,
    #    so each Go bump started from an empty cache: every module re-downloaded
    #    ("go: downloading" on stderr, ~35 fleet warnings per host on
    #    2026-11-14) and kept again per version (5 GB on jetson1).
    H=$(make_home "${sh}-modcache" 1.27.4 1.27.4)
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode "${sh}" -c "
        . '${GOENV_SH}'; printf '%s' \"\${GOMODCACHE:-}\"" 2>/dev/null)
    assert_eq "${out}" "${H}/go/pkg/mod" "${sh}: GOMODCACHE is \$HOME/go/pkg/mod, shared by every goenv version"
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode GOMODCACHE=/elsewhere "${sh}" -c "
        . '${GOENV_SH}'; printf '%s' \"\${GOMODCACHE:-}\"" 2>/dev/null)
    assert_eq "${out}" "/elsewhere" "${sh}: a GOMODCACHE already set is left alone"

    # 8. The shell does not wait for the shim rehash, and nothing is dropped:
    #    init is asked for --no-rehash, GOROOT/GOPATH are still set before the
    #    profile returns (rehash --only-manage-paths), and the shims are still
    #    rewritten, in the background.
    H=$(make_home "${sh}-rehash" 1.27.4 1.27.4)
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode "${sh}" -c "
        . '${GOENV_SH}'; cat \"\${GOENV_ROOT}/init.args\"; grep -c -- '--only-manage-paths' \"\${GOENV_ROOT}/rehash.calls\"" 2>/dev/null | tr '\n' ' ')
    assert_eq "${out}" "- --no-rehash ${sh} 1 " "${sh}: init runs with --no-rehash and the paths are managed before the profile returns"
    _n=0; until grep -qx 'rehash ' "${H}/.goenv/rehash.calls" 2>/dev/null || [ "${_n}" -ge 50 ]; do sleep 0.1; _n=$((_n + 1)); done
    assert_eq "$(grep -cx 'rehash ' "${H}/.goenv/rehash.calls")" "1" "${sh}: the shims are still rehashed, once, in the background"
done

# 5. A login shell (.profile, no .goenv.sh) finds go in $HOME/.goenv/shims,
#    never the retired $HOME/go/shims, whose shims run the old tree's Go
#    (wslgiga1/spark1/jetson1 on 2026-10-22: `bash -lc 'go version'` was 1.26.1).
PROFILE="${SELF_DIR}/.profile"
for sh in bash sh; do
    command -v "${sh}" >/dev/null 2>&1 || { echo "SKIP: ${sh} not installed"; continue; }
    H="${TMP}/${sh}-login"
    for tree in go .goenv; do
        mkdir -p "${H}/${tree}/shims"
        printf '#!/bin/sh\necho %s\n' "${tree}" > "${H}/${tree}/shims/go"
        chmod +x "${H}/${tree}/shims/go"
    done
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin "${sh}" -c ". '${PROFILE}' >/dev/null 2>&1; go" 2>/dev/null)
    assert_eq "${out}" ".goenv" "${sh}: a login shell runs go from \$HOME/.goenv/shims, not the retired \$HOME/go/shims"
done

_test_report
