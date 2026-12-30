#Requires -Version 7.3
# Use an unsigned preserve pair, with all files intact. Only the in-memory
# BUILD.txt strings are mutated. Neither component is executed or re-signed.
[CmdletBinding()]
param([Parameter(Mandatory)] [string] $UnsignedPair)

$ErrorActionPreference = 'Stop'
$checked = @(. "$PSScriptRoot/check-windows-migration.ps1" -Kit $UnsignedPair -ReviewUnsigned -PreserveIdentity)
if ($checked.Count -ne 2 -or $checked[0].Target -cne 'Full' -or $checked[1].Target -cne 'Recovery' -or
    $checked[0].SignatureVerified -or $checked[1].SignatureVerified) { throw 'Expected unsigned Full and Recovery inventories.' }
$original = [IO.File]::ReadAllText((Resolve-Path -LiteralPath (Join-Path $UnsignedPair 'Full/BUILD.txt')).Path)
$label = 'v0.0.0-dev.preserve'
$compiler = Get-FullBuildToolchain $original $label $true
if ($compiler -cne 'go1.27.5') { throw 'Use the current build generation.' }
# Both modes have the same ordered feature patches. The isolated candidate
# excludes the identity handoff patch and uses a different daemon build tag.
$isolated = $original.Replace($label, 'v0.0.0-dev.migration').Replace('observer_preserve', 'observer_migration') -creplace '(?m)^Patch [0-9a-f]{64}  0004-windows-preserve-identity\.patch\n', ''
if ((Get-FullBuildToolchain $isolated 'v0.0.0-dev.migration' $false) -cne $compiler) { throw 'Isolated build rejected.' }

$hasFeed = $original -cmatch '(?m)^Patch [0-9a-f]{64}  0019-windows-background-feed\.patch$'
if ($hasFeed) {
    # The intact pre-feed generation remains valid for rollback.
    $older = $original -creplace '(?m)^Patch [0-9a-f]{64}  0019-windows-background-feed\.patch\n', ''
    if ((Get-FullBuildToolchain $older $label $true) -cne $compiler) { throw 'Previous complete generation rejected.' }
}

$errors = [ordered]@{
    'mixed versions'  = $original.Replace("tailscale.exe`ngo`t$compiler", "tailscale.exe`ngo`tgo1.27.4")
    'legacy compiler' = $original.Replace($compiler, 'go1.27.4')
    'missing patch'   = $original -creplace '(?m)^Patch [0-9a-f]{64}  0016-security-deps\.patch\n', ''
    'missing fix'     = $original -creplace '(?m)^Patch [0-9a-f]{64}  0017-path-failback\.patch\n', ''
    'reordered fixes' = $original.Replace('0017-path-failback.patch','SWAPPED').Replace('0016-security-deps.patch','0017-path-failback.patch').Replace('SWAPPED','0016-security-deps.patch')
    'patch order'     = $original.Replace('0014-cached-network.patch', '0015-path-progress.patch')
    'changed hash'    = $original -creplace '(?m)^Patch [a-f0-9]', 'Patch Q'
    'second header'   = $original + "`nUpstream tailscale.com@v1.106.6`n"
    'duplicate tool'  = $original.Replace("Observer-Desktop.exe`n", "tailscaled.exe`n")
    'missing member'  = $original.Substring(0, $original.IndexOf("Observer-Desktop.exe`n", [StringComparison]::Ordinal))
    'module'          = $original.Replace("path`ttailscale.com/cmd/tailscale`n", "path`ttailscale.com/cmd/tailscaled`n")
    'extra version'   = $original + "go`t$compiler`n"
    'architecture'    = $original.Replace('GOARCH=amd64', 'GOARCH=arm64')
    'other OS'        = $original.Replace('GOOS=windows', 'GOOS=linux')
    'wrong mode'      = $original.Replace('observer_preserve', 'observer_migration')
    'extra tags'      = $original + "build`t-tags=ts_omit_logtail`n"
    'other CLI tags'  = $original.Replace("-tags=ts_omit_logtail`n", "-tags=ts_omit_logtail,observer_full`n")
    'missing flag'    = $original.Replace("build`t-trimpath=true`n", '')
}
# A nine-patch record missing one member now has the same length as
# its predecessor. The ordered sequence must catch that substitution.
$missing = if ($hasFeed) { 'Unexpected Full patch sequence.' } else { 'Unknown Full generation.' }
$expected = @{
    'missing patch'   = $missing
    'missing fix'     = $missing
    'legacy compiler' = 'Unexpected Full build header.'
    'second header'   = 'Unexpected Full build header.'
    'reordered fixes' = 'Unexpected Full patch sequence.'
    'patch order'     = 'Unexpected Full patch sequence.'
    'changed hash'    = 'Unexpected Full patch sequence.'
    'duplicate tool'  = 'Unexpected Windows program order.'
    'missing member'  = 'Incomplete Go program inventory.'
    'mixed versions'  = 'Missing or mixed Go program metadata.'
    'module'          = 'Missing or mixed Go program metadata.'
    'extra version'   = 'Missing or mixed Go program metadata.'
    'architecture'    = 'Unexpected Windows build settings.'
    'other OS'        = 'Unexpected Windows build settings.'
    'wrong mode'      = 'Unexpected Windows build settings.'
    'extra tags'      = 'Unexpected Windows build settings.'
    'other CLI tags'  = 'Unexpected Windows build settings.'
    'missing flag'    = 'Unexpected Windows build settings.'
}
if ($hasFeed) {
    $errors['wrong feed'] = $original.Replace('0019-windows-background-feed.patch','0019-other.patch')
    $expected['wrong feed'] = 'Unexpected Full patch sequence.'
    $errors['feed order'] = $original.Replace('0019-windows-background-feed.patch','SWAPPED').Replace('0017-path-failback.patch','0019-windows-background-feed.patch').Replace('SWAPPED','0017-path-failback.patch')
    $expected['feed order'] = 'Unexpected Full patch sequence.'
}
if ($errors.Count -ne $expected.Count) { throw 'Missing mutation or rejection stage.' }
foreach ($test in $errors.Keys) {
    if ($errors[$test] -ceq $original) { throw "Invalid mutation fixture for $test" }
    try { $null = Get-FullBuildToolchain $errors[$test] $label $true }
    catch [Management.Automation.RuntimeException] {
        if (!$expected.ContainsKey($test) -or $_.Exception.Message -cne $expected[$test]) { throw }
        continue
    }
    throw "Unexpectedly accepted $test"
}
Write-Output "Windows Full metadata passed both modes and rejected all $($errors.Count) invalid records."
