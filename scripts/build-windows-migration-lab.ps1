#Requires -Version 7.3
# Private test executable only. No service installer, trust key or live handoff.
[CmdletBinding()]
param(
    [ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,60}$')]
    [string] $Name = 'windows-migration-lab',
    [switch] $IncludeInventory
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$build = Join-Path $root 'build'
$dest = Join-Path $build $Name
$archive = "$dest.zip"
if (-not $IsWindows -or [Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') {
    throw 'Build and validate the isolated lab on Windows x64.'
}
if ((Test-Path -LiteralPath $dest) -or (Test-Path -LiteralPath $archive)) {
    throw 'Use a new directory name.'
}
if (-not (Test-Path -LiteralPath $build)) {
    New-Item -ItemType Directory -Path $build | Out-Null
}
if ((Get-Item -LiteralPath $build).Attributes -band [IO.FileAttributes]::ReparsePoint) {
    throw 'Use a regular build directory.'
}
$backup = @{}
foreach ($key in 'GOOS','GOARCH','GOAMD64','CGO_ENABLED','GOWORK','GOFLAGS','GOTOOLCHAIN','GOEXPERIMENT') {
    $backup[$key] = [Environment]::GetEnvironmentVariable($key)
}
Push-Location -LiteralPath $root
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:GOAMD64 = 'v1'
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:GOTOOLCHAIN = 'local'
    $env:GOEXPERIMENT = ''
    if ((go env GOVERSION) -ne 'go1.26.12') { throw 'Use the root Go 1.26.12 toolchain.' }
    New-Item -ItemType Directory -Path $dest | Out-Null
    $exe = Join-Path $dest 'observer-migration-lab.exe'
    go test -c -mod=readonly -buildvcs=false -trimpath '-tags=integration,migrationlab' -o $exe ./cmd/observer-migrate
    if ($LASTEXITCODE -ne 0) { throw 'Windows lab build failed.' }

    # No native service writer or trial CLI may be reachable in this executable.
    $blocked = 'nativeWindows\)?\.change$|winGuard\)?\.Execute$|\.runWindowsTrial$'
    $symbols = go tool nm $exe | Select-String -Pattern "$blocked|\.TestWinHandoffInterruptedProcess$|\.TestWindowsMigrationInterrupt$"
    if ($LASTEXITCODE -ne 0 -or $symbols.Count -ne 2 -or ($symbols.Line -match 'nativeWindows|winGuard|runWindowsTrial')) {
        throw 'Unexpected service code or missing interruption checks in the lab.'
    }
    $tests = & $exe '-test.list=^TestWin'
    if ($LASTEXITCODE -ne 0) { throw 'Could not list isolated tests.' }
    $requiredTests = @(
        'TestWindowsMigrationInterrupt','TestWindowsMigrationFailureBoundaries','TestWinHandoffInterruptedProcess',
        'TestWinHandoffLifecycle','TestWinHandoffRescue','TestWinHandoffRechecksStateAfterStop',
        'TestWinRecoveryVault','TestWinGuardContention','TestWinObservation','TestWinSharedStateAccess',
        'TestWinPreserveLifecycle','TestWinPreserveInvalidWrites','TestWinPreserveIdentityDrift',
        'TestWinPreserveRefusesBeforeStop','TestWinPreserveClosedBeforeSwitch','TestWinPreserveAutoStartDuringRestore',
        'TestWinStockDirectoryACL','TestWinStockDirectoryOnDisk','TestWinRecoveryProgress',
        'TestWinRecoveryFollow','TestWinOriginalReadiness'
    )
    foreach ($required in $requiredTests) {
        if ($required -notin $tests) { throw "Missing required test $required" }
    }
    & $exe '-test.run=^TestWin' '-test.count=1' '-test.timeout=180s'
    if ($LASTEXITCODE -ne 0) { throw 'Windows lab failed. No archive produced.' }

    $payloads = @($exe)
    if ($IncludeInventory) {
        # Standard Windows builds expose only check-original. Do not perform
        # the optional host inspection while creating the lab archive.
        $inventory = Join-Path $dest 'observer-migrate.exe'
        go build -mod=readonly -buildvcs=false -trimpath -o $inventory ./cmd/observer-migrate
        if ($LASTEXITCODE -ne 0) { throw 'Read-only inventory build failed.' }
        $bad = @(go tool nm $inventory | Select-String -Pattern $blocked)
        if ($LASTEXITCODE -ne 0 -or $bad.Count) { throw 'Service control code in inventory build.' }
        $usage = & $inventory '--help'
        if ($LASTEXITCODE -ne 0 -or $usage -notmatch 'check-original .*read-only') { throw 'Unexpected inventory entry point.' }
        $payloads += $inventory
    }

    $goRoot = go env GOROOT
    if ($LASTEXITCODE -ne 0) { throw 'No Go license path.' }
    Copy-Item -LiteralPath (Join-Path $goRoot 'LICENSE') -Destination (Join-Path $dest 'Go-LICENSE.txt')
    foreach ($source in @{'WinIO'='github.com/tailscale/go-winio'; 'Sys'='golang.org/x/sys'}.GetEnumerator()) {
        $module = go list -mod=readonly -m -f '{{.Dir}}' $source.Value
        if ($LASTEXITCODE -ne 0 -or -not [IO.Path]::IsPathFullyQualified($module)) { throw 'Missing module notice.' }
        Copy-Item -LiteralPath (Join-Path $module 'LICENSE') -Destination (Join-Path $dest "$($source.Key)-LICENSE.txt")
    }
    $readme = @(
        'Private unsigned Windows x64 migration lab. No administrator rights or network required.'
        'Verify the archive and executable SHA-256 values received from the builder first.'
        'Run in a fresh empty directory using a standard user account.'
        '.\observer-migration-lab.exe -test.run=^TestWin -test.count=1 -test.timeout=180s -test.v'
        'Expect PASS and exit 0. Only lab child processes are interrupted.'
        'The lab uses temporary encrypted fixtures and simulated services. No real installation or VPN changes.'
        'Covers separate sign-in and same-device handoff, including recovery across simulated boot changes.'
        'Check Windows 10/11 and Windows Server 2022/2025 x64 Desktop Experience separately.'
        'An isolated test does not establish driver, VPN or RDP readiness on any OS.'
    )
    if ($IncludeInventory) {
        $readme += @(
            ''
            'Optional, separate inspection of this host. Run only with permission.'
            '.\observer-migrate.exe check-original'
            'Exit 3 is expected. Read the blockers. No migration is authorized by the inventory.'
            'Exit 1 means the inspection failed. Exit 2 means the command is unsupported.'
        )
    }
    Set-Content -LiteralPath (Join-Path $dest 'README.txt') -Value $readme -Encoding utf8NoBOM
    $sums = Get-ChildItem -LiteralPath $dest -File | Sort-Object Name | ForEach-Object {
        "{0}  {1}" -f (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant(), $_.Name
    }
    Set-Content -LiteralPath (Join-Path $dest 'SHA256SUMS') -Value $sums -Encoding utf8NoBOM
    $files = @($payloads) + @('SHA256SUMS','README.txt','Go-LICENSE.txt','WinIO-LICENSE.txt','Sys-LICENSE.txt' | ForEach-Object { Join-Path $dest $_ })
    if ((Get-ChildItem -LiteralPath $dest -Force).Count -ne $files.Count) { throw 'Unexpected files in the lab.' }
    Compress-Archive -LiteralPath $files -DestinationPath $archive
    Get-FileHash -LiteralPath (@($archive) + $payloads) -Algorithm SHA256
} finally {
    Pop-Location
    foreach ($key in $backup.Keys) {
        # Preserve the distinction between absent and explicitly empty values.
        Set-Item -LiteralPath "Env:$key" -Value $backup[$key]
    }
}
