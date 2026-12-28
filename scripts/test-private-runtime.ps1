#Requires -Version 7.3
# Offline, read-only integrity/target checks. No kit executable is launched.
[CmdletBinding()]
param(
    [ValidateSet('amd64', 'arm64')][string]$LinuxArch = 'amd64'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$stage = if ($LinuxArch -eq 'arm64') { 'private-runtime-arm64' } else { 'private-runtime' }
$dest = Join-Path $repo "build/$stage"
$archive = Join-Path $repo 'build/observer-private-runtime.zip'
$payload = @('observer-server', 'observer-lite.exe', 'observer-server.service', 'observer-agent-lite.service', 'install-server.sh',
             'start-lite-auto.ps1', 'register-lite-task.ps1', 'SYSTEMD.md', 'SERVER-MODES.md', 'PRIVATE-RUNTIME.md', 'TUNNEL.md')
$linuxFiles = @('install-server.sh','observer-server.service','observer-agent-lite.service')
if ($LinuxArch -eq 'amd64') {
    $extra = @('install-local-full.sh','observer-full-install.socket','observer-full-install@.service')
    $payload += @('observer-full-linux-amd64.zip') + $extra
    $linuxFiles += $extra
}
$names = $payload + 'SHA256SUMS'
if (Compare-Object -CaseSensitive $names @(Get-ChildItem -LiteralPath $dest -Force -Name)) {
    throw 'Unexpected or missing staged member'
}
$digests = @{}
foreach ($name in $names) {
    $file = Get-Item -LiteralPath (Join-Path $dest $name)
    if ($file.PSIsContainer -or $file.Length -eq 0 -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Expected a nonempty regular file: $name"
    }
    $digests[$name] = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
}
$lines = @($payload | ForEach-Object { $digests[$_] + '  ' + $_ })
if ([IO.File]::ReadAllText((Join-Path $dest 'SHA256SUMS')) -cne (($lines -join "`n") + "`n")) {
    throw 'Kit digest list mismatch'
}
$zip = [IO.Compression.ZipFile]::OpenRead($archive)
try {
    $members = @($zip.Entries | ForEach-Object { $_.FullName })
    if ($members.Count -ne $names.Count -or (Compare-Object -CaseSensitive $names $members)) {
        throw 'Unexpected or missing archive member'
    }
    foreach ($entry in $zip.Entries) {
        # Unix regular file, 0755 for the Linux binary and 0644 for everything else.
        $wantMode = if ($entry.FullName -ceq 'observer-server') { 0x81ed } else { 0x81a4 }
        if ((($entry.ExternalAttributes -shr 16) -band 0xffff) -ne $wantMode) {
            throw "Unexpected Unix file type or permissions: $($entry.FullName)"
        }
        $stream = $entry.Open()
        try {
            $digest = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($stream))
        } finally { $stream.Dispose() }
        if ($digest -ne $digests[$entry.FullName]) { throw 'Archive payload hash mismatch' }
    }
} finally { $zip.Dispose() }
foreach ($name in 'SYSTEMD.md','SERVER-MODES.md','PRIVATE-RUNTIME.md','TUNNEL.md') {
    if ((Get-FileHash -LiteralPath (Join-Path $repo "docs/$name")).Hash -ne $digests[$name]) {
        throw "Packaged documentation differs from the repository: $name"
    }
}
foreach ($name in 'start-lite-auto.ps1','register-lite-task.ps1') {
    $errors = $null
    $null = [Management.Automation.Language.Parser]::ParseFile((Join-Path $dest $name), [ref]$null, [ref]$errors)
    if ($errors.Count -or (Get-FileHash -LiteralPath (Join-Path $repo "scripts/$name")).Hash -ne $digests[$name]) {
        throw "Packaged PowerShell script is invalid or differs from the repository: $name"
    }
}
foreach ($name in 'observer-server','observer-lite.exe') {
    $platform = if ($name -eq 'observer-server') { 'linux' } else { 'windows' }
    $arch = if ($name -eq 'observer-server') { $LinuxArch.ToLowerInvariant() } else { 'amd64' }
    $info = @(go version -m (Join-Path $dest $name))
    if ($LASTEXITCODE -ne 0 -or $info.Count -lt 2 -or !$info[0].EndsWith(': go1.27.5', [StringComparison]::Ordinal) -or
        $info -cnotcontains "`tpath`tgithub.com/molicherry/Tailnet-Observer/integrations/tsnetserver") {
        throw "Unexpected Go binary: $name"
    }
    $tags = if ($platform -eq 'linux') { 'ts_omit_logtail,observer_web' } else { 'ts_omit_logtail' }
    foreach ($setting in "GOOS=$platform", "GOARCH=$arch", 'CGO_ENABLED=0', "-tags=$tags") {
        if ($info -cnotcontains "`tbuild`t$setting") { throw "Incorrect $setting for $name" }
    }
}
if ($LinuxArch -eq 'amd64') {
    if ((Get-FileHash -LiteralPath (Join-Path $repo 'build/observer-full-linux-amd64.zip')).Hash -ne $digests['observer-full-linux-amd64.zip']) {
        throw 'Nested Linux Full differs from the verified build'
    }
}
foreach ($name in $linuxFiles) {
    $path = Join-Path $dest $name
    if ([IO.File]::ReadAllText($path).Contains("`r") -or
        (Get-FileHash -LiteralPath (Join-Path $repo "deploy/systemd/$name")).Hash -ne $digests[$name]) {
        throw 'Packaged Linux files must match the repository and use LF line endings'
    }
}
$unit = Get-Content -LiteralPath (Join-Path $dest 'observer-server.service') -Encoding utf8
foreach ($setting in 'User=observer-server','Group=observer-server','UMask=0077','NoNewPrivileges=yes',
        'After=network-online.target tailscaled.service observer-tailscaled.service',
        'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK',
        'CapabilityBoundingSet=','ProtectSystem=strict','ReadWritePaths=/var/lib/observer-server',
        'ExecStart=/usr/local/bin/observer-server serve /var/lib/observer-server') {
    $key = $setting.Split('=')[0]
    $values = @($unit | Where-Object { $_ -match "^\s*$key\s*=" })
    if ($values.Count -ne 1 -or $values[0] -cne $setting) { throw "Invalid systemd directive: $key" }
}
$lite = Get-Content -LiteralPath (Join-Path $dest 'observer-agent-lite.service') -Encoding utf8
foreach ($setting in 'User=observer-lite','Group=observer-lite','UMask=0077','NoNewPrivileges=yes',
        'CapabilityBoundingSet=','ProtectSystem=strict','ReadWritePaths=/var/lib/observer-lite',
        'ConditionPathExists=/var/lib/observer-lite/collector.profile',
        'ExecStart=/usr/local/bin/observer-lite lite-run /var/lib/observer-lite') {
    $key = $setting.Split('=')[0]
    $values = @($lite | Where-Object { $_ -match "^\s*$key\s*=" })
    if ($values.Count -ne 1 -or $values[0] -cne $setting) { throw "Invalid Lite directive: $key" }
}
Write-Output 'Private kit checks passed. Installation and live enrollment were not tested.'
