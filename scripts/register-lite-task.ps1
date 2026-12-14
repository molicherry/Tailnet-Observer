#Requires -Version 5.1
<#
Run from a verified private kit kept in a trusted, permanent location.
Both -CheckOnly and -WhatIf run only the offline profile preflight.
Registration never starts the task or replaces an existing task.
#>
[CmdletBinding(SupportsShouldProcess = $true)]
param(
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$ProfileDir,
    [switch]$CheckOnly
)

$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'Windows is required' }

function Assert-LiteTaskPath([string]$Path, [bool]$Directory) {
    # Task Scheduler expands environment variables and task arguments.
    # Reject ambiguous Win32 paths before any filesystem access.
    if ($Path -cnotmatch '^[A-Za-z]:\\[^\\]' -or $Path.EndsWith('\') -or
        $Path.Substring(2) -match '[\x00-\x1f<>:"/|?*%]' -or $Path.Contains('$(') -or
        $Path -match '[. ](\\|$)' -or [IO.Path]::GetFullPath($Path) -ine $Path -or
        [IO.DriveInfo]::new($Path.Substring(0, 3)).DriveType -ne [IO.DriveType]::Fixed) {
        throw 'Use a canonical absolute path on a fixed local drive'
    }
    $probe = $Path
    while ($probe) {
        $attrs = [IO.File]::GetAttributes($probe)
        if (($attrs -band [IO.FileAttributes]::ReparsePoint) -or
            [bool]($attrs -band [IO.FileAttributes]::Directory) -ne $Directory) {
            throw 'Unexpected file type or reparse point in Lite path'
        }
        $probe = [IO.Path]::GetDirectoryName($probe)
        $Directory = $true
    }
}

$client = [IO.Path]::Combine($PSScriptRoot, 'observer-lite.exe')
$manifest = [IO.Path]::Combine($PSScriptRoot, 'SHA256SUMS')
Assert-LiteTaskPath $ProfileDir $true
$profiles = @('profile.dpapi', 'collector.profile' | Where-Object {
    Test-Path -LiteralPath ([IO.Path]::Combine($ProfileDir, $_))
})
if ($profiles.Count -ne 1) { throw 'Expected exactly one paired or writer-only Lite profile' }
Assert-LiteTaskPath ([IO.Path]::Combine($ProfileDir, $profiles[0])) $false
Assert-LiteTaskPath $client $false
Assert-LiteTaskPath $manifest $false

if ([IO.FileInfo]::new($manifest).Length -gt 4096) { throw 'Invalid kit digest list' }
$digests = @{}
foreach ($line in [IO.File]::ReadAllLines($manifest, [Text.Encoding]::ASCII)) {
    if ($line -cnotmatch '\A([0-9a-f]{64})  ([a-zA-Z0-9._-]+)\z' -or
        $digests.ContainsKey($Matches[2])) {
        throw 'Invalid or duplicate kit digest entry'
    }
    $digests[$Matches[2]] = $Matches[1]
}
if ($digests.Keys -cnotcontains 'observer-lite.exe') { throw 'Missing Windows Lite digest' }

# Keep a read-only file handle through the check and task registration.
$stream = [IO.File]::OpenRead($client)
try {
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $actual = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '').ToLowerInvariant()
    } finally { $sha.Dispose() }
    if ($actual -cne $digests['observer-lite.exe']) { throw 'Windows Lite checksum mismatch' }

    & $client lite-check $ProfileDir
    if ($LASTEXITCODE -ne 0) { throw 'Lite profile preflight failed for this Windows account' }
    if ($CheckOnly) {
        Write-Output 'Offline checks passed. No task changes.'
        return
    }
    $task = 'Tailnet Observer Lite'
    if (-not $PSCmdlet.ShouldProcess($task, 'Register a limited task at next user logon')) { return }

    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    try {
        $sid = $identity.User.Value
        $account = $identity.Name
        if (-not $sid -or -not $account -or $identity.IsSystem -or $sid -in 'S-1-5-19','S-1-5-20') {
            throw 'Use the interactive account that paired this Lite profile'
        }
        # Task Scheduler can reject a literal SID in LogonTrigger.UserId.
        # Resolve the desktop account and verify it still identifies this token.
        $resolved = [Security.Principal.NTAccount]::new($account).Translate([Security.Principal.SecurityIdentifier])
        if ($resolved.Value -ne $sid) { throw 'Cannot confirm the current Windows account' }
    } finally { $identity.Dispose() }

    $existing = Get-ScheduledTask -TaskPath '\' | Where-Object { $_.TaskName -eq $task }
    if ($existing) { throw 'Tailnet Observer Lite is already registered. Existing task left unchanged.' }
    $action = New-ScheduledTaskAction -Execute $client -WorkingDirectory $PSScriptRoot -Argument ('lite-run "{0}"' -f $ProfileDir)
    $trigger = New-ScheduledTaskTrigger -AtLogOn -User $account
    $principal = New-ScheduledTaskPrincipal -UserId $account -LogonType Interactive -RunLevel Limited
    $settings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) `
        -RestartCount 3 -RestartInterval ([TimeSpan]::FromMinutes(1)) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
    Register-ScheduledTask -TaskName $task -TaskPath '\' -Action $action -Trigger $trigger `
        -Principal $principal -Settings $settings | Out-Null
    Write-Output 'Tailnet Observer Lite registered. It will run at the next logon of this user.'
} finally { $stream.Dispose() }
