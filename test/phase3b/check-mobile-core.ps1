#requires -Version 7.2
# D07 / T33 / T39 / T44 / T66 / T73 / T79 / T81. Run only against the fixed source tree produced
# by scripts/build-embedded -flclash. Only -RunOnDevice accesses a phone.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,59}$')][string]$Stage,
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,59}$')][string]$Output,
    [string]$GoTool = 'go.exe',
    [switch]$Race,
    [switch]$AndroidArm64,
    [switch]$RunOnDevice,
    [switch]$HoldAcrossReload,
    [switch]$Delivery,
    [switch]$DirectToken,
    [switch]$Subscription,
    [string]$AdbTool = 'adb.exe'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (!$IsWindows) { throw 'This control requires a Windows workstation' }
if ($RunOnDevice -and !$AndroidArm64) { throw 'Select -AndroidArm64 for the USB check' }
if ($Delivery -and $HoldAcrossReload) { throw 'Delivery and active profile reload are separate controls' }
if ($DirectToken -and !$Delivery) { throw 'Select -Delivery to run the synthetic direct token test' }
if ($Subscription -and ($Delivery -or $HoldAcrossReload -or $AndroidArm64 -or $RunOnDevice)) {
    throw 'The subscription control uses the staged desktop core. Run it separately from the Android core, delivery adapter and in-flight tests.'
}
if ($RunOnDevice) {
    $adb = (Get-Command -CommandType Application -Name $AdbTool -ErrorAction Stop | Select-Object -First 1).Source
    if ([IO.Path]::GetFileName($adb) -ine 'adb.exe') { throw 'Expected Android platform-tools adb.exe' }
}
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
$target = if ($AndroidArm64) { 'android' } else { 'windows' }
$virtual = Join-Path $core "observer_mobile_lab_${target}_test.go"
$hostSources = @(Join-Path $PSScriptRoot 'testdata\android_app_windows_test.go')
if ($AndroidArm64 -or $Delivery -or $Subscription) { $hostSources += Join-Path $PSScriptRoot 'testdata\usb_reload_windows_test.go' }
$coreSource = Join-Path $PSScriptRoot 'testdata\staged_profile_windows_test.go'
$corePackage = '.'
$coreTags = '-tags=integration,with_gvisor,ts_omit_logtail,androidapp'
$hostTags = '-tags=integration,ts_omit_logtail,androidapp'
if ($Delivery) {
    $virtual = Join-Path $core 'Clash.Meta\adapter\outbound\observer_delivery_lab_test.go'
    $coreSource = Join-Path $PSScriptRoot 'testdata\delivery_core_test.go'
    $corePackage = 'github.com/metacubex/mihomo/adapter/outbound'
    $coreTags += ',observer_delivery'
}
if ($Delivery -or $Subscription) {
    $hostSources += Join-Path $PSScriptRoot 'testdata\delivery_windows_test.go'
    $hostTags += ',observer_delivery'
}
if ($Subscription) {
    $subVirtual = Join-Path $core 'observer_subscription_windows_test.go'
    if (Test-Path -LiteralPath $subVirtual) { throw 'Subscription overlay would replace a file' }
    $hostSources += Join-Path $PSScriptRoot 'testdata\subscription_windows_test.go'
    $coreTags += ',observer_subscription'
    $hostTags += ',observer_subscription'
}
if ((Test-Path -LiteralPath $outDir) -or (Test-Path -LiteralPath $virtual)) { throw 'Output or virtual file already exists' }
$overlay = Join-Path $outDir 'overlay.json'
$hostExe = Join-Path $outDir 'mobile-app-t81.test.exe'
$coreName = if ($AndroidArm64) { 'mobile-core-arm64.test' } else { 'mobile-core-3b.test.exe' }
$coreExe = Join-Path $outDir $coreName
$prior = $env:OBSERVER_TEST_STAGED_SHA256
$priorAdb = $env:OBSERVER_TEST_ADB_TOOL
$work = $env:GOWORK
$proxy = $env:GOPROXY
try {
    $env:GOWORK = 'off'
    $env:GOPROXY = 'off'
    New-Item -ItemType Directory -Path $outDir -ErrorAction Stop | Out-Null
    $map = @{}
    $map[$virtual] = $coreSource
    if ($Subscription) {
        $map[$subVirtual] = Join-Path $PSScriptRoot 'testdata\subscription_core_windows_test.go'
    }
    @{Replace=$map} | ConvertTo-Json -Compress -Depth 3 | Set-Content -LiteralPath $overlay -Encoding utf8NoBOM
    $shared = @('test', '-c', '-mod=readonly', '-buildvcs=false', '-trimpath')
    $hostOptions = $shared
    if ($Race) { $hostOptions += '-race' }
    $prevOS, $prevArch, $prevCGO = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
    try {
        if ($AndroidArm64) {
            $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = 'android', 'arm64', '0'
        } else {
            $shared = $hostOptions
        }
        & $go "-C=$core" @shared $coreTags "-overlay=$overlay" -o $coreExe $corePackage
        if ($LASTEXITCODE) { throw 'Patched core build failed' }
    } finally {
        $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $prevOS, $prevArch, $prevCGO
    }
    if ($Delivery -or $Subscription) {
        # A named-files test is outside the module's internal/server boundary.
        # Materialize this test-only module at the same depth so its ../..
        # replacement stays identical. Offline graph pruning adds indirect
        # test dependencies to this copy only. Require unchanged checksums.
        Copy-Item -LiteralPath (@("$hostModule\go.mod","$hostModule\go.sum") + $hostSources) -Destination $outDir
        & $go "-C=$outDir" list -test -mod=mod $hostTags . | Out-Null
        if ($LASTEXITCODE -or (Get-FileHash "$outDir\go.sum").Hash -ne (Get-FileHash "$hostModule\go.sum").Hash) {
            throw 'Mobile fixture dependency checksums changed'
        }
        $hostModule = $outDir
        $hostSources = @('.')
    }
    & $go "-C=$hostModule" @hostOptions $hostTags -o $hostExe @hostSources
    if ($LASTEXITCODE) { throw 'Test control build failed' }
    $env:OBSERVER_TEST_STAGED_SHA256 = (Get-FileHash -LiteralPath $coreExe -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Subscription) {
        $reload = @(& $hostExe '-test.v' '-test.timeout=120s' '-test.run=^TestSubscriptionEphemeral$')
        $code = $LASTEXITCODE
        $reload | Write-Output
        if ($code -ne 0 -or @($reload -cmatch '^--- PASS: TestSubscriptionEphemeral ').Count -ne 1 -or
            $reload -cnotcontains 'EPHEMERAL requests=5 nodes=2' -or
            $reload -cnotcontains 'EPHEMERAL early_logout=0 final_logout=1') {
            throw 'Ephemeral outbound did not survive refresh or retire at shutdown'
        }
        $result = @(& $hostExe '-test.v' '-test.timeout=270s' '-test.run=^TestSubscription(Guard|Desktop)$')
        $code = $LASTEXITCODE
        $result | Write-Output
        if ($code -ne 0 -or @($result -cmatch '^--- PASS: TestSubscriptionGuard ').Count -ne 1 -or
            @($result -cmatch '^--- PASS: TestSubscriptionDesktop ').Count -ne 1 -or
            @($result -cmatch '^FETCH stage=').Count -ne 4 -or @($result -cmatch '^ECHO stage=').Count -ne 8 -or
            $result -cnotcontains 'RESTRICTED quiet_seconds=35 changed_port=26483 requests=0' -or
            $result -cnotcontains 'DISABLED quiet_seconds=35 both_inbounds=true stored=0' -or
            $result -cnotcontains 'REMOVED unreachable=26482 retained=26481 same_identity=true grant=revoked') {
            throw 'Incomplete subscription or non-official control check'
        }
        return
    }
    $cases = @('TestMobileFixtureSelfCheck','TestMobileStagedCore','TestMobileStagedLimits','TestMobileStagedReload')
    if ($Delivery) {
        $guard = @(& $hostExe '-test.v' '-test.timeout=30s' '-test.run=^TestMobileDeliveryGuards$')
        $guardCode = $LASTEXITCODE
        $guard | Write-Output
        if ($guardCode -ne 0 -or @($guard -cmatch '^--- PASS: TestMobileDeliveryGuards ').Count -ne 1) {
            throw 'Delivery replay integrity checks failed'
        }
    }
    if ($HoldAcrossReload) {
        $gate = @(& $hostExe '-test.v' '-test.timeout=20s' '-test.run=^TestMobileActiveReloadGuards$')
        $gateCode = $LASTEXITCODE
        $gate | Write-Output
        if ($gateCode -ne 0 -or @($gate -cmatch '^--- PASS: TestMobileActiveReloadGuards ').Count -ne 1 -or
            @($gate -cmatch '^\s*--- PASS: TestMobileActiveReloadGuards/').Count -ne 3) {
            throw 'In-flight response checks failed'
        }
    }
    if ($AndroidArm64) {
        $env:OBSERVER_TEST_ADB_TOOL = $null
        $guards = @(& $hostExe '-test.v' '-test.timeout=30s' '-test.run=^TestMobileUSBGuards$')
        $guardCode = $LASTEXITCODE
        $guards | Write-Output
        if ($guardCode -ne 0 -or @($guards -cmatch '^--- PASS: TestMobileUSBGuards ').Count -ne 1) {
            throw 'USB identity or cleanup checks failed'
        }
        if (!$RunOnDevice) {
            Write-Output 'ARM64 build and simulated USB checks only. No device accessed.'
            return
        }
        $env:OBSERVER_TEST_ADB_TOOL = $adb
        $cases = @('TestMobileAndroidReload')
    }
    if ($HoldAcrossReload) {
        $cases = if ($RunOnDevice) { 'TestMobileAndroidActiveReload' } else { 'TestMobileStagedActiveReload' }
    }
    if ($Delivery) {
        $platform = if ($RunOnDevice) { 'Android' } else { 'Staged' }
        if ($DirectToken) {
            $cases = @("TestMobile${platform}DirectDelivery")
            $expectedDelivery = 'DELIVERY claims=0 checks=0 precommit_503=2 postcommit_503=1 replayed=3 acknowledged=6 isolated=4 focus=1 revoked=1 status=401 quiet_s=34'
        } else {
            $cases = @("TestMobile${platform}Delivery")
            $expectedDelivery = 'DELIVERY claims=1 precommit_503=2 postcommit_503=1 replayed=3 acknowledged=6 isolated=4 focus=1 revoked=1'
        }
    }
    foreach ($case in $cases) {
        $label = if ($case -eq 'TestMobileFixtureSelfCheck') { 'FIXTURE' } else { 'STAGED' }
        $timeout = if ($Delivery) { '-test.timeout=360s' } elseif ($RunOnDevice) { '-test.timeout=240s' } else { '-test.timeout=120s' }
        $result = @(& $hostExe '-test.v' $timeout ("-test.run=^" + $case + '$'))
        $code = $LASTEXITCODE
        $result | Write-Output
        if ($Delivery) {
            if ($RunOnDevice -and (
                $result -cnotcontains 'USB android_arm64=true digest_verified=true reverse_count=2' -or
                $result -cnotcontains 'USB core_removed=true directory_removed=true reverse_count=0')) {
                throw 'Delivery USB identity or cleanup check failed'
            }
            $stages = @($result -cmatch '^DELIVERY stage=')
            $ordered = @('joined','verified','replayed','resumed','isolated')
            $rotation = @($result -cmatch '^DELIVERY rotation=')
            if ($DirectToken) {
                $ordered += 'alternate-queued','drained','alternate-drained','alternate-revoked','revoked'
                if ($rotation.Count -ne 1 -or $rotation[0] -cne 'DELIVERY rotation=A-B-A-B isolated_queues=2 cross_tokens_blocked=2 inactive_requests=0 secondary_attempts=4 secondary_stored=2 secondary_401=1 quiet_s=34') {
                    throw 'Missing independent delivery and revocation receipts for the second target'
                }
            } else {
                $ordered += 'drained','revoked'
                if ($rotation.Count) { throw 'Unexpected target rotation in the invitation control' }
            }
            if ($code -ne 0 -or @($result -cmatch "^--- PASS: $case ").Count -ne 1 -or
                ($stages -join ',') -cne (($ordered | ForEach-Object { "DELIVERY stage=$_" }) -join ',') -or
                @($result -cmatch '^DELIVERY samples=4 intervals=2 breaks=1 probes=1 tx=[1-9][0-9]* rx=[1-9][0-9]*$').Count -ne 1 -or
                @($result -cmatch '^DELIVERY samples=6 intervals=2 breaks=3 probes=1 tx=[1-9][0-9]* rx=[1-9][0-9]*$').Count -ne 1 -or
                $result -cnotcontains $expectedDelivery) {
                throw 'Delivery check did not confirm every required stage'
            }
            continue
        }
        if ($case -in @('TestMobileStagedReload','TestMobileAndroidReload','TestMobileStagedActiveReload','TestMobileAndroidActiveReload')) {
            if ($RunOnDevice -and (
                $result -cnotcontains 'USB android_arm64=true digest_verified=true reverse_count=4' -or
                $result -cnotcontains 'USB core_removed=true directory_removed=true reverse_count=0')) {
                throw 'Android device or cleanup confirmation missing'
            }
            if ($code -ne 0 -or @($result -cmatch "^--- PASS: $case ").Count -ne 1 -or
                $result -cnotcontains 'RELOAD verified=8 one_remote_peer=true shutdown=confirmed' -or
                @($result -cmatch '^RELOAD exchange=').Count -ne 8 -or
                @($result -cmatch '^RELOAD round=').Count -ne 8) {
                throw "$case did not finish successfully"
            }
            $handoffs = @($result -cmatch '^HANDOFF ')
            if ($HoldAcrossReload) {
                if ($handoffs.Count -ne 3) { throw 'Expected three active connections across reloads' }
                foreach ($step in 1..3) {
                    $number = 2 * $step
                    if ($handoffs[$step - 1] -cne "HANDOFF exchange=$number applied=$step pending_at_commit=true echo_verified=true") {
                        throw 'Missing ordered in-flight response across reload'
                    }
                }
            } elseif ($handoffs.Count -ne 0) {
                throw 'Unexpected in-flight reload in the sequential control'
            }
            foreach ($round in 0..3) {
                foreach ($rule in 0..1) {
                    $receipt = @($result -cmatch "^RELOAD round=$round rule=$rule dial_us=[1-9][0-9]*$")
                    $seq = $round * 2 + $rule + 1
                    $listen = 26481 + $rule
                    $echo = @($result -cmatch "^RELOAD exchange=$seq listen=$listen echo_bytes=4096 elapsed_ms=[0-9]+$")
                    if ($echo.Count -ne 1 -or $receipt.Count -ne 1 -or [long]($receipt[0].Split('=')[-1]) -ge 12000000) {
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
    $env:OBSERVER_TEST_ADB_TOOL = $priorAdb
    $env:GOWORK = $work
    $env:GOPROXY = $proxy
}
