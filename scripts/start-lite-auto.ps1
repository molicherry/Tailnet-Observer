#Requires -Version 5.1
<#
First-time Scheme A (IPv4) pairing from a verified, trusted private kit.
Use the local Talus Connect installation. Never supply a key or a login URL.
-CheckOnly reads local prerequisites without executing either program or Node.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$PluginDir,
    [Parameter(Mandatory)][ValidateRange(1,9007199254740991)][long]$ServerId,
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$ServerName,
    [ValidateNotNullOrEmpty()][string]$ProfileDir = [IO.Path]::Combine(
        [Environment]::GetFolderPath('LocalApplicationData'), 'TailnetObserverLite'),
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'Windows is required' }
if ([string]::IsNullOrWhiteSpace($ServerName) -or $ServerName -match '[\x00-\x1f\x7f"]' -or
    [Text.Encoding]::UTF8.GetByteCount($ServerName) -gt 256) {
    throw 'Invalid Talus server name'
}

function Assert-LiteAutoPath([string]$Path, [bool]$Directory, [switch]$AllowNew) {
    if ($Path -cnotmatch '^[A-Za-z]:\\[^\\]' -or $Path.EndsWith('\') -or
        $Path.Substring(2) -match '[\x00-\x1f<>:"/|?*%]' -or $Path.Contains('$(') -or
        $Path -match '[. ](\\|$)' -or [IO.Path]::GetFullPath($Path) -ine $Path -or
        [IO.DriveInfo]::new($Path.Substring(0, 3)).DriveType -ne [IO.DriveType]::Fixed) {
        throw 'Use a canonical absolute path on a fixed local drive'
    }
    # Inspect parents first, before following any directory junction.
    $probe = [IO.Path]::GetPathRoot($Path)
    foreach ($part in $Path.Substring(3).Split('\')) {
        $probe = [IO.Path]::Combine($probe, $part)
        try { $attrs = [IO.File]::GetAttributes($probe) }
        catch [IO.FileNotFoundException] {
            if ($AllowNew -and $probe -eq $Path) { return }
            throw 'Missing required file or parent directory'
        }
        if (($attrs -band [IO.FileAttributes]::ReparsePoint) -or
            [bool]($attrs -band [IO.FileAttributes]::Directory) -ne ($probe -ne $Path -or $Directory)) {
            throw 'Unexpected file type or reparse point in local path'
        }
    }
}

Assert-LiteAutoPath $ProfileDir $true -AllowNew
foreach ($dir in $PSScriptRoot, $PluginDir) {
    if ($ProfileDir.StartsWith($dir + '\', [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Keep the private Lite profile outside the kit and plugin directories'
    }
}
if ([IO.Directory]::Exists($ProfileDir)) {
    foreach ($entry in [IO.Directory]::EnumerateFileSystemEntries($ProfileDir)) {
        if ([IO.Path]::GetFileName($entry) -cne 'lite.lock') {
            throw 'First pairing only. Existing Lite data will not be replaced.'
        }
        Assert-LiteAutoPath $entry $false
    }
}

Assert-LiteAutoPath $PluginDir $true
$metadata = [IO.Path]::Combine($PluginDir, 'plugin.json')
Assert-LiteAutoPath $metadata $false
Assert-LiteAutoPath ([IO.Path]::Combine($PluginDir, 'server', 'service-terminal.mjs')) $false
$plugin = [IO.File]::ReadAllText($metadata) | ConvertFrom-Json
if ($plugin.name -cne 'talus-connect' -or $plugin.version -cnotmatch '^\d+\.\d+\.\d+$' -or
    [version]$plugin.version -lt [version]'0.5.0') {
    throw 'Talus Connect 0.5.0 or newer is required'
}
$node = Get-Command -Name node.exe -CommandType Application | Select-Object -First 1
if ([Diagnostics.FileVersionInfo]::GetVersionInfo($node.Source).ProductMajorPart -lt 24) {
    throw 'Use Node.js 24 or newer for the terminal adapter'
}

$manifest = [IO.Path]::Combine($PSScriptRoot, 'SHA256SUMS')
Assert-LiteAutoPath $manifest $false
if ([IO.FileInfo]::new($manifest).Length -gt 4096) { throw 'Invalid kit digest list' }
$digests = @{}
foreach ($line in [IO.File]::ReadAllLines($manifest, [Text.Encoding]::ASCII)) {
    if ($line -cnotmatch '\A([0-9a-f]{64})  ([a-zA-Z0-9._-]+)\z' -or
        $digests.ContainsKey($Matches[2])) {
        throw 'Invalid or duplicate kit digest entry'
    }
    $digests[$Matches[2]] = $Matches[1]
}

# Hold the verified executables open without sharing writes through pairing.
$streams = @()
$sha = [Security.Cryptography.SHA256]::Create()
try {
    foreach ($name in 'observer-server', 'observer-lite.exe') {
        if ($digests.Keys -cnotcontains $name) { throw "Missing digest for $name" }
        $file = [IO.Path]::Combine($PSScriptRoot, $name)
        Assert-LiteAutoPath $file $false
        $stream = [IO.File]::OpenRead($file)
        $streams += $stream
        $actual = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '').ToLowerInvariant()
        if ($stream.Length -eq 0 -or $actual -cne $digests[$name]) { throw "Checksum mismatch for $name" }
    }
    if ($CheckOnly) {
        Write-Output 'Local prerequisites passed for first pairing (Scheme A, IPv4). No connection or profile changes.'
        return
    }
    $client = [IO.Path]::Combine($PSScriptRoot, 'observer-lite.exe')
    $serverHash = $digests['observer-server']
    & $client lite-auto $ProfileDir $PluginDir $ServerId $ServerName $serverHash
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} finally {
    $sha.Dispose()
    foreach ($stream in $streams) { $stream.Dispose() }
}
