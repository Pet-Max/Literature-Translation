param(
    [Parameter(Mandatory=$true)][string]$Binary,
    [Parameter(Mandatory=$true)][string]$OutputDirectory,
    [string]$GoExecutable='go'
)
$ErrorActionPreference='Stop'
# Load the built-in hashing function explicitly in Windows PowerShell as well.
Import-Module Microsoft.PowerShell.Utility -Force -ErrorAction Stop
# Read linked modules and local caches only; never download or upgrade dependencies.
$previous=@{}
foreach($name in @('GOTOOLCHAIN','GOPROXY','GOSUMDB','GOWORK')) {
    $previous[$name]=[Environment]::GetEnvironmentVariable($name,'Process')
}
try {
    $env:GOTOOLCHAIN='local';$env:GOPROXY='off';$env:GOSUMDB='off';$env:GOWORK='off'
    $Binary=(Resolve-Path -LiteralPath $Binary).Path
    $OutputDirectory=[IO.Path]::GetFullPath($OutputDirectory)
    $raw=& $GoExecutable version -m -json $Binary
    if($LASTEXITCODE -ne 0){throw 'Cannot read binary module metadata'}
    $info=($raw -join [Environment]::NewLine)|ConvertFrom-Json
    $cache=(& $GoExecutable env GOMODCACHE).Trim()
    if($LASTEXITCODE -ne 0){throw 'Cannot locate local Go module cache'}
    function Escape-Module([string]$Value) {
        $s=[Text.StringBuilder]::new()
        foreach($c in $Value.ToCharArray()) {
            if($c -cmatch '[A-Z]'){[void]$s.Append('!');[void]$s.Append([char]::ToLowerInvariant($c))}
            else{[void]$s.Append($c)}
        }
        $s.ToString()
    }
    $records=@()
    $notice=[Text.StringBuilder]::new()
    [void]$notice.AppendLine('Third-party notices for linked Go modules')
    [void]$notice.AppendLine('License texts are retained verbatim. Module metadata is not a legal compliance certification.')
    $goRoot=(& $GoExecutable env GOROOT).Trim()
    if($LASTEXITCODE -ne 0){throw 'Cannot locate Go toolchain license'}
    foreach($name in @('LICENSE','PATENTS')) {
        $source=Join-Path $goRoot $name
        if(!(Test-Path -LiteralPath $source)){throw "Go toolchain notice missing: $name"}
        $dest=Join-Path $OutputDirectory ("licenses\go-toolchain\"+$name)
        [void](New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dest))
        Copy-Item -LiteralPath $source -Destination $dest -Force
        [void]$notice.AppendLine("`r`n===== Go toolchain / $name =====")
        [void]$notice.AppendLine([IO.File]::ReadAllText($source))
    }
    foreach($dep in @($info.Deps)) {
        $actual=$dep
        if($null -ne $dep.Replace){$actual=$dep.Replace}
        if([string]::IsNullOrEmpty($actual.Version)){throw "Local replacement requires an explicit notice audit: $($dep.Path)"}
        $module=(Escape-Module $actual.Path)+'@'+(Escape-Module $actual.Version)
        $root=Join-Path $cache ($module.Replace('/','\'))
        if(!(Test-Path -LiteralPath $root -PathType Container)){throw "Dependency not cached; no download attempted: $module"}
        $licenses=@(Get-ChildItem -LiteralPath $root -Recurse -File | Where-Object {
            $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE|AUTHORS|COPYRIGHT|OFL)([._-].*)?$'
        })
        if($licenses.Count -eq 0){throw "No license/notice found in cached module: $module"}
        foreach($file in $licenses) {
            $relative=$file.FullName.Substring($root.Length).TrimStart('\','/')
            $dest=Join-Path $OutputDirectory ('licenses\go-modules\'+$module.Replace('/','\')+'\'+$relative)
            [void](New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dest))
            Copy-Item -LiteralPath $file.FullName -Destination $dest -Force
            $hash=(Get-FileHash -LiteralPath $dest -Algorithm SHA256).Hash.ToLowerInvariant()
            $records+= [pscustomobject]@{module=$actual.Path;version=$actual.Version;source=$relative;sha256=$hash}
            [void]$notice.AppendLine("`r`n===== $($actual.Path) $($actual.Version) / $relative =====")
            [void]$notice.AppendLine([IO.File]::ReadAllText($file.FullName))
        }
    }
    [void](New-Item -ItemType Directory -Force -Path $OutputDirectory)
    [IO.File]::WriteAllText((Join-Path $OutputDirectory 'THIRD_PARTY_NOTICES.txt'),$notice.ToString(),[Text.UTF8Encoding]::new($false))
    $records|ConvertTo-Json -Depth 4|Set-Content -LiteralPath (Join-Path $OutputDirectory 'licenses\go-modules.json') -Encoding UTF8
    Write-Output "Collected $($records.Count) license/notice files for $(@($info.Deps).Count) linked modules."
} finally {
    foreach($name in $previous.Keys){[Environment]::SetEnvironmentVariable($name,$previous[$name],'Process')}
}
