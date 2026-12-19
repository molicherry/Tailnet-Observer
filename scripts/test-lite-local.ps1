#Requires -Version 7.3
# Explicit local integration check. No raw Tailscale status, peer IDs or IPs are printed.
[CmdletBinding()]
param([string]$BinDir = "$PSScriptRoot/../build/bin")

$ErrorActionPreference = 'Stop'
$suffix = if ($IsWindows) { '.exe' } else { '' }
$lite = Join-Path $BinDir "observer-agent-lite$suffix"
$server = Join-Path $BinDir "observer-server$suffix"
foreach ($program in @($lite, $server)) {
    if (-not (Test-Path -LiteralPath $program -PathType Leaf)) { throw 'Build the Lite and Server binaries first.' }
}

# Create a fresh private directory before any observation. Never open the user's database.
$root = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$dir = Join-Path $root ('observer-lite-' + [Guid]::NewGuid().ToString('N'))
if ($IsWindows) {
    $user = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $acl = [Security.AccessControl.DirectorySecurity]::new()
    $acl.SetAccessRuleProtection($true, $false)
    $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
        $user, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow'))
    [IO.FileSystemAclExtensions]::Create([IO.DirectoryInfo]::new($dir), $acl)
} else {
    [IO.Directory]::CreateDirectory($dir, [IO.UnixFileMode]::UserRead -bor
        [IO.UnixFileMode]::UserWrite -bor [IO.UnixFileMode]::UserExecute) | Out-Null
}

try {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $snapshot = & $lite snapshot -tailnet-id local-check
    $sampleMS = $clock.ElapsedMilliseconds
    if ($LASTEXITCODE -ne 0 -or -not $snapshot) { throw 'Local status unavailable.' }
    if ($snapshot -match 'tskey-|obs_tok_|nodekey:|"(AuthURL|PublicKey|PrivateKey|active_endpoint|peer_dns_name)"\s*:') {
        throw 'Unexpected private fields in Lite output. Import stopped.'
    }
    $ackJSON = $snapshot | & $server import-local -tailnet-id local-check -data-dir $dir
    if ($LASTEXITCODE -ne 0 -or ($ackJSON | ConvertFrom-Json).acked_through_seq -ne 1) {
        throw 'Missing snapshot acknowledgement.'
    }
    # A new process must recover the exact same snapshot, not an in-memory copy.
    $saved = & $server nodes -tailnet-id local-check -data-dir $dir
    if ($LASTEXITCODE -ne 0) { throw 'Cannot reopen the local database.' }
    $doc = [Text.Json.JsonDocument]::Parse([string]$saved, [Text.Json.JsonDocumentOptions]::new())
    try {
        if ($doc.RootElement.GetArrayLength() -ne 1 -or
            $doc.RootElement[0].GetProperty('snapshot').GetRawText() -cne $snapshot) {
            throw 'Snapshot differs after reopening the database.'
        }
    } finally { $doc.Dispose() }
    $other = & $server nodes -tailnet-id unrelated-check -data-dir $dir
    if ($LASTEXITCODE -ne 0 -or $other.Trim() -ne '[]') { throw 'Unexpected cross-namespace result.' }
    $node = $snapshot | ConvertFrom-Json
    $peers = @($node.peers | Where-Object { $null -ne $_ })
    [pscustomobject]@{
        Mode = $node.agent_mode
        Lifecycle = $node.lifecycle
        Peers = $peers.Count
        DirectIPv4 = @($peers | Where-Object path_type -EQ 'direct_ipv4').Count
        DirectIPv6 = @($peers | Where-Object path_type -EQ 'direct_ipv6').Count
        PeerRelay = @($peers | Where-Object path_type -EQ 'peer_relay').Count
        Unknown = @($peers | Where-Object path_type -EQ 'unknown').Count
        MissingRTT = @($peers | Where-Object { $null -eq $_.rtt_ms }).Count
        SnapshotMS = $sampleMS
        ReopenMatches = $true
        NamespaceIsolated = $true
    }
} finally {
    # Only the SQLite files in this invocation's directory may be removed.
    foreach ($name in @('local-snapshots.sqlite-wal','local-snapshots.sqlite-shm',
                        'local-snapshots.sqlite-journal','local-snapshots.sqlite')) {
        [IO.File]::Delete((Join-Path $dir $name))
    }
    [IO.Directory]::Delete($dir, $false)
}
