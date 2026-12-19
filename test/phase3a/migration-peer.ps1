#Requires -Version 7.3
# Local controller for the Windows migration test peer. Keep request and reply
# objects in memory. Only use guest facts received on the verified VM console.
function Invoke-ObserverMigrationPeer {
    [CmdletBinding(DefaultParameterSetName = 'Control')]
    param(
        [Parameter(Mandatory)]
        [ValidatePattern('\A[a-f0-9]{32}\z')]
        [string] $Suffix,
        [Parameter(ParameterSetName = 'Control', Mandatory)]
        [ValidateSet('STATUS', 'STOP', IgnoreCase = $false)]
        [string] $Command,
        [Parameter(ParameterSetName = 'Pair', Mandatory)]
        [string] $GuestIP,
        [Parameter(ParameterSetName = 'Pair', Mandatory)]
        [string] $GuestID
    )
    $ErrorActionPreference = 'Stop'
    if (-not $IsWindows -or $Suffix -cnotmatch '\A[a-f0-9]{32}\z') {
        throw 'A local Windows migration peer is required.'
    }
    function Test-ObserverGuestAddress([string] $Address) {
        $ip = $null
        if (-not [Net.IPAddress]::TryParse($Address, [ref]$ip) -or
            $ip.AddressFamily -ne [Net.Sockets.AddressFamily]::InterNetwork -or
            $ip.ToString() -cne $Address) { return $false }
        $b = $ip.GetAddressBytes()
        return $b[0] -eq 100 -and $b[1] -ge 64 -and $b[1] -le 127
    }
    $pair = $PSCmdlet.ParameterSetName -eq 'Pair'
    if ($pair) {
        if (-not (Test-ObserverGuestAddress $GuestIP) -or $GuestID -cnotmatch '\A[a-zA-Z0-9_-]{1,100}\z') {
            throw 'Invalid guest identity.'
        }
        $line = "PAIR $GuestIP $GuestID"
    } else {
        $line = $Command
    }
    $options = [IO.Pipes.PipeOptions]::Asynchronous -bor [IO.Pipes.PipeOptions]::CurrentUserOnly
    $pipe = [IO.Pipes.NamedPipeClientStream]::new(
        '.', "observer-migration-$Suffix", [IO.Pipes.PipeDirection]::InOut,
        $options, [Security.Principal.TokenImpersonationLevel]::Identification
    )
    $timeout = [Threading.CancellationTokenSource]::new(11500)
    try {
        $pipe.Connect(3000)
        $out = [Text.Encoding]::ASCII.GetBytes($line + [char]10)
        $null = $pipe.WriteAsync($out, 0, $out.Length, $timeout.Token).GetAwaiter().GetResult()
        $buf = [byte[]]::new(160)
        $used = 0
        do {
            $n = $pipe.ReadAsync($buf, $used, $buf.Length - $used, $timeout.Token).GetAwaiter().GetResult()
            if ($n -le 0) { throw 'Incomplete reply.' }
            $used += $n
        } while ($used -lt $buf.Length -and $buf[$used - 1] -ne 10)
        if ($buf[$used - 1] -ne 10) { throw 'Missing line terminator.' }
        $reply = [Text.Encoding]::ASCII.GetString($buf, 0, $used - 1)
    } catch {
        throw 'The local migration peer did not reply correctly.'
    } finally {
        $pipe.Dispose()
        $timeout.Dispose()
    }
    if ($pair) {
        if ($reply -ceq 'NO') { throw 'Guest not confirmed online by the test peer.' }
        if ($reply -cmatch '\AOK ([.0-9]+) ([a-zA-Z0-9_-]{1,100})\z') {
            $ip, $id = $Matches[1], $Matches[2]
            if ((Test-ObserverGuestAddress $ip) -and $ip -cne $GuestIP -and $id -cne $GuestID) {
                return [pscustomobject]@{ IP = $ip; ID = $id }
            }
        }
    } elseif (($Command -ceq 'STATUS' -and $reply -cmatch '\AREADY [0-9]{1,2} [0-9]{1,2}\z') -or
              ($Command -ceq 'STOP' -and $reply -ceq 'STOPPED')) {
        return $reply
    }
    throw 'Unexpected migration peer reply.'
}
