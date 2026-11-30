#!/usr/bin/env bash
# Structural test for install-grok.ps1 and its setup-apps.ps1 wiring.
#
# HONEST SCOPE: there is no PowerShell on the Linux hosts that run this repo's
# CI, and the repo has no Pester suite, so this checks the script's SHAPE (the
# properties that matter for safety) — it does NOT execute it. Behavioural
# proof is the live Windows evidence row in plan task 13
# (docs/mbo/plans/grok-cli/evidence/live/windows.md); until that exists the
# Windows install is UNVERIFIED.
#
# Run: bash opt/Desktop/Apps/scripts/install-grok_test.sh
set -u
SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../../../../ai/_test_helpers.sh
. "${SELF_DIR}/../../../../ai/_test_helpers.sh"

PS="$SELF_DIR/install-grok.ps1"
SETUP="$SELF_DIR/setup-apps.ps1"
REPO="$(cd "$SELF_DIR/../../../.." && pwd)"

assert_file_exists "$PS" "install-grok.ps1 exists"
assert_grep "has a param block with -Version and -Status" '\[switch\]\$Status' "$PS"
assert_grep "validates the version before use" 'notmatch \$VersionPattern' "$PS"
assert_grep "version pattern is X.Y.Z" "\\^\\[0-9\\]\\+\\\\\\.\\[0-9\\]\\+\\\\\\.\\[0-9\\]\\+" "$PS"
assert_grep_negative "never pipes the installer into iex" '(\|[[:space:]]*iex|Invoke-Expression)' "$PS"
assert_grep "downloads the installer to a file" 'Invoke-WebRequest -Uri \$InstallerUrl -UseBasicParsing -OutFile' "$PS"
assert_grep "runs the downloaded file with -File" "'-File', \\\$tmp" "$PS"
assert_grep "removes the temp installer afterwards" 'Remove-Item -LiteralPath \$tmp' "$PS"
assert_grep "PATH is edited at USER scope" "SetEnvironmentVariable\\('Path', \\\$new, 'User'\\)" "$PS"
assert_grep_negative "never touches Machine scope" "'Machine'" "$PS"
assert_grep "PATH is read RAW (no %VAR% expansion baked in)" 'DoNotExpandEnvironmentNames' "$PS"
assert_grep "a PATH holding %VAR% entries is written back as REG_EXPAND_SZ" 'RegistryValueKind\]::ExpandString' "$PS"
assert_grep_negative "no GetEnvironmentVariable('Path','User') read (it expands)" "GetEnvironmentVariable\\('Path', 'User'\\)" "$PS"
assert_grep "registry writes target HKCU only" 'Registry\]::CurrentUser' "$PS"
assert_grep_negative "never HKLM / LocalMachine" '(LocalMachine|HKLM)' "$PS"
assert_grep "PATH edit is idempotent (checks first)" 'if \(Test-UserPathHas \$Dir\) \{ return \$false \}' "$PS"
assert_grep "repairs an empty (truncated) binary" 'Length -eq 0' "$PS"
assert_grep "re-install only when missing/broken/pinned/outdated" '\$need = ' "$PS"
assert_grep_negative "no elevation requested" '(RunAs|Start-Process[^|]*-Verb)' "$PS"
assert_grep "-Status exits before any install step" 'if \(\$Status\)' "$PS"
status_block="$(awk '/^if \(\$Status\)/,/^    exit 0/' "$PS")"
assert_eq "$(printf '%s' "$status_block" | grep -cE 'Invoke-WebRequest -Uri \$InstallerUrl|SetEnvironmentVariable|Add-UserPath|Remove-Item')" "0" "-Status block is read-only"
# balanced braces/parens (cheap syntax sanity without a parser)
assert_eq "$(tr -cd '{' < "$PS" | wc -c | tr -d ' ')" "$(tr -cd '}' < "$PS" | wc -c | tr -d ' ')" "braces balance"
assert_eq "$(tr -cd '(' < "$PS" | wc -c | tr -d ' ')" "$(tr -cd ')' < "$PS" | wc -c | tr -d ' ')" "parentheses balance"

# --- wiring ---------------------------------------------------------------
assert_grep "setup-apps gates the step on install.windows.grok, OPT-IN (fail-closed)" "Test-GffOptIn 'install.windows.grok'" "$SETUP"
assert_grep_negative "…not with the fail-open gate" "Test-GffOn 'install.windows.grok'" "$SETUP"
assert_grep "a missing gff lib still defines a fail-closed Test-GffOptIn" 'function Test-GffOptIn\(\[string\]\$Key\) \{ return \$false \}' "$SETUP"
assert_grep "setup-apps prints the skip message" 'SKIP \(gff: install.windows.grok is opt-in and not enabled\)' "$SETUP"
assert_grep "setup-apps calls the script" "install-grok.ps1" "$SETUP"
assert_grep "a grok failure is non-fatal to the rest of setup" 'Grok install failed \(non-fatal\)' "$SETUP"
# the flag must be in the namespace the WSLENV bridge carries
assert_grep "flag is in the GFF_INSTALL_WINDOWS_* namespace the WSLENV bridge exports" 'path: install\.windows\.grok$' "$REPO/.github/gff/features.yaml"
assert_eq "$(grep -A4 'path: install.windows.grok$' "$REPO/.github/gff/features.yaml" | grep -c 'boolDefault: false')" "1" "install.windows.grok defaults OFF (opt-in)"
assert_grep "bridge exports GFF_INSTALL_WINDOWS_*" 'GFF_INSTALL_WINDOWS_' "$REPO/opt/bin/install_windows.sh"
assert_grep_negative "no stale install.ai.grok-windows flag name anywhere in code" 'install\.ai\.grok-windows' "$REPO/.github/gff/features.yaml"

_test_report
