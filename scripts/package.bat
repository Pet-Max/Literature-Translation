@echo off
REM package.bat - produces two local artifacts from one payload:
REM   portable  build\bin\Literature-Translation-<ver>-windows-amd64-portable.zip
REM   installer build\bin\Literature-Translation-Setup-<ver>-windows-amd64.exe (needs Inno Setup 6)
REM payload: main exe, project license, bundled resource and linked Go dependency notices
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

echo [2/5] staging payload ...
set STAGE=build\package\Literature-Translation
if exist "build\package" rmdir /s /q "build\package"
mkdir "%STAGE%"
copy /y "build\bin\Literature-Translation.exe" "%STAGE%\" >nul || exit /b 1
copy /y LICENSE "%STAGE%\" >nul || exit /b 1
mkdir "%STAGE%\licenses" || exit /b 1
copy /y "internal\render\assets\katex\LICENSE" "%STAGE%\licenses\KaTeX-MIT.txt" >nul || exit /b 1
copy /y "internal\render\assets\lxgw\LICENSE" "%STAGE%\licenses\LXGW-WenKai-Webfont-MIT.txt" >nul || exit /b 1
copy /y "internal\render\assets\lxgw\OFL.txt" "%STAGE%\licenses\LXGW-WenKai-OFL.txt" >nul || exit /b 1
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\collect-notices.ps1" -Binary "%STAGE%\Literature-Translation.exe" -OutputDirectory "%STAGE%"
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
powershell -NoProfile -Command "$l = Get-FileHash -Algorithm SHA256 'build\bin\Literature-Translation-Setup-%VER%-windows-amd64.exe','build\bin\Literature-Translation-%VER%-windows-amd64-portable.zip' | ForEach-Object { '{0}  {1}' -f $_.Hash.ToLower(), (Split-Path $_.Path -Leaf) }; [IO.File]::WriteAllText('build\bin\checksums.txt', ($l -join [char]10) + [char]10, [Text.Encoding]::ASCII)"
if errorlevel 1 exit /b 1

echo.
echo DONE:
echo   build\bin\Literature-Translation-%VER%-windows-amd64-portable.zip
echo   build\bin\Literature-Translation-Setup-%VER%-windows-amd64.exe
echo   build\bin\checksums.txt
