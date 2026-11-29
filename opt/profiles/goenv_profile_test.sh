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
        # and `goenv rehash ...` evals sh-rehash, which is how GOROOT/GOPATH get set
        echo 'goenv() { if [ "$1" = shell ]; then export GOENV_VERSION="$2"; elif [ "$1" = rehash ]; then shift; eval "$(command goenv sh-rehash "$@")"; else command goenv "$@"; fi; }' ;;
    sh-rehash) echo "sh-rehash $2" >> "${GOENV_ROOT}/rehash.calls"; echo 'export GOROOT="${GOENV_ROOT}/versions/managed"' ;;
    global) cat "${GOENV_ROOT}/version" ;;
    rehash) # the shim rewrite: slow, so a test can tell whether the shell waited
        sleep "${STUB_REHASH_SLEEP:-0}"; echo "rehash $2" >> "${GOENV_ROOT}/rehash.calls" ;;
    versions) ls "${GOENV_ROOT}/versions" | sort -V ;;
esac
STUB
    chmod +x "${_h}/.goenv/bin/goenv"
    printf '%s' "${_h}"
}

# current_shims <home>: a `go` shim newer than goenv's rehash script that names
# this root, which is what the profile takes as "the shims are current".
current_shims() {
    mkdir -p "$1/.goenv/libexec"; : > "$1/.goenv/libexec/goenv-rehash"
    touch -t 202101010000 "$1/.goenv/libexec/goenv-rehash"
    echo "export GOENV_ROOT=\"$1/.goenv\"" > "$1/.goenv/shims/go"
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

    # 8. Nothing is dropped by --no-rehash: init is asked for it, and GOROOT
    #    is still exported before the profile returns (through the shell
    #    function, in this shell, not a child).
    H=$(make_home "${sh}-rehash" 1.27.4 1.27.4)
    current_shims "${H}"
    out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode STUB_REHASH_SLEEP=1 "${sh}" -c "
        . '${GOENV_SH}'; cat \"\${GOENV_ROOT}/init.args\"; echo \"\${GOROOT:-unset}\"; grep -cx 'rehash ' \"\${GOENV_ROOT}/rehash.calls\"" 2>/dev/null | tr '\n' ' ')
    assert_eq "${out}" "- --no-rehash ${sh} ${H}/.goenv/versions/managed 0 " "${sh}: init runs with --no-rehash, GOROOT is set, and the profile did not wait for the shim rewrite"
    _n=0; until grep -qx 'rehash ' "${H}/.goenv/rehash.calls" 2>/dev/null || [ "${_n}" -ge 80 ]; do sleep 0.1; _n=$((_n + 1)); done
    assert_eq "$(grep -cx 'rehash ' "${H}/.goenv/rehash.calls" 2>/dev/null)" "1" "${sh}: ... and the shims are still rehashed, once, in the background"

    # 9. Shims that are not current (none yet; older than goenv's rehash
    #    script, i.e. goenv was upgraded; written for another root): rehash
    #    deletes them all before writing them back, so the profile waits.
    for case in none old other-root; do
        H=$(make_home "${sh}-stale-${case}" 1.27.4 1.27.4)
        case "${case}" in
            old) current_shims "${H}"; touch -t 202001010000 "${H}/.goenv/shims/go" ;;
            other-root) current_shims "${H}"; echo 'export GOENV_ROOT="/somewhere/else"' > "${H}/.goenv/shims/go"; touch "${H}/.goenv/shims/go" ;;
        esac
        out=$(env -i HOME="${H}" PATH=/usr/bin:/bin TERM_PROGRAM=vscode STUB_REHASH_SLEEP=1 "${sh}" -c "
            . '${GOENV_SH}'; grep -cx 'rehash ' \"\${GOENV_ROOT}/rehash.calls\"" 2>/dev/null)
        assert_eq "${out}" "1" "${sh}: shims not current (${case}) -> the profile waits for the rehash"
    done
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

# 10. pyenv keeps its shim rehash (in the background) wherever init is asked
#     for --no-rehash, and rbenv's init still rehashes itself.
for rc in .zshrc .bashrc; do
    assert_eq "$(grep -c 'pyenv init - --no-rehash' "${SELF_DIR}/${rc}")" "$(grep -c 'command pyenv rehash' "${SELF_DIR}/${rc}")" "${rc}: every pyenv init --no-rehash has its rehash"
    assert_eq "$(grep -c 'pyenv init - --no-rehash' "${SELF_DIR}/${rc}")" "1" "${rc}: pyenv init runs with --no-rehash"
    assert_eq "$(grep -c 'rbenv init.*--no-rehash' "${SELF_DIR}/${rc}")" "0" "${rc}: rbenv init still rehashes (its rehash can delete every shim first)"
done

_test_report
