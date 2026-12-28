#requires -Version 7.2
# T29, T40, T55, T56. Standalone local Android Full preview, no Flutter,
# account, publishing configuration or production signing material.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Sdk,
    [Parameter(Mandatory)][string]$Jdk,
    [Parameter(Mandatory)][string]$Ndk,
    [Parameter(Mandatory)][ValidatePattern('^[A-Za-z0-9_-]{1,48}$')][string]$Out,
    [string]$PlatformJar,
    [ValidateRange(1,2100000000)][int]$VersionCode = 2,
    [switch]$LocalDevelopmentSigner,
    [switch]$ReviewUnsigned
)
if ($ReviewUnsigned -and $LocalDevelopmentSigner) { throw 'ReviewUnsigned cannot use a signing identity' }
. (Join-Path $PSScriptRoot 'dev-tools.ps1')
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
if (!$PlatformJar) { $PlatformJar = Join-Path $Sdk 'platforms/android-34/android.jar' }
$platform = (Get-Item -LiteralPath $PlatformJar).FullName
$platformSdk = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $platform))
$lambda = (Get-Item -LiteralPath (Join-Path $platformSdk 'build-tools/34.0.0/core-lambda-stubs.jar')).FullName
$tools = Get-AndroidTools (Resolve-Path -LiteralPath $Sdk).Path (Resolve-Path -LiteralPath $Jdk).Path (Resolve-Path -LiteralPath $Ndk).Path
if ($ReviewUnsigned) {
    $javac = & $tools.Javac -version 2>&1
    Assert-AndroidStep 'JDK version'
    if (($javac -join "`n") -cnotmatch '(?m)^javac 17(?:[. ]|$)') { throw 'Review requires JDK 17' }
}
$dir = New-AndroidDirectory $Out
$work = Join-Path $dir 'work'
$null = New-Item -ItemType Directory -Path $work
$src = Join-Path $PSScriptRoot 'full'
foreach ($sub in 'gen','classes','dex','assets') {
    $null = New-Item -ItemType Directory -Path (Join-Path $work $sub)
}
$vars = @{}
foreach ($name in 'GOOS','GOARCH','CC','CGO_ENABLED','GOTOOLCHAIN','GOWORK','GOFLAGS','GOEXPERIMENT') {
    $vars[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
Push-Location -LiteralPath $root
try {
    $env:GOTOOLCHAIN = 'local'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:GOEXPERIMENT = ''
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    if ((go env GOVERSION) -ne 'go1.27.5') { throw 'Use Go 1.27.5 for the Android Full core' }
    $revision = (Select-String -LiteralPath 'internal/buildversion/version.go' -Pattern '^const Current = "([a-zA-Z0-9.+-]+)"$').Matches[0].Groups[1].Value
    $inventoryTool = Join-Path $work 'phase3-bom.exe'
    go build -mod=readonly -trimpath -buildvcs=false -o $inventoryTool ./scripts/phase3-bom
    Assert-AndroidStep 'inventory tool'
    $stage = "$Out-core"
    go run -mod=readonly ./scripts/stage-android-full -out $stage
    Assert-AndroidStep 'pinned upstream'
    $mod = Join-Path $root "build/$stage/full.mod"
    $lib = Join-Path $work 'libobserver.so'
    Set-Location -LiteralPath 'integrations/tsnetserver'
    $env:GOOS = 'android'
    $env:GOARCH = 'arm64'
    $env:CGO_ENABLED = '1'
    $clang = Join-Path $tools.LLVM 'clang.exe'
    $env:CC = '"' + $clang + '" --target=aarch64-linux-android26'
    $options = @("-modfile=$mod",'-mod=readonly','-tags=ts_omit_logtail,observer_full','-trimpath','-buildvcs=false')
    $core = go list "-modfile=$mod" -mod=readonly -m -f '{{.Version}}' tailscale.com
    Assert-AndroidStep 'core version'
    if ($core -cne 'v1.106.6') { throw 'Expected the Windows Full Tailscale core' }
    # Upstream Android normally injects a direct SAF provider. In staged
    # mode a missing factory panics on the first authenticated profile.
    $drop = @(go list @options -f '{{range .GoFiles}}{{println .}}{{end}}' tailscale.com/feature/taildrop)
    Assert-AndroidStep 'Taildrop inbox inventory'
    if ($drop -cnotcontains 'fileops_fs.go') { throw 'Missing private Android Taildrop inbox' }
    $login = @(go list @options -f '{{range .GoFiles}}{{println .}}{{end}}' tailscale.com/control/controlclient)
    Assert-AndroidStep 'Android login follow-up inventory'
    if ($login -cnotcontains 'observer_login.go') { throw 'Missing Android login follow-up recovery' }
    go build @options -buildmode=c-shared -ldflags '-s -w -extldflags=-Wl,-z,max-page-size=16384' -o $lib ./cmd/observer-android
    Assert-AndroidStep 'native library'
    $elf = @(& (Join-Path $tools.LLVM 'llvm-readelf.exe') -lW $lib | Where-Object { $_ -match '^\s*LOAD\s' })
    Assert-AndroidStep 'ARM64 segment alignment'
    if ($elf.Count -lt 2 -or @($elf | Where-Object { $_ -notmatch '0x4000\s*$' }).Count) { throw 'Expected 16 KiB load alignment' }
    $jni = @(& (Join-Path $tools.LLVM 'llvm-nm.exe') --dynamic --defined-only --just-symbol-name $lib)
    Assert-AndroidStep 'JNI verification'
    if ($jni -cnotcontains 'Java_org_tailnetobserver_full_Bridge_exchange' -or
        $jni -cnotcontains 'Java_org_tailnetobserver_full_Bridge_enroll' -or
        $jni -cnotcontains 'JNI_OnLoad') { throw 'Missing JNI entry point' }
    $deps = @(go list @options -deps -f '{{if .Module}}{{.Module.Path}}|{{.Module.Dir}}{{end}}' ./cmd/observer-android)
    Assert-AndroidStep 'source inventory'
    $deps = @($deps | Where-Object { $_ } | Sort-Object -Unique)
    if (($deps -match '^tailscale.com\|').Count -ne 1 -or ($deps -match '^github.com/tailscale/wireguard-go\|').Count -ne 1 -or ($deps -match 'metacubex|FlClash')) {
        throw 'Expected exactly one Full core'
    }
    $notice = [Text.StringBuilder]::new()
    $null = $notice.AppendLine("Tailnet Observer Android Full $revision").AppendLine('Go runtime')
    $null = $notice.AppendLine((Get-Content -LiteralPath (Join-Path (go env GOROOT) 'LICENSE') -Raw))
    foreach ($record in $deps) {
        $module,$location = $record -split '\|',2
        if ($module -eq 'github.com/molicherry/Tailnet-Observer/integrations/tsnetserver') { continue }
        $files = @(Get-ChildItem -LiteralPath $location -File | Where-Object { $_.Name -match '^(LICENSE|COPYING|LICENCE|NOTICE|PATENTS)([.\-].*)?$' } | Sort-Object Name)
        if (!($files.Name -match '^(LICENSE|COPYING|LICENCE)')) { throw "Missing license for $module" }
        foreach ($file in $files) {
            $null = $notice.AppendLine("----- $module / $($file.Name) -----").AppendLine((Get-Content -LiteralPath $file.FullName -Raw))
        }
    }
    [IO.File]::WriteAllText((Join-Path $work 'assets/licenses.txt'),$notice.ToString())
} finally {
    Pop-Location
    foreach ($name in $vars.Keys) { [Environment]::SetEnvironmentVariable($name, $vars[$name], 'Process') }
}

$resources = Join-Path $work 'resources.zip'
$unsigned = Join-Path $dir 'unsigned.apk'
& $tools.Aapt compile --dir (Join-Path $src 'res') -o $resources
Assert-AndroidStep 'resource compilation'
& $tools.Aapt link -o $unsigned -I $platform --java (Join-Path $work 'gen') --manifest (Join-Path $src 'AndroidManifest.xml') --version-name "$revision-dev" --version-code $VersionCode -A (Join-Path $work 'assets') $resources
Assert-AndroidStep 'resource linking'
$source = @(Get-ChildItem -LiteralPath (Join-Path $work 'gen'),(Join-Path $src 'src') -Recurse -File -Filter '*.java' | Sort-Object FullName | ForEach-Object FullName)
& $tools.Javac '-J-Duser.language=en' -encoding UTF-8 -source 8 -target 8 -bootclasspath "$platform;$lambda" -d (Join-Path $work 'classes') @source
Assert-AndroidStep 'Java'
$classFiles = @(Get-ChildItem -LiteralPath (Join-Path $work 'classes') -Recurse -File -Filter '*.class' | Sort-Object FullName | ForEach-Object FullName)
& $tools.Java -cp $tools.D8 com.android.tools.r8.D8 --release --lib $platform --min-api 26 --output (Join-Path $work 'dex') @classFiles
Assert-AndroidStep 'D8'
$archive = [IO.Compression.ZipFile]::Open($unsigned,[IO.Compression.ZipArchiveMode]::Update)
try {
    Add-AndroidFile $archive 'classes.dex' (Join-Path $work 'dex/classes.dex') $true
    Add-AndroidFile $archive 'lib/arm64-v8a/libobserver.so' $lib $true
} finally { $archive.Dispose() }
$name = 'Observer-Full-android-arm64-dev.apk'
if ($ReviewUnsigned) {
    $name = 'Observer-Full-android-arm64-review-unsigned.apk'
    $candidate = Join-Path $dir $name
    if (Test-Path -LiteralPath $candidate) { throw 'Refusing to replace an existing review APK' }
    & $tools.Align -P 16 4 $unsigned $candidate
    Assert-AndroidStep 'review alignment'
    & $tools.Align -c -P 16 4 $candidate
    Assert-AndroidStep 'review alignment check'
} elseif ($LocalDevelopmentSigner) {
    . (Join-Path $PSScriptRoot 'local-full-signing.ps1')
    Complete-LocalFullApk $tools $dir $name
} else {
    Complete-DevelopmentApk $tools $dir $name 26
}
$apk = Join-Path $dir $name
Assert-AndroidFullPayload $apk $work
$manifest = @(& $tools.Aapt dump badging $apk)
Assert-AndroidStep 'manifest validation'
if (!($manifest -cmatch "^package: name='org[.]tailnetobserver[.]full[.]dev' versionCode='$VersionCode' versionName='$revision-dev'") -or
    !($manifest -cmatch "^launchable-activity: name='org[.]tailnetobserver[.]full[.]MainActivity'") -or
    !($manifest -cmatch "^native-code: 'arm64-v8a'\s*$") -or !($manifest -cmatch "^(minSdkVersion|sdkVersion):'26'$") -or
    !($manifest -cmatch "^targetSdkVersion:'34'$")) { throw 'Unexpected Android Full package identity' }
$report = [IO.Path]::ChangeExtension($apk, 'cdx.json')
& $inventoryTool -android-full $apk -out $report
Assert-AndroidStep 'Android Full inventory'
& $inventoryTool -android-full $apk -check $report
Assert-AndroidStep 'Android Full inventory readback'
$hash = (Get-FileHash -LiteralPath $apk).Hash.ToLowerInvariant()
"$hash  $name" | Set-Content -LiteralPath (Join-Path $dir 'SHA256SUMS') -Encoding ascii
if ($ReviewUnsigned) {
    "Build review only, unsigned and not installable: $name $revision $hash"
} else {
    "Verified $name $revision $hash"
}
