#Requires -Version 5.1
<#
Run the attended Scheme A or C check against a pre-staged Linux binary.
Use only a trusted kit and the verified Talus Connect installation.
This launcher never reads Talus settings or Tailscale credentials.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateRange(1,9007199254740991)][long]$ServerId,
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$ServerName,
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$PluginDir,
    [ValidateSet('amd64','arm64')][string]$LinuxArch = 'amd64',
    [string]$KitDir = '',
    [ValidateNotNullOrEmpty()][string]$HttpsDomain,
    [switch]$IPv6,
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'
$options = @()
if ($PSBoundParameters.ContainsKey('HttpsDomain')) {
    if ($HttpsDomain -cnotmatch '^[a-z0-9.-]{1,253}$') {
        throw 'Supply a lowercase DNS name without scheme, port or path'
    }
    $options = @('--https', $HttpsDomain)
    if ($IPv6) { $options += '--ipv6' }
} elseif ($IPv6) {
    throw 'IPv6 requires Scheme C with -HttpsDomain'
}
if ($ServerName -match '[\x00-\x1f]' -or $ServerName.Length -gt 256) {
    throw 'Invalid server name'
}
if (-not $KitDir) {
    $KitDir = $PSScriptRoot
    if (-not (Test-Path -LiteralPath (Join-Path $KitDir 'observer-check-windows-amd64.exe'))) {
        $KitDir = Join-Path (Split-Path -Parent $PSScriptRoot) 'build/field-kit'
    }
}
function Get-FieldArtifactHash([string]$File) {
    $artifact = Get-Item -LiteralPath $File
    if ($artifact.PSIsContainer -or ($artifact.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Expected a local regular file'
    }
    $receipt = [IO.File]::ReadAllText($artifact.FullName + '.sha256').TrimEnd()
    # A Windows PowerShell process started by another PowerShell version can
    # inherit a module path without Get-FileHash. Use the framework directly.
    $sha256 = [Security.Cryptography.SHA256]::Create()
    try {
        $stream = [IO.File]::OpenRead($artifact.FullName)
        try {
            $digest = [BitConverter]::ToString($sha256.ComputeHash($stream)).Replace('-', '').ToLowerInvariant()
        } finally { $stream.Dispose() }
    } finally { $sha256.Dispose() }
    if ($receipt -cne "$digest  $($artifact.Name)") { throw 'Local artifact checksum or filename mismatch' }
    return $digest
}
$adapter = (Resolve-Path -LiteralPath $PluginDir).ProviderPath
if ($adapter -notmatch '^[A-Za-z]:\\' -or -not (Test-Path -LiteralPath (Join-Path $adapter 'server/field-terminal.mjs') -PathType Leaf)) {
    throw 'A local Talus Connect installation with the field adapter is required'
}
$manifest = Get-Content -LiteralPath (Join-Path $adapter 'plugin.json') -Encoding UTF8 -Raw | ConvertFrom-Json
if ($manifest.name -cne 'talus-connect' -or [version]$manifest.version -lt [version]'0.4.0') {
    throw 'Talus Connect 0.4.0 or newer is required'
}
$node = Get-Command -Name node.exe -CommandType Application | Select-Object -First 1
$version = & $node.Source --version
if ($LASTEXITCODE -ne 0 -or $version -notmatch '^v(\d+)\.' -or [int]$Matches[1] -lt 24) {
    throw 'Use Node.js 24 or newer for the terminal adapter'
}
$client = (Resolve-Path -LiteralPath (Join-Path $KitDir 'observer-check-windows-amd64.exe')).ProviderPath
$linux = "observer-check-linux-$LinuxArch"
$null = Get-FieldArtifactHash $client
$sha = Get-FieldArtifactHash (Join-Path $KitDir $linux)
$target = "/tmp/$linux-$($sha.Substring(0,12))"
if ($CheckOnly) {
    & $client field-plan @options
    if ($LASTEXITCODE -ne 0) { throw 'Field transport preflight failed' }
    Write-Output "Local checks passed. Expected remote file $target"
    return
}
& $client field-auto $adapter $ServerId $ServerName $target $sha @options
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
