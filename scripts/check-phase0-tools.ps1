# Local inventory only. Never start build tools, query devices or inspect signing keys.
[CmdletBinding()]
param(
    [string]$FlClashDir = "$PSScriptRoot/../upstream/flclash/src",
    [string]$MetaTailscaleDir = "$PSScriptRoot/../upstream/metacubex-tailscale/src",
    [string]$ArtifactDir = "$PSScriptRoot/../dist",
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [string]$AndroidNdk = $env:ANDROID_NDK_HOME,
    [string]$FlutterRoot = $env:FLUTTER_ROOT,
    [string]$JavaHome = $env:JAVA_HOME,
    [string]$GoRoot = $env:GOROOT,
    [string]$GoBin = $env:GOBIN
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$windowsHost = [Environment]::OSVersion.Platform -eq 'Win32NT'
$exe = if ($windowsHost) { '.exe' } else { '' }

function Write-InventoryItem([string]$Label, [bool]$Found) {
    $state = if ($Found) { 'FOUND' } else { 'MISSING' }
    '[{0}] {1}' -f $state, $Label
}

function Test-LocalFiles([string]$Root, [string[]]$Names) {
    if (-not $Root) { return $false }
    foreach ($name in $Names) {
        if (-not (Test-Path -LiteralPath "$Root/$name" -PathType Leaf)) { return $false }
    }
    return $true
}

function Test-ToolEntry([string]$Name, [string]$Directory) {
    if ($Directory) { return Test-LocalFiles $Directory "$Name$exe" }
    return [bool](Get-Command -Name $Name -CommandType Application -ErrorAction SilentlyContinue)
}

function Get-SdkVersions([string]$Group, [string]$Marker) {
    if ($AndroidSdk -and (Test-Path -LiteralPath "$AndroidSdk/$Group" -PathType Container)) {
        Get-ChildItem -LiteralPath "$AndroidSdk/$Group" -Directory | Where-Object {
            $_.Name -match '^(android-)?[0-9][\w.-]*$' -and (Test-LocalFiles $_.FullName $Marker)
        } | Select-Object -ExpandProperty Name
    }
}

'[HOST] {0} / {1}' -f [Environment]::OSVersion, [Runtime.InteropServices.RuntimeInformation]::OSArchitecture
'--- Shared tools ---'
if (-not $GoRoot) {
    $go = Get-Command go -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($go) { $GoRoot = Split-Path -Parent (Split-Path -Parent $go.Source) }
    elseif (Test-LocalFiles "$repo/build/tools/go127/go" "bin/go$exe") {
        $GoRoot = "$repo/build/tools/go127/go"
        '[LOCAL ONLY] build/tools/go127/go is outside PATH'
    }
    elseif (Test-LocalFiles "$repo/build/tools/go" "bin/go$exe") {
        $GoRoot = "$repo/build/tools/go"
        '[LOCAL ONLY] build/tools/go is outside PATH'
    }
}
$hasGo = Test-LocalFiles $GoRoot "bin/go$exe"
Write-InventoryItem 'Go executable' $hasGo
if ($hasGo -and (Test-LocalFiles $GoRoot 'VERSION')) {
    $versionLine = Get-Content -LiteralPath "$GoRoot/VERSION" -TotalCount 1
    if ($versionLine -match '^go(\d+\.\d+(?:\.\d+)?)$') {
        $goVersion = [version]$Matches[1]
        "[VERSION] Go $goVersion (root module >= 1.26.1, FlClash core >= 1.27)"
        if ($goVersion -lt [version]'1.27') { '[GAP] Selected Go is too old for FlClash core' }
    } else { '[REVIEW] Check Go version manually' }
} elseif ($hasGo) { '[REVIEW] Go VERSION unavailable; check toolchain version manually' }

'--- G03 Android tools ---'
if (-not $AndroidSdk) { $AndroidSdk = $env:ANDROID_SDK_ROOT }
if (-not $AndroidSdk -and $windowsHost) { $AndroidSdk = "$env:LOCALAPPDATA/Android/Sdk" }
if (-not $AndroidNdk) { $AndroidNdk = $env:ANDROID_NDK_ROOT }
if (-not $AndroidNdk -and $AndroidSdk) { $AndroidNdk = "$AndroidSdk/ndk/28.2.13676358" }
$flutter = if ($windowsHost) { 'bin/flutter.bat' } else { 'bin/flutter' }
$hasFlutter = if ($FlutterRoot) { Test-LocalFiles $FlutterRoot $flutter } else { Test-ToolEntry 'flutter' }
Write-InventoryItem 'Flutter' $hasFlutter
$platforms = Get-SdkVersions 'platforms' 'android.jar'
$buildTools = Get-SdkVersions 'build-tools' "aapt2$exe"
Write-InventoryItem "Android SDK platforms (android.jar) $platforms" ([bool]$platforms)
Write-InventoryItem "Android SDK build-tools (aapt2) $buildTools" ([bool]$buildTools)
$ndkOK = (Test-LocalFiles $AndroidNdk 'source.properties') -and
    (Select-String -LiteralPath "$AndroidNdk/source.properties" -Pattern '^Pkg\.Revision\s*=\s*28\.2\.13676358\s*$' -Quiet) -and
    (Test-Path -LiteralPath "$AndroidNdk/toolchains/llvm/prebuilt" -PathType Container)
Write-InventoryItem 'Android NDK r28c (28.2.13676358) + LLVM directory' $ndkOK
$jdkBin = if ($JavaHome) { "$JavaHome/bin" }
foreach ($name in 'java', 'javac') { Write-InventoryItem $name (Test-ToolEntry $name $jdkBin) }
$goPath = if ($env:GOPATH) { $env:GOPATH.Split([IO.Path]::PathSeparator)[0] } else { "$HOME/go" }
foreach ($name in 'gomobile', 'gobind') {
    $found = (Test-ToolEntry $name $GoBin) -or (-not $GoBin -and (Test-LocalFiles "$goPath/bin" "$name$exe"))
    Write-InventoryItem $name $found
}

'--- G03 source markers ---'
Write-InventoryItem 'FlClash project' (Test-LocalFiles $FlClashDir 'pubspec.yaml','core/go.mod','android/app/build.gradle.kts')
$wrapper = if ($windowsHost) { 'gradlew.bat' } else { 'gradlew' }
Write-InventoryItem 'Gradle wrapper' (Test-LocalFiles "$FlClashDir/android" $wrapper,'gradle/wrapper/gradle-wrapper.jar','gradle/wrapper/gradle-wrapper.properties')
$clash = "$FlClashDir/core/Clash.Meta"
Write-InventoryItem 'Clash.Meta submodule' (Test-LocalFiles $clash 'go.mod','adapter/outbound/tailscale.go')
Write-InventoryItem 'Mihomo 0001 + 0002 markers' (Test-LocalFiles $clash 'adapter/outbound/tailscale_observer.go','adapter/outbound/tailscale_inbound.go')
Write-InventoryItem 'MetaCubeX Tailscale G01 marker' (Test-LocalFiles $MetaTailscaleDir 'go.mod','wgengine/magicsock/observer.go')

'--- G04 Windows Full project ---'
Write-InventoryItem 'Wails desktop project marker' (Test-LocalFiles "$repo/desktop" 'wails.json')
Write-InventoryItem 'Windows service host prototype' (Test-LocalFiles "$repo/internal/windowsfull" 'host_windows.go','report.go')
$entry = "$repo/cmd/observer-agent-full/main.go"
if (-not (Test-Path -LiteralPath $entry -PathType Leaf)) { '[MISSING] Agent Full entry' }
elseif (Select-String -LiteralPath $entry -Pattern 'Phase 0 scaffold|not implemented yet' -Quiet) { '[SCAFFOLD] Agent Full entry' }
else { '[REVIEW] Agent Full entry found; verify service, TUN and GUI integration' }

'--- Build artifacts (filenames only) ---'
$files = if (Test-Path -LiteralPath $ArtifactDir -PathType Container) {
    Get-ChildItem -LiteralPath $ArtifactDir -File -Name
}
Write-InventoryItem 'G03 core.aar' (('core.aar' -in $files) -or (Test-LocalFiles $FlClashDir 'core/core.aar'))
Write-InventoryItem 'G03 arm64 APK' ([bool]($files -match '^FlClash-Observer(-v[^/]+)?-arm64(-v8a)?\.apk$'))
Write-InventoryItem 'G04 x64 installer' ([bool]($files -match '^Observer-Setup(-v[^/]+)?-x64\.(exe|msi)$'))
foreach ($name in 'observer-agent-full.exe','wintun.dll','SHA256SUMS','RELEASE_MANIFEST.txt','RELEASE_MANIFEST.txt.sig') {
    Write-InventoryItem $name ($name -in $files)
}
'[NOT RUN] Signature verification, builds and device acceptance (G03 AT09/10/33/35, G04 AT11)'
'Next: test/phase0/LOCAL-CHECK.md'
