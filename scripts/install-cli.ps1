<#
.SYNOPSIS
    Install the agenthub CLI for the current user (no administrator rights required).

.DESCRIPTION
    Copies agenthub.exe into a stable per-user location, adds that directory to the
    user PATH (if missing), broadcasts WM_SETTINGCHANGE so newly started shells see
    the change, and verifies the installed binary runs.

    Already-open terminals keep their old environment: Windows does not allow an
    installer to rewrite the environment block of a running process. Open a new
    terminal after the script finishes.

.PARAMETER Source
    Path to agenthub.exe. Defaults to <repo>\bin\agenthub.exe.

.PARAMETER InstallDir
    Target directory. Defaults to %LOCALAPPDATA%\Programs\agenthub.

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File scripts\install-cli.ps1
#>
[CmdletBinding()]
param(
    [string]$Source = "",
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\agenthub')
)

$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($Source)) {
    $repoRoot = Split-Path -Parent $PSScriptRoot
    $Source = Join-Path $repoRoot 'bin\agenthub.exe'
}
$Source = [System.IO.Path]::GetFullPath($Source)
if (-not (Test-Path -LiteralPath $Source -PathType Leaf)) {
    Write-Error "agenthub.exe not found: $Source`nBuild it first: go build -o bin/agenthub.exe ./cmd/agenthub"
    exit 1
}

$InstallDir = [System.IO.Path]::GetFullPath($InstallDir)
if (-not (Test-Path -LiteralPath $InstallDir)) {
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
}
$dest = Join-Path $InstallDir 'agenthub.exe'

# Copy via a temp file in the same directory, then replace atomically.
$tmp = Join-Path $InstallDir ('.agenthub.tmp.' + [System.Guid]::NewGuid().ToString('N') + '.exe')
try {
    Copy-Item -LiteralPath $Source -Destination $tmp -Force
    try {
        Move-Item -LiteralPath $tmp -Destination $dest -Force
    } catch {
        Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
        Write-Error "Cannot replace $dest (is agenthub.exe currently running?). Close running agenthub processes and retry.`n$($_.Exception.Message)"
        exit 1
    }
} catch {
    if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
    throw
}

# Add InstallDir to the user PATH (idempotent, keeps existing entries untouched).
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if ($null -eq $userPath) { $userPath = '' }
$entries = @($userPath -split ';' | Where-Object { $_.Trim() -ne '' })
$normTarget = $InstallDir.TrimEnd('\').ToLowerInvariant()
$already = $false
foreach ($e in $entries) {
    if ($e.Trim().TrimEnd('\').ToLowerInvariant() -eq $normTarget) { $already = $true; break }
}
if (-not $already) {
    $entries += $InstallDir
    [Environment]::SetEnvironmentVariable('Path', ($entries -join ';'), 'User')
    $pathChanged = $true
} else {
    $pathChanged = $false
}

# Broadcast WM_SETTINGCHANGE ("Environment") so Explorer and other top-level
# listeners reload the registry environment for processes they spawn later.
$sig = @'
using System;
using System.Runtime.InteropServices;
public static class AgentHubNativeEnv {
    [DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Auto)]
    public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
    public static void Broadcast() {
        UIntPtr result;
        SendMessageTimeout(new IntPtr(0xffff), 0x001A, UIntPtr.Zero, "Environment", 0x0002, 5000, out result);
    }
}
'@
if (-not ('AgentHubNativeEnv' -as [type])) {
    Add-Type -TypeDefinition $sig
}
[AgentHubNativeEnv]::Broadcast() | Out-Null

# Verify the installed binary runs.
$verOut = & $dest version 2>&1
$exit = $LASTEXITCODE

Write-Output ("installed : " + $dest)
Write-Output ("user PATH : " + $(if ($pathChanged) { 'added ' + $InstallDir } else { 'already contains ' + $InstallDir }))

# Warn if another agenthub.exe (e.g. a leftover dev build) also sits on PATH.
$machinePath = [Environment]::GetEnvironmentVariable('Path', 'Machine')
if ($null -eq $machinePath) { $machinePath = '' }
$allDirs = @((($machinePath -split ';') + $entries) | Where-Object { $_.Trim() -ne '' })
$others = @()
foreach ($d in $allDirs) {
    $cand = Join-Path $d.Trim() 'agenthub.exe'
    if ((Test-Path -LiteralPath $cand -PathType Leaf) -and ($cand.ToLowerInvariant() -ne $dest.ToLowerInvariant())) {
        $others += $cand
    }
}
if ($others.Count -gt 0) {
    Write-Output "warning   : another agenthub.exe is also on PATH and may take precedence:"
    $others | Select-Object -Unique | ForEach-Object { Write-Output ("            " + $_) }
    Write-Output "            remove stale entries (especially from the system PATH) so the installed copy is the one that runs."
}
Write-Output ("version   : " + ($verOut -join ' '))
if ($exit -ne 0) {
    Write-Error "installed binary returned exit code $exit"
    exit 1
}

# Report whether this shell can resolve it right now (old shells keep old PATH).
$resolved = $null
try { $resolved = (Get-Command agenthub -ErrorAction SilentlyContinue | Select-Object -First 1).Source } catch { }
if ($resolved) {
    Write-Output ("resolved  : " + $resolved)
} else {
    Write-Output "note      : this terminal still has the old PATH; open a NEW terminal and run 'agenthub version'."
}
