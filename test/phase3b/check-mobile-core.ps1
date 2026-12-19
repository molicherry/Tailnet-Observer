#requires -Version 7.2
# D07 / T33 / T44 / T81. Run only against the fixed source tree produced
# by scripts/build-embedded -flclash. No phone access or VPN changes.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,59}$')][string]$Stage,
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,59}$')][string]$Output,
    [string]$GoTool = 'go.exe',
    [switch]$Race
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (!$IsWindows) { throw 'This control requires a Windows workstation' }
$go = (Get-Command -CommandType Application -Name $GoTool -ErrorAction Stop | Select-Object -First 1).Source
$repo = (Resolve-Path -LiteralPath "$PSScriptRoot\..\..").Path
$build = Join-Path $repo 'build'
$stagePath = Join-Path $build $Stage
$core = Join-Path $stagePath 'flclash\core'
$outDir = Join-Path $build $Output
$hostModule = Join-Path $repo 'integrations\tsnetserver'
foreach ($path in @($build, $stagePath, "$stagePath\flclash", $core, "$core\Clash.Meta", "$stagePath\metacubex-tailscale")) {
    $item = Get-Item -LiteralPath $path -Force
    if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Expected an unlinked prepared source directory'
    }
}
$virtual = Join-Path $core 'observer_mobile_lab_windows_test.go'
if ((Test-Path -LiteralPath $outDir) -or (Test-Path -LiteralPath $virtual)) { throw 'Output or virtual file already exists' }
$hostSource = Join-Path $PSScriptRoot 'testdata\android_app_windows_test.go'
$coreSource = Join-Path $PSScriptRoot 'testdata\staged_profile_windows_test.go'
$overlay = Join-Path $outDir 'overlay.json'
$hostExe = Join-Path $outDir 'mobile-app-t81.test.exe'
$coreExe = Join-Path $outDir 'mobile-core-3b.test.exe'
$prior = $env:OBSERVER_TEST_STAGED_SHA256
$work = $env:GOWORK
$proxy = $env:GOPROXY
try {
    $env:GOWORK = 'off'
    $env:GOPROXY = 'off'
    New-Item -ItemType Directory -Path $outDir -ErrorAction Stop | Out-Null
    $map = @{}
    $map[$virtual] = $coreSource
    @{Replace=$map} | ConvertTo-Json -Compress -Depth 3 | Set-Content -LiteralPath $overlay -Encoding utf8NoBOM
    $shared = @('test', '-c', '-mod=readonly', '-buildvcs=false', '-trimpath')
    if ($Race) { $shared += '-race' }
    & $go "-C=$core" @shared '-tags=integration,with_gvisor,ts_omit_logtail,androidapp' "-overlay=$overlay" -o $coreExe .
    if ($LASTEXITCODE) { throw 'Patched core build failed' }
    & $go "-C=$hostModule" @shared '-tags=integration,ts_omit_logtail,androidapp' -o $hostExe $hostSource
    if ($LASTEXITCODE) { throw 'Test control build failed' }
    $env:OBSERVER_TEST_STAGED_SHA256 = (Get-FileHash -LiteralPath $coreExe -Algorithm SHA256).Hash.ToLowerInvariant()
    foreach ($case in @('TestMobileFixtureSelfCheck','TestMobileStagedCore','TestMobileStagedLimits','TestMobileStagedReload')) {
        $label = if ($case -eq 'TestMobileFixtureSelfCheck') { 'FIXTURE' } else { 'STAGED' }
        $result = @(& $hostExe '-test.v' '-test.timeout=120s' ("-test.run=^" + $case + '$'))
        $code = $LASTEXITCODE
        $result | Write-Output
        if ($case -eq 'TestMobileStagedReload') {
            if ($code -ne 0 -or @($result -cmatch "^--- PASS: $case ").Count -ne 1 -or
                $result -cnotcontains 'RELOAD verified=8 one_remote_peer=true shutdown=confirmed' -or
                @($result -cmatch '^RELOAD exchange=').Count -ne 8 -or
                @($result -cmatch '^RELOAD round=').Count -ne 8) {
                throw "$case did not finish successfully"
            }
            foreach ($round in 0..3) {
                foreach ($rule in 0..1) {
                    $receipt = @($result -cmatch "^RELOAD round=$round rule=$rule dial_us=[0-9]+$")
                    if ($receipt.Count -ne 1 -or [long]($receipt[0].Split('=')[-1]) -ge 12000000) {
                        throw 'Missing or late reload dial'
                    }
                }
            }
            continue
        }
        if ($code -ne 0 -or @($result -cmatch "^--- PASS: $case ").Count -ne 1 -or
            $result -cnotcontains "$label verified=4 one_remote_peer=true" -or
            @($result -cmatch "^$label exchange=").Count -ne 4) {
            throw "$case did not finish successfully"
        }
        if ($case -eq 'TestMobileStagedLimits' -and (
            $result -cnotcontains 'STAGED limit=2 overflow_reached_target=false idle_released=2 control_port_ok=true reused=true' -or
            @($result -cmatch '^LIMIT held=2 overflow_closed_ms=[0-9]+ initial_target_requests=6$').Count -ne 1 -or
            @($result -cmatch '^LIMIT idle_close_ms=1[2-7][0-9]{3} remote_closed=true$').Count -ne 2)) {
            throw 'Missing connection limit or idle release evidence'
        }
    }
} finally {
    $env:OBSERVER_TEST_STAGED_SHA256 = $prior
    $env:GOWORK = $work
    $env:GOPROXY = $proxy
}
