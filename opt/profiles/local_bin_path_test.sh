#!/usr/bin/env bash
# ~/.local/bin comes just ahead of the system folders in .zshrc and .bashrc.
# Runs only the _local_bin_first block of each file, so no plugin or host file matters.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")" || exit 1
pass=0 fail=0
export HOME=/h
check() { # name shell file PATH want
	local got block
	block=$(sed -n '/^_local_bin_first() {$/,/^unset -f _local_bin_first$/p' "$3")
	[ -n "$block" ] || { echo "FAIL $1: no block in $3"; fail=$((fail + 1)); return; }
	# shellcheck disable=SC2016 # expands in the shell under test
	got=$("$(command -v "$2")" -c 'PATH=$1; eval "$2"; printf %s "$PATH"' _ "$4" "$block")
	if [ "$got" = "$5" ]; then pass=$((pass + 1)); else echo "FAIL $1 ($2): got $got, want $5"; fail=$((fail + 1)); fi
}
for pair in bash:.bashrc zsh:.zshrc; do
	sh=${pair%%:*} rc=${pair#*:}
	command -v "$sh" >/dev/null || { echo "SKIP $sh is not installed"; continue; }
	check "missing" "$sh" "$rc" /h/opt/bin:/usr/bin:/bin /h/opt/bin:/h/.local/bin:/usr/bin:/bin
	check "after, moved" "$sh" "$rc" /usr/local/bin:/usr/bin:/h/.local/bin:/x /h/.local/bin:/usr/local/bin:/usr/bin:/x
	check "already first" "$sh" "$rc" /h/.local/bin:/h/opt/bin:/usr/bin /h/.local/bin:/h/opt/bin:/usr/bin
	check "Nix" "$sh" "$rc" /x:/h/.nix-profile/bin:/usr/bin /x:/h/.local/bin:/h/.nix-profile/bin:/usr/bin
	check "no system folder" "$sh" "$rc" /a:/b /h/.local/bin:/a:/b
	check "a space survives" "$sh" "$rc" "/a b:/usr/bin" "/a b:/h/.local/bin:/usr/bin"
done
echo "local_bin_path_test: $pass passed, $fail failed"
[ "$fail" = 0 ]
