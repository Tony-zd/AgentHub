<#
.SYNOPSIS
    Clean a Windows PATH (Machine or User): drop empty entries, case-insensitive
    duplicates and optionally specific stale directories.

.DESCRIPTION
    Previews by default. With -Apply it backs up the current value to %TEMP%,
    writes the cleaned value back preserving the registry value kind
    (REG_EXPAND_SZ for Machine), and broadcasts WM_SETTINGCHANGE.

    Machine scope requires an elevated PowerShell.

.PARAMETER Scope
    Machine (system PATH, needs admin) or User (current-user PATH). Default: Machine.

.PARAMETER RemovePath
    Extra directory entries to remove (exact match, case-insensitive, trailing
    backslash ignored). Can be repeated.

.PARAMETER Apply
    Write the change. Without it the script only prints what would be removed.

.EXAMPLE
    # preview system PATH cleanup
    powershell -ExecutionPolicy Bypass -File scripts\clean-windows-path.ps1

.EXAMPLE
    # remove the stale dev build entry from the system PATH (run elevated)
    powershell -ExecutionPolicy Bypass -File scripts\clean-windows-path.ps1 -Scope Machine -RemovePath 'D:\files\AIWorkSpace\WorkBuddy\develop-space\agenthub\bin' -Apply
#>
[CmdletBinding()]
param(
    [ValidateSet('Machine', 'User')]
    [string]$Scope = 'Machine',
    [string[]]$RemovePath = @(),
    [switch]$Apply
)

$ErrorActionPreference = 'Stop'

if ($Scope -eq 'Machine') {
    $subKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'
    $root = [Microsoft.Win32.Registry]::LocalMachine
} else {
    $subKey = 'Environment'
    $root = [Microsoft.Win32.Registry]::CurrentUser
}

$key = $root.OpenSubKey($subKey, $Apply.IsPresent)
if ($null -eq $key) {
    Write-Error "Cannot open $Scope environment key for write. Run this script from an elevated PowerShell (Run as administrator)."
    exit 1
}

$kind = $key.GetValueKind('Path')
$isExpand = ($kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString)
# Always read the raw text (do not expand %VARS%) so we never bake expanded values back.
$raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)

$removeNorms = @()
foreach ($r in $RemovePath) {
    if (-not [string]::IsNullOrWhiteSpace($r)) {
        $removeNorms += $r.Trim().TrimEnd('\').ToLowerInvariant()
    }
}

$seen = New-Object 'System.Collections.Generic.HashSet[string]'
$out = New-Object 'System.Collections.Generic.List[string]'
$removed = @()
foreach ($p in ($raw -split ';')) {
    if ($p.Trim() -eq '') { $removed += '<empty>'; continue }
    $rawNorm = $p.Trim().TrimEnd('\').ToLowerInvariant()
    if ($removeNorms -contains $rawNorm) { $removed += $p; continue }
    # Compare expanded values so %SystemRoot%\system32 and C:\WINDOWS\system32 count as duplicates.
    # The first occurrence wins, and the original raw text is written back (never expanded).
    $norm = [Environment]::ExpandEnvironmentVariables($p.Trim()).TrimEnd('\').ToLowerInvariant()
    if ($seen.Add($norm)) { $out.Add($p.Trim()) } else { $removed += $p }
}

Write-Output ("scope    : " + $Scope)
Write-Output ("entries  : " + ($raw -split ';').Count + " -> " + $out.Count)
if ($removed.Count -eq 0) {
    Write-Output "nothing to clean."
    $key.Close()
    exit 0
}
Write-Output "would remove:"
foreach ($r in $removed) { Write-Output ("  - " + $r) }

if (-not $Apply) {
    Write-Output "preview only; re-run with -Apply (elevated for Machine scope) to write."
    $key.Close()
    exit 0
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$backup = Join-Path $env:TEMP ("$($Scope.ToLower())-path-backup-$stamp.txt")
Set-Content -LiteralPath $backup -Value $raw -Encoding UTF8

$new = ($out -join ';')
$writeKind = if ($isExpand) { [Microsoft.Win32.RegistryValueKind]::ExpandString } else { [Microsoft.Win32.RegistryValueKind]::String }
$key.SetValue('Path', $new, $writeKind)
$key.Close()

# Tell top-level listeners (Explorer etc.) to reload the environment.
$sig = @'
using System;
using System.Runtime.InteropServices;
public static class AgentHubCleanPathEnv {
    [DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Auto)]
    public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
    public static void Broadcast() {
        UIntPtr result;
        SendMessageTimeout(new IntPtr(0xffff), 0x001A, UIntPtr.Zero, "Environment", 0x0002, 5000, out result);
    }
}
'@
if (-not ('AgentHubCleanPathEnv' -as [type])) { Add-Type -TypeDefinition $sig }
[AgentHubCleanPathEnv]::Broadcast() | Out-Null

Write-Output ("backup   : " + $backup)
Write-Output "applied. Open a NEW terminal to pick up the cleaned PATH."
