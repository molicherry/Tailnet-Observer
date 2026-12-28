#requires -Version 7.2
# Synthetic members exercise the packager check before an inventory exists.
# No JDK, SDK, Android device or signing identity is needed.
. (Join-Path $PSScriptRoot 'dev-tools.ps1')

$members = [ordered]@{
    'lib/arm64-v8a/libobserver.so' = 'libobserver.so'
    'classes.dex'                  = 'dex/classes.dex'
    'assets/licenses.txt'          = 'assets/licenses.txt'
}
$work = New-AndroidDirectory ('review-payload-' + [Guid]::NewGuid().ToString('N'))
try {
    foreach ($part in 'dex', 'assets') {
        $null = [IO.Directory]::CreateDirectory((Join-Path $work $part))
    }
    foreach ($entry in $members.Keys) {
        [IO.File]::WriteAllBytes((Join-Path $work $members[$entry]), [Text.Encoding]::UTF8.GetBytes($entry))
    }
    $checked = 0
    foreach ($change in 'none', 'missing', 'duplicate', 'truncated', 'substitute') {
        foreach ($target in $members.Keys) {
            $case = Join-Path $work ('fixture-' + $checked + '.zip')
            $archive = [IO.Compression.ZipFile]::Open($case, [IO.Compression.ZipArchiveMode]::Create)
            try {
                foreach ($entry in $members.Keys) {
                    $file = Join-Path $work $members[$entry]
                    if ($entry -cne $target -or $change -eq 'none') {
                        Add-AndroidFile $archive $entry $file
                    } elseif ($change -eq 'duplicate') {
                        Add-AndroidFile $archive $entry $file
                        Add-AndroidFile $archive $entry $file
                    } elseif ($change -ne 'missing') {
                        $buf = [IO.File]::ReadAllBytes($file)
                        if ($change -eq 'truncated') {
                            $buf = [byte[]]$buf[1..($buf.Length-1)]
                        } else {
                            $buf[0] = $buf[0] -bxor 1
                        }
                        $stream = [IO.MemoryStream]::new($buf)
                        try { Add-AndroidEntry $archive $entry $stream $true } finally { $stream.Dispose() }
                    }
                }
            } finally { $archive.Dispose() }
            $expected = switch ($change) {
                'none'       { '' }
                'substitute' { "Android Full member differs from build: $target" }
                default      { "Unexpected Android Full member: $target" }
            }
            $actual = ''
            try { Assert-AndroidFullPayload $case $work } catch { $actual = $_.Exception.Message }
            if ($actual -cne $expected) { throw "Unexpected result for $change $target" }
            $checked++
            if ($change -eq 'none') { break }
        }
    }
    if ($checked -ne 13) { throw 'Incomplete Android packaging check' }
    'Android Full package binding passed the control and 12 negative cases'
} finally {
    # Remove only our own named fixtures. Any unexpected file stops cleanup.
    for ($i = 0; $i -lt 13; $i++) {
        [IO.File]::Delete((Join-Path $work ('fixture-' + $i + '.zip')))
    }
    foreach ($member in $members.Values) { [IO.File]::Delete((Join-Path $work $member)) }
    foreach ($part in 'dex', 'assets') {
        $dir = Join-Path $work $part
        if ([IO.Directory]::Exists($dir)) { [IO.Directory]::Delete($dir, $false) }
    }
    [IO.Directory]::Delete($work, $false)
}
