#Requires -Version 7.3
# Publisher review of an isolated build. No execution of files from the kit.
[CmdletBinding(DefaultParameterSetName = 'Signed')]
param(
    [Parameter(Mandatory)] [string] $Kit,
    [switch] $PreserveIdentity,
    [Parameter(Mandatory, ParameterSetName = 'Review')] [switch] $ReviewUnsigned,
    [Parameter(Mandatory, ParameterSetName = 'Signed')] [string] $Verifier,
    [Parameter(Mandatory, ParameterSetName = 'Signed')]
    [ValidatePattern('^[a-fA-F0-9]{64}$')] [string] $PublicKey
)

$ErrorActionPreference = 'Stop'
function Get-CheckedItem([string] $Path, [bool] $Directory) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -ne $Directory -or
        ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Unexpected file type or reparse point.'
    }
    return $item
}

function Get-MigrationDigest([string] $Path) {
    (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Assert-MigrationText([string] $Path, [string] $Expected) {
    $bytes = [Text.Encoding]::ASCII.GetBytes($Expected)
    $raw = [IO.File]::ReadAllBytes($Path)
    if (-not [Linq.Enumerable]::SequenceEqual[byte]($bytes, $raw)) { throw 'Noncanonical or mismatched release metadata.' }
}

$root = (Get-CheckedItem $Kit $true).FullName
if (@(Get-ChildItem -LiteralPath $root -Force).Count -ne 2) { throw 'Expected Full and Recovery only.' }
if (-not $ReviewUnsigned) {
    $checker = (Get-CheckedItem $Verifier $false).FullName
    if ([IO.Path]::GetExtension($checker) -ine '.exe' -or
        $checker.StartsWith($root + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Use an independently trusted verifier outside the kit.'
    }
}
$expected = [ordered]@{
    Full = @('BUILD.txt','Desktop-Notices.txt','Go-LICENSE.txt','Observer-Desktop.exe',
        'Tailscale-LICENSE.txt','Tailscale-Notices.md','Tailscale-PATENTS.txt','Tailscale-Windows.md',
        'Wails-LICENSE.txt','Wintun-LICENSE.txt','observer-agent-full.exe','observer-doctor.exe',
        'tailscale.exe','tailscaled.exe','wintun.dll')
    Recovery = @('BUILD.txt','Go-LICENSE.txt','Sys-LICENSE.txt','WinIO-LICENSE.txt','observer-migrate.exe')
}
$result = foreach ($name in $expected.Keys) {
    $dir = (Get-CheckedItem (Join-Path $root $name) $true).FullName
    $files = $expected[$name]
    $members = $files + @('SHA256SUMS','RELEASE_MANIFEST.txt')
    if (-not $ReviewUnsigned) { $members += 'RELEASE_MANIFEST.txt.sig' }
    $items = @(Get-ChildItem -LiteralPath $dir -Force)
    if ($items.Count -ne $members.Count) { throw 'Incomplete or unexpected kit.' }
    foreach ($item in $items) {
        if ($item.Name -cnotin $members -or $item.PSIsContainer -or $item.Length -le 0 -or
            $item.Length -gt 1GB -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'Unexpected package member.'
        }
    }
    $version = if ($name -ceq 'Recovery') { 'v0.0.0-dev.recovery' } elseif ($PreserveIdentity) { 'v0.0.0-dev.preserve' } else { 'v0.0.0-dev.migration' }
    if (-not $ReviewUnsigned) {
        $receipt = @(& $checker -public-key $PublicKey -version $version -arch amd64 $dir)
        if ($LASTEXITCODE -ne 0 -or $receipt.Count -ne 1 -or
            $receipt[0] -cne 'Windows manifest signature, target and all payload digests verified. Driver and installation checks are separate.') {
            throw 'Independent signature verification failed.'
        }
    }
    $sums = foreach ($file in $files) {
        $digest = Get-MigrationDigest (Join-Path $dir $file)
        if ($file -ceq 'wintun.dll' -and $digest -cne 'e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce') {
            throw 'Unexpected Wintun bytes.'
        }
        "$digest  $file`n"
    }
    $inventory = Join-Path $dir 'SHA256SUMS'
    $manifest = Join-Path $dir 'RELEASE_MANIFEST.txt'
    Assert-MigrationText $inventory ($sums -join '')
    $hash = Get-MigrationDigest $inventory
    Assert-MigrationText $manifest "Tailnet Observer Windows Full v1`nversion=$version`narch=amd64`nsha256sums=$hash`n"
    $build = [IO.File]::ReadAllText((Join-Path $dir 'BUILD.txt'))
    if ($name -ceq 'Recovery') {
        if (!$build.Contains('Requires independent release verification and explicit local approval.') -or
            !$build.Contains('-tags=ts_omit_logtail,observer_migration') -or
            !$build.Contains('Windows setup wizard v1 for 1.106.6.') -or
            ($PreserveIdentity -and !$build.Contains('Windows migration journal versions 1,2.'))) { throw 'Missing recovery trust anchor, schema support or build tags.' }
    } else {
        $tags = if ($PreserveIdentity) { 'observer_preserve' } else { 'observer_migration' }
        if (!$build.Contains('Toolchain go1.27.4') -or
            !$build.Contains('Upstream tailscale.com@v1.106.6') -or
            !$build.Contains('Revision bd219a1824803eebe7d61aa7454d94c684f2d22d') -or
            !$build.Contains('0005-windows-full-revision.patch') -or
            !$build.Contains("Tailnet Observer Windows Full amd64 $version`n") -or
            !$build.Contains("-tags=ts_omit_logtail,observer_full,$tags`n") -or
            ($build.Contains('0004-windows-preserve-identity.patch') -ne [bool]$PreserveIdentity)) {
            throw 'Unexpected Full build provenance.'
        }
    }
    [pscustomobject]@{
        Target = $name
        Version = $version
        Files = $files.Count
        ManifestSHA256 = (Get-MigrationDigest $manifest)
        SignatureVerified = (-not $ReviewUnsigned)
    }
}
$result
