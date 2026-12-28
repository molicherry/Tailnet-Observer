$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent $PSScriptRoot
$failed = $false

# 1. Verify PRD.md is the sole PRD file at repository root
$rootPrds = Get-ChildItem -Path $repoRoot -Filter '*PRD*.md' -File
if ($rootPrds.Count -ne 1 -or $rootPrds[0].Name -ne 'PRD.md') {
    Write-Error "Expected sole root PRD.md, found: $($rootPrds.Name -join ', ')"
    $failed = $true
}

# 2. Check all Markdown files for balanced fences, Mermaid hygiene, and broken relative links
# Avoid traversing local toolchains and module caches in the ignored root build/ tree.
$mdFiles = Get-ChildItem -LiteralPath $repoRoot |
    Where-Object { $_.Name -ne 'build' } |
    ForEach-Object {
        if ($_.PSIsContainer) { Get-ChildItem -LiteralPath $_.FullName -Recurse -Filter '*.md' -File }
        elseif ($_.Extension -eq '.md') { $_ }
    } |
    Where-Object { $_.FullName -notmatch '\\\.git\\' -and $_.FullName -notmatch '\\node_modules\\' -and $_.FullName -notmatch '\\upstream\\[^\\]+\\src\\' }

$linkRegex = [regex]'\[[^\]]+\]\(([^)\s]+)(?:\s+"[^"]*")?\)'
$inlineCodeRegex = [regex]'`[^`]*`'

foreach ($file in $mdFiles) {
    $lines = Get-Content -Path $file.FullName -Encoding UTF8
    $fenceCount = 0
    $inFence = $false
    $inMermaid = $false
    $lineNo = 0

    foreach ($line in $lines) {
        $lineNo++
        if ($line -match '^\s*```') {
            $fenceCount++
            $inFence = -not $inFence
            if ($inFence -and $line -match '^\s*```mermaid\s*$') {
                $inMermaid = $true
            }
            elseif (-not $inFence) {
                $inMermaid = $false
            }
            continue
        }

        if ($inMermaid) {
            if ($line -match '\[[^"(\]][^"\]]*[（）()][^"\]]*\]') {
                Write-Warning "$($file.FullName):$lineNo has unquoted parentheses inside Mermaid [] label: $($line.Trim())"
            }
            continue
        }

        if ($inFence) {
            continue
        }

        # Blank out inline code spans before scanning Markdown links, but keep a
        # placeholder: replacing with '' turns [\`x\`](path) into [](path), which the
        # link regex then skips, silently exempting every backtick-labelled link.
        $cleanLine = $inlineCodeRegex.Replace($line, 'CODE')
        foreach ($match in $linkRegex.Matches($cleanLine)) {
            $rawTarget = $match.Groups[1].Value.Trim('<', '>')
            if ([string]::IsNullOrWhiteSpace($rawTarget)) { continue }
            if ($rawTarget -match '^(https?://|mailto:|#)') { continue }

            $targetPathOnly = ($rawTarget -split '#', 2)[0]
            if ([string]::IsNullOrWhiteSpace($targetPathOnly)) { continue }

            $resolved = Join-Path $file.DirectoryName $targetPathOnly
            if (-not (Test-Path -Path $resolved)) {
                Write-Error "$($file.FullName):$lineNo has broken relative link '$rawTarget' (resolved: $resolved)"
                $failed = $true
            }
        }
    }

    if ($fenceCount % 2 -ne 0) {
        Write-Error "$($file.FullName) has unbalanced code fences ($fenceCount)"
        $failed = $true
    }
}

# 3. Verify bilingual key-doc pairs exist and link to each other
$bilingualDocs = @('README.md', 'CONTRIBUTING.md', 'SECURITY.md', 'CHANGELOG.md', 'COMPATIBILITY.md', 'UPGRADE.md')
foreach ($doc in $bilingualDocs) {
    $enPath = Join-Path $repoRoot $doc
    $zhPath = Join-Path $repoRoot (Join-Path 'docs\zh-CN' $doc)

    if (-not (Test-Path -Path $enPath)) {
        Write-Error "Missing root English doc: $enPath"
        $failed = $true
        continue
    }
    if (-not (Test-Path -Path $zhPath)) {
        Write-Error "Missing Chinese counterpart: $zhPath"
        $failed = $true
        continue
    }

    $enText = Get-Content -Path $enPath -Raw -Encoding UTF8
    $zhText = Get-Content -Path $zhPath -Raw -Encoding UTF8

    if ($enText -notmatch [regex]::Escape("docs/zh-CN/$doc")) {
        Write-Error "$enPath does not link to Chinese counterpart docs/zh-CN/$doc"
        $failed = $true
    }
    if ($zhText -notmatch [regex]::Escape("../../$doc")) {
        Write-Error "$zhPath does not link back to English counterpart ../../$doc"
        $failed = $true
    }
}

# 4. Verify stable PRD requirement IDs exist in root PRD.md
$prdLines = Get-Content -Path (Join-Path $repoRoot 'PRD.md') -Encoding UTF8
$missingIds = @()
for ($i = 1; $i -le 10; $i++) { $id = ('D{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 81; $i++) { $id = "T$i"; if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 35; $i++) { $id = ('AT{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 8; $i++) { $id = ('G{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s+")) { $missingIds += $id } }
for ($i = 1; $i -le 14; $i++) { $id = ('A{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }

if ($missingIds.Count -gt 0) {
    Write-Error "PRD.md is missing expected stable IDs: $($missingIds -join ', ')"
    $failed = $true
}

if ($failed) {
    exit 1
}

Write-Output "Docs check passed: $($mdFiles.Count) markdown files verified (fences, relative links, bilingual pairs, and PRD IDs intact)."
