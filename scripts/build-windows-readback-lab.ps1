#Requires -Version 7.3
# Private x64 development builds only. Nothing is installed or uploaded.
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,60}$')]
    [string] $Kit,
    [ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_-]{0,60}$')]
    [string] $Name = 'msi-readback',
    # Opt in only on a host with a running, standard original client.
    [ValidateSet('stock-workstation','stock-server', IgnoreCase = $false)]
    [string] $HostCase
)

$ErrorActionPreference = 'Stop'
if (-not $IsWindows -or [Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') {
    throw 'Run on a Windows x64 build machine.'
}
$root = Split-Path -Parent $PSScriptRoot
$build = Join-Path $root 'build'
$source = Join-Path $build $Kit
$dest = Join-Path $build $Name
foreach ($path in $build, $source) {
    $item = Get-Item -LiteralPath $path -Force
    if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Use a regular development directory under build.'
    }
}
if (Test-Path -LiteralPath $dest) { throw 'Use a new output directory name.' }

$backup = @{}
foreach ($key in 'GOOS','GOARCH','GOAMD64','CGO_ENABLED','GOWORK','GOFLAGS','GOTOOLCHAIN','GOEXPERIMENT') {
    $backup[$key] = [Environment]::GetEnvironmentVariable($key)
}
Push-Location -LiteralPath $root
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:GOAMD64 = 'v1'
    $env:CGO_ENABLED = '1'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:GOTOOLCHAIN = 'local'
    $env:GOEXPERIMENT = ''
    if ((go env GOVERSION) -ne 'go1.26.12') { throw 'Use the root Go 1.26.12 toolchain.' }
    $pkg = './scripts/internal/winmsi'
    $tags = '-tags=integration,msireadback,msiprepare'
    go vet -mod=readonly $tags $pkg | Out-Host
    if ($LASTEXITCODE) { throw 'Readback source check failed.' }

    # The builder generates an ephemeral test key and signs only a scratch copy.
    go test -race -count=1 -timeout=3m -mod=readonly $tags -run '^Test(ReadbackEnvelope|PrepareMSIReadback)$' $pkg -args "-unsigned-msi-dir=$source" "-msi-test-out=$dest" | Out-Host
    if ($LASTEXITCODE) { throw 'Test preparation failed.' }
    $checker = 'observer-msi-check.exe'
    $readerTags = '-tags=integration,msireadback'
    $selection = '-test.run=^TestSignedMSIReadback$'
    $required = @('TestSignedMSIReadback','TestSignedMSIReadback/PayloadChange','TestSignedMSIReadback/CachedDriverTrust')
    $options = @()
    if ($HostCase) {
        $checker = 'observer-msi-host-check.exe'
        $readerTags += ',msihostlab'
        $selection = '-test.run=^Test(SignedMSIReadback|WindowsHostGate)$'
        $required += 'TestWindowsHostGate'
        $options += "-host-case=$HostCase"
        go vet -mod=readonly $readerTags $pkg | Out-Host
        if ($LASTEXITCODE) { throw 'Host check source verification failed.' }
    }
    $exe = Join-Path $dest $checker
    $zip = Join-Path $dest 'test-only.zip'
    $public = [IO.File]::ReadAllText((Join-Path $dest 'test-public.hex'))
    if ($public -cnotmatch '\A[0-9a-f]{64}\z' -or (Test-Path -LiteralPath $exe)) {
        throw 'Unexpected test output.'
    }

    # The second build must not include the signing test or the MSI builder.
    go test -c -mod=readonly -trimpath -buildvcs=false $readerTags -o $exe $pkg | Out-Host
    if ($LASTEXITCODE) { throw 'Readback checker build failed.' }
    $symbols = @(go tool nm $exe | Select-String -Pattern 'winmsi\.(TestSignedMSIReadback|TestWindowsHostGate|TestPrepareMSIReadback|writeDatabase|Build)$')
    $expected = @($required | Where-Object { $_ -notmatch '/' })
    if ($LASTEXITCODE -or $symbols.Count -ne $expected.Count) {
        throw 'Unexpected reader entry points.'
    }
    foreach ($test in $expected) {
        $pattern = '\.' + [regex]::Escape($test) + '$'
        if (@($symbols | Where-Object { $_.Line -cmatch $pattern }).Count -ne 1) {
            throw "Missing checker entry point $test"
        }
    }

    $output = @(& $exe $selection '-test.count=1' '-test.timeout=160s' '-test.v' "-readback-zip=$zip" "-readback-key=$public" @options)
    $result = $LASTEXITCODE
    $output | Write-Host
    if ($result -ne 0 -or $output[-1] -cne 'PASS' -or ($output -match '^\s*--- (FAIL|SKIP):')) {
        throw 'Readback failed. Do not transfer these files.'
    }
    foreach ($test in $required) {
        $pattern = '^\s*--- PASS: ' + [regex]::Escape($test) + ' \('
        if (@($output -cmatch $pattern).Count -ne 1) { throw "Missing result for $test" }
    }
    foreach ($path in $exe, $zip) {
        $file = Get-Item -LiteralPath $path -Force
        [pscustomobject]@{
            File = $file.Name
            Bytes = $file.Length
            SHA256 = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        }
    }
} finally {
    Pop-Location
    foreach ($key in $backup.Keys) {
        # Preserve the distinction between absent and explicitly empty values.
        Set-Item -LiteralPath "Env:$key" -Value $backup[$key]
    }
}
