# Generates a machine-verifiable release manifest for a built artifact set.
#
# PRD A05 permits shipping the application layer unsigned, provided a manifest
# with SHA-256 checksums and build provenance is delivered alongside it. This
# script produces that manifest; verify it with scripts/verify-release-manifest.ps1
# (or any JSON reader) on the target machine.
param(
    [Parameter(Mandatory = $true)][string]$ArtifactDir,
    [string]$OutFile = "release-manifest.json"
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path -Path $ArtifactDir -PathType Container)) {
    Write-Error "artifact directory not found: $ArtifactDir"
}

$repoRoot = Split-Path -Parent $PSScriptRoot
$goVersion = ""
try { $goVersion = (& go version) -join " " } catch { $goVersion = "unknown" }
$gitCommit = ""
try { $gitCommit = (& git -C $repoRoot rev-parse HEAD) -join "" } catch { $gitCommit = "unknown" }
$gitDirty = $false
try {
    $status = (& git -C $repoRoot status --porcelain) -join ""
    $gitDirty = -not [string]::IsNullOrWhiteSpace($status)
} catch { $gitDirty = $true }

$artifacts = @()
Get-ChildItem -Path $ArtifactDir -File | Sort-Object Name | ForEach-Object {
    $hash = (Get-FileHash -Path $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    $artifacts += [ordered]@{
        name   = $_.Name
        size   = $_.Length
        sha256 = $hash
    }
}

if ($artifacts.Count -eq 0) {
    Write-Error "no files found in $ArtifactDir"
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
        application_layer = "may be unsigned; authenticity is established by this manifest only"
        driver_layer      = "wintun.dll is consumed unmodified from the upstream signed release"
    }
    artifacts      = $artifacts
}

$json = $manifest | ConvertTo-Json -Depth 6
Set-Content -Path $OutFile -Value $json -Encoding UTF8
Write-Output "manifest written: $OutFile ($($artifacts.Count) artifacts)"
