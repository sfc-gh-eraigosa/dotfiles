#!/usr/bin/env bash
# Test driver for the "nvm-lazy" block: nvm.sh is read on first use, not at
# every shell start, and nothing nvm did before is lost.
#
# Why (pi1, 2026-11-29): reading nvm.sh cost 0.2-0.5 s per shell with the file
# in memory and seconds when the SD card had to be read, and a zsh login shell
# read it twice (~/.profile, then ~/.zshrc).
#
# The block lives in two places (opt/profiles/.bashrc, and the profile that
# opt/scripts/system/antigravity_install.sh writes to ~/.antigravity.profile).
# This test holds the two copies identical and runs the block under bash, zsh
# and dash (the generated profile is reached from ~/.profile at a GUI login).
#
# Hermetic: a temp HOME with a stub nvm.sh; no real nvm is touched.
# Run: bash opt/profiles/nvm_lazy_test.sh
set -u

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SELF_DIR}/../.." && pwd)"
# shellcheck source=../../ai/_test_helpers.sh
. "${REPO_ROOT}/ai/_test_helpers.sh"

TMP=$(mktemp -d)
trap 'rm -rf "${TMP}"' EXIT

# block <file> -> the lines between the markers, indentation removed
block() { sed -n '/# >>> nvm-lazy/,/# <<< nvm-lazy/p' "$1" | sed 's/^[[:space:]]*//'; }
block "${SELF_DIR}/.bashrc" > "${TMP}/bashrc.block"
block "${REPO_ROOT}/opt/scripts/system/antigravity_install.sh" > "${TMP}/profile.block"
assert_eq "$([ -s "${TMP}/profile.block" ] && echo found || echo empty)" "found" "the block is present"
assert_eq "$(cmp -s "${TMP}/bashrc.block" "${TMP}/profile.block" && echo same || echo differ)" "same" "the .bashrc block and the generated-profile block are identical"
BLOCK="${TMP}/profile.block"

# Neither file reads nvm.sh outside the block any more.
for f in "${SELF_DIR}/.bashrc" "${REPO_ROOT}/opt/scripts/system/antigravity_install.sh"; do
    n=$(sed '/# >>> nvm-lazy/,/# <<< nvm-lazy/d' "$f" | grep -c '^[^#]*\. *"\$NVM_DIR/nvm\.sh"')
    assert_eq "${n}" "0" "$(basename "$f"): nvm.sh is read only inside the block"
done

# make_home <name> -> HOME with a stub nvm.sh that records each time it is
# read (and with which arguments), and defines the functions the real one does.
make_home() {
    _h="${TMP}/$1"; mkdir -p "${_h}/.nvm"
    cat > "${_h}/.nvm/nvm.sh" <<STUB
echo "read \$*" >> "${_h}/nvm.reads"
nvm_version() { echo v1; }
nvm() { echo "real-nvm \$*"; }
nvm_ls() { echo "real-ls \$*"; }
STUB
    printf '%s' "${_h}"
}
# run <shell> <home> <code after the block> -> output, one line
run() {
    env -i HOME="$2" PATH=/usr/bin:/bin "$(command -v "$1")" -c "
        NVM_DIR=\"\$HOME/.nvm\"
        . '${BLOCK}'
        $3" 2>&1 | tr '\n' ' ' | sed 's/ $//'
}
reads() { if [ -e "$1/nvm.reads" ]; then tr '\n' ';' < "$1/nvm.reads"; else printf none; fi; }

for sh in bash zsh dash; do
    command -v "${sh}" >/dev/null 2>&1 || { echo "SKIP: ${sh} not installed"; continue; }

    # 1. Starting a shell does not read nvm.sh, and `nvm` is still a command.
    H=$(make_home "${sh}-start")
    assert_eq "$(run "${sh}" "${H}" 'command -v nvm >/dev/null 2>&1 && echo has-nvm')" "has-nvm" "${sh}: nvm is a command after the block"
    assert_eq "$(reads "${H}")" "none" "${sh}: ... and nvm.sh was not read to get there"

    # 2. The first call reads nvm.sh once, with --no-use, and runs the real
    #    nvm with the caller's arguments; the second call does not read again.
    H=$(make_home "${sh}-call")
    assert_eq "$(run "${sh}" "${H}" 'nvm use 24; nvm current')" "real-nvm use 24 real-nvm current" "${sh}: nvm runs the real function with its arguments"
    assert_eq "$(reads "${H}")" "read --no-use;" "${sh}: ... nvm.sh is read once, with --no-use"

    # 3. Tab completion calls nvm_ls, never nvm: it loads nvm too.
    H=$(make_home "${sh}-ls")
    assert_eq "$(run "${sh}" "${H}" 'nvm_ls node; nvm version')" "real-ls node real-nvm version" "${sh}: nvm_ls (tab completion) loads nvm as well"
    assert_eq "$(reads "${H}")" "read --no-use;" "${sh}: ... with one read"

    # 4. The caller's own positional parameters are untouched by the load.
    H=$(make_home "${sh}-args")
    assert_eq "$(run "${sh}" "${H}" 'set -- a b; nvm x >/dev/null; echo "$*"')" "a b" "${sh}: loading nvm leaves the caller's arguments alone"

    # 5. The block read a second time (profile, then rc) after nvm is loaded
    #    keeps the real nvm: no stub is put back, nvm.sh is not read again.
    H=$(make_home "${sh}-twice")
    assert_eq "$(run "${sh}" "${H}" "nvm a >/dev/null; . '${BLOCK}'; nvm b")" "real-nvm b" "${sh}: reading the block again keeps the loaded nvm"
    assert_eq "$(reads "${H}")" "read --no-use;" "${sh}: ... and does not read nvm.sh again"

    # 6. nvm.sh removed after the shell started: one clear failure, no loop.
    H=$(make_home "${sh}-gone")
    out=$(run "${sh}" "${H}" 'rm "$NVM_DIR/nvm.sh"; nvm ls >/dev/null 2>&1; echo "rc=$?"; command -v nvm >/dev/null 2>&1 || echo no-stub-left')
    assert_eq "${out}" "rc=127 no-stub-left" "${sh}: nvm.sh gone -> rc 127 and the stub removes itself"

    # 7. nvm was never installed: the block defines nothing.
    mkdir -p "${TMP}/${sh}-nonvm"
    assert_eq "$(run "${sh}" "${TMP}/${sh}-nonvm" 'command -v nvm >/dev/null 2>&1 && echo has-nvm || echo no-nvm; echo "rc=$?"')" "no-nvm rc=0" "${sh}: without nvm the block does nothing"
done

_test_report
