# package.ps1 - Unified local and CI release packager for Literature Translation.
# Compatible with both Windows PowerShell 5.1 and PowerShell 7 (pwsh).
# Stages one verified payload and produces both portable ZIP and Inno Setup installer + checksums.txt.
param(
    [string]$OutputDirectory = 'build\bin',
    [string]$PackageWorkDir = 'build\package',
    [string]$TypstBinary = '',
    [string]$ExpectedTag = '',
    [string]$ISCCPath = '',
    [string]$GoExecutable = 'go'
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Import-Module Microsoft.PowerShell.Utility -Force -ErrorAction Stop

$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$utf8Strict = [Text.UTF8Encoding]::new($false, $true)
$utf8NoBom = [Text.UTF8Encoding]::new($false)

function Unquote-Arg([string]$Value) {
    if ($null -eq $Value) { return '' }
    $t = $Value.Trim()
    if ($t.Length -ge 2 -and $t.StartsWith('"') -and $t.EndsWith('"')) {
        return $t.Substring(1, $t.Length - 2).Trim()
    }
    return $t
}

function Resolve-RepoPath([string]$RawPath) {
    $clean = Unquote-Arg $RawPath
    if ([string]::IsNullOrWhiteSpace($clean)) { return '' }
    if ([IO.Path]::IsPathRooted($clean)) {
        return [IO.Path]::GetFullPath($clean)
    }
    return [IO.Path]::GetFullPath((Join-Path $repoRoot $clean))
}

function Invoke-NativeQuiet([string]$ExePath, [string[]]$ArgList) {
    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = @(& $ExePath @ArgList 2>&1)
        return [pscustomobject]@{
            Output   = $out
            ExitCode = $LASTEXITCODE
        }
    } finally {
        $ErrorActionPreference = $prevEAP
    }
}

function Invoke-NativeStreamed([string]$ExePath, [string[]]$ArgList, [string]$Label) {
    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        & $ExePath @ArgList
        if ($LASTEXITCODE -ne 0) {
            throw "$Label failed with exit code $LASTEXITCODE."
        }
    } finally {
        $ErrorActionPreference = $prevEAP
    }
}

function Assert-NotInsideWorkDir([string]$TargetPath, [string]$WorkDir, [string]$Label) {
    $t = [IO.Path]::GetFullPath($TargetPath).TrimEnd('\', '/')
    $w = [IO.Path]::GetFullPath($WorkDir).TrimEnd('\', '/')
    if ($t.Equals($w, [StringComparison]::OrdinalIgnoreCase) -or
        $t.StartsWith(($w + '\'), [StringComparison]::OrdinalIgnoreCase)) {
        throw "PackageWorkDir ($w) must not equal or enclose $Label ($t)."
    }
}

function Assert-PackageWorkDirSafe([string]$WorkDir, [string]$AllowedWorkDir, [string]$RepoRootPath) {
    $workNorm = [IO.Path]::GetFullPath($WorkDir).TrimEnd('\', '/')
    $allowedNorm = [IO.Path]::GetFullPath($AllowedWorkDir).TrimEnd('\', '/')
    if (-not $workNorm.Equals($allowedNorm, [StringComparison]::OrdinalIgnoreCase)) {
        throw "PackageWorkDir must resolve to '$allowedNorm' (got '$workNorm'); arbitrary staging directories are rejected to prevent unsafe recursive deletion."
    }
    $buildDir = Join-Path $RepoRootPath 'build'
    foreach ($checkPath in @($RepoRootPath, $buildDir, $workNorm)) {
        if (Test-Path -LiteralPath $checkPath) {
            $item = Get-Item -LiteralPath $checkPath -Force
            if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw "Refusing to use symlink or junction path for packaging: '$checkPath'"
            }
        }
    }
    if (Test-Path -LiteralPath $workNorm) {
        $rootItem = Get-Item -LiteralPath $workNorm -Force
        if (-not $rootItem.PSIsContainer) {
            throw "PackageWorkDir exists and is not a directory: '$workNorm'"
        }
        $pending = [System.Collections.Generic.Queue[string]]::new()
        $pending.Enqueue($workNorm)
        while ($pending.Count -gt 0) {
            $cur = $pending.Dequeue()
            foreach ($entry in [IO.Directory]::GetFileSystemEntries($cur)) {
                $attrs = [IO.File]::GetAttributes($entry)
                if (($attrs -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                    throw "Refusing to recursively remove symlink or junction inside PackageWorkDir: '$entry'"
                }
                if (($attrs -band [IO.FileAttributes]::Directory) -ne 0) {
                    $pending.Enqueue($entry)
                }
            }
        }
    }
}

function Assert-ManifestValid([string]$ManifestFilePath, [string]$FixedVersion) {
    $mt = [IO.File]::ReadAllText($ManifestFilePath, $utf8Strict)
    if ($mt.Contains('{{') -or $mt.Contains('}}')) {
        throw 'wails.exe.manifest contains unexpanded template variables.'
    }
    [xml]$m = $mt
    if ($m.assembly.assemblyIdentity.name -cne 'PetMax.LiteratureTranslation' -or
        $m.assembly.assemblyIdentity.version -cne $FixedVersion) {
        throw "wails.exe.manifest identity or version mismatch (expected PetMax.LiteratureTranslation / $FixedVersion)."
    }
}

$ExpectedTag = Unquote-Arg $ExpectedTag
$GoExecutable = Unquote-Arg $GoExecutable
if ([string]::IsNullOrWhiteSpace($GoExecutable)) { $GoExecutable = 'go' }

$outDirAbs = Resolve-RepoPath $OutputDirectory
$pkgWorkAbs = Resolve-RepoPath $PackageWorkDir
if ([string]::IsNullOrWhiteSpace($outDirAbs) -or [string]::IsNullOrWhiteSpace($pkgWorkAbs)) {
    throw 'OutputDirectory and PackageWorkDir must not be empty.'
}

$allowedPkgWorkDir = [IO.Path]::GetFullPath((Join-Path $repoRoot 'build\package'))
Assert-PackageWorkDirSafe -WorkDir $pkgWorkAbs -AllowedWorkDir $allowedPkgWorkDir -RepoRootPath $repoRoot
Assert-NotInsideWorkDir -TargetPath $repoRoot -WorkDir $pkgWorkAbs -Label 'repository root'
Assert-NotInsideWorkDir -TargetPath $outDirAbs -WorkDir $pkgWorkAbs -Label 'OutputDirectory'

$exeOutDir = Join-Path $repoRoot 'build\bin'
Assert-NotInsideWorkDir -TargetPath $exeOutDir -WorkDir $pkgWorkAbs -Label 'EXE output directory'

Push-Location $repoRoot
try {
    Write-Output '[0/5] preflight check ...'

    # 1. Verify required repository files exist before running any build work.
    $versionFile = Join-Path $repoRoot 'internal\version\version.go'
    $appManifestFile = Join-Path $repoRoot 'build\windows\wails.exe.manifest'
    $licenseFile = Join-Path $repoRoot 'LICENSE'
    $issFile = Join-Path $repoRoot 'build\installer\installer.iss'
    $noticeManifestFile = Join-Path $repoRoot 'third_party\notices\manifest.json'
    $collectScript = Join-Path $repoRoot 'scripts\collect-notices.ps1'
    $verifyScript = Join-Path $repoRoot 'scripts\verify-notices.ps1'
    foreach ($req in @($versionFile, $appManifestFile, $licenseFile, $issFile, $noticeManifestFile, $collectScript, $verifyScript)) {
        if (!(Test-Path -LiteralPath $req -PathType Leaf)) {
            throw "Required project file missing: $req"
        }
    }

    # 2. Parse single-source semantic version and pre-check wails.exe.manifest.
    $verText = [IO.File]::ReadAllText($versionFile, $utf8Strict)
    if ($verText -notmatch '(?m)^\s*const\s+Version\s*=\s*"(v[^"]+)"\s*$') {
        throw "Failed to parse Version constant from $versionFile"
    }
    $verTag = $Matches[1]
    if ($verTag -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$') {
        throw "Invalid semantic version in version.go: '$verTag'"
    }
    if (![string]::IsNullOrWhiteSpace($ExpectedTag) -and $verTag -cne $ExpectedTag) {
        throw "ExpectedTag '$ExpectedTag' does not match internal/version/version.go '$verTag'."
    }
    $verNum = $verTag.Substring(1)
    $fixedVer = "$(($verNum -split '[-+]', 2)[0]).0"
    Assert-ManifestValid -ManifestFilePath $appManifestFile -FixedVersion $fixedVer
    Write-Output "packaging $verTag ($verNum)"

    # 3. Verify Go toolchain is available.
    $goCmd = Get-Command $GoExecutable -ErrorAction SilentlyContinue
    if ($null -eq $goCmd) {
        throw "Go executable not found: '$GoExecutable'"
    }
    $goResolvedPath = ''
    if (![string]::IsNullOrWhiteSpace($goCmd.Path)) {
        $goResolvedPath = [IO.Path]::GetFullPath($goCmd.Path)
    } elseif (![string]::IsNullOrWhiteSpace($goCmd.Source) -and (Test-Path -LiteralPath $goCmd.Source)) {
        $goResolvedPath = [IO.Path]::GetFullPath($goCmd.Source)
    }
    if (![string]::IsNullOrWhiteSpace($goResolvedPath)) {
        Assert-NotInsideWorkDir -TargetPath $goResolvedPath -WorkDir $pkgWorkAbs -Label 'Go executable'
    }
    $goVerRes = Invoke-NativeQuiet -ExePath $GoExecutable -ArgList @('version')
    if ($goVerRes.ExitCode -ne 0) {
        throw "Go toolchain check failed (exit $($goVerRes.ExitCode)): $($goVerRes.Output -join ' ')"
    }

    # 4. Resolve and offline-verify pinned typst.exe BEFORE compiling Go.
    $typstCandidate = Unquote-Arg $TypstBinary
    $typstSourceLabel = '-TypstBinary'
    if ([string]::IsNullOrWhiteSpace($typstCandidate)) {
        $typstCandidate = Unquote-Arg $env:TYPST_BIN
        $typstSourceLabel = 'TYPST_BIN'
    }
    if ([string]::IsNullOrWhiteSpace($typstCandidate)) {
        $typstCandidate = Join-Path $repoRoot 'build\tools\typst.exe'
        if (!(Test-Path -LiteralPath $typstCandidate -PathType Leaf)) {
            throw "typst.exe not found at '$typstCandidate'. Set TYPST_BIN or run scripts\fetch-typst.ps1 to download pinned typst.exe."
        }
    } else {
        $typstCandidate = Resolve-RepoPath $typstCandidate
        if (!(Test-Path -LiteralPath $typstCandidate -PathType Leaf)) {
            throw "$typstSourceLabel does not exist or is not a file: '$typstCandidate'"
        }
    }
    Assert-NotInsideWorkDir -TargetPath $typstCandidate -WorkDir $pkgWorkAbs -Label 'Typst binary'

    $noticeManifest = [IO.File]::ReadAllText($noticeManifestFile, $utf8Strict) | ConvertFrom-Json
    $typstGuards = @($noticeManifest.bundled_notices | Where-Object {
        $null -ne $_.guard_staged_file -and [string]$_.guard_staged_file.name -ceq 'typst.exe'
    })
    if ($typstGuards.Count -ne 1) {
        throw "Expected exactly 1 guard_staged_file entry for typst.exe in $noticeManifestFile, found $($typstGuards.Count)."
    }
    $wantTypstSha = ([string]$typstGuards[0].guard_staged_file.sha256).ToLowerInvariant()
    $wantTypstVer = ([string]$typstGuards[0].guard_staged_file.expected_version).Trim()
    if ($wantTypstSha -cnotmatch '^[0-9a-f]{64}$' -or [string]::IsNullOrWhiteSpace($wantTypstVer)) {
        throw "Invalid typst.exe lock fields in $noticeManifestFile"
    }
    $gotTypstSha = (Get-FileHash -LiteralPath $typstCandidate -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($gotTypstSha -cne $wantTypstSha) {
        throw "typst.exe SHA-256 mismatch at '$typstCandidate': expected $wantTypstSha, got $gotTypstSha. Re-run scripts\fetch-typst.ps1 or verify TYPST_BIN."
    }
    $typstVerRes = Invoke-NativeQuiet -ExePath $typstCandidate -ArgList @('--version')
    $gotTypstVer = ($typstVerRes.Output -join ' ').Trim()
    if ($typstVerRes.ExitCode -ne 0 -or $gotTypstVer -cne $wantTypstVer) {
        throw "typst.exe version mismatch at '$typstCandidate': expected '$wantTypstVer', got '$gotTypstVer' (exit $($typstVerRes.ExitCode))."
    }
    Write-Output "  typst verified: $gotTypstVer ($typstCandidate)"

    # 5. Resolve Inno Setup compiler BEFORE compiling Go.
    $isccExe = ''
    if (![string]::IsNullOrWhiteSpace($ISCCPath)) {
        $candidate = Resolve-RepoPath $ISCCPath
        if (!(Test-Path -LiteralPath $candidate -PathType Leaf)) {
            throw "ISCCPath does not exist or is not a file: '$candidate'"
        }
        $isccExe = $candidate
    } else {
        $isccCandidates = @()
        if (![string]::IsNullOrWhiteSpace(${env:ProgramFiles(x86)})) {
            $isccCandidates += (Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe')
        }
        if (![string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
            $isccCandidates += (Join-Path $env:ProgramFiles 'Inno Setup 6\ISCC.exe')
        }
        if (![string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
            $isccCandidates += (Join-Path $env:LOCALAPPDATA 'Programs\Inno Setup 6\ISCC.exe')
        }
        $cmdIscc = Get-Command 'ISCC.exe' -ErrorAction SilentlyContinue
        if ($null -ne $cmdIscc) {
            $isccCandidates += $cmdIscc.Source
        }
        foreach ($cand in $isccCandidates) {
            if (![string]::IsNullOrWhiteSpace($cand) -and (Test-Path -LiteralPath $cand -PathType Leaf)) {
                $isccExe = $cand
                break
            }
        }
    }
    if ([string]::IsNullOrWhiteSpace($isccExe)) {
        throw 'ISCC.exe not found - install Inno Setup 6 (e.g. winget install JRSoftware.InnoSetup).'
    }
    $isccExe = [IO.Path]::GetFullPath($isccExe)
    Assert-NotInsideWorkDir -TargetPath $isccExe -WorkDir $pkgWorkAbs -Label 'ISCC executable'
    Write-Output "  ISCC verified: $isccExe"

    Write-Output '[1/5] building main exe ...'
    [void](New-Item -ItemType Directory -Force -Path $exeOutDir)
    $builtExe = Join-Path $exeOutDir 'Literature-Translation.exe'
    Invoke-NativeStreamed -ExePath $GoExecutable -ArgList @('build', '-trimpath', '-tags', 'desktop,production', '-ldflags', '-H windowsgui', '-o', $builtExe, '.') -Label 'go build'
    if (!(Test-Path -LiteralPath $builtExe -PathType Leaf)) {
        throw "Built executable missing: $builtExe"
    }

    $info = [Diagnostics.FileVersionInfo]::GetVersionInfo($builtExe)
    if ($info.ProductVersion -cne $verNum -or $info.FileVersion -cne $fixedVer) {
        throw "EXE version mismatch: $($info.ProductVersion) / $($info.FileVersion) (expected $verNum / $fixedVer)"
    }
    $numericFileVer = @($info.FileMajorPart, $info.FileMinorPart, $info.FileBuildPart, $info.FilePrivatePart) -join '.'
    $numericProdVer = @($info.ProductMajorPart, $info.ProductMinorPart, $info.ProductBuildPart, $info.ProductPrivatePart) -join '.'
    if ($numericFileVer -cne $fixedVer -or $numericProdVer -cne $fixedVer) {
        throw "EXE numeric version mismatch: file=$numericFileVer product=$numericProdVer (expected $fixedVer)"
    }
    Assert-ManifestValid -ManifestFilePath $appManifestFile -FixedVersion $fixedVer
    Write-Output "  EXE version OK: $verNum ($fixedVer)"

    Write-Output '[2/5] staging payload ...'
    $stageDir = Join-Path $pkgWorkAbs 'Literature-Translation'
    $auditDir = Join-Path $pkgWorkAbs 'audit'
    Assert-PackageWorkDirSafe -WorkDir $pkgWorkAbs -AllowedWorkDir $allowedPkgWorkDir -RepoRootPath $repoRoot
    Assert-NotInsideWorkDir -TargetPath $outDirAbs -WorkDir $pkgWorkAbs -Label 'OutputDirectory'
    Assert-NotInsideWorkDir -TargetPath $exeOutDir -WorkDir $pkgWorkAbs -Label 'EXE output directory'
    if (![string]::IsNullOrWhiteSpace($goResolvedPath)) {
        Assert-NotInsideWorkDir -TargetPath $goResolvedPath -WorkDir $pkgWorkAbs -Label 'Go executable'
    }
    Assert-NotInsideWorkDir -TargetPath $typstCandidate -WorkDir $pkgWorkAbs -Label 'Typst binary'
    Assert-NotInsideWorkDir -TargetPath $isccExe -WorkDir $pkgWorkAbs -Label 'ISCC executable'
    if (Test-Path -LiteralPath $pkgWorkAbs) {
        Remove-Item -LiteralPath $pkgWorkAbs -Recurse -Force
    }
    [void](New-Item -ItemType Directory -Force -Path $stageDir, (Join-Path $stageDir 'typst'), (Join-Path $stageDir 'licenses'))

    $stagedExe = Join-Path $stageDir 'Literature-Translation.exe'
    Copy-Item -LiteralPath $builtExe -Destination $stagedExe -Force
    Copy-Item -LiteralPath $typstCandidate -Destination (Join-Path $stageDir 'typst\typst.exe') -Force
    Copy-Item -LiteralPath $licenseFile -Destination (Join-Path $stageDir 'licenses\LICENSE') -Force

    & $collectScript -Binary $stagedExe -OutputDirectory $stageDir -AuditDirectory $auditDir -GoExecutable $GoExecutable -NoticeRelativePath 'licenses/THIRD_PARTY_NOTICES.txt' -RequireStagedSidecars
    if ($LASTEXITCODE -ne 0) {
        throw "collect-notices.ps1 failed with exit code $LASTEXITCODE."
    }
    & $verifyScript -StageDirectory $stageDir -AuditDirectory $auditDir -NoticeRelativePath 'licenses/THIRD_PARTY_NOTICES.txt' -ExpectedStagedFiles 'licenses/LICENSE,licenses/THIRD_PARTY_NOTICES.txt,Literature-Translation.exe,typst/typst.exe'
    if ($LASTEXITCODE -ne 0) {
        throw "verify-notices.ps1 failed with exit code $LASTEXITCODE."
    }

    Write-Output '[3/5] portable zip ...'
    [void](New-Item -ItemType Directory -Force -Path $outDirAbs)
    $zipName = "Literature-Translation-$verTag-windows-amd64-portable.zip"
    $zipPath = Join-Path $outDirAbs $zipName
    if (Test-Path -LiteralPath $zipPath) {
        Remove-Item -LiteralPath $zipPath -Force
    }
    Compress-Archive -Force -Path $stageDir -DestinationPath $zipPath

    Write-Output '[4/5] installer (Inno Setup) ...'
    $setupName = "Literature-Translation-Setup-$verTag-windows-amd64.exe"
    $setupPath = Join-Path $outDirAbs $setupName
    Invoke-NativeStreamed -ExePath $isccExe -ArgList @("/DAppVersion=$verNum", "/DPayloadDir=$stageDir", "/O$outDirAbs", $issFile) -Label 'ISCC'

    Write-Output '[5/5] checksums (SHA-256) ...'
    $artifactPaths = @($zipPath, $setupPath)
    $items = foreach ($ap in $artifactPaths) {
        if (!(Test-Path -LiteralPath $ap -PathType Leaf)) {
            throw "Packaged artifact missing: $ap"
        }
        $fi = Get-Item -LiteralPath $ap
        if ($fi.Length -le 0) {
            throw "Packaged artifact is empty: $ap"
        }
        $fi
    }
    $sorted = @($items | Sort-Object { $_.Name })
    $sumLines = foreach ($fi in $sorted) {
        '{0}  {1}' -f (Get-FileHash -Algorithm SHA256 -LiteralPath $fi.FullName).Hash.ToLowerInvariant(), $fi.Name
    }
    # Force LF line endings in ASCII so sha256sum -c works cleanly across Linux/macOS/Windows.
    $sumPath = Join-Path $outDirAbs 'checksums.txt'
    [IO.File]::WriteAllText($sumPath, ($sumLines -join [char]10) + [char]10, [Text.Encoding]::ASCII)

    Write-Output ''
    Write-Output 'DONE:'
    Write-Output "  $zipPath"
    Write-Output "  $setupPath"
    Write-Output "  $sumPath"
    Write-Output "  (audit artifacts: $auditDir)"
} finally {
    Pop-Location
}
