@echo off
REM package.bat - produces two local artifacts from one payload:
REM   portable  build\bin\Literature-Translation-<ver>-windows-amd64-portable.zip
REM   installer build\bin\Literature-Translation-Setup-<ver>-windows-amd64.exe (needs Inno Setup 6)
REM payload: Literature-Translation.exe, LICENSE, THIRD_PARTY_NOTICES.txt (audit files kept in build\package\audit)
setlocal
cd /d "%~dp0.."
chcp 65001 >nul

rem version single source: internal/version
for /f "tokens=4" %%v in ('findstr /C:"const Version" internal\version\version.go') do set VER=%%v
set VER=%VER:"=%
set VERNUM=%VER:v=%
echo packaging %VER%

echo [1/5] building main exe ...
call scripts\build.bat
if errorlevel 1 exit /b 1
rem verify EXE version info and wails.exe.manifest match internal/version (same check as release.yml)
powershell -NoProfile -Command "$ErrorActionPreference='Stop'; $exe=(Resolve-Path 'build\bin\Literature-Translation.exe').Path; $expected='%VERNUM%'; $fixed=(($expected -split '[-+]',2)[0])+'.0'; $info=[Diagnostics.FileVersionInfo]::GetVersionInfo($exe); if ($info.ProductVersion -cne $expected -or $info.FileVersion -cne $fixed) { throw ('EXE version mismatch: ' + $info.ProductVersion + ' / ' + $info.FileVersion + ' (expected ' + $expected + ' / ' + $fixed + ')') }; if ((@($info.FileMajorPart,$info.FileMinorPart,$info.FileBuildPart,$info.FilePrivatePart) -join '.') -ne $fixed -or (@($info.ProductMajorPart,$info.ProductMinorPart,$info.ProductBuildPart,$info.ProductPrivatePart) -join '.') -ne $fixed) { throw 'EXE numeric version mismatch' }; $mt=Get-Content -LiteralPath 'build\windows\wails.exe.manifest' -Raw -Encoding UTF8; if ($mt.Contains('{{') -or $mt.Contains('}}')) { throw 'wails.exe.manifest contains unexpanded template variables' }; [xml]$m=$mt; if ($m.assembly.assemblyIdentity.name -cne 'PetMax.LiteratureTranslation' -or $m.assembly.assemblyIdentity.version -cne $fixed) { throw 'wails.exe.manifest identity or version mismatch' }"
if errorlevel 1 exit /b 1

echo [2/5] staging payload ...
set STAGE=build\package\Literature-Translation
set AUDIT=build\package\audit
if exist "build\package" rmdir /s /q "build\package"
mkdir "%STAGE%"
copy /y "build\bin\Literature-Translation.exe" "%STAGE%\" >nul || exit /b 1
copy /y LICENSE "%STAGE%\" >nul || exit /b 1
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\collect-notices.ps1" -Binary "%STAGE%\Literature-Translation.exe" -OutputDirectory "%STAGE%" -AuditDirectory "%AUDIT%"
if errorlevel 1 exit /b 1
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\verify-notices.ps1" -StageDirectory "%STAGE%" -AuditDirectory "%AUDIT%" -ExpectedStagedFiles "LICENSE,Literature-Translation.exe,THIRD_PARTY_NOTICES.txt"
if errorlevel 1 exit /b 1

echo [3/5] portable zip ...
powershell -NoProfile -Command "Compress-Archive -Force -Path 'build\package\Literature-Translation' -DestinationPath 'build\bin\Literature-Translation-%VER%-windows-amd64-portable.zip'"
if errorlevel 1 exit /b 1

echo [4/5] installer (Inno Setup) ...
set ISCC="%ProgramFiles(x86)%\Inno Setup 6\ISCC.exe"
if not exist %ISCC% set ISCC="%ProgramFiles%\Inno Setup 6\ISCC.exe"
if not exist %ISCC% set ISCC="%LocalAppData%\Programs\Inno Setup 6\ISCC.exe"
if not exist %ISCC% (
    echo [!] ISCC not found - winget install JRSoftware.InnoSetup
    exit /b 1
)
%ISCC% /DAppVersion=%VERNUM% build\installer\installer.iss
if errorlevel 1 exit /b 1

echo [5/5] checksums (SHA-256) ...
rem MUST stay ASCII: WriteAllText + [char]10 forces LF endings (Set-Content
rem writes CRLF on Windows, which breaks sha256sum -c on Linux/macOS)
powershell -NoProfile -Command "$ErrorActionPreference='Stop'; $files = @('build\bin\Literature-Translation-Setup-%VER%-windows-amd64.exe','build\bin\Literature-Translation-%VER%-windows-amd64-portable.zip') | ForEach-Object { Get-Item -LiteralPath $_ } | Sort-Object Name; if ($files.Count -ne 2 -or @($files | Where-Object { $_.Length -eq 0 }).Count -ne 0) { throw 'Packaged artifact missing or empty' }; $l = $files | ForEach-Object { '{0}  {1}' -f (Get-FileHash -Algorithm SHA256 -LiteralPath $_.FullName).Hash.ToLower(), $_.Name }; [IO.File]::WriteAllText((Join-Path (Get-Location) 'build\bin\checksums.txt'), ($l -join [char]10) + [char]10, [Text.Encoding]::ASCII)"
if errorlevel 1 exit /b 1

echo.
echo DONE:
echo   build\bin\Literature-Translation-%VER%-windows-amd64-portable.zip
echo   build\bin\Literature-Translation-Setup-%VER%-windows-amd64.exe
echo   build\bin\checksums.txt
echo   (audit artifacts: %AUDIT%)
