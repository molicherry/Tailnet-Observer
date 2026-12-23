#Requires -Version 7.3
# Private Linux Server and Lite kit with systemd Full on amd64. Never enrolls or installs.
[CmdletBinding()]
param(
    [ValidateSet('amd64', 'arm64')][string]$LinuxArch = 'amd64'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$stage = if ($LinuxArch -eq 'arm64') { 'private-runtime-arm64' } else { 'private-runtime' }
$dest = Join-Path $repo "build/$stage"
$archive = Join-Path $repo 'build/observer-private-runtime.zip'
$full = 'observer-full-linux-amd64.zip'
$fullSources = @('deploy/systemd/install-local-full.sh','deploy/systemd/observer-full-install.socket','deploy/systemd/observer-full-install@.service')
$sources = @(
    'deploy/systemd/observer-server.service',
    'deploy/systemd/observer-agent-lite.service',
    'deploy/systemd/install-server.sh',
    'scripts/start-lite-auto.ps1',
    'scripts/register-lite-task.ps1',
    'docs/SYSTEMD.md',
    'docs/SERVER-MODES.md',
    'docs/PRIVATE-RUNTIME.md',
    'docs/TUNNEL.md'
)
$payload = @('observer-server', 'observer-lite.exe') + @($sources | ForEach-Object { Split-Path -Leaf $_ })
$fullPayload = @($full) + @($fullSources | ForEach-Object { Split-Path -Leaf $_ })
if ($LinuxArch -eq 'amd64') {
    $sources += $fullSources
    $payload += $fullPayload
}
foreach ($source in $sources) {
    if (-not (Test-Path -LiteralPath (Join-Path $repo $source) -PathType Leaf)) { throw "Missing source: $source" }
}
foreach ($target in @((Join-Path $repo 'build'), $dest, $archive)) {
    if ((Test-Path -LiteralPath $target) -and ((Get-Item -Force -LiteralPath $target).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Use a local build directory without links'
    }
}
New-Item -ItemType Directory -Path $dest -Force | Out-Null
foreach ($entry in Get-ChildItem -Force -LiteralPath $dest) {
    if ($entry.PSIsContainer -or ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
        $entry.Name -cnotin ($payload + 'SHA256SUMS')) {
        throw "Unexpected file in build/$stage. Keep deployment state outside the build tree."
    }
}

Push-Location -LiteralPath (Join-Path $repo 'web')
try {
    $npmCommand = if ($IsWindows) { 'npm.cmd' } else { 'npm' }
    & $npmCommand ci --ignore-scripts --no-audit --no-fund --prefer-offline --cache (Join-Path $repo 'build/npm-cache')
    if ($LASTEXITCODE -ne 0) { throw 'Cannot install the locked dashboard dependencies' }
    & $npmCommand test
    if ($LASTEXITCODE -ne 0) { throw 'Dashboard tests failed' }
    & $npmCommand run build
    if ($LASTEXITCODE -ne 0) { throw 'Dashboard build failed' }
} finally {
    Pop-Location
}

$saved = @{}
foreach ($name in 'GOOS','GOARCH','GOAMD64','GOARM64','CGO_ENABLED','GOWORK','GOTOOLCHAIN','GOFLAGS') {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}
Push-Location -LiteralPath (Join-Path $repo 'integrations/tsnetserver')
try {
    $env:GOTOOLCHAIN = 'local'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:CGO_ENABLED = '0'
    $env:GOAMD64 = 'v1'
    $env:GOARM64 = 'v8.0'
    $version = go env GOVERSION
    if ($LASTEXITCODE -ne 0 -or $version -ne 'go1.27.4') { throw 'Build this kit with Go 1.27.4' }
    if ($LinuxArch -eq 'amd64') {
        Push-Location -LiteralPath $repo
        try {
            $env:GOOS = go env GOHOSTOS
            $env:GOARCH = go env GOHOSTARCH
            go run -mod=readonly ./scripts/build-linux-full
            if ($LASTEXITCODE -ne 0) { throw 'Cannot build the pinned Full package' }
            go test -mod=readonly -count=1 -tags=integration ./scripts/build-linux-full
            if ($LASTEXITCODE -ne 0) { throw 'Full kit validation failed' }
            Copy-Item -LiteralPath (Join-Path $repo "build/$full") -Destination $dest
        } finally {
            Pop-Location
        }
    }
    foreach ($target in 'observer-server','observer-lite.exe') {
        $env:GOOS = if ($target -eq 'observer-server') { 'linux' } else { 'windows' }
        $env:GOARCH = if ($target -eq 'observer-server') { $LinuxArch.ToLowerInvariant() } else { 'amd64' }
        Write-Host "Building $target ($env:GOOS/$env:GOARCH)"
        $tags = if ($target -eq 'observer-server') { 'ts_omit_logtail,observer_web' } else { 'ts_omit_logtail' }
        go build -trimpath -buildvcs=false -mod=readonly "-tags=$tags" -ldflags '-s -w' -o (Join-Path $dest $target) .
        if ($LASTEXITCODE -ne 0) { throw "Build failed for $target" }
    }
    foreach ($source in $sources) {
        Copy-Item -LiteralPath (Join-Path $repo $source) -Destination $dest
    }
    $files = @($payload | ForEach-Object { Join-Path $dest $_ })
    $manifest = Join-Path $dest 'SHA256SUMS'
    $lines = foreach ($file in $files) {
        (Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash.ToLowerInvariant() + '  ' + (Split-Path -Leaf $file)
    }
    [IO.File]::WriteAllText($manifest, ($lines -join "`n") + "`n", [Text.Encoding]::ASCII)
    # Run the ZIP writer on the build host after the two cross-compiles.
    # It packages only the allowlist and preserves Linux executable permissions.
    $env:GOOS = go env GOHOSTOS
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine build host OS' }
    $env:GOARCH = go env GOHOSTARCH
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine build host architecture' }
    Push-Location -LiteralPath $repo
    try {
        go run -mod=readonly ./scripts/packruntime $LinuxArch
        if ($LASTEXITCODE -ne 0) { throw 'Cannot package private runtime' }
    } finally {
        Pop-Location
    }
    & (Join-Path $PSScriptRoot 'test-private-runtime.ps1') -LinuxArch $LinuxArch
    Get-FileHash -LiteralPath $archive -Algorithm SHA256
} finally {
    Pop-Location
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
}
