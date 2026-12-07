# Collect third-party notices for Literature Translation from third_party/notices/manifest.json,
# the local Go toolchain, and linked Go modules in GOMODCACHE (always offline).
# Emits THIRD_PARTY_NOTICES.txt (at OutputDirectory\NoticeRelativePath) and optional audit files into
# AuditDirectory. Must remain compatible with both Windows PowerShell 5.1 and PowerShell 7 (pwsh).
param(
    [Parameter(Mandatory=$true)][string]$Binary,
    [Parameter(Mandatory=$true)][string]$OutputDirectory,
    [string]$AuditDirectory = '',
    [string]$ManifestPath = '',
    [string]$GoExecutable = 'go',
    [string]$NoticeRelativePath = 'licenses/THIRD_PARTY_NOTICES.txt',
    [switch]$RequireStagedSidecars
)
$ErrorActionPreference = 'Stop'
# Load the built-in hashing function explicitly in Windows PowerShell as well.
Import-Module Microsoft.PowerShell.Utility -Force -ErrorAction Stop

# Read linked modules and local caches only; never download or upgrade dependencies.
$previous = @{}
foreach ($name in @('GOTOOLCHAIN', 'GOPROXY', 'GOSUMDB', 'GOWORK')) {
    $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

try {
    $env:GOTOOLCHAIN = 'local'
    $env:GOPROXY = 'off'
    $env:GOSUMDB = 'off'
    $env:GOWORK = 'off'

    $repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
    if ([string]::IsNullOrWhiteSpace($ManifestPath)) {
        $ManifestPath = Join-Path $repoRoot 'third_party\notices\manifest.json'
    } else {
        $ManifestPath = [IO.Path]::GetFullPath($ManifestPath)
    }
    if (!(Test-Path -LiteralPath $ManifestPath -PathType Leaf)) {
        throw "Notice manifest not found: $ManifestPath"
    }

    $utf8NoBom = [Text.UTF8Encoding]::new($false)
    $utf8Strict = [Text.UTF8Encoding]::new($false, $true)
    $manifest = [IO.File]::ReadAllText($ManifestPath, $utf8Strict) | ConvertFrom-Json

    $auditMarkerName = '.literature-notices-audit-marker'
    $auditMarkerContent = 'literature-translation-notices-audit-v1'
    $Binary = (Resolve-Path -LiteralPath $Binary).Path
    $OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory).TrimEnd('\', '/')
    if (![string]::IsNullOrWhiteSpace($AuditDirectory)) {
        $AuditDirectory = [IO.Path]::GetFullPath($AuditDirectory).TrimEnd('\', '/')
        $outPrefix = $OutputDirectory + '\'
        $auditPrefix = $AuditDirectory + '\'
        if ($AuditDirectory.Equals($OutputDirectory, [StringComparison]::OrdinalIgnoreCase) -or
            $AuditDirectory.StartsWith($outPrefix, [StringComparison]::OrdinalIgnoreCase) -or
            $OutputDirectory.StartsWith($auditPrefix, [StringComparison]::OrdinalIgnoreCase)) {
            throw "AuditDirectory ($AuditDirectory) must not overlap OutputDirectory ($OutputDirectory)."
        }
        if (Test-Path -LiteralPath $AuditDirectory -PathType Container) {
            $existingChildren = @(Get-ChildItem -LiteralPath $AuditDirectory -Force)
            if ($existingChildren.Count -gt 0) {
                $markerPath = Join-Path $AuditDirectory $auditMarkerName
                $validMarker = $false
                if (Test-Path -LiteralPath $markerPath -PathType Leaf) {
                    $markerText = ([IO.File]::ReadAllText($markerPath, $utf8NoBom)).Trim()
                    if ($markerText -ceq $auditMarkerContent) { $validMarker = $true }
                }
                if (!$validMarker) {
                    throw "Refusing to clean or reuse non-empty AuditDirectory without ownership marker ($auditMarkerName): $AuditDirectory"
                }
                $auditRawDir = Join-Path $AuditDirectory 'raw'
                if (Test-Path -LiteralPath $auditRawDir) {
                    Remove-Item -LiteralPath $auditRawDir -Recurse -Force
                }
            }
        } else {
            [void](New-Item -ItemType Directory -Force -Path $AuditDirectory)
        }
        [IO.File]::WriteAllText((Join-Path $AuditDirectory $auditMarkerName), ($auditMarkerContent + "`n"), $utf8NoBom)
    }

    $raw = & $GoExecutable version -m -json $Binary
    if ($LASTEXITCODE -ne 0) { throw 'Cannot read binary module metadata' }
    $info = ($raw -join [Environment]::NewLine) | ConvertFrom-Json

    $cache = (& $GoExecutable env GOMODCACHE).Trim()
    if ($LASTEXITCODE -ne 0) { throw 'Cannot locate local Go module cache' }

    $goRoot = (& $GoExecutable env GOROOT).Trim()
    if ($LASTEXITCODE -ne 0) { throw 'Cannot locate Go toolchain license' }

    function Escape-Module([string]$Value) {
        $s = [Text.StringBuilder]::new()
        foreach ($c in $Value.ToCharArray()) {
            if ($c -cmatch '[A-Z]') {
                [void]$s.Append('!')
                [void]$s.Append([char]::ToLowerInvariant($c))
            } else {
                [void]$s.Append($c)
            }
        }
        return $s.ToString()
    }

    function Normalize-RelPath([string]$Rel) {
        return ($Rel -replace '\\', '/').TrimStart('/')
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

    function Read-NoticeText([string]$Path) {
        $bytes = [IO.File]::ReadAllBytes($Path)
        try {
            $text = $utf8Strict.GetString($bytes)
        } catch {
            $text = [Text.Encoding]::GetEncoding('iso-8859-1').GetString($bytes)
        }
        return ($text -replace "`r`n", "`n" -replace "`r", "`n")
    }

    # Keep normalization identical to Get-NormalizedTextHash in scripts/verify-notices.ps1.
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

    function Assert-Sha256Hex([string]$Value, [string]$Context) {
        if ([string]::IsNullOrWhiteSpace($Value) -or ($Value -notmatch '^[0-9a-fA-F]{64}$')) {
            throw "Invalid or missing 64-hex SHA-256 for $Context : '$Value'. Re-audit third_party/notices/manifest.json."
        }
        return $Value.ToLowerInvariant()
    }

    # Normalize CRLF -> LF only when explicitly configured ("eol": "lf") on text guard_files
    # so SHA-256 checks stay invariant under Git core.autocrlf=true checkouts.
    function Get-GuardFileSha256([string]$Path, [string]$EolMode) {
        if ([string]::IsNullOrEmpty($EolMode)) {
            return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
        }
        if ($EolMode -cne 'lf') {
            throw "Unsupported guard_files eol mode '$EolMode' for '$Path'."
        }
        $rawBytes = [IO.File]::ReadAllBytes($Path)
        $ms = [IO.MemoryStream]::new($rawBytes.Length)
        $sha = [Security.Cryptography.SHA256]::Create()
        try {
            for ($i = 0; $i -lt $rawBytes.Length; $i++) {
                if ($rawBytes[$i] -eq 13 -and ($i + 1) -lt $rawBytes.Length -and $rawBytes[$i + 1] -eq 10) {
                    continue
                }
                $ms.WriteByte($rawBytes[$i])
            }
            $hashBytes = $sha.ComputeHash($ms.ToArray())
            return ([BitConverter]::ToString($hashBytes)).Replace('-', '').ToLowerInvariant()
        } finally {
            $sha.Dispose()
            $ms.Dispose()
        }
    }

    function Copy-AuditFile([string]$SourcePath, [string]$AuditSubPath) {
        if ([string]::IsNullOrWhiteSpace($AuditDirectory)) { return }
        $dest = Join-Path $AuditDirectory $AuditSubPath
        $parent = Split-Path -Parent $dest
        if (!(Test-Path -LiteralPath $parent)) {
            [void](New-Item -ItemType Directory -Force -Path $parent)
        }
        Copy-Item -LiteralPath $SourcePath -Destination $dest -Force
    }

    # Build lookup of linked Go modules (post-replace actual module/version/root).
    $linkedDeps = @{}
    $orderedDeps = @()
    foreach ($dep in @($info.Deps)) {
        $actual = $dep
        if ($null -ne $dep.Replace) { $actual = $dep.Replace }
        if ([string]::IsNullOrEmpty($actual.Version)) {
            throw "Local replacement requires an explicit notice audit: $($dep.Path)"
        }
        $moduleDir = (Escape-Module $actual.Path) + '@' + (Escape-Module $actual.Version)
        $modRoot = Join-Path $cache ($moduleDir.Replace('/', '\'))
        if (!(Test-Path -LiteralPath $modRoot -PathType Container)) {
            throw "Dependency not cached; no download attempted: $moduleDir"
        }
        $entry = [pscustomobject]@{
            Path = $actual.Path
            Version = $actual.Version
            ModuleDir = $moduleDir
            Root = $modRoot
        }
        $linkedDeps[$actual.Path] = $entry
        $orderedDeps += $entry
    }

    # Index explicit Go-module exclusions (key: "<module>|<relative_path>").
    $exclusionMap = @{}
    $matchedExclusions = @{}
    foreach ($ex in @($manifest.go_module_exclusions)) {
        $normPath = Normalize-RelPath ([string]$ex.relative_path)
        $key = "$($ex.module)|$normPath"
        if ($exclusionMap.ContainsKey($key)) {
            throw "Duplicate exclusion entry in manifest: $key"
        }
        $exSha = Assert-Sha256Hex ([string]$ex.sha256) "go_module_exclusions ($key)"
        $exclusionMap[$key] = [pscustomobject]@{
            module = [string]$ex.module
            relative_path = $normPath
            sha256 = $exSha
            reason = [string]$ex.reason
        }
    }

    # Collect entries with exact-text deduplication registry.
    # Use List[object] rather than PowerShell @() += so helper functions mutate in place
    # without triggering local-scope variable shadowing.
    $allEntries = [Collections.Generic.List[object]]::new()
    $excludedRecords = [Collections.Generic.List[object]]::new()
    $stagedSidecars = [Collections.Generic.List[object]]::new()
    $noticeGroupsByHash = @{}
    $noticeGroupsOrder = [Collections.Generic.List[object]]::new()

    function Register-NoticeEntry(
        [string]$Category,
        [string]$Scope,
        [string]$Component,
        [string]$Version,
        [string]$SourceLabel,
        [string]$SourceFilePath,
        [string]$LicenseSummary,
        [string]$CopyrightSummary,
        [string]$EmbeddedIn,
        [string]$AuditRelPath
    ) {
        $fileSha = (Get-FileHash -LiteralPath $SourceFilePath -Algorithm SHA256).Hash.ToLowerInvariant()
        $text = Read-NoticeText $SourceFilePath
        $normHash = Get-NormalizedTextHash $text
        Copy-AuditFile -SourcePath $SourceFilePath -AuditSubPath $AuditRelPath

        if (!$noticeGroupsByHash.ContainsKey($normHash)) {
            $refId = ('NOTICE-{0:D2}' -f ($noticeGroupsOrder.Count + 1))
            $group = [pscustomobject]@{
                RefId = $refId
                Text = $text.Trim("`n")
                Entries = [Collections.Generic.List[object]]::new()
            }
            $noticeGroupsByHash[$normHash] = $group
            [void]$noticeGroupsOrder.Add($group)
        }
        $targetGroup = $noticeGroupsByHash[$normHash]
        $item = [pscustomobject]@{
            category = $Category
            scope = $Scope
            component = $Component
            version = $Version
            source = $SourceLabel
            embedded_in = $EmbeddedIn
            license = $LicenseSummary
            copyright = $CopyrightSummary
            file_sha256 = $fileSha
            normalized_text_sha256 = $normHash
            notice_ref = $targetGroup.RefId
        }
        [void]$targetGroup.Entries.Add($item)
        [void]$allEntries.Add($item)
    }

    function Process-BundledEntry($b) {
        if ($null -ne $b.guard_files) {
            foreach ($gf in @($b.guard_files)) {
                if ($gf -is [string] -or $null -eq $gf.PSObject.Properties['path'] -or $null -eq $gf.PSObject.Properties['sha256']) {
                    throw "guard_files entry for '$($b.id)' must be an object with 'path' and 64-hex 'sha256'. Re-audit third_party/notices/manifest.json."
                }
                $gfPath = [string]$gf.path
                if ([string]::IsNullOrWhiteSpace($gfPath)) {
                    throw "guard_files entry for '$($b.id)' has an empty 'path'."
                }
                $gfSha = Assert-Sha256Hex ([string]$gf.sha256) "guard_files '$($b.id)' ($gfPath)"
                $gfEol = if ($null -ne $gf.PSObject.Properties['eol']) { [string]$gf.eol } else { '' }
                $fullGf = Join-Path $repoRoot ($gfPath.Replace('/', '\'))
                if (!(Test-Path -LiteralPath $fullGf -PathType Leaf)) {
                    throw "Bundled notice guard file missing for '$($b.id)': $gfPath"
                }
                $actualFileSha = Get-GuardFileSha256 -Path $fullGf -EolMode $gfEol
                if ($actualFileSha -cne $gfSha) {
                    throw "Bundled notice guard file SHA-256 drift for '$($b.id)' ($gfPath): expected $gfSha, got $actualFileSha. Re-audit third_party/notices/manifest.json."
                }
            }
        }
        if ($null -ne $b.guard_dir) {
            $gdPath = Join-Path $repoRoot ($b.guard_dir.path.Replace('/', '\'))
            if (!(Test-Path -LiteralPath $gdPath -PathType Container)) {
                throw "Bundled notice guard directory missing for '$($b.id)': $($b.guard_dir.path)"
            }
            $foundFiles = @(Get-ChildItem -LiteralPath $gdPath -File -Filter $b.guard_dir.filter | Sort-Object Name)
            if ($foundFiles.Count -ne [int]$b.guard_dir.expected_count) {
                throw "Bundled asset count drift for '$($b.id)': expected $($b.guard_dir.expected_count) matching '$($b.guard_dir.filter)' in '$($b.guard_dir.path)', found $($foundFiles.Count). Re-audit third_party/notices/manifest.json."
            }
            $actualByName = @{}
            $treeLines = [Collections.Generic.List[string]]::new()
            foreach ($ff in $foundFiles) {
                $ffSha = (Get-FileHash -LiteralPath $ff.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
                $actualByName[$ff.Name] = $ffSha
                [void]$treeLines.Add(("{0}:{1}" -f $ff.Name, $ffSha))
            }
            if ($null -ne $b.guard_dir.expected_files) {
                foreach ($exp in @($b.guard_dir.expected_files)) {
                    if ($exp -is [string] -or $null -eq $exp.PSObject.Properties['name'] -or $null -eq $exp.PSObject.Properties['sha256']) {
                        throw "expected_files entry for '$($b.id)' must be an object with 'name' and 64-hex 'sha256'. Re-audit third_party/notices/manifest.json."
                    }
                    if ([string]::IsNullOrWhiteSpace([string]$exp.name)) {
                        throw "expected_files entry for '$($b.id)' has an empty 'name'."
                    }
                    [void](Assert-Sha256Hex ([string]$exp.sha256) "expected_files '$($b.id)' ($($exp.name))")
                }
                $expectedEntries = @($b.guard_dir.expected_files | Sort-Object { [string]$_.name })
                $expectedNames = @($expectedEntries | ForEach-Object { [string]$_.name })
                $actualNames = @($foundFiles | ForEach-Object { $_.Name })
                if (($actualNames -join '|') -cne ($expectedNames -join '|')) {
                    throw "Bundled asset filename drift for '$($b.id)' in '$($b.guard_dir.path)': expected [$($expectedNames -join ', ')], found [$($actualNames -join ', ')]. Re-audit third_party/notices/manifest.json."
                }
                foreach ($exp in $expectedEntries) {
                    $expName = [string]$exp.name
                    $expSha = ([string]$exp.sha256).ToLowerInvariant()
                    $actSha = $actualByName[$expName]
                    if ($actSha -cne $expSha) {
                        throw "Bundled asset content SHA-256 drift for '$($b.id)' ($($b.guard_dir.path)/$expName): expected $expSha, got $actSha. Re-audit third_party/notices/manifest.json."
                    }
                }
            }
            if ($null -ne $b.guard_dir.PSObject.Properties['expected_tree_sha256']) {
                $expTreeSha = Assert-Sha256Hex ([string]$b.guard_dir.expected_tree_sha256) "guard_dir '$($b.id)' ($($b.guard_dir.path))"
                $shaAlg = [Security.Cryptography.SHA256]::Create()
                try {
                    $actualTreeSha = ([BitConverter]::ToString($shaAlg.ComputeHash($utf8NoBom.GetBytes(($treeLines -join "`n"))))).Replace('-', '').ToLowerInvariant()
                } finally {
                    $shaAlg.Dispose()
                }
                if ($actualTreeSha -cne $expTreeSha) {
                    throw "Bundled directory tree SHA-256 drift for '$($b.id)' ($($b.guard_dir.path)): expected $expTreeSha, got $actualTreeSha. Re-audit third_party/notices/manifest.json."
                }
            }
        }
        if ($null -ne $b.guard_module_file) {
            $gmf = $b.guard_module_file
            $gmfSha = Assert-Sha256Hex ([string]$gmf.sha256) "guard_module_file '$($b.id)' ($($gmf.module)/$($gmf.relative_path))"
            if (!$linkedDeps.ContainsKey($gmf.module)) {
                throw "Manifest guard module '$($gmf.module)' for '$($b.id)' is no longer linked in binary. Re-audit third_party/notices/manifest.json."
            }
            $depInfo = $linkedDeps[$gmf.module]
            if (![string]::IsNullOrEmpty($gmf.version) -and $depInfo.Version -cne $gmf.version) {
                throw "Module version drift for '$($b.id)': manifest expects $($gmf.module)@$($gmf.version), binary links $($depInfo.Version). Re-audit bundled asset notices."
            }
            $targetAsset = Join-Path $depInfo.Root ($gmf.relative_path.Replace('/', '\'))
            if (!(Test-Path -LiteralPath $targetAsset -PathType Leaf)) {
                throw "Guarded module asset missing for '$($b.id)': $($gmf.module)/$($gmf.relative_path)"
            }
            $actualSha = (Get-FileHash -LiteralPath $targetAsset -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actualSha -cne $gmfSha) {
                throw "Guarded module asset SHA-256 drift for '$($b.id)' ($($gmf.module)/$($gmf.relative_path)): expected $gmfSha, got $actualSha. Re-audit upstream notices before packaging."
            }
        }
        if ($null -ne $b.guard_staged_file) {
            $gsf = $b.guard_staged_file
            $gsfName = [string]$gsf.name
            if ([string]::IsNullOrWhiteSpace($gsfName) -or $gsfName.Contains('/') -or $gsfName.Contains('\')) {
                throw "Invalid guard_staged_file name for '$($b.id)': '$gsfName'"
            }
            $gsfRelRaw = if ($null -ne $gsf.PSObject.Properties['staged_path'] -and ![string]::IsNullOrWhiteSpace([string]$gsf.staged_path)) {
                [string]$gsf.staged_path
            } else {
                $gsfName
            }
            $gsfRel = Resolve-SafeRelativePath -RelPath $gsfRelRaw -ContextLabel "guard_staged_file '$($b.id)'"
            $gsfSha = Assert-Sha256Hex ([string]$gsf.sha256) "guard_staged_file '$($b.id)' ($gsfRel)"
            $stagedTarget = Join-Path $OutputDirectory ($gsfRel.Replace('/', '\'))
            $hasStaged = Test-Path -LiteralPath $stagedTarget -PathType Leaf
            if (!$hasStaged -and $RequireStagedSidecars) {
                throw "Required staged sidecar binary missing for '$($b.id)': $stagedTarget"
            }
            if ($hasStaged) {
                $actualStagedSha = (Get-FileHash -LiteralPath $stagedTarget -Algorithm SHA256).Hash.ToLowerInvariant()
                if ($actualStagedSha -cne $gsfSha) {
                    throw "Staged sidecar SHA-256 drift for '$($b.id)' ($gsfRel): expected $gsfSha, got $actualStagedSha."
                }
                $verOut = ''
                if ($null -ne $gsf.PSObject.Properties['expected_version'] -and ![string]::IsNullOrWhiteSpace([string]$gsf.expected_version)) {
                    $verOut = ((& $stagedTarget --version) -join ' ').Trim()
                    if ($LASTEXITCODE -ne 0 -or $verOut -cne [string]$gsf.expected_version) {
                        throw "Staged sidecar version mismatch for '$($b.id)' ($gsfRel): expected '$($gsf.expected_version)', got '$verOut' (exit $LASTEXITCODE)."
                    }
                }
                [void]$stagedSidecars.Add([pscustomobject]@{
                    id = [string]$b.id
                    name = $gsfName
                    staged_path = $gsfRel
                    sha256 = $actualStagedSha
                    bytes = (Get-Item -LiteralPath $stagedTarget).Length
                    version = $verOut
                })
            }
        }

        $srcPath = Join-Path $repoRoot ($b.source_file.Replace('/', '\'))
        if (!(Test-Path -LiteralPath $srcPath -PathType Leaf)) {
            throw "Bundled notice source file missing for '$($b.id)': $($b.source_file)"
        }
        $cat = if ($b.scope -eq 'installer') { 'installer-resource' } else { 'bundled-asset' }
        $auditRel = Join-Path 'raw\bundled' ($b.source_file.Replace('/', '\'))
        Register-NoticeEntry `
            -Category $cat `
            -Scope ([string]$b.scope) `
            -Component ([string]$b.name) `
            -Version ([string]$b.version) `
            -SourceLabel (Normalize-RelPath ([string]$b.source_file)) `
            -SourceFilePath $srcPath `
            -LicenseSummary ([string]$b.license_summary) `
            -CopyrightSummary ([string]$b.copyright) `
            -EmbeddedIn ([string]$b.embedded_in) `
            -AuditRelPath $auditRel
    }

    # 1. Bundled assets & embedded binaries (EXE scope) -> Section 1A.
    $bundledCount = 0
    $exeBundled = @($manifest.bundled_notices | Where-Object { $_.scope -ne 'installer' })
    $installerBundled = @($manifest.bundled_notices | Where-Object { $_.scope -eq 'installer' })
    foreach ($b in $exeBundled) {
        Process-BundledEntry $b
        $bundledCount++
    }

    # 2. Go toolchain notices.
    $goVersionText = if (![string]::IsNullOrWhiteSpace($info.GoVersion)) { [string]$info.GoVersion } else { 'Go toolchain' }
    foreach ($name in @('LICENSE', 'PATENTS')) {
        $source = Join-Path $goRoot $name
        if (!(Test-Path -LiteralPath $source -PathType Leaf)) {
            throw "Go toolchain notice missing: $name"
        }
        Register-NoticeEntry `
            -Category 'go-toolchain' `
            -Scope 'exe' `
            -Component 'Go toolchain' `
            -Version $goVersionText `
            -SourceLabel $name `
            -SourceFilePath $source `
            -LicenseSummary 'BSD-3-Clause / Additional IP Rights Grant' `
            -CopyrightSummary 'Copyright 2009 The Go Authors' `
            -EmbeddedIn 'Literature-Translation.exe (Go runtime/standard library)' `
            -AuditRelPath (Join-Path 'raw\go-toolchain' $name)
    }

    # 3. Linked Go module notices (with exact hash-verified exclusions).
    $goModuleNoticeCount = 0
    foreach ($depInfo in $orderedDeps) {
        $licenses = @(Get-ChildItem -LiteralPath $depInfo.Root -Recurse -File | Where-Object {
            $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE|AUTHORS|COPYRIGHT|OFL)([._-].*)?$'
        } | Sort-Object FullName)
        if ($licenses.Count -eq 0) {
            throw "No license/notice found in cached module: $($depInfo.ModuleDir)"
        }
        $keptForModule = 0
        foreach ($file in $licenses) {
            $relRaw = $file.FullName.Substring($depInfo.Root.Length).TrimStart('\', '/')
            $relNorm = Normalize-RelPath $relRaw
            $fileSha = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
            $exKey = "$($depInfo.Path)|$relNorm"
            if ($exclusionMap.ContainsKey($exKey)) {
                $rule = $exclusionMap[$exKey]
                if ($fileSha -cne $rule.sha256) {
                    throw "Exclusion SHA-256 mismatch for $exKey : expected $($rule.sha256), got $fileSha. Re-audit third_party/notices/manifest.json."
                }
                $matchedExclusions[$exKey] = $true
                [void]$excludedRecords.Add([pscustomobject]@{
                    module = $depInfo.Path
                    version = $depInfo.Version
                    relative_path = $relNorm
                    sha256 = $fileSha
                    reason = $rule.reason
                })
                continue
            }

            $auditRel = Join-Path 'raw\go-modules' (Join-Path ($depInfo.ModuleDir.Replace('/', '\')) ($relNorm.Replace('/', '\')))
            Register-NoticeEntry `
                -Category 'go-module' `
                -Scope 'exe' `
                -Component $depInfo.Path `
                -Version $depInfo.Version `
                -SourceLabel $relNorm `
                -SourceFilePath $file.FullName `
                -LicenseSummary 'See verbatim notice' `
                -CopyrightSummary 'See verbatim notice' `
                -EmbeddedIn 'Literature-Translation.exe (linked Go module)' `
                -AuditRelPath $auditRel
            $keptForModule++
            $goModuleNoticeCount++
        }
        if ($keptForModule -eq 0) {
            throw "All license/notice files were excluded for linked module: $($depInfo.Path)@$($depInfo.Version)"
        }
    }

    # Fail closed if any exclusion entry in manifest.json was stale/unmatched.
    $unmatched = @($exclusionMap.Keys | Where-Object { !$matchedExclusions.ContainsKey($_) } | Sort-Object)
    if ($unmatched.Count -gt 0) {
        throw ("Stale go_module_exclusions in manifest.json not matched by current binary dependencies: " + ($unmatched -join ', '))
    }

    # 4. Windows Setup installer-only resources -> Section 1C (registered last for monotonic NOTICE numbering).
    foreach ($b in $installerBundled) {
        Process-BundledEntry $b
        $bundledCount++
    }

    # Internal consistency check: every index entry must map to an emitted verbatim notice group.
    if ($noticeGroupsOrder.Count -eq 0 -or $allEntries.Count -eq 0) {
        throw "Internal error: no verbatim notice sections were assembled (entries=$($allEntries.Count), groups=$($noticeGroupsOrder.Count))."
    }
    $emittedRefSet = @{}
    foreach ($g in $noticeGroupsOrder) {
        if ([string]::IsNullOrWhiteSpace($g.Text) -or $g.Entries.Count -eq 0) {
            throw "Internal error: empty verbatim notice group $($g.RefId)."
        }
        $emittedRefSet[$g.RefId] = $true
    }
    foreach ($e in $allEntries) {
        if (!$emittedRefSet.ContainsKey($e.notice_ref)) {
            throw "Internal error: entry '$($e.component)' references missing notice group '$($e.notice_ref)'."
        }
    }

    # Build user-facing THIRD_PARTY_NOTICES.txt.
    $sb = [Text.StringBuilder]::new()
    [void]$sb.AppendLine('================================================================================')
    [void]$sb.AppendLine('THIRD-PARTY SOFTWARE NOTICES AND INFORMATION')
    [void]$sb.AppendLine('Literature Translation')
    [void]$sb.AppendLine('================================================================================')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('This file summarizes third-party components bundled into Literature Translation')
    [void]$sb.AppendLine('(embedded fonts, JavaScript/CSS assets, PDFium WebAssembly binary, sidecar')
    [void]$sb.AppendLine('Typst compiler with its embedded fonts/assets, linked Go toolchain and Go')
    [void]$sb.AppendLine('modules, plus the Windows Setup installer translation resource).')
    [void]$sb.AppendLine('License and NOTICE texts are retained verbatim. Identical verbatim texts are')
    [void]$sb.AppendLine('cross-referenced below without omitting any component, version, or copyright')
    [void]$sb.AppendLine('holder. This engineering inventory is not a formal legal certification.')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('Required FreeType Project License Credit:')
    [void]$sb.AppendLine('  Portions of this software are copyright (C) 1996-2002, 2006 The FreeType')
    [void]$sb.AppendLine('  Project (www.freetype.org). All rights reserved.')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('--------------------------------------------------------------------------------')
    [void]$sb.AppendLine('SECTION 1: COMPONENT INDEX')
    [void]$sb.AppendLine('--------------------------------------------------------------------------------')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('1A. Bundled Assets, Embedded Binaries & Sidecar Binaries')
    foreach ($e in @($allEntries | Where-Object { $_.category -eq 'bundled-asset' })) {
        [void]$sb.AppendLine("  [$($e.notice_ref)] $($e.component) ($($e.version)) | $($e.license) | $($e.copyright)")
    }
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('1B. Go Toolchain & Linked Go Modules (Literature-Translation.exe)')
    foreach ($e in @($allEntries | Where-Object { $_.category -eq 'go-toolchain' -or $_.category -eq 'go-module' })) {
        [void]$sb.AppendLine("  [$($e.notice_ref)] $($e.component) $($e.version) / $($e.source)")
    }
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('1C. Windows Setup Installer Resource (Setup installer only; not embedded in EXE)')
    foreach ($e in @($allEntries | Where-Object { $_.category -eq 'installer-resource' })) {
        [void]$sb.AppendLine("  [$($e.notice_ref)] $($e.component) ($($e.version)) | $($e.license) | $($e.copyright)")
    }
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('--------------------------------------------------------------------------------')
    [void]$sb.AppendLine('SECTION 2: VERBATIM LICENSE AND NOTICE TEXTS')
    [void]$sb.AppendLine('--------------------------------------------------------------------------------')

    foreach ($g in $noticeGroupsOrder) {
        [void]$sb.AppendLine('')
        [void]$sb.AppendLine("================================================================================")
        [void]$sb.AppendLine("[$($g.RefId)] Applies verbatim to:")
        foreach ($e in $g.Entries) {
            if ($e.category -eq 'go-module' -or $e.category -eq 'go-toolchain') {
                [void]$sb.AppendLine("  - $($e.component) $($e.version) ($($e.source))")
            } else {
                [void]$sb.AppendLine("  - $($e.component) [$($e.version)] ($($e.source))")
            }
        }
        [void]$sb.AppendLine("================================================================================")
        [void]$sb.AppendLine('')
        [void]$sb.AppendLine($g.Text)
    }

    $outNoticePath = Join-Path $OutputDirectory ($noticeRelNorm.Replace('/', '\'))
    $outNoticeDir = Split-Path -Parent $outNoticePath
    if (!(Test-Path -LiteralPath $outNoticeDir)) {
        [void](New-Item -ItemType Directory -Force -Path $outNoticeDir)
    }
    $finalText = ($sb.ToString() -replace "`r`n", "`n" -replace "`n", "`r`n")
    [IO.File]::WriteAllText($outNoticePath, $finalText, $utf8NoBom)

    # Write developer audit artifacts into AuditDirectory (directory & marker already verified above).
    if (![string]::IsNullOrWhiteSpace($AuditDirectory)) {
        $repoPrefix = $repoRoot.TrimEnd('\', '/') + '\'
        $manifestRel = if ($ManifestPath.StartsWith($repoPrefix, [StringComparison]::OrdinalIgnoreCase)) {
            Normalize-RelPath ($ManifestPath.Substring($repoPrefix.Length))
        } else {
            $ManifestPath
        }
        $auditSummary = [pscustomobject]@{
            binary = (Split-Path -Leaf $Binary)
            binary_sha256 = (Get-FileHash -LiteralPath $Binary -Algorithm SHA256).Hash.ToLowerInvariant()
            go_version = $goVersionText
            manifest_path = $manifestRel
            linked_go_modules_count = $orderedDeps.Count
            bundled_notices_count = $bundledCount
            go_module_notices_count = $goModuleNoticeCount
            excluded_go_module_files_count = $excludedRecords.Count
            unique_verbatim_notice_sections = $noticeGroupsOrder.Count
            third_party_notices_path = $noticeRelNorm
            third_party_notices_sha256 = (Get-FileHash -LiteralPath $outNoticePath -Algorithm SHA256).Hash.ToLowerInvariant()
            staged_sidecars = @($stagedSidecars.ToArray())
            entries = @($allEntries.ToArray())
        }
        # Pass -InputObject so Windows PowerShell 5.1 preserves 0/1-element JSON arrays.
        [IO.File]::WriteAllText(
            (Join-Path $AuditDirectory 'audit-manifest.json'),
            ((ConvertTo-Json -InputObject $auditSummary -Depth 6) -replace "`r`n", "`n"),
            $utf8NoBom
        )
        [IO.File]::WriteAllText(
            (Join-Path $AuditDirectory 'exclusions.json'),
            ((ConvertTo-Json -InputObject @($excludedRecords.ToArray()) -Depth 4) -replace "`r`n", "`n"),
            $utf8NoBom
        )
    }

    Write-Output ("Collected {0} bundled notices + {1} Go module notices (+2 Go toolchain) into {2} verbatim sections; excluded {3} audited unused files across {4} linked modules." -f $bundledCount, $goModuleNoticeCount, $noticeGroupsOrder.Count, $excludedRecords.Count, $orderedDeps.Count)
} finally {
    foreach ($name in $previous.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process')
    }
}
