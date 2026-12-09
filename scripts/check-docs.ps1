$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent $PSScriptRoot
$failed = $false

# 1. Verify PRD.md is the sole PRD file at repository root
$rootPrds = Get-ChildItem -Path $repoRoot -Filter '*PRD*.md' -File
if ($rootPrds.Count -ne 1 -or $rootPrds[0].Name -ne 'PRD.md') {
    Write-Error "Expected sole root PRD.md, found: $($rootPrds.Name -join ', ')"
    $failed = $true
}

# 2. Check all Markdown files for balanced fenced code blocks and Mermaid quote hygiene
$mdFiles = Get-ChildItem -Path $repoRoot -Recurse -Filter '*.md' -File |
    Where-Object { $_.FullName -notmatch '\\\.git\\' -and $_.FullName -notmatch '\\node_modules\\' }

foreach ($file in $mdFiles) {
    $lines = Get-Content -Path $file.FullName -Encoding UTF8
    $fenceCount = 0
    $inMermaid = $false
    $lineNo = 0

    foreach ($line in $lines) {
        $lineNo++
        if ($line -match '^\s*```') {
            $fenceCount++
            if (-not $inMermaid -and $line -match '^\s*```mermaid\s*$') {
                $inMermaid = $true
            }
            elseif ($inMermaid) {
                $inMermaid = $false
            }
            continue
        }

        if ($inMermaid) {
            # Ensure Mermaid node bracket labels with parentheses/brackets are quoted (excluding cylinder syntax [(...)])
            if ($line -match '\[[^"(\]][^"\]]*[（）()][^"\]]*\]') {
                Write-Warning "$($file.FullName):$lineNo has unquoted parentheses inside Mermaid [] label: $($line.Trim())"
            }
        }
    }

    if ($fenceCount % 2 -ne 0) {
        Write-Error "$($file.FullName) has unbalanced code fences ($fenceCount)"
        $failed = $true
    }
}

# 3. Verify stable PRD requirement IDs exist in root PRD.md
$prdLines = Get-Content -Path (Join-Path $repoRoot 'PRD.md') -Encoding UTF8
$missingIds = @()
for ($i = 1; $i -le 10; $i++) { $id = ('D{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 80; $i++) { $id = "T$i"; if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 34; $i++) { $id = ('AT{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }
for ($i = 1; $i -le 8; $i++) { $id = ('G{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s+")) { $missingIds += $id } }
for ($i = 1; $i -le 14; $i++) { $id = ('A{0:D2}' -f $i); if (-not ($prdLines -match "\|\s*$id\s*\|")) { $missingIds += $id } }

if ($missingIds.Count -gt 0) {
    Write-Error "PRD.md is missing expected stable IDs: $($missingIds -join ', ')"
    $failed = $true
}

if ($failed) {
    exit 1
}

Write-Output "Docs check passed: $($mdFiles.Count) markdown files verified, all PRD IDs intact."
