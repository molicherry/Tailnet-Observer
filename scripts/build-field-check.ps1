#Requires -Version 7.3
# Build a private, unsigned two-host test kit. Run from a Go 1.27.4 shell.
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$dest = Join-Path $repo 'build/field-kit'
$guide = Join-Path $repo 'docs/SCHEME-A-FIELD-TEST.md'
$files = @()
$saved = @{}
foreach ($name in 'GOOS', 'GOARCH', 'CGO_ENABLED', 'GOAMD64', 'GOARM64') {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}

Push-Location -LiteralPath (Join-Path $repo 'integrations/tsnetserver')
try {
    New-Item -ItemType Directory -Path $dest -Force | Out-Null
    $env:CGO_ENABLED = '0'
    $env:GOAMD64 = 'v1'
    $env:GOARM64 = 'v8.0'
    foreach ($target in 'linux-amd64', 'linux-arm64', 'windows-amd64') {
        $os, $arch = $target.Split('-')
        $env:GOOS = $os
        $env:GOARCH = $arch
        $file = "observer-check-$target"
        if ($os -eq 'windows') { $file += '.exe' }
        $path = Join-Path $dest $file
        Write-Host "Building $file"
        go build -trimpath -buildvcs=false -mod=readonly -tags=ts_omit_logtail -ldflags '-s -w' -o $path .
        if ($LASTEXITCODE) { throw "Go build failed for $target" }
        $digest = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        [IO.File]::WriteAllText("$path.sha256", "$digest  $file`n", [Text.Encoding]::ASCII)
        $files += $path, "$path.sha256"
    }
    $readme = Join-Path $dest 'SCHEME-A-FIELD-TEST.md'
    Copy-Item -LiteralPath $guide -Destination $readme
    $files += $readme
    $httpsGuide = Join-Path $dest 'SCHEME-C-FIELD-TEST.md'
    Copy-Item -LiteralPath (Join-Path $repo 'docs/SCHEME-C-FIELD-TEST.md') -Destination $httpsGuide
    $files += $httpsGuide
    $launcher = Join-Path $dest 'start-field-auto.ps1'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'start-field-auto.ps1') -Destination $launcher
    $files += $launcher
    $zip = Join-Path $repo 'build/observer-field-kit.zip'
    Compress-Archive -LiteralPath $files -DestinationPath $zip -Force
    Get-FileHash -LiteralPath $zip -Algorithm SHA256
} finally {
    Pop-Location
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
}
