#requires -Version 7.2
# Development and build review only. No release credentials.
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Assert-AndroidStep([string]$Step) {
    if ($LASTEXITCODE) { throw "Android build failed in $Step" }
}

function Get-AndroidTools([string]$Sdk, [string]$Jdk, [string]$Ndk) {
    if (!(Select-String -LiteralPath (Join-Path $Ndk 'source.properties') -Pattern '^Pkg\.Revision\s*=\s*28\.2\.13676358\s*$' -Quiet)) {
        throw 'Use NDK r28c'
    }
    $build = Join-Path $Sdk 'build-tools/37.0.0'
    return @{
        Java = Join-Path $Jdk 'bin/java.exe'
        Keytool = Join-Path $Jdk 'bin/keytool.exe'
        Javac = Join-Path $Jdk 'bin/javac.exe'
        Aapt = Join-Path $build 'aapt2.exe'
        Align = Join-Path $build 'zipalign.exe'
        D8 = Join-Path $build 'lib/d8.jar'
        Sign = Join-Path $build 'lib/apksigner.jar'
        LLVM = Join-Path $Ndk 'toolchains/llvm/prebuilt/windows-x86_64/bin'
    }
}

function New-AndroidDirectory([string]$Name) {
    if ($Name -cnotmatch '^[a-zA-Z0-9_-]{1,64}$') { throw 'Expected a new name below build' }
    $base = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../build'))
    if (!(Test-Path -LiteralPath $base)) { $null = New-Item -ItemType Directory -Path $base }
    if ((Get-Item -LiteralPath $base).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Refusing build link' }
    return (New-Item -Path (Join-Path $base $Name) -ItemType Directory -ErrorAction Stop).FullName
}

function Add-AndroidEntry([IO.Compression.ZipArchive]$Archive,[string]$Name,[IO.Stream]$InputStream,[bool]$Store) {
    if ($Name -cmatch '(^/|\\|(^|/)\.\.?(/|$))') { throw 'Invalid APK entry' }
    $level = if ($Store) { [IO.Compression.CompressionLevel]::NoCompression } else { [IO.Compression.CompressionLevel]::Optimal }
    $entry = $Archive.CreateEntry($Name, $level)
    $entry.LastWriteTime = [DateTimeOffset]::new(2026, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
    $s = $entry.Open()
    try { $InputStream.CopyTo($s) } finally { $s.Dispose() }
}

function Add-AndroidFile([IO.Compression.ZipArchive]$Archive,[string]$Name,[string]$File,[bool]$Store=$false) {
    $inFile = [IO.File]::OpenRead($File)
    try { Add-AndroidEntry $Archive $Name $inFile $Store } finally { $inFile.Dispose() }
}

function Complete-DevelopmentApk($Tools,[string]$Dir,[string]$Name,[int]$MinSdk) {
    $aligned = Join-Path $Dir 'aligned.apk'
    $apk = Join-Path $Dir $Name
    if ((Test-Path -LiteralPath $apk) -or (Test-Path -LiteralPath $aligned)) { throw 'Refusing to replace existing APK' }
    & $Tools.Align -P 16 4 (Join-Path $Dir 'unsigned.apk') $aligned
    Assert-AndroidStep 'alignment'
    $key = Join-Path $Dir 'disposable.p12'
    if (Test-Path -LiteralPath $key) { throw 'Refusing an existing key' }
    $old = $env:OBSERVER_TEMP_DEV_SIGNING
    try {
        $env:OBSERVER_TEMP_DEV_SIGNING = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
        & $Tools.Keytool -genkeypair -storetype PKCS12 -keystore $key -alias androiddebugkey -keyalg RSA -keysize 3072 -validity 365 -dname 'CN=Android Debug,O=Android,C=US' -storepass:env OBSERVER_TEMP_DEV_SIGNING -keypass:env OBSERVER_TEMP_DEV_SIGNING -noprompt
        Assert-AndroidStep 'development identity'
        & $Tools.Java -jar $Tools.Sign sign --ks $key --ks-pass env:OBSERVER_TEMP_DEV_SIGNING --min-sdk-version $MinSdk --v4-signing-enabled false --out $apk $aligned
        Assert-AndroidStep 'development signature'
    } finally {
        $env:OBSERVER_TEMP_DEV_SIGNING = $old
        if (Test-Path -LiteralPath $key) { Remove-Item -LiteralPath $key -Force }
    }
    & $Tools.Java -jar $Tools.Sign verify --verbose $apk
    Assert-AndroidStep 'development signature check'
    & $Tools.Align -c -P 16 4 $apk
    Assert-AndroidStep 'final alignment'
    Get-FileHash -LiteralPath $apk -Algorithm SHA256
}

# Compare the actual APK members with the files that were compiled and
# scanned. Never extract a path supplied by a ZIP entry.
function Assert-AndroidFullPayload([string]$Apk, [string]$Work) {
    $files = [ordered]@{
        'lib/arm64-v8a/libobserver.so' = 'libobserver.so'
        'classes.dex'                  = 'dex/classes.dex'
        'assets/licenses.txt'          = 'assets/licenses.txt'
    }
    $zip = [IO.Compression.ZipFile]::OpenRead($Apk)
    try {
        foreach ($key in $files.Keys) {
            $file = Get-Item -LiteralPath (Join-Path $Work $files[$key])
            $entries = @($zip.Entries | Where-Object { $_.FullName -ceq $key })
            if ($entries.Count -ne 1 -or $file.Length -eq 0 -or $entries[0].Length -ne $file.Length) {
                throw "Unexpected Android Full member: $key"
            }
            $expected = (Get-FileHash -Algorithm SHA256 -LiteralPath $file.FullName).Hash
            $inputFile = $entries[0].Open()
            try {
                $actual = (Get-FileHash -Algorithm SHA256 -InputStream $inputFile).Hash
                if ($expected -cne $actual) { throw "Android Full member differs from build: $key" }
            } finally { $inputFile.Dispose() }
        }
    } finally { $zip.Dispose() }
}
