#requires -Version 7.2
# D07, T33, T40, G03. Offline check of the pinned Windows ARM64 development build.
# No device access. Use hashes from a trusted build receipt, not from an untrusted download.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Apk,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-fA-F]{64}$')][string]$ApkSha256,
    [Parameter(Mandatory)][string]$Aar,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-fA-F]{64}$')][string]$AarSha256,
    [Parameter(Mandatory)][string]$Sdk,
    [Parameter(Mandatory)][string]$Jdk,
    [string]$GoTool = 'go.exe',
    [switch]$CheckImports
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-VerifiedAndroidFile {
    param([string]$Path, [string]$Expected, [string]$Kind)
    $file = Get-Item -LiteralPath $Path
    if ($file -isnot [IO.FileInfo] -or (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash -ine $Expected) {
        throw "$Kind digest mismatch"
    }
    return $file.FullName
}

function Get-AndroidEntry {
    param([IO.Compression.ZipArchive]$Archive, [string]$Name)
    $matchesByName = @($Archive.Entries | Where-Object { $_.FullName -ceq $Name })
    if ($matchesByName.Count -ne 1 -or $matchesByName[0].Length -le 0) {
        throw "Expected one non-empty $Name"
    }
    return $matchesByName[0]
}

function Test-AndroidContents {
    param([IO.Compression.ZipArchive]$Archive, [string]$Prefix, [string[]]$Required)
    $libraries = @($Archive.Entries | Where-Object { $_.FullName -match '[.]so$' })
    $names = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($lib in $libraries) {
        if ($lib.FullName -cne "$Prefix/arm64-v8a/$($lib.Name)" -or !$names.Add($lib.Name) -or !$lib.Length) {
            throw 'Unexpected or duplicate native library'
        }
    }
    foreach ($name in $Required) {
        if (!$names.Contains($name)) { throw "Missing native library $name" }
    }
    if ($Prefix -eq 'jni' -and $names.Count -ne 1) { throw 'Unexpected AAR library' }
    if ($Prefix -eq 'lib' -and $names.Contains('libgojni.so')) { throw 'Unrenamed JNI library in APK' }
    if ($Archive.Entries.FullName -match '(?i)[.](jks|keystore|pfx|p12|key)$|(^|/)(tsnet[.]state|local[.]properties)$') {
        throw 'Unexpected private file extension or state file'
    }
    return $libraries.Count
}

function Test-AndroidBindings {
    param([IO.Compression.ZipArchive]$Archive)
    $manifest = Get-AndroidEntry $Archive 'AndroidManifest.xml'
    $reader = [IO.StreamReader]::new($manifest.Open())
    try {
        if ($reader.ReadToEnd() -cnotmatch '<uses-sdk\s+android:minSdkVersion="24"\s*/>') {
            throw 'Unexpected AAR minimum SDK'
        }
    } finally { $reader.Dispose() }
    $entry = Get-AndroidEntry $Archive 'classes.jar'
    $stream = $entry.Open()
    try {
        $jar = [IO.Compression.ZipArchive]::new($stream, [IO.Compression.ZipArchiveMode]::Read)
        try {
            foreach ($class in @('Mobile', 'ResultHandler', 'TunHandler', 'Mobile$proxyResultHandler', 'Mobile$proxyTunHandler')) {
                $null = Get-AndroidEntry $jar "com/follow/clash/core/mobile/$class.class"
            }
            $null = Get-AndroidEntry $jar 'go/Seq.class'
            $count = @($jar.Entries.FullName -cmatch '[.]class$').Count
            if ($count -ne 17) { throw 'Unexpected number of AAR classes' }
        } finally { $jar.Dispose() }
    } finally { $stream.Dispose() }
}

function Test-AndroidCoreBuild {
    param([string]$Path)
    $info = @(& $GoTool version -m $Path 2>&1 | ForEach-Object { $_.ToString() })
    if ($LASTEXITCODE -ne 0 -or $info -match '^\s*dep\s+tailscale[.]com\s') { throw 'Unexpected Go build info' }
    foreach ($option in @('GOOS=android','GOARCH=arm64','CGO_ENABLED=1','-buildmode=c-shared','-tags=with_gvisor')) {
        if (!($info -cmatch ('^\s*build\s+' + [regex]::Escape($option) + '$'))) { throw "Missing $option" }
    }
    foreach ($module in @('github.com/metacubex/mihomo','github.com/metacubex/tailscale','github.com/molicherry/Tailnet-Observer')) {
        $pattern = '(?m)^\s*dep[ \t]+' + [regex]::Escape($module) + '[ \t][^\n]*\n[ \t]*=>[ \t]+[^\n]+\s+\(devel\)'
        if (($info -join [Environment]::NewLine) -cnotmatch $pattern) { throw "Expected local replacement for $module" }
    }
}

function Test-AndroidSharedLibrary {
    param([string]$Path, [string]$Tools)
    # The archive directory and Go metadata alone cannot establish the
    # native ABI or show that the Java entry points survived packaging.
    $header = @(& (Join-Path $Tools 'llvm-readelf.exe') --file-header $Path 2>&1)
    if ($LASTEXITCODE -ne 0 -or !($header -cmatch '^\s*Class:\s+ELF64\s*$') -or
        !($header -cmatch '^\s*Type:\s+DYN\b') -or !($header -cmatch '^\s*Machine:\s+AArch64\s*$')) {
        throw 'Expected an ARM64 shared library'
    }
}

function Test-AndroidJniExports {
    param([string]$Path, [string]$Tools)
    Test-AndroidSharedLibrary $Path $Tools
    $names = @(
        '_1init', 'forceGC', 'getTotalTraffic', 'getTraffic', 'invokeMethod', 'quickSetup',
        'resetNetwork', 'setEventListener', 'setMitmPressure', 'startListener', 'startTun',
        'stopListener', 'stopTun', 'updateDns', '00024proxyResultHandler_onResult',
        '00024proxyTunHandler_protect', '00024proxyTunHandler_resolvePackage', '00024proxyTunHandler_resolveUid'
    )
    $prefix = 'Java_com_follow_clash_core_mobile_Mobile_'
    $symbols = @(& (Join-Path $Tools 'llvm-nm.exe') --dynamic --defined-only --just-symbol-name $Path 2>&1)
    $mobile = @($symbols -clike "$prefix*")
    if ($LASTEXITCODE -ne 0 -or $mobile.Count -ne $names.Count) { throw 'Unexpected number of Mobile JNI exports' }
    foreach ($name in $names) {
        if ($mobile -cnotcontains ($prefix + $name)) { throw "Missing Mobile JNI export $name" }
    }
    return $mobile.Count
}

function Get-AndroidDefinedSymbols {
    param([string]$Path, [string]$Nm)
    $symbols = @(& $Nm --dynamic --defined-only --just-symbol-name $Path 2>$null)
    if ($LASTEXITCODE -ne 0) { throw 'Cannot read Android exports' }
    foreach ($name in $symbols) { $name.Split('@')[0] }
}

function Test-AndroidImports {
    param([IO.Compression.ZipArchive]$Archive, [string]$Scratch, [string]$Tools)
    # Static check of direct strong references by name, against packaged
    # libraries or NDK stubs. Does not model dlopen, symbol versions or JNI.
    $nm = Join-Path $Tools 'llvm-nm.exe'
    $readelf = Join-Path $Tools 'llvm-readelf.exe'
    $sysroot = Join-Path (Split-Path -Parent $Tools) 'sysroot\usr\lib\aarch64-linux-android'
    $exports = [Collections.Generic.Dictionary[string,string[]]]::new([StringComparer]::Ordinal)
    $needs = [Collections.Generic.Dictionary[string,string[]]]::new([StringComparer]::Ordinal)
    $imports = [Collections.Generic.Dictionary[string,string[]]]::new([StringComparer]::Ordinal)
    $soname = '^lib[A-Za-z0-9_+.-]+[.]so$'
    foreach ($entry in $Archive.Entries | Where-Object { $_.Name -match '[.]so$' }) {
        if ($entry.Name -cnotmatch $soname -or $entry.Length -gt 128MB) { throw 'Unexpected APK library' }
        # Reuse the anonymous scratch file, never extract by member name.
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $Scratch, $true)
        Test-AndroidSharedLibrary $Scratch $Tools
        $dynamic = @(& $readelf --dynamic $Scratch 2>$null)
        if ($LASTEXITCODE -ne 0) { throw 'Cannot read Android dependencies' }
        $needs[$entry.Name] = [string[]]@(
            foreach ($line in $dynamic -cmatch '\(NEEDED\)') {
                if ($line -cnotmatch 'Shared library: \[([^\]]+)\]\s*$') { throw 'Invalid dependency' }
                $name = $Matches[1]
                if ($name -cnotmatch $soname) { throw 'Invalid shared library name' }
                $name
            }
        )
        $undefined = @(& $nm --dynamic --undefined-only --format=posix $Scratch 2>$null)
        if ($LASTEXITCODE -ne 0) { throw 'Cannot read Android imports' }
        $imports[$entry.Name] = [string[]]@(
            foreach ($line in $undefined) {
                if ($line -cnotmatch '^(\S+)\s+([Uwv])\s') { throw 'Unexpected Android import record' }
                if ($Matches[2] -ceq 'U') { $Matches[1].Split('@')[0] }
            }
        )
        $exports[$entry.Name] = [string[]]@(Get-AndroidDefinedSymbols $Scratch $nm)
    }
    $checked = 0
    foreach ($api in 24,29) {
        foreach ($name in $imports.Keys) {
            $available = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
            foreach ($lib in $needs[$name]) {
                $key = $lib
                if (!$exports.ContainsKey($key)) {
                    $key = Join-Path $sysroot "$api\$lib"
                    if (!$exports.ContainsKey($key)) {
                        if (!(Test-Path -LiteralPath $key -PathType Leaf)) { throw "$name requires $lib on API $api" }
                        $exports[$key] = [string[]]@(Get-AndroidDefinedSymbols $key $nm)
                    }
                }
                $available.UnionWith($exports[$key])
            }
            if (!$available.IsSupersetOf($imports[$name])) { throw "Unresolved direct imports in $name on API $api" }
            $checked++
        }
    }
    return $checked
}

$Apk = Get-VerifiedAndroidFile $Apk $ApkSha256 'APK'
$Aar = Get-VerifiedAndroidFile $Aar $AarSha256 'AAR'
$buildTools = Join-Path $Sdk 'build-tools\37.0.0'
$strip = Join-Path $Sdk 'ndk\28.2.13676358\toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-strip.exe'
$sign = @(& (Join-Path $Jdk 'bin\java.exe') -jar (Join-Path $buildTools 'lib\apksigner.jar') verify --verbose --print-certs $Apk 2>&1 |
    ForEach-Object { $_.ToString() })
if ($LASTEXITCODE -ne 0 -or $sign -cnotcontains 'Verifies' -or !($sign -cmatch '^Verified using v2 scheme.*true$') -or
    !($sign -cmatch '^Number of signers: 1$') -or !($sign -cmatch '^(V2 Signer:|Signer #1) certificate DN: .*CN=Android Debug(,|$)')) {
    throw 'Expected a valid single-signer v2 development APK'
}
$badge = @(& (Join-Path $buildTools 'aapt2.exe') dump badging $Apk 2>&1 | ForEach-Object { $_.ToString() })
if ($LASTEXITCODE -ne 0 -or !($badge -cmatch "^package: name='com[.]follow[.]clash[.]dev' ") -or
    !($badge -cmatch "^launchable-activity: name='com[.]follow[.]clash[.]MainActivity' ") -or
    !($badge -cmatch "^native-code: 'arm64-v8a'\s*$") -or !($badge -cmatch "^(minSdkVersion|sdkVersion):'24'$") -or
    !($badge -cmatch "^targetSdkVersion:'37'$")) {
    throw 'Unexpected APK identity, SDK or ABI'
}

$raw = $stripped = $null
try {
    $raw = New-TemporaryFile
    $stripped = New-TemporaryFile
    $archive = [IO.Compression.ZipFile]::OpenRead($Aar)
    try {
        $null = Test-AndroidContents $archive 'jni' @('libgojni.so')
        Test-AndroidBindings $archive
        $entry = Get-AndroidEntry $archive 'jni/arm64-v8a/libgojni.so'
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $raw.FullName, $true)
    } finally { $archive.Dispose() }
    Test-AndroidCoreBuild $raw.FullName
    $exports = Test-AndroidJniExports $raw.FullName (Split-Path -Parent $strip)
    $null = & $strip --strip-unneeded -o $stripped.FullName $raw.FullName 2>&1
    if ($LASTEXITCODE -ne 0) { throw 'NDK strip failed' }
    $hash = (Get-FileHash -LiteralPath $stripped.FullName -Algorithm SHA256).Hash
    $archive = [IO.Compression.ZipFile]::OpenRead($Apk)
    try {
        $libraries = Test-AndroidContents $archive 'lib' @('libclash.so','libapp.so','libflutter.so','librust_api.so')
        $entry = Get-AndroidEntry $archive 'lib/arm64-v8a/libclash.so'
        $stream = $entry.Open()
        try {
            if ((Get-FileHash -InputStream $stream -Algorithm SHA256).Hash -cne $hash) {
                throw 'APK native core differs from stripped AAR'
            }
        } finally { $stream.Dispose() }
        if ($CheckImports) {
            $checked = Test-AndroidImports $archive $raw.FullName (Split-Path -Parent $strip)
            if ($checked -ne 2 * $libraries) { throw 'Android library count mismatch' }
            "native_import_checks=$checked api=24,29"
        }
    } finally { $archive.Dispose() }
} finally {
    foreach ($file in @($raw, $stripped)) {
        if ($null -ne $file) { Remove-Item -LiteralPath $file.FullName -Force }
    }
}
"verified=com.follow.clash.dev abi=arm64-v8a sdk=24..37 signing=v2-development classes=17 libraries=$libraries core_sha256=$hash jni_exports=$exports"
