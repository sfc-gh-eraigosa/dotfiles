<#
.SYNOPSIS
  Install or update the native Windows Grok Build CLI (grok.exe, xAI).

.DESCRIPTION
  User-level (no elevation). Called from setup-apps.ps1 behind the gff flag
  install.windows.grok (on by default; an exact false skips it); safe to re-run.

  - Runs xAI's installer (https://x.ai/cli/install.ps1) from a DOWNLOADED FILE,
    never evaluated straight off the network, so what ran is on disk if
    something goes wrong.
  - Re-runs it only when grok.exe is missing, broken (0 bytes / no version), or
    older than the stable channel's version (a tiny version-pointer fetch).
  - Adds %USERPROFILE%\.grok\bin to the USER PATH (xAI's installer only prints a
    note) — user scope only, idempotent, never rewrites other entries.
  - WSL gets the Linux binary from install.sh (install.tools.grok), not from here.
  - Native-Windows grok CONFIG (guard hooks, status line, permission rules) is not
    provisioned by this script: the guards are bash scripts and Windows runs
    them through Git Bash — a follow-up once that path is verified.

  xAI publishes no checksum for the binary; the installer's only check is that
  the new grok.exe runs --version. Pin with -Version / $env:GROK_VERSION.

.PARAMETER Version
  Install exactly X.Y.Z (default: the stable channel, or $env:GROK_VERSION).

.PARAMETER Status
  Read-only: report the installed version, the channel's version, PATH and
  sign-in state. Changes nothing.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install-grok.ps1
  powershell -ExecutionPolicy Bypass -File install-grok.ps1 -Status
#>
param(
    [string]$Version = $env:GROK_VERSION,
    [switch]$Status,
    [string]$InstallerUrl = 'https://x.ai/cli/install.ps1',
    [string]$ChannelUrl = 'https://x.ai/cli/stable'
)
$ErrorActionPreference = 'Stop'

$GrokDir = Join-Path $env:USERPROFILE '.grok'
$BinDir  = Join-Path $GrokDir 'bin'
$Exe     = Join-Path $BinDir 'grok.exe'
$VersionPattern = '^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9._]+)?$'

function Test-GrokHealthy([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return $false }
    if ((Get-Item -LiteralPath $Path).Length -eq 0) { return $false }   # truncated install
    try {
        $out = & $Path --version 2>$null
        return ($LASTEXITCODE -eq 0) -and ("$out" -match '[0-9]+\.[0-9]+')
    } catch { return $false }
}

# "grok 1.0.92 (hash)" -> "1.0.92"; '' when unreadable.
function Get-InstalledVersion([string]$Path) {
    try {
        $out = & $Path --version 2>$null
        if ("$out" -match 'grok\s+([0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9._-]*)') { return $Matches[1] }
    } catch { }
    return ''
}

# The channel's latest version, or '' when unreachable / not a version.
function Get-LatestVersion {
    try {
        $r = Invoke-WebRequest -Uri $ChannelUrl -UseBasicParsing -TimeoutSec 20
        $c = $r.Content
        if ($c -is [byte[]]) { $c = [System.Text.Encoding]::UTF8.GetString($c) }
        $v = ("$c" -split "`n")[0].Trim()
        if ($v -match $VersionPattern) { return $v }
    } catch { }
    return ''
}

# $true when $a is strictly lower than $b (numeric, per dotted field).
function Test-VersionLess([string]$a, [string]$b) {
    $x = ($a -split '-')[0].Split('.') | ForEach-Object { [int]$_ }
    $y = ($b -split '-')[0].Split('.') | ForEach-Object { [int]$_ }
    for ($i = 0; $i -lt [Math]::Max($x.Count, $y.Count); $i++) {
        $xi = if ($i -lt $x.Count) { $x[$i] } else { 0 }
        $yi = if ($i -lt $y.Count) { $y[$i] } else { 0 }
        if ($xi -lt $yi) { return $true }
        if ($xi -gt $yi) { return $false }
    }
    return $false
}

# The user PATH exactly as stored: [Environment]::GetEnvironmentVariable would EXPAND
# %VAR% entries, and writing that back would bake the expansion into the registry.
function Get-RawUserPath {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
    if (-not $key) { return '' }
    try {
        return [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    } finally { $key.Close() }
}

function Test-UserPathHas([string]$Dir) {
    $raw = Get-RawUserPath
    if (-not $raw) { return $false }
    $want = $Dir.TrimEnd('\')
    foreach ($e in ($raw -split ';')) {
        if (-not $e) { continue }
        # compare both the stored text and its expansion (an entry may be %USERPROFILE%\.grok\bin)
        if ($e.TrimEnd('\') -ieq $want) { return $true }
        if ([Environment]::ExpandEnvironmentVariables($e).TrimEnd('\') -ieq $want) { return $true }
    }
    return $false
}

# USER scope only; appends and leaves every other entry byte-for-byte as stored.
function Add-UserPath([string]$Dir) {
    if (Test-UserPathHas $Dir) { return $false }
    $raw = Get-RawUserPath
    $new = if ([string]::IsNullOrEmpty($raw)) { $Dir } else { $raw.TrimEnd(';') + ';' + $Dir }
    if ($raw -match '%') {
        # The value holds unexpanded %VAR% entries: write it back as REG_EXPAND_SZ so they
        # keep following their variables. (No WM_SETTINGCHANGE broadcast on this path: a new
        # terminal sees it after the next sign-in or an Explorer restart.)
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
        try { $key.SetValue('Path', $new, [Microsoft.Win32.RegistryValueKind]::ExpandString) } finally { $key.Close() }
    } else {
        [Environment]::SetEnvironmentVariable('Path', $new, 'User')   # also broadcasts the change
    }
    $env:Path = $env:Path.TrimEnd(';') + ';' + $Dir     # this session too
    return $true
}

if ($Version -and $Version -notmatch $VersionPattern) {
    Write-Host "install-grok: -Version must look like X.Y.Z (got '$Version')." -ForegroundColor Red
    exit 1
}

if ($Status) {
    Write-Host "=== Grok Build (native Windows) ===" -ForegroundColor Cyan
    if (Test-GrokHealthy $Exe) {
        Write-Host "  installed : $(Get-InstalledVersion $Exe)  ($Exe)"
    } else {
        Write-Host "  installed : no (missing, empty, or no version output)"
    }
    $latest = Get-LatestVersion
    Write-Host "  stable    : $(if ($latest) { $latest } else { 'unreachable' })"
    Write-Host "  user PATH : $(if (Test-UserPathHas $BinDir) { 'has .grok\bin' } else { 'missing .grok\bin' })"
    Write-Host "  signed in : $(if (Test-Path (Join-Path $GrokDir 'auth.json')) { 'credentials present' } else { 'no - run: grok login' })"
    exit 0
}

# --- decide whether to install -------------------------------------------------
$need = ''
if (-not (Test-Path -LiteralPath $Exe)) {
    $need = 'missing'
} elseif (-not (Test-GrokHealthy $Exe)) {
    Write-Host "install-grok: $Exe is broken (empty or no version output) - reinstalling." -ForegroundColor Yellow
    $need = 'broken'
} else {
    $cur = Get-InstalledVersion $Exe
    if ($Version) {
        if ($cur -ne $Version) { $need = 'pin' }
    } else {
        $latest = Get-LatestVersion
        if ($latest -and $cur -and (Test-VersionLess $cur $latest)) { $need = 'outdated' }
    }
}

if (-not $need) {
    Write-Host "Grok Build up to date: $(Get-InstalledVersion $Exe)"
} else {
    Write-Host "Installing Grok Build ($need)..." -ForegroundColor Cyan
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("grok-install-" + [guid]::NewGuid().ToString('N') + '.ps1')
    try {
        Invoke-WebRequest -Uri $InstallerUrl -UseBasicParsing -OutFile $tmp
        $psArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $tmp)
        if ($Version) { $psArgs += $Version }
        $shell = Join-Path $PSHOME 'powershell.exe'
        if (-not (Test-Path $shell)) { $shell = Join-Path $PSHOME 'pwsh.exe' }
        & $shell @psArgs
        if ($LASTEXITCODE -ne 0) { Write-Host "install-grok: xAI installer exited $LASTEXITCODE." -ForegroundColor Yellow }
    } catch {
        Write-Host "install-grok: could not run xAI's installer: $_" -ForegroundColor Red
    } finally {
        Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
    }
}

# --- PATH (user scope) -----------------------------------------------------------
if (Test-Path -LiteralPath $BinDir) {
    if (Add-UserPath $BinDir) { Write-Host "  Added $BinDir to the user PATH (open a new terminal; if grok is not found, sign out and in)." }
}

# --- verify ----------------------------------------------------------------------
if (Test-GrokHealthy $Exe) {
    Write-Host "Grok Build installed: $(Get-InstalledVersion $Exe)" -ForegroundColor Green
    Write-Host "  Run 'grok login' to sign in."
    exit 0
}
Write-Host "install-grok: grok.exe is missing or broken after install ($Exe)." -ForegroundColor Red
exit 1
