#Requires -Version 5.1
# Read-only QA for ADR-0120 and ADR-0126. No configuration, queue or
# authorization registry key is read. Only the bounded public Health record.
[CmdletBinding()]
param(
    [ValidateRange(0,600)][int]$WatchSeconds = 0,
    [switch]$CheckCrashLog,
    [switch]$SelfTest
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function ConvertTo-CollectorPulse([byte[]]$Record,[long]$ProcessNumber,[long]$Started,[long]$Now) {
    $bad = [pscustomobject]@{State='unverified';Ack=0L;Fresh=$false}
    if (!$Record -or $Record.Length -gt 1024 -or $ProcessNumber -le 0 -or $Started -le 0 -or $Started -gt $Now) {return $bad}
    # The Go writer produces exactly this compact object. No untrusted
    # property is printed, and unknown fields, repeated keys and overflows fail.
    $shape = '\A\{"PID":([1-9][0-9]{0,9}),"Health":\{"State":"(starting|checking-core|checking-feed|checking-receiver|waiting-vpn|pending|approved|reporting|buffering|retrying|rejected|invalid|stopping|stopped)","Updated":([1-9][0-9]{0,10}),"LastAck":(0|[1-9][0-9]{0,10}),"RetrySeconds":(0|[1-9][0-9]{0,2})\}\}\z'
    if ([Text.Encoding]::ASCII.GetString($Record) -cnotmatch $shape) {return $bad}
    $state = $Matches[2]
    $updated = [long]$Matches[3]
    $ack = [long]$Matches[4]
    $retry = [int]$Matches[5]
    if ([long]$Matches[1] -ne $ProcessNumber -or $updated -lt $Started -or $updated -gt $Now -or
        $ack -gt $updated -or ($ack -gt 0 -and $ack -lt $Started) -or $retry -gt 120 -or
        ($retry -ne 0 -and $state -notin @('checking-core','checking-feed','checking-receiver','waiting-vpn','retrying')) -or ($state -eq 'reporting' -and $ack -eq 0)) {return $bad}
    if ($Now-$updated -gt 60) {$bad.State='stale';return $bad}
    return [pscustomobject]@{State=$state;Ack=$ack;Fresh=$true}
}

function Read-BackgroundEvidence {
    if (![Environment]::Is64BitProcess) {throw 'requires 64-bit PowerShell'}
    $filter="Name='TailnetObserverCollector' OR Name='Tailscale'"
    $services=@(Get-CimInstance -ClassName Win32_Service -Filter $filter -Property Name,State,StartMode,StartName,PathName,ProcessId -OperationTimeoutSec 10)
    $vpn=@($services | Where-Object Name -eq 'Tailscale')
    $bg=@($services | Where-Object Name -eq 'TailnetObserverCollector')
    $view=[pscustomobject]@{
        Unix=[DateTimeOffset]::UtcNow.ToUnixTimeSeconds(); ProcessKey=''; VpnKey=''; VpnRunning=$false
        State='absent'; Automatic=$false; Fresh=$false; Ack=0L; SessionZero=$false
        DesktopCount=-1; AgentCount=-1; RemoteConnections=-1; BootToStart=-1; Started=0L
    }
    if ($vpn.Count -eq 1 -and $vpn[0].State -eq 'Running' -and $vpn[0].ProcessId -gt 0) {
        $view.VpnRunning=$true
        # A PID can be reused after a crash. Check the process generation too.
        $vpnNumber=[int]$vpn[0].ProcessId
        $process=@(Get-CimInstance -ClassName Win32_Process -Filter "ProcessId=$vpnNumber" -Property ProcessId,CreationDate -OperationTimeoutSec 10)
        if ($process.Count -eq 1 -and $null -ne $process[0].CreationDate) {
            $view.VpnKey=([string]$vpnNumber)+'-'+$process[0].CreationDate.ToUniversalTime().Ticks
        }
    }
    $processes=@(Get-CimInstance -ClassName Win32_Process -Filter "Name='Observer-Desktop.exe' OR Name='observer-agent-full.exe'" -Property Name,SessionId,ProcessId,CreationDate,ExecutablePath -OperationTimeoutSec 10)
    $view.DesktopCount=@($processes | Where-Object Name -eq 'Observer-Desktop.exe').Count
    $agents=@($processes | Where-Object Name -eq 'observer-agent-full.exe')
    $view.AgentCount=$agents.Count
    try {
        $port=[int](Get-ItemPropertyValue -LiteralPath 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp' -Name 'PortNumber')
        if ($port -ge 1 -and $port -le 65535) {
            $view.RemoteConnections=@(Get-CimInstance -Namespace 'root/StandardCimv2' -ClassName MSFT_NetTCPConnection -Filter "LocalPort=$port AND State=5" -Property State -OperationTimeoutSec 10).Count
        }
    } catch { $view.RemoteConnections=-1 }
    if ($bg.Count -eq 0) {return $view}
    $view.State='unverified'
    $expected=Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'Tailnet Observer Desktop\observer-agent-full.exe'
    if ($bg.Count -ne 1 -or $bg[0].StartName -ne 'NT SERVICE\TailnetObserverCollector' -or
        $bg[0].PathName -ne ('"'+$expected+'" full-service run') -or $bg[0].StartMode -notin @('Auto','Disabled')) {return $view}
    $view.Automatic=$bg[0].StartMode -eq 'Auto'
    if ($bg[0].State -eq 'Stopped') {$view.State='stopped';return $view}
    $agent=@($agents | Where-Object ProcessId -eq $bg[0].ProcessId)
    if ($bg[0].State -ne 'Running' -or $agent.Count -ne 1 -or $agent[0].SessionId -ne 0 -or $agent[0].ExecutablePath -ne $expected) {return $view}
    $started=[DateTimeOffset]::new($agent[0].CreationDate).ToUnixTimeSeconds()
    $boot=[DateTimeOffset]::new((Get-CimInstance -ClassName Win32_OperatingSystem -Property LastBootUpTime -OperationTimeoutSec 10).LastBootUpTime).ToUnixTimeSeconds()
    if ($started -lt $boot -or $boot -le 0) {return $view}
    $key=[Microsoft.Win32.Registry]::LocalMachine.OpenSubKey('SYSTEM\CurrentControlSet\Services\TailnetObserverCollector\Observer\Health',$false)
    if ($null -eq $key) {return $view}
    try {
        if ($key.GetValueKind('Record') -ne [Microsoft.Win32.RegistryValueKind]::Binary) {return $view}
        $raw=$key.GetValue('Record')
    } finally {$key.Dispose()}
    $after=@(Get-CimInstance -ClassName Win32_Service -Filter "Name='TailnetObserverCollector'" -Property ProcessId,State,PathName,StartName,StartMode -OperationTimeoutSec 10)
    if ($after.Count -ne 1 -or $after[0].State -ne 'Running' -or $after[0].ProcessId -ne $bg[0].ProcessId -or
        $after[0].PathName -ne $bg[0].PathName -or $after[0].StartName -ne $bg[0].StartName -or $after[0].StartMode -ne $bg[0].StartMode) {return $view}
    $again=@(Get-CimInstance -ClassName Win32_Process -Filter "ProcessId=$($bg[0].ProcessId)" -Property SessionId,CreationDate,ExecutablePath -OperationTimeoutSec 10)
    if ($again.Count -ne 1 -or $again[0].SessionId -ne 0 -or $again[0].ExecutablePath -ne $expected -or
        $again[0].CreationDate -ne $agent[0].CreationDate) {return $view}
    $view.SessionZero=$true
    $view.ProcessKey="$($bg[0].ProcessId)-$($agent[0].CreationDate.ToUniversalTime().Ticks)"
    $view.BootToStart=$started-$boot
    $view.Started=$started
    $view.Unix=[DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    $pulse=ConvertTo-CollectorPulse $raw $bg[0].ProcessId $started $view.Unix
    $view.Ack=$pulse.Ack
    $view.State=$pulse.State
    $view.Fresh=$pulse.Fresh
    return $view
}

# The optional query is confined to this service, event and observation
# period. Do not read event messages, accounts or process command lines.
function Get-CollectorCrashEvidence([object[]]$Samples,[scriptblock]$Read) {
    $last=$Samples[-1]
    $prior=@($Samples | Where-Object { $_.ProcessKey -and $_.ProcessKey -ne $last.ProcessKey })
    if (!$prior.Count -or !$last.ProcessKey -or $last.Started -le $prior[-1].Unix -or
        $last.Started -gt $last.Unix -or $Samples[0].Unix -le 0 -or $last.Unix-$Samples[0].Unix -gt 720) {return 'unverified'}
    $name='Tailnet Observer Background Collector'
    $filter=@{
        LogName='System'; ProviderName='Service Control Manager'; Id=7031; Data=$name
        StartTime=[DateTimeOffset]::FromUnixTimeSeconds($Samples[0].Unix).UtcDateTime
        EndTime=[DateTimeOffset]::FromUnixTimeSeconds($last.Unix+1).UtcDateTime
    }
    try {
        $events=@(& $Read $filter)
        if ($events.Count -eq 0) {return 'not-observed'}
        if ($events.Count -ne 1) {return 'ambiguous'}
        $e=$events[0]
        if ($e.Id -ne 7031 -or $e.LogName -cne 'System' -or $e.ProviderName -cne $filter.ProviderName -or
            $e.Properties[0].Value -cne $name -or $null -eq $e.TimeCreated) {return 'unverified'}
        $at=[DateTimeOffset]::new($e.TimeCreated).ToUnixTimeSeconds()
        if ($at -lt $prior[-1].Unix -or $at -ge $last.Started) {return 'outside-transition'}
        return 'matched'
    } catch {
        if ($_.FullyQualifiedErrorId -like 'NoMatchingEventsFound,*') {return 'not-observed'}
        return 'unavailable'
    }
}

function Get-BackgroundSummary([object[]]$Samples) {
    if (!$Samples) {throw 'empty observation'}
    $last=$Samples[-1]
    $lastInstance=''
    $lastVpn=''
    $advances=0
    $base=0L
    $restarts=0
    $reportingBeforeChange=$false
    $observedWindow=$true
    $noCompetitor=$true
    $steadyVpn=$true
    $solo=$true
    $continuous=$true
    $maxRdp=0
    $lastTime=0L
    foreach($s in $Samples){
        if (!$s.VpnRunning -or !$s.VpnKey -or ($lastVpn -and $lastVpn -ne $s.VpnKey)) {$steadyVpn=$false}
        $lastVpn=$s.VpnKey
        if ($s.DesktopCount -ne 0 -or $s.AgentCount -ne 1) {$solo=$false}
        if ($s.DesktopCount -ne 0 -or $s.AgentCount -notin @(0,1)) {$noCompetitor=$false}
        if ($s.RemoteConnections -lt 0) {$maxRdp=-1}
        elseif ($maxRdp -ge 0) {$maxRdp=[Math]::Max($maxRdp,[int]$s.RemoteConnections)}
        if ($s.ProcessKey -and $lastInstance -and $s.ProcessKey -ne $lastInstance) {
            $restarts++
            $base=0L
            $advances=0
        }
        if ($s.ProcessKey) {$lastInstance=$s.ProcessKey}
        if ($s.Unix -lt $lastTime -or ($lastTime -gt 0 -and $s.Unix-$lastTime -gt 60)) {
            $continuous=$false; $observedWindow=$false
        }
        $lastTime=$s.Unix
        if (!$s.Automatic -or !$s.SessionZero -or !$s.ProcessKey -or !$s.Fresh -or $s.State -ne 'reporting' -or
            $s.DesktopCount -ne 0 -or $s.AgentCount -ne 1 -or $s.Ack -le 0 -or $s.Ack -gt $s.Unix -or $s.Ack -lt $base) {
            $base=0L; $advances=0; $continuous=$false
            continue
        }
        if ($base -gt 0 -and $s.Ack -gt $base) {$advances++}
        if ($restarts -eq 0 -and $advances -ge 1) {$reportingBeforeChange=$true}
        $base=$s.Ack
    }
    $states=@('absent','unverified','stale','starting','checking-core','checking-feed','checking-receiver','waiting-vpn','pending','approved','reporting','buffering','retrying','rejected','invalid','stopping','stopped')
    if ($states -cnotcontains $last.State) {throw 'unknown stage'}
    [pscustomobject]@{
        service=$last.State
        automatic=[bool]$last.Automatic
        sessionZero=[bool]$last.SessionZero
        freshHeartbeat=[bool]$last.Fresh
        samples=$Samples.Count
        vpnRunning=[bool]$last.VpnRunning
        sameVpnProcess=($Samples.Count -gt 1 -and $steadyVpn)
        oneAgentNoDesktop=$solo
        localAckAdvances=$advances
        observedInstanceChanges=$restarts
        bootToCurrentInstanceSeconds=[long]$last.BootToStart
        # A process change may be deliberate. Evidence for why it stopped
        # and which batches were stored must come from separate records.
        reportingAfterInstanceChange=($reportingBeforeChange -and $observedWindow -and $noCompetitor -and
            $steadyVpn -and $restarts -eq 1 -and $advances -ge 3 -and $last.State -eq 'reporting')
        continuouslyReporting=($continuous -and $advances -ge 3 -and $restarts -eq 0 -and $steadyVpn -and $solo)
        maxEstablishedRdp=$maxRdp
        crashEvent='not-checked'
        receiverEvidence='required-separately'
    }
}

if ($SelfTest) {
    $record='{"PID":14,"Health":{"State":"reporting","Updated":123,"LastAck":120,"RetrySeconds":0}}'
    $p=ConvertTo-CollectorPulse ([Text.Encoding]::UTF8.GetBytes($record)) 14 110 140
    if (!$p.Fresh -or $p.Ack -ne 120) {throw 'valid observation rejected'}
    foreach($stage in @('checking-core','checking-feed','checking-receiver')) {
        $pending=$record.Replace('reporting',$stage).Replace('"LastAck":120','"LastAck":0').Replace('"RetrySeconds":0','"RetrySeconds":120')
        $check=ConvertTo-CollectorPulse ([Text.Encoding]::UTF8.GetBytes($pending)) 14 110 140
        if (!$check.Fresh -or $check.State -cne $stage -or $check.Ack -ne 0) {throw 'startup stage misreported'}
        if ((ConvertTo-CollectorPulse ([Text.Encoding]::UTF8.GetBytes($pending.Replace('120','121'))) 14 110 140).Fresh) {throw 'invalid stage backoff accepted'}
    }
    foreach($bad in @($record.Replace('14,','15,'),$record.Replace('123','150'),$record.Replace('120','0'),$record.Replace('120','109'),$record.Replace('123','109'),$record.Replace('reporting','unknown'),$record.Replace('"PID"', '"Extra":0,"PID"'),$record.Replace('Seconds":0','Seconds":2'))){
        if ((ConvertTo-CollectorPulse ([Text.Encoding]::UTF8.GetBytes($bad)) 14 110 140).Fresh) {throw 'malformed observation accepted'}
    }
    if ((ConvertTo-CollectorPulse ([Text.Encoding]::UTF8.GetBytes($record)) 14 110 184).State -ne 'stale') {throw 'stale accepted'}
    $examples=@(1..4 | ForEach-Object {
        [pscustomobject]@{State='reporting';Unix=150+30*$_;Ack=140+30*$_;ProcessKey='simulated';VpnKey='test';SessionZero=$true;Automatic=$true;Fresh=$true;VpnRunning=$true;AgentCount=1;DesktopCount=0;RemoteConnections=0;BootToStart=15;Started=150L}
    })
    if (!(Get-BackgroundSummary $examples).continuouslyReporting) {throw 'progress not observed'}
    if ((Get-BackgroundSummary @($examples[0])).sameVpnProcess) {throw 'single snapshot cannot establish continuity'}
    foreach($pair in @(@('Ack',200),@('Unix',500),@('Unix',120),@('Fresh',$false),@('VpnKey','other'),@('Automatic',$false),@('ProcessKey','new'),@('DesktopCount',1),@('AgentCount',2),@('SessionZero',$false),@('State','pending'))){
        $attr=$pair[0];$orig=$examples[2].$attr
        $examples[2].$attr=$pair[1]
        if ((Get-BackgroundSummary $examples).continuouslyReporting) {throw 'false positive'}
        $examples[2].$attr=$orig
    }
    $examples[3].ProcessKey='new'
    $examples[2].RemoteConnections=-1
    $summary=Get-BackgroundSummary $examples
    if ($summary.observedInstanceChanges -ne 1 -or $summary.localAckAdvances -ne 0 -or $summary.maxEstablishedRdp -ne -1) {throw 'reset tracking'}
    if (($summary | ConvertTo-Json -Compress) -match 'simulated|VpnKey|ProcessKey|PID|user|path') {throw 'disclosure'}
    $samples=@(1..7 | ForEach-Object {
        $s=$examples[0].PSObject.Copy()
        $s.Unix=200+30*$_
        $s.Ack=$s.Unix-1
        if ($_ -ge 4) {$s.ProcessKey='restarted';$s.BootToStart=105;$s.Started=300L}
        $s
    })
    $samples[2].ProcessKey=''
    $samples[2].State='stopped'
    $samples[2].AgentCount=0
    $restored=Get-BackgroundSummary $samples
    if (!$restored.reportingAfterInstanceChange -or $restored.continuouslyReporting -or $restored.bootToCurrentInstanceSeconds -ne 105) {throw 'restart not observed'}
    $event=[pscustomobject]@{Id=7031;ProviderName='Service Control Manager';LogName='System';Properties=@([pscustomobject]@{Value='Tailnet Observer Background Collector'});TimeCreated=[DateTimeOffset]::FromUnixTimeSeconds(280).UtcDateTime}
    $mock={
        param($filter)
        if ($filter.Count -ne 6 -or $filter.Id -ne 7031 -or $filter.LogName -cne 'System' -or $filter.ProviderName -cne 'Service Control Manager' -or $filter.Data -cne 'Tailnet Observer Background Collector' -or
            $filter.StartTime -ne [DateTimeOffset]::FromUnixTimeSeconds(230).UtcDateTime -or $filter.EndTime -ne [DateTimeOffset]::FromUnixTimeSeconds(411).UtcDateTime) {throw 'unexpected filter'}
        $event
    }
    if ((Get-CollectorCrashEvidence $samples $mock) -ne 'matched') {throw 'event correlation'}
    if ((Get-CollectorCrashEvidence $samples {throw 'test unavailable'}) -ne 'unavailable' -or
        (Get-CollectorCrashEvidence $samples {}) -ne 'not-observed' -or
        (Get-CollectorCrashEvidence $samples {$event;$event}) -ne 'ambiguous') {throw 'event error handling'}
    foreach ($badAt in @(240,300,310)) {
        $event.TimeCreated=[DateTimeOffset]::FromUnixTimeSeconds($badAt).UtcDateTime
        if ((Get-CollectorCrashEvidence $samples $mock) -ne 'outside-transition') {throw 'event window'}
    }
    $event.TimeCreated=[DateTimeOffset]::FromUnixTimeSeconds(280).UtcDateTime
    $event.Properties[0].Value='other'
    if ((Get-CollectorCrashEvidence $samples $mock) -ne 'unverified') {throw 'wrong event'}
    if ((Get-BackgroundSummary $samples[0..5]).reportingAfterInstanceChange) {throw 'too few new acknowledgements'}
    foreach ($pair in @(@(0,'Fresh',$false),@(1,'Ack',229),@(2,'DesktopCount',1),@(2,'AgentCount',2),@(3,'ProcessKey','third'),@(4,'State','retrying'),@(4,'Unix',500),@(4,'VpnKey','other'),@(5,'SessionZero',$false),@(6,'Ack',9999))){
        $i=$pair[0];$attr=$pair[1];$orig=$samples[$i].$attr
        $samples[$i].$attr=$pair[2]
        if ((Get-BackgroundSummary $samples).reportingAfterInstanceChange) {throw 'false recovery'}
        $samples[$i].$attr=$orig
    }
    if (($restored | ConvertTo-Json -Compress) -match 'simulated|restarted|VpnKey|ProcessKey|PID|user|path') {throw 'disclosure'}
    'PASS: bounded public pulse, continuity, restart and redaction checks'
    return
}

try {
    $timer=[Diagnostics.Stopwatch]::StartNew()
    $samples=[Collections.Generic.List[object]]::new()
    do {
        $samples.Add((Read-BackgroundEvidence))
        if ($timer.Elapsed.TotalSeconds -ge $WatchSeconds) {break}
        Start-Sleep -Milliseconds ([int][Math]::Min(5000,[Math]::Max(1,1000*($WatchSeconds-$timer.Elapsed.TotalSeconds))))
    } while ($samples.Count -lt 125)
    $summary=Get-BackgroundSummary $samples.ToArray()
    if ($CheckCrashLog -and $summary.reportingAfterInstanceChange) {
        $summary.crashEvent=Get-CollectorCrashEvidence $samples.ToArray() {
            param($filter)
            Get-WinEvent -FilterHashtable $filter -MaxEvents 2 -ErrorAction Stop
        }
    }
    $summary | ConvertTo-Json -Compress
} catch {
    Write-Output '{"service":"unavailable","receiverEvidence":"required-separately"}'
    exit 1
}
