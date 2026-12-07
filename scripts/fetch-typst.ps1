# Fetch and verify the pinned Typst Windows sidecar binary (typst.exe).
# Reads expected binary SHA-256 and --version string from third_party/notices/manifest.json
# so CI workflows share one source of truth. Compatible with PowerShell 5.1 and PowerShell 7.
param(
    [string]$DestinationDir = '',
    [string]$ManifestPath = '',
    [int]$MaxRetries = 3,
    [switch]$WriteGitHubEnv,
    [switch]$LogCjkFonts
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Import-Module Microsoft.PowerShell.Utility -Force -ErrorAction Stop

if ($MaxRetries -lt 1) {
    throw "MaxRetries must be >= 1, got $MaxRetries"
}

$zipUrl = 'https://github.com/typst/typst/releases/download/v0.15.1/typst-x86_64-pc-windows-msvc.zip'
$wantZipSha = '19ce3551153c2fe7ee9fa2f95208310c8f4d3209fedb699e0333faf8913f6736'

$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
if ([string]::IsNullOrWhiteSpace($ManifestPath)) {
    $ManifestPath = Join-Path $repoRoot 'third_party\notices\manifest.json'
} else {
    $ManifestPath = [IO.Path]::GetFullPath($ManifestPath)
}
if (!(Test-Path -LiteralPath $ManifestPath -PathType Leaf)) {
    throw "Notice manifest not found: $ManifestPath"
}

$utf8Strict = [Text.UTF8Encoding]::new($false, $true)
$manifest = [IO.File]::ReadAllText($ManifestPath, $utf8Strict) | ConvertFrom-Json
$typstGuards = @($manifest.bundled_notices | Where-Object {
    $null -ne $_.guard_staged_file -and [string]$_.guard_staged_file.name -ceq 'typst.exe'
})
if ($typstGuards.Count -ne 1) {
    throw "Expected exactly 1 guard_staged_file entry for typst.exe in $ManifestPath, found $($typstGuards.Count)"
}
$wantExeSha = ([string]$typstGuards[0].guard_staged_file.sha256).ToLowerInvariant()
$wantVer = ([string]$typstGuards[0].guard_staged_file.expected_version).Trim()
if ($wantExeSha -notmatch '^[0-9a-f]{64}$' -or [string]::IsNullOrWhiteSpace($wantVer)) {
    throw "Invalid typst.exe pin in $ManifestPath (sha256='$wantExeSha', expected_version='$wantVer')"
}

if ([string]::IsNullOrWhiteSpace($DestinationDir)) {
    if (![string]::IsNullOrWhiteSpace($env:RUNNER_TEMP)) {
        $DestinationDir = Join-Path $env:RUNNER_TEMP 'typst-0.15.1'
    } else {
        $DestinationDir = Join-Path $repoRoot 'build\tools'
    }
}
$DestinationDir = [IO.Path]::GetFullPath($DestinationDir)
$targetExe = Join-Path $DestinationDir 'typst.exe'

function Invoke-NativeQuiet([string]$ExePath, [string[]]$ArgList) {
    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = @(& $ExePath @ArgList 2>$null)
        return [pscustomobject]@{
            Output   = $out
            ExitCode = $LASTEXITCODE
        }
    } finally {
        $ErrorActionPreference = $prevEAP
    }
}

function Test-VerifiedTypst([string]$ExePath, [string]$ExpectedSha, [string]$ExpectedVersion) {
    if (!(Test-Path -LiteralPath $ExePath -PathType Leaf)) { return $false }
    $gotSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $ExePath).Hash.ToLowerInvariant()
    if ($gotSha -cne $ExpectedSha) { return $false }
    $res = Invoke-NativeQuiet -ExePath $ExePath -ArgList @('--version')
    $gotVer = ($res.Output -join ' ').Trim()
    return ($res.ExitCode -eq 0 -and $gotVer -ceq $ExpectedVersion)
}

if (Test-VerifiedTypst -ExePath $targetExe -ExpectedSha $wantExeSha -ExpectedVersion $wantVer) {
    Write-Output "Reusing verified typst.exe: $wantVer ($wantExeSha)"
} else {
    [void](New-Item -ItemType Directory -Force -Path $DestinationDir)
    $tmpDir = Join-Path $DestinationDir (".fetch-" + $PID + "-" + [Guid]::NewGuid().ToString('N').Substring(0, 8))
    [void](New-Item -ItemType Directory -Force -Path $tmpDir)
    try {
        if ($PSVersionTable.PSVersion.Major -lt 6) {
            [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        }
        $zipPath = Join-Path $tmpDir 'typst.zip'
        $downloaded = $false
        $lastErr = $null
        for ($attempt = 1; $attempt -le $MaxRetries; $attempt++) {
            try {
                if (Test-Path -LiteralPath $zipPath) { Remove-Item -LiteralPath $zipPath -Force }
                $iwrParams = @{ Uri = $zipUrl; OutFile = $zipPath }
                if ($PSVersionTable.PSVersion.Major -lt 6) { $iwrParams['UseBasicParsing'] = $true }
                Invoke-WebRequest @iwrParams
                $downloaded = $true
                break
            } catch {
                $lastErr = $_
                if ($attempt -lt $MaxRetries) {
                    $delay = 3 * $attempt
                    Write-Warning "Download attempt $attempt/$MaxRetries failed: $($_.Exception.Message). Retrying in ${delay}s..."
                    Start-Sleep -Seconds $delay
                }
            }
        }
        if (!$downloaded) {
            throw "Failed to download $zipUrl after $MaxRetries attempts: $lastErr"
        }

        $gotZipSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $zipPath).Hash.ToLowerInvariant()
        if ($gotZipSha -cne $wantZipSha) {
            throw "Typst archive SHA-256 mismatch: expected $wantZipSha, got $gotZipSha"
        }

        $unpackedDir = Join-Path $tmpDir 'unpacked'
        Expand-Archive -LiteralPath $zipPath -DestinationPath $unpackedDir -Force
        $exeItem = Get-ChildItem -LiteralPath $unpackedDir -Recurse -Filter 'typst.exe' -File | Select-Object -First 1
        if ($null -eq $exeItem) {
            throw 'typst.exe not found inside unpacked archive'
        }

        $gotExeSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $exeItem.FullName).Hash.ToLowerInvariant()
        if ($gotExeSha -cne $wantExeSha) {
            throw "Extracted typst.exe SHA-256 mismatch: expected $wantExeSha, got $gotExeSha"
        }
        $verRes = Invoke-NativeQuiet -ExePath $exeItem.FullName -ArgList @('--version')
        $gotVer = ($verRes.Output -join ' ').Trim()
        if ($verRes.ExitCode -ne 0 -or $gotVer -cne $wantVer) {
            throw "Extracted typst.exe version mismatch: expected '$wantVer', got '$gotVer' (exit $($verRes.ExitCode))"
        }

        Copy-Item -LiteralPath $exeItem.FullName -Destination $targetExe -Force
        Write-Output "Verified typst.exe: $gotVer ($gotExeSha)"
    } finally {
        if (Test-Path -LiteralPath $tmpDir) {
            Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
}

if ($WriteGitHubEnv) {
    if ([string]::IsNullOrWhiteSpace($env:GITHUB_ENV)) {
        throw 'GITHUB_ENV is not set; cannot export TYPST_BIN.'
    }
    $utf8NoBom = [Text.UTF8Encoding]::new($false)
    [IO.File]::AppendAllText($env:GITHUB_ENV, "TYPST_BIN=$targetExe`n", $utf8NoBom)
}

if ($LogCjkFonts) {
    $fontsRes = Invoke-NativeQuiet -ExePath $targetExe -ArgList @('fonts')
    if ($fontsRes.ExitCode -eq 0) {
        $hits = @($fontsRes.Output | Where-Object { $_ -match '^(SimSun|NSimSun|SimHei|Microsoft YaHei|Times New Roman|Arial)$' } | Sort-Object -Unique)
        $summary = if ($hits.Count -gt 0) { $hits -join ', ' } else { '(none)' }
        Write-Output "Detected key font families: $summary"
    } else {
        Write-Warning "Failed to inspect available font families (typst fonts exit $($fontsRes.ExitCode))."
    }
}
