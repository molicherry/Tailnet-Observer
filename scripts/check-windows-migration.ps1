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

# The publisher checks the metadata of each named program separately.
# A matching flag from the desktop cannot satisfy the service check.
function Assert-MigrationProgram([string] $Record, [string] $Toolchain, [string] $Main, [string] $Tags) {
    $lines = $Record -csplit "`n"
    if (!$Record.StartsWith("go`t$Toolchain`npath`t$Main`n", [StringComparison]::Ordinal) -or
        ($lines -cmatch '^go\t').Count -ne 1 -or ($lines -cmatch '^path\t').Count -ne 1) {
        throw 'Missing or mixed Go program metadata.'
    }
    foreach ($setting in @("-tags=$Tags", '-trimpath=true', 'CGO_ENABLED=0', 'GOOS=windows', 'GOARCH=amd64', 'GOAMD64=v1')) {
        $key = [regex]::Escape($setting.Split('=')[0])
        $found = @($lines -cmatch "^build\t$key=")
        if ($found.Count -ne 1 -or $found[0] -cne "build`t$setting") { throw 'Unexpected Windows build settings.' }
    }
}

# Match the ordered generations in internal/release.WindowsBuildToolchain.
# A malformed or missing last patch must never select a legacy compiler.
function Get-FullBuildToolchain([string] $Build, [string] $Version, [bool] $Preserve) {
    $parts = $Build -csplit "`n`n", 2
    if ($parts.Count -ne 2 -or $parts[0].Length -gt 4096 -or $Build.Contains("`r")) {
        throw 'Malformed Full header.'
    }
    $lines = $parts[0] -csplit "`n"
    $base = @('0001-magicsock-observer-hooks.patch', '0002-linux-full-localapi.patch', '0003-windows-isolated-migration.patch')
    if ($Preserve) { $base += '0004-windows-preserve-identity.patch' }
    $base += '0005-windows-full-revision.patch'
    $ordered = @(
        '0006-passive-quality.patch', '0007-observed-relays.patch',
        'wireguard-go/0001-passive-receive.patch', '0013-full-private-path.patch',
        '0014-cached-network.patch', '0015-path-progress.patch',
        '0016-security-deps.patch', '0017-path-failback.patch', '0019-windows-background-feed.patch'
    )
    $extra = $lines.Count - 7 - $base.Count
    if ($extra -eq 2) {
        $base += $ordered[0], $ordered[2]
    } elseif (($extra -ge 3 -and $extra -le 6) -or $extra -eq 8 -or $extra -eq $ordered.Count) {
        $base += $ordered[0..($extra - 1)]
    } elseif ($extra -ne 0) {
        throw 'Unknown Full generation.'
    }
    $go = if ($extra -eq 8 -or $extra -eq $ordered.Count) { 'go1.27.5' } else { 'go1.27.4' }
    if ($lines[0] -cne "Tailnet Observer Windows Full amd64 $Version" -or
        !$lines[1].StartsWith('Private development build. Unsigned. ', [StringComparison]::Ordinal) -or
        $lines[2] -cne "Toolchain $go" -or
        $lines[3] -cne 'Upstream tailscale.com@v1.106.6' -or
        $lines[4] -cne 'Revision bd219a1824803eebe7d61aa7454d94c684f2d22d' -or
        $lines[5] -cne 'Module h1:B74p2QKw74hoeP8ZMTW33+xxdfD81ZA6IQrC5pWStM4=' -or
        $lines[6] -cne 'Core and CLI 1.106.6-dev-observer-full (1.106.6-dev)' -or
        $parts[1] -cmatch '(?m)^(Toolchain|Upstream|Revision|Module|Core and CLI|Patch) ' ) {
        throw 'Unexpected Full build header.'
    }
    for ($i=0; $i -lt $base.Count; $i++) {
        if ($lines[7+$i] -cnotmatch ('^Patch [0-9a-f]{64}  ' + [regex]::Escape($base[$i]) + '$')) {
            throw 'Unexpected Full patch sequence.'
        }
    }
    $mode = if ($Preserve) { 'observer_preserve' } else { 'observer_migration' }
    $module = 'github.com/molicherry/Tailnet-Observer'
    $programs = [ordered]@{
        'tailscaled.exe'          = @('tailscale.com/cmd/tailscaled', "ts_omit_logtail,observer_full,$mode")
        'tailscale.exe'           = @('tailscale.com/cmd/tailscale', 'ts_omit_logtail')
        'observer-agent-full.exe' = @("$module/integrations/tsnetserver", 'ts_omit_logtail,observer_windows_full')
        'observer-doctor.exe'     = @("$module/cmd/observer-agent-full", 'ts_omit_logtail')
        'Observer-Desktop.exe'    = @("$module/desktop", 'desktop,production,ts_omit_logtail')
    }
    # buildinfo may also include a blank line after a replaced dependency.
    $records = $parts[1].TrimEnd("`n") -csplit '\n{2,}(?=[^\n\t]+\.exe\n)'
    if ($records.Count -ne $programs.Count) { throw 'Incomplete Go program inventory.' }
    $i = 0
    foreach ($file in $programs.Keys) {
        $record = $records[$i++] -csplit "`n", 2
        if ($record.Count -ne 2 -or $record[0] -cne $file) { throw 'Unexpected Windows program order.' }
        Assert-MigrationProgram $record[1] $go $programs[$file][0] $programs[$file][1]
    }
    return $go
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
    $record = Get-CheckedItem (Join-Path $dir 'BUILD.txt') $false
    if ($record.Length -gt 4MB) { throw 'Oversized build record.' }
    $build = [IO.File]::ReadAllText($record.FullName)
    if ($build.Contains("`r") -or $build.Contains([char]0)) { throw 'Malformed build record.' }
    if ($name -ceq 'Recovery') {
        $offset = $build.IndexOf("`ngo`t", [StringComparison]::Ordinal)
        if ($offset -lt 0 -or !$build.StartsWith("Tailnet Observer Windows Recovery $version`n", [StringComparison]::Ordinal) -or
            !$build.Contains('Requires independent release verification and explicit local approval.') -or
            !$build.Contains('Windows setup wizard v1 for 1.106.6.') -or
            ($PreserveIdentity -and !$build.Contains('Windows migration journal versions 1,2.'))) { throw 'Missing recovery trust anchor or schema support.' }
        Assert-MigrationProgram $build.Substring($offset + 1) $toolchain 'github.com/molicherry/Tailnet-Observer/cmd/observer-migrate' 'ts_omit_logtail,observer_migration'
    } else {
        $toolchain = Get-FullBuildToolchain $build $version ([bool]$PreserveIdentity)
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
