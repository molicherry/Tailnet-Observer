# Generates an unsigned SHA-256 integrity manifest for a built artifact set (Phase 0 draft).
#
# PRD A05 permits shipping the Windows application layer unsigned only when accompanied by
# a SHA-256 checksum manifest and independent detached release signing. This script emits
# the SHA-256 integrity manifest; attach a separate detached signature before release and
# verify hashes with Get-FileHash -Algorithm SHA256 (Windows) or sha256sum (Linux/macOS).
param(
    [Parameter(Mandatory = $true)][string]$ArtifactDir,
    [string]$OutFile = "release-manifest.json"
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path -Path $ArtifactDir -PathType Container)) {
    Write-Error "artifact directory not found: $ArtifactDir"
}

$resolvedArtifactDir = (Resolve-Path -Path $ArtifactDir).Path
$outCandidate = if ([System.IO.Path]::IsPathRooted($OutFile)) { $OutFile } else { Join-Path (Get-Location).Path $OutFile }
$resolvedOutFile = [System.IO.Path]::GetFullPath($outCandidate)
$pathComparison = if ([System.IO.Path]::DirectorySeparatorChar -eq '\') {
    [System.StringComparison]::OrdinalIgnoreCase
} else {
    [System.StringComparison]::Ordinal
}

$repoRoot = Split-Path -Parent $PSScriptRoot
$goVersion = "unknown"
try {
    $goOut = (& go version) -join " "
    if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($goOut)) { $goVersion = $goOut }
} catch {}
$gitCommit = "unknown"
try {
    $revOut = (& git -C $repoRoot rev-parse HEAD) -join ""
    if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($revOut)) { $gitCommit = $revOut }
} catch {}
$gitDirty = $true
try {
    $status = (& git -C $repoRoot status --porcelain) -join ""
    if ($LASTEXITCODE -eq 0) {
        $gitDirty = -not [string]::IsNullOrWhiteSpace($status)
    }
} catch { $gitDirty = $true }

$artifacts = @()
Get-ChildItem -Path $resolvedArtifactDir -File | Sort-Object Name | ForEach-Object {
    $fullPath = [System.IO.Path]::GetFullPath($_.FullName)
    if ([string]::Equals($fullPath, $resolvedOutFile, $pathComparison)) {
        return
    }
    $hash = (Get-FileHash -Path $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    $artifacts += [ordered]@{
        name   = $_.Name
        size   = $_.Length
        sha256 = $hash
    }
}

if ($artifacts.Count -eq 0) {
    Write-Error "no files found in $resolvedArtifactDir"
}

$manifest = [ordered]@{
    schema_version = 1
    generated_at   = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    build          = [ordered]@{
        go_version = $goVersion
        git_commit = $gitCommit
        git_dirty  = $gitDirty
    }
    signing        = [ordered]@{
        application_layer = "may be unsigned; this manifest provides SHA-256 integrity only and requires an independent detached signature for release authenticity (PRD A05)"
        driver_layer      = "wintun.dll is consumed unmodified from the upstream signed release"
    }
    artifacts      = @($artifacts)
}

$outParent = Split-Path -Parent $resolvedOutFile
if (-not [string]::IsNullOrWhiteSpace($outParent) -and -not (Test-Path -Path $outParent -PathType Container)) {
    New-Item -ItemType Directory -Path $outParent -Force | Out-Null
}
$json = ($manifest | ConvertTo-Json -Depth 6) + "`n"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($resolvedOutFile, $json, $utf8NoBom)
Write-Output "manifest written: $resolvedOutFile ($($artifacts.Count) artifacts)"
