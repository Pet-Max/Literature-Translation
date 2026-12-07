# Verify THIRD_PARTY_NOTICES.txt structure, per-section normalized body SHA-256, and
# audit metadata against audit-manifest.json and exclusions.json.
# Usage examples:
#   Staged mode (verify an already-staged release directory):
#     scripts\verify-notices.ps1 -StageDirectory build\package\Literature-Translation -AuditDirectory build\package\audit -ExpectedStagedFiles "licenses/LICENSE,licenses/THIRD_PARTY_NOTICES.txt,Literature-Translation.exe,typst/typst.exe"
#   Standalone mode (build/reuse binary, run collect-notices.ps1, verify, then clean temp files):
#     scripts\verify-notices.ps1 -Offline -TypstBinary build\tools\typst.exe
param(
    [string]$Binary = '',
    [string]$TypstBinary = '',
    [string]$StageDirectory = '',
    [string]$AuditDirectory = '',
    [string]$NoticeRelativePath = 'licenses/THIRD_PARTY_NOTICES.txt',
    [string]$ExpectedStagedFiles = 'licenses/THIRD_PARTY_NOTICES.txt',
    [switch]$Offline,
    [string]$GoExecutable = 'go'
)
$ErrorActionPreference = 'Stop'
Import-Module Microsoft.PowerShell.Utility -Force -ErrorAction Stop

$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$collectScript = Join-Path $PSScriptRoot 'collect-notices.ps1'
$utf8NoBom = [Text.UTF8Encoding]::new($false)
$utf8Strict = [Text.UTF8Encoding]::new($false, $true)
$auditMarkerName = '.literature-notices-audit-marker'
$auditMarkerContent = 'literature-translation-notices-audit-v1'

# Keep normalization identical to Get-NormalizedTextHash in scripts/collect-notices.ps1.
function Get-NormalizedTextHash([string]$Text) {
    $lines = ($Text -replace "`r`n", "`n" -replace "`r", "`n") -split "`n"
    $trimmed = foreach ($line in $lines) { $line.TrimEnd() }
    $norm = ($trimmed -join "`n").Trim()
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $hashBytes = $sha.ComputeHash($utf8NoBom.GetBytes($norm))
        return ([BitConverter]::ToString($hashBytes)).Replace('-', '').ToLowerInvariant()
    } finally {
        $sha.Dispose()
    }
}

function Resolve-SafeRelativePath([string]$RelPath, [string]$ContextLabel) {
    if ([string]::IsNullOrWhiteSpace($RelPath)) {
        throw "$ContextLabel path must not be empty."
    }
    $norm = ($RelPath -replace '\\', '/').Trim('/')
    if ([string]::IsNullOrWhiteSpace($norm) -or
        $RelPath.StartsWith('/') -or $RelPath.StartsWith('\') -or
        $norm.Contains(':') -or [IO.Path]::IsPathRooted($RelPath)) {
        throw "Unsafe relative path for $ContextLabel`: '$RelPath'"
    }
    $parts = $norm -split '/'
    foreach ($seg in $parts) {
        if ([string]::IsNullOrWhiteSpace($seg) -or $seg -eq '.' -or $seg -eq '..') {
            throw "Invalid relative segment in $ContextLabel`: '$RelPath'"
        }
    }
    return ($parts -join '/')
}

$noticeRelNorm = Resolve-SafeRelativePath -RelPath $NoticeRelativePath -ContextLabel 'NoticeRelativePath'
if (([IO.Path]::GetFileName($noticeRelNorm)) -cne 'THIRD_PARTY_NOTICES.txt') {
    throw "NoticeRelativePath leaf must be 'THIRD_PARTY_NOTICES.txt', got '$noticeRelNorm'"
}
if (-not $PSBoundParameters.ContainsKey('ExpectedStagedFiles')) {
    $ExpectedStagedFiles = $noticeRelNorm
}

$previousEnv = @{}
if ($Offline) {
    foreach ($name in @('GOTOOLCHAIN', 'GOPROXY', 'GOSUMDB', 'GOWORK')) {
        $previousEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    }
}

$tmpRoot = ''
try {
    if ($Offline) {
        $env:GOTOOLCHAIN = 'local'
        $env:GOPROXY = 'off'
        $env:GOSUMDB = 'off'
        $env:GOWORK = 'off'
    }

    $stagedMode = ![string]::IsNullOrWhiteSpace($StageDirectory)
    if ($stagedMode) {
        if ([string]::IsNullOrWhiteSpace($AuditDirectory)) {
            throw 'AuditDirectory is required when verifying an existing StageDirectory.'
        }
        $stageDir = (Resolve-Path -LiteralPath $StageDirectory).Path.TrimEnd('\', '/')
        $auditDir = (Resolve-Path -LiteralPath $AuditDirectory).Path.TrimEnd('\', '/')
    } else {
        if (!(Test-Path -LiteralPath $collectScript -PathType Leaf)) {
            throw "collect-notices.ps1 not found: $collectScript"
        }
        $tmpRoot = Join-Path ([IO.Path]::GetTempPath()) ("lit-notice-verify-$PID-" + [Guid]::NewGuid().ToString('N').Substring(0, 8))
        $stageDir = Join-Path $tmpRoot 'stage'
        $auditDir = Join-Path $tmpRoot 'audit'
        [void](New-Item -ItemType Directory -Force -Path $stageDir)

        $targetBinary = $Binary
        if ([string]::IsNullOrWhiteSpace($targetBinary)) {
            $targetBinary = Join-Path $tmpRoot 'Literature-Translation.exe'
            Push-Location $repoRoot
            try {
                & $GoExecutable build -trimpath -tags desktop,production -ldflags "-H windowsgui" -o $targetBinary .
                if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
            } finally {
                Pop-Location
            }
        } else {
            $targetBinary = (Resolve-Path -LiteralPath $targetBinary).Path
        }

        $requireSidecars = $false
        $srcManifestPath = Join-Path $repoRoot 'third_party\notices\manifest.json'
        if (![string]::IsNullOrWhiteSpace($TypstBinary)) {
            $typstSrc = (Resolve-Path -LiteralPath $TypstBinary).Path
            $srcManifestPreview = [IO.File]::ReadAllText($srcManifestPath, $utf8Strict) | ConvertFrom-Json
            $typstEntry = @($srcManifestPreview.bundled_notices | Where-Object { $null -ne $_.guard_staged_file -and [string]$_.guard_staged_file.name -ceq 'typst.exe' } | Select-Object -First 1)
            $typstRelRaw = if ($typstEntry.Count -eq 1 -and $null -ne $typstEntry[0].guard_staged_file.PSObject.Properties['staged_path'] -and ![string]::IsNullOrWhiteSpace([string]$typstEntry[0].guard_staged_file.staged_path)) {
                [string]$typstEntry[0].guard_staged_file.staged_path
            } else {
                'typst/typst.exe'
            }
            $typstRel = Resolve-SafeRelativePath -RelPath $typstRelRaw -ContextLabel 'typst.exe staged_path'
            $typstDst = Join-Path $stageDir ($typstRel.Replace('/', '\'))
            [void](New-Item -ItemType Directory -Force -Path (Split-Path -Parent $typstDst))
            Copy-Item -LiteralPath $typstSrc -Destination $typstDst -Force
            $requireSidecars = $true
        }

        if ($requireSidecars) {
            if (-not $PSBoundParameters.ContainsKey('ExpectedStagedFiles')) {
                $ExpectedStagedFiles = "$noticeRelNorm,$typstRel"
            }
            & $collectScript -Binary $targetBinary -OutputDirectory $stageDir -AuditDirectory $auditDir -GoExecutable $GoExecutable -NoticeRelativePath $noticeRelNorm -RequireStagedSidecars
        } else {
            & $collectScript -Binary $targetBinary -OutputDirectory $stageDir -AuditDirectory $auditDir -GoExecutable $GoExecutable -NoticeRelativePath $noticeRelNorm
        }
        if ($LASTEXITCODE -ne 0) { throw "collect-notices.ps1 failed with exit code $LASTEXITCODE" }
    }

    # 1. Verify exact staged layout (files only including hidden; ignore parent folders such as licenses/ and typst/).
    $expectedList = @($ExpectedStagedFiles -split ',' | ForEach-Object { ($_.Trim() -replace '\\', '/') } | Where-Object { $_ -ne '' } | Sort-Object)
    $stagedItems = @(Get-ChildItem -LiteralPath $stageDir -Recurse -Force -File | ForEach-Object {
        $_.FullName.Substring($stageDir.Length).TrimStart('\', '/').Replace('\', '/')
    } | Sort-Object)
    if (($stagedItems -join '|') -cne ($expectedList -join '|')) {
        throw ("Unexpected staged payload: expected [" + ($expectedList -join ', ') + "], got [" + ($stagedItems -join ', ') + "]")
    }

    # 2. Verify audit directory ownership marker and audit JSON metadata.
    $markerPath = Join-Path $auditDir $auditMarkerName
    if (!(Test-Path -LiteralPath $markerPath -PathType Leaf)) {
        throw "Audit directory ownership marker missing: $markerPath"
    }
    if (([IO.File]::ReadAllText($markerPath, $utf8NoBom)).Trim() -cne $auditMarkerContent) {
        throw "Audit directory ownership marker content invalid: $markerPath"
    }

    $auditManifestPath = Join-Path $auditDir 'audit-manifest.json'
    $exclusionsPath = Join-Path $auditDir 'exclusions.json'
    $auditManifest = [IO.File]::ReadAllText($auditManifestPath, $utf8Strict) | ConvertFrom-Json
    $exclusions = [IO.File]::ReadAllText($exclusionsPath, $utf8Strict) | ConvertFrom-Json
    $manifestEntries = if ($null -eq $auditManifest.entries) { @() } else { @($auditManifest.entries) }
    $exclCount = if ($null -eq $exclusions) { 0 } else { @($exclusions).Count }
    if ($manifestEntries.Count -eq 0) {
        throw 'audit-manifest.json contains zero entries'
    }
    if ([int]$auditManifest.unique_verbatim_notice_sections -le 0) {
        throw 'audit-manifest.json reports zero verbatim notice sections'
    }
    if ($exclCount -ne [int]$auditManifest.excluded_go_module_files_count) {
        throw "exclusions.json count ($exclCount) does not match audit-manifest.json ($($auditManifest.excluded_go_module_files_count))"
    }

    # 3. Read THIRD_PARTY_NOTICES.txt with strict UTF-8 & basic hygiene checks.
    $noticePath = Join-Path $stageDir ($noticeRelNorm.Replace('/', '\'))
    if (!(Test-Path -LiteralPath $noticePath -PathType Leaf)) {
        throw "Notice file missing at staged path: $noticePath"
    }
    if ($null -ne $auditManifest.PSObject.Properties['third_party_notices_path'] -and ![string]::IsNullOrWhiteSpace([string]$auditManifest.third_party_notices_path)) {
        $auditNoticeRel = Resolve-SafeRelativePath -RelPath ([string]$auditManifest.third_party_notices_path) -ContextLabel 'audit-manifest third_party_notices_path'
        if ($auditNoticeRel -cne $noticeRelNorm) {
            throw "audit-manifest third_party_notices_path ('$auditNoticeRel') does not match expected '$noticeRelNorm'."
        }
    }
    $bytes = [IO.File]::ReadAllBytes($noticePath)
    if ($bytes.Length -eq 0) { throw 'THIRD_PARTY_NOTICES.txt is empty' }
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) {
        throw 'THIRD_PARTY_NOTICES.txt must be UTF-8 without BOM'
    }
    $text = $utf8Strict.GetString($bytes)
    if ($text.Contains([char]0xFFFD)) {
        throw 'THIRD_PARTY_NOTICES.txt contains Unicode replacement characters'
    }
    foreach ($forbidden in @('Nunito', 'sansoxygen', 'pkg/templates/', 'cmd/wails/internal/template')) {
        if ($text.IndexOf($forbidden, [StringComparison]::OrdinalIgnoreCase) -ge 0) {
            throw "Unexpected excluded template notice content found: $forbidden"
        }
    }

    # 4. Parse Section 1 (index) and Section 2 (verbatim sections) directly from THIRD_PARTY_NOTICES.txt.
    $lines = ($text -replace "`r`n", "`n" -replace "`r", "`n") -split "`n"
    $sec1Idx = -1
    $sec2Idx = -1
    for ($i = 0; $i -lt $lines.Count; $i++) {
        if ($lines[$i] -ceq 'SECTION 1: COMPONENT INDEX') {
            if ($sec1Idx -ge 0) { throw 'Duplicate SECTION 1 marker in THIRD_PARTY_NOTICES.txt' }
            $sec1Idx = $i
        } elseif ($lines[$i] -ceq 'SECTION 2: VERBATIM LICENSE AND NOTICE TEXTS') {
            if ($sec2Idx -ge 0) { throw 'Duplicate SECTION 2 marker in THIRD_PARTY_NOTICES.txt' }
            $sec2Idx = $i
        }
    }
    if ($sec1Idx -lt 0 -or $sec2Idx -le $sec1Idx) {
        throw 'Missing or misordered SECTION 1 / SECTION 2 markers in THIRD_PARTY_NOTICES.txt'
    }

    # Parse Section 1 index entries.
    $indexRefs = [Collections.Generic.List[object]]::new()
    for ($i = $sec1Idx + 1; $i -lt $sec2Idx; $i++) {
        if ($lines[$i] -cmatch '^\s{2}\[(NOTICE-\d+)\]\s+(.+)$') {
            [void]$indexRefs.Add([pscustomobject]@{
                ref = $Matches[1]
                line = $Matches[2]
            })
        }
    }
    if ($indexRefs.Count -ne $manifestEntries.Count) {
        throw "Section 1 index count ($($indexRefs.Count)) does not match audit-manifest entries ($($manifestEntries.Count))."
    }
    for ($i = 0; $i -lt $manifestEntries.Count; $i++) {
        $me = $manifestEntries[$i]
        $ir = $indexRefs[$i]
        if ($ir.ref -cne [string]$me.notice_ref) {
            throw "Section 1 entry #$($i + 1) references '$($ir.ref)' but audit-manifest expects '$($me.notice_ref)' for '$($me.component)'."
        }
        if ($ir.line.IndexOf([string]$me.component, [StringComparison]::Ordinal) -lt 0) {
            throw "Section 1 entry #$($i + 1) does not mention expected component '$($me.component)'."
        }
    }

    # Parse Section 2 verbatim notice headers & bodies.
    $banner = '================================================================================'
    $sectionHeaders = [Collections.Generic.List[object]]::new()
    for ($i = $sec2Idx + 1; $i -lt $lines.Count - 2; $i++) {
        if ($lines[$i] -ceq $banner -and $lines[$i + 1] -cmatch '^\[(NOTICE-\d+)\] Applies verbatim to:$') {
            $refId = $Matches[1]
            $applies = [Collections.Generic.List[string]]::new()
            $closeIdx = -1
            for ($j = $i + 2; $j -lt $lines.Count; $j++) {
                if ($lines[$j] -ceq $banner) {
                    $closeIdx = $j
                    break
                }
                if ($lines[$j] -cmatch '^\s{2}-\s+(.+)$') {
                    [void]$applies.Add($Matches[1])
                } else {
                    throw "Malformed header line inside section $refId at line $($j + 1): $($lines[$j])"
                }
            }
            if ($closeIdx -lt 0 -or $applies.Count -eq 0) {
                throw "Incomplete section banner for $refId starting at line $($i + 1)."
            }
            [void]$sectionHeaders.Add([pscustomobject]@{
                ref = $refId
                startLine = $i
                bodyStart = $closeIdx + 1
                applies = $applies
            })
            $i = $closeIdx
        }
    }

    $expectedSectionCount = [int]$auditManifest.unique_verbatim_notice_sections
    if ($sectionHeaders.Count -ne $expectedSectionCount) {
        throw "Section 2 verbatim section count ($($sectionHeaders.Count)) does not match audit-manifest ($expectedSectionCount)."
    }

    $parsedSections = @{}
    for ($s = 0; $s -lt $sectionHeaders.Count; $s++) {
        $hdr = $sectionHeaders[$s]
        $expectedRef = ('NOTICE-{0:D2}' -f ($s + 1))
        if ($hdr.ref -cne $expectedRef) {
            throw "Section 2 numbering gap/mismatch at position $($s + 1): expected '$expectedRef', found '$($hdr.ref)'."
        }
        if ($parsedSections.ContainsKey($hdr.ref)) {
            throw "Duplicate verbatim section in Section 2: $($hdr.ref)"
        }
        $bodyEndExclusive = if ($s + 1 -lt $sectionHeaders.Count) { $sectionHeaders[$s + 1].startLine } else { $lines.Count }
        if ($bodyEndExclusive -le $hdr.bodyStart) {
            throw "Empty verbatim body for section $($hdr.ref)."
        }
        $bodyLines = $lines[$hdr.bodyStart..($bodyEndExclusive - 1)]
        $bodyText = ($bodyLines -join "`n").Trim()
        if ([string]::IsNullOrWhiteSpace($bodyText)) {
            throw "Blank verbatim body for section $($hdr.ref)."
        }
        $bodyHash = Get-NormalizedTextHash $bodyText
        $parsedSections[$hdr.ref] = [pscustomobject]@{
            ref = $hdr.ref
            applies = $hdr.applies
            bodyHash = $bodyHash
        }
    }

    # 5. Cross-check every audit-manifest entry against parsed Section 2 body hash and Applies-to list.
    $entriesByRef = @{}
    foreach ($me in $manifestEntries) {
        $ref = [string]$me.notice_ref
        if (!$parsedSections.ContainsKey($ref)) {
            throw "Audit-manifest entry '$($me.component)' references missing Section 2 block '$ref'."
        }
        $sec = $parsedSections[$ref]
        $expectedHash = ([string]$me.normalized_text_sha256).ToLowerInvariant()
        if ($sec.bodyHash -cne $expectedHash) {
            throw "Section $ref verbatim body hash mismatch for '$($me.component)': expected $expectedHash, parsed $($sec.bodyHash)."
        }
        if (!$entriesByRef.ContainsKey($ref)) { $entriesByRef[$ref] = 0 }
        $entriesByRef[$ref]++
        $matchedApply = $false
        foreach ($ap in $sec.applies) {
            if ($ap.IndexOf([string]$me.component, [StringComparison]::Ordinal) -ge 0) {
                $matchedApply = $true
                break
            }
        }
        if (!$matchedApply) {
            throw "Section $ref 'Applies verbatim to' header does not list component '$($me.component)'."
        }
    }
    foreach ($ref in $parsedSections.Keys) {
        $expectedAppliesCount = if ($entriesByRef.ContainsKey($ref)) { $entriesByRef[$ref] } else { 0 }
        if ($parsedSections[$ref].applies.Count -ne $expectedAppliesCount) {
            throw "Section $ref 'Applies verbatim to' count ($($parsedSections[$ref].applies.Count)) does not match mapped entries ($expectedAppliesCount)."
        }
    }

    # 6. Verify whole-file SHA-256 matches audit-manifest.json.
    $actualWholeSha = (Get-FileHash -LiteralPath $noticePath -Algorithm SHA256).Hash.ToLowerInvariant()
    $expectedWholeSha = ([string]$auditManifest.third_party_notices_sha256).ToLowerInvariant()
    if ($actualWholeSha -cne $expectedWholeSha) {
        throw "THIRD_PARTY_NOTICES.txt SHA-256 mismatch: expected $expectedWholeSha, got $actualWholeSha."
    }

    # 7. Verify primary binary filename and SHA-256 against audit-manifest.json.
    $auditBinaryRaw = [string]$auditManifest.binary
    if ([string]::IsNullOrWhiteSpace($auditBinaryRaw)) {
        throw 'audit-manifest.json missing non-empty binary field.'
    }
    $safeAuditBinary = Resolve-SafeRelativePath -RelPath $auditBinaryRaw -ContextLabel 'audit-manifest binary'
    if ($safeAuditBinary -cne $auditBinaryRaw -or $safeAuditBinary.Contains('/')) {
        throw "audit-manifest binary must be a safe single filename, got '$auditBinaryRaw'."
    }
    $expectedBinarySha = ([string]$auditManifest.binary_sha256).ToLowerInvariant()
    if ($expectedBinarySha -cnotmatch '^[0-9a-f]{64}$') {
        throw "audit-manifest.json has invalid binary_sha256: '$($auditManifest.binary_sha256)'."
    }
    $binaryToVerify = if ($stagedMode) {
        if ($expectedList -notcontains $safeAuditBinary) {
            throw "ExpectedStagedFiles does not include audit-manifest binary '$safeAuditBinary'."
        }
        Join-Path $stageDir $safeAuditBinary
    } else {
        if ([string]::IsNullOrWhiteSpace($targetBinary) -or ([IO.Path]::GetFileName($targetBinary)) -cne $safeAuditBinary) {
            throw "Target binary '$targetBinary' does not match audit-manifest binary '$safeAuditBinary'."
        }
        $targetBinary
    }
    if (!(Test-Path -LiteralPath $binaryToVerify -PathType Leaf)) {
        throw "Expected primary binary missing: $binaryToVerify"
    }
    $actualBinarySha = (Get-FileHash -LiteralPath $binaryToVerify -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualBinarySha -cne $expectedBinarySha) {
        throw "Primary binary '$safeAuditBinary' SHA-256 mismatch vs audit-manifest.json: expected $expectedBinarySha, got $actualBinarySha."
    }

    # 8. Verify bundled root LICENSE matches repository LICENSE when expected in staged layout.
    if ($expectedList -contains 'licenses/LICENSE') {
        $repoLicensePath = Join-Path $repoRoot 'LICENSE'
        $stagedLicensePath = Join-Path $stageDir 'licenses\LICENSE'
        if (!(Test-Path -LiteralPath $repoLicensePath -PathType Leaf)) {
            throw "Repository LICENSE file not found: $repoLicensePath"
        }
        if (!(Test-Path -LiteralPath $stagedLicensePath -PathType Leaf)) {
            throw "Staged LICENSE file missing: $stagedLicensePath"
        }
        $repoLicenseSha = (Get-FileHash -LiteralPath $repoLicensePath -Algorithm SHA256).Hash.ToLowerInvariant()
        $stagedLicenseSha = (Get-FileHash -LiteralPath $stagedLicensePath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($stagedLicenseSha -cne $repoLicenseSha) {
            throw "Staged licenses/LICENSE SHA-256 mismatch vs repository LICENSE: expected $repoLicenseSha, got $stagedLicenseSha."
        }
    }

    # 9. Verify actual staged sidecar binaries (e.g. typst/typst.exe) directly against source manifest & audit-manifest.
    $srcManifestPath = Join-Path $repoRoot 'third_party\notices\manifest.json'
    $srcManifest = [IO.File]::ReadAllText($srcManifestPath, $utf8Strict) | ConvertFrom-Json
    $auditSidecars = @{}
    if ($null -ne $auditManifest.PSObject.Properties['staged_sidecars'] -and $null -ne $auditManifest.staged_sidecars) {
        foreach ($sc in @($auditManifest.staged_sidecars)) {
            $scKey = if ($null -ne $sc.PSObject.Properties['staged_path'] -and ![string]::IsNullOrWhiteSpace([string]$sc.staged_path)) {
                Resolve-SafeRelativePath -RelPath ([string]$sc.staged_path) -ContextLabel 'audit staged_sidecar staged_path'
            } else {
                [string]$sc.name
            }
            $auditSidecars[$scKey] = $sc
        }
    }
    foreach ($bn in @($srcManifest.bundled_notices)) {
        if ($null -eq $bn.guard_staged_file) { continue }
        $scName = [string]$bn.guard_staged_file.name
        $scRelRaw = if ($null -ne $bn.guard_staged_file.PSObject.Properties['staged_path'] -and ![string]::IsNullOrWhiteSpace([string]$bn.guard_staged_file.staged_path)) {
            [string]$bn.guard_staged_file.staged_path
        } else {
            $scName
        }
        $scRel = Resolve-SafeRelativePath -RelPath $scRelRaw -ContextLabel "guard_staged_file '$($bn.id)'"
        $scWantSha = ([string]$bn.guard_staged_file.sha256).ToLowerInvariant()
        $scPath = Join-Path $stageDir ($scRel.Replace('/', '\'))
        $expectThis = $expectedList -contains $scRel
        if ($expectThis -or (Test-Path -LiteralPath $scPath -PathType Leaf)) {
            if (!(Test-Path -LiteralPath $scPath -PathType Leaf)) {
                throw "Expected staged sidecar binary missing: $scPath"
            }
            $scActualSha = (Get-FileHash -LiteralPath $scPath -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($scActualSha -cne $scWantSha) {
                throw "Staged sidecar '$scRel' SHA-256 mismatch vs manifest: expected $scWantSha, got $scActualSha."
            }
            $auditKey = if ($auditSidecars.ContainsKey($scRel)) { $scRel } else { $scName }
            if (!$auditSidecars.ContainsKey($auditKey) -or ([string]$auditSidecars[$auditKey].sha256).ToLowerInvariant() -cne $scActualSha) {
                throw "Staged sidecar '$scRel' is not verified in audit-manifest.json."
            }
        }
    }

    Write-Output ("Notice verification OK: {0} index entries, {1} verbatim sections (all hashes matched), {2} audited exclusions." -f $indexRefs.Count, $sectionHeaders.Count, $exclCount)
} finally {
    if ($Offline) {
        foreach ($name in $previousEnv.Keys) {
            [Environment]::SetEnvironmentVariable($name, $previousEnv[$name], 'Process')
        }
    }
    if (![string]::IsNullOrWhiteSpace($tmpRoot) -and (Test-Path -LiteralPath $tmpRoot)) {
        Remove-Item -LiteralPath $tmpRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}
